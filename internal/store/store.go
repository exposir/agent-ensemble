// [INPUT]: 依赖 modernc.org/sqlite、database/sql、crypto/rand、sync 与同包 types.go 领域结构
// [OUTPUT]: 导出 Store（WAL 单写连接池 db + 并发只读连接池 rdb）、Open/Close、Project CRUD、runs 列迁移（archived_at/claude_session_id）与 STATE.md 滑动窗口归档写入器 AppendStateDecision
// [POS]: internal/store 的存储内核与连接池底座，为 runs.go、board_approvals.go、team.go、team_mail.go 提供读写隔离基础设施
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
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
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("not found")

const MaxActiveStateDecisions = 50

type Store struct {
	db      *sql.DB // single serialized writer (_txlock=immediate)
	rdb     *sql.DB // concurrent lock-free WAL readers (query_only=ON)
	homeDir string
	stateMu sync.Mutex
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

func (s *Store) HomeDir() string { return s.homeDir }
func (s *Store) DBPath() string  { return filepath.Join(s.homeDir, "ensemble.db") }
func (s *Store) RunLogPath(runID string) string {
	return filepath.Join(s.homeDir, "logs", runID+".log")
}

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
	default_agent TEXT NOT NULL DEFAULT 'agy',
	default_model TEXT NOT NULL DEFAULT 'gemini-4-neon-high',
	sandbox_mode TEXT NOT NULL DEFAULT 'worktree',
	max_parallel INTEGER NOT NULL DEFAULT 4,
	max_depth INTEGER NOT NULL DEFAULT 3,
	max_budget_usd REAL NOT NULL DEFAULT 0.0,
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
	archived_at TEXT NOT NULL DEFAULT '',
	claude_session_id TEXT NOT NULL DEFAULT '',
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
	trigger_mode TEXT NOT NULL DEFAULT 'timer',
	last_seen_sha TEXT NOT NULL DEFAULT '',
	target_mode TEXT NOT NULL DEFAULT 'team',
	daily_budget_usd REAL NOT NULL DEFAULT 0,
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
	for _, stmt := range []string{
		`ALTER TABLE runs ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE runs ADD COLUMN output_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE runs ADD COLUMN turns_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE runs ADD COLUMN mode TEXT NOT NULL DEFAULT 'team'`,
		`ALTER TABLE runs ADD COLUMN auto_steered INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE runs ADD COLUMN archived_at TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN claude_session_id TEXT NOT NULL DEFAULT ''`,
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
		`ALTER TABLE schedules ADD COLUMN trigger_mode TEXT NOT NULL DEFAULT 'timer'`,
		`ALTER TABLE schedules ADD COLUMN last_seen_sha TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE schedules ADD COLUMN target_mode TEXT NOT NULL DEFAULT 'team'`,
		`ALTER TABLE schedules ADD COLUMN daily_budget_usd REAL NOT NULL DEFAULT 0`,
		`CREATE INDEX IF NOT EXISTS idx_posts_root_run ON posts(root_run_id, seq ASC)`,
		`CREATE INDEX IF NOT EXISTS idx_team_tasks_root ON team_tasks(root_run_id, status, priority DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_runs_archived_updated ON runs(archived_at, updated_at DESC)`,
	} {
		_, _ = s.db.Exec(stmt)
	}
	// One-shot upgrade for pre-existing workspaces still carrying the legacy claude/deepseek default.
	var migrated string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key='migration_default_agy_v1'`).Scan(&migrated); err != nil || migrated != "1" {
		_, _ = s.db.Exec(`UPDATE projects SET default_agent=?, default_model=? WHERE default_agent='claude' AND default_model='group/deepseek1214'`, DefaultAgent, DefaultModel)
		_, _ = s.db.Exec(`INSERT OR REPLACE INTO settings(key, value) VALUES('migration_default_agy_v1', '1')`)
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

func (s *Store) StateFilePath(projectName string) string {
	safe := strings.NewReplacer("/", "_", " ", "_", "..", "_").Replace(projectName)
	return filepath.Join(s.homeDir, "projects", safe, "STATE.md")
}

func (s *Store) StateArchiveFilePath(projectName string) string {
	safe := strings.NewReplacer("/", "_", " ", "_", "..", "_").Replace(projectName)
	return filepath.Join(s.homeDir, "projects", safe, "STATE.archive.md")
}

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

// AppendStateDecision records a verified decision bullet under `## Verified Facts & Decisions` in STATE.md
// and rotates oldest decision entries beyond MaxActiveStateDecisions into STATE.archive.md so shared memory
// never bloats future agent context windows.
func (s *Store) AppendStateDecision(p Project, actor, decision, ref string) (string, error) {
	return s.AppendStateDecisionCap(p, actor, decision, ref, MaxActiveStateDecisions)
}

func (s *Store) AppendStateDecisionCap(p Project, actor, decision, ref string, maxEntries int) (string, error) {
	cleanDec := strings.Join(strings.Fields(strings.TrimSpace(decision)), " ")
	if cleanDec == "" {
		return "", errors.New("decision text is required")
	}
	if strings.TrimSpace(actor) == "" {
		actor = "team-lead"
	}
	if maxEntries <= 0 {
		maxEntries = MaxActiveStateDecisions
	}

	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	statePath, err := s.EnsureStateFile(p)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(statePath)
	if err != nil {
		return "", err
	}

	bullet := fmt.Sprintf("- [%s] (%s) %s", time.Now().Format("2006-01-02 15:04"), strings.TrimSpace(actor), cleanDec)
	if cleanRef := strings.TrimSpace(ref); cleanRef != "" {
		bullet += fmt.Sprintf(" (`%s`)", cleanRef)
	}

	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	lines = insertDecisionUnderHeading(lines, bullet)

	var bulletIndices []int
	for i, ln := range lines {
		if isDecisionBulletLine(ln) {
			bulletIndices = append(bulletIndices, i)
		}
	}

	if overflow := len(bulletIndices) - maxEntries; overflow > 0 {
		dropSet := make(map[int]bool, overflow)
		evicted := make([]string, 0, overflow)
		for _, idx := range bulletIndices[:overflow] {
			dropSet[idx] = true
			evicted = append(evicted, lines[idx])
		}
		kept := make([]string, 0, len(lines)-overflow)
		for i, ln := range lines {
			if !dropSet[i] {
				kept = append(kept, ln)
			}
		}
		lines = kept
		if err := s.appendStateArchiveLocked(p, evicted); err != nil {
			return "", err
		}
	}

	out := strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
	tmpPath := statePath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(out), 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, statePath); err != nil {
		return "", err
	}
	return statePath, nil
}

