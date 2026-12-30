// [INPUT]: 依赖同包 Store（db/rdb 双池）与 types.go 中的 Post、Approval、Schedule、Meter、OverviewStats
// [OUTPUT]: 导出黑板消息（PostMessage/ListPosts）、审批门禁（ApprovalMode/CreateApproval/ClaimApproval/FinalizeApproval/DecideApproval/HasApprovedHostExecForRun/PostApprovalBoardTrace）、定时调度与单查询聚合（GetMeter/Stats）
// [POS]: internal/store 的协作通信、安全审批与全局计量存储层，利用无锁 WAL 读池提供高并发标量统计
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

var (
	ErrApprovalAlreadyDecided = errors.New("approval already decided")
	ErrInvalidApprovalStatus  = errors.New("approval status must be approved or rejected")
)

const postSelectCols = `seq, project_id, root_run_id, channel, from_run, to_run, kind, tag, ref, body, no_wake, delivered_to_json, created_at`

func scanPost(row interface{ Scan(...any) error }) (Post, error) {
	var p Post
	var noWake int
	var deliveredJSON, cr string
	if err := row.Scan(
		&p.Seq, &p.ProjectID, &p.RootRunID, &p.Channel, &p.FromRun, &p.ToRun,
		&p.Kind, &p.Tag, &p.Ref, &p.Body, &noWake, &deliveredJSON, &cr,
	); err != nil {
		return Post{}, err
	}
	p.NoWake = noWake != 0
	p.DeliveredTo = unmarshalStringSlice(deliveredJSON)
	p.CreatedAt = parseTime(cr)
	return p, nil
}

func (s *Store) PostMessage(ctx context.Context, p Post) (Post, error) {
	if strings.TrimSpace(p.Body) == "" {
		return Post{}, errors.New("post body is required")
	}
	if p.Channel == "" {
		p.Channel = "global"
	}
	if p.FromRun == "" {
		p.FromRun = "human"
	}
	if p.Kind == "" {
		p.Kind = "post"
	}
	if p.Kind == "ack" || p.Kind == "fyi" {
		p.NoWake = true
	}
	if p.RootRunID == "" && strings.HasPrefix(p.FromRun, "run_") {
		p.RootRunID = s.ResolveRootRunID(ctx, p.FromRun)
	}
	if len(p.DeliveredTo) == 0 && p.FromRun != "" {
		p.DeliveredTo = []string{p.FromRun}
	}
	noWakeInt := 0
	if p.NoWake {
		noWakeInt = 1
	}
	p.CreatedAt = time.Now().UTC()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO posts(project_id, root_run_id, channel, from_run, to_run, kind, tag, ref, body, no_wake, delivered_to_json, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ProjectID, p.RootRunID, p.Channel, p.FromRun, p.ToRun, p.Kind, p.Tag, p.Ref, p.Body, noWakeInt, marshalJSON(p.DeliveredTo), formatTime(p.CreatedAt),
	)
	if err != nil {
		return Post{}, err
	}
	p.Seq, _ = res.LastInsertId()
	return p, nil
}

