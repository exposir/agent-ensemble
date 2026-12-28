// [INPUT]: 依赖 @getpaseo/plugin/server 的 execCommand、ensemble-client 探活与标准库定时器
// [OUTPUT]: 导出 startDaemonRpc、DAEMON_SERVICE_LABEL 与 StartDaemonResult
// [POS]: Paseo 插件 Server 运行时的一键启动本机 Agent Ensemble daemon 控制层（macOS launchd）
import { execCommand } from "@getpaseo/plugin/server";
import type { EnsembleClient } from "./ensemble-client.ts";

export const DAEMON_SERVICE_LABEL = "io.github.exposir.agent-ensemble";

const DEFAULT_WAIT_MS = 5_000;
const DEFAULT_POLL_MS = 500;

export interface StartDaemonResult {
  ok: boolean;
  online: boolean;
  message: string;
}

export interface StartDaemonDeps {
  platform?: NodeJS.Platform;
  uid?: number;
  exec?: typeof execCommand;
  probe?: () => Promise<boolean>;
  waitMs?: number;
  pollMs?: number;
  sleep?: (ms: number) => Promise<void>;
}

type DaemonClientLike = Pick<EnsembleClient, "baseUrl" | "probeOnline">;

function defaultSleep(ms: number): Promise<void> {
  return new Promise((resolve) => {
    setTimeout(resolve, Math.max(0, ms));
  });
}

export async function startDaemonRpc(
  client: DaemonClientLike,
  deps: StartDaemonDeps = {},
): Promise<StartDaemonResult> {
  const rawProbe = deps.probe ?? (() => client.probeOnline());
  const probe = async (): Promise<boolean> => {
    try {
      return await rawProbe();
    } catch {
      return false;
    }
  };
  const platform = deps.platform ?? process.platform;

  if (await probe()) {
    return { ok: true, online: true, message: "Agent Ensemble daemon 已在线" };
  }

  if (platform !== "darwin") {
    return {
      ok: false,
      online: false,
      message: `当前系统 (${platform}) 不支持 launchctl 自动启动，请手动运行 ensemble serve 或启动 Agent Ensemble 桌面应用（${client.baseUrl}）。`,
    };
  }

  const uid =
    deps.uid ?? (typeof process.getuid === "function" ? process.getuid() : 0);
  const exec = deps.exec ?? execCommand;
  const target = `gui/${uid}/${DAEMON_SERVICE_LABEL}`;
  try {
    await exec("launchctl", ["kickstart", "-k", target], { timeout: 5_000 });
  } catch (err) {
    const detail = err instanceof Error ? err.message : String(err);
    return {
      ok: false,
      online: false,
      message: `launchctl kickstart 失败：${detail}。请确认已安装 Agent Ensemble launchd 服务，或手动运行 ensemble serve 启动 daemon。`,
    };
  }

  const waitMs = deps.waitMs ?? DEFAULT_WAIT_MS;
  const pollMs = Math.max(1, deps.pollMs ?? DEFAULT_POLL_MS);
  const sleep = deps.sleep ?? defaultSleep;
  const deadline = Date.now() + Math.max(0, waitMs);

  while (true) {
    if (await probe()) {
      return {
        ok: true,
        online: true,
        message: "已通过 launchctl 启动 Agent Ensemble daemon",
      };
    }
    const remaining = deadline - Date.now();
    if (remaining <= 0) break;
    await sleep(Math.min(pollMs, remaining));
  }

  const waitSeconds = Math.max(1, Math.round(waitMs / 1000));
  return {
    ok: false,
    online: false,
    message: `已发送 launchctl 启动指令，但 ${waitSeconds} 秒内 daemon 未就绪，请检查 launchd 服务日志或手动运行 ensemble serve。`,
  };
}
