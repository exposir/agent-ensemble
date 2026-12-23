package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound = errors.New("not found")
	mentionRe   = regexp.MustCompile(`@([a-zA-Z0-9_.:-]+)`)
)

type Store struct {
	db      *sql.DB
	homeDir string
}

func DefaultHomeDir() string {
	if v := strings.TrimSpace(os.Getenv("ENSEMBLE_HOME")); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".ensemble"
	}
	return filepath.Join(home, ".ensemble")
}

func Open(homeDir string) (*Store, error) {
	if homeDir == "" {
		homeDir = DefaultHomeDir()
	}
	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		return nil, fmt.Errorf("create ensemble home: %w", err)
	}
	dbPath := filepath.Join(homeDir, "ensemble.db")
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=synchronous(NORMAL)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single writer pool eliminates SQLITE_BUSY races inside pure-Go modernc driver while WAL allows fast reads.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	s := &Store{db: db, homeDir: homeDir}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) HomeDir() string { return s.homeDir }

func (s *Store) DBPath() string { return filepath.Join(s.homeDir, "ensemble.db") }

func NewID(prefix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b[:]))
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS projects (
	id TEXT PRIMARY KEY,
	name TEXT UNIQUE NOT NULL,
	path TEXT NOT NULL,
	default_agent TEXT NOT NULL DEFAULT 'claude',
	default_model TEXT NOT NULL DEFAULT '',
	sandbox_mode TEXT NOT NULL DEFAULT 'worktree',
	max_parallel INTEGER NOT NULL DEFAULT 4,
	max_depth INTEGER NOT NULL DEFAULT 2,
	max_budget_usd REAL NOT NULL DEFAULT 20.0,
	budget_used_usd REAL NOT NULL DEFAULT 0.0,
	protected_paths_json TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS ensembles (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	parent_id TEXT NOT NULL DEFAULT '',
	depth INTEGER NOT NULL DEFAULT 0,
	name TEXT NOT NULL,
	role TEXT NOT NULL,
	agent_cli TEXT NOT NULL DEFAULT 'claude',
	model TEXT NOT NULL DEFAULT '',
	worktree_path TEXT NOT NULL DEFAULT '',
	branch_name TEXT NOT NULL DEFAULT '',
	peer_topic TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'idle',
	turns_used INTEGER NOT NULL DEFAULT 0,
	budget_used_usd REAL NOT NULL DEFAULT 0.0,
	last_heartbeat_at TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS tasks (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	parent_task_id TEXT NOT NULL DEFAULT '',
	depth INTEGER NOT NULL DEFAULT 0,
	title TEXT NOT NULL,
	description TEXT NOT NULL,
	role_hint TEXT NOT NULL DEFAULT 'engineer',
	sandbox_mode TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	priority INTEGER NOT NULL DEFAULT 50,
	claimed_by TEXT NOT NULL DEFAULT '',
	verify_cmd TEXT NOT NULL DEFAULT '',
	max_attempts INTEGER NOT NULL DEFAULT 3,
	attempts INTEGER NOT NULL DEFAULT 0,
	depends_on_json TEXT NOT NULL DEFAULT '[]',
	result_summary TEXT NOT NULL DEFAULT '',
	evidence_ref TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	worktree_path TEXT NOT NULL DEFAULT '',
	created_by TEXT NOT NULL DEFAULT 'human',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_tasks_status_prio ON tasks(status, priority DESC, created_at ASC);
CREATE INDEX IF NOT EXISTS idx_tasks_project ON tasks(project_id, status);

CREATE TABLE IF NOT EXISTS posts (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id TEXT NOT NULL DEFAULT '',
	channel TEXT NOT NULL DEFAULT 'global',
	from_ensemble TEXT NOT NULL,
	kind TEXT NOT NULL,
	mentions_json TEXT NOT NULL DEFAULT '[]',
	task_id TEXT NOT NULL DEFAULT '',
	reply_to_seq INTEGER NOT NULL DEFAULT 0,
	evidence_ref TEXT NOT NULL DEFAULT '',
	body TEXT NOT NULL,
	handled INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_posts_channel ON posts(channel, seq DESC);
CREATE INDEX IF NOT EXISTS idx_posts_project ON posts(project_id, seq DESC);
CREATE INDEX IF NOT EXISTS idx_posts_handoff ON posts(kind, handled, seq ASC);

CREATE TABLE IF NOT EXISTS escalations (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL DEFAULT '',
	task_id TEXT NOT NULL DEFAULT '',
	from_ensemble TEXT NOT NULL,
	category TEXT NOT NULL,
	title TEXT NOT NULL,
	context TEXT NOT NULL,
	options_json TEXT NOT NULL DEFAULT '[]',
	recommended TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	decision TEXT NOT NULL DEFAULT '',
	decision_note TEXT NOT NULL DEFAULT '',
	decided_at TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_escalations_status ON escalations(status, created_at ASC);

CREATE TABLE IF NOT EXISTS memories (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	category TEXT NOT NULL,
	content TEXT NOT NULL,
	source_ref TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'active',
	created_by TEXT NOT NULL DEFAULT 'human',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_memories_project ON memories(project_id, status, category);

CREATE TABLE IF NOT EXISTS schedules (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	name TEXT NOT NULL,
	interval_sec INTEGER NOT NULL,
	role_hint TEXT NOT NULL DEFAULT 'researcher',
	sandbox_mode TEXT NOT NULL DEFAULT 'readonly',
	prompt TEXT NOT NULL,
	verify_cmd TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	last_run_at TEXT NOT NULL DEFAULT '',
	next_run_at TEXT NOT NULL,
	created_at TEXT NOT NULL,
	FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
);
`
	_, err := s.db.Exec(schema)
	return err
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		t, _ = time.Parse(time.RFC3339, v)
	}
	return t
}

func marshalJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func unmarshalStringSlice(raw string) []string {
	if raw == "" || raw == "null" {
		return nil
	}
	var out []string
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

// ---------------- Projects ----------------

func (s *Store) UpsertProject(ctx context.Context, p Project) (Project, error) {
	now := time.Now().UTC()
	if p.Name == "" {
		return Project{}, errors.New("project name is required")
	}
	if p.Path == "" {
		return Project{}, errors.New("project path is required")
	}
	absPath, err := filepath.Abs(p.Path)
	if err == nil {
		p.Path = absPath
	}
	if p.DefaultAgent == "" {
		p.DefaultAgent = "claude"
	}
	if p.SandboxMode == "" {
		p.SandboxMode = SandboxWorktree
	}
	if p.MaxParallel <= 0 {
		p.MaxParallel = 4
	}
	if p.MaxDepth <= 0 {
		p.MaxDepth = 2
	}
	if p.MaxBudgetUSD <= 0 {
		p.MaxBudgetUSD = 20.0
	}

	existing, err := s.GetProjectByName(ctx, p.Name)
	if err == nil {
		p.ID = existing.ID
		p.CreatedAt = existing.CreatedAt
		p.BudgetUsedUSD = existing.BudgetUsedUSD
		p.UpdatedAt = now
		_, err = s.db.ExecContext(ctx, `
			UPDATE projects SET path=?, default_agent=?, default_model=?, sandbox_mode=?,
			max_parallel=?, max_depth=?, max_budget_usd=?, protected_paths_json=?, updated_at=?
			WHERE id=?`,
			p.Path, p.DefaultAgent, p.DefaultModel, string(p.SandboxMode),
			p.MaxParallel, p.MaxDepth, p.MaxBudgetUSD, marshalJSON(p.ProtectedPaths), formatTime(now), p.ID,
		)
		return p, err
	}
	if !errors.Is(err, ErrNotFound) {
		return Project{}, err
	}

	if p.ID == "" {
		p.ID = NewID("proj")
	}
	p.CreatedAt = now
	p.UpdatedAt = now
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO projects(id, name, path, default_agent, default_model, sandbox_mode, max_parallel, max_depth, max_budget_usd, budget_used_usd, protected_paths_json, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ID, p.Name, p.Path, p.DefaultAgent, p.DefaultModel, string(p.SandboxMode),
		p.MaxParallel, p.MaxDepth, p.MaxBudgetUSD, p.BudgetUsedUSD, marshalJSON(p.ProtectedPaths),
		formatTime(p.CreatedAt), formatTime(p.UpdatedAt),
	)
	return p, err
}

func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var p Project
	var mode, protJSON, created, updated string
	if err := row.Scan(
		&p.ID, &p.Name, &p.Path, &p.DefaultAgent, &p.DefaultModel, &mode,
		&p.MaxParallel, &p.MaxDepth, &p.MaxBudgetUSD, &p.BudgetUsedUSD,
		&protJSON, &created, &updated,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Project{}, ErrNotFound
		}
		return Project{}, err
	}
	p.SandboxMode = SandboxMode(mode)
	p.ProtectedPaths = unmarshalStringSlice(protJSON)
	p.CreatedAt = parseTime(created)
	p.UpdatedAt = parseTime(updated)
	return p, nil
}

func (s *Store) GetProject(ctx context.Context, idOrName string) (Project, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, path, default_agent, default_model, sandbox_mode, max_parallel, max_depth, max_budget_usd, budget_used_usd, protected_paths_json, created_at, updated_at
		FROM projects WHERE id=? OR name=?`, idOrName, idOrName)
	return scanProject(row)
}

func (s *Store) GetProjectByName(ctx context.Context, name string) (Project, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, path, default_agent, default_model, sandbox_mode, max_parallel, max_depth, max_budget_usd, budget_used_usd, protected_paths_json, created_at, updated_at
		FROM projects WHERE name=?`, name)
	return scanProject(row)
}

func (s *Store) ListProjects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, path, default_agent, default_model, sandbox_mode, max_parallel, max_depth, max_budget_usd, budget_used_usd, protected_paths_json, created_at, updated_at
		FROM projects ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) AddProjectSpend(ctx context.Context, projectID string, deltaUSD float64) error {
	if deltaUSD <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE projects SET budget_used_usd = budget_used_usd + ?, updated_at = ? WHERE id = ?`,
		deltaUSD, formatTime(time.Now().UTC()), projectID)
	return err
}

// ---------------- Ensembles ----------------

func (s *Store) CreateEnsemble(ctx context.Context, e Ensemble) (Ensemble, error) {
	now := time.Now().UTC()
	if e.ID == "" {
		e.ID = NewID("ens")
	}
	if e.Role == "" {
		e.Role = RoleEngineer
	}
	if e.AgentCLI == "" {
		e.AgentCLI = "claude"
	}
	if e.Status == "" {
		e.Status = "running"
	}
	e.LastHeartbeatAt = now
	e.CreatedAt = now
	e.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO ensembles(id, project_id, parent_id, depth, name, role, agent_cli, model, worktree_path, branch_name, peer_topic, status, turns_used, budget_used_usd, last_heartbeat_at, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.ID, e.ProjectID, e.ParentID, e.Depth, e.Name, string(e.Role), e.AgentCLI, e.Model,
		e.WorktreePath, e.BranchName, e.PeerTopic, e.Status, e.TurnsUsed, e.BudgetUsedUSD,
		formatTime(e.LastHeartbeatAt), formatTime(e.CreatedAt), formatTime(e.UpdatedAt),
	)
	return e, err
}

func (s *Store) UpdateEnsembleStatus(ctx context.Context, id, status string, deltaTurns int, deltaUSD float64) error {
	now := formatTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
		UPDATE ensembles SET status=?, turns_used=turns_used+?, budget_used_usd=budget_used_usd+?, last_heartbeat_at=?, updated_at=?
		WHERE id=?`, status, deltaTurns, deltaUSD, now, now, id)
	return err
}

func (s *Store) ListEnsembles(ctx context.Context, projectID string, limit int) ([]Ensemble, error) {
	if limit <= 0 {
		limit = 50
	}
	var (
		rows *sql.Rows
		err  error
	)
	if projectID != "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, project_id, parent_id, depth, name, role, agent_cli, model, worktree_path, branch_name, peer_topic, status, turns_used, budget_used_usd, last_heartbeat_at, created_at, updated_at
			FROM ensembles WHERE project_id=? ORDER BY updated_at DESC LIMIT ?`, projectID, limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, project_id, parent_id, depth, name, role, agent_cli, model, worktree_path, branch_name, peer_topic, status, turns_used, budget_used_usd, last_heartbeat_at, created_at, updated_at
			FROM ensembles ORDER BY updated_at DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ensemble
	for rows.Next() {
		var e Ensemble
		var role, hb, cr, up string
		if err := rows.Scan(
			&e.ID, &e.ProjectID, &e.ParentID, &e.Depth, &e.Name, &role, &e.AgentCLI, &e.Model,
			&e.WorktreePath, &e.BranchName, &e.PeerTopic, &e.Status, &e.TurnsUsed, &e.BudgetUsedUSD,
			&hb, &cr, &up,
		); err != nil {
			return nil, err
		}
		e.Role = Role(role)
		e.LastHeartbeatAt = parseTime(hb)
		e.CreatedAt = parseTime(cr)
		e.UpdatedAt = parseTime(up)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---------------- Tasks ----------------

func (s *Store) CreateTask(ctx context.Context, t Task) (Task, error) {
	now := time.Now().UTC()
	if t.ProjectID == "" {
		return Task{}, errors.New("task project_id is required")
	}
	if strings.TrimSpace(t.Title) == "" {
		return Task{}, errors.New("task title is required")
	}
	if t.ID == "" {
		t.ID = NewID("task")
	}
	if t.RoleHint == "" {
		t.RoleHint = RoleEngineer
	}
	if t.Status == "" {
		t.Status = TaskPending
	}
	if t.Priority == 0 {
		t.Priority = 50
	}
	if t.MaxAttempts <= 0 {
		t.MaxAttempts = 3
	}
	if t.CreatedBy == "" {
		t.CreatedBy = "human"
	}
	t.CreatedAt = now
	t.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO tasks(id, project_id, parent_task_id, depth, title, description, role_hint, sandbox_mode, status, priority, claimed_by, verify_cmd, max_attempts, attempts, depends_on_json, result_summary, evidence_ref, last_error, worktree_path, created_by, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.ProjectID, t.ParentTaskID, t.Depth, t.Title, t.Description, string(t.RoleHint),
		string(t.SandboxMode), string(t.Status), t.Priority, t.ClaimedBy, t.VerifyCmd,
		t.MaxAttempts, t.Attempts, marshalJSON(t.DependsOn), t.ResultSummary, t.EvidenceRef,
		t.LastError, t.WorktreePath, t.CreatedBy, formatTime(t.CreatedAt), formatTime(t.UpdatedAt),
	)
	return t, err
}

func scanTask(row interface{ Scan(...any) error }) (Task, error) {
	var t Task
	var role, mode, status, depsJSON, cr, up string
	if err := row.Scan(
		&t.ID, &t.ProjectID, &t.ParentTaskID, &t.Depth, &t.Title, &t.Description, &role,
		&mode, &status, &t.Priority, &t.ClaimedBy, &t.VerifyCmd, &t.MaxAttempts, &t.Attempts,
		&depsJSON, &t.ResultSummary, &t.EvidenceRef, &t.LastError, &t.WorktreePath, &t.CreatedBy,
		&cr, &up,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Task{}, ErrNotFound
		}
		return Task{}, err
	}
	t.RoleHint = Role(role)
	t.SandboxMode = SandboxMode(mode)
	t.Status = TaskStatus(status)
	t.DependsOn = unmarshalStringSlice(depsJSON)
	t.CreatedAt = parseTime(cr)
	t.UpdatedAt = parseTime(up)
	return t, nil
}

func (s *Store) GetTask(ctx context.Context, id string) (Task, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, project_id, parent_task_id, depth, title, description, role_hint, sandbox_mode, status, priority, claimed_by, verify_cmd, max_attempts, attempts, depends_on_json, result_summary, evidence_ref, last_error, worktree_path, created_by, created_at, updated_at
		FROM tasks WHERE id=?`, id)
	return scanTask(row)
}

func (s *Store) ListTasks(ctx context.Context, projectID string, status TaskStatus, limit int) ([]Task, error) {
	if limit <= 0 {
		limit = 100
	}
	var (
		clauses []string
		args    []any
	)
	if projectID != "" {
		clauses = append(clauses, "project_id=?")
		args = append(args, projectID)
	}
	if status != "" {
		clauses = append(clauses, "status=?")
		args = append(args, string(status))
	}
	q := `SELECT id, project_id, parent_task_id, depth, title, description, role_hint, sandbox_mode, status, priority, claimed_by, verify_cmd, max_attempts, attempts, depends_on_json, result_summary, evidence_ref, last_error, worktree_path, created_by, created_at, updated_at FROM tasks`
	if len(clauses) > 0 {
		q += " WHERE " + strings.Join(clauses, " AND ")
	}
	q += " ORDER BY priority DESC, created_at DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ClaimNextTask atomically claims the highest-priority pending task whose dependencies are all done
// and whose project is below its max_parallel running limit.
func (s *Store) ClaimNextTask(ctx context.Context, workerID string) (*Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT t.id, t.project_id, t.parent_task_id, t.depth, t.title, t.description, t.role_hint, t.sandbox_mode, t.status, t.priority, t.claimed_by, t.verify_cmd, t.max_attempts, t.attempts, t.depends_on_json, t.result_summary, t.evidence_ref, t.last_error, t.worktree_path, t.created_by, t.created_at, t.updated_at
		FROM tasks t
		JOIN projects p ON p.id = t.project_id
		WHERE t.status = 'pending'
		  AND (SELECT COUNT(*) FROM tasks r WHERE r.project_id = t.project_id AND r.status IN ('claimed','running','verifying')) < p.max_parallel
		ORDER BY t.priority DESC, t.created_at ASC
		LIMIT 32`)
	if err != nil {
		return nil, err
	}
	var candidates []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		candidates = append(candidates, t)
	}
	rows.Close()

	for _, cand := range candidates {
		ready := true
		for _, depID := range cand.DependsOn {
			var depStatus string
			err := tx.QueryRowContext(ctx, `SELECT status FROM tasks WHERE id=?`, depID).Scan(&depStatus)
			if err != nil || depStatus != string(TaskDone) {
				ready = false
				break
			}
		}
		if !ready {
			continue
		}
		now := time.Now().UTC()
		res, err := tx.ExecContext(ctx, `
			UPDATE tasks SET status='claimed', claimed_by=?, attempts=attempts+1, updated_at=?
			WHERE id=? AND status='pending'`, workerID, formatTime(now), cand.ID)
		if err != nil {
			return nil, err
		}
		affected, _ := res.RowsAffected()
		if affected == 1 {
			if err := tx.Commit(); err != nil {
				return nil, err
			}
			cand.Status = TaskClaimed
			cand.ClaimedBy = workerID
			cand.Attempts++
			cand.UpdatedAt = now
			return &cand, nil
		}
	}
	return nil, nil
}

func (s *Store) UpdateTaskState(ctx context.Context, id string, status TaskStatus, summary, evidenceRef, lastErr, worktreePath string) error {
	now := formatTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
		UPDATE tasks
		SET status=?,
		    result_summary=CASE WHEN ?<>'' THEN ? ELSE result_summary END,
		    evidence_ref=CASE WHEN ?<>'' THEN ? ELSE evidence_ref END,
		    last_error=?,
		    worktree_path=CASE WHEN ?<>'' THEN ? ELSE worktree_path END,
		    updated_at=?
		WHERE id=?`,
		string(status),
		summary, summary,
		evidenceRef, evidenceRef,
		lastErr,
		worktreePath, worktreePath,
		now, id,
	)
	return err
}

func (s *Store) AppendTaskContext(ctx context.Context, id, extra string) error {
	now := formatTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET description = description || char(10) || char(10) || ?, updated_at=? WHERE id=?`,
		extra, now, id)
	return err
}

// ---------------- Global Structured Blackboard (Posts) ----------------

func ExtractMentions(body string, explicit []string) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(m string) {
		m = strings.TrimPrefix(strings.TrimSpace(m), "@")
		if m == "" {
			return
		}
		if _, ok := seen[m]; !ok {
			seen[m] = struct{}{}
			out = append(out, m)
		}
	}
	for _, m := range explicit {
		add(m)
	}
	for _, sub := range mentionRe.FindAllStringSubmatch(body, -1) {
		if len(sub) > 1 {
			add(sub[1])
		}
	}
	return out
}

