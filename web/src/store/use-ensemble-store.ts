// [INPUT]: 依赖 zustand、zustand/middleware（persist）、react useMemo 与 ../types 领域实体及 SseEvent 类型
// [OUTPUT]: 导出 useEnsembleStore 全局响应式状态容器（含 overview、fullRunsById 懒加载缓存、runFamilyById 归档家族快照、liveHeadlines、子智能体折叠与拓扑隐藏已完成偏好、默认空值分层的 Agent/模型选型与 composerModelVersion v2 迁移、O(1) applySseEvent 增量合并器）、normalizeSwarmWorkers 与 useSelectedRunFamily 选择器
// [POS]: web/src/store 的核心数据与 UI 状态中心，承接首屏 Slim 概览、SSE 增量实体流、持久化 UI 偏好与归档家族按需加载
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useMemo } from "react";
import { create } from "zustand";
import { createJSONStorage, persist, type StateStorage } from "zustand/middleware";

const memoryMap = new Map<string, string>();
const safeStorage: StateStorage = {
  getItem: (name) => {
    try {
      if (typeof window !== "undefined" && window.localStorage && typeof window.localStorage.getItem === "function") {
        return window.localStorage.getItem(name);
      }
    } catch {
      // fallback to memory
    }
    return memoryMap.get(name) ?? null;
  },
  setItem: (name, value) => {
    try {
      if (typeof window !== "undefined" && window.localStorage && typeof window.localStorage.setItem === "function") {
        window.localStorage.setItem(name, value);
        return;
      }
    } catch {
      // fallback to memory
    }
    memoryMap.set(name, value);
  },
  removeItem: (name) => {
    try {
      if (typeof window !== "undefined" && window.localStorage && typeof window.localStorage.removeItem === "function") {
        window.localStorage.removeItem(name);
        return;
      }
    } catch {
      // fallback to memory
    }
    memoryMap.delete(name);
  },
};

import type {
  OverviewData,
  OverviewStats,
  Run,
  RunFamilyDetail,
  RunMode,
  SandboxMode,
  SseDeltaEvent,
} from "../types";

export type ViewMode = "workspace" | "topology" | "board";
export type InspectorTab = "progress" | "autopilot" | "board" | "state";
export type ThemeMode = "dark" | "light";

const VALID_SWARM_WORKERS = new Set([0, 2, 3, 4, 6]);

// 0 means the Swarm Gateway entry agent picks worker count automatically; old persisted 2/3/4/6 stay manual.
export function normalizeSwarmWorkers(value: unknown): number {
  const n = typeof value === "number" ? value : Number(value);
  return VALID_SWARM_WORKERS.has(n) ? n : 0;
}

const emptyOverview: OverviewData = {
  approval_mode: "auto",
  stats: {
    projects: 0,
    pending_runs: 0,
    running_runs: 0,
    idle_runs: 0,
    waiting_runs: 0,
    done_runs: 0,
    failed_runs: 0,
    pending_approvals: 0,
    total_posts: 0,
    open_tasks: 0,
    enabled_schedules: 0,
    archived_runs: 0,
    total_spend_usd: 0,
  },
  projects: [],
  runs: [],
  archived_runs: [],
  approvals: [],
  posts: [],
  schedules: [],
  tasks: [],
};

function recomputeRunStats(
  prev: OverviewStats,
  runs: Run[],
): OverviewStats {
  let pending = 0;
  let running = 0;
  let idle = 0;
  let waiting = 0;
  let done = 0;
  let failed = 0;
  for (const r of runs) {
    switch (r.status) {
      case "pending":
        pending++;
        break;
      case "claimed":
      case "running":
      case "verifying":
        running++;
        break;
      case "idle":
        idle++;
        break;
      case "waiting_approval":
        waiting++;
        break;
      case "done":
        done++;
        break;
      case "failed":
        failed++;
        break;
    }
  }
  return {
    ...prev,
    pending_runs: pending,
    running_runs: running,
    idle_runs: idle,
    waiting_runs: waiting,
    done_runs: done,
    failed_runs: failed,
  };
}

