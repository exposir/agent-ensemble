import assert from "node:assert/strict";
import { once } from "node:events";
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import test from "node:test";
import type { PluginServerContext } from "@getpaseo/plugin/server";
// Node 原生 TS 运行要求相对导入带显式 .ts 后缀；插件 tsconfig 尚未开启 allowImportingTsExtensions。
// @ts-ignore
import contribute from "../index.server.ts";
// @ts-ignore
import { EnsembleClient, EnsembleClientError, normalizeEnsembleBaseUrl } from "../server/ensemble-client.ts";
// @ts-ignore
import { DAEMON_SERVICE_LABEL, startDaemonRpc } from "../server/daemon-control.ts";
// @ts-ignore
import { EnsembleEventBridge, type WatchEvent } from "../server/sse-bridge.ts";

const SAMPLE_RUN = {
  id: "run_1",
  project_id: "proj_1",
  depth: 0,
  mode: "swarm",
  label: "Swarm run",
  goal: "ship it",
  status: "running",
  cost_usd: 0,
  input_tokens: 0,
  output_tokens: 0,
  duration_ms: 0,
  created_by: "human",
  created_at: "2026-12-28T00:00:00Z",
  updated_at: "2026-12-28T00:00:00Z",
};

const SAMPLE_OVERVIEW = {
  approval_mode: "auto",
  stats: { projects: 1, running_runs: 1 },
  projects: [],
  runs: [SAMPLE_RUN],
  approvals: [],
  posts: [],
  tasks: [],
};

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => {
    setTimeout(resolve, ms);
  });
}

async function waitFor(
  predicate: () => boolean,
  timeoutMs = 2_000,
  label = "condition",
): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (predicate()) return;
    await sleep(10);
  }
  throw new Error(`timeout waiting for ${label}`);
}

interface RecordedRequest {
  method: string;
  path: string;
  headers: IncomingMessage["headers"];
  body: string;
  json: unknown;
}

interface FakeEnsembleOptions {
  overviewDown?: () => boolean;
  overviewPayload?: unknown;
  route?: (req: RecordedRequest, url: URL, res: ServerResponse) => boolean | Promise<boolean>;
}

class FakeEnsembleServer {
  readonly requests: RecordedRequest[] = [];
  queuedSteer = false;
  url = "";

  private server: ReturnType<typeof createServer> | null = null;
  private readonly sseResponses = new Set<ServerResponse>();
  private sseConnections = 0;
  private sseWaiters: Array<{ count: number; resolve: () => void }> = [];
  private readonly options: FakeEnsembleOptions;

  constructor(options: FakeEnsembleOptions = {}) {
    this.options = options;
  }

  async start(): Promise<void> {
    this.server = createServer((req, res) => {
      const chunks: Buffer[] = [];
      req.on("data", (chunk: Buffer) => chunks.push(chunk));
      req.on("end", () => {
        const body = Buffer.concat(chunks).toString("utf8");
        const parsedUrl = new URL(req.url ?? "/", "http://127.0.0.1");
        let json: unknown = undefined;
        if (body.trim()) {
          try {
            json = JSON.parse(body);
          } catch {
            json = undefined;
          }
        }
        const recorded: RecordedRequest = {
          method: req.method ?? "GET",
          path: `${parsedUrl.pathname}${parsedUrl.search}`,
          headers: req.headers,
          body,
          json,
        };
        this.requests.push(recorded);

        if (parsedUrl.pathname === "/api/events") {
          res.writeHead(200, {
            "Content-Type": "text/event-stream",
            "Cache-Control": "no-cache",
            Connection: "keep-alive",
          });
          res.write('event: connected\ndata: {"status":"ok"}\n\n');
          this.sseResponses.add(res);
          this.sseConnections += 1;
          res.on("close", () => {
            this.sseResponses.delete(res);
          });
          this.notifySseWaiters();
          return;
        }

        void this.handleRequest(recorded, parsedUrl, res).catch((err: unknown) => {
          if (!res.headersSent) {
            res.writeHead(500, { "Content-Type": "application/json" });
          }
          res.end(JSON.stringify({ error: String(err) }));
        });
      });
    });
    this.server.listen(0, "127.0.0.1");
    await once(this.server, "listening");
    const address = this.server.address() as AddressInfo;
    this.url = `http://127.0.0.1:${address.port}`;
  }

  sendJson(
    res: ServerResponse,
    status: number,
    payload: unknown,
    headers: Record<string, string> = {},
  ): void {
    if (res.headersSent) {
      res.end();
      return;
    }
    res.writeHead(status, { "Content-Type": "application/json", ...headers });
    res.end(JSON.stringify(payload));
  }

  emitSse(frame: string): void {
    for (const res of Array.from(this.sseResponses)) {
      res.write(frame);
    }
  }

  emitEvent(payload: unknown, options: { event?: string; id?: number } = {}): void {
    let frame = "";
    if (options.id !== undefined) frame += `id: ${options.id}\n`;
    if (options.event) frame += `event: ${options.event}\n`;
    frame += `data: ${JSON.stringify(payload)}\n\n`;
    this.emitSse(frame);
  }

  waitForSseConnection(min = 1, timeoutMs = 2_000): Promise<void> {
    if (this.sseConnections >= min) return Promise.resolve();
    return new Promise((resolve, reject) => {
      let timer: ReturnType<typeof setTimeout> | undefined;
      const waiter = {
        count: min,
        resolve: () => {
          if (timer) clearTimeout(timer);
          resolve();
        },
      };
      timer = setTimeout(() => {
        this.sseWaiters = this.sseWaiters.filter((entry) => entry !== waiter);
        reject(
          new Error(
            `timeout waiting for ${min} SSE connection(s), got ${this.sseConnections}`,
          ),
        );
      }, timeoutMs);
      this.sseWaiters.push(waiter);
    });
  }

  sseConnectionCount(): number {
    return this.sseConnections;
  }

  openSseCount(): number {
    return this.sseResponses.size;
  }

  endSseConnections(): void {
    for (const res of Array.from(this.sseResponses)) {
      this.sseResponses.delete(res);
      try {
        res.end();
      } catch {
        // ignore already-closed responses
      }
    }
  }

  async close(): Promise<void> {
    for (const res of Array.from(this.sseResponses)) {
      this.sseResponses.delete(res);
      try {
        res.destroy();
      } catch {
        // ignore
      }
    }
    this.sseResponses.clear();
    if (!this.server) return;
    this.server.closeAllConnections();
    await new Promise<void>((resolve) => {
      this.server!.close(() => resolve());
    });
    this.server = null;
  }

  private notifySseWaiters(): void {
    const remaining: typeof this.sseWaiters = [];
    for (const waiter of this.sseWaiters) {
      if (this.sseConnections >= waiter.count) waiter.resolve();
      else remaining.push(waiter);
    }
    this.sseWaiters = remaining;
  }

