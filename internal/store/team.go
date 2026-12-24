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

// ---------------- Shared Team Task List (Self-Claim + Dependency Unblocking) ----------------

func (s *Store) CreateTeamTask(ctx context.Context, t TeamTask) (TeamTask, error) {
	if strings.TrimSpace(t.RootRunID) == "" {
		return TeamTask{}, errors.New("team task root_run_id is required")
	}
	if strings.TrimSpace(t.Title) == "" {
		return TeamTask{}, errors.New("team task title is required")
	}
	if t.ID == "" {
		t.ID = NewID("task")
	}
	if t.Status == "" {
		t.Status = TaskOpen
	}
	if t.Priority == 0 {
		t.Priority = 50
	}
	if t.CreatedBy == "" {
		t.CreatedBy = "human"
	}
	now := time.Now().UTC()
	t.Assignee = strings.TrimSpace(t.Assignee)
	t.CreatedAt = now
	t.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO team_tasks(id, root_run_id, project_id, title, body, status, priority, assignee, owner_run_id, blocked_by_json, result, created_by, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.RootRunID, t.ProjectID, t.Title, t.Body, string(t.Status), t.Priority,
		t.Assignee, t.OwnerRunID, marshalJSON(t.BlockedBy), t.Result, t.CreatedBy,
		formatTime(t.CreatedAt), formatTime(t.UpdatedAt),
	)
	return t, err
}

const teamTaskSelectCols = `id, root_run_id, project_id, title, body, status, priority, assignee, owner_run_id, blocked_by_json, result, created_by, created_at, updated_at`

func scanTeamTask(row interface{ Scan(...any) error }) (TeamTask, error) {
	var t TeamTask
	var status, blockedJSON, cr, up string
	if err := row.Scan(
		&t.ID, &t.RootRunID, &t.ProjectID, &t.Title, &t.Body, &status, &t.Priority,
		&t.Assignee, &t.OwnerRunID, &blockedJSON, &t.Result, &t.CreatedBy, &cr, &up,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return TeamTask{}, ErrNotFound
		}
		return TeamTask{}, err
	}
	t.Status = TaskStatus(status)
	t.BlockedBy = unmarshalStringSlice(blockedJSON)
	t.CreatedAt = parseTime(cr)
	t.UpdatedAt = parseTime(up)
	return t, nil
}

func (s *Store) GetTeamTask(ctx context.Context, id string) (TeamTask, error) {
	row := s.rdb.QueryRowContext(ctx, `
		SELECT `+teamTaskSelectCols+`
		FROM team_tasks WHERE id=?`, id)
	return scanTeamTask(row)
}

