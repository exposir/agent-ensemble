package store

import "time"

type SandboxMode string

const (
	SandboxWorktree SandboxMode = "worktree"
	SandboxReadonly SandboxMode = "readonly"
	SandboxOrbStack SandboxMode = "orbstack"
	SandboxNone     SandboxMode = "none"
)

type Role string

const (
	RoleCoordinator Role = "coordinator"
	RoleResearcher  Role = "researcher"
	RoleEngineer    Role = "engineer"
	RoleVerifier    Role = "verifier"
	RoleReviewer    Role = "reviewer"
)

type TaskStatus string

const (
	TaskPending   TaskStatus = "pending"
	TaskClaimed   TaskStatus = "claimed"
	TaskRunning   TaskStatus = "running"
	TaskVerifying TaskStatus = "verifying"
	TaskBlocked   TaskStatus = "blocked"
	TaskDone      TaskStatus = "done"
	TaskFailed    TaskStatus = "failed"
	TaskCancelled TaskStatus = "cancelled"
)

type PostKind string

const (
	PostFinding  PostKind = "finding"
	PostHandoff  PostKind = "handoff"
	PostQuestion PostKind = "question"
	PostBlocker  PostKind = "blocker"
	PostDecision PostKind = "decision"
	PostDigest   PostKind = "digest"
)

func ValidPostKind(k PostKind) bool {
	switch k {
	case PostFinding, PostHandoff, PostQuestion, PostBlocker, PostDecision, PostDigest:
		return true
	default:
		return false
	}
}

type EscalationStatus string

const (
	EscalationPending  EscalationStatus = "pending"
	EscalationApproved EscalationStatus = "approved"
	EscalationRejected EscalationStatus = "rejected"
	EscalationResolved EscalationStatus = "resolved"
)

type MemoryCategory string

const (
	MemoryGoal         MemoryCategory = "goal"
	MemoryFact         MemoryCategory = "fact"
	MemoryDecision     MemoryCategory = "decision"
	MemoryPitfall      MemoryCategory = "pitfall"
	MemoryOpenQuestion MemoryCategory = "open_question"
)

type Project struct {
	ID             string      `json:"id"`
	Name           string      `json:"name"`
	Path           string      `json:"path"`
	DefaultAgent   string      `json:"default_agent"`
	DefaultModel   string      `json:"default_model"`
	SandboxMode    SandboxMode `json:"sandbox_mode"`
	MaxParallel    int         `json:"max_parallel"`
	MaxDepth       int         `json:"max_depth"`
	MaxBudgetUSD   float64     `json:"max_budget_usd"`
	BudgetUsedUSD  float64     `json:"budget_used_usd"`
	ProtectedPaths []string    `json:"protected_paths"`
	CreatedAt      time.Time   `json:"created_at"`
	UpdatedAt      time.Time   `json:"updated_at"`
}

