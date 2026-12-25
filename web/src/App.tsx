// [INPUT]: 依赖 react、react-resizable-panels、./lib/api、./store/use-ensemble-store 及 TopBar/LeftSidebar/CenterWorkspace/TopologyCanvasView/KanbanBoardView 等视图
// [OUTPUT]: 导出 App 根级桌面控制平面组件（含 SSE 断线重连/溢出重同步/休眠唤醒补拉与归档家族按需加载）
// [POS]: web/src 的应用外壳与 SSE 增量事件总线入口，统筹三栏可调布局、全局快捷键与多模态视图切换
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useCallback, useEffect, useRef, useState } from "react";
import {
  Panel,
  PanelGroup,
  PanelResizeHandle,
} from "react-resizable-panels";

import { api } from "./lib/api";
import { CenterWorkspace } from "./components/CenterWorkspace";
import { CommandPalette } from "./components/CommandPalette";
import { KanbanBoardView } from "./components/KanbanBoardView";
import { LeftSidebar } from "./components/LeftSidebar";
import { RightInspector } from "./components/RightInspector";
import { ShortcutsDialog } from "./components/ShortcutsDialog";
import { ToastViewport } from "./components/ToastViewport";
import { TopBar } from "./components/TopBar";
import { TopologyCanvasView } from "./components/TopologyCanvasView";
import { useEnsembleStore } from "./store/use-ensemble-store";

declare global {
  interface Window {
    __ENSEMBLE_MACOS__?: boolean;
  }
}

