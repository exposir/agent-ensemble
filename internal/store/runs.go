// [INPUT]: 依赖同包 Store（db/rdb 双池）与 types.go 中的 Run / RunTurn / RunStatus 领域模型
// [OUTPUT]: 导出 Run 生命周期方法（CreateRun、GetRun、ListRuns、CompactRunForOverview、ClaimNextRun*、RequeueRateLimitedRun、SteerRun*、UpdateRunMetrics、SetRunClaudeSessionID、ListTerminalRunsForGC 等）
// [POS]: internal/store 的会话与多轮状态机存储层，支撑并发抢占调度、崩溃自愈、Claude 会话续传标识与概览摘要压缩
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (s *Store) CreateRun(ctx context.Context, r Run) (Run, error) {
	return insertRunExec(ctx, s.db, r)
}

func insertRunExec(ctx context.Context, exec sqlExecer, r Run) (Run, error) {
	if r.ProjectID == "" {
		return Run{}, errors.New("run project_id is required")
	}
	if strings.TrimSpace(r.Goal) == "" {
		return Run{}, errors.New("run goal is required")
	}
	now := time.Now().UTC()
	if r.ID == "" {
		r.ID = NewID("run")
	}
	if r.Status == "" {
		r.Status = RunPending
	}
	if r.Priority == 0 {
		if r.Depth > 0 {
			r.Priority = 70
		} else {
			r.Priority = 50
		}
	}
	if r.Mode == "" {
		if r.Depth == 0 {
			r.Mode = RunModeTeam
		} else {
			r.Mode = RunModeSolo
		}
	}
	// Normalize AgentCLI & Model: root runs persist the default agy/gemini-4-neon-high tier
	// explicitly so UI chips and historical rows stay self-describing; workers infer explicit
	// model families, fill DefaultModel when agent is explicitly agy, and otherwise leave empty
	// so project/global defaults (agy + gemini-4-neon-high) resolve cleanly at run time.
	r.AgentCLI = strings.TrimSpace(r.AgentCLI)
	r.Model = strings.TrimSpace(r.Model)
	if r.AgentCLI == "" {
		lm := strings.ToLower(r.Model)
		switch {
		case strings.HasPrefix(lm, "group/deepseek") || lm == "deepseek1214" || lm == "deepseek-flash-1214" || strings.HasPrefix(lm, "claude-"):
			r.AgentCLI = "claude"
		case strings.HasPrefix(lm, "gpt-"):
			r.AgentCLI = "codex"
		case strings.HasPrefix(lm, "gemini-"):
			r.AgentCLI = DefaultAgent
		case r.Depth == 0:
			r.AgentCLI = DefaultRootAgent
			if r.Model == "" {
				r.Model = DefaultRootModel
			}
		}
	} else if strings.EqualFold(r.AgentCLI, DefaultAgent) && r.Model == "" {
		r.Model = DefaultModel
	}
	if r.CreatedBy == "" {
		r.CreatedBy = "human"
	}
	r.CreatedAt = now
	r.UpdatedAt = now
	if len(r.Turns) == 0 {
		r.Turns = []RunTurn{{
			Seq:       1,
			Prompt:    r.Goal,
			CreatedBy: r.CreatedBy,
			CreatedAt: now,
		}}
	}

	archivedAt := ""
	if r.ArchivedAt != nil {
		archivedAt = formatTime(*r.ArchivedAt)
	}
	_, err := exec.ExecContext(ctx, `
		INSERT INTO runs(id, project_id, parent_run_id, depth, mode, label, goal, turns_json, sandbox_mode, agent_cli, model, status, priority, claimed_by, worktree_path, branch_name, verify_cmd, depends_on_json, output, last_error, cost_usd, input_tokens, output_tokens, duration_ms, created_by, started_at, finished_at, created_at, updated_at, archived_at, claude_session_id)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.ProjectID, r.ParentRunID, r.Depth, string(r.Mode), r.Label, r.Goal, marshalJSON(r.Turns), string(r.SandboxMode),
		r.AgentCLI, r.Model, string(r.Status), r.Priority, r.ClaimedBy, r.WorktreePath,
		r.BranchName, r.VerifyCmd, marshalJSON(r.DependsOn), r.Output, r.LastError,
		r.CostUSD, r.InputTokens, r.OutputTokens, r.DurationMS, r.CreatedBy, "", "", formatTime(r.CreatedAt), formatTime(r.UpdatedAt),
		archivedAt, r.ClaudeSessionID,
	)
	return r, err
}

const runSelectCols = `id, project_id, parent_run_id, depth, mode, label, goal, turns_json, sandbox_mode, agent_cli, model, status, priority, claimed_by, worktree_path, branch_name, verify_cmd, depends_on_json, output, last_error, cost_usd, input_tokens, output_tokens, duration_ms, created_by, started_at, finished_at, created_at, updated_at, archived_at, claude_session_id`

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var r Run
	var runMode, turnsJSON, mode, status, depsJSON, started, finished, cr, up, archived string
	if err := row.Scan(
		&r.ID, &r.ProjectID, &r.ParentRunID, &r.Depth, &runMode, &r.Label, &r.Goal, &turnsJSON, &mode,
		&r.AgentCLI, &r.Model, &status, &r.Priority, &r.ClaimedBy, &r.WorktreePath,
		&r.BranchName, &r.VerifyCmd, &depsJSON, &r.Output, &r.LastError,
		&r.CostUSD, &r.InputTokens, &r.OutputTokens, &r.DurationMS, &r.CreatedBy, &started, &finished, &cr, &up, &archived, &r.ClaudeSessionID,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Run{}, ErrNotFound
		}
		return Run{}, err
	}
	r.Mode = RunMode(runMode)
	if r.Mode == "" {
		if r.Depth == 0 {
			r.Mode = RunModeTeam
		} else {
			r.Mode = RunModeSolo
		}
	}
	r.SandboxMode = SandboxMode(mode)
	r.Status = RunStatus(status)
	r.DependsOn = unmarshalStringSlice(depsJSON)
	if started != "" {
		t := parseTime(started)
		r.StartedAt = &t
	}
	if finished != "" {
		t := parseTime(finished)
		r.FinishedAt = &t
	}
	if archived != "" {
		t := parseTime(archived)
		r.ArchivedAt = &t
	}
	r.CreatedAt = parseTime(cr)
	r.UpdatedAt = parseTime(up)
	if turnsJSON != "" && turnsJSON != "null" {
		_ = json.Unmarshal([]byte(turnsJSON), &r.Turns)
	}
	if len(r.Turns) == 0 && r.Goal != "" {
		r.Turns = []RunTurn{{
			Seq:          1,
			Prompt:       r.Goal,
			CreatedBy:    r.CreatedBy,
			Output:       r.Output,
			Error:        r.LastError,
			CostUSD:      r.CostUSD,
			InputTokens:  r.InputTokens,
			OutputTokens: r.OutputTokens,
			DurationMS:   r.DurationMS,
			CreatedAt:    r.CreatedAt,
			FinishedAt:   r.FinishedAt,
		}}
	}
	return r, nil
}

func clipUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

func CompactRunForOverview(r Run) Run {
	r.Goal = clipUTF8(r.Goal, 320)
	r.Output = clipUTF8(r.Output, 360)
	r.LastError = clipUTF8(r.LastError, 320)
	if len(r.Turns) > 0 {
		slim := make([]RunTurn, len(r.Turns))
		for i, t := range r.Turns {
			t.Prompt = clipUTF8(t.Prompt, 200)
			t.Output = clipUTF8(t.Output, 240)
			t.Error = clipUTF8(t.Error, 200)
			slim[i] = t
		}
		r.Turns = slim
	}
	return r
}

func (s *Store) GetRun(ctx context.Context, id string) (Run, error) {
	row := s.rdb.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, id)
	return scanRun(row)
}

func (s *Store) ListRuns(ctx context.Context, projectID string, status RunStatus, limit int) ([]Run, error) {
	if limit <= 0 {
		limit = 80
	}
	clauses := []string{"(archived_at IS NULL OR archived_at = '')"}
	var args []any
	if projectID != "" {
		clauses = append(clauses, "project_id=?")
		args = append(args, projectID)
	}
	if status != "" {
		clauses = append(clauses, "status=?")
		args = append(args, string(status))
	}
	q := `SELECT ` + runSelectCols + ` FROM runs WHERE ` + strings.Join(clauses, " AND ")
	q += " ORDER BY created_at DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.rdb.QueryContext(ctx, q, args...)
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

func (s *Store) ClaimNextRun(ctx context.Context, workerID string) (*Run, error) {
	return s.ClaimNextRunExcluding(ctx, workerID, nil)
}

func (s *Store) ClaimNextRunExcluding(ctx context.Context, workerID string, excludeIDs []string) (*Run, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT r.id, r.project_id, r.parent_run_id, r.depth, r.mode, r.label, r.goal, r.turns_json, r.sandbox_mode, r.agent_cli, r.model, r.status, r.priority, r.claimed_by, r.worktree_path, r.branch_name, r.verify_cmd, r.depends_on_json, r.output, r.last_error, r.cost_usd, r.input_tokens, r.output_tokens, r.duration_ms, r.created_by, r.started_at, r.finished_at, r.created_at, r.updated_at, r.archived_at, r.claude_session_id
		FROM runs r
		JOIN projects p ON p.id = r.project_id
		WHERE r.status = 'pending'
		  AND (r.archived_at IS NULL OR r.archived_at = '')
		  AND (
		    SELECT COUNT(*) FROM runs a
		    WHERE a.project_id = r.project_id
		      AND a.status IN ('claimed','running','waiting_approval','verifying')
		  ) < p.max_parallel
		ORDER BY r.priority DESC, r.depth DESC, r.created_at ASC`)
	if err != nil {
		return nil, err
	}
	var cands []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, r)
	}
	rows.Close()

	mutatedFailures := false
	for _, c := range cands {
		if len(excludeIDs) > 0 && slices.Contains(excludeIDs, c.ID) {
			continue
		}
		ready := true
		var badDep string
		for _, depID := range c.DependsOn {
			if depID == "" {
				continue
			}
			var st string
			err := tx.QueryRowContext(ctx, `SELECT status FROM runs WHERE id=?`, depID).Scan(&st)
			if err != nil {
				ready = false
				badDep = fmt.Sprintf("missing dependency %s", depID)
				break
			}
			if st == string(RunFailed) || st == string(RunCancelled) {
				ready = false
				badDep = fmt.Sprintf("dependency %s %s", depID, st)
				break
			}
			if st != string(RunDone) && st != string(RunIdle) {
				ready = false
				break
			}
		}
		if badDep != "" {
			nowStr := formatTime(time.Now().UTC())
			_, _ = tx.ExecContext(ctx, `
				UPDATE runs SET status='failed', last_error=?, finished_at=?, updated_at=?
				WHERE id=? AND status='pending'`,
				"blocked by "+badDep, nowStr, nowStr, c.ID)
			mutatedFailures = true
			continue
		}
		if !ready {
			continue
		}
		now := time.Now().UTC()
		res, err := tx.ExecContext(ctx, `
			UPDATE runs SET status='claimed', claimed_by=?, started_at=CASE WHEN started_at='' THEN ? ELSE started_at END, updated_at=?
			WHERE id=? AND status='pending'`, workerID, formatTime(now), formatTime(now), c.ID)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			if err := tx.Commit(); err != nil {
				return nil, err
			}
			c.Status = RunClaimed
			c.ClaimedBy = workerID
			c.StartedAt = &now
			c.UpdatedAt = now
			return &c, nil
		}
	}
	if mutatedFailures {
		_ = tx.Commit()
	}
	return nil, nil
}

