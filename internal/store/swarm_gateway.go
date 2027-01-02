// [INPUT]: 依赖同包 Store 写连接、runs.go 的 scanRun/runSelectCols、swarm_scale.go 的热池弹性扩编辅助、team_mail.go 的未读查询与唤醒源判定，以及标准库 context、database/sql、errors、fmt、strings、time
// [OUTPUT]: 导出 WakeSwarmGatewayWithHumanMail、SwarmFollowupOptions、PostSwarmFollowupWaveWithOptions 与 workerInheritedAgentModel，并提供蜂群种子任务解析与定向唤醒选择
// [POS]: internal/store 的 Swarm Gateway 人源邮件唤醒器、按需波次定向唤醒与自动扩容入口，以及工蜂引擎继承规则（全员统一默认 agy + gemini-4-neon-high，并隔离非 agy 引擎的 gemini 模型误配）
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// workerInheritedAgentModel resolves the agent/model a depth>0 worker inherits from its root.
// All agents default to agy + gemini-4-neon-high, so agy roots pass their agent/model directly
// to workers; non-agy roots (e.g. codex/claude) clear incompatible gemini-4-neon-* models.
func workerInheritedAgentModel(rootAgent, rootModel string) (string, string) {
	agent := strings.TrimSpace(rootAgent)
	model := strings.TrimSpace(rootModel)
	if agent == "" {
		return "", ""
	}
	if strings.EqualFold(agent, DefaultAgent) {
		return DefaultAgent, model
	}
	if strings.HasPrefix(strings.ToLower(model), "gemini-4-neon-") {
		model = ""
	}
	return agent, model
}

func extractSwarmSeedTasks(goal string, explicit []string) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, t := range explicit {
		add(t)
	}
	if len(out) > 0 {
		return out
	}
	var bullets []string
	for _, raw := range strings.Split(goal, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		trimmed := ""
		switch {
		case strings.HasPrefix(line, "- "):
			trimmed = strings.TrimSpace(line[2:])
		case strings.HasPrefix(line, "* "):
			trimmed = strings.TrimSpace(line[2:])
		case strings.HasPrefix(line, "• "):
			trimmed = strings.TrimSpace(strings.TrimPrefix(line, "• "))
		default:
			// Detect numbered bullets like "1. foo" or "2) bar".
			for i := 0; i < len(line) && i < 3; i++ {
				if line[i] >= '0' && line[i] <= '9' {
					continue
				}
				if i > 0 && (line[i] == '.' || line[i] == ')') && i+1 < len(line) && line[i+1] == ' ' {
					trimmed = strings.TrimSpace(line[i+2:])
				}
				break
			}
		}
		if trimmed != "" {
			bullets = append(bullets, trimmed)
		}
	}
	if len(bullets) >= 2 {
		for _, b := range bullets {
			add(b)
		}
	}
	return out
}