  private async handleRequest(
    recorded: RecordedRequest,
    url: URL,
    res: ServerResponse,
  ): Promise<void> {
    if (this.options.route) {
      const handled = await this.options.route(recorded, url, res);
      if (handled) return;
    }
    const method = recorded.method;
    const pathname = url.pathname;
    const body =
      recorded.json && typeof recorded.json === "object"
        ? (recorded.json as Record<string, unknown>)
        : {};

    if (method === "GET" && pathname === "/api/overview") {
      if (this.options.overviewDown?.()) {
        this.sendJson(res, 503, { error: "daemon starting" });
        return;
      }
      this.sendJson(res, 200, this.options.overviewPayload ?? SAMPLE_OVERVIEW);
      return;
    }

    const familyMatch = /^\/api\/runs\/([^/]+)$/.exec(pathname);
    if (method === "GET" && familyMatch && url.searchParams.get("family") === "1") {
      this.sendJson(res, 200, {
        run: SAMPLE_RUN,
        family_runs: [SAMPLE_RUN],
        tasks: [],
        posts: [],
      });
      return;
    }

    const liveMatch = /^\/api\/runs\/([^/]+)\/live$/.exec(pathname);
    if (method === "GET" && liveMatch) {
      this.sendJson(res, 200, {
        id: liveMatch[1],
        status: SAMPLE_RUN.status,
        log: "live log line",
        updated_at: SAMPLE_RUN.updated_at,
      });
      return;
    }

    const diffMatch = /^\/api\/runs\/([^/]+)\/diff$/.exec(pathname);
    if (method === "GET" && diffMatch) {
      this.sendJson(res, 200, {
        work_dir: "/tmp/wt",
        branch_name: "feat/x",
        changed_files: ["a.ts"],
        stat: "1 file changed",
        has_changes: true,
        exists: true,
      });
      return;
    }

    if (method === "POST" && pathname === "/api/runs") {
      this.sendJson(res, 201, {
        ...SAMPLE_RUN,
        id: "run_new",
        project_id: typeof body.project_id === "string" ? body.project_id : "proj_1",
        mode: typeof body.mode === "string" ? body.mode : "swarm",
        goal: typeof body.goal === "string" ? body.goal : "",
        ...(typeof body.agent_cli === "string" ? { agent_cli: body.agent_cli } : {}),
        ...(typeof body.model === "string" ? { model: body.model } : {}),
      });
      return;
    }

    const actionMatch = /^\/api\/runs\/([^/]+)\/(steer|cancel|close|retry-failed|archive|rename|scale)$/.exec(
      pathname,
    );
    if (method === "POST" && actionMatch) {
      const id = actionMatch[1];
      const action = actionMatch[2];
      if (action === "scale") {
        const add = typeof body.add === "number" ? body.add : 0;
        const target = typeof body.target === "number" ? body.target : 0;
        this.sendJson(res, 200, {
          root: { ...SAMPLE_RUN, id },
          woken: [],
          spawned: add > 0 ? [{ ...SAMPLE_RUN, id: `${id}_new`, depth: 1, label: "peer-4" }] : [],
          cancelled: target === 1 ? [{ ...SAMPLE_RUN, id: `${id}_drop`, depth: 1, status: "cancelled" }] : [],
          pool_size: add > 0 ? 4 : 3,
          active_size: add > 0 ? 4 : target || 3,
        });
        return;
      }
      if (action === "rename") {
        this.sendJson(res, 200, {
          ...SAMPLE_RUN,
          id,
          label: typeof body.label === "string" ? body.label : SAMPLE_RUN.label,
        });
        return;
      }
      if (action === "steer") {
        this.sendJson(
          res,
          200,
          { ...SAMPLE_RUN, id },
          this.queuedSteer ? { "X-Ensemble-Queued": "1" } : {},
        );
        return;
      }
      if (action === "cancel") {
        this.sendJson(res, 200, { status: "cancelled" });
        return;
      }
      if (action === "close") {
        this.sendJson(res, 200, { status: "done", closed: 3 });
        return;
      }
      if (action === "retry-failed") {
        this.sendJson(res, 200, { retried: 2, runs: [SAMPLE_RUN] });
        return;
      }
      this.sendJson(res, 200, {
        id,
        archived: body.archived !== false,
        affected: 2,
      });
      return;
    }

    const decideMatch = /^\/api\/approvals\/([^/]+)\/decide$/.exec(pathname);
    if (method === "POST" && decideMatch) {
      this.sendJson(res, 200, {
        id: decideMatch[1],
        status: typeof body.status === "string" ? body.status : "",
        decision: typeof body.decision === "string" ? body.decision : "",
        title: "Approval",
        context: "",
      });
      return;
    }

    if (method === "POST" && pathname === "/api/settings/approval-mode") {
      this.sendJson(res, 200, { mode: typeof body.mode === "string" ? body.mode : "" });
      return;
    }

    this.sendJson(res, 404, { error: `unhandled ${method} ${pathname}` });
  }
}

interface MockPluginHarness {
  context: PluginServerContext;
  rpcs: Map<string, (input: any, ctx?: any) => any>;
  subscriptions: Map<string, (input: any, ctx: any) => any>;
  notifications: any[];
  emitSettings: (state: unknown) => void | Promise<void>;
  unsubscribeSettingsCalls: () => number;
}

function createMockPluginServer(
  initialSettings: unknown,
  options: { send?: (input: any) => Promise<any> } = {},
): MockPluginHarness {
  const rpcs = new Map<string, (input: any, ctx?: any) => any>();
  const subscriptions = new Map<string, (input: any, ctx: any) => any>();
  const notifications: any[] = [];
  let currentSettings = initialSettings;
  let settingsListener: ((state: unknown) => void | Promise<void>) | null = null;
  let unsubscribed = 0;

  const context = {
    registerSettings() {
      return {
        read: async () => currentSettings,
        subscribe(listener: (state: unknown) => void | Promise<void>) {
          settingsListener = listener;
          return () => {
            unsubscribed += 1;
          };
        },
      };
    },
    handle(contract: { name: string; event?: unknown }, handler: any) {
      if ("event" in contract) subscriptions.set(contract.name, handler);
      else rpcs.set(contract.name, handler);
    },
    notifications: {
      send: async (input: any) => {
        if (options.send) return options.send(input);
        notifications.push(input);
        return { status: "sent", notificationId: `n${notifications.length}` };
      },
    },
    registerProvider() {},
    registerUsageSource() {},
    registerWorktreeManager() {
      return () => {};
    },
    registerTunnelProvider() {
      return () => {};
    },
    addHook() {},
  } as unknown as PluginServerContext;

  return {
    context,
    rpcs,
    subscriptions,
    notifications,
    emitSettings: (state: unknown) => {
      currentSettings = state;
      return settingsListener?.(state);
    },
    unsubscribeSettingsCalls: () => unsubscribed,
  };
}