func (s *Store) ListTeamPosts(ctx context.Context, rootRunID string) ([]Post, error) {
	if rootRunID == "" {
		return nil, nil
	}
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT `+postSelectCols+`
		FROM (
			SELECT `+postSelectCols+`
			FROM posts WHERE root_run_id=? ORDER BY seq DESC LIMIT 200
		) ORDER BY seq ASC`, rootRunID)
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
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) ListPosts(ctx context.Context, projectID, channel, tag, grep string, sinceSeq int64, limit int) ([]Post, error) {
	if limit <= 0 {
		limit = 50
	}
	var clauses []string
	var args []any
	if projectID != "" {
		clauses = append(clauses, "project_id=?")
		args = append(args, projectID)
	}
	if channel != "" {
		clauses = append(clauses, "channel=?")
		args = append(args, channel)
	}
	if tag != "" {
		clauses = append(clauses, "tag=?")
		args = append(args, tag)
	}
	if grep != "" {
		clauses = append(clauses, "(body LIKE ? OR ref LIKE ? OR tag LIKE ? OR kind LIKE ?)")
		pat := "%" + grep + "%"
		args = append(args, pat, pat, pat, pat)
	}
	if sinceSeq > 0 {
		clauses = append(clauses, "seq>?")
		args = append(args, sinceSeq)
	}
	q := `SELECT ` + postSelectCols + ` FROM posts`
	if len(clauses) > 0 {
		q += " WHERE " + strings.Join(clauses, " AND ")
	}
	if sinceSeq > 0 {
		q += " ORDER BY seq ASC LIMIT ?"
	} else {
		q += " ORDER BY seq DESC LIMIT ?"
	}
	args = append(args, limit)

	rows, err := s.rdb.QueryContext(ctx, q, args...)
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
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetApprovalMode(ctx context.Context) ApprovalMode {
	var val string
	if err := s.rdb.QueryRowContext(ctx, `SELECT value FROM settings WHERE key='approval_mode'`).Scan(&val); err == nil {
		if ApprovalMode(val) == ApprovalModeManual {
			return ApprovalModeManual
		}
		if ApprovalMode(val) == ApprovalModeAuto {
			return ApprovalModeAuto
		}
	}
	return ApprovalModeAuto
}

func (s *Store) SetApprovalMode(ctx context.Context, mode ApprovalMode) error {
	if mode != ApprovalModeAuto && mode != ApprovalModeManual {
		return fmt.Errorf("invalid approval mode %q (expected auto|manual)", mode)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO settings(key, value) VALUES('approval_mode', ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(mode))
	return err
}

func (s *Store) CreateApproval(ctx context.Context, a Approval) (Approval, error) {
	if strings.TrimSpace(a.Title) == "" {
		return Approval{}, errors.New("approval title is required")
	}
	if a.ID == "" {
		a.ID = NewID("apr")
	}
	if a.Category == "" {
		a.Category = "external_write"
	}
	a.Status = ApprovalPending
	a.CreatedAt = time.Now().UTC()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO approvals(id, project_id, run_id, category, title, context, options_json, recommended, exec_cmd, exec_dir, status, decision, decision_note, exec_output, decided_at, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.ID, a.ProjectID, a.RunID, a.Category, a.Title, a.Context, marshalJSON(a.Options),
		a.Recommended, a.ExecCmd, a.ExecDir, string(a.Status), "", "", "", "", formatTime(a.CreatedAt),
	)
	if err == nil && a.RunID != "" {
		if r, gerr := s.GetRun(ctx, a.RunID); gerr == nil && !r.Status.IsTerminal() {
			_ = s.UpdateRunStatus(ctx, a.RunID, RunWaitingApproval, "", "", "", r.LastError, 0, 0)
		}
	}
	return a, err
}

func scanApproval(row interface{ Scan(...any) error }) (Approval, error) {
	var a Approval
	var optsJSON, status, decided, cr string
	if err := row.Scan(
		&a.ID, &a.ProjectID, &a.RunID, &a.Category, &a.Title, &a.Context, &optsJSON,
		&a.Recommended, &a.ExecCmd, &a.ExecDir, &status, &a.Decision, &a.DecisionNote,
		&a.ExecOutput, &decided, &cr,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Approval{}, ErrNotFound
		}
		return Approval{}, err
	}
	a.Options = unmarshalStringSlice(optsJSON)
	a.Status = ApprovalStatus(status)
	if decided != "" {
		t := parseTime(decided)
		a.DecidedAt = &t
	}
	a.CreatedAt = parseTime(cr)
	return a, nil
}

func (s *Store) GetApproval(ctx context.Context, id string) (Approval, error) {
	row := s.rdb.QueryRowContext(ctx, `
		SELECT id, project_id, run_id, category, title, context, options_json, recommended, exec_cmd, exec_dir, status, decision, decision_note, exec_output, decided_at, created_at
		FROM approvals WHERE id=?`, id)
	return scanApproval(row)
}

func (s *Store) ListApprovals(ctx context.Context, status ApprovalStatus, limit int) ([]Approval, error) {
	if limit <= 0 {
		limit = 50
	}
	var (
		rows *sql.Rows
		err  error
	)
	if status != "" {
		rows, err = s.rdb.QueryContext(ctx, `
			SELECT id, project_id, run_id, category, title, context, options_json, recommended, exec_cmd, exec_dir, status, decision, decision_note, exec_output, decided_at, created_at
			FROM approvals WHERE status=? ORDER BY created_at DESC LIMIT ?`, string(status), limit)
	} else {
		rows, err = s.rdb.QueryContext(ctx, `
			SELECT id, project_id, run_id, category, title, context, options_json, recommended, exec_cmd, exec_dir, status, decision, decision_note, exec_output, decided_at, created_at
			FROM approvals ORDER BY CASE WHEN status='pending' THEN 0 ELSE 1 END, created_at DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Approval
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ClaimApproval atomically wins the pending -> approved/rejected CAS so concurrent deciders
// never execute host commands twice. Conflicts return ErrApprovalAlreadyDecided.
func (s *Store) ClaimApproval(ctx context.Context, id string, status ApprovalStatus, decision, note string) (Approval, error) {
	if status != ApprovalApproved && status != ApprovalRejected {
		return Approval{}, ErrInvalidApprovalStatus
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Approval{}, err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC()
	nowStr := formatTime(now)
	res, err := tx.ExecContext(ctx, `
		UPDATE approvals
		SET status=?, decision=?, decision_note=?,
		    decided_at=CASE WHEN ?='approved' AND TRIM(exec_cmd)<>'' THEN '' ELSE ? END,
		    exec_output=''
		WHERE id=? AND status='pending'`,
		string(status), decision, note, string(status), nowStr, id)
	if err != nil {
		return Approval{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var exists int
		err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM approvals WHERE id=?`, id).Scan(&exists)
		if err != nil {
			return Approval{}, err
		}
		if exists == 0 {
			return Approval{}, ErrNotFound
		}
		return Approval{}, ErrApprovalAlreadyDecided
	}
	apr, err := scanApproval(tx.QueryRowContext(ctx, `
		SELECT id, project_id, run_id, category, title, context, options_json, recommended, exec_cmd, exec_dir, status, decision, decision_note, exec_output, decided_at, created_at
		FROM approvals WHERE id=?`, id))
	if err != nil {
		return Approval{}, err
	}
	// If the run is actively held by a live daemon worker (blocked on `--wait`) and has no
	// other pending approvals, restore `running` immediately so host-exec execution is not
	// misreported as `waiting_approval` / "1 待批".
	if apr.RunID != "" {
		_, _ = tx.ExecContext(ctx, `
			UPDATE runs
			SET status='running', updated_at=?
			WHERE id=? AND status='waiting_approval' AND claimed_by<>''
			  AND NOT EXISTS (SELECT 1 FROM approvals a WHERE a.run_id=runs.id AND a.status='pending')`,
			nowStr, apr.RunID)
	}
	if err := tx.Commit(); err != nil {
		return Approval{}, err
	}
	return apr, nil
}

// FinalizeApproval stores the host command output, wakes any waiting_approval run onto the
// schedulable pending path, and appends the board audit entry.
func (s *Store) FinalizeApproval(ctx context.Context, id, execOutput string) (Approval, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Approval{}, err
	}
	defer func() { _ = tx.Rollback() }()

	apr, err := scanApproval(tx.QueryRowContext(ctx, `
		SELECT id, project_id, run_id, category, title, context, options_json, recommended, exec_cmd, exec_dir, status, decision, decision_note, exec_output, decided_at, created_at
		FROM approvals WHERE id=?`, id))
	if err != nil {
		return Approval{}, err
	}
	now := time.Now().UTC()
	nowStr := formatTime(now)
	if _, err := tx.ExecContext(ctx, `
		UPDATE approvals
		SET exec_output=?, decided_at=CASE WHEN decided_at='' THEN ? ELSE decided_at END
		WHERE id=?`, execOutput, nowStr, id); err != nil {
		return Approval{}, err
	}
	if apr.DecidedAt == nil {
		apr.DecidedAt = &now
	}
	if apr.RunID != "" {
		// Actively claimed runs (blocked synchronously on `--wait`) return to `running` while
		// keeping their daemon claim intact; unclaimed paused runs wake onto `pending` for scheduling.
		_, _ = tx.ExecContext(ctx, `
			UPDATE runs
			SET status='running', updated_at=?
			WHERE id=? AND status='waiting_approval' AND claimed_by<>''
			  AND NOT EXISTS (SELECT 1 FROM approvals a WHERE a.run_id=runs.id AND a.status='pending')`,
			nowStr, apr.RunID)
		_, _ = tx.ExecContext(ctx, `
			UPDATE runs
			SET status='pending', priority=CASE WHEN priority<90 THEN 90 ELSE priority END,
			    claimed_by='', finished_at='', updated_at=?
			WHERE id=? AND status='waiting_approval' AND claimed_by=''
			  AND NOT EXISTS (SELECT 1 FROM approvals a WHERE a.run_id=runs.id AND a.status='pending')`,
			nowStr, apr.RunID)
	}
	if err := tx.Commit(); err != nil {
		return Approval{}, err
	}
	apr.ExecOutput = execOutput
	_, _ = s.PostMessage(ctx, Post{
		ProjectID: apr.ProjectID,
		Channel:   "approvals",
		FromRun:   "human",
		Tag:       string(apr.Status),
		Ref:       apr.ID,
		Body:      fmt.Sprintf("%s -> %s (%s) %s", apr.Title, apr.Status, apr.Decision, apr.DecisionNote),
	})
	return apr, nil
}

func (s *Store) DecideApproval(ctx context.Context, id string, status ApprovalStatus, decision, note, execOutput string) (Approval, error) {
	if _, err := s.ClaimApproval(ctx, id, status, decision, note); err != nil {
		return Approval{}, err
	}
	return s.FinalizeApproval(ctx, id, execOutput)
}

// HasApprovedHostExecForRun reports whether runID has at least one approved host-exec approval.
func (s *Store) HasApprovedHostExecForRun(ctx context.Context, runID string) bool {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return false
	}
	var cnt int
	if err := s.rdb.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM approvals
		WHERE run_id=? AND status='approved' AND TRIM(exec_cmd)<>''`, runID).Scan(&cnt); err != nil {
		return false
	}
	return cnt > 0
}

const approvalTraceOutputMaxRunes = 1600

func truncateApprovalTraceOutput(s string) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= approvalTraceOutputMaxRunes {
		return s
	}
	return string(runes[:approvalTraceOutputMaxRunes-1]) + "…"
}

// PostApprovalBoardTrace appends a no-wake decision audit entry onto the root run's shared
// blackboard so team history preserves the human verdict, host command and truncated output.
func (s *Store) PostApprovalBoardTrace(ctx context.Context, apr Approval) (Post, error) {
	runID := strings.TrimSpace(apr.RunID)
	if runID == "" {
		return Post{}, nil
	}
	decision := strings.TrimSpace(apr.Decision)
	execCmd := strings.TrimSpace(apr.ExecCmd)
	if execCmd == "" && decision == "" && apr.Status == "" {
		return Post{}, nil
	}
	rootID := s.ResolveRootRunID(ctx, runID)
	if strings.TrimSpace(rootID) == "" {
		return Post{}, nil
	}
	if decision == "" {
		decision = string(apr.Status)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Approval %s: %s -> %s (decision: %s)", apr.ID, apr.Title, apr.Status, decision)
	if note := strings.TrimSpace(apr.DecisionNote); note != "" {
		fmt.Fprintf(&b, "\nNote: %s", note)
	}
	if execCmd != "" {
		fmt.Fprintf(&b, "\nExec: %s", execCmd)
		if dir := strings.TrimSpace(apr.ExecDir); dir != "" {
			fmt.Fprintf(&b, " (dir: %s)", dir)
		}
	}
	if out := truncateApprovalTraceOutput(apr.ExecOutput); out != "" {
		fmt.Fprintf(&b, "\nOutput:\n%s", out)
	}
	return s.PostMessage(ctx, Post{
		ProjectID: apr.ProjectID,
		RootRunID: rootID,
		Channel:   "team:" + rootID,
		FromRun:   "human",
		ToRun:     "*",
		Kind:      "decision",
		Tag:       "approval",
		Ref:       apr.ID,
		Body:      b.String(),
		NoWake:    true,
	})
}

const scheduleSelectCols = `id, project_id, name, interval_sec, label, sandbox_mode, trigger_mode, last_seen_sha, target_mode, daily_budget_usd, goal, verify_cmd, enabled, last_run_at, next_run_at, created_at`

func (s *Store) CreateSchedule(ctx context.Context, sc Schedule) (Schedule, error) {
	if sc.ProjectID == "" || sc.Name == "" || sc.Goal == "" {
		return Schedule{}, errors.New("schedule project_id, name, and goal are required")
	}
	if sc.IntervalSec < 60 {
		return Schedule{}, errors.New("schedule interval_sec must be >= 60")
	}
	now := time.Now().UTC()
	if sc.ID == "" {
		sc.ID = NewID("sched")
	}
	if sc.SandboxMode == "" {
		sc.SandboxMode = SandboxReadonly
	}
	if sc.TriggerMode == "" {
		sc.TriggerMode = TriggerTimer
	}
	if sc.TriggerMode != TriggerTimer && sc.TriggerMode != TriggerGitChange {
		return Schedule{}, fmt.Errorf("invalid schedule trigger_mode %q", sc.TriggerMode)
	}
	if sc.TargetMode == "" {
		sc.TargetMode = RunModeTeam
	}
	if sc.DailyBudgetUSD < 0 {
		sc.DailyBudgetUSD = 0
	}
	sc.Enabled = true
	sc.CreatedAt = now
	if sc.NextRunAt.IsZero() {
		sc.NextRunAt = now.Add(time.Duration(sc.IntervalSec) * time.Second)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO schedules(id, project_id, name, interval_sec, label, sandbox_mode, trigger_mode, last_seen_sha, target_mode, daily_budget_usd, goal, verify_cmd, enabled, last_run_at, next_run_at, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		sc.ID, sc.ProjectID, sc.Name, sc.IntervalSec, sc.Label, string(sc.SandboxMode),
		string(sc.TriggerMode), sc.LastSeenSHA, string(sc.TargetMode), sc.DailyBudgetUSD,
		sc.Goal, sc.VerifyCmd, 1, "", formatTime(sc.NextRunAt), formatTime(sc.CreatedAt),
	)
	return sc, err
}

func scanSchedule(row interface{ Scan(...any) error }) (Schedule, error) {
	var sc Schedule
	var mode, trig, target, last, next, cr string
	var enabled int
	if err := row.Scan(
		&sc.ID, &sc.ProjectID, &sc.Name, &sc.IntervalSec, &sc.Label, &mode,
		&trig, &sc.LastSeenSHA, &target, &sc.DailyBudgetUSD,
		&sc.Goal, &sc.VerifyCmd, &enabled, &last, &next, &cr,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Schedule{}, ErrNotFound
		}
		return Schedule{}, err
	}
	sc.SandboxMode = SandboxMode(mode)
	sc.TriggerMode = ScheduleTrigger(trig)
	if sc.TriggerMode == "" {
		sc.TriggerMode = TriggerTimer
	}
	sc.TargetMode = RunMode(target)
	if sc.TargetMode == "" {
		sc.TargetMode = RunModeTeam
	}
	sc.Enabled = enabled != 0
	if last != "" {
		t := parseTime(last)
		sc.LastRunAt = &t
	}
	sc.NextRunAt = parseTime(next)
	sc.CreatedAt = parseTime(cr)
	return sc, nil
}

func (s *Store) ListSchedules(ctx context.Context) ([]Schedule, error) {
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT `+scheduleSelectCols+`
		FROM schedules ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Schedule
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

func (s *Store) GetSchedule(ctx context.Context, id string) (Schedule, error) {
	row := s.rdb.QueryRowContext(ctx, `
		SELECT `+scheduleSelectCols+`
		FROM schedules WHERE id=?`, id)
	return scanSchedule(row)
}

func (s *Store) SetScheduleEnabled(ctx context.Context, id string, enabled bool) error {
	val := 0
	if enabled {
		val = 1
	}
	_, err := s.db.ExecContext(ctx, `UPDATE schedules SET enabled=? WHERE id=?`, val, id)
	return err
}

func (s *Store) UpdateScheduleLastSeenSHA(ctx context.Context, id, sha string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE schedules SET last_seen_sha=? WHERE id=?`, strings.TrimSpace(sha), id)
	return err
}

func (s *Store) SetScheduleNextRun(ctx context.Context, id string, next time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE schedules SET next_run_at=? WHERE id=?`, formatTime(next), id)
	return err
}

func (s *Store) DeleteSchedule(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM schedules WHERE id=?`, id)
	if err != nil {
		return err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetProjectSpendSince(ctx context.Context, projectID string, since time.Time) (float64, error) {
	var total float64
	err := s.rdb.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(cost_usd), 0) FROM runs
		WHERE project_id=? AND COALESCE(NULLIF(finished_at,''), updated_at) >= ?`,
		projectID, formatTime(since)).Scan(&total)
	return total, err
}

func (s *Store) PopDueSchedules(ctx context.Context, now time.Time) ([]Schedule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+scheduleSelectCols+`
		FROM schedules WHERE enabled=1 AND next_run_at <= ?`, formatTime(now))
	if err != nil {
		return nil, err
	}
	var due []Schedule
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		due = append(due, sc)
	}
	rows.Close()

	for i := range due {
		next := now.Add(time.Duration(due[i].IntervalSec) * time.Second)
		_, _ = s.db.ExecContext(ctx, `UPDATE schedules SET last_run_at=?, next_run_at=? WHERE id=?`,
			formatTime(now), formatTime(next), due[i].ID)
		t := now
		due[i].LastRunAt = &t
		due[i].NextRunAt = next
	}
	return due, nil
}

