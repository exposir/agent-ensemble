// [INPUT]: 依赖 clsx、tailwind-merge 与 ../types 中的 Run / RunFamilyDetail / RunStatus 类型
// [OUTPUT]: 导出 cn、statusTone、statusLabel、isTerminalStatus、isActivelyRunningStatus、isSwarmGatewayRun、runSandboxLabel、runAgentLabel、runModelLabel、fmtDur、fmtTok、relTime、resolveRootRun、collectTeamRuns、mergeRunScope 等纯函数
// [POS]: web/src/lib 的无副作用通用工具库，供全部视图组件与拓扑布局引擎共享
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

import type { Run, RunFamilyDetail, RunStatus } from "../types";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

export function runAgentLabel(
  run: Pick<Run, "agent_cli" | "model" | "depth"> | null | undefined,
): string {
  if (!run) return "agy";
  const explicit = (run.agent_cli || "").trim();
  if (explicit) return explicit;
  const lm = (run.model || "").trim().toLowerCase();
  if (
    lm.startsWith("group/deepseek") ||
    lm === "deepseek1214" ||
    lm === "deepseek-flash-1214" ||
    lm.startsWith("claude-")
  ) {
    return "claude";
  }
  if (lm.startsWith("gpt-")) return "codex";
  return run.depth > 0 ? "claude" : "agy";
}

export function runModelLabel(
  run: Pick<Run, "agent_cli" | "model" | "depth"> | null | undefined,
): string {
  if (!run) return "gemini-4-neon-high";
  const explicit = (run.model || "").trim();
  if (explicit) return explicit;
  const agent = runAgentLabel(run);
  if (agent === "agy") return "gemini-4-neon-high";
  return "group/deepseek1214";
}

export function isSwarmGatewayRun(
  run: Pick<Run, "mode" | "depth"> | null | undefined,
): boolean {
  return Boolean(run && run.mode === "swarm" && run.depth === 0);
}

export function runSandboxLabel(
  run: Pick<Run, "mode" | "depth" | "sandbox_mode"> | null | undefined,
  fallback = "worktree",
): string {
  if (!run) return fallback;
  if (isSwarmGatewayRun(run)) return "readonly";
  return run.sandbox_mode || fallback;
}

export function isTerminalStatus(status: RunStatus): boolean {
  return status === "done" || status === "failed" || status === "cancelled";
}

export function isActivelyRunningStatus(status?: RunStatus): boolean {
  return (
    status === "running" || status === "claimed" || status === "verifying"
  );
}

export function liveElapsedMs(
  run: Run | null | undefined,
  nowMs = Date.now(),
): number {
  if (!run) return 0;
  const base = run.duration_ms || 0;
  if (!isActivelyRunningStatus(run.status)) return base;
  const lastTurn =
    Array.isArray(run.turns) && run.turns.length > 0
      ? run.turns[run.turns.length - 1]
      : null;
  if (lastTurn && lastTurn.finished_at) return base;
  const anchorIso =
    run.updated_at ||
    lastTurn?.created_at ||
    run.started_at ||
    run.created_at;
  if (!anchorIso) return base;
  const anchorMs = new Date(anchorIso).getTime();
  if (!Number.isFinite(anchorMs)) return base;
  return base + Math.max(0, nowMs - anchorMs);
}

export function runRootGoal(run: Run | null | undefined): string {
  if (!run) return "";
  if (run.goal && !run.goal.startsWith("### Team Roster")) {
    return run.goal;
  }
  if (Array.isArray(run.turns) && run.turns.length > 0 && run.turns[0].prompt) {
    return run.turns[0].prompt;
  }
  return run.goal || "";
}

export function mergeRunScope(
  runs: Run[],
  family: RunFamilyDetail | null | undefined,
): Run[] {
  if (!family) return runs;
  const byId = new Map<string, Run>();
  for (const r of runs) byId.set(r.id, r);
  for (const r of family.family_runs || []) byId.set(r.id, r);
  if (family.run?.id) byId.set(family.run.id, family.run);
  return Array.from(byId.values());
}

export function resolveRootRun(
  runs: Run[],
  curRun: Run | null | undefined,
): Run | null {
  if (!curRun) return null;
  const byId = new Map<string, Run>();
  for (const r of runs) byId.set(r.id, r);
  let cur: Run = curRun;
  for (let hop = 0; hop < 8 && cur.parent_run_id; hop++) {
    const parent = byId.get(cur.parent_run_id);
    if (!parent) break;
    cur = parent;
  }
  return cur;
}

export function collectTeamRuns(
  runs: Run[],
  curRun: Run | null | undefined,
): Run[] {
  const root = resolveRootRun(runs, curRun);
  if (!root) return [];
  const childrenByParent = new Map<string, Run[]>();
  for (const r of runs) {
    if (!r.parent_run_id) continue;
    const arr = childrenByParent.get(r.parent_run_id);
    if (arr) arr.push(r);
    else childrenByParent.set(r.parent_run_id, [r]);
  }
  const out: Run[] = [root];
  const seen = new Set<string>([root.id]);
  for (let i = 0; i < out.length; i++) {
    const kids = childrenByParent.get(out[i].id);
    if (!kids) continue;
    for (const k of kids) {
      if (!seen.has(k.id)) {
        seen.add(k.id);
        out.push(k);
      }
    }
  }
  return out;
}

export function isManagedWorktree(run: Run | null | undefined): boolean {
  if (!run || !run.worktree_path) return false;
  return (
    run.worktree_path.includes("/worktrees/") ||
    (run.branch_name || "").startsWith("ensemble/")
  );
}

export function relTime(iso?: string): string {
  if (!iso) return "";
  const diff = Math.max(
    0,
    Math.floor((Date.now() - new Date(iso).getTime()) / 1000),
  );
  if (diff < 60) return "刚刚";
  if (diff < 3600) return `${Math.floor(diff / 60)}m`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h`;
  return `${Math.floor(diff / 86400)}d`;
}

export function fmtDur(ms?: number): string {
  if (!ms || ms <= 0) return "";
  const s = Math.round(ms / 1000);
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  const rem = s % 60;
  return rem > 0 ? `${m}m ${rem}s` : `${m}m`;
}

export function fmtTok(n?: number): string {
  if (!n || n <= 0) return "";
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M tok`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k tok`;
  return `${n} tok`;
}

export function statusLabel(status: RunStatus): string {
  const map: Record<RunStatus, string> = {
    pending: "排队中",
    claimed: "已认领",
    running: "运行中",
    idle: "待命中",
    waiting_approval: "待审批",
    verifying: "验证中",
    done: "已完成",
    failed: "失败",
    cancelled: "已取消",
  };
  return map[status] || status;
}

export function statusTone(
  status: RunStatus,
): "neutral" | "blue" | "amber" | "green" | "red" | "purple" {
  switch (status) {
    case "running":
    case "claimed":
    case "verifying":
      return "blue";
    case "idle":
      return "purple";
    case "waiting_approval":
      return "amber";
    case "done":
      return "green";
    case "failed":
    case "cancelled":
      return "red";
    default:
      return "neutral";
  }
}

export const WORKSPACE_COLORS = [
  "#10b981",
  "#3b82f6",
  "#f59e0b",
  "#8b5cf6",
  "#ec4899",
  "#06b6d4",
];