func (s *Store) PostMessage(ctx context.Context, p Post) (Post, error) {
	if !ValidPostKind(p.Kind) {
		return Post{}, fmt.Errorf("invalid post kind %q (must be finding|handoff|question|blocker|decision|digest)", p.Kind)
	}
	if strings.TrimSpace(p.Body) == "" {
		return Post{}, errors.New("post body is required")
	}
	if p.Channel == "" {
		p.Channel = "global"
	}
	if p.FromEnsemble == "" {
		p.FromEnsemble = "human"
	}
	p.Mentions = ExtractMentions(p.Body, p.Mentions)
	p.CreatedAt = time.Now().UTC()

	res, err := s.db.ExecContext(ctx, `
		INSERT INTO posts(project_id, channel, from_ensemble, kind, mentions_json, task_id, reply_to_seq, evidence_ref, body, handled, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		p.ProjectID, p.Channel, p.FromEnsemble, string(p.Kind), marshalJSON(p.Mentions),
		p.TaskID, p.ReplyToSeq, p.EvidenceRef, p.Body, 0, formatTime(p.CreatedAt),
	)
	if err != nil {
		return Post{}, err
	}
	p.Seq, _ = res.LastInsertId()
	return p, nil
}

func scanPost(row interface{ Scan(...any) error }) (Post, error) {
	var p Post
	var kind, mentionsJSON, cr string
	var handled int
	if err := row.Scan(
		&p.Seq, &p.ProjectID, &p.Channel, &p.FromEnsemble, &kind, &mentionsJSON,
		&p.TaskID, &p.ReplyToSeq, &p.EvidenceRef, &p.Body, &handled, &cr,
	); err != nil {
		return Post{}, err
	}
	p.Kind = PostKind(kind)
	p.Mentions = unmarshalStringSlice(mentionsJSON)
	p.Handled = handled != 0
	p.CreatedAt = parseTime(cr)
	return p, nil
}

func (s *Store) ListPosts(ctx context.Context, projectID, channel string, kind PostKind, sinceSeq int64, limit int) ([]Post, error) {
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
	if kind != "" {
		clauses = append(clauses, "kind=?")
		args = append(args, string(kind))
	}
	if sinceSeq > 0 {
		clauses = append(clauses, "seq>?")
		args = append(args, sinceSeq)
	}
	q := `SELECT seq, project_id, channel, from_ensemble, kind, mentions_json, task_id, reply_to_seq, evidence_ref, body, handled, created_at FROM posts`
	if len(clauses) > 0 {
		q += " WHERE " + strings.Join(clauses, " AND ")
	}
	if sinceSeq > 0 {
		q += " ORDER BY seq ASC LIMIT ?"
	} else {
		q += " ORDER BY seq DESC LIMIT ?"
	}
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, q, args...)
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

func (s *Store) ListUnhandledHandoffs(ctx context.Context, limit int) ([]Post, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT seq, project_id, channel, from_ensemble, kind, mentions_json, task_id, reply_to_seq, evidence_ref, body, handled, created_at
		FROM posts WHERE kind='handoff' AND handled=0 ORDER BY seq ASC LIMIT ?`, limit)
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

func (s *Store) MarkPostHandled(ctx context.Context, seq int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE posts SET handled=1 WHERE seq=?`, seq)
	return err
}

// ---------------- Human Escalation Inbox ----------------

func (s *Store) CreateEscalation(ctx context.Context, e Escalation) (Escalation, error) {
	if strings.TrimSpace(e.Title) == "" {
		return Escalation{}, errors.New("escalation title is required")
	}
	if e.ID == "" {
		e.ID = NewID("esc")
	}
	if e.Category == "" {
		e.Category = "other"
	}
	if e.FromEnsemble == "" {
		e.FromEnsemble = "coordinator"
	}
	e.Status = EscalationPending
	e.CreatedAt = time.Now().UTC()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO escalations(id, project_id, task_id, from_ensemble, category, title, context, options_json, recommended, status, decision, decision_note, decided_at, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.ID, e.ProjectID, e.TaskID, e.FromEnsemble, e.Category, e.Title, e.Context,
		marshalJSON(e.Options), e.Recommended, string(e.Status), "", "", "", formatTime(e.CreatedAt),
	)
	return e, err
}

func scanEscalation(row interface{ Scan(...any) error }) (Escalation, error) {
	var e Escalation
	var optsJSON, status, decided, cr string
	if err := row.Scan(
		&e.ID, &e.ProjectID, &e.TaskID, &e.FromEnsemble, &e.Category, &e.Title, &e.Context,
		&optsJSON, &e.Recommended, &status, &e.Decision, &e.DecisionNote, &decided, &cr,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Escalation{}, ErrNotFound
		}
		return Escalation{}, err
	}
	e.Options = unmarshalStringSlice(optsJSON)
	e.Status = EscalationStatus(status)
	if decided != "" {
		t := parseTime(decided)
		e.DecidedAt = &t
	}
	e.CreatedAt = parseTime(cr)
	return e, nil
}

func (s *Store) GetEscalation(ctx context.Context, id string) (Escalation, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, project_id, task_id, from_ensemble, category, title, context, options_json, recommended, status, decision, decision_note, decided_at, created_at
		FROM escalations WHERE id=?`, id)
	return scanEscalation(row)
}

