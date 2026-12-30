// [INPUT]: 依赖 ../lib/api 的 SteerDeliver、../lib/topology-types 的 TopologyScope/TopologyVisualMode 与 ../types 的 SandboxMode
// [OUTPUT]: 导出 BoardScope、TopologyPrefs、DEFAULT_TOPOLOGY_PREFS、MAX_COMPOSER_DRAFTS、MAX_BOUNDED_RECORDS、全部持久化偏好归一化纯函数、upsertComposerDraft 与 upsertBoundedRecord/mergeBoundedRecord 有限容量缓存更新器
// [POS]: web/src/store 的偏好校验与有限容量字典纯函数库，为 use-ensemble-store 提供无副作用持久化归一化与 FIFO/LRU 内存封顶
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type { SteerDeliver } from "../lib/api";
import type {
  TopologyScope,
  TopologyVisualMode,
} from "../lib/topology-types";
import type { SandboxMode } from "../types";

export type BoardScope = "session" | "workspace" | "all";

export interface TopologyPrefs {
  visualMode: TopologyVisualMode;
  scope: TopologyScope;
  projectOnly: boolean;
  showMinimap: boolean;
  showDispatchEdges: boolean;
  showPeerMailEdges: boolean;
  showTaskEdges: boolean;
  showConvergeEdges: boolean;
  drawerExpanded: boolean;
  drawerWidth: number | null;
}

export const DEFAULT_TOPOLOGY_PREFS: TopologyPrefs = {
  visualMode: "dag",
  scope: "focused",
  projectOnly: false,
  showMinimap: true,
  showDispatchEdges: true,
  showPeerMailEdges: true,
  showTaskEdges: true,
  showConvergeEdges: true,
  drawerExpanded: false,
  drawerWidth: null,
};

export const MAX_COMPOSER_DRAFTS = 32;
export const MAX_BOUNDED_RECORDS = 64;

const VALID_SWARM_WORKERS = new Set([0, 2, 3, 4, 6]);
const VALID_SWARM_WAKE_WORKERS = new Set([1, 2, -1]);
const VALID_SANDBOX_MODES = new Set<SandboxMode>([
  "",
  "worktree",
  "readonly",
  "orbstack",
]);

// 0 means the Swarm Gateway entry agent picks worker count automatically; old persisted 2/3/4/6 stay manual.
export function normalizeSwarmWorkers(value: unknown): number {
  const n = typeof value === "number" ? value : Number(value);
  return VALID_SWARM_WORKERS.has(n) ? n : 0;
}

export function normalizeSwarmDeliver(value: unknown): SteerDeliver {
  return value === "blackboard" ? "blackboard" : "gateway";
}

export function normalizeSwarmWakeWorkers(value: unknown): number {
  const n = typeof value === "number" ? value : Number(value);
  return VALID_SWARM_WAKE_WORKERS.has(n) ? n : 1;
}

export function normalizeSandboxMode(value: unknown): SandboxMode {
  if (typeof value === "string" && VALID_SANDBOX_MODES.has(value as SandboxMode)) {
    return value as SandboxMode;
  }
  return "";
}

export function normalizeBoardScope(value: unknown): BoardScope {
  if (value === "workspace" || value === "all") return value;
  return "session";
}

export function normalizeTopologyDrawerWidth(value: unknown): number | null {
  if (typeof value !== "number" || !Number.isFinite(value)) return null;
  if (value < 360 || value > 860) return null;
  return Math.round(value);
}

export function normalizeTopologyPrefs(raw: unknown): TopologyPrefs {
  if (!raw || typeof raw !== "object") {
    return { ...DEFAULT_TOPOLOGY_PREFS };
  }
  const obj = raw as Record<string, unknown>;
  const scope: TopologyScope =
    obj.scope === "all" || obj.scope === "active" || obj.scope === "focused"
      ? obj.scope
      : DEFAULT_TOPOLOGY_PREFS.scope;

  return {
    visualMode: obj.visualMode === "swimlane" ? "swimlane" : "dag",
    scope,
    projectOnly:
      typeof obj.projectOnly === "boolean"
        ? obj.projectOnly
        : DEFAULT_TOPOLOGY_PREFS.projectOnly,
    showMinimap:
      typeof obj.showMinimap === "boolean"
        ? obj.showMinimap
        : DEFAULT_TOPOLOGY_PREFS.showMinimap,
    showDispatchEdges:
      typeof obj.showDispatchEdges === "boolean"
        ? obj.showDispatchEdges
        : DEFAULT_TOPOLOGY_PREFS.showDispatchEdges,
    showPeerMailEdges:
      typeof obj.showPeerMailEdges === "boolean"
        ? obj.showPeerMailEdges
        : DEFAULT_TOPOLOGY_PREFS.showPeerMailEdges,
    showTaskEdges:
      typeof obj.showTaskEdges === "boolean"
        ? obj.showTaskEdges
        : DEFAULT_TOPOLOGY_PREFS.showTaskEdges,
    showConvergeEdges:
      typeof obj.showConvergeEdges === "boolean"
        ? obj.showConvergeEdges
        : DEFAULT_TOPOLOGY_PREFS.showConvergeEdges,
    drawerExpanded:
      typeof obj.drawerExpanded === "boolean"
        ? obj.drawerExpanded
        : DEFAULT_TOPOLOGY_PREFS.drawerExpanded,
    drawerWidth: normalizeTopologyDrawerWidth(obj.drawerWidth),
  };
}

export function normalizeArchivedOpen(value: unknown): boolean {
  return typeof value === "boolean" ? value : false;
}

export function normalizeNullableId(value: unknown): string | null {
  if (typeof value !== "string") return null;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

export function upsertComposerDraft(
  drafts: Record<string, string>,
  key: string,
  value: string,
  maxEntries = MAX_COMPOSER_DRAFTS,
): Record<string, string> {
  if (!key) return drafts;
  if (!value) {
    if (!(key in drafts)) return drafts;
    const next = { ...drafts };
    delete next[key];
    return next;
  }
  if (drafts[key] === value) return drafts;
  const next = { ...drafts, [key]: value };
  const keys = Object.keys(next);
  while (keys.length > maxEntries) {
    const oldest = keys.shift();
    if (oldest !== undefined) delete next[oldest];
  }
  return next;
}

export function upsertBoundedRecord<T>(
  map: Record<string, T>,
  key: string,
  value: T,
  maxEntries = MAX_BOUNDED_RECORDS,
): Record<string, T> {
  if (!key || maxEntries <= 0) return map;
  const next = { ...map };
  if (key in next) {
    delete next[key];
  }
  next[key] = value;
  const keys = Object.keys(next);
  while (keys.length > maxEntries) {
    const oldest = keys.shift();
    if (oldest !== undefined) delete next[oldest];
  }
  return next;
}

export function mergeBoundedRecord<T>(
  map: Record<string, T>,
  incoming: Record<string, T> | readonly (readonly [string, T])[],
  maxEntries = MAX_BOUNDED_RECORDS,
): Record<string, T> {
  const entries = Array.isArray(incoming)
    ? incoming
    : Object.entries(incoming);
  if (entries.length === 0) return map;
  let next = map;
  for (const [k, v] of entries) {
    next = upsertBoundedRecord(next, k, v, maxEntries);
  }
  return next;
}