type Ensemble struct {
	ID              string    `json:"id"`
	ProjectID       string    `json:"project_id"`
	ParentID        string    `json:"parent_id,omitempty"`
	Depth           int       `json:"depth"`
	Name            string    `json:"name"`
	Role            Role      `json:"role"`
	AgentCLI        string    `json:"agent_cli"`
	Model           string    `json:"model,omitempty"`
	WorktreePath    string    `json:"worktree_path,omitempty"`
	BranchName      string    `json:"branch_name,omitempty"`
	PeerTopic       string    `json:"peer_topic,omitempty"`
	Status          string    `json:"status"`
	TurnsUsed       int       `json:"turns_used"`
	BudgetUsedUSD   float64   `json:"budget_used_usd"`
	LastHeartbeatAt time.Time `json:"last_heartbeat_at"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type Task struct {
	ID            string      `json:"id"`
	ProjectID     string      `json:"project_id"`
	ParentTaskID  string      `json:"parent_task_id,omitempty"`
	Depth         int         `json:"depth"`
	Title         string      `json:"title"`
	Description   string      `json:"description"`
	RoleHint      Role        `json:"role_hint"`
	SandboxMode   SandboxMode `json:"sandbox_mode,omitempty"`
	Status        TaskStatus  `json:"status"`
	Priority      int         `json:"priority"`
	ClaimedBy     string      `json:"claimed_by,omitempty"`
	VerifyCmd     string      `json:"verify_cmd,omitempty"`
	MaxAttempts   int         `json:"max_attempts"`
	Attempts      int         `json:"attempts"`
	DependsOn     []string    `json:"depends_on,omitempty"`
	ResultSummary string      `json:"result_summary,omitempty"`
	EvidenceRef   string      `json:"evidence_ref,omitempty"`
	LastError     string      `json:"last_error,omitempty"`
	WorktreePath  string      `json:"worktree_path,omitempty"`
	CreatedBy     string      `json:"created_by"`
	CreatedAt     time.Time   `json:"created_at"`
	UpdatedAt     time.Time   `json:"updated_at"`
}

type Post struct {
	Seq          int64     `json:"seq"`
	ProjectID    string    `json:"project_id"`
	Channel      string    `json:"channel"`
	FromEnsemble string    `json:"from_ensemble"`
	Kind         PostKind  `json:"kind"`
	Mentions     []string  `json:"mentions,omitempty"`
	TaskID       string    `json:"task_id,omitempty"`
	ReplyToSeq   int64     `json:"reply_to_seq,omitempty"`
	EvidenceRef  string    `json:"evidence_ref,omitempty"`
	Body         string    `json:"body"`
	Handled      bool      `json:"handled"`
	CreatedAt    time.Time `json:"created_at"`
}

type Escalation struct {
	ID           string           `json:"id"`
	ProjectID    string           `json:"project_id"`
	TaskID       string           `json:"task_id,omitempty"`
	FromEnsemble string           `json:"from_ensemble"`
	Category     string           `json:"category"`
	Title        string           `json:"title"`
	Context      string           `json:"context"`
	Options      []string         `json:"options,omitempty"`
	Recommended  string           `json:"recommended,omitempty"`
	Status       EscalationStatus `json:"status"`
	Decision     string           `json:"decision,omitempty"`
	DecisionNote string           `json:"decision_note,omitempty"`
	DecidedAt    *time.Time       `json:"decided_at,omitempty"`
	CreatedAt    time.Time        `json:"created_at"`
}

type MemoryItem struct {
	ID        string         `json:"id"`
	ProjectID string         `json:"project_id"`
	Category  MemoryCategory `json:"category"`
	Content   string         `json:"content"`
	SourceRef string         `json:"source_ref"`
	Status    string         `json:"status"`
	CreatedBy string         `json:"created_by"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

type Schedule struct {
	ID          string      `json:"id"`
	ProjectID   string      `json:"project_id"`
	Name        string      `json:"name"`
	IntervalSec int         `json:"interval_sec"`
	RoleHint    Role        `json:"role_hint"`
	SandboxMode SandboxMode `json:"sandbox_mode,omitempty"`
	Prompt      string      `json:"prompt"`
	VerifyCmd   string      `json:"verify_cmd,omitempty"`
	Enabled     bool        `json:"enabled"`
	LastRunAt   *time.Time  `json:"last_run_at,omitempty"`
	NextRunAt   time.Time   `json:"next_run_at"`
	CreatedAt   time.Time   `json:"created_at"`
}

type OverviewStats struct {
	Projects           int     `json:"projects"`
	ActiveEnsembles    int     `json:"active_ensembles"`
	PendingTasks       int     `json:"pending_tasks"`
	RunningTasks       int     `json:"running_tasks"`
	BlockedTasks       int     `json:"blocked_tasks"`
	DoneTasks          int     `json:"done_tasks"`
	FailedTasks        int     `json:"failed_tasks"`
	PendingEscalations int     `json:"pending_escalations"`
	TotalPosts         int     `json:"total_posts"`
	ActiveMemories     int     `json:"active_memories"`
	EnabledSchedules   int     `json:"enabled_schedules"`
	TotalBudgetUsedUSD float64 `json:"total_budget_used_usd"`
}
