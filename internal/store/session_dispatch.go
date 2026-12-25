// [INPUT]: 依赖同包 Store（db/rdb 双池）、runs.go 的 insertRunExec/steerRunTx/scanRun 与 types.go
// [OUTPUT]: 导出单事务原子派发方法（GetProjectChief、DispatchToProjectChief、SteerOrQueueRun、DispatchToScheduleLead、CreateSwarm）
// [POS]: internal/store 的会话组长、无组长平级蜂群与巡航规则单事务原子路由层，消除查-建竞态与忙时入箱 TOCTOU，并在蜂群 steer 时整族解档并唤醒失败或取消工蜂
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

// GetProjectChief returns the workspace's standing Chief Coordinator run (depth=0, mode='chief').
func (s *Store) GetProjectChief(ctx context.Context, projectID string) (Run, error) {
	row := s.rdb.QueryRowContext(ctx, `
		SELECT `+runSelectCols+` FROM runs
		WHERE project_id=? AND depth=0 AND mode='chief'
		ORDER BY created_at ASC LIMIT 1`, projectID)
	return scanRun(row)
}

func queueUrgentLeadMailTx(ctx context.Context, tx *sql.Tx, r Run, actor, message string) error {
	now := time.Now().UTC()
	_, err := tx.ExecContext(ctx, `
		INSERT INTO posts(project_id, root_run_id, channel, from_run, to_run, kind, tag, ref, body, no_wake, delivered_to_json, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ProjectID, r.ID, "team:"+r.ID, actor, r.ID, "message", "human", "", message, 0, marshalJSON([]string{actor}), formatTime(now),
	)
	return err
}

func steerOrQueueTx(ctx context.Context, tx *sql.Tx, r Run, actor, message string) (Run, bool, error) {
	if r.Depth == 0 && r.Mode == RunModeSwarm {
		now := time.Now().UTC()
		nowStr := formatTime(now)
		title := strings.TrimSpace(strings.Split(message, "\n")[0])
		if len([]rune(title)) > 72 {
			title = string([]rune(title)[:72]) + "..."
		}
		taskID := NewID("task")
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO team_tasks(id, root_run_id, project_id, title, body, status, priority, assignee, owner_run_id, blocked_by_json, result, created_by, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			taskID, r.ID, r.ProjectID, title, message, string(TaskOpen), 70, "", "", "[]", "", actor, nowStr, nowStr,
		); err != nil {
			return Run{}, false, err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO posts(project_id, root_run_id, channel, from_run, to_run, kind, tag, ref, body, no_wake, delivered_to_json, created_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			r.ProjectID, r.ID, "team:"+r.ID, actor, "*", "message", "human", taskID, message, 0, marshalJSON([]string{actor, r.ID}), nowStr,
		); err != nil {
			return Run{}, false, err
		}
		// Re-open root anchor, failed/cancelled workers and done workers so the peer swarm wakes cleanly.
		if r.ArchivedAt != nil {
			if err := unarchiveFamilyTx(ctx, tx, r.ID); err != nil {
				return Run{}, false, err
			}
			r.ArchivedAt = nil
		}
		_, _ = tx.ExecContext(ctx, `
			UPDATE runs SET status='idle', finished_at='', updated_at=?
			WHERE id=? AND status IN ('done','failed','cancelled')`, nowStr, r.ID)
		_, _ = tx.ExecContext(ctx, `
			UPDATE runs SET status='idle', finished_at='', last_error='', claimed_by='', updated_at=?
			WHERE parent_run_id=? AND status IN ('done','failed','cancelled')`, nowStr, r.ID)
		r.Status = RunIdle
		r.UpdatedAt = now
		return r, true, nil
	}
	if r.Status == RunIdle || r.Status.IsTerminal() {
		out, err := steerRunTx(ctx, tx, r, actor, message)
		return out, false, err
	}
	if r.Depth == 0 && (r.Mode == RunModeTeam || r.Mode == RunModeChief) {
		if err := queueUrgentLeadMailTx(ctx, tx, r, actor, message); err != nil {
			return Run{}, false, err
		}
		return r, true, nil
	}
	return Run{}, false, fmt.Errorf("cannot steer run %s while status is %s (wait or cancel first)", r.ID, r.Status)
}

// SwarmRequest defines the launch specification for a leaderless peer swarm (Anthropic 16-Claude pattern).
type SwarmRequest struct {
	ProjectID   string
	Label       string
	Goal        string
	Workers     int
	Tasks       []string
	SandboxMode SandboxMode
	AgentCLI    string
	Model       string
	VerifyCmd   string
	CreatedBy   string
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

// CreateSwarm atomically creates a 0-Lead virtual anchor (mode=swarm, status=idle, 0 LLM turns),
// optional seeded shared lock tasks, and N equal peer workers ready to self-organize in parallel.
func (s *Store) CreateSwarm(ctx context.Context, req SwarmRequest) (root Run, workers []Run, tasks []TeamTask, err error) {
	if req.ProjectID == "" {
		return Run{}, nil, nil, errors.New("swarm project_id is required")
	}
	goal := strings.TrimSpace(req.Goal)
	seedTasks := extractSwarmSeedTasks(goal, req.Tasks)
	if goal == "" && len(seedTasks) > 0 {
		goal = strings.Join(seedTasks, "\n")
	}
	if goal == "" {
		return Run{}, nil, nil, errors.New("swarm goal or tasks are required")
	}
	workerCnt := req.Workers
	if workerCnt <= 0 {
		workerCnt = 3
	}
	if workerCnt < 2 {
		workerCnt = 2
	}
	if workerCnt > 16 {
		workerCnt = 16
	}
	createdBy := strings.TrimSpace(req.CreatedBy)
	if createdBy == "" {
		createdBy = "human"
	}
	label := strings.TrimSpace(req.Label)
	if label == "" {
		label = fmt.Sprintf("无组长蜂群 (%d工蜂)", workerCnt)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// 1. Virtual 0-Lead anchor root (status=idle so ClaimNextRun never dispatches it to an LLM).
	root, err = insertRunExec(ctx, tx, Run{
		ProjectID:   req.ProjectID,
		Depth:       0,
		Mode:        RunModeSwarm,
		Label:       label,
		Goal:        goal,
		SandboxMode: req.SandboxMode,
		AgentCLI:    strings.TrimSpace(req.AgentCLI),
		Model:       strings.TrimSpace(req.Model),
		Status:      RunIdle,
		Priority:    70,
		VerifyCmd:   strings.TrimSpace(req.VerifyCmd),
		CreatedBy:   createdBy,
	})
	if err != nil {
		return Run{}, nil, nil, err
	}

	// 2. Seed shared team_tasks if explicit or bulleted tasks were supplied.
	now := time.Now().UTC()
	nowStr := formatTime(now)
	for i, item := range seedTasks {
		title := item
		if len([]rune(title)) > 90 {
			title = string([]rune(title)[:90]) + "..."
		}
		t := TeamTask{
			ID:        NewID("task"),
			RootRunID: root.ID,
			ProjectID: req.ProjectID,
			Title:     title,
			Body:      item,
			Status:    TaskOpen,
			Priority:  max(10, 80-i),
			CreatedBy: createdBy,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO team_tasks(id, root_run_id, project_id, title, body, status, priority, assignee, owner_run_id, blocked_by_json, result, created_by, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			t.ID, t.RootRunID, t.ProjectID, t.Title, t.Body, string(t.Status), t.Priority, "", "", "[]", "", t.CreatedBy, nowStr, nowStr,
		); err != nil {
			return Run{}, nil, nil, err
		}
		tasks = append(tasks, t)
	}

	// 3. Spawn N completely equal peer workers (no Lead!).
	workerGoal := fmt.Sprintf("Leaderless Peer Swarm Mission (%d equal peers, NO Lead):\n%s\n\nCheck `ensemble task list`, atomically claim an open task (or create & claim a lock task so peers don't collide), verify thoroughly, and mark done.", workerCnt, goal)
	workers = make([]Run, 0, workerCnt)
	for i := 1; i <= workerCnt; i++ {
		w, werr := insertRunExec(ctx, tx, Run{
			ProjectID:   req.ProjectID,
			ParentRunID: root.ID,
			Depth:       1,
			Mode:        RunModeSwarm,
			Label:       fmt.Sprintf("peer-%d", i),
			Goal:        workerGoal,
			SandboxMode: req.SandboxMode,
			AgentCLI:    strings.TrimSpace(req.AgentCLI),
			Model:       strings.TrimSpace(req.Model),
			Status:      RunPending,
			Priority:    70,
			VerifyCmd:   strings.TrimSpace(req.VerifyCmd),
			CreatedBy:   createdBy,
		})
		if werr != nil {
			return Run{}, nil, nil, werr
		}
		workers = append(workers, w)
	}

	if err := tx.Commit(); err != nil {
		return Run{}, nil, nil, err
	}
	return root, workers, tasks, nil
}

// DispatchToProjectChief atomically creates, warm-steers, or queues into a workspace Chief Coordinator.
func (s *Store) DispatchToProjectChief(
	ctx context.Context,
	projectIDOrName, message, agentCLI, model string,
	sandboxMode SandboxMode,
	verifyCmd string,
) (run Run, created bool, queuedToMailbox bool, err error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return Run{}, false, false, errors.New("message is required")
	}
	proj, err := s.GetProject(ctx, projectIDOrName)
	if err != nil {
		return Run{}, false, false, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, false, false, err
	}
	defer func() { _ = tx.Rollback() }()

	chief, err := scanRun(tx.QueryRowContext(ctx, `
		SELECT `+runSelectCols+` FROM runs
		WHERE project_id=? AND depth=0 AND mode='chief'
		ORDER BY created_at ASC LIMIT 1`, proj.ID))
	if errors.Is(err, ErrNotFound) {
		r, cerr := insertRunExec(ctx, tx, Run{
			ProjectID:   proj.ID,
			Depth:       0,
			Mode:        RunModeChief,
			Label:       "常驻组长 · " + proj.Name,
			Goal:        message,
			SandboxMode: sandboxMode,
			AgentCLI:    strings.TrimSpace(agentCLI),
			Model:       strings.TrimSpace(model),
			VerifyCmd:   strings.TrimSpace(verifyCmd),
			Priority:    90,
			CreatedBy:   "human",
		})
		if cerr != nil {
			return Run{}, false, false, cerr
		}
		if err := tx.Commit(); err != nil {
			return Run{}, false, false, err
		}
		return r, true, false, nil
	}
	if err != nil {
		return Run{}, false, false, err
	}

	out, queued, serr := steerOrQueueTx(ctx, tx, chief, "human", message)
	if serr != nil {
		return Run{}, false, false, serr
	}
	if !queued && (strings.TrimSpace(agentCLI) != "" || strings.TrimSpace(model) != "" || sandboxMode != "" || strings.TrimSpace(verifyCmd) != "") {
		if v := strings.TrimSpace(agentCLI); v != "" {
			out.AgentCLI = v
		}
		if v := strings.TrimSpace(model); v != "" {
			out.Model = v
		}
		if sandboxMode != "" {
			out.SandboxMode = sandboxMode
		}
		if v := strings.TrimSpace(verifyCmd); v != "" {
			out.VerifyCmd = v
		}
		_, _ = tx.ExecContext(ctx, `
			UPDATE runs SET agent_cli=?, model=?, sandbox_mode=?, verify_cmd=?, updated_at=? WHERE id=?`,
			out.AgentCLI, out.Model, string(out.SandboxMode), out.VerifyCmd, formatTime(time.Now().UTC()), out.ID)
	}
	if err := tx.Commit(); err != nil {
		return Run{}, false, false, err
	}
	return out, false, queued, nil
}

// SteerOrQueueRun atomically warm-steers an idle/terminal session or queues an urgent mailbox
// message onto an active Session Lead inside a single SQLite write transaction (zero TOCTOU).
func (s *Store) SteerOrQueueRun(ctx context.Context, id, actor, message string) (Run, bool, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return Run{}, false, errors.New("steer message is required")
	}
	if strings.TrimSpace(actor) == "" {
		actor = "human"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	r, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, id))
	if err != nil {
		return Run{}, false, err
	}
	out, queued, serr := steerOrQueueTx(ctx, tx, r, actor, message)
	if serr != nil {
		return Run{}, false, serr
	}
	if err := tx.Commit(); err != nil {
		return Run{}, false, err
	}
	return out, queued, nil
}

// DispatchToScheduleLead atomically creates, warm-steers, or queues onto a per-schedule dedicated
// Session Lead (`巡航 · <name>`) inside one serialized write transaction (zero duplicate roots).
func (s *Store) DispatchToScheduleLead(ctx context.Context, sc Schedule, prompt string) (run Run, created bool, queuedToMailbox bool, err error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		prompt = strings.TrimSpace(sc.Goal)
	}
	ownerKey := "schedule:" + sc.ID
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, false, false, err
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanRun(tx.QueryRowContext(ctx, `
		SELECT `+runSelectCols+` FROM runs
		WHERE project_id=? AND depth=0 AND created_by=?
		ORDER BY created_at ASC LIMIT 1`, sc.ProjectID, ownerKey))
	if errors.Is(err, ErrNotFound) {
		r, cerr := insertRunExec(ctx, tx, Run{
			ProjectID:   sc.ProjectID,
			Depth:       0,
			Mode:        RunModeTeam,
			Label:       "巡航 · " + sc.Name,
			Goal:        prompt,
			SandboxMode: sc.SandboxMode,
			VerifyCmd:   sc.VerifyCmd,
			Priority:    50,
			CreatedBy:   ownerKey,
		})
		if cerr != nil {
			return Run{}, false, false, cerr
		}
		if err := tx.Commit(); err != nil {
			return Run{}, false, false, err
		}
		return r, true, false, nil
	}
	if err != nil {
		return Run{}, false, false, err
	}
	out, queued, serr := steerOrQueueTx(ctx, tx, existing, ownerKey, prompt)
	if serr != nil {
		return Run{}, false, false, serr
	}
	if err := tx.Commit(); err != nil {
		return Run{}, false, false, err
	}
	return out, false, queued, nil
}