func (s *Store) UpdateRunStatus(ctx context.Context, id string, status RunStatus, worktree, branch, output, lastErr string, costUSD float64, durMS int64) error {
	return s.UpdateRunMetrics(ctx, id, status, worktree, branch, output, lastErr, costUSD, 0, 0, durMS)
}

func (s *Store) ListRunsByStatus(ctx context.Context, status RunStatus) ([]Run, error) {
	rows, err := s.rdb.QueryContext(ctx,
		`SELECT `+runSelectCols+` FROM runs WHERE status=? ORDER BY updated_at ASC`, string(status))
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

func (s *Store) RecoverInterruptedRuns(ctx context.Context) (int, error) {
	return s.RecoverInterruptedRunsExcluding(ctx, nil)
}

func (s *Store) RecoverInterruptedRunsExcluding(ctx context.Context, keepIDs []string) (int, error) {
	now := formatTime(time.Now().UTC())
	q := `
		UPDATE runs SET status='pending', claimed_by='', updated_at=?
		WHERE (status IN ('claimed','running','verifying')
		   OR (status='waiting_approval' AND NOT EXISTS (
		       SELECT 1 FROM approvals a WHERE a.run_id = runs.id AND a.status='pending'
		   )))`
	args := []any{now}
	if len(keepIDs) > 0 {
		holders := make([]string, len(keepIDs))
		for i, id := range keepIDs {
			holders[i] = "?"
			args = append(args, id)
		}
		q += ` AND id NOT IN (` + strings.Join(holders, ",") + `)`
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *Store) SetRunClaudeSessionID(ctx context.Context, id, sessionID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE runs SET claude_session_id=? WHERE id=?`, strings.TrimSpace(sessionID), id)
	return err
}

func (s *Store) ListTerminalRunsForGC(ctx context.Context, projectID string) ([]Run, error) {
	clauses := []string{"status IN ('done','failed','cancelled')"}
	var args []any
	if projectID != "" {
		clauses = append(clauses, "project_id=?")
		args = append(args, projectID)
	}
	q := `SELECT ` + runSelectCols + ` FROM runs WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY updated_at ASC`
	rows, err := s.rdb.QueryContext(ctx, q, args...)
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

// RequeueRateLimitedRun suspends an active rate-limited turn back to 'pending' while preserving
// its isolated worktree, branch, and current unfinished RunTurn so the next attempt resumes warm.
func (s *Store) RequeueRateLimitedRun(ctx context.Context, id, worktree, branch, backoffNote string, costUSD float64, inTok, outTok, durMS int64) (bool, error) {
	now := formatTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `
		UPDATE runs
		SET status='pending',
		    claimed_by='',
		    worktree_path=CASE WHEN ?<>'' THEN ? ELSE worktree_path END,
		    branch_name=CASE WHEN ?<>'' THEN ? ELSE branch_name END,
		    last_error=?,
		    cost_usd=cost_usd+?,
		    input_tokens=input_tokens+?,
		    output_tokens=output_tokens+?,
		    duration_ms=duration_ms+?,
		    updated_at=?
		WHERE id=? AND status NOT IN ('done','failed','cancelled')`,
		worktree, worktree,
		branch, branch,
		backoffNote,
		costUSD, inTok, outTok, durMS,
		now, id,
	)
	if err != nil {
		return false, err
	}
	aff, _ := res.RowsAffected()
	return aff > 0, nil
}

func (s *Store) ResolveRootRunID(ctx context.Context, runID string) string {
	cur := strings.TrimSpace(runID)
	for hop := 0; hop < 8 && cur != ""; hop++ {
		var parent string
		if err := s.rdb.QueryRowContext(ctx, `SELECT parent_run_id FROM runs WHERE id=?`, cur).Scan(&parent); err != nil {
			return cur
		}
		if parent == "" {
			return cur
		}
		cur = parent
	}
	return cur
}

func (s *Store) CountChildRuns(ctx context.Context, parentRunID string) int {
	var n int
	_ = s.rdb.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE parent_run_id=?`, parentRunID).Scan(&n)
	return n
}

func (s *Store) HasDecisionPost(ctx context.Context, rootRunID string) bool {
	var n int
	_ = s.rdb.QueryRowContext(ctx, `SELECT COUNT(*) FROM posts WHERE root_run_id=? AND kind='decision'`, rootRunID).Scan(&n)
	return n > 0
}

func (s *Store) SteerRun(ctx context.Context, id, message string) (Run, error) {
	return s.SteerRunByActor(ctx, id, "human", message)
}

func (s *Store) SteerRunByActor(ctx context.Context, id, actor, message string) (Run, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return Run{}, errors.New("steer message is required")
	}
	if actor == "" {
		actor = "human"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, err
	}
	defer func() { _ = tx.Rollback() }()

	r, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, id))
	if err != nil {
		return Run{}, err
	}
	out, err := steerRunTx(ctx, tx, r, actor, message)
	if err != nil {
		return Run{}, err
	}
	if err := tx.Commit(); err != nil {
		return Run{}, err
	}
	return out, nil
}