func (s *Store) GetMeter(ctx context.Context, projectID, runID string) (Meter, error) {
	proj, err := s.GetProject(ctx, projectID)
	if err != nil {
		return Meter{}, err
	}
	m := Meter{
		ProjectName:   proj.Name,
		RunID:         runID,
		MaxDepth:      proj.MaxDepth,
		MaxParallel:   proj.MaxParallel,
		BudgetUsedUSD: proj.BudgetUsedUSD,
		MaxBudgetUSD:  proj.MaxBudgetUSD,
		StateFile:     s.StateFilePath(proj.Name),
	}
	var startedStr string
	_ = s.rdb.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM runs WHERE project_id=? AND status IN ('claimed','running','waiting_approval','verifying')),
			(SELECT COALESCE(SUM(input_tokens+output_tokens),0) FROM runs WHERE project_id=?),
			(SELECT COUNT(*) FROM approvals WHERE status='pending'),
			(SELECT COUNT(*) FROM posts WHERE project_id=?),
			COALESCE((SELECT depth FROM runs WHERE id=?), 0),
			COALESCE((SELECT started_at FROM runs WHERE id=?), '')`,
		proj.ID, proj.ID, proj.ID, runID, runID,
	).Scan(&m.ActiveRuns, &m.ProjectTokens, &m.PendingApprovals, &m.BoardPosts, &m.Depth, &startedStr)
	if startedStr != "" {
		st := parseTime(startedStr)
		if !st.IsZero() {
			m.ElapsedSec = int64(time.Since(st).Seconds())
		}
	}
	return m, nil
}

func (s *Store) Stats(ctx context.Context) (OverviewStats, error) {
	var st OverviewStats
	err := s.rdb.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM projects),
			(SELECT COALESCE(SUM(budget_used_usd),0) FROM projects),
			COALESCE(SUM(CASE WHEN status='pending' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status IN ('claimed','running','verifying') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status='idle' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status='waiting_approval' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status='done' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END), 0),
			(SELECT COUNT(*) FROM approvals WHERE status='pending'),
			(SELECT COUNT(*) FROM posts),
			(SELECT COUNT(*) FROM team_tasks WHERE status IN ('open','in_progress')),
			(SELECT COUNT(*) FROM schedules WHERE enabled=1),
			(SELECT COUNT(*) FROM runs WHERE depth=0 AND archived_at IS NOT NULL AND archived_at <> '')
		FROM runs`,
	).Scan(
		&st.Projects,
		&st.TotalSpendUSD,
		&st.PendingRuns,
		&st.RunningRuns,
		&st.IdleRuns,
		&st.WaitingRuns,
		&st.DoneRuns,
		&st.FailedRuns,
		&st.PendingApprovals,
		&st.TotalPosts,
		&st.OpenTasks,
		&st.EnabledSchedules,
		&st.ArchivedRuns,
	)
	return st, err
}
