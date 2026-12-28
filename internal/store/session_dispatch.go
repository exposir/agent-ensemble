// [INPUT]: 依赖同包 Store（db/rdb 双池）、runs.go 的 insertRunExec/steerRunTx/scanRun、archive.go 的 resolveRootRunIDTx/unarchiveFamilyTx 与 types.go
// [OUTPUT]: 导出单事务原子派发方法（GetProjectChief、DispatchToProjectChief、SteerOrQueueRun、DispatchToScheduleLead、CreateSwarm、LaunchSwarmWorkers、PostSwarmBlackboard）
// [POS]: internal/store 的会话组长、无组长蜂群网关与巡航规则单事务原子路由层，消除查-建竞态与忙时入箱 TOCTOU，区分 Gateway 只读追问与显式黑板续波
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

// ErrSwarmAlreadyLaunched prevents a Swarm Gateway from spawning a second worker cohort.
var ErrSwarmAlreadyLaunched = errors.New("swarm workers already launched")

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

var (
	// ErrSwarmWorkersActive signals that a settled-only blackboard follow-up was attempted
	// while workers or tasks are still active (enforcing zero mid-flight interference).
	ErrSwarmWorkersActive = errors.New("swarm still has active workers or unfinished tasks")
	// ErrSwarmNoWorkers signals that a swarm has no workers to wake for a follow-up wave.
	ErrSwarmNoWorkers = errors.New("swarm has no workers to wake")
)