export function App() {
  const theme = useEnsembleStore((s) => s.theme);
  const toggleTheme = useEnsembleStore((s) => s.toggleTheme);
  const viewMode = useEnsembleStore((s) => s.viewMode);
  const setViewMode = useEnsembleStore((s) => s.setViewMode);
  const inspectorOpen = useEnsembleStore((s) => s.inspectorOpen);
  const setInspectorOpen = useEnsembleStore((s) => s.setInspectorOpen);
  const notifyEnabled = useEnsembleStore((s) => s.notifyEnabled);
  const overview = useEnsembleStore((s) => s.overview);
  const setOverview = useEnsembleStore((s) => s.setOverview);
  const applySseEvent = useEnsembleStore((s) => s.applySseEvent);
  const setSseConnected = useEnsembleStore((s) => s.setSseConnected);
  const startNewGoal = useEnsembleStore((s) => s.startNewGoal);
  const selectedRunId = useEnsembleStore((s) => s.selectedRunId);
  const archivedRuns = useEnsembleStore((s) => s.overview.archived_runs);

  const [paletteOpen, setPaletteOpen] = useState(false);
  const [shortcutsOpen, setShortcutsOpen] = useState(false);

  const refreshTimerRef = useRef<number | null>(null);
  const familyRequestedRef = useRef<Set<string>>(new Set());
  const notifyRef = useRef(notifyEnabled);
  notifyRef.current = notifyEnabled;

  // Apply Nova theme & macOS native titlebar inset attribute
  useEffect(() => {
    document.documentElement.dataset.theme = theme;
  }, [theme]);

  useEffect(() => {
    const isMacWrapper =
      Boolean(window.__ENSEMBLE_MACOS__) ||
      navigator.userAgent.includes("AgentEnsembleMac");
    if (isMacWrapper) {
      document.documentElement.dataset.macos = "true";
    }
  }, []);

  // Update window title with live queue counts
  useEffect(() => {
    const st = overview.stats;
    if (st.pending_approvals > 0) {
      document.title = `(${st.pending_approvals} 待批) Agent Ensemble`;
    } else if (st.running_runs > 0) {
      document.title = `(${st.running_runs} 运行中) Agent Ensemble`;
    } else {
      document.title = "Agent Ensemble";
    }
  }, [overview.stats]);

  const refreshOverview = useCallback(async () => {
    try {
      const data = await api.getOverview();
      setOverview(data);
    } catch {
      // keep last known overview
    }
  }, [setOverview]);

  const scheduleRefresh = useCallback(() => {
    if (refreshTimerRef.current !== null) return;
    refreshTimerRef.current = window.setTimeout(() => {
      refreshTimerRef.current = null;
      void refreshOverview();
    }, 120);
  }, [refreshOverview]);

  // Lazily hydrate the complete archived root family for read-only inspection
  useEffect(() => {
    if (!selectedRunId) return;
    const isArchivedRoot = (archivedRuns || []).some(
      (r) => r.id === selectedRunId,
    );
    if (!isArchivedRoot) return;
    const st = useEnsembleStore.getState();
    if (
      st.runFamilyById[selectedRunId] ||
      familyRequestedRef.current.has(selectedRunId)
    ) {
      return;
    }
    familyRequestedRef.current.add(selectedRunId);
    let cancelled = false;
    api
      .fetchRunFamily(selectedRunId)
      .then((detail) => {
        familyRequestedRef.current.delete(selectedRunId);
        if (cancelled || !detail?.run) {
          return;
        }
        useEnsembleStore
          .getState()
          .cacheRunFamily(selectedRunId, detail);
      })
      .catch(() => {
        familyRequestedRef.current.delete(selectedRunId);
      });
    return () => {
      cancelled = true;
      familyRequestedRef.current.delete(selectedRunId);
    };
  }, [archivedRuns, selectedRunId]);

  // Wake from sleep / hidden tab: re-fetch full overview snapshot so stale frames heal
  useEffect(() => {
    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") {
        void refreshOverview();
      }
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () =>
      document.removeEventListener("visibilitychange", onVisibilityChange);
  }, [refreshOverview]);

  // Initial load + real-time SSE stream
  useEffect(() => {
    void refreshOverview();
    if (typeof EventSource === "undefined") return;

    const es = new EventSource("/api/events");
    let sawDisconnect = false;
    let connectedCount = 0;
    es.addEventListener("connected", () => {
      setSseConnected(true);
      connectedCount += 1;
      // First healthy connect rides on the initial overview fetch; any reconnect
      // after an error or daemon restart must pull a fresh full snapshot.
      if (connectedCount === 1 && !sawDisconnect) return;
      void refreshOverview();
    });
    es.addEventListener("resync", () => {
      setSseConnected(true);
      void refreshOverview();
    });
    es.onerror = () => {
      sawDisconnect = true;
      setSseConnected(false);
    };

    const events = [
      "project.upserted",
      "run.created",
      "run.running",
      "run.done",
      "run.failed",
      "run.cancelled",
      "run.updated",
      "run.live",
      "task.updated",
      "post.created",
      "approval.created",
      "approval.decided",
      "schedule.triggered",
    ];

    for (const evName of events) {
      es.addEventListener(evName, (ev) => {
        setSseConnected(true);
        let handledInMemory = false;
        let parsedPayload: Record<string, unknown> | null = null;
        try {
          parsedPayload = JSON.parse((ev as MessageEvent).data || "{}");
          if (parsedPayload) {
            handledInMemory = applySseEvent(parsedPayload as never);
          }
        } catch {
          handledInMemory = false;
        }
        // Only fall back to full HTTP /api/overview refresh if the SSE frame lacked an inline entity delta!
        if (!handledInMemory) {
          scheduleRefresh();
        }
        if (
          notifyRef.current &&
          "Notification" in window &&
          Notification.permission === "granted" &&
          (evName === "approval.created" || evName === "run.failed")
        ) {
          new Notification(
            evName === "approval.created"
              ? "Agent Ensemble 待审批请求"
              : "Agent Ensemble 任务失败",
            {
              body: String(
                parsedPayload?.message || parsedPayload?.ref_id || evName,
              ),
            },
          );
        }
      });
    }

    return () => {
      es.close();
      if (refreshTimerRef.current !== null) {
        window.clearTimeout(refreshTimerRef.current);
      }
    };
  }, [applySseEvent, refreshOverview, scheduleRefresh, setSseConnected]);

  const toggleInspector = useCallback(() => {
    setInspectorOpen(!inspectorOpen);
  }, [inspectorOpen, setInspectorOpen]);

  // Global keyboard shortcuts & macOS menu commands
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey)) return;
      const k = e.key.toLowerCase();
      if (k === "k") {
        e.preventDefault();
        setPaletteOpen((v) => !v);
      } else if (e.key === "/") {
        e.preventDefault();
        setShortcutsOpen((v) => !v);
      } else if (k === "l" && e.shiftKey) {
        e.preventDefault();
        toggleTheme();
      } else if (e.key === "1") {
        e.preventDefault();
        setViewMode("workspace");
      } else if (e.key === "2") {
        e.preventDefault();
        setViewMode("topology");
      } else if (e.key === "3") {
        e.preventDefault();
        setViewMode("board");
      } else if (k === "i" && !e.shiftKey) {
        e.preventDefault();
        toggleInspector();
      } else if (k === "n" && !e.shiftKey) {
        e.preventDefault();
        startNewGoal();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [setViewMode, startNewGoal, toggleInspector, toggleTheme]);

  return (
    <div className="flex h-full w-full flex-col overflow-hidden bg-[var(--background)] text-[var(--foreground)]">
      <TopBar
        onToggleInspector={toggleInspector}
        onOpenPalette={() => setPaletteOpen(true)}
        onRefresh={refreshOverview}
      />

      <div className="min-h-0 flex-1">
        {viewMode === "topology" ? (
          <PanelGroup direction="horizontal" autoSaveId="ensemble-topo-split">
            <Panel id="topo-sidebar" order={1} defaultSize={19} minSize={14} maxSize={30}>
              <LeftSidebar onRefresh={refreshOverview} />
            </Panel>
            <PanelResizeHandle className="resize-handle" />
            <Panel id="topo-main" order={2} defaultSize={81} minSize={50}>
              <TopologyCanvasView onRefresh={refreshOverview} />
            </Panel>
          </PanelGroup>
        ) : viewMode === "board" ? (
          <PanelGroup direction="horizontal" autoSaveId="ensemble-board-split">
            <Panel id="board-sidebar" order={1} defaultSize={20} minSize={15} maxSize={32}>
              <LeftSidebar onRefresh={refreshOverview} />
            </Panel>
            <PanelResizeHandle className="resize-handle" />
            <Panel id="board-main" order={2} defaultSize={80} minSize={50}>
              <KanbanBoardView onRefresh={refreshOverview} />
            </Panel>
          </PanelGroup>
        ) : (
          <PanelGroup
            key={inspectorOpen ? "ws-3col" : "ws-2col"}
            direction="horizontal"
            autoSaveId={
              inspectorOpen
                ? "ensemble-workspace-3col"
                : "ensemble-workspace-2col"
            }
          >
            <Panel id="ws-sidebar" order={1} defaultSize={20} minSize={15} maxSize={32}>
              <LeftSidebar onRefresh={refreshOverview} />
            </Panel>
            <PanelResizeHandle className="resize-handle" />
            <Panel
              id="ws-center"
              order={2}
              defaultSize={inspectorOpen ? 54 : 80}
              minSize={34}
            >
              <CenterWorkspace onRefresh={refreshOverview} />
            </Panel>
            {inspectorOpen && (
              <>
                <PanelResizeHandle className="resize-handle" />
                <Panel
                  id="ws-inspector"
                  order={3}
                  defaultSize={26}
                  minSize={19}
                  maxSize={42}
                >
                  <RightInspector onRefresh={refreshOverview} />
                </Panel>
              </>
            )}
          </PanelGroup>
        )}
      </div>

      <CommandPalette
        open={paletteOpen}
        onClose={() => setPaletteOpen(false)}
        onToggleInspector={toggleInspector}
        onOpenShortcuts={() => setShortcutsOpen(true)}
        onRefresh={refreshOverview}
      />
      <ShortcutsDialog
        open={shortcutsOpen}
        onClose={() => setShortcutsOpen(false)}
      />
      <ToastViewport />
    </div>
  );
}