function readySettings(baseUrl: string, overrides: Record<string, unknown> = {}) {
  return {
    status: "ready",
    revision: "1",
    values: {
      baseUrl,
      notifyOnDone: false,
      notifyOnApproval: true,
      ...overrides,
    },
  };
}

test("normalizeEnsembleBaseUrl accepts only loopback origins and client rejects SSRF URLs", () => {
  assert.equal(normalizeEnsembleBaseUrl("http://127.0.0.1:7337/"), "http://127.0.0.1:7337");
  assert.equal(normalizeEnsembleBaseUrl("http://localhost:7337"), "http://localhost:7337");
  assert.equal(normalizeEnsembleBaseUrl("http://[::1]:7337"), "http://[::1]:7337");
  assert.equal(normalizeEnsembleBaseUrl("https://127.0.0.1"), "https://127.0.0.1");

  const rejected = [
    "",
    "not a url",
    "ftp://127.0.0.1:7337",
    "http://example.com:7337",
    "http://127.0.0.1.evil.com:7337",
    "http://169.254.169.254/latest/meta-data",
    "http://user:pass@127.0.0.1:7337",
    "http://127.0.0.1:7337/evil",
    "http://127.0.0.1:7337/?x=1",
  ];
  for (const candidate of rejected) {
    assert.throws(
      () => normalizeEnsembleBaseUrl(candidate),
      (err: unknown) => err instanceof EnsembleClientError && err.code === "invalid_url",
      `expected ${candidate} to be rejected`,
    );
  }

  assert.throws(
    () => new EnsembleClient({ baseUrl: "http://evil.example.com:7337" }),
    (err: unknown) => err instanceof EnsembleClientError && err.code === "invalid_url",
  );

  const client = new EnsembleClient({ baseUrl: "http://127.0.0.1:7337" });
  assert.throws(() => client.setBaseUrl("http://evil.example.com"), EnsembleClientError);
  assert.equal(client.baseUrl, "http://127.0.0.1:7337");
  assert.equal(client.setBaseUrl("http://localhost:7338/"), "http://localhost:7338");
  assert.equal(client.baseUrl, "http://localhost:7338");
});

test("overview RPC returns slim data online and clear error offline", async (t) => {
  const fake = new FakeEnsembleServer();
  await fake.start();
  const harness = createMockPluginServer(readySettings(fake.url));
  const cleanup = contribute(harness.context);
  t.after(async () => {
    await cleanup();
    await fake.close();
  });

  const overview = await harness.rpcs.get("ensemble.overview.get")!({});
  assert.equal(overview.online, true);
  assert.equal(overview.baseUrl, fake.url);
  assert.equal(overview.error, undefined);
  assert.equal(overview.data.stats.running_runs, 1);
  assert.equal(overview.data.runs[0].id, "run_1");

  const overviewReq = fake.requests.find((r) => r.path === "/api/overview");
  assert.ok(overviewReq);
  assert.equal(overviewReq!.method, "GET");
  assert.equal(overviewReq!.headers["x-ensemble-slim"], "1");
  assert.equal(overviewReq!.headers["x-ensemble-csrf"], undefined);

  const offlineUrl = fake.url;
  await fake.close();
  const offlineHarness = createMockPluginServer(readySettings(offlineUrl));
  const offlineCleanup = contribute(offlineHarness.context);
  t.after(() => offlineCleanup());

  const offline = await offlineHarness.rpcs.get("ensemble.overview.get")!({});
  assert.equal(offline.online, false);
  assert.equal(offline.baseUrl, offlineUrl);
  assert.equal(offline.data, undefined);
  assert.match(String(offline.error), /无法连接 Agent Ensemble daemon/);
});

test("EnsembleClient surfaces clear timeout and connection errors", async (t) => {
  const fake = new FakeEnsembleServer({
    route: (_req, url, res) => {
      if (url.pathname !== "/api/overview") return false;
      const timer = setTimeout(() => {
        if (!res.headersSent) {
          res.writeHead(200, { "Content-Type": "application/json" });
        }
        res.end(JSON.stringify(SAMPLE_OVERVIEW));
      }, 250);
      res.on("close", () => clearTimeout(timer));
      return true;
    },
  });
  await fake.start();
  t.after(async () => {
    await fake.close();
  });

  const client = new EnsembleClient({ baseUrl: fake.url, readTimeoutMs: 40 });
  await assert.rejects(
    () => client.fetchOverviewSlim(),
    (err: unknown) =>
      err instanceof EnsembleClientError &&
      err.code === "timeout" &&
      /超时/.test(err.message),
  );

  const deadFake = new FakeEnsembleServer();
  await deadFake.start();
  const deadUrl = deadFake.url;
  await deadFake.close();
  const deadClient = new EnsembleClient({ baseUrl: deadUrl, readTimeoutMs: 300 });
  await assert.rejects(
    () => deadClient.fetchOverviewSlim(),
    (err: unknown) =>
      err instanceof EnsembleClientError &&
      err.code === "network" &&
      /无法连接 Agent Ensemble daemon/.test(err.message),
  );
  assert.equal(await deadClient.probeOnline(200), false);
});