func steerRunTx(ctx context.Context, tx *sql.Tx, r Run, actor, message string) (Run, error) {
	if !r.Status.IsTerminal() && r.Status != RunIdle {
		return Run{}, fmt.Errorf("cannot steer run %s while status is %s (wait or cancel first)", r.ID, r.Status)
	}
	origStatus := r.Status
	now := time.Now().UTC()
	if r.ArchivedAt != nil {
		if err := unarchiveFamilyTx(ctx, tx, r.ID); err != nil {
			return Run{}, err
		}
		r.ArchivedAt = nil
	}
	nextTurn := RunTurn{
		Seq:       len(r.Turns) + 1,
		Prompt:    message,
		CreatedBy: actor,
		CreatedAt: now,
	}
	r.Turns = append(r.Turns, nextTurn)
	prio := 90
	if r.Depth > 0 || (r.Depth == 0 && r.Mode == RunModeSwarm) {
		prio = 95
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE runs SET turns_json=?, status='pending', priority=?, claimed_by='', output='', last_error='', finished_at='', updated_at=?
		WHERE id=? AND status=?`, marshalJSON(r.Turns), prio, formatTime(now), r.ID, string(origStatus))
	if err != nil {
		return Run{}, err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return Run{}, fmt.Errorf("run %s state changed concurrently during steer", r.ID)
	}
	r.Output = ""
	r.Status = RunPending
	r.Priority = prio
	r.ClaimedBy = ""
	r.LastError = ""
	r.FinishedAt = nil
	r.UpdatedAt = now
	r.ArchivedAt = nil
	return r, nil
}

func (s *Store) ClearRunWorktree(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE runs SET worktree_path='', updated_at=? WHERE id=?`, formatTime(time.Now().UTC()), id)
	return err
}

