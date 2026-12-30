// [INPUT]: 依赖 @getpaseo/plugin/server 通知类型、ensemble-client 回环地址校验、shared/helpers.ts 标题清洗与标准库 fetch/ReadableStream/AbortController
// [OUTPUT]: 导出 EnsembleEventBridge、WatchEvent 与通知去重/重连/广播能力
// [POS]: Paseo 插件 Server 运行时的后台 SSE 桥接层，把本机 Agent Ensemble /api/events 转成订阅事件与手机推送
import type {
  PluginNotificationSendInput,
  PluginNotificationSendResult,
} from "@getpaseo/plugin/server";
import { formatRunDisplayTitle, stripSwarmGoalBoilerplate } from "../shared/helpers.ts";
import { normalizeEnsembleBaseUrl } from "./ensemble-client.ts";

const DEFAULT_BACKOFF_MS = [1_000, 2_000, 5_000, 10_000];
const DEFAULT_HEARTBEAT_MS = 25_000;
const DEFAULT_MAX_SEEN_KEYS = 200;
const MAX_SSE_FRAME_BYTES = 512 * 1024;
const NOTIFICATION_SCREEN_ID = "console";

export interface WatchEvent {
  kind: "status" | "delta" | "heartbeat";
  online: boolean;
  eventType?: string;
  runStatus?: string;
  refId?: string;
  projectId?: string;
  message?: string;
  headline?: string;
  timestamp: string;
}

export type WatchEventListener = (event: WatchEvent) => void;

export type NotificationSender = (
  input: PluginNotificationSendInput,
) => Promise<PluginNotificationSendResult>;

export interface NotifySettings {
  notifyOnDone: boolean;
  notifyOnApproval: boolean;
}

export interface EnsembleEventBridgeOptions {
  baseUrl: string;
  getNotifySettings?: () => NotifySettings;
  sendNotification?: NotificationSender;
  fetchImpl?: typeof fetch;
  backoffMs?: number[];
  heartbeatMs?: number;
  now?: () => Date;
  maxSeenKeys?: number;
  /** Background bridge starts connecting on construction unless explicitly disabled. */
  autoStart?: boolean;
}

interface DaemonRunPayload {
  id?: unknown;
  depth?: unknown;
  parent_run_id?: unknown;
  label?: unknown;
  goal?: unknown;
  status?: unknown;
  last_error?: unknown;
  updated_at?: unknown;
  turns?: unknown;
  project_id?: unknown;
}

interface DaemonApprovalPayload {
  id?: unknown;
  status?: unknown;
  title?: unknown;
  context?: unknown;
  project_id?: unknown;
  run_id?: unknown;
}

interface DaemonEventPayload {
  type?: unknown;
  project_id?: unknown;
  ref_id?: unknown;
  message?: unknown;
  headline?: unknown;
  timestamp?: unknown;
  run?: DaemonRunPayload;
  approval?: DaemonApprovalPayload;
}

function nonEmptyString(value: unknown): string | undefined {
  return typeof value === "string" && value.trim() ? value.trim() : undefined;
}

function clipText(text: string, maxLen: number): string {
  const compact = text.replace(/\s+/g, " ").trim();
  if (compact.length <= maxLen) return compact;
  return `${compact.slice(0, Math.max(0, maxLen - 1))}…`;
}

export class EnsembleEventBridge {
  private base: string;
  private readonly getNotifySettings?: () => NotifySettings;
  private readonly sendNotification?: NotificationSender;
  private readonly fetchImpl: typeof fetch;
  private readonly backoffMs: number[];
  private readonly heartbeatMs: number;
  private readonly now: () => Date;
  private readonly maxSeenKeys: number;

  private readonly listeners = new Set<WatchEventListener>();
  private readonly seenKeys = new Set<string>();

  private online = false;
  private running = false;
  private generation = 0;
  private abortController: AbortController | null = null;
  private sleepTimer: ReturnType<typeof setTimeout> | null = null;
  private sleepWake: (() => void) | null = null;
  private heartbeatTimer: ReturnType<typeof setInterval> | null = null;

  private currentEvent: string | undefined;
  private dataLines: string[] = [];
  private dataBytes = 0;

