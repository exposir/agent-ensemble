// [INPUT]: 依赖 ../types 状态枚举与 ./topology-types 家族树结构及任务归属解析
// [OUTPUT]: 导出 applyTopologyVisibility、collectTopologyKeepRunIds、TopologyVisibilityOptions 与家族/全局隐藏计数结果
// [POS]: web/src/lib 的拓扑可见性纯函数模块，为空间拓扑与时序泳道提供同源「隐藏已完成」裁剪
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type { RunStatus, TeamTask } from "../types";
import {
  resolveTaskAgentId,
  type TeamFamily,
} from "./topology-types";

const ATTENTION_STATUSES = new Set<RunStatus>([
  "pending",
  "claimed",
  "running",
  "waiting_approval",
  "verifying",
  "failed",
]);

const HIDEABLE_RUN_STATUSES = new Set<RunStatus>(["done", "cancelled"]);

function isTerminalTask(task: TeamTask): boolean {
  return task.status === "done" || task.status === "failed";
}

export interface TopologyVisibilityOptions {
  hideCompleted?: boolean;
  keepRunIds?: readonly string[];
}

export interface FamilyVisibilityResult {
  family: TeamFamily;
  hiddenMembers: number;
  hideableMembers: number;
}

export interface TopologyVisibilityResult {
  families: FamilyVisibilityResult[];
  hiddenMembers: number;
  hideableMembers: number;
}

function pruneFamily(
  fam: TeamFamily,
  options: TopologyVisibilityOptions,
): FamilyVisibilityResult {
  const pendingApprovalRunIds = new Set<string>();
  for (const a of fam.approvals) {
    if (a.status === "pending" && a.run_id) pendingApprovalRunIds.add(a.run_id);
  }
  const mixedActive =
    pendingApprovalRunIds.size > 0 ||
    fam.members.some(
      (m) =>
        ATTENTION_STATUSES.has(m.status) || pendingApprovalRunIds.has(m.id),
    );
  if (!mixedActive) {
    return { family: fam, hiddenMembers: 0, hideableMembers: 0 };
  }

  const keepRunIds = new Set(options.keepRunIds || []);
  const hiddenSet = new Set<string>();
  for (const m of fam.members) {
    if (m.id === fam.root.id) continue;
    if (!HIDEABLE_RUN_STATUSES.has(m.status)) continue;
    if (keepRunIds.has(m.id)) continue;
    hiddenSet.add(m.id);
  }

  for (const t of fam.tasks) {
    if (isTerminalTask(t)) continue;
    const ownerId = resolveTaskAgentId(t, fam.members);
    if (ownerId) hiddenSet.delete(ownerId);
  }
  for (const id of pendingApprovalRunIds) hiddenSet.delete(id);
  for (const id of keepRunIds) hiddenSet.delete(id);

  let changed = true;
  while (changed) {
    changed = false;
    for (const m of fam.members) {
      if (hiddenSet.has(m.id)) continue;
      const visited = new Set<string>([m.id]);
      let cur = fam.parentOf.get(m.id);
      while (cur && !visited.has(cur)) {
        visited.add(cur);
        if (hiddenSet.delete(cur)) changed = true;
        cur = fam.parentOf.get(cur);
      }
    }
  }

  const hideableMembers = hiddenSet.size;
  const hideCompleted = Boolean(options.hideCompleted);
  if (!hideCompleted || hideableMembers === 0) {
    return { family: fam, hiddenMembers: 0, hideableMembers };
  }

  const visibleMembers = fam.members.filter((m) => !hiddenSet.has(m.id));
  const visibleIds = new Set(visibleMembers.map((m) => m.id));
  const parentOf = new Map<string, string>();
  for (const [child, parent] of fam.parentOf) {
    if (visibleIds.has(child) && visibleIds.has(parent)) {
      parentOf.set(child, parent);
    }
  }
  const depthOf = new Map<string, number>();
  for (const [id, depth] of fam.depthOf) {
    if (visibleIds.has(id)) depthOf.set(id, depth);
  }
  const visibleTasks = fam.tasks.filter((t) => !isTerminalTask(t));
  const hadOrchestration =
    fam.members.length > 1 ||
    fam.tasks.length > 0 ||
    fam.posts.length > 0 ||
    fam.approvals.length > 0;

  const family: TeamFamily = {
    ...fam,
    members: visibleMembers,
    parentOf,
    depthOf,
    tasks: visibleTasks,
    preserveConvergence: hadOrchestration,
  };
  return { family, hiddenMembers: hideableMembers, hideableMembers };
}

export function applyTopologyVisibility(
  families: readonly TeamFamily[],
  options: TopologyVisibilityOptions,
): TopologyVisibilityResult {
  const results = families.map((fam) => pruneFamily(fam, options));
  let hiddenMembers = 0;
  let hideableMembers = 0;
  for (const r of results) {
    hiddenMembers += r.hiddenMembers;
    hideableMembers += r.hideableMembers;
  }
  return { families: results, hiddenMembers, hideableMembers };
}

export function collectTopologyKeepRunIds(
  runs: readonly { id: string }[],
  selectedRunId: string | null,
  selectedNodeId: string | null,
): string[] {
  const ids = new Set<string>();
  if (selectedRunId) ids.add(selectedRunId);
  if (selectedNodeId) {
    if (selectedNodeId.startsWith("turn:")) {
      const runId = selectedNodeId.split(":")[1];
      if (runId) ids.add(runId);
    } else if (runs.some((r) => r.id === selectedNodeId)) {
      ids.add(selectedNodeId);
    }
  }
  return Array.from(ids);
}
