// [INPUT]: 依赖 zustand、zustand/middleware（persist）、react useMemo、../lib/api（SteerDeliver 类型）、../lib/utils（resolveRootRun）、../types 领域实体与 SseEvent 类型及 ./prefs-normalize 归一化纯函数
// [OUTPUT]: 导出 useEnsembleStore 全局响应式状态容器（含 overview、fullRunsById、runFamilyById、liveHeadlines、拓扑/黑板/归档/选型持久化偏好、按会话分桶的内存草稿、O(1) applySseEvent 增量合并器）、useSelectedRunFamily 及偏好归一化函数重导出
// [POS]: web/src/store 的核心数据与 UI 状态中心，承接首屏 Slim 概览、SSE 增量实体流、持久化 UI 偏好、会话草稿保活与归档家族按需加载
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

import type { SteerDeliver } from "../lib/api";
import { resolveRootRun } from "../lib/utils";
import type {
  OverviewData,
  OverviewStats,
  Run,
  RunFamilyDetail,
  RunMode,
  SandboxMode,
  SseDeltaEvent,
} from "../types";
import {
  DEFAULT_TOPOLOGY_PREFS,
  mergeBoundedRecord,
  normalizeArchivedOpen,
  normalizeBoardScope,
  normalizeNullableId,
  normalizeSandboxMode,
  normalizeSwarmDeliver,
  normalizeSwarmWakeWorkers,
  normalizeSwarmWorkers,
  normalizeTopologyPrefs,
  upsertBoundedRecord,
  upsertComposerDraft,
  type BoardScope,
  type TopologyPrefs,
} from "./prefs-normalize";

export {
  DEFAULT_TOPOLOGY_PREFS,
  normalizeArchivedOpen,
  normalizeBoardScope,
  normalizeSandboxMode,
  normalizeSwarmDeliver,
  normalizeSwarmWakeWorkers,
  normalizeSwarmWorkers,
  normalizeTopologyPrefs,
  type BoardScope,
  type TopologyPrefs,
};