  constructor(options: EnsembleEventBridgeOptions) {
    this.base = normalizeEnsembleBaseUrl(options.baseUrl);
    this.getNotifySettings = options.getNotifySettings;
    this.sendNotification = options.sendNotification;
    this.fetchImpl =
      options.fetchImpl ??
      ((input: RequestInfo | URL, init?: RequestInit) => globalThis.fetch(input, init));
    this.backoffMs =
      options.backoffMs && options.backoffMs.length > 0
        ? options.backoffMs.map((ms) => Math.max(0, ms))
        : DEFAULT_BACKOFF_MS;
    this.heartbeatMs = options.heartbeatMs ?? DEFAULT_HEARTBEAT_MS;
    this.now = options.now ?? (() => new Date());
    this.maxSeenKeys = Math.max(1, options.maxSeenKeys ?? DEFAULT_MAX_SEEN_KEYS);
    if (options.autoStart !== false) this.start();
  }

  get baseUrl(): string {
    return this.base;
  }

  isOnline(): boolean {
    return this.online;
  }

  subscriberCount(): number {
    return this.listeners.size;
  }

  start(): void {
    if (this.running) return;
    this.running = true;
    this.generation += 1;
    this.startHeartbeat();
    const gen = this.generation;
    void this.connectLoop(gen);
  }

  /** Validates and switches target; an active connection restarts smoothly against the new URL. */
  setBaseUrl(raw: string): string {
    const next = normalizeEnsembleBaseUrl(raw);
    const changed = next !== this.base;
    this.base = next;
    if (changed && this.running) this.reconnect();
    return next;
  }

  reconnect(): void {
    if (!this.running) return;
    this.generation += 1;
    const gen = this.generation;
    this.abortController?.abort();
    this.abortController = null;
    this.resetParser();
    this.wakeSleep();
    void this.connectLoop(gen);
  }

  subscribe(listener: WatchEventListener): () => void {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  stop(): void {
    this.running = false;
    this.generation += 1;
    this.abortController?.abort();
    this.abortController = null;
    if (this.heartbeatTimer) {
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
    }
    this.wakeSleep();
    this.resetParser();
    this.online = false;
    this.listeners.clear();
  }

  private async connectLoop(gen: number): Promise<void> {
    let attempt = 0;
    while (this.running && gen === this.generation) {
      const controller = new AbortController();
      this.abortController = controller;
      try {
        const res = await this.fetchImpl(`${this.base}/api/events`, {
          method: "GET",
          headers: { Accept: "text/event-stream" },
          signal: controller.signal,
          redirect: "error",
        });
        if (!res.ok || !res.body) {
          throw new Error(`SSE HTTP ${res.status}`);
        }
        if (!this.running || gen !== this.generation) {
          try {
            await res.body.cancel();
          } catch {
            // stream already closed by abort
          }
          break;
        }
        attempt = 0;
        this.resetParser();
        this.setOnline(true, "connected");
        await this.consumeStream(res.body, gen);
      } catch {
        // Connection errors and aborts fall through to the backoff reconnect below.
      } finally {
        if (this.abortController === controller) this.abortController = null;
      }
      if (!this.running || gen !== this.generation) break;
      this.resetParser();
      this.setOnline(false, "disconnected");
      const delay = this.backoffMs[Math.min(attempt, this.backoffMs.length - 1)] ?? 1_000;
      attempt += 1;
      await this.sleep(delay);
    }
  }

  private async consumeStream(body: ReadableStream<Uint8Array>, gen: number): Promise<void> {
    const reader = body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    try {
      while (this.running && gen === this.generation) {
        const { value, done } = await reader.read();
        if (done) break;
        if (value) {
          buffer += decoder.decode(value, { stream: true });
          buffer = this.drainLines(buffer, gen);
        }
      }
      buffer += decoder.decode();
      if (buffer.trim() && this.running && gen === this.generation) {
        this.drainLines(`${buffer}\n\n`, gen);
      }
    } finally {
      try {
        await reader.cancel();
      } catch {
        // ignore cancellation races
      }
      try {
        reader.releaseLock();
      } catch {
        // ignore release races
      }
    }
  }

  private drainLines(input: string, gen: number): string {
    let start = 0;
    for (let i = 0; i < input.length; i += 1) {
      if (input[i] !== "\n") continue;
      let line = input.slice(start, i);
      if (line.endsWith("\r")) line = line.slice(0, -1);
      start = i + 1;
      if (!this.running || gen !== this.generation) break;
      this.handleLine(line);
    }
    return input.slice(start);
  }

  private handleLine(line: string): void {
    if (line === "") {
      this.dispatchFrame();
      return;
    }
    if (line.startsWith(":")) return;
    const colon = line.indexOf(":");
    const field = colon === -1 ? line : line.slice(0, colon);
    let value = colon === -1 ? "" : line.slice(colon + 1);
    if (value.startsWith(" ")) value = value.slice(1);
    if (field === "event") {
      this.currentEvent = value;
    } else if (field === "data") {
      this.dataBytes += value.length + 1;
      if (this.dataBytes <= MAX_SSE_FRAME_BYTES) {
        this.dataLines.push(value);
      } else {
        this.dataLines = [];
      }
    }
  }

  private resetParser(): void {
    this.currentEvent = undefined;
    this.dataLines = [];
    this.dataBytes = 0;
  }

  private dispatchFrame(): void {
    const raw = this.dataLines.join("\n");
    const frameEvent = this.currentEvent;
    this.resetParser();
    if (!raw) return;

    let payload: DaemonEventPayload | null = null;
    try {
      const parsed: unknown = JSON.parse(raw);
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        payload = parsed as DaemonEventPayload;
      }
    } catch {
      payload = null;
    }

    const payloadType = payload ? nonEmptyString(payload.type) : undefined;
    const eventType = payloadType ?? frameEvent ?? "message";
    if (eventType === "connected") return;
    this.handleDaemonEvent(eventType, payload, raw);
  }