interface EnsembleState {
  // Live server data (not persisted to localStorage)
  overview: OverviewData;
  fullRunsById: Record<string, Run>;
  runFamilyById: Record<string, RunFamilyDetail>;
  liveHeadlines: Record<string, string>;
  sseConnected: boolean;
  setOverview: (data: OverviewData) => void;
  applySseEvent: (ev: SseDeltaEvent) => boolean;
  cacheFullRun: (run: Run) => void;
  cacheRunFamily: (runId: string, detail: RunFamilyDetail) => void;
  setSseConnected: (connected: boolean) => void;

  // Navigation & UI Preferences (persisted)
  theme: ThemeMode;
  viewMode: ViewMode;
  inspectorOpen: boolean;
  rightTab: InspectorTab;
  selectedRunId: string | null;
  selectedProjId: string | null;
  composerMode: "lead" | "goal" | "steer";
  notifyEnabled: boolean;
  topologyHideCompleted: boolean;

  // Drag & Drop workspace organization (persisted)
  pinnedProjectIds: string[];
  projectOrder: string[];
  collapsedProjects: Record<string, boolean>;
  hideSubagents: boolean;
  expandedRunTeams: Record<string, boolean>;

  // Filters & Composer options
  searchQuery: string;
  boardFilter: string;
  runMode: RunMode;
  swarmWorkers: number;
  agentCli: string;
  model: string;
  composerModelVersion: number;
  sandboxMode: SandboxMode;
  verifyOpen: boolean;
  verifyCmd: string;

  // Actions
  setTheme: (theme: ThemeMode) => void;
  toggleTheme: () => void;
  setViewMode: (mode: ViewMode) => void;
  setInspectorOpen: (open: boolean) => void;
  setRightTab: (tab: InspectorTab) => void;
  selectRun: (runId: string | null) => void;
  selectProject: (projId: string) => void;
  startNewGoal: (projId?: string) => void;
  setComposerMode: (mode: "lead" | "goal" | "steer") => void;
  setNotifyEnabled: (on: boolean) => void;
  setTopologyHideCompleted: (hide: boolean) => void;
  togglePinProject: (projId: string) => void;
  setProjectOrder: (orderedIds: string[]) => void;
  toggleCollapseProject: (projId: string) => void;
  toggleHideSubagents: () => void;
  setRunTeamExpanded: (rootRunId: string, expanded: boolean) => void;
  setSearchQuery: (q: string) => void;
  setBoardFilter: (q: string) => void;
  setRunMode: (m: RunMode) => void;
  setSwarmWorkers: (n: number) => void;
  setAgentCli: (a: string) => void;
  setModel: (m: string) => void;
  setSandboxMode: (s: SandboxMode) => void;
  setVerifyOpen: (open: boolean) => void;
  setVerifyCmd: (cmd: string) => void;
}