test("write RPCs map payloads with CSRF headers and empty optional fields are omitted", async (t) => {
  const fake = new FakeEnsembleServer();
  await fake.start();
  const harness = createMockPluginServer(readySettings(fake.url));
  const cleanup = contribute(harness.context);
  t.after(async () => {
    await cleanup();
    await fake.close();
  });

  const create = await harness.rpcs.get("ensemble.run.create")!({
    projectId: "proj_1",
    mode: "swarm",
    goal: "ship it",
    workers: 0,
    agentCli: "",
    model: "",
    sandboxMode: "worktree",
    verifyCmd: "npm test",
  });
  assert.equal(create.run.id, "run_new");
  const createReq = fake.requests.find((r) => r.method === "POST" && r.path === "/api/runs");
  assert.ok(createReq);
  assert.deepEqual(createReq!.json, {
    project_id: "proj_1",
    mode: "swarm",
    goal: "ship it",
    workers: 0,
    sandbox_mode: "worktree",
    verify_cmd: "npm test",
  });
  assert.equal("agent_cli" in (createReq!.json as object), false);
  assert.equal("model" in (createReq!.json as object), false);

  await harness.rpcs.get("ensemble.run.create")!({
    projectId: "proj_1",
    mode: "team",
    goal: "second",
    agentCli: "claude",
    model: "group/deepseek1214",
  });
  const createReq2 = fake.requests.filter((r) => r.method === "POST" && r.path === "/api/runs")[1];
  assert.deepEqual(createReq2.json, {
    project_id: "proj_1",
    mode: "team",
    goal: "second",
    agent_cli: "claude",
    model: "group/deepseek1214",
  });
  assert.equal("workers" in (createReq2.json as object), false);

  const steerGateway = await harness.rpcs.get("ensemble.run.steer")!({
    id: "run_1",
    message: "check logs",
    deliver: "gateway",
  });
  assert.equal(steerGateway.ok, true);
  assert.equal(steerGateway.queued, false);
  assert.equal(steerGateway.run.id, "run_1");
  const steerReq = fake.requests.find((r) => r.path === "/api/runs/run_1/steer");
  assert.deepEqual(steerReq!.json, { message: "check logs", deliver: "gateway" });

  await harness.rpcs.get("ensemble.run.steer")!({
    id: "run_1",
    message: "board task",
    deliver: "blackboard",
  });
  const blackboardReq = fake.requests.filter((r) => r.path === "/api/runs/run_1/steer")[1];
  assert.deepEqual(blackboardReq.json, { message: "board task", deliver: "blackboard" });

  fake.queuedSteer = true;
  const queued = await harness.rpcs.get("ensemble.run.steer")!({
    id: "run_1",
    message: "queued msg",
  });
  assert.equal(queued.queued, true);

  const cancel = await harness.rpcs.get("ensemble.run.action")!({
    id: "run_1",
    action: "cancel",
  });
  assert.equal(cancel.ok, true);
  assert.match(cancel.summary, /取消/);
  const cancelReq = fake.requests.find((r) => r.path === "/api/runs/run_1/cancel");
  assert.deepEqual(cancelReq!.json, {});

  const close = await harness.rpcs.get("ensemble.run.action")!({ id: "run_1", action: "close" });
  assert.equal(close.ok, true);
  assert.match(close.summary, /关闭/);
  assert.match(close.summary, /3/);

  const retry = await harness.rpcs.get("ensemble.run.action")!({
    id: "run_1",
    action: "retry-failed",
    message: "try again",
  });
  assert.match(retry.summary, /重试 2/);
  const retryReq = fake.requests.find((r) => r.path === "/api/runs/run_1/retry-failed");
  assert.deepEqual(retryReq!.json, { message: "try again" });

  const archive = await harness.rpcs.get("ensemble.run.action")!({
    id: "run_1",
    action: "archive",
  });
  assert.match(archive.summary, /归档/);
  const archiveReq = fake.requests.find((r) => r.path === "/api/runs/run_1/archive");
  assert.deepEqual(archiveReq!.json, { archived: true });

  const unarchive = await harness.rpcs.get("ensemble.run.action")!({
    id: "run_1",
    action: "unarchive",
  });
  assert.match(unarchive.summary, /恢复/);
  const unarchiveReq = fake.requests.filter((r) => r.path === "/api/runs/run_1/archive")[1];
  assert.deepEqual(unarchiveReq.json, { archived: false });

  const renamed = await harness.rpcs.get("ensemble.runs.rename")!({
    id: "run_1",
    label: "自定义会话名",
  });
  assert.equal(renamed.run.id, "run_1");
  assert.equal(renamed.run.label, "自定义会话名");
  const renameReq = fake.requests.find((r) => r.path === "/api/runs/run_1/rename");
  assert.equal(renameReq!.method, "POST");
  assert.deepEqual(renameReq!.json, { label: "自定义会话名" });

  const scaledUp = await harness.rpcs.get("ensemble.runs.scale")!({
    id: "run_1",
    add: 1,
  });
  assert.equal(scaledUp.pool_size, 4);
  assert.equal(scaledUp.spawned.length, 1);
  const scaleReq = fake.requests.find((r) => r.path === "/api/runs/run_1/scale");
  assert.equal(scaleReq!.method, "POST");
  assert.deepEqual(scaleReq!.json, { add: 1 });

  const scaledDown = await harness.rpcs.get("ensemble.runs.scale")!({
    id: "run_1",
    target: 1,
  });
  assert.equal(scaledDown.active_size, 1);
  assert.equal(scaledDown.cancelled.length, 1);

  const decided = await harness.rpcs.get("ensemble.approval.decide")!({
    id: "apr_1",
    decision: "approved",
    note: "looks good",
  });
  assert.deepEqual(decided, { ok: true, status: "approved" });
  const decideReq = fake.requests.find((r) => r.path === "/api/approvals/apr_1/decide");
  assert.equal(decideReq!.method, "POST");
  assert.deepEqual(decideReq!.json, {
    status: "approved",
    decision: "approved",
    note: "looks good",
  });

  const rejected = await harness.rpcs.get("ensemble.approval.decide")!({
    id: "apr_2",
    decision: "rejected",
  });
  assert.deepEqual(rejected, { ok: true, status: "rejected" });
  const rejectReq = fake.requests.find((r) => r.path === "/api/approvals/apr_2/decide");
  assert.deepEqual(rejectReq!.json, { status: "rejected", decision: "rejected", note: "" });

  const mode = await harness.rpcs.get("ensemble.settings.approval-mode")!({ mode: "manual" });
  assert.deepEqual(mode, { mode: "manual" });
  const modeReq = fake.requests.find((r) => r.path === "/api/settings/approval-mode");
  assert.deepEqual(modeReq!.json, { mode: "manual" });

  const writeRequests = fake.requests.filter(
    (r) => r.method === "POST" || r.method === "PUT" || r.method === "PATCH" || r.method === "DELETE",
  );
  assert.ok(writeRequests.length >= 10);
  for (const req of writeRequests) {
    assert.equal(req.headers["x-ensemble-csrf"], "1", `missing CSRF on ${req.path}`);
    assert.match(String(req.headers["content-type"]), /^application\/json/);
  }
});

test("read RPCs proxy run family, live log, and diff", async (t) => {
  const fake = new FakeEnsembleServer();
  await fake.start();
  const harness = createMockPluginServer(readySettings(fake.url));
  const cleanup = contribute(harness.context);
  t.after(async () => {
    await cleanup();
    await fake.close();
  });

  const family = await harness.rpcs.get("ensemble.run.family")!({ id: "run_1" });
  assert.equal(family.run.id, "run_1");
  assert.equal(family.family_runs.length, 1);
  assert.deepEqual(family.tasks, []);
  assert.deepEqual(family.posts, []);
  assert.ok(fake.requests.some((r) => r.path === "/api/runs/run_1?family=1"));

  const live = await harness.rpcs.get("ensemble.run.live")!({ id: "run_1" });
  assert.equal(live.id, "run_1");
  assert.equal(live.log, "live log line");
  assert.ok(fake.requests.some((r) => r.path === "/api/runs/run_1/live"));

  const diff = await harness.rpcs.get("ensemble.run.diff")!({ id: "run_1" });
  assert.equal(diff.has_changes, true);
  assert.deepEqual(diff.changed_files, ["a.ts"]);
  assert.ok(fake.requests.some((r) => r.path === "/api/runs/run_1/diff"));
});