export type ViewMode = "workspace" | "topology" | "board";
export type InspectorTab = "progress" | "autopilot" | "board" | "state";
export type ThemeMode = "dark" | "light";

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
  topologyPrefs: TopologyPrefs;
  boardScope: BoardScope;
  archivedOpen: boolean;

  // Session-bucketed composer drafts (memory-only, FIFO bounded)
  composerDrafts: Record<string, string>;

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
  swarmDeliver: SteerDeliver;
  swarmWakeWorkers: number;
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
  setTopologyPrefs: (patch: Partial<TopologyPrefs>) => void;
  setBoardScope: (scope: BoardScope) => void;
  setArchivedOpen: (open: boolean) => void;
  setComposerDraft: (key: string, value: string) => void;
  clearComposerDraft: (key: string) => void;
  togglePinProject: (projId: string) => void;
  setProjectOrder: (orderedIds: string[]) => void;
  toggleCollapseProject: (projId: string) => void;
  toggleHideSubagents: () => void;
  setRunTeamExpanded: (rootRunId: string, expanded: boolean) => void;
  setSearchQuery: (q: string) => void;
  setBoardFilter: (q: string) => void;
  setRunMode: (m: RunMode) => void;
  setSwarmWorkers: (n: number) => void;
  setSwarmDeliver: (deliver: SteerDeliver) => void;
  setSwarmWakeWorkers: (n: number) => void;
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
          liveHeadlines: mergeBoundedRecord(
            cur.liveHeadlines,
            data?.live_headlines || {},
          ),
          selectedRunId: nextRunId,
          selectedProjId: nextProjId,
          composerMode: nextRunId ? nextComposer : "goal",
        });
      },
      cacheFullRun: (run) =>
        set((s) => ({
          fullRunsById: upsertBoundedRecord(s.fullRunsById, run.id, run),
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
          fullRunsById: mergeBoundedRecord(
            s.fullRunsById,
            normalized.family_runs.map((r) => [r.id, r] as const),
          ),
        }));
      },
      applySseEvent: (ev) => {
        if (!ev || typeof ev !== "object") return false;
        const cur = get();

        if (ev.type === "run.live" && ev.ref_id) {
          if (ev.headline) {
            set({
              liveHeadlines: upsertBoundedRecord(
                cur.liveHeadlines,
                ev.ref_id,
                ev.headline,
              ),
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
      topologyPrefs: { ...DEFAULT_TOPOLOGY_PREFS },
      boardScope: "session",
      archivedOpen: false,
      composerDrafts: {},

      pinnedProjectIds: [],
      projectOrder: [],
      collapsedProjects: {},
      hideSubagents: false,
      expandedRunTeams: {},

      searchQuery: "",
      boardFilter: "",
      runMode: "team",
      swarmWorkers: 0,
      swarmDeliver: "gateway",
      swarmWakeWorkers: 0,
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
        const cur = get();
        const allRuns = [...cur.overview.runs, ...(cur.overview.archived_runs || [])];
        const run = allRuns.find((r) => r.id === runId) || null;
        const root = resolveRootRun(allRuns, run);
        // Channel isolation: selecting any run (root OR child teammate) anchors the composer on
        // THAT session's Root Lead and keeps selectedProjId on the family's root workspace.
        set({
          selectedRunId: runId,
          selectedProjId: root?.project_id || run?.project_id || cur.selectedProjId,
          composerMode: "lead",
          viewMode: cur.viewMode === "topology" ? "topology" : "workspace",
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
      setTopologyPrefs: (patch) =>
        set((s) => ({
          topologyPrefs: normalizeTopologyPrefs({
            ...s.topologyPrefs,
            ...patch,
          }),
        })),
      setBoardScope: (boardScope) =>
        set({ boardScope: normalizeBoardScope(boardScope) }),
      setArchivedOpen: (archivedOpen) =>
        set({ archivedOpen: normalizeArchivedOpen(archivedOpen) }),
      setComposerDraft: (key, value) =>
        set((s) => {
          const next = upsertComposerDraft(s.composerDrafts, key, value);
          return next === s.composerDrafts ? s : { composerDrafts: next };
        }),
      clearComposerDraft: (key) =>
        set((s) => {
          const next = upsertComposerDraft(s.composerDrafts, key, "");
          return next === s.composerDrafts ? s : { composerDrafts: next };
        }),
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
      setSwarmDeliver: (swarmDeliver) =>
        set({ swarmDeliver: normalizeSwarmDeliver(swarmDeliver) }),
      setSwarmWakeWorkers: (swarmWakeWorkers) =>
        set({ swarmWakeWorkers: normalizeSwarmWakeWorkers(swarmWakeWorkers) }),
      setAgentCli: (agentCli) => set({ agentCli }),
      setModel: (model) => set({ model }),
      setSandboxMode: (sandboxMode) =>
        set({ sandboxMode: normalizeSandboxMode(sandboxMode) }),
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
        merged.swarmDeliver = normalizeSwarmDeliver(merged.swarmDeliver);
        merged.swarmWakeWorkers = normalizeSwarmWakeWorkers(
          merged.swarmWakeWorkers,
        );
        merged.sandboxMode = normalizeSandboxMode(merged.sandboxMode);
        merged.topologyPrefs = normalizeTopologyPrefs(merged.topologyPrefs);
        merged.boardScope = normalizeBoardScope(merged.boardScope);
        merged.archivedOpen = normalizeArchivedOpen(merged.archivedOpen);
        merged.selectedProjId = normalizeNullableId(merged.selectedProjId);
        merged.selectedRunId = normalizeNullableId(merged.selectedRunId);
        if (merged.selectedRunId && merged.composerMode === "goal") {
          merged.composerMode = "lead";
        }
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
        selectedProjId: s.selectedProjId,
        selectedRunId: s.selectedRunId,
        notifyEnabled: s.notifyEnabled,
        topologyHideCompleted: s.topologyHideCompleted,
        topologyPrefs: s.topologyPrefs,
        boardScope: s.boardScope,
        archivedOpen: s.archivedOpen,
        pinnedProjectIds: s.pinnedProjectIds,
        projectOrder: s.projectOrder,
        collapsedProjects: s.collapsedProjects,
        hideSubagents: s.hideSubagents,
        expandedRunTeams: s.expandedRunTeams,
        runMode: s.runMode,
        swarmWorkers: s.swarmWorkers,
        swarmDeliver: s.swarmDeliver,
        swarmWakeWorkers: s.swarmWakeWorkers,
        agentCli: s.agentCli,
        model: s.model,
        composerModelVersion: s.composerModelVersion,
        sandboxMode: s.sandboxMode,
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