func insertSwarmBlackboardTaskTx(ctx context.Context, tx *sql.Tx, root Run, actor, message string, extraTasks []string, priority int, tag string) ([]TeamTask, error) {
	now := time.Now().UTC()
	nowStr := formatTime(now)
	if priority <= 0 {
		priority = 90
	}
	if strings.TrimSpace(tag) == "" {
		tag = "followup"
	}
	items := extractSwarmSeedTasks("", extraTasks)
	if len(items) == 0 {
		if bullets := extractSwarmSeedTasks(message, nil); len(bullets) >= 2 {
			items = bullets
		} else {
			items = []string{strings.TrimSpace(message)}
		}
	}
	created := make([]TeamTask, 0, len(items))
	for i, item := range items {
		title := strings.TrimSpace(strings.Split(item, "\n")[0])
		if len([]rune(title)) > 72 {
			title = string([]rune(title)[:72]) + "..."
		}
		task := TeamTask{
			ID:        NewID("task"),
			RootRunID: root.ID,
			ProjectID: root.ProjectID,
			Title:     title,
			Body:      item,
			Status:    TaskOpen,
			Priority:  max(10, priority-i),
			CreatedBy: actor,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO team_tasks(id, root_run_id, project_id, title, body, status, priority, assignee, owner_run_id, blocked_by_json, result, created_by, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			task.ID, task.RootRunID, task.ProjectID, task.Title, task.Body, string(task.Status), task.Priority, "", "", "[]", "", task.CreatedBy, nowStr, nowStr,
		); err != nil {
			return nil, err
		}
		created = append(created, task)
	}
	refID := ""
	if len(created) > 0 {
		refID = created[0].ID
	}
	broadcastBody := strings.TrimSpace(message)
	if broadcastBody == "" {
		broadcastBody = strings.Join(items, "\n")
	}
	delivered := []string{actor}
	if actor != root.ID {
		delivered = append(delivered, root.ID)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO posts(project_id, root_run_id, channel, from_run, to_run, kind, tag, ref, body, no_wake, delivered_to_json, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		root.ProjectID, root.ID, "team:"+root.ID, actor, "*", "message", tag, refID, broadcastBody, 0, marshalJSON(delivered), nowStr,
	); err != nil {
		return nil, err
	}
	return created, nil
}

func steerOrQueueTx(ctx context.Context, tx *sql.Tx, r Run, actor, message string) (Run, bool, error) {
	if r.Depth == 0 && r.Mode == RunModeSwarm {
		if r.Status == RunIdle || r.Status.IsTerminal() {
			// Read-only Gateway follow-up: wake ONLY the boundary proxy; never touch tasks, board, or workers.
			out, err := steerRunTx(ctx, tx, r, actor, message)
			return out, false, err
		}
		// Gateway is busy: queue into its own urgent mailbox so Pass 1 wakes it once idle.
		if err := queueUrgentLeadMailTx(ctx, tx, r, actor, message); err != nil {
			return Run{}, false, err
		}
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

// PostSwarmBlackboard explicitly writes a follow-up task + broadcast onto a swarm's shared blackboard
// and reopens terminal workers so a new wave can run.
func (s *Store) PostSwarmBlackboard(ctx context.Context, id, actor, message string) (Run, error) {
	updated, _, _, err := s.PostSwarmFollowupWave(ctx, id, actor, message, nil, false)
	return updated, err
}

// PostSwarmFollowupWave atomically posts high-priority (90) follow-up task(s) + a blackboard
// broadcast (`tag=followup`) and reopens all terminal warm workers to `idle` so the scheduler
// wakes the entire swarm to compete for atomic locks or self-split orthogonal angles.
// When requireSettled is true (Gateway `ensemble swarm-post`), the transaction strictly rejects
// the call if any worker is still non-terminal or any task is open/in_progress — making it
// physically impossible to interrupt a running swarm and naturally one-shot per settled wave.
func (s *Store) PostSwarmFollowupWave(ctx context.Context, id, actor, message string, extraTasks []string, requireSettled bool) (Run, []TeamTask, int, error) {
	message = strings.TrimSpace(message)
	cleanTasks := extractSwarmSeedTasks("", extraTasks)
	if message == "" && len(cleanTasks) > 0 {
		message = strings.Join(cleanTasks, "\n")
	}
	if message == "" {
		return Run{}, nil, 0, errors.New("steer message is required")
	}
	if strings.TrimSpace(actor) == "" {
		actor = "human"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, nil, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	rootID, err := resolveRootRunIDTx(ctx, tx, id)
	if err != nil {
		return Run{}, nil, 0, err
	}
	root, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, rootID))
	if err != nil {
		return Run{}, nil, 0, err
	}
	if root.Depth != 0 || root.Mode != RunModeSwarm {
		return Run{}, nil, 0, fmt.Errorf("run %s is not a swarm root", rootID)
	}
	var workerCnt int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE parent_run_id=? AND depth>0`, root.ID).Scan(&workerCnt); err != nil {
		return Run{}, nil, 0, err
	}
	if requireSettled {
		if workerCnt == 0 {
			return Run{}, nil, 0, ErrSwarmNoWorkers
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
			return Run{}, nil, 0, err
		}
		var unfinishedTasks int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM team_tasks WHERE root_run_id=? AND status IN ('open','in_progress')`, root.ID).Scan(&unfinishedTasks); err != nil {
			return Run{}, nil, 0, err
		}
		if nonTerminalWorkers > 0 || unfinishedTasks > 0 {
			return Run{}, nil, 0, fmt.Errorf("%w: non_terminal_workers=%d unfinished_tasks=%d", ErrSwarmWorkersActive, nonTerminalWorkers, unfinishedTasks)
		}
	}
	if _, err := tx.ExecContext(ctx, `
		WITH RECURSIVE family(id) AS (
			SELECT ?
			UNION ALL
			SELECT r.id FROM runs r JOIN family f ON r.parent_run_id = f.id
		)
		UPDATE runs SET archived_at='' WHERE id IN (SELECT id FROM family) AND archived_at <> ''`, root.ID); err != nil {
		return Run{}, nil, 0, err
	}
	root.ArchivedAt = nil
	if workerCnt == 0 {
		// Workerless swarm (e.g. auto direct-answer): route the new work to Gateway launch
		// instead of stranding an unclaimable open task that would fail the root.
		var updated Run
		if root.Status == RunIdle || root.Status.IsTerminal() {
			updated, err = steerRunTx(ctx, tx, root, actor, message)
			if err != nil {
				return Run{}, nil, 0, err
			}
		} else {
			if err := queueUrgentLeadMailTx(ctx, tx, root, actor, message); err != nil {
				return Run{}, nil, 0, err
			}
			updated = root
		}
		if err := tx.Commit(); err != nil {
			return Run{}, nil, 0, err
		}
		return updated, nil, 0, nil
	}
	tag := "followup"
	if !requireSettled && actor == "human" {
		tag = "followup"
	}
	createdTasks, err := insertSwarmBlackboardTaskTx(ctx, tx, root, actor, message, cleanTasks, 90, tag)
	if err != nil {
		return Run{}, nil, 0, err
	}
	now := time.Now().UTC()
	nowStr := formatTime(now)
	if _, err := tx.ExecContext(ctx, `
		UPDATE runs SET status='idle', finished_at='', last_error='', claimed_by='', updated_at=?
		WHERE id=? AND status IN ('done','failed','cancelled')`, nowStr, root.ID); err != nil {
		return Run{}, nil, 0, err
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE runs SET status='idle', finished_at='', last_error='', claimed_by='', updated_at=?
		WHERE parent_run_id=? AND depth>0 AND status IN ('done','failed','cancelled')`, nowStr, root.ID)
	if err != nil {
		return Run{}, nil, 0, err
	}
	reopenedWorkers, _ := res.RowsAffected()
	updated, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, root.ID))
	if err != nil {
		return Run{}, nil, 0, err
	}
	if err := tx.Commit(); err != nil {
		return Run{}, nil, 0, err
	}
	return updated, createdTasks, int(reopenedWorkers), nil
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

// CreateSwarm atomically creates a depth-0 swarm run:
//   - Workers == 0 (auto): a pending Swarm Gateway root that runs Turn 1 to evaluate the mission and
//     either answer directly or invoke `LaunchSwarmWorkers` once to spawn an equal peer cohort.
//   - Workers > 0 (explicit N, clamped 2..16): 0-second direct dispatch of an idle root + N equal
//     pending workers + optional seeded shared lock tasks.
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
	if workerCnt < 0 {
		workerCnt = 0
	}
	autoMode := workerCnt == 0
	if !autoMode {
		if workerCnt < 2 {
			workerCnt = 2
		}
		if workerCnt > 16 {
			workerCnt = 16
		}
	}
	createdBy := strings.TrimSpace(req.CreatedBy)
	if createdBy == "" {
		createdBy = "human"
	}
	label := strings.TrimSpace(req.Label)
	if label == "" {
		if autoMode {
			label = "无组长蜂群（网关自动编队）"
		} else {
			label = fmt.Sprintf("无组长蜂群 (%d工蜂)", workerCnt)
		}
	}
	if autoMode && len(req.Tasks) > 0 {
		// Deferred launch extracts seed tasks from root.Goal bullets, so preserve explicit tasks there.
		var extra []string
		for _, item := range req.Tasks {
			item = strings.TrimSpace(item)
			if item != "" && !strings.Contains(goal, item) {
				extra = append(extra, "- "+item)
			}
		}
		if len(extra) > 0 {
			goal = goal + "\n\n" + strings.Join(extra, "\n")
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Run{}, nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rootStatus := RunIdle
	if autoMode {
		rootStatus = RunPending
	}
	root, err = insertRunExec(ctx, tx, Run{
		ProjectID:   req.ProjectID,
		Depth:       0,
		Mode:        RunModeSwarm,
		Label:       label,
		Goal:        goal,
		SandboxMode: req.SandboxMode,
		AgentCLI:    strings.TrimSpace(req.AgentCLI),
		Model:       strings.TrimSpace(req.Model),
		Status:      rootStatus,
		Priority:    70,
		VerifyCmd:   strings.TrimSpace(req.VerifyCmd),
		CreatedBy:   createdBy,
	})
	if err != nil {
		return Run{}, nil, nil, err
	}

	if autoMode {
		var seeded []TeamTask
		if len(req.Tasks) > 0 {
			explicitTasks := extractSwarmSeedTasks("", req.Tasks)
			now := time.Now().UTC()
			nowStr := formatTime(now)
			for i, item := range explicitTasks {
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
				seeded = append(seeded, t)
			}
		}
		if err := tx.Commit(); err != nil {
			return Run{}, nil, nil, err
		}
		return root, nil, seeded, nil
	}

	// Seed shared team_tasks if explicit or bulleted tasks were supplied.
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

	// Spawn N completely equal peer workers (no Lead!).
	workerGoal := swarmWorkerGoal(root.Goal, workerCnt)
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

func swarmWorkerGoal(goal string, workerCnt int) string {
	return fmt.Sprintf("Leaderless Peer Swarm Mission (%d equal peers, NO Lead):\n%s\n\nCheck `ensemble task list`, atomically claim an open task (or create & claim a lock task so peers don't collide), verify thoroughly, and mark done.", workerCnt, goal)
}

// LaunchSwarmWorkers is the one-shot gateway entry: it atomically verifies the caller is a swarm
// root with zero descendants (rejecting replays), clamps N into 2..16, seeds shared tasks, and
// spawns N equal leaderless peer workers.
func (s *Store) LaunchSwarmWorkers(ctx context.Context, rootRunID string, workers int, tasks []string) ([]Run, []TeamTask, error) {
	rootRunID = strings.TrimSpace(rootRunID)
	if rootRunID == "" {
		return nil, nil, errors.New("swarm root run ID is required")
	}
	if workers < 2 {
		workers = 2
	}
	if workers > 16 {
		workers = 16
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	root, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, rootRunID))
	if err != nil {
		return nil, nil, err
	}
	if root.Depth != 0 || root.Mode != RunModeSwarm {
		return nil, nil, fmt.Errorf("run %s is not a depth-0 swarm root", rootRunID)
	}
	var descendants int
	if err := tx.QueryRowContext(ctx, `
		WITH RECURSIVE team_tree(id) AS (
			SELECT ?
			UNION ALL
			SELECT r.id FROM runs r JOIN team_tree t ON r.parent_run_id = t.id
		)
		SELECT COUNT(*) FROM runs WHERE id IN (SELECT id FROM team_tree) AND id<>?`, root.ID, root.ID).Scan(&descendants); err != nil {
		return nil, nil, err
	}
	if descendants > 0 {
		return nil, nil, ErrSwarmAlreadyLaunched
	}

	var existingTaskCnt int
	_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM team_tasks WHERE root_run_id=?`, root.ID).Scan(&existingTaskCnt)
	var seedTasks []string
	if len(tasks) > 0 {
		seedTasks = extractSwarmSeedTasks("", tasks)
	} else if existingTaskCnt == 0 {
		seedTasks = extractSwarmSeedTasks(root.Goal, nil)
	}
	now := time.Now().UTC()
	nowStr := formatTime(now)
	var createdTasks []TeamTask
	for i, item := range seedTasks {
		title := item
		if len([]rune(title)) > 90 {
			title = string([]rune(title)[:90]) + "..."
		}
		t := TeamTask{
			ID:        NewID("task"),
			RootRunID: root.ID,
			ProjectID: root.ProjectID,
			Title:     title,
			Body:      item,
			Status:    TaskOpen,
			Priority:  max(10, 80-i),
			CreatedBy: root.ID,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO team_tasks(id, root_run_id, project_id, title, body, status, priority, assignee, owner_run_id, blocked_by_json, result, created_by, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			t.ID, t.RootRunID, t.ProjectID, t.Title, t.Body, string(t.Status), t.Priority, "", "", "[]", "", t.CreatedBy, nowStr, nowStr,
		); err != nil {
			return nil, nil, err
		}
		createdTasks = append(createdTasks, t)
	}

	workerGoal := swarmWorkerGoal(root.Goal, workers)
	created := make([]Run, 0, workers)
	for i := 1; i <= workers; i++ {
		w, werr := insertRunExec(ctx, tx, Run{
			ProjectID:   root.ProjectID,
			ParentRunID: root.ID,
			Depth:       1,
			Mode:        RunModeSwarm,
			Label:       fmt.Sprintf("peer-%d", i),
			Goal:        workerGoal,
			SandboxMode: root.SandboxMode,
			AgentCLI:    root.AgentCLI,
			Model:       root.Model,
			Status:      RunPending,
			Priority:    70,
			VerifyCmd:   root.VerifyCmd,
			CreatedBy:   root.ID,
		})
		if werr != nil {
			return nil, nil, werr
		}
		created = append(created, w)
	}
	if root.Label == "" || root.Label == "无组长蜂群（网关自动编队）" {
		newLabel := fmt.Sprintf("无组长蜂群 (%d工蜂 · 自动)", workers)
		if _, err := tx.ExecContext(ctx, `UPDATE runs SET label=?, updated_at=? WHERE id=?`, newLabel, nowStr, root.ID); err != nil {
			return nil, nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return created, createdTasks, nil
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
