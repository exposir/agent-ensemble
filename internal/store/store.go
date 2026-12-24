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
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("not found")

type Store struct {
	db      *sql.DB // single serialized writer (_txlock=immediate)
	rdb     *sql.DB // concurrent lock-free WAL readers (query_only=ON)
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
	writeDSN := fmt.Sprintf("file:%s?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)&_pragma=mmap_size(134217728)&_txlock=immediate", dbPath)
	db, err := sql.Open("sqlite", writeDSN)
	if err != nil {
		return nil, fmt.Errorf("open sqlite writer: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	s := &Store{db: db, rdb: db, homeDir: homeDir}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}

	readDSN := fmt.Sprintf("file:%s?_pragma=busy_timeout(10000)&_pragma=query_only(ON)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)&_pragma=mmap_size(134217728)", dbPath)
	if rdb, rerr := sql.Open("sqlite", readDSN); rerr == nil {
		readers := max(4, runtime.NumCPU())
		rdb.SetMaxOpenConns(readers)
		rdb.SetMaxIdleConns(readers)
		if perr := rdb.Ping(); perr == nil {
			s.rdb = rdb
		} else {
			_ = rdb.Close()
		}
	}
	return s, nil
}

func (s *Store) Close() error {
	if s.rdb != nil && s.rdb != s.db {
		_ = s.rdb.Close()
	}
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) HomeDir() string             { return s.homeDir }
func (s *Store) DBPath() string              { return filepath.Join(s.homeDir, "ensemble.db") }
func (s *Store) RunLogPath(runID string) string { return filepath.Join(s.homeDir, "logs", runID+".log") }

func NewID(prefix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b[:]))
}

func hasColumn(db *sql.DB, table, col string) bool {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err == nil && name == col {
			return true
		}
	}
	return false
}

