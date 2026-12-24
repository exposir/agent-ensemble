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
  RunMode,
  SandboxMode,
} from "../types";

export type ViewMode = "workspace" | "topology" | "board";
export type InspectorTab = "progress" | "board" | "state";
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
    total_spend_usd: 0,
  },
  projects: [],
  runs: [],
  approvals: [],
  posts: [],
  schedules: [],
  tasks: [],
};

interface EnsembleState {
  // Live server data (not persisted to localStorage)
  overview: OverviewData;
  sseConnected: boolean;
  setOverview: (data: OverviewData) => void;
  setSseConnected: (connected: boolean) => void;

  // Navigation & UI Preferences (persisted)
  theme: ThemeMode;
  viewMode: ViewMode;
  inspectorOpen: boolean;
  rightTab: InspectorTab;
  selectedRunId: string | null;
  selectedProjId: string | null;
  composerMode: "goal" | "steer";
  notifyEnabled: boolean;

  // Drag & Drop workspace organization (persisted)
  pinnedProjectIds: string[];
  projectOrder: string[];
  collapsedProjects: Record<string, boolean>;

  // Filters & Composer options
  searchQuery: string;
  boardFilter: string;
  runMode: RunMode;
  agentCli: string;
  model: string;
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
  setComposerMode: (mode: "goal" | "steer") => void;
  setNotifyEnabled: (on: boolean) => void;
  togglePinProject: (projId: string) => void;
  setProjectOrder: (orderedIds: string[]) => void;
  toggleCollapseProject: (projId: string) => void;
  setSearchQuery: (q: string) => void;
  setBoardFilter: (q: string) => void;
  setRunMode: (m: RunMode) => void;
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
      sseConnected: false,
      setOverview: (data) => {
        const cur = get();
        const runs = Array.isArray(data?.runs) ? data.runs : [];
        const projs = Array.isArray(data?.projects) ? data.projects : [];
        const normalized: OverviewData = {
          approval_mode: data?.approval_mode === "manual" ? "manual" : "auto",
          stats: data?.stats || emptyOverview.stats,
          projects: projs,
          runs,
          approvals: Array.isArray(data?.approvals) ? data.approvals : [],
          posts: Array.isArray(data?.posts) ? data.posts : [],
          schedules: Array.isArray(data?.schedules) ? data.schedules : [],
          tasks: Array.isArray(data?.tasks) ? data.tasks : [],
        };
        let nextRunId = cur.selectedRunId;
        let nextProjId = cur.selectedProjId;
        let nextComposer = cur.composerMode;

        if (nextRunId && !runs.some((r) => r.id === nextRunId)) {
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
            roots.find((r) => r.status === "idle") ||
            roots[0] ||
            runs[0];
          if (pick) {
            nextRunId = pick.id;
            nextProjId = pick.project_id;
            nextComposer = "steer";
          }
        }
        set({
          overview: normalized,
          selectedRunId: nextRunId,
          selectedProjId: nextProjId,
          composerMode: nextRunId ? nextComposer : "goal",
        });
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

      pinnedProjectIds: [],
      projectOrder: [],
      collapsedProjects: {},

      searchQuery: "",
      boardFilter: "",
      runMode: "team",
      agentCli: "",
      model: "group/deepseek1214",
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
        const run = get().overview.runs.find((r) => r.id === runId);
        set({
          selectedRunId: runId,
          selectedProjId: run ? run.project_id : get().selectedProjId,
          composerMode: "steer",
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
      setSearchQuery: (searchQuery) => set({ searchQuery }),
      setBoardFilter: (boardFilter) => set({ boardFilter }),
      setRunMode: (runMode) => set({ runMode }),
      setAgentCli: (agentCli) => set({ agentCli }),
      setModel: (model) => set({ model }),
      setSandboxMode: (sandboxMode) => set({ sandboxMode }),
      setVerifyOpen: (verifyOpen) => set({ verifyOpen }),
      setVerifyCmd: (verifyCmd) => set({ verifyCmd }),
    }),
    {
      name: "agent-ensemble-ui-v1",
      storage: createJSONStorage(() => safeStorage),
      partialize: (s) => ({
        theme: s.theme,
        viewMode: s.viewMode,
        inspectorOpen: s.inspectorOpen,
        rightTab: s.rightTab,
        notifyEnabled: s.notifyEnabled,
        pinnedProjectIds: s.pinnedProjectIds,
        projectOrder: s.projectOrder,
        collapsedProjects: s.collapsedProjects,
        runMode: s.runMode,
        model: s.model,
      }),
    },
  ),
);
