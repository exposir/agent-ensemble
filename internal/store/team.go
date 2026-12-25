// [INPUT]: 依赖同包 Store（db/rdb 双池）、runs.go 的 scanRun 与 types.go 中的 TeamTask / TaskStatus
// [OUTPUT]: 导出共享任务池 DAG 操作（CreateTeamTask、GetTeamTask、ListTeamTasks、FailUnsatisfiableTasks、ReleaseOwnerTasks、ClaimTeamTask、CompleteTeamTask、IsAssigneeDead）
// [POS]: internal/store 的团队任务池存储层，支撑 `blocked_by` 依赖解锁、指派活性校验与无饥饿原子认领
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

// IsAssigneeDead reports true only when at least one peer matching assignee exists in peers
// and every matching peer has already reached a terminal state (failed/cancelled/done), allowing
// replacement teammates (e.g. verifier-2) to claim the orphaned task without breaking pre-spawn affinity.
func IsAssigneeDead(assignee string, peers []Run) bool {
	assignee = strings.TrimSpace(assignee)
	if assignee == "" {
		return false
	}
	matched := false
	for _, p := range peers {
		if MatchTaskAssignee(assignee, p) {
			matched = true
			if !p.Status.IsTerminal() {
				return false
			}
		}
	}
	return matched
}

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

	var (
		teamPeersLoaded bool
		teamPeers       []Run
	)
	loadTeamPeers := func() []Run {
		if teamPeersLoaded {
			return teamPeers
		}
		teamPeersLoaded = true
		pRows, perr := tx.QueryContext(ctx, `
			WITH RECURSIVE team_tree(id) AS (
				SELECT ?
				UNION ALL
				SELECT r.id FROM runs r JOIN team_tree t ON r.parent_run_id = t.id
			)
			SELECT `+runSelectCols+` FROM runs WHERE id IN (SELECT id FROM team_tree)`, rootRunID)
		if perr != nil {
			return nil
		}
		defer pRows.Close()
		for pRows.Next() {
			if pr, serr := scanRun(pRows); serr == nil {
				teamPeers = append(teamPeers, pr)
			}
		}
		return teamPeers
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
		if hasOwner && t.Assignee != "" && !MatchTaskAssignee(t.Assignee, ownerRun) && !IsAssigneeDead(t.Assignee, loadTeamPeers()) {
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