func isDecisionBulletLine(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(line), "- [20")
}

func insertDecisionUnderHeading(lines []string, bullet string) []string {
	decHeaderIdx := -1
	nextSectionIdx := -1
	for i, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if strings.EqualFold(trimmed, "## Verified Facts & Decisions") {
			decHeaderIdx = i
			continue
		}
		if decHeaderIdx >= 0 && strings.HasPrefix(trimmed, "## ") {
			nextSectionIdx = i
			break
		}
	}
	if decHeaderIdx < 0 {
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		return append(lines, bullet, "")
	}
	insertAt := len(lines)
	if nextSectionIdx >= 0 {
		insertAt = nextSectionIdx
		for insertAt > decHeaderIdx+1 && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
	} else {
		for insertAt > decHeaderIdx+1 && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
	}
	out := make([]string, 0, len(lines)+2)
	out = append(out, lines[:insertAt]...)
	if insertAt == decHeaderIdx+1 {
		out = append(out, "")
	}
	out = append(out, bullet)
	if nextSectionIdx >= 0 {
		out = append(out, "")
	}
	out = append(out, lines[insertAt:]...)
	return out
}

func (s *Store) appendStateArchiveLocked(p Project, evicted []string) error {
	if len(evicted) == 0 {
		return nil
	}
	archPath := s.StateArchiveFilePath(p.Name)
	if _, err := os.Stat(archPath); errors.Is(err, os.ErrNotExist) {
		header := fmt.Sprintf("# %s — Archived Workspace Decisions\n\nWorkspace: `%s`\n\n", p.Name, p.Path)
		if err := os.WriteFile(archPath, []byte(header), 0o644); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(archPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(strings.Join(evicted, "\n") + "\n")
	return err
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
		p.MaxDepth = 3
	}
	if p.MaxBudgetUSD < 0 {
		p.MaxBudgetUSD = 0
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