func (s *Store) ClearWorktreeByPath(ctx context.Context, workDir string) error {
	if strings.TrimSpace(workDir) == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE runs SET worktree_path='', updated_at=? WHERE worktree_path=?`, formatTime(time.Now().UTC()), workDir)
	return err
}

// ResolveRunWorktree returns the effective (worktreePath, branchName) for a run.
// For virtual 0-Lead swarm anchors (or team roots without a direct worktree path),
// it resolves the shared team worktree (`ensemble/<root_id>`) from peer runs.
func (s *Store) ResolveRunWorktree(ctx context.Context, r Run) (string, string) {
	if strings.TrimSpace(r.WorktreePath) != "" || r.Depth != 0 {
		return r.WorktreePath, r.BranchName
	}
	peers, err := s.ListTeamPeers(ctx, r.ID)
	if err != nil {
		return r.WorktreePath, r.BranchName
	}
	expectedBranch := "ensemble/" + r.ID
	var fallbackWD, fallbackBr string
	for _, p := range peers {
		if p.ID == r.ID || strings.TrimSpace(p.WorktreePath) == "" {
			continue
		}
		if p.BranchName == expectedBranch {
			return p.WorktreePath, p.BranchName
		}
		if fallbackWD == "" {
			fallbackWD, fallbackBr = p.WorktreePath, p.BranchName
		}
	}
	return fallbackWD, fallbackBr
}

func (s *Store) SetRunPriority(ctx context.Context, id string, priority int) (Run, error) {
	if priority < 0 {
		priority = 0
	}
	if priority > 1000 {
		priority = 1000
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE runs SET priority=?, updated_at=? WHERE id=?`, priority, formatTime(time.Now().UTC()), id); err != nil {
		return Run{}, err
	}
	return s.GetRun(ctx, id)
}