test("SSE bridge parses multiline frames, reconnects, switches baseUrl, and stops cleanly", async (t) => {
  const fakeA = new FakeEnsembleServer();
  await fakeA.start();
  const fakeB = new FakeEnsembleServer();
  await fakeB.start();

  const bridge = new EnsembleEventBridge({
    baseUrl: fakeA.url,
    backoffMs: [20, 40, 80],
    heartbeatMs: 0,
  });
  const events: WatchEvent[] = [];
  bridge.subscribe((event) => events.push(event));
  bridge.start();
  t.after(async () => {
    bridge.stop();
    await fakeA.close();
    await fakeB.close();
  });

  await fakeA.waitForSseConnection(1);
  await waitFor(() => bridge.isOnline(), 2_000, "bridge online");
  await waitFor(
    () => events.some((e) => e.kind === "status" && e.online && e.eventType === "connected"),
    2_000,
    "online status event",
  );
  assert.equal(
    events.some((e) => e.kind === "delta" && e.eventType === "connected"),
    false,
    "connected frame should not surface as a delta",
  );

  const frame =
    'event: run.updated\nid: 9\ndata: {"type":"run.updated","project_id":"proj_1",\ndata: "ref_id":"run_1","message":"working","headline":"step 1","timestamp":"2026-12-28T01:02:03Z"}\n\n';
  fakeA.emitSse(frame.slice(0, 46));
  await sleep(15);
  fakeA.emitSse(frame.slice(46));
  await waitFor(
    () => events.some((e) => e.kind === "delta" && e.eventType === "run.updated"),
    2_000,
    "multiline delta",
  );
  const delta = events.find((e) => e.kind === "delta" && e.eventType === "run.updated")!;
  assert.equal(delta.refId, "run_1");
  assert.equal(delta.projectId, "proj_1");
  assert.equal(delta.message, "working");
  assert.equal(delta.headline, "step 1");
  assert.equal(delta.timestamp, "2026-12-28T01:02:03Z");
  assert.equal(delta.online, true);

  const eventCountAfterDelta = events.length;
  fakeA.emitSse(": ping\n\n");
  await sleep(30);
  assert.equal(events.length, eventCountAfterDelta, "comment ping must not emit events");

  const connectionsBefore = fakeA.sseConnectionCount();
  fakeA.endSseConnections();
  await waitFor(
    () => events.some((e) => e.kind === "status" && !e.online && e.eventType === "disconnected"),
    2_000,
    "offline status event",
  );
  await waitFor(
    () => fakeA.sseConnectionCount() > connectionsBefore,
    2_000,
    "SSE reconnect",
  );
  await waitFor(() => bridge.isOnline(), 2_000, "bridge back online");
  fakeA.emitEvent({ type: "post.created", ref_id: "post_1", message: "after reconnect" });
  await waitFor(
    () => events.some((e) => e.eventType === "post.created" && e.refId === "post_1"),
    2_000,
    "delta after reconnect",
  );

  bridge.setBaseUrl(fakeB.url);
  await fakeB.waitForSseConnection(1);
  await waitFor(() => bridge.isOnline(), 2_000, "bridge online on B");
  await waitFor(() => fakeA.openSseCount() === 0, 2_000, "old SSE connection closed");
  fakeB.emitEvent({ type: "run.updated", ref_id: "run_b", project_id: "proj_b", message: "from B" });
  await waitFor(
    () => events.some((e) => e.refId === "run_b" && e.projectId === "proj_b"),
    2_000,
    "delta from server B",
  );

  bridge.stop();
  await waitFor(() => fakeB.openSseCount() === 0, 2_000, "SSE connection closed on stop");
  assert.equal(bridge.isOnline(), false);
  assert.equal(bridge.subscriberCount(), 0);
  const countAfterStop = events.length;
  fakeB.emitEvent({ type: "run.updated", ref_id: "run_after_stop" });
  await sleep(40);
  assert.equal(events.length, countAfterStop, "stopped bridge must ignore further events");
});

test("SSE bridge emits heartbeat events while running", async (t) => {
  const fake = new FakeEnsembleServer();
  await fake.start();
  const bridge = new EnsembleEventBridge({
    baseUrl: fake.url,
    heartbeatMs: 15,
    backoffMs: [20],
  });
  const events: WatchEvent[] = [];
  bridge.subscribe((event) => events.push(event));
  bridge.start();
  t.after(async () => {
    bridge.stop();
    await fake.close();
  });

  await waitFor(
    () => events.some((e) => e.kind === "heartbeat" && e.eventType === "heartbeat"),
    2_000,
    "heartbeat event",
  );
  const heartbeat = events.find((e) => e.kind === "heartbeat")!;
  assert.equal(typeof heartbeat.online, "boolean");
  assert.equal(typeof heartbeat.timestamp, "string");
});