// WakeSwarmGatewayWithHumanMail wakes an idle Swarm Gateway ONLY for human/schedule-origin mail.
// Worker questions/broadcasts never wake the Gateway, and only consumed human mail is marked delivered.
func (s *Store) WakeSwarmGatewayWithHumanMail(
	ctx context.Context,
	rootRunID string,
	maxTurns, priority int,
	buildPrompt func(unread []Post) string,
) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	r, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, rootRunID))
	if err != nil {
		return 0, err
	}
	if r.Depth != 0 || r.Mode != RunModeSwarm || r.Status != RunIdle {
		return 0, nil
	}
	allUnread, err := queryUnreadMailTx(ctx, tx, rootRunID, rootRunID)
	if err != nil {
		return 0, err
	}
	var humanMail []Post
	for _, m := range allUnread {
		if !m.NoWake && isWaveResetActor(m.FromRun) {
			humanMail = append(humanMail, m)
		}
	}
	if len(humanMail) == 0 {
		return 0, nil
	}
	resetActor := waveResetSender(humanMail)
	if maxTurns > 0 && len(r.Turns) >= maxTurns && resetActor == "" {
		return 0, nil
	}
	prompt := buildPrompt(humanMail)
	now := time.Now().UTC()
	r.Turns = append(r.Turns, RunTurn{
		Seq:       len(r.Turns) + 1,
		Prompt:    prompt,
		CreatedBy: resetActor,
		CreatedAt: now,
	})
	if priority <= 0 {
		priority = 95
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE runs SET turns_json=?, status='pending', priority=?, claimed_by='', output='', last_error='', updated_at=?
		WHERE id=? AND status='idle'`,
		marshalJSON(r.Turns), priority, formatTime(now), rootRunID)
	if err != nil {
		return 0, err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return 0, nil
	}
	for i := range humanMail {
		updated := append(append([]string(nil), humanMail[i].DeliveredTo...), rootRunID)
		if _, err := tx.ExecContext(ctx, `UPDATE posts SET delivered_to_json=? WHERE seq=?`, marshalJSON(updated), humanMail[i].Seq); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(humanMail), nil
}

func hasFollowupBroadcast(unread []Post) bool {
	for _, m := range unread {
		if !m.NoWake && m.ToRun == "*" && m.Tag == "followup" {
			return true
		}
	}
	return false
}

// CloseTeamDescendants transitions descendant runs (excluding rootRunID itself) to done,
// allowing a running depth-0 Team Lead that invoked `ensemble team close` mid-turn to finish
// emitting its final synthesis before transitioning to done.
func (s *Store) CloseTeamDescendants(ctx context.Context, rootRunID string, includeRunning bool) (int, error) {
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
		WHERE id IN (SELECT id FROM team_tree) AND id<>? AND ` + statusFilter
	res, err := s.db.ExecContext(ctx, q, rootRunID, now, now, rootRunID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func effectiveSwarmPeerLimit(p Run, baseMax int) int {
	if baseMax <= 0 {
		return 0
	}
	if p.Depth > 0 && p.Mode == RunModeSwarm {
		for i := len(p.Turns) - 1; i >= 0; i-- {
			if p.Turns[i].CreatedBy == "followup-wave" {
				if prior := i; prior > 0 {
					return prior + baseMax
				}
				break
			}
		}
	}
	return baseMax
}

// SwarmFollowupOptions controls which warm workers a follow-up blackboard wave wakes or scales to.
//   - WakeWorkers > 0: elastic target K (clamped to 1..16): wakes warm workers first and spawns
//     new equal depth-1 peers up to K if the pool is smaller than K.
//   - WakeWorkers < 0: wake ALL existing terminal workers (explicit full-swarm broadcast).
//   - WakeWorkers == 0 (default):
//       * If TargetPeers is non-empty: wake ONLY those named/ID peers.
//       * If any worker is already non-terminal (mid-wave direct blackboard drop): wake 0 extra workers.
//       * Otherwise (settled): elastically scale to clamp(len(plannedTasks), 1, 16) — waking warm
//         workers first and spawning additional depth-1 peers if plannedTasks exceeds pool size.
type SwarmFollowupOptions struct {
	ExtraTasks     []string
	RequireSettled bool
	WakeWorkers    int
	TargetPeers    []string
}

type swarmWorkerCandidate struct {
	ID        string
	Label     string
	Status    RunStatus
	UpdatedAt time.Time
}

func matchSwarmPeerToken(w swarmWorkerCandidate, token string) bool {
	tok := strings.ToLower(strings.TrimSpace(token))
	if tok == "" {
		return false
	}
	if strings.ToLower(strings.TrimSpace(w.ID)) == tok {
		return true
	}
	label := strings.ToLower(strings.TrimSpace(w.Label))
	if label == "" {
		return false
	}
	if label == tok {
		return true
	}
	// Allow matching short peer prefix like "peer-6" against "peer-6 · ..." or "peer-6 (run_...)".
	for _, sep := range []string{" · ", " (", " - ", " "} {
		if idx := strings.Index(label, sep); idx > 0 && strings.TrimSpace(label[:idx]) == tok {
			return true
		}
	}
	return false
}

// selectSwarmWakeTargetsTx resolves which terminal workers to reopen, how many brand-new
// depth-1 peers to spawn for elastic scale-up (capped at MaxSwarmWorkers), and which remaining
// terminal workers must be suppressed in the followup post's delivered_to_json.
func selectSwarmWakeTargetsTx(ctx context.Context, tx *sql.Tx, rootID string, opts SwarmFollowupOptions, taskCount int) (all []swarmWorkerCandidate, wake []swarmWorkerCandidate, spawnNeed int, suppressIDs []string, err error) {
	all, active, terminal, err := querySwarmWorkersTx(ctx, tx, rootID)
	if err != nil {
		return nil, nil, 0, nil, err
	}

	selected := make(map[string]bool)
	// Explicit peer targeting (--peers) is validated against all known swarm workers.
	var targetTokens []string
	for _, raw := range opts.TargetPeers {
		for _, part := range strings.Split(raw, ",") {
			if p := strings.TrimSpace(part); p != "" {
				targetTokens = append(targetTokens, p)
			}
		}
	}
	for _, tok := range targetTokens {
		matched := false
		for _, w := range all {
			if matchSwarmPeerToken(w, tok) {
				matched = true
				if w.Status.IsTerminal() && !selected[w.ID] {
					selected[w.ID] = true
					wake = append(wake, w)
				}
			}
		}
		if !matched {
			return nil, nil, 0, nil, fmt.Errorf("unknown swarm peer %q", tok)
		}
	}

	room := max(0, MaxSwarmWorkers-len(all))
	switch {
	case opts.WakeWorkers < 0:
		for _, w := range terminal {
			if !selected[w.ID] {
				selected[w.ID] = true
				wake = append(wake, w)
			}
		}
	case opts.WakeWorkers > 0:
		desired := min(opts.WakeWorkers, MaxSwarmWorkers)
		for _, w := range terminal {
			if len(active)+len(wake) >= desired {
				break
			}
			if !selected[w.ID] {
				selected[w.ID] = true
				wake = append(wake, w)
			}
		}
		if deficit := desired - (len(active) + len(wake)); deficit > 0 {
			spawnNeed = min(deficit, room)
		}
	default: // WakeWorkers == 0 (auto: unified backlog-driven elasticity for both settled & mid-wave)
		if len(targetTokens) == 0 {
			if len(active) == 0 {
				desired := taskCount
				if desired <= 0 {
					desired = 1
				}
				if desired > MaxSwarmWorkers {
					desired = MaxSwarmWorkers
				}
				for _, w := range terminal {
					if len(wake) >= desired {
						break
					}
					selected[w.ID] = true
					wake = append(wake, w)
				}
				if deficit := desired - len(wake); deficit > 0 {
					spawnNeed = min(deficit, room)
				}
			} else {
				var existingOpen int
				_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM team_tasks WHERE root_run_id=? AND status='open'`, rootID).Scan(&existingOpen)
				freeOrStarting := 0
				for _, w := range active {
					if w.Status == RunIdle || w.Status == RunPending {
						freeOrStarting++
					}
				}
				backlog := existingOpen + max(0, taskCount)
				if need := backlog - freeOrStarting; need > 0 {
					for _, w := range terminal {
						if len(wake) >= need {
							break
						}
						selected[w.ID] = true
						wake = append(wake, w)
					}
					if deficit := need - len(wake); deficit > 0 {
						spawnNeed = min(deficit, room)
					}
				}
			}
		}
	}

	for _, w := range terminal {
		if !selected[w.ID] {
			suppressIDs = append(suppressIDs, w.ID)
		}
	}
	return all, wake, spawnNeed, suppressIDs, nil
}

// PostSwarmFollowupWaveWithOptions atomically posts high-priority (90) follow-up task(s) + a
// blackboard broadcast (`tag=followup`) and selectively reopens the evaluated subset of warm
// terminal workers to `idle` (pre-marking unselected sleeping workers in delivered_to_json so they
// remain asleep at 0 tokens and are never spuriously woken in future waves).
func (s *Store) PostSwarmFollowupWaveWithOptions(ctx context.Context, id, actor, message string, opts SwarmFollowupOptions) (Run, []TeamTask, []Run, error) {
	message = strings.TrimSpace(message)
	cleanTasks := extractSwarmSeedTasks("", opts.ExtraTasks)
	if message == "" && len(cleanTasks) > 0 {
		message = strings.Join(cleanTasks, "\n")
	}
	if message == "" {
		return Run{}, nil, nil, errors.New("steer message is required")
	}
	if strings.TrimSpace(actor) == "" {
		actor = "human"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rootID, err := resolveRootRunIDTx(ctx, tx, id)
	if err != nil {
		return Run{}, nil, nil, err
	}
	root, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, rootID))
	if err != nil {
		return Run{}, nil, nil, err
	}
	if root.Depth != 0 || root.Mode != RunModeSwarm {
		return Run{}, nil, nil, fmt.Errorf("run %s is not a swarm root", rootID)
	}
	var workerCnt int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE parent_run_id=? AND depth>0`, root.ID).Scan(&workerCnt); err != nil {
		return Run{}, nil, nil, err
	}
	if opts.RequireSettled {
		if workerCnt == 0 {
			return Run{}, nil, nil, ErrSwarmNoWorkers
		}
		var nonTerminalWorkers int
		if err := tx.QueryRowContext(ctx, `
			WITH RECURSIVE team_tree(id) AS (
				SELECT ?
				UNION ALL
				SELECT r.id FROM runs r JOIN team_tree t ON r.parent_run_id = t.id
			)
			SELECT COUNT(*) FROM runs
			WHERE id IN (SELECT id FROM team_tree) AND id<>? AND status NOT IN ('done','failed','cancelled')`,
			root.ID, root.ID).Scan(&nonTerminalWorkers); err != nil {
			return Run{}, nil, nil, err
		}
		var unfinishedTasks int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM team_tasks WHERE root_run_id=? AND status IN ('open','in_progress')`, root.ID).Scan(&unfinishedTasks); err != nil {
			return Run{}, nil, nil, err
		}
		if nonTerminalWorkers > 0 || unfinishedTasks > 0 {
			return Run{}, nil, nil, fmt.Errorf("%w: non_terminal_workers=%d unfinished_tasks=%d", ErrSwarmWorkersActive, nonTerminalWorkers, unfinishedTasks)
		}
	}
	if _, err := tx.ExecContext(ctx, `
		WITH RECURSIVE family(id) AS (
			SELECT ?
			UNION ALL
			SELECT r.id FROM runs r JOIN family f ON r.parent_run_id = f.id
		)
		UPDATE runs SET archived_at='' WHERE id IN (SELECT id FROM family) AND archived_at <> ''`, root.ID); err != nil {
		return Run{}, nil, nil, err
	}
	root.ArchivedAt = nil
	if workerCnt == 0 {
		var updated Run
		if root.Status == RunIdle || root.Status.IsTerminal() {
			updated, err = steerRunTx(ctx, tx, root, actor, message)
			if err != nil {
				return Run{}, nil, nil, err
			}
		} else {
			if err := queueUrgentLeadMailTx(ctx, tx, root, actor, message); err != nil {
				return Run{}, nil, nil, err
			}
			updated = root
		}
		if err := tx.Commit(); err != nil {
			return Run{}, nil, nil, err
		}
		return updated, nil, nil, nil
	}

	// Predict how many tasks will be created so auto wake count matches task cardinality.
	plannedTasks := cleanTasks
	if len(plannedTasks) == 0 {
		if bullets := extractSwarmSeedTasks(message, nil); len(bullets) >= 2 {
			plannedTasks = bullets
		} else {
			plannedTasks = []string{message}
		}
	}
	allWorkers, wakeTargets, spawnNeed, suppressIDs, err := selectSwarmWakeTargetsTx(ctx, tx, root.ID, opts, len(plannedTasks))
	if err != nil {
		return Run{}, nil, nil, err
	}
	nowStr := formatTime(time.Now().UTC())
	var spawnedRuns []Run
	if spawnNeed > 0 {
		startIdx := nextSwarmPeerIndex(allWorkers)
		spawnedRuns, err = spawnExtraSwarmWorkersTx(ctx, tx, root, actor, spawnNeed, startIdx, len(allWorkers)+spawnNeed, nowStr)
		if err != nil {
			return Run{}, nil, nil, err
		}
		newIDs := make([]string, 0, len(spawnedRuns))
		for _, sw := range spawnedRuns {
			newIDs = append(newIDs, sw.ID)
			suppressIDs = append(suppressIDs, sw.ID)
		}
		if err := suppressExistingFollowupsForNewPeersTx(ctx, tx, root.ID, newIDs); err != nil {
			return Run{}, nil, nil, err
		}
	}
	createdTasks, err := insertSwarmBlackboardTaskTx(ctx, tx, root, actor, message, cleanTasks, 90, "followup", suppressIDs)
	if err != nil {
		return Run{}, nil, nil, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE runs SET status='idle', finished_at='', last_error='', claimed_by='', updated_at=?
		WHERE id=? AND status IN ('done','failed','cancelled')`, nowStr, root.ID); err != nil {
		return Run{}, nil, nil, err
	}
	wokenRuns := make([]Run, 0, len(wakeTargets)+len(spawnedRuns))
	for _, target := range wakeTargets {
		res, err := tx.ExecContext(ctx, `
			UPDATE runs SET status='idle', finished_at='', last_error='', claimed_by='', updated_at=?
			WHERE id=? AND status IN ('done','failed','cancelled')`, nowStr, target.ID)
		if err != nil {
			return Run{}, nil, nil, err
		}
		if aff, _ := res.RowsAffected(); aff > 0 {
			w, rerr := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, target.ID))
			if rerr == nil {
				wokenRuns = append(wokenRuns, w)
			}
		}
	}
	wokenRuns = append(wokenRuns, spawnedRuns...)
	updated, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, root.ID))
	if err != nil {
		return Run{}, nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return Run{}, nil, nil, err
	}
	return updated, createdTasks, wokenRuns, nil
}
