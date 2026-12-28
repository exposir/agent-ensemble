// [INPUT]: 依赖标准库 time
// [OUTPUT]: 导出 Project、Run、RunTurn、Post、TeamTask、Approval、Schedule、Meter、OverviewStats、根主控/工蜂默认 Agent/Model 常量及状态枚举常量
// [POS]: internal/store 的单一领域模型定义源，供存储层、守护进程、运行器与 Web 控制平面共享
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package store

import "time"

const (
	DefaultRunner    = "peer"
	DefaultAgent     = "claude"
	DefaultModel     = "group/deepseek1214"
	DefaultRootAgent = "agy"
	DefaultRootModel = "gemini-4-neon-high"
)

type RunMode string

const (
	RunModeChief RunMode = "chief"
	RunModeTeam  RunMode = "team"
	RunModeSwarm RunMode = "swarm"
	RunModeSolo  RunMode = "solo"
)

type SandboxMode string

const (
	SandboxWorktree SandboxMode = "worktree"
	SandboxIsolated SandboxMode = "isolated"
	SandboxReadonly SandboxMode = "readonly"
	SandboxOrbStack SandboxMode = "orbstack"
	SandboxNone     SandboxMode = "none"
)

type RunStatus string

const (
	RunPending         RunStatus = "pending"
	RunClaimed         RunStatus = "claimed"
	RunRunning         RunStatus = "running"
	RunIdle            RunStatus = "idle"
	RunWaitingApproval RunStatus = "waiting_approval"
	RunVerifying       RunStatus = "verifying"
	RunDone            RunStatus = "done"
	RunFailed          RunStatus = "failed"
	RunCancelled       RunStatus = "cancelled"
)

type TaskStatus string

const (
	TaskOpen       TaskStatus = "open"
	TaskInProgress TaskStatus = "in_progress"
	TaskDone       TaskStatus = "done"
	TaskFailed     TaskStatus = "failed"
)

func (s RunStatus) IsTerminal() bool {
	return s == RunDone || s == RunFailed || s == RunCancelled
}

type ApprovalMode string

const (
	ApprovalModeAuto   ApprovalMode = "auto"
	ApprovalModeManual ApprovalMode = "manual"
)

type ApprovalStatus string

const (
	ApprovalPending  ApprovalStatus = "pending"
	ApprovalApproved ApprovalStatus = "approved"
	ApprovalRejected ApprovalStatus = "rejected"
)

// Project defines hard outer boundaries (sandbox, concurrency, recursion depth, total budget, protected paths)
// for a local workspace. It never prescribes how a model solves tasks inside those boundaries.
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

// RunTurn captures a single prompt/response turn within a Run (initial goal = turn 1,
// subsequent `ensemble steer` continuations = turn 2..N).
type RunTurn struct {
	Seq          int        `json:"seq"`
	Prompt       string     `json:"prompt"`
	CreatedBy    string     `json:"created_by"`
	Output       string     `json:"output,omitempty"`
	Error        string     `json:"error,omitempty"`
	CostUSD      float64    `json:"cost_usd,omitempty"`
	InputTokens  int64      `json:"input_tokens,omitempty"`
	OutputTokens int64      `json:"output_tokens,omitempty"`
	DurationMS   int64      `json:"duration_ms,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
}

// Run is the single unified execution primitive: top-level human goals, scheduled sweeps,
// and agent-spawned parallel sub-sessions are all Runs in one flat parent/child hierarchy.
type Run struct {
	ID              string      `json:"id"`
	ProjectID       string      `json:"project_id"`
	ParentRunID     string      `json:"parent_run_id,omitempty"`
	Depth           int         `json:"depth"`
	Mode            RunMode     `json:"mode,omitempty"`
	Label           string      `json:"label,omitempty"`
	Goal            string      `json:"goal"`
	Turns           []RunTurn   `json:"turns,omitempty"`
	SandboxMode     SandboxMode `json:"sandbox_mode,omitempty"`
	AgentCLI        string      `json:"agent_cli,omitempty"`
	Model           string      `json:"model,omitempty"`
	Status          RunStatus   `json:"status"`
	Priority        int         `json:"priority"`
	ClaimedBy       string      `json:"claimed_by,omitempty"`
	WorktreePath    string      `json:"worktree_path,omitempty"`
	BranchName      string      `json:"branch_name,omitempty"`
	VerifyCmd       string      `json:"verify_cmd,omitempty"`
	DependsOn       []string    `json:"depends_on,omitempty"`
	Output          string      `json:"output,omitempty"`
	LastError       string      `json:"last_error,omitempty"`
	CostUSD         float64     `json:"cost_usd"`
	InputTokens     int64       `json:"input_tokens"`
	OutputTokens    int64       `json:"output_tokens"`
	DurationMS      int64       `json:"duration_ms"`
	CreatedBy       string      `json:"created_by"`
	StartedAt       *time.Time  `json:"started_at,omitempty"`
	FinishedAt      *time.Time  `json:"finished_at,omitempty"`
	CreatedAt       time.Time   `json:"created_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
	ArchivedAt      *time.Time  `json:"archived_at,omitempty"`
	ClaudeSessionID string      `json:"claude_session_id,omitempty"`
}