  private handleDaemonEvent(
    eventType: string,
    payload: DaemonEventPayload | null,
    rawData: string,
  ): void {
    const timestamp = nonEmptyString(payload?.timestamp) ?? this.now().toISOString();
    const run = payload?.run;
    const approval = payload?.approval;
    const refId =
      nonEmptyString(payload?.ref_id) ??
      nonEmptyString(approval?.id) ??
      nonEmptyString(run?.id);
    const projectId =
      nonEmptyString(payload?.project_id) ??
      nonEmptyString(approval?.project_id) ??
      nonEmptyString(run?.project_id);
    const message = payload
      ? nonEmptyString(payload.message)
      : nonEmptyString(rawData);
    const headline = nonEmptyString(payload?.headline);
    const runStatus = nonEmptyString(run?.status);

    const event: WatchEvent = {
      kind: eventType === "heartbeat" ? "heartbeat" : "delta",
      online: this.online,
      eventType,
      timestamp,
    };
    if (runStatus) event.runStatus = runStatus;
    if (refId) event.refId = refId;
    if (projectId) event.projectId = projectId;
    if (message) event.message = message;
    if (headline) event.headline = headline;
    this.broadcast(event);

    if (eventType === "run.done") {
      void this.notifyRunTerminal("done", payload, refId, projectId, message);
    } else if (eventType === "run.failed") {
      void this.notifyRunTerminal("failed", payload, refId, projectId, message);
    } else if (eventType === "approval.created") {
      void this.notifyApproval(payload, refId, projectId, message);
    }
  }

  private async notifyRunTerminal(
    outcome: "done" | "failed",
    payload: DaemonEventPayload | null,
    refId: string | undefined,
    projectId: string | undefined,
    message: string | undefined,
  ): Promise<void> {
    const settings = this.getNotifySettings?.();
    if (!settings?.notifyOnDone) return;
    if (!this.sendNotification) return;
    if (!refId) return;

    const run = payload?.run;
    if (run) {
      const depth = typeof run.depth === "number" ? run.depth : Number(run.depth ?? 0);
      if (Number.isFinite(depth) && depth > 0) return;
      if (nonEmptyString(run.parent_run_id)) return;
    }

    const waveVersion =
      nonEmptyString(run?.updated_at) ??
      (Array.isArray(run?.turns) && run.turns.length > 0 ? `t${run.turns.length}` : "");
    const key = waveVersion
      ? `ensemble:${outcome}:${refId}:${waveVersion}`
      : `ensemble:${outcome}:${refId}`;
    if (!this.rememberKey(key)) return;

    const runId = nonEmptyString(run?.id) ?? refId;
    const rawGoal = nonEmptyString(run?.goal);
    const cleanGoal = stripSwarmGoalBoilerplate(rawGoal);
    const displayTitle =
      formatRunDisplayTitle({
        id: runId,
        label: nonEmptyString(run?.label),
        goal: rawGoal,
      }) || runId;
    const lastError = nonEmptyString(run?.last_error);
    const body =
      outcome === "failed"
        ? clipText(lastError || message || cleanGoal || `会话 ${refId} 执行失败`, 180)
        : clipText(message || cleanGoal || `会话 ${refId} 已完成`, 180);
    await this.sendNotificationSafe({
      title:
        outcome === "failed"
          ? `Agent Ensemble 失败 · ${clipText(displayTitle, 60)}`
          : `Agent Ensemble 已完成 · ${clipText(displayTitle, 60)}`,
      body,
      key,
      open: {
        type: "screen",
        screenId: NOTIFICATION_SCREEN_ID,
        params: { runId: refId },
      },
      data: {
        kind: outcome === "failed" ? "run.failed" : "run.done",
        runId: refId,
        ...(projectId ? { projectId } : {}),
      },
    });
  }