func (s *Store) ListEscalations(ctx context.Context, status EscalationStatus, limit int) ([]Escalation, error) {
	if limit <= 0 {
		limit = 50
	}
	var (
		rows *sql.Rows
		err  error
	)
	if status != "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, project_id, task_id, from_ensemble, category, title, context, options_json, recommended, status, decision, decision_note, decided_at, created_at
			FROM escalations WHERE status=? ORDER BY created_at DESC LIMIT ?`, string(status), limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, project_id, task_id, from_ensemble, category, title, context, options_json, recommended, status, decision, decision_note, decided_at, created_at
			FROM escalations ORDER BY CASE WHEN status='pending' THEN 0 ELSE 1 END, created_at DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Escalation
	for rows.Next() {
		e, err := scanEscalation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) DecideEscalation(ctx context.Context, id string, status EscalationStatus, decision, note string) (Escalation, error) {
	esc, err := s.GetEscalation(ctx, id)
	if err != nil {
		return Escalation{}, err
	}
	now := time.Now().UTC()
	if status == "" {
		status = EscalationResolved
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE escalations SET status=?, decision=?, decision_note=?, decided_at=? WHERE id=?`,
		string(status), decision, note, formatTime(now), id)
	if err != nil {
		return Escalation{}, err
	}
	esc.Status = status
	esc.Decision = decision
	esc.DecisionNote = note
	esc.DecidedAt = &now

	// Automatically record human decision on global board and unblock linked task if approved/resolved.
	_, _ = s.PostMessage(ctx, Post{
		ProjectID:    esc.ProjectID,
		Channel:      "decisions",
		FromEnsemble: "human",
		Kind:         PostDecision,
		TaskID:       esc.TaskID,
		EvidenceRef:  esc.ID,
		Body:         fmt.Sprintf("Escalation %s (%s) -> %s [%s] %s", esc.ID, esc.Title, status, decision, note),
	})
	if esc.TaskID != "" {
		if status == EscalationApproved || status == EscalationResolved {
			_ = s.AppendTaskContext(ctx, esc.TaskID, fmt.Sprintf("[HUMAN DECISION on %s]: status=%s choice=%s note=%s", esc.ID, status, decision, note))
			_ = s.UpdateTaskState(ctx, esc.TaskID, TaskPending, "", esc.ID, "", "")
		} else if status == EscalationRejected {
			_ = s.UpdateTaskState(ctx, esc.TaskID, TaskCancelled, "Rejected by human: "+note, esc.ID, "", "")
		}
	}
	return esc, nil
}