test("SSE bridge notifies root run.done and pending approvals with dedupe, ignoring workers", async (t) => {
  const fake = new FakeEnsembleServer();
  await fake.start();
  const notifications: any[] = [];
  const bridge = new EnsembleEventBridge({
    baseUrl: fake.url,
    backoffMs: [20],
    heartbeatMs: 0,
    getNotifySettings: () => ({ notifyOnDone: true, notifyOnApproval: true }),
    sendNotification: async (input) => {
      notifications.push(input);
      return { status: "sent", notificationId: `n${notifications.length}` };
    },
  });
  const events: WatchEvent[] = [];
  bridge.subscribe((event) => events.push(event));
  bridge.start();
  t.after(async () => {
    bridge.stop();
    await fake.close();
  });

  await fake.waitForSseConnection(1);
  await waitFor(() => bridge.isOnline(), 2_000, "bridge online");

  fake.emitEvent({
    type: "run.done",
    project_id: "proj_1",
    ref_id: "run_root",
    message: "Leaderless swarm run_root converged",
    run: { id: "run_root", depth: 0, label: "Swarm A", goal: "find bugs", status: "done" },
  });
  await waitFor(() => notifications.length === 1, 2_000, "root done notification");
  const doneNote = notifications[0];
  assert.equal(doneNote.key, "ensemble:done:run_root");
  assert.match(doneNote.title, /Swarm A/);
  assert.match(doneNote.body, /converged/);
  assert.equal(doneNote.open.type, "screen");
  assert.equal(typeof doneNote.open.screenId, "string");
  assert.equal(doneNote.open.params.runId, "run_root");
  assert.equal(doneNote.data.kind, "run.done");

  fake.emitEvent({
    type: "run.done",
    ref_id: "run_root",
    message: "duplicate done",
    run: { id: "run_root", depth: 0, status: "done" },
  });
  await sleep(40);
  assert.equal(notifications.length, 1, "duplicate run.done must be deduped");

  fake.emitEvent({
    type: "run.done",
    ref_id: "worker_1",
    message: "Sub-mission completed under Chief",
    run: { id: "worker_1", depth: 1, parent_run_id: "run_root", status: "done" },
  });
  fake.emitEvent({
    type: "run.done",
    ref_id: "worker_2",
    message: "worker without parent",
    run: { id: "worker_2", depth: 2, status: "done" },
  });
  await sleep(40);
  assert.equal(notifications.length, 1, "depth > 0 workers must not notify");

  fake.emitEvent({
    type: "run.done",
    ref_id: "run_root2",
    message: "Team closed",
  });
  await waitFor(() => notifications.length === 2, 2_000, "run.done without run payload");
  assert.equal(notifications[1].key, "ensemble:done:run_root2");

  fake.emitEvent({
    type: "approval.created",
    project_id: "proj_1",
    ref_id: "apr_1",
    message: "needs approval",
    approval: {
      id: "apr_1",
      status: "pending",
      title: "Deploy prod?",
      context: "Run deploy command on host",
      run_id: "run_root",
    },
  });
  await waitFor(() => notifications.length === 3, 2_000, "approval notification");
  const approvalNote = notifications[2];
  assert.equal(approvalNote.key, "ensemble:approval:apr_1");
  assert.match(approvalNote.title, /待审批/);
  assert.match(approvalNote.title, /Deploy prod\?/);
  assert.match(approvalNote.body, /deploy command/);
  assert.equal(approvalNote.open.params.approvalId, "apr_1");
  assert.equal(approvalNote.open.params.runId, "run_root");
  assert.equal(approvalNote.data.kind, "approval.created");

  fake.emitEvent({
    type: "approval.created",
    ref_id: "apr_1",
    approval: { id: "apr_1", status: "pending", title: "Deploy prod?" },
  });
  await sleep(40);
  assert.equal(notifications.length, 3, "duplicate approval notification must be deduped");

  fake.emitEvent({
    type: "approval.created",
    ref_id: "apr_2",
    approval: { id: "apr_2", status: "approved", title: "Already decided" },
  });
  fake.emitEvent({
    type: "approval.decided",
    ref_id: "apr_3",
    approval: { id: "apr_3", status: "pending", title: "Decided event" },
  });
  await sleep(40);
  assert.equal(notifications.length, 3, "non-pending approvals and decided events must not notify");
  assert.ok(events.some((e) => e.kind === "delta" && e.eventType === "approval.decided"));
});

test("SSE bridge respects disabled notify flags and tolerates all notification outcomes", async (t) => {
  const fake = new FakeEnsembleServer();
  await fake.start();
  t.after(async () => {
    await fake.close();
  });

  const disabledNotifications: any[] = [];
  const disabledBridge = new EnsembleEventBridge({
    baseUrl: fake.url,
    backoffMs: [20],
    heartbeatMs: 0,
    getNotifySettings: () => ({ notifyOnDone: false, notifyOnApproval: false }),
    sendNotification: async (input) => {
      disabledNotifications.push(input);
      return { status: "sent", notificationId: "n" };
    },
  });
  const disabledEvents: WatchEvent[] = [];
  disabledBridge.subscribe((event) => disabledEvents.push(event));
  disabledBridge.start();
  t.after(() => disabledBridge.stop());

  await fake.waitForSseConnection(1);
  await waitFor(() => disabledBridge.isOnline(), 2_000, "disabled bridge online");
  fake.emitEvent({
    type: "run.done",
    ref_id: "run_disabled",
    run: { id: "run_disabled", depth: 0, status: "done" },
  });
  fake.emitEvent({
    type: "approval.created",
    ref_id: "apr_disabled",
    approval: { id: "apr_disabled", status: "pending", title: "Pending" },
  });
  await waitFor(
    () => disabledEvents.filter((e) => e.kind === "delta").length >= 2,
    2_000,
    "disabled bridge deltas",
  );
  await sleep(40);
  assert.equal(disabledNotifications.length, 0);
  disabledBridge.stop();

  const outcomeCalls: string[] = [];
  const outcomeBridge = new EnsembleEventBridge({
    baseUrl: fake.url,
    backoffMs: [20],
    heartbeatMs: 0,
    getNotifySettings: () => ({ notifyOnDone: true, notifyOnApproval: true }),
    sendNotification: async (input) => {
      outcomeCalls.push(input.key ?? "");
      if (input.key?.endsWith(":k1")) return { status: "suppressed", reason: "focused" };
      if (input.key?.endsWith(":k2")) return { status: "deduplicated" };
      if (input.key?.endsWith(":k3")) return { status: "rate_limited" };
      if (input.key?.endsWith(":k4")) throw new Error("boom");
      return { status: "sent", notificationId: "ok" };
    },
  });
  const outcomeEvents: WatchEvent[] = [];
  outcomeBridge.subscribe((event) => outcomeEvents.push(event));
  outcomeBridge.start();
  t.after(() => outcomeBridge.stop());

  await waitFor(() => fake.sseConnectionCount() >= 2, 2_000, "second SSE connection");
  await waitFor(() => outcomeBridge.isOnline(), 2_000, "outcome bridge online");
  for (const ref of ["k1", "k2", "k3", "k4", "k5"]) {
    fake.emitEvent({
      type: "run.done",
      ref_id: ref,
      run: { id: ref, depth: 0, status: "done" },
    });
  }
  await waitFor(() => outcomeCalls.length === 5, 2_000, "all outcome notifications attempted");
  fake.emitEvent({ type: "post.created", ref_id: "post_alive", message: "stream still alive" });
  await waitFor(
    () => outcomeEvents.some((e) => e.refId === "post_alive"),
    2_000,
    "stream alive after notification failures",
  );
});

test("SSE bridge dedupe memory keeps the most recent 200 keys", async (t) => {
  const fake = new FakeEnsembleServer();
  await fake.start();
  const sent: string[] = [];
  const bridge = new EnsembleEventBridge({
    baseUrl: fake.url,
    backoffMs: [20],
    heartbeatMs: 0,
    getNotifySettings: () => ({ notifyOnDone: true, notifyOnApproval: false }),
    sendNotification: async (input) => {
      sent.push(input.key ?? "");
      return { status: "sent", notificationId: "n" };
    },
  });
  bridge.start();
  t.after(async () => {
    bridge.stop();
    await fake.close();
  });

  await fake.waitForSseConnection(1);
  await waitFor(() => bridge.isOnline(), 2_000, "bridge online");

  for (let i = 0; i < 200; i += 1) {
    const ref = `cap_${i}`;
    fake.emitEvent({
      type: "run.done",
      ref_id: ref,
      run: { id: ref, depth: 0, status: "done" },
    });
  }
  await waitFor(() => sent.length === 200, 3_000, "200 notifications");
  assert.equal(sent[0], "ensemble:done:cap_0");

  fake.emitEvent({
    type: "run.done",
    ref_id: "cap_200",
    run: { id: "cap_200", depth: 0, status: "done" },
  });
  await waitFor(() => sent.length === 201, 2_000, "201st notification evicts oldest");

  fake.emitEvent({
    type: "run.done",
    ref_id: "cap_0",
    run: { id: "cap_0", depth: 0, status: "done" },
  });
  await waitFor(() => sent.length === 202, 2_000, "evicted key notifies again");
  assert.equal(sent[201], "ensemble:done:cap_0");

  fake.emitEvent({
    type: "run.done",
    ref_id: "cap_2",
    run: { id: "cap_2", depth: 0, status: "done" },
  });
  await sleep(40);
  assert.equal(sent.length, 202, "keys still inside the 200-window stay deduped");
});

