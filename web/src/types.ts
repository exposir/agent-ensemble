// [INPUT]: 无外部运行时依赖，映射后端 internal/store 与 internal/daemon JSON 传输契约
// [OUTPUT]: 导出 Project、Run、RunFamilyDetail、RunTurn、Post、TeamTask、Approval、Schedule、OverviewData、SseEvent 与 AttachmentMeta 等前端全量类型
// [POS]: web/src 的前端类型真源，约束 API 客户端、Zustand 状态树与全部 UI 组件的数据边界
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
export type RunMode = "chief" | "team" | "swarm" | "solo";
export type SandboxMode =
  | "worktree"
  | "isolated"
  | "readonly"
  | "orbstack"
  | "none"
  | "";

export type RunStatus =
  | "pending"
  | "claimed"
  | "running"
  | "idle"
  | "waiting_approval"
  | "verifying"
  | "done"
  | "failed"
  | "cancelled";

export type TaskStatus = "open" | "in_progress" | "done" | "failed";

export type ApprovalMode = "auto" | "manual";
export type ApprovalStatus = "pending" | "approved" | "rejected";

export interface Project {
  id: string;
  name: string;
  path: string;
  default_agent: string;
  default_model: string;
  sandbox_mode: SandboxMode;
  max_parallel: number;
  max_depth: number;
  max_budget_usd: number;
  budget_used_usd: number;
  protected_paths?: string[];
  created_at: string;
  updated_at: string;
}

export interface RunTurn {
  seq: number;
  prompt: string;
  created_by: string;
  output?: string;
  error?: string;
  cost_usd?: number;
  input_tokens?: number;
  output_tokens?: number;
  duration_ms?: number;
  created_at: string;
  finished_at?: string;
}

export interface Run {
  id: string;
  project_id: string;
  parent_run_id?: string;
  depth: number;
  mode?: RunMode;
  label?: string;
  goal: string;
  turns?: RunTurn[];
  sandbox_mode?: SandboxMode;
  agent_cli?: string;
  model?: string;
  status: RunStatus;
  priority: number;
  claimed_by?: string;
  worktree_path?: string;
  branch_name?: string;
  verify_cmd?: string;
  depends_on?: string[];
  output?: string;
  last_error?: string;
  cost_usd: number;
  input_tokens: number;
  output_tokens: number;
  duration_ms: number;
  created_by: string;
  started_at?: string;
  finished_at?: string;
  created_at: string;
  updated_at: string;
  archived_at?: string;
}

export type PostKind =
  | "post"
  | "message"
  | "broadcast"
  | "finding"
  | "hypothesis"
  | "critique"
  | "rebuttal"
  | "question"
  | "blocker"
  | "ack"
  | "fyi"
  | "decision";

export interface Post {
  seq: number;
  project_id?: string;
  root_run_id?: string;
  channel: string;
  from_run: string;
  to_run?: string;
  kind?: PostKind;
  tag?: string;
  ref?: string;
  body: string;
  no_wake?: boolean;
  delivered_to?: string[];
  created_at: string;
}

export interface TeamTask {
  id: string;
  root_run_id: string;
  project_id: string;
  title: string;
  body?: string;
  status: TaskStatus;
  priority: number;
  assignee?: string;
  owner_run_id?: string;
  blocked_by?: string[];
  result?: string;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface Approval {
  id: string;
  project_id?: string;
  run_id?: string;
  category: string;
  title: string;
  context: string;
  options?: string[];
  recommended?: string;
  exec_cmd?: string;
  exec_dir?: string;
  status: ApprovalStatus;
  decision?: string;
  decision_note?: string;
  exec_output?: string;
  decided_at?: string;
  created_at: string;
}

export interface Schedule {
  id: string;
  project_id: string;
  name: string;
  interval_sec: number;
  label?: string;
  sandbox_mode?: SandboxMode;
  trigger_mode?: "timer" | "git_change";
  last_seen_sha?: string;
  target_mode?: RunMode;
  daily_budget_usd?: number;
  goal: string;
  verify_cmd?: string;
  enabled: boolean;
  last_run_at?: string;
  next_run_at: string;
  created_at: string;
}

export interface OverviewStats {
  projects: number;
  pending_runs: number;
  running_runs: number;
  idle_runs: number;
  waiting_runs: number;
  done_runs: number;
  failed_runs: number;
  pending_approvals: number;
  total_posts: number;
  open_tasks: number;
  enabled_schedules: number;
  archived_runs?: number;
  total_spend_usd: number;
}

export interface OverviewData {
  approval_mode?: ApprovalMode;
  stats: OverviewStats;
  projects: Project[];
  runs: Run[];
  archived_runs?: Run[];
  approvals: Approval[];
  posts: Post[];
  schedules: Schedule[];
  tasks: TeamTask[];
  live_headlines?: Record<string, string>;
}

export interface SseDeltaEvent {
  type: string;
  project_id?: string;
  ref_id?: string;
  message?: string;
  timestamp?: string;
  run?: Run;
  post?: Post;
  task?: TeamTask;
  approval?: Approval;
  project?: Project;
  headline?: string;
}

export interface DiffReport {
  work_dir: string;
  branch_name?: string;
  base_ref?: string;
  commits_ahead: number;
  uncommitted: number;
  changed_files: string[];
  stat: string;
  patch?: string;
  has_changes: boolean;
  exists: boolean;
}

export interface RunFamilyDetail {
  run: Run;
  family_runs: Run[];
  tasks: TeamTask[];
  posts: Post[];
}

export interface LiveLogResponse {
  id: string;
  status: RunStatus;
  log: string;
  updated_at: string;
}

export interface StateFileResponse {
  project: string;
  path: string;
  content: string;
}

export interface AttachmentMeta {
  id: string;
  name: string;
  stored_name: string;
  path: string;
  mime_type: string;
  size: number;
  is_image: boolean;
  url: string;
}
