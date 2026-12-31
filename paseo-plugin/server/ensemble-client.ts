// [INPUT]: 依赖 shared/contracts.ts 的 Zod 契约与标准库 fetch/URL/AbortController
// [OUTPUT]: 导出 EnsembleClient、EnsembleClientError、normalizeEnsembleBaseUrl 及读写超时常量
// [POS]: Paseo 插件 Server 运行时访问本机 Agent Ensemble daemon HTTP API 的唯一代理客户端
import { z } from "zod";
import { DEFAULT_ENSEMBLE_URL, DiffReportSchema, LiveLogResponseSchema, OverviewDataSchema, PostSchema, RunSchema, SwarmScaleResultSchema, TeamTaskSchema, validateLoopbackBaseUrl, type DiffReport, type LiveLogResponse, type OverviewData, type Post, type Run, type SwarmScaleResult, type TeamTask } from "../shared/contracts.ts";

export const DEFAULT_READ_TIMEOUT_MS = 8_000;
export const DEFAULT_WRITE_TIMEOUT_MS = 15_000;

export type EnsembleClientErrorCode =
  | "invalid_url"
  | "timeout"
  | "network"
  | "http"
  | "invalid_response";

export class EnsembleClientError extends Error {
  readonly code: EnsembleClientErrorCode;
  readonly status?: number;

  constructor(
    message: string,
    code: EnsembleClientErrorCode,
    options: { status?: number; cause?: unknown } = {},
  ) {
    super(message, options.cause === undefined ? undefined : { cause: options.cause });
    this.name = "EnsembleClientError";
    this.code = code;
    this.status = options.status;
  }
}

/**
 * Validates and normalizes the daemon base URL. Only loopback http(s) origins are accepted so a
 * malicious or mis-typed setting can never turn this proxy into an SSRF primitive.
 */
export function normalizeEnsembleBaseUrl(raw: string): string {
  const checked = validateLoopbackBaseUrl(raw);
  if (!checked.ok) {
    throw new EnsembleClientError(checked.error, "invalid_url");
  }
  return checked.normalized;
}

const RunFamilyDetailSchema = z.object({
  run: RunSchema,
  family_runs: z.array(RunSchema).default([]),
  tasks: z.array(TeamTaskSchema).default([]),
  posts: z.array(PostSchema).default([]),
});

export interface RunFamilyDetail {
  run: Run;
  family_runs: Run[];
  tasks: TeamTask[];
  posts: Post[];
}

export interface CreateRunInput {
  projectId: string;
  mode?: "team" | "swarm" | "chief" | "solo";
  goal: string;
  workers?: number;
  agentCli?: string;
  model?: string;
  sandboxMode?: string;
  verifyCmd?: string;
}

export type SteerDeliver = "gateway" | "blackboard";

export type RunActionName = "cancel" | "close" | "retry-failed" | "archive" | "unarchive";

export interface EnsembleClientOptions {
  baseUrl?: string;
  fetchImpl?: typeof fetch;
  readTimeoutMs?: number;
  writeTimeoutMs?: number;
}

interface RawResponse {
  status: number;
  headers: Headers;
  data: unknown;
}

function parseWithSchema<S extends z.ZodType>(
  schema: S,
  data: unknown,
  context: string,
): z.output<S> {
  const parsed = schema.safeParse(data);
  if (!parsed.success) {
    const issue = parsed.error.issues[0];
    const detail = issue ? `${issue.path.join(".") || "root"}: ${issue.message}` : "schema mismatch";
    throw new EnsembleClientError(`${context} 响应结构无效 (${detail})`, "invalid_response");
  }
  return parsed.data;
}

function extractErrorMessage(data: unknown, fallback: string): string {
  if (data && typeof data === "object") {
    const rec = data as Record<string, unknown>;
    if (typeof rec.error === "string" && rec.error.trim()) return rec.error.trim();
    if (typeof rec.message === "string" && rec.message.trim()) return rec.message.trim();
  }
  return fallback;
}

function numberField(data: unknown, field: string): number {
  if (data && typeof data === "object") {
    const value = (data as Record<string, unknown>)[field];
    if (typeof value === "number" && Number.isFinite(value)) return value;
  }
  return 0;
}

function stringField(data: unknown, field: string): string | undefined {
  if (data && typeof data === "object") {
    const value = (data as Record<string, unknown>)[field];
    if (typeof value === "string" && value.trim()) return value;
  }
  return undefined;
}

export class EnsembleClient {
  private base: string;
  private readonly fetchImpl: typeof fetch;
  private readonly readTimeoutMs: number;
  private readonly writeTimeoutMs: number;

  constructor(options: EnsembleClientOptions = {}) {
    this.base = normalizeEnsembleBaseUrl(options.baseUrl ?? DEFAULT_ENSEMBLE_URL);
    this.fetchImpl =
      options.fetchImpl ??
      ((input: RequestInfo | URL, init?: RequestInit) => globalThis.fetch(input, init));
    this.readTimeoutMs = options.readTimeoutMs ?? DEFAULT_READ_TIMEOUT_MS;
    this.writeTimeoutMs = options.writeTimeoutMs ?? DEFAULT_WRITE_TIMEOUT_MS;
  }

