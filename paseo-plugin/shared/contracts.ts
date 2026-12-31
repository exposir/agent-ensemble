import { defineRpc, defineSettings, defineSubscription } from "@getpaseo/plugin";
import { z } from "zod";

export const DEFAULT_ENSEMBLE_URL = "http://127.0.0.1:7337";

const ALLOWED_LOOPBACK_HOSTS = new Set(["127.0.0.1", "localhost", "::1", "[::1]"]);

/**
 * Shared single-source-of-truth loopback URL validator used by both client Settings UI
 * and server EnsembleClient proxy so client validation always matches server policy.
 */
export function validateLoopbackBaseUrl(raw: string): { ok: true; normalized: string } | { ok: false; error: string } {
  const trimmed = (raw ?? "").trim();
  if (!trimmed) {
    return { ok: false, error: "Agent Ensemble 地址不能为空" };
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return { ok: false, error: `无效的 Agent Ensemble 地址: ${trimmed}` };
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    return { ok: false, error: `仅允许 http/https 回环地址，拒绝协议 ${parsed.protocol}` };
  }
  if (parsed.username || parsed.password) {
    return { ok: false, error: "Agent Ensemble 地址不允许携带用户名或密码" };
  }
  const hostname = parsed.hostname.toLowerCase();
  if (!ALLOWED_LOOPBACK_HOSTS.has(hostname)) {
    return { ok: false, error: `仅允许连接本机回环地址 (127.0.0.1 / localhost / ::1)，拒绝 ${parsed.hostname}` };
  }
  if (parsed.pathname !== "/" && parsed.pathname !== "") {
    return { ok: false, error: "Agent Ensemble 地址不应包含路径" };
  }
  if (parsed.search || parsed.hash) {
    return { ok: false, error: "Agent Ensemble 地址不应包含查询参数或片段" };
  }
  return { ok: true, normalized: `${parsed.protocol}//${parsed.host}` };
}

/** Coerces Go nil JSON `null` / `undefined` to empty array `[]`. */
function nullishArray<T extends z.ZodType>(item: T) {
  return z.preprocess((v) => (v == null ? [] : v), z.array(item));
}

/** Coerces Go nullable JSON `null` to `undefined` for optional string fields. */
function nullishOptString() {
  return z.preprocess((v) => (v === null ? undefined : v), z.string().optional());
}

/** Coerces Go nullable JSON `null` / `undefined` to fallback string. */
function nullishString(fallback = "") {
  return z.preprocess((v) => (v == null ? fallback : v), z.string());
}

/** Coerces Go nil JSON `null` / `undefined` to `{}` for string-keyed maps. */
function nullishStringRecord() {
  return z.preprocess((v) => (v == null ? {} : v), z.record(z.string(), z.string()));
}

export const ensembleSettings = defineSettings({
  id: "preferences",
  scope: "host",
  version: 1,
  schema: z.object({
    baseUrl: z.string().default(DEFAULT_ENSEMBLE_URL),
    notifyOnDone: z.boolean().default(false),
    notifyOnApproval: z.boolean().default(true),
  }),
});

export const ProjectSchema = z
  .object({
    id: z.string(),
    name: z.string(),
    path: z.string(),
    default_agent: z.string().optional().default("agy"),
    default_model: z.string().optional().default("gemini-4-neon-high"),
    sandbox_mode: z.string().optional().default("worktree"),
    max_parallel: z.number().optional().default(4),
    max_depth: z.number().optional().default(3),
    max_budget_usd: z.number().optional().default(0),
    budget_used_usd: z.number().optional().default(0),
  })
  .passthrough();

export const RunTurnSchema = z
  .object({
    seq: z.number(),
    prompt: nullishString(""),
    created_by: nullishString("human"),
    output: nullishOptString(),
    error: nullishOptString(),
    cost_usd: z.number().optional(),
    input_tokens: z.number().optional(),
    output_tokens: z.number().optional(),
    duration_ms: z.number().optional(),
    created_at: nullishString(""),
    finished_at: nullishOptString(),
  })
  .passthrough();

