import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

import type { Run, RunStatus } from "../types";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

export function isTerminalStatus(status: RunStatus): boolean {
  return status === "done" || status === "failed" || status === "cancelled";
}

export function runRootGoal(run: Run | null | undefined): string {
  if (!run) return "";
  if (Array.isArray(run.turns) && run.turns.length > 0 && run.turns[0].prompt) {
    return run.turns[0].prompt;
  }
  return run.goal || "";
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