  get baseUrl(): string {
    return this.base;
  }

  /** Validates before mutating so an invalid setting never poisons the active loopback target. */
  setBaseUrl(raw: string): string {
    const next = normalizeEnsembleBaseUrl(raw);
    this.base = next;
    return next;
  }

  async probeOnline(timeoutMs = 2_000): Promise<boolean> {
    try {
      await this.request("GET", "/api/overview", {
        headers: { "X-Ensemble-Slim": "1" },
        timeoutMs,
      });
      return true;
    } catch {
      return false;
    }
  }

  async fetchOverviewSlim(): Promise<OverviewData> {
    const { data } = await this.request("GET", "/api/overview", {
      headers: { "X-Ensemble-Slim": "1" },
    });
    return parseWithSchema(OverviewDataSchema, data, "GET /api/overview");
  }

  async getRunFamily(id: string): Promise<RunFamilyDetail> {
    const encoded = encodeURIComponent(id);
    const { data } = await this.request("GET", `/api/runs/${encoded}?family=1`);
    return parseWithSchema(RunFamilyDetailSchema, data, `GET /api/runs/${id}?family=1`);
  }

  async getLiveLog(id: string): Promise<LiveLogResponse> {
    const encoded = encodeURIComponent(id);
    const { data } = await this.request("GET", `/api/runs/${encoded}/live`);
    return parseWithSchema(LiveLogResponseSchema, data, `GET /api/runs/${id}/live`);
  }

  async getDiff(id: string): Promise<DiffReport> {
    const encoded = encodeURIComponent(id);
    const { data } = await this.request("GET", `/api/runs/${encoded}/diff`);
    return parseWithSchema(DiffReportSchema, data, `GET /api/runs/${id}/diff`);
  }

  async createRun(input: CreateRunInput): Promise<{ run: Run }> {
    const body: Record<string, unknown> = {
      project_id: input.projectId,
      mode: input.mode ?? "swarm",
      goal: input.goal,
    };
    if (typeof input.workers === "number") body.workers = input.workers;
    // Empty strings are omitted on purpose: the daemon applies its unified defaults
    // (agy / gemini-4-neon-high for both root and workers) only when fields are absent.
    const agentCli = input.agentCli?.trim();
    if (agentCli) body.agent_cli = agentCli;
    const model = input.model?.trim();
    if (model) body.model = model;
    const sandboxMode = input.sandboxMode?.trim();
    if (sandboxMode) body.sandbox_mode = sandboxMode;
    const verifyCmd = input.verifyCmd?.trim();
    if (verifyCmd) body.verify_cmd = verifyCmd;

    const { data } = await this.request("POST", "/api/runs", { body });
    const run = parseWithSchema(RunSchema, data, "POST /api/runs");
    return { run };
  }

  async steerRun(
    id: string,
    message: string,
    deliver?: SteerDeliver,
    wakeWorkers?: number,
  ): Promise<{ ok: boolean; queued: boolean; run: Run }> {
    const encoded = encodeURIComponent(id);
    const body: Record<string, unknown> = { message, deliver };
    if (deliver === "blackboard" && wakeWorkers !== undefined) {
      body.wake_workers = wakeWorkers;
    }
    const { data, headers } = await this.request("POST", `/api/runs/${encoded}/steer`, {
      body,
    });
    const run = parseWithSchema(RunSchema, data, `POST /api/runs/${id}/steer`);
    return { ok: true, queued: headers.get("x-ensemble-queued") === "1", run };
  }

  async renameRun(id: string, label: string): Promise<{ run: Run }> {
    const encoded = encodeURIComponent(id);
    const { data } = await this.request("POST", `/api/runs/${encoded}/rename`, {
      body: { label },
    });
    const run = parseWithSchema(RunSchema, data, `POST /api/runs/${id}/rename`);
    return { run };
  }

  async scaleSwarm(
    id: string,
    input: { add?: number; target?: number },
  ): Promise<SwarmScaleResult> {
    const encoded = encodeURIComponent(id);
    const body: Record<string, number> = {};
    if (typeof input.add === "number" && input.add > 0) body.add = input.add;
    if (typeof input.target === "number" && input.target > 0) body.target = input.target;
    const { data } = await this.request("POST", `/api/runs/${encoded}/scale`, {
      body,
    });
    return parseWithSchema(SwarmScaleResultSchema, data, `POST /api/runs/${id}/scale`);
  }

