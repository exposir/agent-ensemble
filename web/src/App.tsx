import { useCallback, useEffect, useRef, useState } from "react";
import {
  Panel,
  PanelGroup,
  PanelResizeHandle,
  type ImperativePanelHandle,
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
  const setSseConnected = useEnsembleStore((s) => s.setSseConnected);
  const startNewGoal = useEnsembleStore((s) => s.startNewGoal);

  const [paletteOpen, setPaletteOpen] = useState(false);
  const [shortcutsOpen, setShortcutsOpen] = useState(false);

  const rightPanelRef = useRef<ImperativePanelHandle | null>(null);
  const refreshTimerRef = useRef<number | null>(null);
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

  // Initial load + real-time SSE stream
  useEffect(() => {
    void refreshOverview();
    if (typeof EventSource === "undefined") return;

    const es = new EventSource("/api/events");
    es.addEventListener("connected", () => setSseConnected(true));
    es.onerror = () => setSseConnected(false);

    const events = [
      "project.upserted",
      "run.created",
      "run.running",
      "run.done",
      "run.failed",
      "run.cancelled",
      "run.updated",
      "post.created",
      "approval.created",
      "approval.decided",
      "schedule.triggered",
    ];

    for (const evName of events) {
      es.addEventListener(evName, (ev) => {
        setSseConnected(true);
        scheduleRefresh();
        if (
          notifyRef.current &&
          "Notification" in window &&
          Notification.permission === "granted" &&
          (evName === "approval.created" || evName === "run.failed")
        ) {
          try {
            const payload = JSON.parse((ev as MessageEvent).data || "{}");
            new Notification(
              evName === "approval.created"
                ? "Agent Ensemble 待审批请求"
                : "Agent Ensemble 任务失败",
              { body: payload.message || payload.ref_id || evName },
            );
          } catch {
            // ignore malformed event payload
          }
        }
      });
    }

    return () => {
      es.close();
      if (refreshTimerRef.current !== null) {
        window.clearTimeout(refreshTimerRef.current);
      }
    };
  }, [refreshOverview, scheduleRefresh, setSseConnected]);

  const toggleInspector = useCallback(() => {
    const panel = rightPanelRef.current;
    if (!panel) {
      setInspectorOpen(!inspectorOpen);
      return;
    }
    try {
      if (panel.isCollapsed()) {
        panel.expand();
        setInspectorOpen(true);
      } else {
        panel.collapse();
        setInspectorOpen(false);
      }
    } catch {
      setInspectorOpen(!inspectorOpen);
    }
  }, [inspectorOpen, setInspectorOpen]);

  // Sync imperative panel state when inspectorOpen changes after mount
  const prevInspectorRef = useRef(inspectorOpen);
  useEffect(() => {
    if (prevInspectorRef.current === inspectorOpen) return;
    prevInspectorRef.current = inspectorOpen;
    if (viewMode !== "workspace") return;
    const panel = rightPanelRef.current;
    if (!panel) return;
    try {
      if (inspectorOpen && panel.isCollapsed()) {
        panel.expand();
      } else if (!inspectorOpen && !panel.isCollapsed()) {
        panel.collapse();
      }
    } catch {
      // panel layout not yet committed
    }
  }, [inspectorOpen, viewMode]);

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
        {viewMode === "board" ? (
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
            direction="horizontal"
            autoSaveId="ensemble-workspace-split"
          >
            <Panel id="ws-sidebar" order={1} defaultSize={20} minSize={15} maxSize={32}>
              <LeftSidebar onRefresh={refreshOverview} />
            </Panel>
            <PanelResizeHandle className="resize-handle" />
            <Panel id="ws-center" order={2} defaultSize={54} minSize={34}>
              <CenterWorkspace onRefresh={refreshOverview} />
            </Panel>
            <PanelResizeHandle className="resize-handle" />
            <Panel
              id="ws-inspector"
              order={3}
              ref={rightPanelRef}
              collapsible
              collapsedSize={0}
              defaultSize={inspectorOpen ? 26 : 0}
              minSize={19}
              maxSize={42}
              onCollapse={() => setInspectorOpen(false)}
              onExpand={() => setInspectorOpen(true)}
            >
              <RightInspector onRefresh={refreshOverview} />
            </Panel>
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
