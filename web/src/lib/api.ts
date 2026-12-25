// [INPUT]: 依赖浏览器 fetch API 与 ../types 全量后端响应契约类型
// [OUTPUT]: 导出 api 单例客户端（getOverview Slim 请求、getRun、archiveRun、uploadAttachment、dispatchToChief、createRun、steerRun、retryFailedTeam、createSchedule/deleteSchedule/triggerSchedule 等）
// [POS]: web/src/lib 的唯一 HTTP 通信出口，统一 JSON 解析、错误提取与 Slim 概览请求头注入
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type {
  Approval,
  ApprovalMode,
  ApprovalStatus,
  AttachmentMeta,
  DiffReport,
  LiveLogResponse,
  OverviewData,
  Post,
  Project,
  Run,
  RunMode,
  SandboxMode,
  Schedule,
  StateFileResponse,
  TeamTask,
} from "../types";

async function requestJSON<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, init);
  if (!res.ok) {
    const text = await res.text();
    let msg = text;
    try {
      const parsed = JSON.parse(text);
      if (parsed && parsed.error) msg = parsed.error;
    } catch {
      // keep raw error text
    }
    throw new Error(msg || `HTTP ${res.status}`);
  }
  return res.json() as Promise<T>;
}

export const api = {
  getOverview: () =>
    requestJSON<OverviewData>("/api/overview", {
      headers: { "X-Ensemble-Slim": "1" },
    }),

  getRun: (id: string) =>
    requestJSON<Run>(`/api/runs/${encodeURIComponent(id)}`),

  archiveRun: (id: string, archived = true) =>
    requestJSON<{ id: string; archived: boolean; affected: number }>(
      `/api/runs/${encodeURIComponent(id)}/archive`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ archived }),
      },
    ),

  uploadAttachment: (file: File) => {
    const form = new FormData();
    form.append("file", file);
    return requestJSON<AttachmentMeta>("/api/attachments", {
      method: "POST",
      body: form,
    });
  },

  createProject: (payload: {
    name: string;
    path: string;
    default_agent?: string;
    default_model?: string;
    sandbox_mode?: SandboxMode;
  }) =>
    requestJSON<Project>("/api/projects", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }),

  createRun: (payload: {
    project_id: string;
    mode: RunMode;
    goal: string;
    workers?: number;
    tasks?: string[];
    agent_cli?: string;
    model?: string;
    sandbox_mode?: SandboxMode;
    verify_cmd?: string;
  }) =>
    requestJSON<Run>("/api/runs", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }),

  dispatchToChief: (
    projectId: string,
    payload: {
      message: string;
      agent_cli?: string;
      model?: string;
      sandbox_mode?: SandboxMode;
      verify_cmd?: string;
    },
  ) =>
    requestJSON<{ run: Run; created: boolean; queued_to_mailbox: boolean }>(
      `/api/projects/${encodeURIComponent(projectId)}/chief`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      },
    ),

  steerRun: (id: string, message: string) =>
    requestJSON<Run>(`/api/runs/${encodeURIComponent(id)}/steer`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ message }),
    }),

  cancelRun: (id: string) =>
    requestJSON<{ status: string }>(
      `/api/runs/${encodeURIComponent(id)}/cancel`,
      { method: "POST" },
    ),

  closeTeam: (id: string) =>
    requestJSON<{ status: string; closed: number }>(
      `/api/runs/${encodeURIComponent(id)}/close`,
      { method: "POST" },
    ),

  retryFailedTeam: (id: string, message = "") =>
    requestJSON<{ retried: number; runs: Run[] }>(
      `/api/runs/${encodeURIComponent(id)}/retry-failed`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ message }),
      },
    ),

  createTask: (payload: {
    root_run_id: string;
    title: string;
    body?: string;
    blocked_by?: string[];
  }) =>
    requestJSON<TeamTask>("/api/tasks", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }),

  setRunPriority: (id: string, priority: number) =>
    requestJSON<Run>(`/api/runs/${encodeURIComponent(id)}/priority`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ priority }),
    }),

  getLiveLog: (id: string) =>
    requestJSON<LiveLogResponse>(`/api/runs/${encodeURIComponent(id)}/live`),

  getRunDiff: (id: string) =>
    requestJSON<DiffReport>(`/api/runs/${encodeURIComponent(id)}/diff`),

  landWorktree: (id: string, cleanup = true) =>
    requestJSON<{
      commit_sha: string;
      fast_forward: boolean;
      already_up_to_date: boolean;
      cleaned: boolean;
    }>(`/api/runs/${encodeURIComponent(id)}/land`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ cleanup }),
    }),

  cleanWorktree: (id: string, force = false) =>
    requestJSON<{ status: string }>(
      `/api/runs/${encodeURIComponent(id)}/clean`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ force }),
      },
    ),

  decideApproval: (
    id: string,
    payload: { status: ApprovalStatus; decision: string; note: string },
  ) =>
    requestJSON<Approval>(`/api/approvals/${encodeURIComponent(id)}/decide`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }),

  setApprovalMode: (mode: ApprovalMode) =>
    requestJSON<{ mode: ApprovalMode }>("/api/settings/approval-mode", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ mode }),
    }),

  postBoard: (payload: {
    project_id?: string;
    root_run_id?: string;
    channel?: string;
    from_run?: string;
    to_run?: string;
    tag?: string;
    ref?: string;
    kind?: string;
    body: string;
  }) =>
    requestJSON<Post>("/api/board", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }),

  getStateFile: (projectName: string) =>
    requestJSON<StateFileResponse>(
      `/api/state?project=${encodeURIComponent(projectName)}`,
    ),

  saveStateFile: (projectName: string, content: string) =>
    requestJSON<{ path: string; status: string }>("/api/state", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ project: projectName, content }),
    }),

  createSchedule: (payload: {
    project_id: string;
    name: string;
    interval_sec: number;
    sandbox_mode?: SandboxMode;
    trigger_mode?: "timer" | "git_change";
    target_mode?: RunMode;
    daily_budget_usd?: number;
    goal: string;
    verify_cmd?: string;
  }) =>
    requestJSON<Schedule>("/api/schedules", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }),

  deleteSchedule: (id: string) =>
    requestJSON<{ status: string }>(
      `/api/schedules/${encodeURIComponent(id)}`,
      { method: "DELETE" },
    ),

  triggerSchedule: (id: string, action: "run" | "toggle") =>
    requestJSON<unknown>(
      `/api/schedules/${encodeURIComponent(id)}/${action}`,
      { method: "POST" },
    ),
};