  async runAction(
    id: string,
    action: RunActionName,
    message?: string,
  ): Promise<{ ok: boolean; summary: string }> {
    const encoded = encodeURIComponent(id);
    switch (action) {
      case "cancel": {
        await this.request("POST", `/api/runs/${encoded}/cancel`, { body: {} });
        return { ok: true, summary: `已取消会话 ${id}` };
      }
      case "close": {
        const { data } = await this.request("POST", `/api/runs/${encoded}/close`, { body: {} });
        const closed = numberField(data, "closed");
        return { ok: true, summary: `已关闭团队 ${id}（关闭 ${closed} 个子会话）` };
      }
      case "retry-failed": {
        const { data } = await this.request("POST", `/api/runs/${encoded}/retry-failed`, {
          body: { message: message ?? "" },
        });
        const retried = numberField(data, "retried");
        return { ok: true, summary: `已重试 ${retried} 个失败会话` };
      }
      case "archive":
      case "unarchive": {
        const archived = action === "archive";
        const { data } = await this.request("POST", `/api/runs/${encoded}/archive`, {
          body: { archived },
        });
        const affected = numberField(data, "affected");
        const verb = archived ? "已归档" : "已恢复";
        return { ok: true, summary: `${verb}会话 ${id}（影响 ${affected} 条）` };
      }
    }
  }

  async decideApproval(
    id: string,
    decision: "approved" | "rejected",
    note?: string,
  ): Promise<{ ok: boolean; status: string }> {
    const encoded = encodeURIComponent(id);
    const { data } = await this.request("POST", `/api/approvals/${encoded}/decide`, {
      body: { status: decision, decision, note: note ?? "" },
    });
    const status = stringField(data, "status") ?? decision;
    return { ok: true, status };
  }

  async setApprovalMode(mode: "auto" | "manual"): Promise<{ mode: "auto" | "manual" }> {
    const { data } = await this.request("POST", "/api/settings/approval-mode", {
      body: { mode },
    });
    const returned = stringField(data, "mode");
    if (returned !== "auto" && returned !== "manual") {
      throw new EnsembleClientError(
        "POST /api/settings/approval-mode 响应缺少有效 mode",
        "invalid_response",
      );
    }
    return { mode: returned };
  }

  private async request(
    method: "GET" | "POST" | "PUT" | "PATCH" | "DELETE",
    path: string,
    options: { body?: unknown; headers?: Record<string, string>; timeoutMs?: number } = {},
  ): Promise<RawResponse> {
    const isWrite = method !== "GET";
    const timeoutMs = options.timeoutMs ?? (isWrite ? this.writeTimeoutMs : this.readTimeoutMs);
    const url = `${this.base}${path}`;
    const headers: Record<string, string> = {
      Accept: "application/json",
      ...(options.headers ?? {}),
    };
    if (isWrite) {
      headers["Content-Type"] = "application/json";
      headers["X-Ensemble-CSRF"] = "1";
    }

    const controller = new AbortController();
    let timedOut = false;
    let timer: ReturnType<typeof setTimeout> | undefined;

    const timeoutPromise = new Promise<never>((_, reject) => {
      timer = setTimeout(() => {
        timedOut = true;
        controller.abort();
        reject(
          new EnsembleClientError(
            `请求 Agent Ensemble 超时 (${timeoutMs}ms): ${method} ${path}`,
            "timeout",
          ),
        );
      }, timeoutMs);
    });

    const perform = async (): Promise<{ status: number; headers: Headers; raw: string }> => {
      const res = await this.fetchImpl(url, {
        method,
        headers,
        body: isWrite ? JSON.stringify(options.body ?? {}) : undefined,
        signal: controller.signal,
        redirect: "error",
      });
      const raw = await res.text();
      return { status: res.status, headers: res.headers, raw };
    };

    try {
      let status: number;
      let responseHeaders: Headers;
      let raw: string;
      try {
        const result = await Promise.race([perform(), timeoutPromise]);
        status = result.status;
        responseHeaders = result.headers;
        raw = result.raw;
      } catch (err) {
        if (err instanceof EnsembleClientError) throw err;
        if (timedOut) {
          throw new EnsembleClientError(
            `请求 Agent Ensemble 超时 (${timeoutMs}ms): ${method} ${path}`,
            "timeout",
            { cause: err },
          );
        }
        const detail = err instanceof Error ? err.message : String(err);
        throw new EnsembleClientError(
          `无法连接 Agent Ensemble daemon (${this.base}): ${detail}`,
          "network",
          { cause: err },
        );
      }

      let data: unknown;
      if (raw.trim()) {
        try {
          data = JSON.parse(raw);
        } catch {
          if (status >= 200 && status < 300) {
            throw new EnsembleClientError(
              `Agent Ensemble 返回了无效 JSON (${method} ${path})`,
              "invalid_response",
              { status },
            );
          }
        }
      }

      if (status < 200 || status >= 300) {
        const message = extractErrorMessage(data, raw.trim() || `HTTP ${status}`);
        throw new EnsembleClientError(
          `Agent Ensemble 请求失败 (HTTP ${status}): ${message}`,
          "http",
          { status },
        );
      }

      return { status, headers: responseHeaders, data };
    } finally {
      if (timer !== undefined) clearTimeout(timer);
    }
  }
}