func (s *Store) migrate() error {
	// Cleanly retire early v0 prototype tables if upgrading an older ~/.ensemble/ensemble.db.
	if hasColumn(s.db, "posts", "from_ensemble") {
		_, _ = s.db.Exec(`DROP TABLE IF EXISTS posts`)
	}
	if hasColumn(s.db, "schedules", "prompt") {
		_, _ = s.db.Exec(`DROP TABLE IF EXISTS schedules`)
	}
	for _, oldTbl := range []string{"ensembles", "tasks", "escalations", "memories"} {
		_, _ = s.db.Exec(`DROP TABLE IF EXISTS ` + oldTbl)
	}

	const schema = `
CREATE TABLE IF NOT EXISTS projects (
	id TEXT PRIMARY KEY,
	name TEXT UNIQUE NOT NULL,
	path TEXT NOT NULL,
	default_agent TEXT NOT NULL DEFAULT 'claude',
	default_model TEXT NOT NULL DEFAULT 'group/deepseek1214',
	sandbox_mode TEXT NOT NULL DEFAULT 'worktree',
	max_parallel INTEGER NOT NULL DEFAULT 4,
	max_depth INTEGER NOT NULL DEFAULT 2,
	max_budget_usd REAL NOT NULL DEFAULT 20.0,
	budget_used_usd REAL NOT NULL DEFAULT 0.0,
	protected_paths_json TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS runs (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	parent_run_id TEXT NOT NULL DEFAULT '',
	depth INTEGER NOT NULL DEFAULT 0,
	mode TEXT NOT NULL DEFAULT 'team',
	auto_steered INTEGER NOT NULL DEFAULT 0,
	label TEXT NOT NULL DEFAULT '',
	goal TEXT NOT NULL,
	turns_json TEXT NOT NULL DEFAULT '[]',
	sandbox_mode TEXT NOT NULL DEFAULT '',
	agent_cli TEXT NOT NULL DEFAULT '',
	model TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	priority INTEGER NOT NULL DEFAULT 50,
	claimed_by TEXT NOT NULL DEFAULT '',
	worktree_path TEXT NOT NULL DEFAULT '',
	branch_name TEXT NOT NULL DEFAULT '',
	verify_cmd TEXT NOT NULL DEFAULT '',
	depends_on_json TEXT NOT NULL DEFAULT '[]',
	output TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	cost_usd REAL NOT NULL DEFAULT 0.0,
	input_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	created_by TEXT NOT NULL DEFAULT 'human',
	started_at TEXT NOT NULL DEFAULT '',
	finished_at TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_runs_status_prio ON runs(status, priority DESC, created_at ASC);
CREATE INDEX IF NOT EXISTS idx_runs_project ON runs(project_id, status);
CREATE INDEX IF NOT EXISTS idx_runs_parent ON runs(parent_run_id);

CREATE TABLE IF NOT EXISTS posts (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id TEXT NOT NULL DEFAULT '',
	root_run_id TEXT NOT NULL DEFAULT '',
	channel TEXT NOT NULL DEFAULT 'global',
	from_run TEXT NOT NULL DEFAULT 'human',
	to_run TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'post',
	tag TEXT NOT NULL DEFAULT '',
	ref TEXT NOT NULL DEFAULT '',
	body TEXT NOT NULL,
	no_wake INTEGER NOT NULL DEFAULT 0,
	delivered_to_json TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_posts_channel ON posts(channel, seq DESC);
CREATE INDEX IF NOT EXISTS idx_posts_project ON posts(project_id, seq DESC);

CREATE TABLE IF NOT EXISTS team_tasks (
	id TEXT PRIMARY KEY,
	root_run_id TEXT NOT NULL,
	project_id TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL,
	body TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'open',
	priority INTEGER NOT NULL DEFAULT 50,
	assignee TEXT NOT NULL DEFAULT '',
	owner_run_id TEXT NOT NULL DEFAULT '',
	blocked_by_json TEXT NOT NULL DEFAULT '[]',
	result TEXT NOT NULL DEFAULT '',
	created_by TEXT NOT NULL DEFAULT 'human',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_team_tasks_root ON team_tasks(root_run_id, status, priority DESC);

CREATE TABLE IF NOT EXISTS approvals (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL DEFAULT '',
	run_id TEXT NOT NULL DEFAULT '',
	category TEXT NOT NULL DEFAULT 'external_write',
	title TEXT NOT NULL,
	context TEXT NOT NULL DEFAULT '',
	options_json TEXT NOT NULL DEFAULT '[]',
	recommended TEXT NOT NULL DEFAULT '',
	exec_cmd TEXT NOT NULL DEFAULT '',
	exec_dir TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	decision TEXT NOT NULL DEFAULT '',
	decision_note TEXT NOT NULL DEFAULT '',
	exec_output TEXT NOT NULL DEFAULT '',
	decided_at TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_approvals_status ON approvals(status, created_at DESC);

CREATE TABLE IF NOT EXISTS schedules (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	name TEXT NOT NULL,
	interval_sec INTEGER NOT NULL,
	label TEXT NOT NULL DEFAULT '',
	sandbox_mode TEXT NOT NULL DEFAULT 'readonly',
	goal TEXT NOT NULL,
	verify_cmd TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	last_run_at TEXT NOT NULL DEFAULT '',
	next_run_at TEXT NOT NULL,
	created_at TEXT NOT NULL,
	FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`
	_, err := s.db.Exec(schema)
	if err != nil {
		return err
	}
	// Idempotent column upgrades for existing databases.
	for _, stmt := range []string{
		`ALTER TABLE runs ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE runs ADD COLUMN output_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE runs ADD COLUMN turns_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE runs ADD COLUMN mode TEXT NOT NULL DEFAULT 'team'`,
		`ALTER TABLE runs ADD COLUMN auto_steered INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE posts ADD COLUMN from_run TEXT NOT NULL DEFAULT 'human'`,
		`ALTER TABLE posts ADD COLUMN tag TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE posts ADD COLUMN ref TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE posts ADD COLUMN root_run_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE posts ADD COLUMN to_run TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE posts ADD COLUMN kind TEXT NOT NULL DEFAULT 'post'`,
		`ALTER TABLE posts ADD COLUMN no_wake INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE posts ADD COLUMN delivered_to_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE team_tasks ADD COLUMN assignee TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE schedules ADD COLUMN label TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE schedules ADD COLUMN goal TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_posts_root_run ON posts(root_run_id, seq ASC)`,
		`CREATE INDEX IF NOT EXISTS idx_team_tasks_root ON team_tasks(root_run_id, status, priority DESC)`,
	} {
		_, _ = s.db.Exec(stmt)
	}
	return nil
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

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

// ---------------- Projects & Native Filesystem STATE.md ----------------

func (s *Store) StateFilePath(projectName string) string {
	safe := strings.NewReplacer("/", "_", " ", "_", "..", "_").Replace(projectName)
	return filepath.Join(s.homeDir, "projects", safe, "STATE.md")
}

// EnsureStateFile initializes a clean editable STATE.md on disk if missing.
// Agents own and edit this file directly with native shell tools; the host never forces a DB schema on it.
func (s *Store) EnsureStateFile(p Project) (string, error) {
	path := s.StateFilePath(p.Name)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	template := fmt.Sprintf("# %s — Shared Workspace State\n\n"+
		"Workspace: `%s`\n\n"+
		"<!-- Native shared memory file. Read and update directly with your shell tools; cite file:line or commit for durable facts. -->\n\n"+
		"## Current Focus\n\n## Verified Facts & Decisions\n\n## Pitfalls & Open Questions\n", p.Name, p.Path)
	if err := os.WriteFile(path, []byte(template), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func (s *Store) UpsertProject(ctx context.Context, p Project) (Project, error) {
	now := time.Now().UTC()
	if strings.TrimSpace(p.Name) == "" {
		return Project{}, errors.New("project name is required")
	}
	if strings.TrimSpace(p.Path) == "" {
		return Project{}, errors.New("project path is required")
	}
	if abs, err := filepath.Abs(p.Path); err == nil {
		p.Path = abs
	}
	if p.DefaultAgent == "" {
		p.DefaultAgent = DefaultAgent
	}
	if p.DefaultModel == "" {
		p.DefaultModel = DefaultModel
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
		if err == nil {
			_, _ = s.EnsureStateFile(p)
		}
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
	if err == nil {
		_, _ = s.EnsureStateFile(p)
	}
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
	row := s.rdb.QueryRowContext(ctx, `
		SELECT id, name, path, default_agent, default_model, sandbox_mode, max_parallel, max_depth, max_budget_usd, budget_used_usd, protected_paths_json, created_at, updated_at
		FROM projects WHERE id=? OR name=?`, idOrName, idOrName)
	return scanProject(row)
}

func (s *Store) GetProjectByName(ctx context.Context, name string) (Project, error) {
	row := s.rdb.QueryRowContext(ctx, `
		SELECT id, name, path, default_agent, default_model, sandbox_mode, max_parallel, max_depth, max_budget_usd, budget_used_usd, protected_paths_json, created_at, updated_at
		FROM projects WHERE name=?`, name)
	return scanProject(row)
}

func (s *Store) ListProjects(ctx context.Context) ([]Project, error) {
	rows, err := s.rdb.QueryContext(ctx, `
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

// ---------------- Unified Runs ----------------

func (s *Store) CreateRun(ctx context.Context, r Run) (Run, error) {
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

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO runs(id, project_id, parent_run_id, depth, mode, label, goal, turns_json, sandbox_mode, agent_cli, model, status, priority, claimed_by, worktree_path, branch_name, verify_cmd, depends_on_json, output, last_error, cost_usd, input_tokens, output_tokens, duration_ms, created_by, started_at, finished_at, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.ProjectID, r.ParentRunID, r.Depth, string(r.Mode), r.Label, r.Goal, marshalJSON(r.Turns), string(r.SandboxMode),
		r.AgentCLI, r.Model, string(r.Status), r.Priority, r.ClaimedBy, r.WorktreePath,
		r.BranchName, r.VerifyCmd, marshalJSON(r.DependsOn), r.Output, r.LastError,
		r.CostUSD, r.InputTokens, r.OutputTokens, r.DurationMS, r.CreatedBy, "", "", formatTime(r.CreatedAt), formatTime(r.UpdatedAt),
	)
	return r, err
}

const runSelectCols = `id, project_id, parent_run_id, depth, mode, label, goal, turns_json, sandbox_mode, agent_cli, model, status, priority, claimed_by, worktree_path, branch_name, verify_cmd, depends_on_json, output, last_error, cost_usd, input_tokens, output_tokens, duration_ms, created_by, started_at, finished_at, created_at, updated_at`

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var r Run
	var runMode, turnsJSON, mode, status, depsJSON, started, finished, cr, up string
	if err := row.Scan(
		&r.ID, &r.ProjectID, &r.ParentRunID, &r.Depth, &runMode, &r.Label, &r.Goal, &turnsJSON, &mode,
		&r.AgentCLI, &r.Model, &status, &r.Priority, &r.ClaimedBy, &r.WorktreePath,
		&r.BranchName, &r.VerifyCmd, &depsJSON, &r.Output, &r.LastError,
		&r.CostUSD, &r.InputTokens, &r.OutputTokens, &r.DurationMS, &r.CreatedBy, &started, &finished, &cr, &up,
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

// CompactRunForOverview trims heavy multi-kilobyte prompt/output blobs into compact card previews
// while preserving full turn metadata (seq, actor, duration, cost, tokens, timestamps).
// Full unabridged turns remain immediately available via GetRun / GET /api/runs/<id>.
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
	var clauses []string
	var args []any
	if projectID != "" {
		clauses = append(clauses, "project_id=?")
		args = append(args, projectID)
	}
	if status != "" {
		clauses = append(clauses, "status=?")
		args = append(args, string(status))
	}
	q := `SELECT ` + runSelectCols + ` FROM runs`
	if len(clauses) > 0 {
		q += " WHERE " + strings.Join(clauses, " AND ")
	}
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

// ClaimNextRun atomically claims the highest-priority pending run whose dependencies are satisfied
// (`done` or persistent `idle`) and whose project has available concurrency slots.
// Any pending run whose dependency failed, cancelled, or disappeared is immediately marked failed
// so unsatisfiable dependency chains never deadlock team quiescence or starve runnable work.
func (s *Store) ClaimNextRun(ctx context.Context, workerID string) (*Run, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT r.id, r.project_id, r.parent_run_id, r.depth, r.mode, r.label, r.goal, r.turns_json, r.sandbox_mode, r.agent_cli, r.model, r.status, r.priority, r.claimed_by, r.worktree_path, r.branch_name, r.verify_cmd, r.depends_on_json, r.output, r.last_error, r.cost_usd, r.input_tokens, r.output_tokens, r.duration_ms, r.created_by, r.started_at, r.finished_at, r.created_at, r.updated_at
		FROM runs r
		JOIN projects p ON p.id = r.project_id
		WHERE r.status = 'pending'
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
			// A persistent teammate entering 'idle' after completing its turn satisfies run-level dependencies.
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

// RecoverInterruptedRuns resets runs stranded in claimed/running/verifying from a prior crashed
// or restarted daemon back to pending so autonomous progress self-heals on boot.
func (s *Store) RecoverInterruptedRuns(ctx context.Context) (int, error) {
	now := formatTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `
		UPDATE runs SET status='pending', claimed_by='', updated_at=?
		WHERE status IN ('claimed','running','verifying')`, now)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ResolveRootRunID walks parent_run_id links up to the depth=0 root run without scanning blob columns.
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

// SteerRun re-queues a completed/failed/cancelled/idle run with a high-priority human follow-up turn.
func (s *Store) SteerRun(ctx context.Context, id, message string) (Run, error) {
	return s.SteerRunByActor(ctx, id, "human", message)
}

// SteerRunByActor atomically wakes a terminal or idle run in its warm session and existing worktree
// inside a single BEGIN IMMEDIATE transaction with CAS status check (zero lost turns).
// Crucially, runs.goal remains immutable (the original objective); new turn prompts live in turns_json.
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
	if !r.Status.IsTerminal() && r.Status != RunIdle {
		return Run{}, fmt.Errorf("cannot steer run %s while status is %s (wait or cancel first)", id, r.Status)
	}
	origStatus := r.Status
	now := time.Now().UTC()
	nextTurn := RunTurn{
		Seq:       len(r.Turns) + 1,
		Prompt:    message,
		CreatedBy: actor,
		CreatedAt: now,
	}
	r.Turns = append(r.Turns, nextTurn)
	prio := 90
	if r.Depth > 0 {
		prio = 95
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE runs SET turns_json=?, status='pending', priority=?, claimed_by='', output='', last_error='', finished_at='', updated_at=?
		WHERE id=? AND status=?`, marshalJSON(r.Turns), prio, formatTime(now), id, string(origStatus))
	if err != nil {
		return Run{}, err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return Run{}, fmt.Errorf("run %s state changed concurrently during steer", id)
	}
	if err := tx.Commit(); err != nil {
		return Run{}, err
	}
	r.Output = ""
	r.Status = RunPending
	r.Priority = prio
	r.ClaimedBy = ""
	r.LastError = ""
	r.FinishedAt = nil
	r.UpdatedAt = now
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

func (s *Store) UpdateRunMetrics(ctx context.Context, id string, status RunStatus, worktree, branch, output, lastErr string, costUSD float64, inTok, outTok, durMS int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	cur, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runSelectCols+` FROM runs WHERE id=?`, id))
	if err != nil {
		return err
	}
	// Never let a late worker exit overwrite an explicit human cancellation or explicit team close.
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
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ---------------- Global Blackboard & Peer Mailbox ----------------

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
		FROM posts WHERE root_run_id=? ORDER BY seq ASC LIMIT 200`, rootRunID)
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

// ---------------- Global Settings (Auto Mode default) ----------------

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

// ---------------- Human Approval Gateway ----------------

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

func (s *Store) DecideApproval(ctx context.Context, id string, status ApprovalStatus, decision, note, execOutput string) (Approval, error) {
	apr, err := s.GetApproval(ctx, id)
	if err != nil {
		return Approval{}, err
	}
	now := time.Now().UTC()
	_, err = s.db.ExecContext(ctx, `
		UPDATE approvals SET status=?, decision=?, decision_note=?, exec_output=?, decided_at=? WHERE id=?`,
		string(status), decision, note, execOutput, formatTime(now), id)
	if err != nil {
		return Approval{}, err
	}
	apr.Status = status
	apr.Decision = decision
	apr.DecisionNote = note
	apr.ExecOutput = execOutput
	apr.DecidedAt = &now

	if apr.RunID != "" {
		if r, err := s.GetRun(ctx, apr.RunID); err == nil && r.Status == RunWaitingApproval {
			_ = s.UpdateRunStatus(ctx, apr.RunID, RunRunning, "", "", "", "", 0, 0)
		}
	}
	_, _ = s.PostMessage(ctx, Post{
		ProjectID: apr.ProjectID,
		Channel:   "approvals",
		FromRun:   "human",
		Tag:       string(status),
		Ref:       apr.ID,
		Body:      fmt.Sprintf("%s -> %s (%s) %s", apr.Title, status, decision, note),
	})
	return apr, nil
}

// ---------------- Schedules ----------------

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
	sc.Enabled = true
	sc.CreatedAt = now
	if sc.NextRunAt.IsZero() {
		sc.NextRunAt = now.Add(time.Duration(sc.IntervalSec) * time.Second)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO schedules(id, project_id, name, interval_sec, label, sandbox_mode, goal, verify_cmd, enabled, last_run_at, next_run_at, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		sc.ID, sc.ProjectID, sc.Name, sc.IntervalSec, sc.Label, string(sc.SandboxMode),
		sc.Goal, sc.VerifyCmd, 1, "", formatTime(sc.NextRunAt), formatTime(sc.CreatedAt),
	)
	return sc, err
}

func scanSchedule(row interface{ Scan(...any) error }) (Schedule, error) {
	var sc Schedule
	var mode, last, next, cr string
	var enabled int
	if err := row.Scan(
		&sc.ID, &sc.ProjectID, &sc.Name, &sc.IntervalSec, &sc.Label, &mode,
		&sc.Goal, &sc.VerifyCmd, &enabled, &last, &next, &cr,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Schedule{}, ErrNotFound
		}
		return Schedule{}, err
	}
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
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT id, project_id, name, interval_sec, label, sandbox_mode, goal, verify_cmd, enabled, last_run_at, next_run_at, created_at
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
		SELECT id, project_id, name, interval_sec, label, sandbox_mode, goal, verify_cmd, enabled, last_run_at, next_run_at, created_at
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

func (s *Store) PopDueSchedules(ctx context.Context, now time.Time) ([]Schedule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, project_id, name, interval_sec, label, sandbox_mode, goal, verify_cmd, enabled, last_run_at, next_run_at, created_at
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

// ---------------- Live Meter & Overview Stats ----------------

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

// Stats aggregates all dashboard counters in a single lock-free WAL read query.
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
			(SELECT COUNT(*) FROM schedules WHERE enabled=1)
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
	)
	return st, err
}