export const RunSchema = z
  .object({
    id: z.string(),
    project_id: z.string(),
    parent_run_id: nullishOptString(),
    depth: z.number().default(0),
    mode: nullishOptString(),
    label: nullishOptString(),
    goal: nullishString(""),
    turns: z.preprocess((v) => (v === null ? undefined : v), z.array(RunTurnSchema).optional()),
    sandbox_mode: nullishOptString(),
    agent_cli: nullishOptString(),
    model: nullishOptString(),
    status: z.string(),
    priority: z.number().optional().default(50),
    branch_name: nullishOptString(),
    output: nullishOptString(),
    last_error: nullishOptString(),
    cost_usd: z.number().optional().default(0),
    input_tokens: z.number().optional().default(0),
    output_tokens: z.number().optional().default(0),
    duration_ms: z.number().optional().default(0),
    created_by: nullishString("human"),
    created_at: nullishString(""),
    updated_at: nullishString(""),
    archived_at: nullishOptString(),
  })
  .passthrough();

export const PostSchema = z
  .object({
    seq: z.number(),
    project_id: nullishOptString(),
    root_run_id: nullishOptString(),
    channel: nullishString(""),
    from_run: nullishString(""),
    to_run: nullishOptString(),
    kind: nullishOptString(),
    tag: nullishOptString(),
    body: nullishString(""),
    created_at: nullishString(""),
  })
  .passthrough();

export const TeamTaskSchema = z
  .object({
    id: z.string(),
    root_run_id: z.string(),
    project_id: z.string(),
    title: z.string(),
    body: nullishOptString(),
    status: z.string(),
    priority: z.number().optional().default(50),
    assignee: nullishOptString(),
    owner_run_id: nullishOptString(),
    blocked_by: z.preprocess((v) => (v == null ? undefined : v), z.array(z.string()).optional()),
    result: nullishOptString(),
    created_by: nullishString(""),
    created_at: nullishOptString(),
    updated_at: nullishString(""),
  })
  .passthrough();

export const ApprovalSchema = z
  .object({
    id: z.string(),
    project_id: nullishOptString(),
    run_id: nullishOptString(),
    category: nullishString(""),
    title: z.string(),
    context: nullishString(""),
    exec_cmd: nullishOptString(),
    exec_dir: nullishOptString(),
    status: z.string(),
    decision: nullishOptString(),
    created_at: nullishString(""),
  })
  .passthrough();

export const OverviewStatsSchema = z
  .object({
    projects: z.number().default(0),
    pending_runs: z.number().default(0),
    running_runs: z.number().default(0),
    idle_runs: z.number().default(0),
    waiting_runs: z.number().default(0),
    done_runs: z.number().default(0),
    failed_runs: z.number().default(0),
    pending_approvals: z.number().default(0),
    total_posts: z.number().default(0),
    open_tasks: z.number().default(0),
    enabled_schedules: z.number().default(0),
    archived_runs: z.number().optional().default(0),
    total_spend_usd: z.number().default(0),
  })
  .passthrough();

export const OverviewDataSchema = z
  .object({
    approval_mode: z.enum(["auto", "manual"]).optional().default("auto"),
    stats: OverviewStatsSchema,
    projects: nullishArray(ProjectSchema),
    runs: nullishArray(RunSchema),
    archived_runs: nullishArray(RunSchema),
    approvals: nullishArray(ApprovalSchema),
    posts: nullishArray(PostSchema),
    tasks: nullishArray(TeamTaskSchema),
    live_headlines: nullishStringRecord(),
  })
  .passthrough();

export const DiffReportSchema = z
  .object({
    work_dir: nullishString(""),
    branch_name: nullishOptString(),
    base_ref: nullishOptString(),
    commits_ahead: z.number().optional().default(0),
    uncommitted: z.number().optional().default(0),
    changed_files: nullishArray(z.string()),
    stat: nullishString(""),
    patch: nullishOptString(),
    has_changes: z.boolean().optional().default(false),
    exists: z.boolean().optional().default(false),
  })
  .passthrough();

export const LiveLogResponseSchema = z
  .object({
    id: z.string(),
    status: z.string(),
    log: nullishString(""),
    updated_at: nullishString(""),
  })
  .passthrough();

export type Project = z.infer<typeof ProjectSchema>;
export type RunTurn = z.infer<typeof RunTurnSchema>;
export type Run = z.infer<typeof RunSchema>;
export type Post = z.infer<typeof PostSchema>;
export type TeamTask = z.infer<typeof TeamTaskSchema>;
export type Approval = z.infer<typeof ApprovalSchema>;
export type OverviewStats = z.infer<typeof OverviewStatsSchema>;
export type OverviewData = z.infer<typeof OverviewDataSchema>;
export type DiffReport = z.infer<typeof DiffReportSchema>;
export type LiveLogResponse = z.infer<typeof LiveLogResponseSchema>;