// ---------------- Hot Memory (Provenance-tracked) ----------------

func (s *Store) AddMemory(ctx context.Context, m MemoryItem) (MemoryItem, error) {
	if m.ProjectID == "" {
		return MemoryItem{}, errors.New("memory project_id is required")
	}
	if strings.TrimSpace(m.Content) == "" {
		return MemoryItem{}, errors.New("memory content is required")
	}
	if strings.TrimSpace(m.SourceRef) == "" {
		return MemoryItem{}, errors.New("memory source_ref is required (provenance mandatory)")
	}
	if m.ID == "" {
		m.ID = NewID("mem")
	}
	if m.Category == "" {
		m.Category = MemoryFact
	}
	if m.Status == "" {
		m.Status = "active"
	}
	if m.CreatedBy == "" {
		m.CreatedBy = "human"
	}
	now := time.Now().UTC()
	m.CreatedAt = now
	m.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO memories(id, project_id, category, content, source_ref, status, created_by, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		m.ID, m.ProjectID, string(m.Category), m.Content, m.SourceRef, m.Status, m.CreatedBy,
		formatTime(m.CreatedAt), formatTime(m.UpdatedAt),
	)
	if err != nil {
		return MemoryItem{}, err
	}
	_, _ = s.RenderStateMarkdown(ctx, m.ProjectID)
	return m, nil
}

