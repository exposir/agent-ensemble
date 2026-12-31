// [INPUT]: 依赖 @getpaseo/plugin/server 的 PluginServerContext、shared/contracts.ts 契约与 server/* 运行时模块
// [OUTPUT]: 默认导出 contribute，注册设置热更新、12 个 RPC 与 watchEventsSub 订阅并返回清理函数
// [POS]: Paseo 插件 Server 运行时入口，把本机 Agent Ensemble daemon 桥接为 Paseo RPC/订阅/通知
import type { PluginServerContext } from "@getpaseo/plugin/server";
import { DEFAULT_ENSEMBLE_URL, createRunRpc, decideApprovalRpc, ensembleSettings, getDiffRpc, getLiveLogRpc, getOverviewRpc, getRunFamilyRpc, renameRunRpc, runActionRpc, scaleSwarmRpc, setApprovalModeRpc, startDaemonRpc as startDaemonContract, steerRunRpc, watchEventsSub } from "./shared/contracts.ts";
import { EnsembleClient, EnsembleClientError, normalizeEnsembleBaseUrl } from "./server/ensemble-client.ts";
import { EnsembleEventBridge } from "./server/sse-bridge.ts";
import { startDaemonRpc as startDaemonControl } from "./server/daemon-control.ts";

interface RuntimeSettings {
  baseUrl: string;
  notifyOnDone: boolean;
  notifyOnApproval: boolean;
}

function readSettingsValues(state: unknown): RuntimeSettings | null {
  if (!state || typeof state !== "object") return null;
  const candidate = state as { status?: unknown; values?: unknown };
  if (candidate.status !== "ready" || !candidate.values || typeof candidate.values !== "object") {
    return null;
  }
  const values = candidate.values as Partial<RuntimeSettings>;
  return {
    baseUrl:
      typeof values.baseUrl === "string" && values.baseUrl.trim()
        ? values.baseUrl
        : DEFAULT_ENSEMBLE_URL,
    notifyOnDone: typeof values.notifyOnDone === "boolean" ? values.notifyOnDone : false,
    notifyOnApproval:
      typeof values.notifyOnApproval === "boolean" ? values.notifyOnApproval : true,
  };
}

function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

export function contribute(server: PluginServerContext) {
  let disposed = false;

  const settings = server.registerSettings(ensembleSettings);
  const runtime: RuntimeSettings = {
    baseUrl: DEFAULT_ENSEMBLE_URL,
    notifyOnDone: false,
    notifyOnApproval: true,
  };
  const client = new EnsembleClient({ baseUrl: DEFAULT_ENSEMBLE_URL });
  const bridge = new EnsembleEventBridge({
    baseUrl: DEFAULT_ENSEMBLE_URL,
    autoStart: false,
    getNotifySettings: () => ({
      notifyOnDone: runtime.notifyOnDone,
      notifyOnApproval: runtime.notifyOnApproval,
    }),
    sendNotification: (input) => server.notifications.send(input),
  });

  let resolveReady!: () => void;
  const ready = new Promise<void>((resolve) => {
    resolveReady = resolve;
  });
  let readyResolved = false;
  let readyTimer: ReturnType<typeof setTimeout> | null = null;
  const markReady = () => {
    if (readyResolved) return;
    readyResolved = true;
    if (readyTimer) {
      clearTimeout(readyTimer);
      readyTimer = null;
    }
    resolveReady();
  };
  readyTimer = setTimeout(markReady, 2_000);

  const applyState = (state: unknown) => {
    if (disposed) return;
    const values = readSettingsValues(state);
    if (!values) return;
    runtime.notifyOnDone = values.notifyOnDone;
    runtime.notifyOnApproval = values.notifyOnApproval;

    let normalized: string;
    try {
      normalized = normalizeEnsembleBaseUrl(values.baseUrl);
    } catch {
      // Keep the last valid loopback URL; an invalid setting must never point the proxy off-host.
      return;
    }
    runtime.baseUrl = normalized;
    if (normalized !== client.baseUrl) {
      client.setBaseUrl(normalized);
      bridge.setBaseUrl(normalized);
    }
  };

  let sawSubscriptionUpdate = false;
  let unsubscribeSettings: (() => void | Promise<void>) | undefined;
  try {
    unsubscribeSettings = settings.subscribe((state) => {
      sawSubscriptionUpdate = true;
      applyState(state);
      if (readSettingsValues(state)) markReady();
    });
  } catch {
    unsubscribeSettings = undefined;
  }

  void settings
    .read()
    .then((state) => {
      if (!sawSubscriptionUpdate) applyState(state);
      markReady();
    })
    .catch(() => {
      markReady();
    });

  void ready.then(() => {
    if (!disposed) bridge.start();
  });

  server.handle(getOverviewRpc, async () => {
    await ready;
    const baseUrl = client.baseUrl;
    try {
      const data = await client.fetchOverviewSlim();
      return { online: true, baseUrl, data };
    } catch (err) {
      return { online: false, baseUrl, error: errorMessage(err) };
    }
  });

  server.handle(getRunFamilyRpc, async ({ id }) => {
    await ready;
    return client.getRunFamily(id);
  });

  server.handle(getLiveLogRpc, async ({ id }) => {
    await ready;
    return client.getLiveLog(id);
  });

  server.handle(getDiffRpc, async ({ id }) => {
    await ready;
    return client.getDiff(id);
  });

  server.handle(createRunRpc, async (input) => {
    await ready;
    return client.createRun(input);
  });

  server.handle(steerRunRpc, async ({ id, message, deliver, wakeWorkers }) => {
    await ready;
    return client.steerRun(id, message, deliver, wakeWorkers);
  });

  server.handle(runActionRpc, async ({ id, action, message }) => {
    await ready;
    return client.runAction(id, action, message);
  });

  server.handle(renameRunRpc, async ({ id, label }) => {
    await ready;
    return client.renameRun(id, label);
  });

  server.handle(scaleSwarmRpc, async ({ id, add, target }) => {
    await ready;
    return client.scaleSwarm(id, { add, target });
  });

  server.handle(decideApprovalRpc, async ({ id, decision, note }) => {
    await ready;
    return client.decideApproval(id, decision, note);
  });

  server.handle(setApprovalModeRpc, async ({ mode }) => {
    await ready;
    return client.setApprovalMode(mode);
  });

  server.handle(startDaemonContract, async () => {
    await ready;
    return startDaemonControl(client);
  });

  server.handle(watchEventsSub, (_input, context) => {
    let closed = false;
    const unsubscribe = bridge.subscribe((event) => {
      if (closed || context.signal.aborted) return;
      void context.push(event).catch(() => {
        // Subscriber disconnected mid-push; abort handling cleans the subscription up.
      });
    });
    const cleanup = () => {
      if (closed) return;
      closed = true;
      unsubscribe();
      context.signal.removeEventListener("abort", cleanup);
    };
    if (context.signal.aborted) {
      cleanup();
      return cleanup;
    }
    context.signal.addEventListener("abort", cleanup, { once: true });
    return cleanup;
  });

  return async () => {
    disposed = true;
    markReady();
    bridge.stop();
    try {
      await unsubscribeSettings?.();
    } catch {
      // Settings unsubscribe is best-effort during plugin reload.
    }
  };
}

export default contribute;