export const getOverviewRpc = defineRpc({
  name: "ensemble.overview.get",
  input: z.object({}),
  output: z.object({
    online: z.boolean(),
    baseUrl: z.string(),
    error: z.string().optional(),
    data: OverviewDataSchema.optional(),
  }),
});

export const getRunFamilyRpc = defineRpc({
  name: "ensemble.run.family",
  input: z.object({ id: z.string().min(1) }),
  output: z.object({
    run: RunSchema,
    family_runs: nullishArray(RunSchema),
    tasks: nullishArray(TeamTaskSchema),
    posts: nullishArray(PostSchema),
  }),
});

export const getLiveLogRpc = defineRpc({
  name: "ensemble.run.live",
  input: z.object({ id: z.string().min(1) }),
  output: LiveLogResponseSchema,
});

export const getDiffRpc = defineRpc({
  name: "ensemble.run.diff",
  input: z.object({ id: z.string().min(1) }),
  output: DiffReportSchema,
});

export const createRunRpc = defineRpc({
  name: "ensemble.run.create",
  input: z.object({
    projectId: z.string().min(1),
    mode: z.enum(["team", "swarm", "chief", "solo"]).default("swarm"),
    goal: z.string().min(1),
    workers: z.number().int().min(0).max(16).optional(),
    agentCli: z.string().optional(),
    model: z.string().optional(),
    sandboxMode: z.string().optional(),
    verifyCmd: z.string().optional(),
  }),
  output: z.object({
    run: RunSchema,
  }),
});

export const steerRunRpc = defineRpc({
  name: "ensemble.run.steer",
  input: z.object({
    id: z.string().min(1),
    message: z.string().min(1),
    deliver: z.enum(["gateway", "blackboard"]).optional(),
    wakeWorkers: z.number().int().min(-1).max(16).optional(),
  }),
  output: z.object({
    ok: z.boolean(),
    queued: z.boolean().optional(),
    run: RunSchema.optional(),
  }),
});

export const runActionRpc = defineRpc({
  name: "ensemble.run.action",
  input: z.object({
    id: z.string().min(1),
    action: z.enum(["cancel", "close", "retry-failed", "archive", "unarchive"]),
    message: z.string().optional(),
  }),
  output: z.object({
    ok: z.boolean(),
    summary: z.string(),
  }),
});

export const renameRunRpc = defineRpc({
  name: "ensemble.runs.rename",
  input: z.object({
    id: z.string().min(1),
    label: z.string().min(1),
  }),
  output: z.object({
    run: RunSchema,
  }),
});

export const SwarmScaleResultSchema = z
  .object({
    root: RunSchema,
    woken: nullishArray(RunSchema),
    spawned: nullishArray(RunSchema),
    cancelled: nullishArray(RunSchema),
    pool_size: z.number().default(0),
    active_size: z.number().default(0),
  })
  .passthrough();

export type SwarmScaleResult = z.infer<typeof SwarmScaleResultSchema>;

export const scaleSwarmRpc = defineRpc({
  name: "ensemble.runs.scale",
  input: z.object({
    id: z.string().min(1),
    add: z.number().int().min(1).max(16).optional(),
    target: z.number().int().min(1).max(16).optional(),
  }),
  output: SwarmScaleResultSchema,
});

export const decideApprovalRpc = defineRpc({
  name: "ensemble.approval.decide",
  input: z.object({
    id: z.string().min(1),
    decision: z.enum(["approved", "rejected"]),
    note: z.string().optional(),
  }),
  output: z.object({
    ok: z.boolean(),
    status: z.string(),
  }),
});

export const setApprovalModeRpc = defineRpc({
  name: "ensemble.settings.approval-mode",
  input: z.object({
    mode: z.enum(["auto", "manual"]),
  }),
  output: z.object({
    mode: z.enum(["auto", "manual"]),
  }),
});

export const startDaemonRpc = defineRpc({
  name: "ensemble.daemon.start",
  input: z.object({}),
  output: z.object({
    ok: z.boolean(),
    online: z.boolean(),
    message: z.string(),
  }),
});

export const watchEventsSub = defineSubscription({
  name: "ensemble.events.watch",
  input: z.object({}),
  event: z.object({
    kind: z.enum(["status", "delta", "heartbeat"]),
    online: z.boolean(),
    eventType: z.string().optional(),
    runStatus: z.string().optional(),
    refId: z.string().optional(),
    projectId: z.string().optional(),
    message: z.string().optional(),
    headline: z.string().optional(),
    timestamp: z.string(),
  }),
});