test("SSE bridge notifies on second follow-up wave completion and on root run.failed", async (t) => {
  const fake = new FakeEnsembleServer();
  await fake.start();
  const sent: Array<{ title: string; key?: string }> = [];
  const bridge = new EnsembleEventBridge({
    baseUrl: fake.url,
    backoffMs: [20],
    heartbeatMs: 0,
    getNotifySettings: () => ({ notifyOnDone: true, notifyOnApproval: true }),
    sendNotification: async (input) => {
      sent.push({ title: input.title, key: input.key });
      return { status: "sent", notificationId: "n" };
    },
  });
  bridge.start();
  t.after(async () => {
    bridge.stop();
    await fake.close();
  });

  await fake.waitForSseConnection(1);
  await waitFor(() => bridge.isOnline(), 2_000, "bridge online");

  fake.emitEvent({
    type: "run.done",
    ref_id: "run_swarm_root",
    run: { id: "run_swarm_root", depth: 0, status: "done", label: "Swarm", updated_at: "2026-12-28T10:00:00Z" },
  });
  fake.emitEvent({
    type: "run.done",
    ref_id: "run_swarm_root",
    run: { id: "run_swarm_root", depth: 0, status: "done", label: "Swarm", updated_at: "2026-12-28T15:00:00Z" },
  });
  fake.emitEvent({
    type: "run.failed",
    ref_id: "run_broken_root",
    message: "verify failed",
    run: { id: "run_broken_root", depth: 0, status: "failed", label: "Broken", last_error: "exit 1", updated_at: "2026-12-28T15:05:00Z" },
  });

  await waitFor(() => sent.length === 3, 2_000, "both waves and failed root notify");
  assert.ok(sent[0].title.includes("已完成"));
  assert.ok(sent[1].title.includes("已完成"));
  assert.ok(sent[2].title.includes("失败"));

  fake.emitEvent({
    type: "run.done",
    ref_id: "run_swarm_generic",
    run: {
      id: "run_swarm_generic",
      depth: 0,
      status: "done",
      label: "无组长蜂群（网关自动编队）",
      goal: "Leaderless Peer Swarm Mission (3 equal peers, NO Lead):\n核查数据库索引\n\nCheck `ensemble task list`",
      updated_at: "2026-12-28T15:10:00Z",
    },
  });
  await waitFor(() => sent.length === 4, 2_000, "generic swarm label notification cleaned");
  assert.match(sent[3].title, /核查数据库索引/);
  assert.equal(sent[3].title.includes("无组长蜂群（网关自动编队）"), false);
  assert.equal(sent[3].title.includes("Leaderless Peer Swarm Mission"), false);
});

test("startDaemonRpc handles online, non-macOS, launchctl success and failure", async (t) => {
  const servers: FakeEnsembleServer[] = [];
  const track = (server: FakeEnsembleServer): FakeEnsembleServer => {
    servers.push(server);
    return server;
  };
  t.after(async () => {
    for (const server of servers) await server.close();
  });
  const onlineFake = track(new FakeEnsembleServer());
  await onlineFake.start();
  const onlineClient = new EnsembleClient({ baseUrl: onlineFake.url, readTimeoutMs: 500 });
  let onlineExecCalls = 0;
  const onlineResult = await startDaemonRpc(onlineClient, {
    platform: "darwin",
    exec: async () => {
      onlineExecCalls += 1;
      return { stdout: "", stderr: "" };
    },
  });
  assert.deepEqual(onlineResult, {
    ok: true,
    online: true,
    message: "Agent Ensemble daemon 已在线",
  });
  assert.equal(onlineExecCalls, 0);
  await onlineFake.close();

  const deadFake = track(new FakeEnsembleServer());
  await deadFake.start();
  const deadUrl = deadFake.url;
  await deadFake.close();
  const deadClient = new EnsembleClient({ baseUrl: deadUrl, readTimeoutMs: 500 });

  let linuxExecCalls = 0;
  const linuxResult = await startDaemonRpc(deadClient, {
    platform: "linux",
    exec: async () => {
      linuxExecCalls += 1;
      return { stdout: "", stderr: "" };
    },
  });
  assert.equal(linuxResult.ok, false);
  assert.equal(linuxResult.online, false);
  assert.match(linuxResult.message, /手动/);
  assert.equal(linuxExecCalls, 0);

  let overviewDown = true;
  const macFake = track(new FakeEnsembleServer({ overviewDown: () => overviewDown }));
  await macFake.start();
  const macClient = new EnsembleClient({ baseUrl: macFake.url, readTimeoutMs: 500 });
  const execCalls: Array<{ command: string; args: string[] }> = [];
  const macResult = await startDaemonRpc(macClient, {
    platform: "darwin",
    uid: 501,
    waitMs: 400,
    pollMs: 10,
    exec: async (command, args) => {
      execCalls.push({ command, args: [...args] });
      overviewDown = false;
      return { stdout: "", stderr: "" };
    },
  });
  assert.equal(macResult.ok, true);
  assert.equal(macResult.online, true);
  assert.match(macResult.message, /launchctl/);
  assert.equal(execCalls.length, 1);
  assert.equal(execCalls[0].command, "launchctl");
  assert.deepEqual(execCalls[0].args, [
    "kickstart",
    "-k",
    `gui/501/${DAEMON_SERVICE_LABEL}`,
  ]);
  await macFake.close();

  let neverOnline = true;
  const slowFake = track(new FakeEnsembleServer({ overviewDown: () => neverOnline }));
  await slowFake.start();
  const slowClient = new EnsembleClient({ baseUrl: slowFake.url, readTimeoutMs: 500 });
  let slowExecCalls = 0;
  const slowResult = await startDaemonRpc(slowClient, {
    platform: "darwin",
    uid: 501,
    waitMs: 30,
    pollMs: 5,
    exec: async () => {
      slowExecCalls += 1;
      return { stdout: "", stderr: "" };
    },
  });
  assert.equal(slowResult.ok, false);
  assert.equal(slowResult.online, false);
  assert.match(slowResult.message, /未就绪/);
  assert.equal(slowExecCalls, 1);
  await slowFake.close();

  let failExecCalls = 0;
  const failResult = await startDaemonRpc(deadClient, {
    platform: "darwin",
    uid: 501,
    exec: async () => {
      failExecCalls += 1;
      throw new Error("service not found");
    },
  });
  assert.equal(failResult.ok, false);
  assert.equal(failResult.online, false);
  assert.match(failResult.message, /launchctl kickstart 失败/);
  assert.match(failResult.message, /手动/);
  assert.equal(failExecCalls, 1);
});