func (s *Store) ListTeamTasks(ctx context.Context, rootRunID string) ([]TeamTask, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if rootRunID != "" {
		rows, err = s.rdb.QueryContext(ctx, `
			SELECT `+teamTaskSelectCols+`
			FROM team_tasks WHERE root_run_id=? ORDER BY priority DESC, created_at ASC`, rootRunID)
	} else {
		rows, err = s.rdb.QueryContext(ctx, `
			SELECT `+teamTaskSelectCols+`
			FROM team_tasks ORDER BY created_at DESC LIMIT 200`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TeamTask
	for rows.Next() {
		t, err := scanTeamTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func isTaskUnblocked(t TeamTask, doneSet map[string]bool) bool {
	for _, dep := range t.BlockedBy {
		if dep != "" && !doneSet[dep] {
			return false
		}
	}
	return true
}

// FailUnsatisfiableTasks marks any open task whose dependency failed or does not exist
// as TaskFailed so blocked dependency chains never livelock team quiescence.
func (s *Store) FailUnsatisfiableTasks(ctx context.Context, rootRunID string) (int, error) {
	all, err := s.ListTeamTasks(ctx, rootRunID)
	if err != nil {
		return 0, err
	}
	statusByID := make(map[string]TaskStatus, len(all))
	for _, t := range all {
		statusByID[t.ID] = t.Status
	}
	now := formatTime(time.Now().UTC())
	failed := 0
	for _, t := range all {
		if t.Status != TaskOpen || len(t.BlockedBy) == 0 {
			continue
		}
		var badDeps []string
		for _, dep := range t.BlockedBy {
			if dep == "" {
				continue
			}
			st, exists := statusByID[dep]
			if !exists || st == TaskFailed {
				badDeps = append(badDeps, dep)
			}
		}
		if len(badDeps) > 0 {
			res, err := s.db.ExecContext(ctx, `
				UPDATE team_tasks SET status='failed', result=?, updated_at=?
				WHERE id=? AND status='open'`,
				fmt.Sprintf("blocked by failed/missing dependencies: %v", badDeps), now, t.ID)
			if err == nil {
				if aff, _ := res.RowsAffected(); aff > 0 {
					failed++
				}
			}
		}
	}
	return failed, nil
}

// ReleaseOwnerTasks releases any in_progress tasks held by ownerRunID back to open
// when that owner finishes/fails/cancels without completing them (prevents stranded tasks).
func (s *Store) ReleaseOwnerTasks(ctx context.Context, ownerRunID string) (int, error) {
	if ownerRunID == "" {
		return 0, nil
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE team_tasks SET status='open', owner_run_id='', updated_at=?
		WHERE owner_run_id=? AND status='in_progress'`,
		formatTime(time.Now().UTC()), ownerRunID)
	if err != nil {
		return 0, err
	}
	aff, _ := res.RowsAffected()
	return int(aff), nil
}

func (s *Store) ListUnblockedOpenTasks(ctx context.Context, rootRunID string) ([]TeamTask, error) {
	all, err := s.ListTeamTasks(ctx, rootRunID)
	if err != nil {
		return nil, err
	}
	doneSet := make(map[string]bool, len(all))
	for _, t := range all {
		if t.Status == TaskDone {
			doneSet[t.ID] = true
		}
	}
	var out []TeamTask
	for _, t := range all {
		if t.Status == TaskOpen && isTaskUnblocked(t, doneSet) {
			out = append(out, t)
		}
	}
	return out, nil
}

// MatchTaskAssignee returns true if assignee is empty (open pool) or matches peer by ID, label, or "lead".
func MatchTaskAssignee(assignee string, peer Run) bool {
	assignee = strings.TrimSpace(assignee)
	if assignee == "" {
		return true
	}
	if strings.EqualFold(assignee, peer.ID) {
		return true
	}
	if peer.Label != "" && strings.EqualFold(assignee, peer.Label) {
		return true
	}
	if peer.Depth == 0 && (strings.EqualFold(assignee, "lead") || strings.EqualFold(assignee, "root")) {
		return true
	}
	return false
}

// ClaimTeamTask atomically claims either a specific open unblocked task or the highest-priority
// open unblocked task in rootRunID eligible for ownerRunID. Returns (nil, nil) if none is available.
func (s *Store) ClaimTeamTask(ctx context.Context, rootRunID, ownerRunID, taskID string) (*TeamTask, error) {
	if rootRunID == "" || ownerRunID == "" {
		return nil, errors.New("root_run_id and owner_run_id are required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var (
		ownerRun Run
		hasOwner bool
	)
	if ownerRunID != "human" {
		if or, oerr := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, ownerRunID)); oerr == nil {
			ownerRun = or
			hasOwner = true
		}
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT `+teamTaskSelectCols+`
		FROM team_tasks WHERE root_run_id=? ORDER BY priority DESC, created_at ASC`, rootRunID)
	if err != nil {
		return nil, err
	}
	var all []TeamTask
	for rows.Next() {
		t, err := scanTeamTask(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, t)
	}
	rows.Close()

	doneSet := make(map[string]bool, len(all))
	for _, t := range all {
		if t.Status == TaskDone {
			doneSet[t.ID] = true
		}
	}

	var picked *TeamTask
	for i := range all {
		t := &all[i]
		if taskID != "" && t.ID != taskID {
			continue
		}
		if t.Status != TaskOpen {
			if taskID != "" {
				return nil, fmt.Errorf("task %s is already %s (owner=%s)", t.ID, t.Status, t.OwnerRunID)
			}
			continue
		}
		if !isTaskUnblocked(*t, doneSet) {
			if taskID != "" {
				return nil, fmt.Errorf("task %s is still blocked by incomplete dependencies: %v", t.ID, t.BlockedBy)
			}
			continue
		}
		if hasOwner && t.Assignee != "" && !MatchTaskAssignee(t.Assignee, ownerRun) {
			if taskID != "" {
				who := ownerRun.ID
				if ownerRun.Label != "" {
					who = ownerRun.Label
				}
				return nil, fmt.Errorf("task %s is assigned to %q (cannot be claimed by %q)", t.ID, t.Assignee, who)
			}
			continue
		}
		picked = t
		break
	}
	if picked == nil {
		if taskID != "" {
			return nil, ErrNotFound
		}
		return nil, nil
	}

	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx, `
		UPDATE team_tasks SET status=?, owner_run_id=?, updated_at=?
		WHERE id=? AND status='open'`, string(TaskInProgress), ownerRunID, formatTime(now), picked.ID)
	if err != nil {
		return nil, err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return nil, fmt.Errorf("task %s was claimed concurrently", picked.ID)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	picked.Status = TaskInProgress
	picked.OwnerRunID = ownerRunID
	picked.UpdatedAt = now
	return picked, nil
}

func (s *Store) CompleteTeamTask(ctx context.Context, taskID string, status TaskStatus, result string) (TeamTask, error) {
	if status != TaskDone && status != TaskFailed && status != TaskOpen {
		return TeamTask{}, fmt.Errorf("invalid task status %q", status)
	}
	now := time.Now().UTC()
	ownerClause := ""
	args := []any{string(status), result, formatTime(now)}
	if status == TaskOpen {
		ownerClause = ", owner_run_id=''"
	}
	args = append(args, taskID)
	res, err := s.db.ExecContext(ctx, `UPDATE team_tasks SET status=?, result=?, updated_at=?`+ownerClause+` WHERE id=?`, args...)
	if err != nil {
		return TeamTask{}, err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return TeamTask{}, ErrNotFound
	}
	return s.GetTeamTask(ctx, taskID)
}

func (s *Store) CountTeamTasksByStatus(ctx context.Context, rootRunID string) (openCnt, inProgCnt, doneCnt, failedCnt int) {
	rows, err := s.rdb.QueryContext(ctx, `SELECT status, COUNT(*) FROM team_tasks WHERE root_run_id=? GROUP BY status`, rootRunID)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var cnt int
		if err := rows.Scan(&st, &cnt); err == nil {
			switch TaskStatus(st) {
			case TaskOpen:
				openCnt = cnt
			case TaskInProgress:
				inProgCnt = cnt
			case TaskDone:
				doneCnt = cnt
			case TaskFailed:
				failedCnt = cnt
			}
		}
	}
	return
}

// ---------------- Recursive Peer Roster, Atomic Mailbox & Idle/Wake Lifecycle ----------------

// ListTeamPeers returns the root run and ALL descendants (depth 1, 2, ...) via recursive CTE.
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

// ResolveTeamPeer resolves a peer strictly within rootRunID's recursive team tree by run ID, label, or "lead".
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

// ListActiveTeamRoots returns root team runs that are not yet terminal.
func (s *Store) ListActiveTeamRoots(ctx context.Context) ([]Run, error) {
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT `+runSelectCols+` FROM runs
		WHERE depth=0 AND mode='team' AND status NOT IN ('done','failed','cancelled')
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

// PopUndeliveredMail atomically fetches & marks delivered unread mail for recipientRunID (used by `msg inbox --ack`).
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

// WakeIdleRunWithMail atomically verifies recipientRunID is still idle (and below maxTurns),
// pops its unread mailbox messages (provided at least one is not NoWake), builds the wake prompt,
// marks those messages delivered, and transitions recipientRunID idle -> pending in a single TX.
func (s *Store) WakeIdleRunWithMail(
	ctx context.Context,
	rootRunID, recipientRunID string,
	maxTurns, priority int,
	buildPrompt func(unread []Post) string,
) (int, error) {
	return s.WakeIdleRunWithMailFilter(ctx, rootRunID, recipientRunID, maxTurns, priority, nil, buildPrompt)
}

// WakeIdleRunWithMailFilter extends WakeIdleRunWithMail with an optional shouldWake predicate
// (used to batch/defer non-urgent Lead findings until active teammates settle, preventing O(N^2) wake storms).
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
	if r.Status != RunIdle || (maxTurns > 0 && len(r.Turns) >= maxTurns) {
		return 0, nil
	}

	unread, err := queryUnreadMailTx(ctx, tx, rootRunID, recipientRunID)
	if err != nil || len(unread) == 0 || !hasWakeTrigger(unread) {
		return 0, err
	}
	if shouldWake != nil && !shouldWake(unread) {
		return 0, nil
	}

	prompt := buildPrompt(unread)
	now := time.Now().UTC()
	r.Turns = append(r.Turns, RunTurn{
		Seq:       len(r.Turns) + 1,
		Prompt:    prompt,
		CreatedBy: "mailbox",
		CreatedAt: now,
	})
	if priority <= 0 {
		priority = 95
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE runs SET turns_json=?, status='pending', priority=?, claimed_by='', last_error='', updated_at=?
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

// WakeLeadQuiesced atomically verifies inside a single transaction that the entire recursive team
// is truly quiescent (zero active non-lead teammates, zero open/in_progress tasks, zero undelivered
// wake-worthy teammate mail), pops all remaining unread Lead mail, and wakes Lead into its single
// post-quiescence synthesis turn (`CreatedBy: "team-quiesced"`).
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
		return Run{}, fmt.Errorf("lead %s is %s, not idle", rootRunID, r.Status)
	}

	// Transactional quiescence guard 1: check recursive team peers inside tx.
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
			return Run{}, fmt.Errorf("team %s has active teammate %s (%s)", rootRunID, pr.ID, pr.Status)
		}
		if !pr.Status.IsTerminal() && (maxTurns <= 0 || len(pr.Turns) < maxTurns) {
			idlePeerIDs = append(idlePeerIDs, pr.ID)
		}
	}
	peerRows.Close()

	// Transactional quiescence guard 2: zero open/in_progress tasks.
	var unfinishedTasks int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM team_tasks WHERE root_run_id=? AND status IN ('open','in_progress')`, rootRunID).Scan(&unfinishedTasks); err != nil {
		return Run{}, err
	}
	if unfinishedTasks > 0 {
		return Run{}, fmt.Errorf("team %s still has %d unfinished tasks", rootRunID, unfinishedTasks)
	}

	// Transactional quiescence guard 3: zero wake-worthy unread mail for idle teammates.
	for _, pid := range idlePeerIDs {
		pUnread, uerr := queryUnreadMailTx(ctx, tx, rootRunID, pid)
		if uerr != nil {
			return Run{}, uerr
		}
		if hasWakeTrigger(pUnread) {
			return Run{}, fmt.Errorf("teammate %s has wakeable unread mail", pid)
		}
	}

	unread, err := queryUnreadMailTx(ctx, tx, rootRunID, rootRunID)
	if err != nil {
		return Run{}, err
	}
	prompt := buildPrompt(unread)
	now := time.Now().UTC()
	r.Turns = append(r.Turns, RunTurn{
		Seq:       len(r.Turns) + 1,
		Prompt:    prompt,
		CreatedBy: "team-quiesced",
		CreatedAt: now,
	})
	if priority <= 0 {
		priority = 90
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE runs SET turns_json=?, status='pending', priority=?, claimed_by='', last_error='', updated_at=?
		WHERE id=? AND status='idle'`,
		marshalJSON(r.Turns), priority, formatTime(now), rootRunID)
	if err != nil {
		return Run{}, err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return Run{}, fmt.Errorf("lead %s woke concurrently", rootRunID)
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

// HasUndeliveredTeamMail checks if any non-terminal peer below maxTurns still has wake-worthy unread mail.
func (s *Store) HasUndeliveredTeamMail(ctx context.Context, rootRunID string, maxTurns int) bool {
	return s.HasUndeliveredWakeableMail(ctx, rootRunID, maxTurns, false)
}

// HasUndeliveredWakeableMail checks if non-terminal peers (optionally excluding Lead so buffered
// Lead findings can be consumed atomically by WakeLeadQuiesced) have unread wake-worthy mail.
func (s *Store) HasUndeliveredWakeableMail(ctx context.Context, rootRunID string, maxTurns int, excludeLead bool) bool {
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
		if maxTurns > 0 && p.Status == RunIdle && len(p.Turns) >= maxTurns {
			continue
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

// PeekUndeliveredMail returns unread messages for recipientRunID without marking them delivered.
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

// WakeIdleRun atomically wakes an idle run into pending inside a single transaction.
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
		UPDATE runs SET turns_json=?, status='pending', priority=?, claimed_by='', last_error='', updated_at=?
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

// CloseTeam transitions members in rootRunID's recursive team tree cleanly to done.
//   - includeRunning=false (used by natural quiescence): ONLY closes status='idle' members,
//     so a freshly steered 'pending' root or woken peer is NEVER silently killed!
//   - includeRunning=true (used by explicit `ensemble team close` / UI close): closes 'idle',
//     'pending', and the running Lead itself so Lead calling `ensemble team close` mid-turn works.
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
