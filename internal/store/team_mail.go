// [INPUT]: 依赖同包 Store（db/rdb 双池）、runs.go 的 scanRun、board_approvals.go 的 scanPost 与 types.go
// [OUTPUT]: 导出递归成员树查询、点对点信箱投递、双上限未读邮件判定、静默唤醒（WakeLeadQuiesced）、团队收口与失败分片断点补跑
// [POS]: internal/store 的常驻 Actor 信箱与团队静默收敛引擎，保证多智能体唤醒、波次重置、失败分片复活整族解档与收口的单事务原子性
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

func (s *Store) ListTeamPeers(ctx context.Context, rootRunID string) ([]Run, error) {
	if rootRunID == "" {
		return nil, nil
	}
	rows, err := s.rdb.QueryContext(ctx, `
		WITH RECURSIVE team_tree(id) AS (
			SELECT ?
			UNION ALL
			SELECT r.id FROM runs r JOIN team_tree t ON r.parent_run_id = t.id
		)
		SELECT `+runSelectCols+` FROM runs
		WHERE id IN (SELECT id FROM team_tree)
		ORDER BY depth ASC, created_at ASC`, rootRunID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// TeamSpendUSD sums total USD spend across a single root session and all its descendants
// on the read pool so budget enforcement is scoped per-session rather than lifetime per-project.
func (s *Store) TeamSpendUSD(ctx context.Context, runID string) float64 {
	if strings.TrimSpace(runID) == "" {
		return 0
	}
	rootID := s.ResolveRootRunID(ctx, runID)
	if rootID == "" {
		return 0
	}
	var total float64
	_ = s.rdb.QueryRowContext(ctx, `
		WITH RECURSIVE team_tree(id) AS (
			SELECT ?
			UNION ALL
			SELECT r.id FROM runs r JOIN team_tree t ON r.parent_run_id = t.id
		)
		SELECT COALESCE(SUM(cost_usd), 0) FROM runs WHERE id IN (SELECT id FROM team_tree)`, rootID).Scan(&total)
	return total
}

func (s *Store) ResolveTeamPeer(ctx context.Context, rootRunID, ref string) (Run, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Run{}, errors.New("peer name or run ID is required")
	}
	if strings.EqualFold(ref, "lead") || strings.EqualFold(ref, "root") {
		return s.GetRun(ctx, rootRunID)
	}
	peers, err := s.ListTeamPeers(ctx, rootRunID)
	if err != nil {
		return Run{}, err
	}
	for _, p := range peers {
		if p.ID == ref {
			return p, nil
		}
	}
	for _, p := range peers {
		if strings.EqualFold(p.Label, ref) {
			return p, nil
		}
	}
	return Run{}, fmt.Errorf("peer %q not found in team %s", ref, rootRunID)
}

func (s *Store) ListActiveTeamRoots(ctx context.Context) ([]Run, error) {
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT `+runSelectCols+` FROM runs
		WHERE depth=0 AND mode IN ('team','chief','swarm') AND status NOT IN ('done','failed','cancelled')
		ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) PopUndeliveredMail(ctx context.Context, rootRunID, recipientRunID string) ([]Post, error) {
	if rootRunID == "" || recipientRunID == "" {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	unread, err := queryUnreadMailTx(ctx, tx, rootRunID, recipientRunID)
	if err != nil || len(unread) == 0 {
		return unread, err
	}
	for i := range unread {
		updated := append(append([]string(nil), unread[i].DeliveredTo...), recipientRunID)
		if _, err := tx.ExecContext(ctx, `UPDATE posts SET delivered_to_json=? WHERE seq=?`, marshalJSON(updated), unread[i].Seq); err != nil {
			return nil, err
		}
		unread[i].DeliveredTo = updated
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return unread, nil
}

func queryUnreadMailTx(ctx context.Context, tx *sql.Tx, rootRunID, recipientRunID string) ([]Post, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT `+postSelectCols+`
		FROM posts
		WHERE root_run_id=? AND (to_run=? OR to_run='*') AND from_run<>?
		ORDER BY seq ASC`, rootRunID, recipientRunID, recipientRunID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var unread []Post
	for rows.Next() {
		p, err := scanPost(rows)
		if err != nil {
			return nil, err
		}
		if slices.Contains(p.DeliveredTo, recipientRunID) {
			continue
		}
		unread = append(unread, p)
	}
	return unread, rows.Err()
}

func hasWakeTrigger(unread []Post) bool {
	for _, m := range unread {
		if !m.NoWake {
			return true
		}
	}
	return false
}

func (s *Store) WakeIdleRunWithMail(
	ctx context.Context,
	rootRunID, recipientRunID string,
	maxTurns, priority int,
	buildPrompt func(unread []Post) string,
) (int, error) {
	return s.WakeIdleRunWithMailFilter(ctx, rootRunID, recipientRunID, maxTurns, priority, nil, buildPrompt)
}

func isWaveResetActor(actor string) bool {
	return actor == "human" || strings.HasPrefix(actor, "schedule:")
}

func waveResetSender(unread []Post) string {
	for _, m := range unread {
		if !m.NoWake && isWaveResetActor(m.FromRun) {
			return m.FromRun
		}
	}
	return ""
}

func (s *Store) WakeIdleRunWithMailFilter(
	ctx context.Context,
	rootRunID, recipientRunID string,
	maxTurns, priority int,
	shouldWake func(unread []Post) bool,
	buildPrompt func(unread []Post) string,
) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, recipientRunID)
	r, err := scanRun(row)
	if err != nil {
		return 0, err
	}
	if r.Status != RunIdle {
		return 0, nil
	}

	unread, err := queryUnreadMailTx(ctx, tx, rootRunID, recipientRunID)
	if err != nil || len(unread) == 0 || !hasWakeTrigger(unread) {
		return 0, err
	}
	resetActor := waveResetSender(unread)
	followupWave := recipientRunID != rootRunID && r.Mode == RunModeSwarm && hasFollowupBroadcast(unread)
	// Allow a fresh human/schedule follow-up on the root Session Lead or a new swarm follow-up wave
	// on workers to open a fresh wave even if the previous autonomous wave hit maxTurns.
	if maxTurns > 0 && len(r.Turns) >= maxTurns && !(recipientRunID == rootRunID && resetActor != "") && !followupWave {
		return 0, nil
	}
	if shouldWake != nil && !shouldWake(unread) {
		return 0, nil
	}

	wakeActor := "mailbox"
	if recipientRunID == rootRunID && resetActor != "" {
		wakeActor = resetActor
	} else if followupWave {
		wakeActor = "followup-wave"
	}
	prompt := buildPrompt(unread)
	now := time.Now().UTC()
	r.Turns = append(r.Turns, RunTurn{
		Seq:       len(r.Turns) + 1,
		Prompt:    prompt,
		CreatedBy: wakeActor,
		CreatedAt: now,
	})
	if priority <= 0 {
		priority = 95
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE runs SET turns_json=?, status='pending', priority=?, claimed_by='', output='', last_error='', updated_at=?
		WHERE id=? AND status='idle'`,
		marshalJSON(r.Turns), priority, formatTime(now), recipientRunID)
	if err != nil {
		return 0, err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return 0, nil
	}
	for i := range unread {
		updated := append(append([]string(nil), unread[i].DeliveredTo...), recipientRunID)
		if _, err := tx.ExecContext(ctx, `UPDATE posts SET delivered_to_json=? WHERE seq=?`, marshalJSON(updated), unread[i].Seq); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(unread), nil
}

// ErrTeamNotQuiescent signals a transient precondition mismatch (active teammate, open task,
// wakeable peer mail, concurrent wake, or fresh human mail) during quiescence wake.
var ErrTeamNotQuiescent = errors.New("team not quiescent")

func (s *Store) WakeLeadQuiesced(
	ctx context.Context,
	rootRunID string,
	maxTurns, priority int,
	buildPrompt func(unread []Post) string,
) (Run, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, rootRunID)
	r, err := scanRun(row)
	if err != nil {
		return Run{}, err
	}
	if r.Status != RunIdle {
		return Run{}, fmt.Errorf("%w: lead %s is %s, not idle", ErrTeamNotQuiescent, rootRunID, r.Status)
	}

	peerRows, err := tx.QueryContext(ctx, `
		WITH RECURSIVE team_tree(id) AS (
			SELECT ?
			UNION ALL
			SELECT r.id FROM runs r JOIN team_tree t ON r.parent_run_id = t.id
		)
		SELECT `+runSelectCols+` FROM runs
		WHERE id IN (SELECT id FROM team_tree) AND id<>?`, rootRunID, rootRunID)
	if err != nil {
		return Run{}, err
	}
	var idlePeerIDs []string
	for peerRows.Next() {
		pr, serr := scanRun(peerRows)
		if serr != nil {
			peerRows.Close()
			return Run{}, serr
		}
		if pr.Status == RunPending || pr.Status == RunClaimed || pr.Status == RunRunning || pr.Status == RunWaitingApproval || pr.Status == RunVerifying {
			peerRows.Close()
			return Run{}, fmt.Errorf("%w: team %s has active teammate %s (%s)", ErrTeamNotQuiescent, rootRunID, pr.ID, pr.Status)
		}
		limit := effectiveSwarmPeerLimit(pr, maxTurns)
		if !pr.Status.IsTerminal() && (limit <= 0 || len(pr.Turns) < limit) {
			idlePeerIDs = append(idlePeerIDs, pr.ID)
		}
	}
	peerRows.Close()

	var unfinishedTasks int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM team_tasks WHERE root_run_id=? AND status IN ('open','in_progress')`, rootRunID).Scan(&unfinishedTasks); err != nil {
		return Run{}, err
	}
	if unfinishedTasks > 0 {
		return Run{}, fmt.Errorf("%w: team %s still has %d unfinished tasks", ErrTeamNotQuiescent, rootRunID, unfinishedTasks)
	}

	for _, pid := range idlePeerIDs {
		pUnread, uerr := queryUnreadMailTx(ctx, tx, rootRunID, pid)
		if uerr != nil {
			return Run{}, uerr
		}
		if hasWakeTrigger(pUnread) {
			return Run{}, fmt.Errorf("%w: teammate %s has wakeable unread mail", ErrTeamNotQuiescent, pid)
		}
	}

	unread, err := queryUnreadMailTx(ctx, tx, rootRunID, rootRunID)
	if err != nil {
		return Run{}, err
	}
	wakeActor := "team-quiesced"
	if resetActor := waveResetSender(unread); resetActor != "" {
		if r.Mode == RunModeSwarm {
			return Run{}, fmt.Errorf("%w: swarm %s has pending human/schedule mail", ErrTeamNotQuiescent, rootRunID)
		}
		wakeActor = resetActor
	}
	prompt := buildPrompt(unread)
	now := time.Now().UTC()
	r.Turns = append(r.Turns, RunTurn{
		Seq:       len(r.Turns) + 1,
		Prompt:    prompt,
		CreatedBy: wakeActor,
		CreatedAt: now,
	})
	if priority <= 0 {
		priority = 90
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE runs SET turns_json=?, status='pending', priority=?, claimed_by='', output='', last_error='', updated_at=?
		WHERE id=? AND status='idle'`,
		marshalJSON(r.Turns), priority, formatTime(now), rootRunID)
	if err != nil {
		return Run{}, err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return Run{}, fmt.Errorf("%w: lead %s woke concurrently", ErrTeamNotQuiescent, rootRunID)
	}
	for i := range unread {
		updated := append(append([]string(nil), unread[i].DeliveredTo...), rootRunID)
		if _, err := tx.ExecContext(ctx, `UPDATE posts SET delivered_to_json=? WHERE seq=?`, marshalJSON(updated), unread[i].Seq); err != nil {
			return Run{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Run{}, err
	}
	r.Status = RunPending
	r.Priority = priority
	r.ClaimedBy = ""
	r.LastError = ""
	r.UpdatedAt = now
	return r, nil
}

func (s *Store) HasUndeliveredTeamMail(ctx context.Context, rootRunID string, maxTurns int) bool {
	return s.HasUndeliveredWakeableMailWithCaps(ctx, rootRunID, maxTurns, maxTurns, false)
}

func (s *Store) HasUndeliveredWakeableMail(ctx context.Context, rootRunID string, maxTurns int, excludeLead bool) bool {
	return s.HasUndeliveredWakeableMailWithCaps(ctx, rootRunID, maxTurns, maxTurns, excludeLead)
}

// HasUndeliveredWakeableMailWithCaps checks unread wakeable mail using distinct caps for the root
// Session Lead (wave-scoped / chief cap) and teammates (maxTeamTurns) so a capped teammate never
// livelocks the root and a long-lived root never swallows post-turn-10 follow-ups.
func (s *Store) HasUndeliveredWakeableMailWithCaps(ctx context.Context, rootRunID string, rootMaxTurns, peerMaxTurns int, excludeLead bool) bool {
	peers, err := s.ListTeamPeers(ctx, rootRunID)
	if err != nil {
		return false
	}
	activeIDs := make([]string, 0, len(peers))
	for _, p := range peers {
		if excludeLead && p.ID == rootRunID {
			continue
		}
		if p.Status.IsTerminal() {
			continue
		}
		limit := effectiveSwarmPeerLimit(p, peerMaxTurns)
		if p.ID == rootRunID {
			limit = rootMaxTurns
		}
		if limit > 0 && p.Status == RunIdle && len(p.Turns) >= limit {
			// Still consider idle swarm workers if an unread followup wave broadcast awaits them.
			if !(p.Depth > 0 && p.Mode == RunModeSwarm) {
				continue
			}
		}
		activeIDs = append(activeIDs, p.ID)
	}
	if len(activeIDs) == 0 {
		return false
	}
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT `+postSelectCols+`
		FROM posts
		WHERE root_run_id=? AND to_run<>''`, rootRunID)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanPost(rows)
		if err != nil || p.NoWake {
			continue
		}
		if p.ToRun == "*" {
			for _, id := range activeIDs {
				if id != p.FromRun && !slices.Contains(p.DeliveredTo, id) {
					return true
				}
			}
		} else if slices.Contains(activeIDs, p.ToRun) && p.ToRun != p.FromRun && !slices.Contains(p.DeliveredTo, p.ToRun) {
			return true
		}
	}
	return false
}

// HasUnreadHumanOrScheduleMail reports whether the root Session Lead has a queued wakeable human
// or autopilot schedule follow-up that should start a fresh wave rather than closing on turn cap.
func (s *Store) HasUnreadHumanOrScheduleMail(ctx context.Context, rootRunID string) bool {
	unread, err := s.PeekUndeliveredMail(ctx, rootRunID, rootRunID)
	if err != nil {
		return false
	}
	return waveResetSender(unread) != ""
}

func (s *Store) PeekUndeliveredMail(ctx context.Context, rootRunID, recipientRunID string) ([]Post, error) {
	if rootRunID == "" || recipientRunID == "" {
		return nil, nil
	}
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT `+postSelectCols+`
		FROM posts
		WHERE root_run_id=? AND (to_run=? OR to_run='*') AND from_run<>?
		ORDER BY seq ASC`, rootRunID, recipientRunID, recipientRunID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Post
	for rows.Next() {
		p, err := scanPost(rows)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(p.DeliveredTo, recipientRunID) {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

func (s *Store) WakeIdleRun(ctx context.Context, id, actor, prompt string, priority int) (Run, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, id)
	r, err := scanRun(row)
	if err != nil {
		return Run{}, err
	}
	if r.Status != RunIdle {
		return Run{}, fmt.Errorf("run %s is %s, not idle", id, r.Status)
	}
	now := time.Now().UTC()
	r.Turns = append(r.Turns, RunTurn{
		Seq:       len(r.Turns) + 1,
		Prompt:    prompt,
		CreatedBy: actor,
		CreatedAt: now,
	})
	if priority <= 0 {
		priority = 90
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE runs SET turns_json=?, status='pending', priority=?, claimed_by='', output='', last_error='', updated_at=?
		WHERE id=? AND status='idle'`,
		marshalJSON(r.Turns), priority, formatTime(now), id)
	if err != nil {
		return Run{}, err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return Run{}, fmt.Errorf("run %s woke concurrently", id)
	}
	if err := tx.Commit(); err != nil {
		return Run{}, err
	}
	r.Status = RunPending
	r.Priority = priority
	r.ClaimedBy = ""
	r.LastError = ""
	r.UpdatedAt = now
	return r, nil
}

func (s *Store) CloseTeam(ctx context.Context, rootRunID string, includeRunning bool) (int, error) {
	if rootRunID == "" {
		return 0, errors.New("root_run_id is required")
	}
	now := formatTime(time.Now().UTC())
	statusFilter := `status='idle'`
	if includeRunning {
		statusFilter = `status NOT IN ('done','failed','cancelled')`
	}
	q := `
		WITH RECURSIVE team_tree(id) AS (
			SELECT ?
			UNION ALL
			SELECT r.id FROM runs r JOIN team_tree t ON r.parent_run_id = t.id
		)
		UPDATE runs
		SET status='done', finished_at=CASE WHEN finished_at='' THEN ? ELSE finished_at END, updated_at=?
		WHERE id IN (SELECT id FROM team_tree) AND ` + statusFilter
	res, err := s.db.ExecContext(ctx, q, rootRunID, now, now)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// CloseTeamIfNoUnreadMail atomically verifies inside one SQLite write transaction that no
// undelivered wakeable mail (or wave-resetting human/schedule mail when onlyWaveReset is true)
// arrived concurrently for the root Lead before closing idle team members to done.
func (s *Store) CloseTeamIfNoUnreadMail(ctx context.Context, rootRunID string, onlyWaveReset bool) (closed int, didClose bool, err error) {
	if rootRunID == "" {
		return 0, false, errors.New("root_run_id is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	unread, err := queryUnreadMailTx(ctx, tx, rootRunID, rootRunID)
	if err != nil {
		return 0, false, err
	}
	if (onlyWaveReset && waveResetSender(unread) != "") || (!onlyWaveReset && hasWakeTrigger(unread)) {
		return 0, false, nil
	}
	now := formatTime(time.Now().UTC())
	res, err := tx.ExecContext(ctx, `
		WITH RECURSIVE team_tree(id) AS (
			SELECT ?
			UNION ALL
			SELECT r.id FROM runs r JOIN team_tree t ON r.parent_run_id = t.id
		)
		UPDATE runs
		SET status='done', finished_at=CASE WHEN finished_at='' THEN ? ELSE finished_at END, updated_at=?
		WHERE id IN (SELECT id FROM team_tree) AND status='idle'`, rootRunID, now, now)
	if err != nil {
		return 0, false, err
	}
	n, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return int(n), n > 0, nil
}

// FinalizeRootIfNoUnreadMail linearizes root turn completion against concurrent SteerOrQueueRun
// writes on the single SQLite writer: if unread mail arrived before commit, the root transitions
// to RunIdle (preserving output/metrics) so Pass 1 wakes it immediately; otherwise it closes done.
func (s *Store) FinalizeRootIfNoUnreadMail(
	ctx context.Context,
	rootID, worktree, branch, output string,
	durMS int64,
	closeIdlePeers, onlyWaveReset bool,
) (closed bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	unread, err := queryUnreadMailTx(ctx, tx, rootID, rootID)
	if err != nil {
		return false, err
	}
	if (onlyWaveReset && waveResetSender(unread) != "") || (!onlyWaveReset && hasWakeTrigger(unread)) {
		if err := updateRunMetricsTx(ctx, tx, rootID, RunIdle, worktree, branch, "", "", 0, 0, 0, durMS); err != nil {
			return false, err
		}
		return false, tx.Commit()
	}
	if closeIdlePeers {
		now := formatTime(time.Now().UTC())
		_, _ = tx.ExecContext(ctx, `
			WITH RECURSIVE team_tree(id) AS (
				SELECT ?
				UNION ALL
				SELECT r.id FROM runs r JOIN team_tree t ON r.parent_run_id = t.id
			)
			UPDATE runs
			SET status='done', finished_at=CASE WHEN finished_at='' THEN ? ELSE finished_at END, updated_at=?
			WHERE id IN (SELECT id FROM team_tree) AND id<>? AND status='idle'`,
			rootID, now, now, rootID)
	}
	if err := updateRunMetricsTx(ctx, tx, rootID, RunDone, worktree, branch, output, "", 0, 0, 0, durMS); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// CloseTeamTeammates transitions finished idle child teammates to done while keeping
// the standing Chief Coordinator root run alive in idle for subsequent human requests.
func (s *Store) CloseTeamTeammates(ctx context.Context, rootRunID string) (int, error) {
	if rootRunID == "" {
		return 0, errors.New("root_run_id is required")
	}
	now := formatTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `
		WITH RECURSIVE team_tree(id) AS (
			SELECT ?
			UNION ALL
			SELECT r.id FROM runs r JOIN team_tree t ON r.parent_run_id = t.id
		)
		UPDATE runs
		SET status='done', finished_at=CASE WHEN finished_at='' THEN ? ELSE finished_at END, updated_at=?
		WHERE id IN (SELECT id FROM team_tree) AND id<>? AND status='idle'`,
		rootRunID, now, now, rootRunID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

const DefaultRetryFailedPrompt = "上次执行异常中断，请在当前隔离分支与既有上下文基础上继续完成你负责的子任务并核验结果。"

// RetryFailedTeamRuns selectively wakes only failed shards in a team (or a failed solo/root run),
// keeping all completed/idle peers untouched, reopening failed team_tasks, and returning a finished
// team Lead back to idle so natural quiescence re-synthesizes once the retried shards complete.
func (s *Store) RetryFailedTeamRuns(ctx context.Context, targetRunID, actor, prompt string) ([]Run, error) {
	rootID := s.ResolveRootRunID(ctx, targetRunID)
	if rootID == "" {
		return nil, errors.New("target run ID is required")
	}
	peers, err := s.ListTeamPeers(ctx, rootID)
	if err != nil {
		return nil, err
	}
	if len(peers) == 0 {
		return nil, ErrNotFound
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		prompt = DefaultRetryFailedPrompt
	}
	if strings.TrimSpace(actor) == "" {
		actor = "human"
	}

	root := peers[0]
	var failedTeammates []Run
	for _, p := range peers {
		if p.ID != rootID && p.Status == RunFailed {
			failedTeammates = append(failedTeammates, p)
		}
	}
	if len(failedTeammates) == 0 && root.Status != RunFailed {
		return nil, fmt.Errorf("no failed runs to retry in %s", rootID)
	}

	now := time.Now().UTC()
	nowStr := formatTime(now)
	_, _ = s.db.ExecContext(ctx, `
		UPDATE team_tasks SET status='open', owner_run_id='', result='', updated_at=?
		WHERE root_run_id=? AND status='failed'`, nowStr, rootID)

	if len(failedTeammates) > 0 {
		retried := make([]Run, 0, len(failedTeammates))
		for _, p := range failedTeammates {
			if len(p.Turns) <= 1 && (len(p.Turns) == 0 || p.Turns[0].Output == "") && strings.HasPrefix(p.LastError, "blocked by ") {
				woken, rerr := s.rearmBlockedPendingRun(ctx, p.ID)
				if rerr != nil {
					return nil, rerr
				}
				retried = append(retried, woken)
				continue
			}
			woken, serr := s.SteerRunByActor(ctx, p.ID, actor, prompt)
			if serr != nil {
				return nil, serr
			}
			retried = append(retried, woken)
		}
		if (root.Mode == RunModeTeam || root.Mode == RunModeSwarm) && (root.Status == RunDone || root.Status == RunFailed) {
			_, _ = s.db.ExecContext(ctx, `
				UPDATE runs SET status='idle', claimed_by='', last_error='', finished_at='', updated_at=?
				WHERE id=? AND status IN ('done','failed')`, nowStr, rootID)
		}
		return retried, nil
	}

	wokenRoot, err := s.SteerRunByActor(ctx, root.ID, actor, prompt)
	if err != nil {
		return nil, err
	}
	return []Run{wokenRoot}, nil
}

func (s *Store) rearmBlockedPendingRun(ctx context.Context, id string) (Run, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, err
	}
	defer func() { _ = tx.Rollback() }()

	r, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, id))
	if err != nil {
		return Run{}, err
	}
	now := time.Now().UTC()
	if r.ArchivedAt != nil {
		if err := unarchiveFamilyTx(ctx, tx, r.ID); err != nil {
			return Run{}, err
		}
		r.ArchivedAt = nil
	}
	if len(r.Turns) > 0 {
		last := &r.Turns[len(r.Turns)-1]
		last.Error = ""
		last.FinishedAt = nil
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE runs SET turns_json=?, status='pending', claimed_by='', last_error='', finished_at='', updated_at=?
		WHERE id=? AND status='failed'`,
		marshalJSON(r.Turns), formatTime(now), id); err != nil {
		return Run{}, err
	}
	if err := tx.Commit(); err != nil {
		return Run{}, err
	}
	r.Status = RunPending
	r.ClaimedBy = ""
	r.LastError = ""
	r.FinishedAt = nil
	r.ArchivedAt = nil
	r.UpdatedAt = now
	return r, nil
}