test("index.server registers all RPCs, hot-reloads settings, streams events, and cleans up", async (t) => {
  const fakeA = new FakeEnsembleServer();
  await fakeA.start();
  const fakeB = new FakeEnsembleServer();
  await fakeB.start();

  const harness = createMockPluginServer(readySettings(fakeA.url));
  const cleanup = contribute(harness.context);
  t.after(async () => {
    await cleanup();
    await fakeA.close();
    await fakeB.close();
  });

  assert.equal(harness.rpcs.size, 12);
  for (const name of [
    "ensemble.overview.get",
    "ensemble.run.family",
    "ensemble.run.live",
    "ensemble.run.diff",
    "ensemble.run.create",
    "ensemble.run.steer",
    "ensemble.run.action",
    "ensemble.runs.rename",
    "ensemble.runs.scale",
    "ensemble.approval.decide",
    "ensemble.settings.approval-mode",
    "ensemble.daemon.start",
  ]) {
    assert.ok(harness.rpcs.has(name), `missing RPC ${name}`);
  }
  assert.ok(harness.subscriptions.has("ensemble.events.watch"));

  const overviewA = await harness.rpcs.get("ensemble.overview.get")!({});
  assert.equal(overviewA.online, true);
  assert.equal(overviewA.baseUrl, fakeA.url);

  await fakeA.waitForSseConnection(1);
  const pushed: WatchEvent[] = [];
  const abortController = new AbortController();
  const subscriptionCleanup = harness.subscriptions.get("ensemble.events.watch")!(
    {},
    {
      push: async (event: WatchEvent) => {
        pushed.push(event);
      },
      signal: abortController.signal,
      paseo: {},
    },
  );
  assert.equal(typeof subscriptionCleanup, "function");

  fakeA.emitEvent({
    type: "run.updated",
    ref_id: "run_a",
    project_id: "proj_1",
    message: "from A",
  });
  await waitFor(() => pushed.some((e) => e.refId === "run_a"), 2_000, "delta pushed from A");

  await harness.emitSettings(
    readySettings(fakeB.url, { notifyOnDone: true, notifyOnApproval: true }),
  );
  await fakeB.waitForSseConnection(1);
  await waitFor(() => fakeA.openSseCount() === 0, 2_000, "old SSE closed after hot reload");

  const overviewB = await harness.rpcs.get("ensemble.overview.get")!({});
  assert.equal(overviewB.online, true);
  assert.equal(overviewB.baseUrl, fakeB.url);
  assert.ok(fakeB.requests.some((r) => r.path === "/api/overview"));

  fakeB.emitEvent({
    type: "run.updated",
    ref_id: "run_b",
    project_id: "proj_2",
    message: "from B",
  });
  await waitFor(() => pushed.some((e) => e.refId === "run_b"), 2_000, "delta pushed from B");

  fakeB.emitEvent({
    type: "run.done",
    ref_id: "run_root_b",
    message: "done on B",
    run: { id: "run_root_b", depth: 0, label: "Swarm B", status: "done" },
  });
  await waitFor(() => harness.notifications.length === 1, 2_000, "notification via plugin");
  assert.equal(harness.notifications[0].key, "ensemble:done:run_root_b");

  const overviewCountBeforeInvalid = fakeB.requests.filter(
    (r) => r.path === "/api/overview",
  ).length;
  await harness.emitSettings(
    readySettings("http://evil.example.com:7337", { notifyOnDone: true, notifyOnApproval: true }),
  );
  const overviewAfterInvalid = await harness.rpcs.get("ensemble.overview.get")!({});
  assert.equal(overviewAfterInvalid.online, true);
  assert.equal(overviewAfterInvalid.baseUrl, fakeB.url);
  assert.equal(
    fakeB.requests.filter((r) => r.path === "/api/overview").length,
    overviewCountBeforeInvalid + 1,
  );

  await harness.emitSettings({ status: "invalid", revision: "3", error: "bad values" });
  const overviewAfterInvalidState = await harness.rpcs.get("ensemble.overview.get")!({});
  assert.equal(overviewAfterInvalidState.baseUrl, fakeB.url);

  abortController.abort();
  const pushedCountAfterAbort = pushed.length;
  fakeB.emitEvent({ type: "post.created", ref_id: "post_after_abort", message: "ignored" });
  await sleep(40);
  assert.equal(pushed.length, pushedCountAfterAbort, "aborted subscription must stop receiving");

  await cleanup();
  assert.equal(harness.unsubscribeSettingsCalls(), 1);
  await waitFor(() => fakeB.openSseCount() === 0, 2_000, "bridge stopped on cleanup");
});

test("default plugin settings suppress run.done/run.failed notifications while preserving pending approval alerts", async (t) => {
  const { ensembleSettings } = await import(new URL("../shared/contracts.ts", import.meta.url).href);
  const parsedDefaults = ensembleSettings.schema.parse({});
  assert.equal(parsedDefaults.notifyOnDone, false);
  assert.equal(parsedDefaults.notifyOnApproval, true);

  const fake = new FakeEnsembleServer();
  await fake.start();
  const harness = createMockPluginServer({
    status: "ready",
    revision: "1",
    values: { baseUrl: fake.url },
  });
  const cleanup = contribute(harness.context);
  t.after(async () => {
    await cleanup();
    await fake.close();
  });

  await fake.waitForSseConnection(1);
  fake.emitEvent({
    type: "run.done",
    ref_id: "run_silent_done",
    message: "completed",
    run: { id: "run_silent_done", depth: 0, label: "Swarm Done", status: "done" },
  });
  fake.emitEvent({
    type: "run.failed",
    ref_id: "run_silent_fail",
    message: "failed",
    run: { id: "run_silent_fail", depth: 0, label: "Swarm Fail", status: "failed" },
  });
  await sleep(60);
  assert.equal(harness.notifications.length, 0, "run.done and run.failed must stay silent under default settings");

  fake.emitEvent({
    type: "approval.created",
    ref_id: "apr_default_on",
    project_id: "proj_1",
    approval: {
      id: "apr_default_on",
      status: "pending",
      title: "Push to prod",
      run_id: "run_silent_done",
    },
  });
  await waitFor(() => harness.notifications.length === 1, 2_000, "approval notification still fires by default");
  assert.equal(harness.notifications[0].key, "ensemble:approval:apr_default_on");
});