// Post is a unified entry on the shared blackboard and peer-to-peer team mailbox.
// Direct messages set ToRun to the target run ID; team broadcasts set ToRun="*".
// DeliveredTo tracks which peer run IDs have already received this message.
type Post struct {
	Seq         int64     `json:"seq"`
	ProjectID   string    `json:"project_id,omitempty"`
	RootRunID   string    `json:"root_run_id,omitempty"`
	Channel     string    `json:"channel"`
	FromRun     string    `json:"from_run"`
	ToRun       string    `json:"to_run,omitempty"`
	Kind        string    `json:"kind,omitempty"`
	Tag         string    `json:"tag,omitempty"`
	Ref         string    `json:"ref,omitempty"`
	Body        string    `json:"body"`
	NoWake      bool      `json:"no_wake,omitempty"`
	DeliveredTo []string  `json:"delivered_to,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// TeamTask is a shared work item on a team's self-claim task board with optional dependencies and role/peer affinity.
type TeamTask struct {
	ID         string     `json:"id"`
	RootRunID  string     `json:"root_run_id"`
	ProjectID  string     `json:"project_id"`
	Title      string     `json:"title"`
	Body       string     `json:"body,omitempty"`
	Status     TaskStatus `json:"status"`
	Priority   int        `json:"priority"`
	Assignee   string     `json:"assignee,omitempty"`
	OwnerRunID string     `json:"owner_run_id,omitempty"`
	BlockedBy  []string   `json:"blocked_by,omitempty"`
	Result     string     `json:"result,omitempty"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// Approval represents a human-in-the-loop capability gate for irreversible/external actions
// or budget/boundary decisions. Optional ExecCmd lets the host execute an approved command
// out-of-band with host credentials that are never exposed inside the agent sandbox.
type Approval struct {
	ID           string         `json:"id"`
	ProjectID    string         `json:"project_id,omitempty"`
	RunID        string         `json:"run_id,omitempty"`
	Category     string         `json:"category"`
	Title        string         `json:"title"`
	Context      string         `json:"context"`
	Options      []string       `json:"options,omitempty"`
	Recommended  string         `json:"recommended,omitempty"`
	ExecCmd      string         `json:"exec_cmd,omitempty"`
	ExecDir      string         `json:"exec_dir,omitempty"`
	Status       ApprovalStatus `json:"status"`
	Decision     string         `json:"decision,omitempty"`
	DecisionNote string         `json:"decision_note,omitempty"`
	ExecOutput   string         `json:"exec_output,omitempty"`
	DecidedAt    *time.Time     `json:"decided_at,omitempty"`
	CreatedAt    time.Time      `json:"created_at"`
}

type ScheduleTrigger string

const (
	TriggerTimer     ScheduleTrigger = "timer"
	TriggerGitChange ScheduleTrigger = "git_change"
)

// Schedule queues recurring or signal-gated autonomous goals (e.g. git_change commit reviews, daily digests).
type Schedule struct {
	ID             string          `json:"id"`
	ProjectID      string          `json:"project_id"`
	Name           string          `json:"name"`
	IntervalSec    int             `json:"interval_sec"`
	Label          string          `json:"label,omitempty"`
	SandboxMode    SandboxMode     `json:"sandbox_mode,omitempty"`
	TriggerMode    ScheduleTrigger `json:"trigger_mode,omitempty"`
	LastSeenSHA    string          `json:"last_seen_sha,omitempty"`
	TargetMode     RunMode         `json:"target_mode,omitempty"`
	DailyBudgetUSD float64         `json:"daily_budget_usd,omitempty"`
	Goal           string          `json:"goal"`
	VerifyCmd      string          `json:"verify_cmd,omitempty"`
	Enabled        bool            `json:"enabled"`
	LastRunAt      *time.Time      `json:"last_run_at,omitempty"`
	NextRunAt      time.Time       `json:"next_run_at"`
	CreatedAt      time.Time       `json:"created_at"`
}

// Meter gives the live model objective resource telemetry without prescribing behavior.
type Meter struct {
	ProjectName      string  `json:"project_name"`
	RunID            string  `json:"run_id,omitempty"`
	Depth            int     `json:"depth"`
	MaxDepth         int     `json:"max_depth"`
	ActiveRuns       int     `json:"active_runs"`
	MaxParallel      int     `json:"max_parallel"`
	BudgetUsedUSD    float64 `json:"budget_used_usd"`
	MaxBudgetUSD     float64 `json:"max_budget_usd"`
	ProjectTokens    int64   `json:"project_tokens"`
	ElapsedSec       int64   `json:"elapsed_sec"`
	PendingApprovals int     `json:"pending_approvals"`
	BoardPosts       int     `json:"board_posts"`
	StateFile        string  `json:"state_file"`
}

type OverviewStats struct {
	Projects         int     `json:"projects"`
	PendingRuns      int     `json:"pending_runs"`
	RunningRuns      int     `json:"running_runs"`
	IdleRuns         int     `json:"idle_runs"`
	WaitingRuns      int     `json:"waiting_runs"`
	DoneRuns         int     `json:"done_runs"`
	FailedRuns       int     `json:"failed_runs"`
	PendingApprovals int     `json:"pending_approvals"`
	TotalPosts       int     `json:"total_posts"`
	OpenTasks        int     `json:"open_tasks"`
	EnabledSchedules int     `json:"enabled_schedules"`
	ArchivedRuns     int     `json:"archived_runs"`
	TotalSpendUSD    float64 `json:"total_spend_usd"`
}