// RenameRun updates a run's display label without modifying updated_at so timeline ordering stays stable.
func (s *Store) RenameRun(ctx context.Context, id, label string) (Run, error) {
	cleaned := strings.ReplaceAll(label, "\r\n", " ")
	cleaned = strings.ReplaceAll(cleaned, "\n", " ")
	cleaned = strings.ReplaceAll(cleaned, "\r", " ")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return Run{}, errors.New("label is required")
	}
	if runes := []rune(cleaned); len(runes) > 160 {
		cleaned = strings.TrimSpace(string(runes[:160]))
	}
	res, err := s.db.ExecContext(ctx, `UPDATE runs SET label=? WHERE id=?`, cleaned, id)
	if err != nil {
		return Run{}, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Run{}, err
	}
	if affected == 0 {
		return Run{}, ErrNotFound
	}
	return s.GetRun(ctx, id)
}

func (s *Store) UpdateRunMetrics(ctx context.Context, id string, status RunStatus, worktree, branch, output, lastErr string, costUSD float64, inTok, outTok, durMS int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := updateRunMetricsTx(ctx, tx, id, status, worktree, branch, output, lastErr, costUSD, inTok, outTok, durMS); err != nil {
		return err
	}
	return tx.Commit()
}

func updateRunMetricsTx(ctx context.Context, tx *sql.Tx, id string, status RunStatus, worktree, branch, output, lastErr string, costUSD float64, inTok, outTok, durMS int64) error {
	cur, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, id))
	if err != nil {
		return err
	}
	if cur.Status == RunCancelled && status != RunCancelled {
		status = RunCancelled
		if lastErr == "" || strings.Contains(lastErr, "context canceled") || strings.Contains(lastErr, "signal: killed") {
			lastErr = cur.LastError
		}
	} else if cur.Status == RunDone && status != RunDone {
		status = RunDone
		lastErr = cur.LastError
	}

	nowTime := time.Now().UTC()
	now := formatTime(nowTime)
	fin := ""
	if status.IsTerminal() {
		fin = now
	}

	turns := cur.Turns
	if len(turns) == 0 {
		turns = []RunTurn{{
			Seq:       1,
			Prompt:    cur.Goal,
			CreatedBy: cur.CreatedBy,
			CreatedAt: cur.CreatedAt,
		}}
	}
	last := &turns[len(turns)-1]
	if output != "" {
		last.Output = output
	}
	last.Error = lastErr
	last.CostUSD += costUSD
	last.InputTokens += inTok
	last.OutputTokens += outTok
	if durMS > 0 {
		last.DurationMS = durMS
	}
	if status.IsTerminal() || status == RunIdle {
		last.FinishedAt = &nowTime
	}

	var totalDur int64
	for _, t := range turns {
		totalDur += t.DurationMS
	}
	if totalDur == 0 && cur.DurationMS > 0 {
		totalDur = cur.DurationMS
	}

	_, err = tx.ExecContext(ctx, `
		UPDATE runs
		SET status=?,
		    turns_json=?,
		    worktree_path=CASE WHEN ?<>'' THEN ? ELSE worktree_path END,
		    branch_name=CASE WHEN ?<>'' THEN ? ELSE branch_name END,
		    output=CASE WHEN ?<>'' THEN ? ELSE output END,
		    last_error=?,
		    cost_usd=cost_usd+?,
		    input_tokens=input_tokens+?,
		    output_tokens=output_tokens+?,
		    duration_ms=?,
		    finished_at=CASE WHEN ?<>'' THEN ? ELSE finished_at END,
		    updated_at=?
		WHERE id=?`,
		string(status),
		marshalJSON(turns),
		worktree, worktree,
		branch, branch,
		output, output,
		lastErr,
		costUSD,
		inTok,
		outTok,
		totalDur,
		fin, fin,
		now, id,
	)
	return err
}