func (s *Store) ListMemories(ctx context.Context, projectID string, activeOnly bool) ([]MemoryItem, error) {
	q := `SELECT id, project_id, category, content, source_ref, status, created_by, created_at, updated_at FROM memories WHERE project_id=?`
	if activeOnly {
		q += ` AND status='active'`
	}
	q += ` ORDER BY category ASC, updated_at DESC`
	rows, err := s.db.QueryContext(ctx, q, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MemoryItem
	for rows.Next() {
		var m MemoryItem
		var cat, cr, up string
		if err := rows.Scan(&m.ID, &m.ProjectID, &cat, &m.Content, &m.SourceRef, &m.Status, &m.CreatedBy, &cr, &up); err != nil {
			return nil, err
		}
		m.Category = MemoryCategory(cat)
		m.CreatedAt = parseTime(cr)
		m.UpdatedAt = parseTime(up)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) StateFilePath(projectName string) string {
	safe := strings.NewReplacer("/", "_", " ", "_", "..", "_").Replace(projectName)
	return filepath.Join(s.homeDir, "projects", safe, "STATE.md")
}

// RenderStateMarkdown materializes active provenance-tracked hot memory to ~/.ensemble/projects/<name>/STATE.md.
func (s *Store) RenderStateMarkdown(ctx context.Context, projectID string) (string, error) {
	proj, err := s.GetProject(ctx, projectID)
	if err != nil {
		return "", err
	}
	items, err := s.ListMemories(ctx, proj.ID, true)
	if err != nil {
		return "", err
	}
	groups := map[MemoryCategory][]MemoryItem{}
	for _, it := range items {
		groups[it.Category] = append(groups[it.Category], it)
	}
	order := []struct {
		cat   MemoryCategory
		title string
	}{
		{MemoryGoal, "Active Goals"},
		{MemoryFact, "Verified Facts"},
		{MemoryDecision, "Decisions"},
		{MemoryPitfall, "Known Pitfalls & Guardrails"},
		{MemoryOpenQuestion, "Open Questions"},
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# %s — Hot Memory State\n\n", proj.Name)
	fmt.Fprintf(&b, "- Path: `%s`\n", proj.Path)
	fmt.Fprintf(&b, "- Updated: `%s`\n", time.Now().UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- Budget: `$%.4f / $%.2f` | MaxParallel: `%d` | MaxDepth: `%d` | Sandbox: `%s`\n\n",
		proj.BudgetUsedUSD, proj.MaxBudgetUSD, proj.MaxParallel, proj.MaxDepth, proj.SandboxMode)

	for _, sec := range order {
		fmt.Fprintf(&b, "## %s\n\n", sec.title)
		list := groups[sec.cat]
		if len(list) == 0 {
			b.WriteString("_None_\n\n")
			continue
		}
		for _, it := range list {
			fmt.Fprintf(&b, "- %s _(source: `%s`, by `%s`, id `%s`)_\n", it.Content, it.SourceRef, it.CreatedBy, it.ID)
		}
		b.WriteString("\n")
	}

	outPath := s.StateFilePath(proj.Name)
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return "", err
	}
	content := b.String()
	if err := os.WriteFile(outPath, []byte(content), 0o644); err != nil {
		return "", err
	}
	return content, nil
}

// ---------------- Schedules ----------------

func (s *Store) CreateSchedule(ctx context.Context, sc Schedule) (Schedule, error) {
	if sc.ProjectID == "" || sc.Name == "" || sc.Prompt == "" {
		return Schedule{}, errors.New("schedule project_id, name, and prompt are required")
	}
	if sc.IntervalSec < 60 {
		return Schedule{}, errors.New("schedule interval_sec must be >= 60")
	}
	now := time.Now().UTC()
	if sc.ID == "" {
		sc.ID = NewID("sched")
	}
	if sc.RoleHint == "" {
		sc.RoleHint = RoleResearcher
	}
	if sc.SandboxMode == "" {
		sc.SandboxMode = SandboxReadonly
	}
	sc.Enabled = true
	sc.CreatedAt = now
	if sc.NextRunAt.IsZero() {
		sc.NextRunAt = now.Add(time.Duration(sc.IntervalSec) * time.Second)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO schedules(id, project_id, name, interval_sec, role_hint, sandbox_mode, prompt, verify_cmd, enabled, last_run_at, next_run_at, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		sc.ID, sc.ProjectID, sc.Name, sc.IntervalSec, string(sc.RoleHint), string(sc.SandboxMode),
		sc.Prompt, sc.VerifyCmd, 1, "", formatTime(sc.NextRunAt), formatTime(sc.CreatedAt),
	)
	return sc, err
}

func scanSchedule(row interface{ Scan(...any) error }) (Schedule, error) {
	var sc Schedule
	var role, mode, last, next, cr string
	var enabled int
	if err := row.Scan(
		&sc.ID, &sc.ProjectID, &sc.Name, &sc.IntervalSec, &role, &mode,
		&sc.Prompt, &sc.VerifyCmd, &enabled, &last, &next, &cr,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Schedule{}, ErrNotFound
		}
		return Schedule{}, err
	}
	sc.RoleHint = Role(role)
	sc.SandboxMode = SandboxMode(mode)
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
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, project_id, name, interval_sec, role_hint, sandbox_mode, prompt, verify_cmd, enabled, last_run_at, next_run_at, created_at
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

func (s *Store) SetScheduleEnabled(ctx context.Context, id string, enabled bool) error {
	val := 0
	if enabled {
		val = 1
	}
	_, err := s.db.ExecContext(ctx, `UPDATE schedules SET enabled=? WHERE id=?`, val, id)
	return err
}

func (s *Store) PopDueSchedules(ctx context.Context, now time.Time) ([]Schedule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, project_id, name, interval_sec, role_hint, sandbox_mode, prompt, verify_cmd, enabled, last_run_at, next_run_at, created_at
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

func (s *Store) GetSchedule(ctx context.Context, id string) (Schedule, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, project_id, name, interval_sec, role_hint, sandbox_mode, prompt, verify_cmd, enabled, last_run_at, next_run_at, created_at
		FROM schedules WHERE id=?`, id)
	return scanSchedule(row)
}

// ---------------- Stats ----------------

func (s *Store) Stats(ctx context.Context) (OverviewStats, error) {
	var st OverviewStats
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(budget_used_usd),0) FROM projects`).Scan(&st.Projects, &st.TotalBudgetUsedUSD)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ensembles WHERE status='running'`).Scan(&st.ActiveEnsembles)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE status='pending'`).Scan(&st.PendingTasks)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE status IN ('claimed','running','verifying')`).Scan(&st.RunningTasks)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE status='blocked'`).Scan(&st.BlockedTasks)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE status='done'`).Scan(&st.DoneTasks)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE status='failed'`).Scan(&st.FailedTasks)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM escalations WHERE status='pending'`).Scan(&st.PendingEscalations)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM posts`).Scan(&st.TotalPosts)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM memories WHERE status='active'`).Scan(&st.ActiveMemories)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schedules WHERE enabled=1`).Scan(&st.EnabledSchedules)
	return st, nil
}