  private async notifyApproval(
    payload: DaemonEventPayload | null,
    refId: string | undefined,
    projectId: string | undefined,
    message: string | undefined,
  ): Promise<void> {
    const settings = this.getNotifySettings?.();
    if (!settings?.notifyOnApproval) return;
    if (!this.sendNotification) return;

    const approval = payload?.approval;
    const approvalStatus = nonEmptyString(approval?.status);
    if (approvalStatus && approvalStatus !== "pending") return;
    const approvalId = nonEmptyString(approval?.id) ?? refId;
    if (!approvalId) return;

    const key = `ensemble:approval:${approvalId}`;
    if (!this.rememberKey(key)) return;

    const runId = nonEmptyString(approval?.run_id) ?? nonEmptyString(payload?.ref_id);
    const title = nonEmptyString(approval?.title) ?? "待审批请求";
    const body = clipText(
      nonEmptyString(approval?.context) ?? message ?? `审批 ${approvalId} 等待你的决定`,
      180,
    );
    await this.sendNotificationSafe({
      title: `Agent Ensemble 待审批 · ${clipText(title, 60)}`,
      body,
      key,
      open: {
        type: "screen",
        screenId: NOTIFICATION_SCREEN_ID,
        params: {
          approvalId,
          ...(runId ? { runId } : {}),
        },
      },
      data: {
        kind: "approval.created",
        approvalId,
        ...(runId ? { runId } : {}),
        ...(projectId ? { projectId } : {}),
      },
    });
  }

  private rememberKey(key: string): boolean {
    if (this.seenKeys.has(key)) return false;
    this.seenKeys.add(key);
    while (this.seenKeys.size > this.maxSeenKeys) {
      const oldest = this.seenKeys.values().next().value;
      if (oldest === undefined) break;
      this.seenKeys.delete(oldest);
    }
    return true;
  }

  private async sendNotificationSafe(input: PluginNotificationSendInput): Promise<void> {
    if (!this.sendNotification) return;
    try {
      const result = await this.sendNotification(input);
      // sent / suppressed / deduplicated / rate_limited are all valid terminal outcomes.
      if (!result || typeof result.status !== "string") return;
    } catch {
      // Notification failures must never break the SSE stream or surface as unhandled rejections.
    }
  }

  private setOnline(online: boolean, eventType: string): void {
    if (this.online === online) return;
    this.online = online;
    this.broadcast({
      kind: "status",
      online,
      eventType,
      timestamp: this.now().toISOString(),
    });
  }

  private startHeartbeat(): void {
    if (this.heartbeatMs <= 0 || this.heartbeatTimer) return;
    this.heartbeatTimer = setInterval(() => {
      this.broadcast({
        kind: "heartbeat",
        online: this.online,
        eventType: "heartbeat",
        timestamp: this.now().toISOString(),
      });
    }, this.heartbeatMs);
  }

  private broadcast(event: WatchEvent): void {
    for (const listener of Array.from(this.listeners)) {
      try {
        listener(event);
      } catch {
        // Isolate subscriber failures from the shared SSE loop.
      }
    }
  }

  private sleep(ms: number): Promise<void> {
    return new Promise((resolve) => {
      this.sleepWake = resolve;
      this.sleepTimer = setTimeout(() => {
        this.sleepTimer = null;
        this.sleepWake = null;
        resolve();
      }, Math.max(0, ms));
    });
  }

  private wakeSleep(): void {
    if (this.sleepTimer) {
      clearTimeout(this.sleepTimer);
      this.sleepTimer = null;
    }
    const wake = this.sleepWake;
    this.sleepWake = null;
    wake?.();
  }
}