export const useEnsembleStore = create<EnsembleState>()(
  persist(
    (set, get) => ({
      overview: emptyOverview,
      fullRunsById: {},
      runFamilyById: {},
      liveHeadlines: {},
      sseConnected: false,
      setOverview: (data) => {
        const cur = get();
        const runs = Array.isArray(data?.runs) ? data.runs : [];
        const projs = Array.isArray(data?.projects) ? data.projects : [];
        const archivedRuns = Array.isArray(data?.archived_runs)
          ? data.archived_runs
          : [];
        const archivedRootIds = new Set(archivedRuns.map((r) => r.id));
        const nextFamily: Record<string, RunFamilyDetail> = {};
        for (const [id, fam] of Object.entries(cur.runFamilyById || {})) {
          if (archivedRootIds.has(id)) nextFamily[id] = fam;
        }
        const baseStats = data?.stats || emptyOverview.stats;
        const normalized: OverviewData = {
          approval_mode: data?.approval_mode === "manual" ? "manual" : "auto",
          stats: {
            ...baseStats,
            archived_runs: baseStats.archived_runs ?? archivedRuns.length,
          },
          projects: projs,
          runs,
          archived_runs: archivedRuns,
          approvals: Array.isArray(data?.approvals) ? data.approvals : [],
          posts: Array.isArray(data?.posts) ? data.posts : [],
          schedules: Array.isArray(data?.schedules) ? data.schedules : [],
          tasks: Array.isArray(data?.tasks) ? data.tasks : [],
          live_headlines: data?.live_headlines || {},
        };
        let nextRunId = cur.selectedRunId;
        let nextProjId = cur.selectedProjId;
        let nextComposer = cur.composerMode;

        if (
          nextRunId &&
          !runs.some((r) => r.id === nextRunId) &&
          !archivedRuns.some((r) => r.id === nextRunId)
        ) {
          nextRunId = null;
        }
        if (!nextProjId || !projs.some((p) => p.id === nextProjId)) {
          const defP =
            projs.find((p) => p.name === "ai-home") ||
            projs.find((p) => p.name === "agent-ensemble") ||
            projs[0];
          nextProjId = defP ? defP.id : null;
        }
        if (!nextRunId && runs.length > 0 && cur.overview.runs.length === 0) {
          const roots = runs.filter((r) => !r.parent_run_id);
          const pick =
            roots.find((r) => r.status === "waiting_approval") ||
            roots.find((r) => r.status === "running") ||
            roots.find((r) => r.mode === "chief") ||
            roots.find((r) => r.status === "idle") ||
            roots[0] ||
            runs[0];
          if (pick) {
            nextRunId = pick.id;
            nextProjId = pick.project_id;
            nextComposer = "lead";
          }
        }
        set({
          overview: normalized,
          runFamilyById: nextFamily,
          liveHeadlines: {
            ...cur.liveHeadlines,
            ...(data?.live_headlines || {}),
          },
          selectedRunId: nextRunId,
          selectedProjId: nextProjId,
          composerMode: nextRunId ? nextComposer : "goal",
        });
      },
      cacheFullRun: (run) =>
        set((s) => ({
          fullRunsById: { ...s.fullRunsById, [run.id]: run },
        })),
      cacheRunFamily: (runId, detail) => {
        const run = detail?.run;
        if (!run) return;
        const familyRuns = Array.isArray(detail.family_runs) && detail.family_runs.length > 0
          ? detail.family_runs
          : [run];
        const normalized: RunFamilyDetail = {
          run,
          family_runs: familyRuns.some((r) => r.id === run.id)
            ? familyRuns
            : [run, ...familyRuns],
          tasks: Array.isArray(detail.tasks) ? detail.tasks : [],
          posts: Array.isArray(detail.posts) ? detail.posts : [],
        };
        set((s) => ({
          runFamilyById: { ...s.runFamilyById, [runId]: normalized },
          fullRunsById: {
            ...s.fullRunsById,
            ...Object.fromEntries(normalized.family_runs.map((r) => [r.id, r])),
          },
        }));
      },
      applySseEvent: (ev) => {
        if (!ev || typeof ev !== "object") return false;
        const cur = get();

        if (ev.type === "run.live" && ev.ref_id) {
          if (ev.headline) {
            set({
              liveHeadlines: { ...cur.liveHeadlines, [ev.ref_id]: ev.headline },
            });
          }
          return true;
        }

        if (ev.run) {
          const incoming = ev.run;
          const prevArchived = Array.isArray(cur.overview.archived_runs)
            ? cur.overview.archived_runs
            : [];
          if (incoming.archived_at) {
            const removeIds = new Set<string>([incoming.id]);
            let grew = true;
            while (grew) {
              grew = false;
              for (const r of cur.overview.runs) {
                if (
                  r.parent_run_id &&
                  removeIds.has(r.parent_run_id) &&
                  !removeIds.has(r.id)
                ) {
                  removeIds.add(r.id);
                  grew = true;
                }
              }
            }
            const nextRuns = cur.overview.runs.filter(
              (r) => !removeIds.has(r.id),
            );
            let nextArchived = prevArchived;
            if (!incoming.parent_run_id && incoming.depth === 0) {
              const idxA = prevArchived.findIndex((r) => r.id === incoming.id);
              nextArchived =
                idxA >= 0
                  ? prevArchived.map((r, i) => (i === idxA ? incoming : r))
                  : [incoming, ...prevArchived];
            }
            const nextFull = { ...cur.fullRunsById };
            delete nextFull[incoming.id];
            const nextHeadlines = { ...cur.liveHeadlines };
            delete nextHeadlines[incoming.id];
            const nextStats = recomputeRunStats(
              cur.overview.stats,
              nextRuns,
            );
            nextStats.archived_runs = Math.max(
              0,
              (cur.overview.stats.archived_runs ?? prevArchived.length) +
                (nextArchived.length > prevArchived.length ? 1 : 0),
            );
            set({
              overview: {
                ...cur.overview,
                runs: nextRuns,
                archived_runs: nextArchived,
                stats: nextStats,
              },
              fullRunsById: nextFull,
              liveHeadlines: nextHeadlines,
            });
            return true;
          }

          const wasArchived = prevArchived.some((r) => r.id === incoming.id);
          const nextArchived = wasArchived
            ? prevArchived.filter((r) => r.id !== incoming.id)
            : prevArchived;
          const nextFamilyById = wasArchived
            ? (() => {
                const copy = { ...cur.runFamilyById };
                delete copy[incoming.id];
                return copy;
              })()
            : cur.runFamilyById;
          const idx = cur.overview.runs.findIndex((r) => r.id === incoming.id);
          const nextRuns =
            idx >= 0
              ? cur.overview.runs.map((r, i) => (i === idx ? incoming : r))
              : [incoming, ...cur.overview.runs].slice(0, 140);
          const nextFull = { ...cur.fullRunsById };
          if (
            nextFull[incoming.id] &&
            nextFull[incoming.id].updated_at !== incoming.updated_at
          ) {
            delete nextFull[incoming.id];
          }
          const nextHeadlines = { ...cur.liveHeadlines };
          if (
            incoming.status === "done" ||
            incoming.status === "failed" ||
            incoming.status === "cancelled" ||
            incoming.status === "idle"
          ) {
            delete nextHeadlines[incoming.id];
          }
          const nextStats = recomputeRunStats(cur.overview.stats, nextRuns);
          if (wasArchived) {
            nextStats.archived_runs = Math.max(
              0,
              (cur.overview.stats.archived_runs ?? prevArchived.length) - 1,
            );
          }
          set({
            overview: {
              ...cur.overview,
              runs: nextRuns,
              archived_runs: nextArchived,
              stats: nextStats,
            },
            runFamilyById: nextFamilyById,
            fullRunsById: nextFull,
            liveHeadlines: nextHeadlines,
          });
          return true;
        }

        if (ev.post) {
          const incoming = ev.post;
          if (cur.overview.posts.some((p) => p.seq === incoming.seq)) {
            return true;
          }
          const nextPosts = [incoming, ...cur.overview.posts].slice(0, 180);
          set({
            overview: {
              ...cur.overview,
              posts: nextPosts,
              stats: {
                ...cur.overview.stats,
                total_posts: cur.overview.stats.total_posts + 1,
              },
            },
          });
          return true;
        }

        if (ev.task) {
          const incoming = ev.task;
          const idx = cur.overview.tasks.findIndex((t) => t.id === incoming.id);
          const nextTasks =
            idx >= 0
              ? cur.overview.tasks.map((t, i) => (i === idx ? incoming : t))
              : [incoming, ...cur.overview.tasks];
          const openTasks = nextTasks.filter(
            (t) => t.status === "open" || t.status === "in_progress",
          ).length;
          set({
            overview: {
              ...cur.overview,
              tasks: nextTasks,
              stats: { ...cur.overview.stats, open_tasks: openTasks },
            },
          });
          return true;
        }

        if (ev.approval) {
          const incoming = ev.approval;
          const idx = cur.overview.approvals.findIndex(
            (a) => a.id === incoming.id,
          );
          const nextApprovals =
            idx >= 0
              ? cur.overview.approvals.map((a, i) => (i === idx ? incoming : a))
              : [incoming, ...cur.overview.approvals];
          const pendingCnt = nextApprovals.filter(
            (a) => a.status === "pending",
          ).length;
          set({
            overview: {
              ...cur.overview,
              approvals: nextApprovals,
              stats: { ...cur.overview.stats, pending_approvals: pendingCnt },
            },
          });
          return true;
        }

        if (ev.project) {
          const incoming = ev.project;
          const idx = cur.overview.projects.findIndex(
            (p) => p.id === incoming.id,
          );
          const nextProjects =
            idx >= 0
              ? cur.overview.projects.map((p, i) => (i === idx ? incoming : p))
              : [...cur.overview.projects, incoming];
          set({
            overview: {
              ...cur.overview,
              projects: nextProjects,
              stats: { ...cur.overview.stats, projects: nextProjects.length },
            },
          });
          return true;
        }

        return false;
      },
      setSseConnected: (sseConnected) => set({ sseConnected }),

      theme: "dark",
      viewMode: "workspace",
      inspectorOpen: true,
      rightTab: "progress",
      selectedRunId: null,
      selectedProjId: null,
      composerMode: "goal",
      notifyEnabled: false,
      topologyHideCompleted: true,

      pinnedProjectIds: [],
      projectOrder: [],
      collapsedProjects: {},
      hideSubagents: false,
      expandedRunTeams: {},

      searchQuery: "",
      boardFilter: "",
      runMode: "team",
      swarmWorkers: 0,
      agentCli: "",
      model: "",
      composerModelVersion: 2,
      sandboxMode: "",
      verifyOpen: false,
      verifyCmd: "",

      setTheme: (theme) => set({ theme }),
      toggleTheme: () =>
        set((s) => ({ theme: s.theme === "dark" ? "light" : "dark" })),
      setViewMode: (viewMode) => set({ viewMode }),
      setInspectorOpen: (inspectorOpen) => set({ inspectorOpen }),
      setRightTab: (rightTab) => set({ rightTab, inspectorOpen: true }),
      selectRun: (runId) => {
        if (!runId) {
          set({ selectedRunId: null, composerMode: "goal" });
          return;
        }
        const curView = get().viewMode;
        const cur = get();
        const run =
          cur.overview.runs.find((r) => r.id === runId) ||
          (cur.overview.archived_runs || []).find((r) => r.id === runId);
        // Channel isolation: selecting any run (root OR child teammate) anchors the composer on
        // THAT session's Root Lead so inspecting a sub-worker never accidentally messages it unless
        // the user explicitly clicks "插话干预此成员".
        set({
          selectedRunId: runId,
          selectedProjId: run ? run.project_id : get().selectedProjId,
          composerMode: "lead",
          viewMode: curView === "topology" ? "topology" : "workspace",
        });
      },
      selectProject: (projId) =>
        set({
          selectedProjId: projId,
          selectedRunId: null,
          composerMode: "goal",
        }),
      startNewGoal: (projId) =>
        set((s) => ({
          selectedRunId: null,
          selectedProjId: projId || s.selectedProjId,
          composerMode: "goal",
          viewMode: "workspace",
        })),
      setComposerMode: (composerMode) => set({ composerMode }),
      setNotifyEnabled: (notifyEnabled) => set({ notifyEnabled }),
      setTopologyHideCompleted: (topologyHideCompleted) =>
        set({ topologyHideCompleted }),
      togglePinProject: (projId) =>
        set((s) => {
          const exists = s.pinnedProjectIds.includes(projId);
          return {
            pinnedProjectIds: exists
              ? s.pinnedProjectIds.filter((id) => id !== projId)
              : [...s.pinnedProjectIds, projId],
          };
        }),
      setProjectOrder: (projectOrder) => set({ projectOrder }),
      toggleCollapseProject: (projId) =>
        set((s) => ({
          collapsedProjects: {
            ...s.collapsedProjects,
            [projId]: !s.collapsedProjects[projId],
          },
        })),
      toggleHideSubagents: () =>
        set((s) => ({ hideSubagents: !s.hideSubagents })),
      setRunTeamExpanded: (rootRunId, expanded) =>
        set((s) => ({
          expandedRunTeams: {
            ...s.expandedRunTeams,
            [rootRunId]: expanded,
          },
        })),
      setSearchQuery: (searchQuery) => set({ searchQuery }),
      setBoardFilter: (boardFilter) => set({ boardFilter }),
      setRunMode: (runMode) => set({ runMode }),
      setSwarmWorkers: (swarmWorkers) =>
        set({ swarmWorkers: normalizeSwarmWorkers(swarmWorkers) }),
      setAgentCli: (agentCli) => set({ agentCli }),
      setModel: (model) => set({ model }),
      setSandboxMode: (sandboxMode) => set({ sandboxMode }),
      setVerifyOpen: (verifyOpen) => set({ verifyOpen }),
      setVerifyCmd: (verifyCmd) => set({ verifyCmd }),
    }),
    {
      name: "agent-ensemble-ui-v1",
      storage: createJSONStorage(() => safeStorage),
      merge: (persisted, current) => {
        const saved = (persisted && typeof persisted === "object"
          ? persisted
          : {}) as Partial<EnsembleState>;
        const merged = {
          ...current,
          ...saved,
        };
        merged.swarmWorkers = normalizeSwarmWorkers(merged.swarmWorkers);
        const savedVersion =
          typeof saved.composerModelVersion === "number"
            ? saved.composerModelVersion
            : 1;
        if (savedVersion < 2) {
          if (saved.model === "group/deepseek1214") {
            merged.model = "";
          }
          merged.composerModelVersion = 2;
        }
        return merged;
      },
      partialize: (s) => ({
        theme: s.theme,
        viewMode: s.viewMode,
        inspectorOpen: s.inspectorOpen,
        rightTab: s.rightTab,
        notifyEnabled: s.notifyEnabled,
        topologyHideCompleted: s.topologyHideCompleted,
        pinnedProjectIds: s.pinnedProjectIds,
        projectOrder: s.projectOrder,
        collapsedProjects: s.collapsedProjects,
        hideSubagents: s.hideSubagents,
        expandedRunTeams: s.expandedRunTeams,
        runMode: s.runMode,
        swarmWorkers: s.swarmWorkers,
        agentCli: s.agentCli,
        model: s.model,
        composerModelVersion: s.composerModelVersion,
      }),
    },
  ),
);

export function useSelectedRunFamily(): RunFamilyDetail | null {
  const overview = useEnsembleStore((s) => s.overview);
  const selectedRunId = useEnsembleStore((s) => s.selectedRunId);
  const runFamilyById = useEnsembleStore((s) => s.runFamilyById);

  return useMemo(() => {
    if (!selectedRunId) return null;
    const archived = overview.archived_runs || [];
    if (archived.some((r) => r.id === selectedRunId)) {
      return runFamilyById[selectedRunId] || null;
    }
    for (const root of archived) {
      const fam = runFamilyById[root.id];
      if (fam?.family_runs?.some((r) => r.id === selectedRunId)) return fam;
    }
    return null;
  }, [overview.archived_runs, runFamilyById, selectedRunId]);
}
