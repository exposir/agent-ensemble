// [INPUT]: 依赖 react、../lib/api、../lib/topology-layout、../store/use-ensemble-store 及 ./topology/* 子模块
// [OUTPUT]: 导出 TopologyCanvasView 双模态无限拓扑画布容器组件
// [POS]: web/src/components 的拓扑画布主协调器，串联隐藏已完成裁剪、图计算、视口裁剪、按需抽屉懒加载与子层装配
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import React, {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from "react";

import { api } from "../lib/api";
import { collectTopologyKeepRunIds } from "../lib/topology-visibility";
import {
  bezierHorizontalPath,
  buildTopologyGraph,
  computeFitViewport,
  peerMailArcPath,
  swimlaneCausalPath,
  type TopologyEdge,
  type TopologyNode,
  type TopologyScope,
  type TopologyVisualMode,
} from "../lib/topology-layout";
import {
  cn,
  isActivelyRunningStatus,
  isTerminalStatus,
  resolveRootRun,
} from "../lib/utils";
import { useEnsembleStore } from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import type { Run } from "../types";
import { TopologyInspectorDrawer } from "./topology/TopologyInspectorDrawer";
import { extractLiveHeadline } from "./topology/TopologyNodeCard";
import {
  computeMinimapModel,
  TopologyBottomHud,
  TopologyEmptyState,
  TopologyTopToolbar,
} from "./topology/TopologyToolbarAndHud";
import {
  type RenderedTopologyEdge,
  TopologyWorldPlane,
} from "./topology/TopologyWorldPlane";
import { useTopologyViewport } from "./topology/use-topology-viewport";

export function TopologyCanvasView({ onRefresh }: { onRefresh: () => void }) {
  const overview = useEnsembleStore((s) => s.overview);
  const storeLiveHeadlines = useEnsembleStore((s) => s.liveHeadlines);
  const sseConnected = useEnsembleStore((s) => s.sseConnected);
  const fullRunsById = useEnsembleStore((s) => s.fullRunsById);
  const cacheFullRun = useEnsembleStore((s) => s.cacheFullRun);
  const selectedRunId = useEnsembleStore((s) => s.selectedRunId);
  const selectedProjId = useEnsembleStore((s) => s.selectedProjId);
  const searchQuery = useEnsembleStore((s) => s.searchQuery);
  const topologyHideCompleted = useEnsembleStore((s) => s.topologyHideCompleted);
  const setTopologyHideCompleted = useEnsembleStore((s) => s.setTopologyHideCompleted);
  const selectRun = useEnsembleStore((s) => s.selectRun);
  const setViewMode = useEnsembleStore((s) => s.setViewMode);
  const pushToast = useToastStore((s) => s.pushToast);

  const curRun = useMemo(
    () => overview.runs.find((r) => r.id === selectedRunId) || null,
    [overview.runs, selectedRunId],
  );
  const focusedRoot = useMemo(
    () => resolveRootRun(overview.runs, curRun),
    [curRun, overview.runs],
  );

  const [visualMode, setVisualMode] = useState<TopologyVisualMode>("dag");
  const [scope, setScope] = useState<TopologyScope>(() =>
    focusedRoot ? "focused" : "all",
  );
  const [showDispatchEdges, setShowDispatchEdges] = useState(true);
  const [showPeerMailEdges, setShowPeerMailEdges] = useState(true);
  const [showTaskEdges, setShowTaskEdges] = useState(true);
  const [showConvergeEdges, setShowConvergeEdges] = useState(true);
  const [showMinimap, setShowMinimap] = useState(true);
  const [projectOnly, setProjectOnly] = useState(false);

  const [hoveredNodeId, setHoveredNodeId] = useState<string | null>(null);
  const [inspectedNodeId, setInspectedNodeId] = useState<string | null>(null);
  const [inspectedEdgeId, setInspectedEdgeId] = useState<string | null>(null);
  const [fallbackHeadlines, setFallbackHeadlines] = useState<
    Record<string, string>
  >({});
  const liveHeadlines = useMemo(
    () => ({ ...fallbackHeadlines, ...storeLiveHeadlines }),
    [fallbackHeadlines, storeLiveHeadlines],
  );
  const [quickMessage, setQuickMessage] = useState("");
  const [sendingQuick, setSendingQuick] = useState(false);
  const [pinnedClusterOrder, setPinnedClusterOrder] = useState<string[]>([]);

  const effectiveScope: TopologyScope =
    scope === "focused" && !focusedRoot ? "all" : scope;
  const autoFitKey = `${visualMode}:${effectiveScope}:${topologyHideCompleted ? "hide" : "show"}:${effectiveScope === "focused" ? focusedRoot?.id || "" : projectOnly ? selectedProjId || "" : "all"}`;

  const keepRunIds = useMemo(() => collectTopologyKeepRunIds(overview.runs, selectedRunId, inspectedNodeId), [inspectedNodeId, overview.runs, selectedRunId]);

  const [nodeOffsetsState, setNodeOffsetsState] = useState<
    Record<string, { dx: number; dy: number }>
  >({});
  const [clusterOffsetsState, setClusterOffsetsState] = useState<
    Record<string, { dx: number; dy: number }>
  >({});

  const baseGraph = useMemo(
    () =>
      buildTopologyGraph(
        overview.runs,
        overview.projects,
        overview.tasks,
        overview.posts,
        {
          visualMode,
          scope: effectiveScope,
          focusedRootId: focusedRoot?.id || null,
          projectId: projectOnly ? selectedProjId : null,
          searchQuery,
          limit: 16,
          approvals: overview.approvals,
          pinnedClusterOrder,
          nodeOffsets: nodeOffsetsState,
          clusterOffsets: clusterOffsetsState,
          hideCompleted: topologyHideCompleted,
          keepRunIds,
        },
      ),
    [
      clusterOffsetsState,
      effectiveScope,
      focusedRoot?.id,
      keepRunIds,
      nodeOffsetsState,
      overview.approvals,
      overview.posts,
      overview.projects,
      overview.runs,
      overview.tasks,
      pinnedClusterOrder,
      projectOnly,
      searchQuery,
      selectedProjId,
      topologyHideCompleted,
      visualMode,
    ],
  );

  const {
    stageRef,
    stageSize,
    viewport,
    setViewport,
    nodeOffsets,
    setNodeOffsets,
    clusterOffsets,
    setClusterOffsets,
    isPanning,
    suppressClickNodeIdRef,
    invalidateAutoFit,
    fitView,
    zoomBy,
    startPan,
    startNodeDrag,
    startClusterDrag,
    handlePointerMove,
    handlePointerUp,
  } = useTopologyViewport(
    baseGraph.bounds,
    baseGraph.clusters.length,
    autoFitKey,
  );

  useEffect(() => {
    setNodeOffsetsState(nodeOffsets);
  }, [nodeOffsets]);
  useEffect(() => {
    setClusterOffsetsState(clusterOffsets);
  }, [clusterOffsets]);

  const graph = baseGraph;

  useEffect(() => {
    if (focusedRoot && scope === "focused") {
      invalidateAutoFit();
    }
  }, [focusedRoot?.id, invalidateAutoFit, scope]);

  useEffect(() => {
    const ids = graph.clusters.map((c) => c.id);
    if (ids.length === 0) return;
    setPinnedClusterOrder((prev) => {
      const set = new Set(ids);
      const kept = prev.filter((id) => set.has(id));
      const keptSet = new Set(kept);
      const added = ids.filter((id) => !keptSet.has(id));
      const next = [...kept, ...added];
      if (next.length === prev.length && next.every((v, i) => v === prev[i])) {
        return prev;
      }
      return next;
    });
  }, [graph.clusters]);

  const visibleRunningIds = useMemo(() => {
    const s = new Set<string>();
    for (const n of graph.nodes) {
      if (n.run && isActivelyRunningStatus(n.run.status)) {
        s.add(n.run.id);
      }
    }
    return Array.from(s);
  }, [graph.nodes]);

  const hasActiveCanvasMotion = useMemo(
    () =>
      visibleRunningIds.length > 0 ||
      graph.nodes.some((n) => n.task?.status === "in_progress"),
    [graph.nodes, visibleRunningIds.length],
  );

  const [nowMs, setNowMs] = useState(() => Date.now());
  useEffect(() => {
    if (!hasActiveCanvasMotion) return;
    setNowMs(Date.now());
    const t = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, [hasActiveCanvasMotion]);

  useEffect(() => {
    if (visibleRunningIds.length === 0) return;
    let cancelled = false;
    const pull = async () => {
      const updates: Record<string, string> = {};
      await Promise.all(
        visibleRunningIds.slice(0, 8).map(async (id) => {
          try {
            const res = await api.getLiveLog(id);
            const hl = extractLiveHeadline(res.log || "");
            if (hl) updates[id] = hl;
          } catch {
            // ignore transient fetch errors
          }
        }),
      );
      if (!cancelled && Object.keys(updates).length > 0) {
        setFallbackHeadlines((prev) => ({ ...prev, ...updates }));
      }
    };
    void pull();
    if (sseConnected) {
      return () => {
        cancelled = true;
      };
    }
    const timer = window.setInterval(() => void pull(), 2500);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [sseConnected, visibleRunningIds.join(",")]);

  const nodeMap = useMemo(
    () => new Map(graph.nodes.map((n) => [n.id, n])),
    [graph.nodes],
  );
  const edgeMap = useMemo(
    () => new Map(graph.edges.map((e) => [e.id, e])),
    [graph.edges],
  );
  const runLabelMap = useMemo(() => {
    const m = new Map<string, string>();
    for (const r of overview.runs) m.set(r.id, r.label || r.id);
    return m;
  }, [overview.runs]);

  const visibleEdges = useMemo(
    () =>
      graph.edges.filter((e) => {
        if ((e.kind === "dispatch" || e.kind === "lifeline") && !showDispatchEdges)
          return false;
        if (
          (e.kind === "peer_mail" || e.kind === "causal_wake") &&
          !showPeerMailEdges
        )
          return false;
        if (
          (e.kind === "task_claim" || e.kind === "task_dep") &&
          !showTaskEdges
        )
          return false;
        if (e.kind === "converge" && !showConvergeEdges) return false;
        return true;
      }),
    [
      graph.edges,
      showConvergeEdges,
      showDispatchEdges,
      showPeerMailEdges,
      showTaskEdges,
    ],
  );

  const activeFocusNodeId = hoveredNodeId || inspectedNodeId;

  const connectedSet = useMemo(() => {
    if (inspectedEdgeId) {
      const edge = edgeMap.get(inspectedEdgeId);
      if (edge) return new Set<string>([edge.fromId, edge.toId]);
    }
    if (!activeFocusNodeId) return null;
    const s = new Set<string>([activeFocusNodeId]);
    for (const e of visibleEdges) {
      if (e.fromId === activeFocusNodeId) s.add(e.toId);
      if (e.toId === activeFocusNodeId) s.add(e.fromId);
    }
    return s;
  }, [activeFocusNodeId, edgeMap, inspectedEdgeId, visibleEdges]);

  const resetLayout = useCallback(() => {
    setNodeOffsets({});
    setClusterOffsets({});
    setNodeOffsetsState({});
    setClusterOffsetsState({});
    setPinnedClusterOrder([]);
    const fresh = buildTopologyGraph(
      overview.runs,
      overview.projects,
      overview.tasks,
      overview.posts,
      {
        visualMode,
        scope: effectiveScope,
        focusedRootId: focusedRoot?.id || null,
        projectId: projectOnly ? selectedProjId : null,
        searchQuery,
        approvals: overview.approvals,
        hideCompleted: topologyHideCompleted,
        keepRunIds,
      },
    );
    const el = stageRef.current;
    const w = el?.clientWidth || stageSize.width;
    const h = el?.clientHeight || stageSize.height;
    setViewport(computeFitViewport(fresh.bounds, w, h));
  }, [
    effectiveScope,
    focusedRoot?.id,
    keepRunIds,
    overview.approvals,
    overview.posts,
    overview.projects,
    overview.runs,
    overview.tasks,
    projectOnly,
    searchQuery,
    selectedProjId,
    setClusterOffsets,
    setNodeOffsets,
    setViewport,
    stageRef,
    stageSize.height,
    stageSize.width,
    topologyHideCompleted,
    visualMode,
  ]);

  useEffect(() => {
    if (!inspectedNodeId && !inspectedEdgeId) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setInspectedNodeId(null);
        setInspectedEdgeId(null);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [inspectedEdgeId, inspectedNodeId]);

  const handleNodeClick = (node: TopologyNode) => {
    if (suppressClickNodeIdRef.current === node.id) {
      suppressClickNodeIdRef.current = null;
      return;
    }
    setInspectedEdgeId(null);
    setInspectedNodeId(node.id);
    if (node.run) selectRun(node.run.id);
  };

  const handleNodeDoubleClick = (
    ev: React.MouseEvent,
    node: TopologyNode,
  ) => {
    ev.stopPropagation();
    if (suppressClickNodeIdRef.current === node.id || !node.run) return;
    selectRun(node.run.id);
    setViewMode("workspace");
  };

  const handleEdgePillClick = (ev: React.MouseEvent, edge: TopologyEdge) => {
    ev.stopPropagation();
    setInspectedNodeId(null);
    setInspectedEdgeId(edge.id);
  };

  const switchScope = (next: TopologyScope) => {
    invalidateAutoFit();
    setPinnedClusterOrder([]);
    setScope(next);
  };

  const switchVisualMode = (next: TopologyVisualMode) => {
    if (next === visualMode) return;
    invalidateAutoFit();
    setNodeOffsets({});
    setClusterOffsets({});
    setNodeOffsetsState({});
    setClusterOffsetsState({});
    setInspectedNodeId(null);
    setInspectedEdgeId(null);
    setVisualMode(next);
  };

  const rawInspectedNode = inspectedNodeId
    ? nodeMap.get(inspectedNodeId) || null
    : null;

  const drawerHydratedRef = useRef<Record<string, string>>({});
  useEffect(() => {
    const r = rawInspectedNode?.run;
    if (!r) return;
    const stamp = `${r.updated_at}:${r.turns?.length || 0}`;
    if (drawerHydratedRef.current[r.id] === stamp) return;
    const cached = useEnsembleStore.getState().fullRunsById[r.id];
    if (
      cached &&
      (cached.turns?.length || 0) >= (r.turns?.length || 0) &&
      cached.updated_at >= r.updated_at
    ) {
      drawerHydratedRef.current[r.id] = stamp;
      return;
    }
    const compacted =
      (r.output || "").endsWith("...") ||
      (r.turns || []).some(
        (t) =>
          (t.output || "").endsWith("...") || (t.prompt || "").endsWith("..."),
      );
    if (!compacted) return;
    drawerHydratedRef.current[r.id] = stamp;
    let cancelled = false;
    api
      .getRun(r.id)
      .then((full) => {
        if (!cancelled && full?.id) cacheFullRun(full);
      })
      .catch(() => {
        delete drawerHydratedRef.current[r.id];
      });
    return () => {
      cancelled = true;
    };
  }, [cacheFullRun, rawInspectedNode?.run]);

  const inspectedNode = useMemo(() => {
    if (!rawInspectedNode || !rawInspectedNode.run) return rawInspectedNode;
    const full = fullRunsById[rawInspectedNode.run.id];
    if (!full) return rawInspectedNode;
    const hydratedRun: Run = {
      ...rawInspectedNode.run,
      goal: full.goal || rawInspectedNode.run.goal,
      output: full.output || rawInspectedNode.run.output,
      turns:
        full.turns &&
        full.turns.length >= (rawInspectedNode.run.turns?.length || 0)
          ? full.turns
          : rawInspectedNode.run.turns,
    };
    const hydratedTurn =
      rawInspectedNode.kind === "turn" && rawInspectedNode.turn
        ? hydratedRun.turns?.find((t) => t.seq === rawInspectedNode.turn!.seq) ||
          rawInspectedNode.turn
        : rawInspectedNode.turn;
    return {
      ...rawInspectedNode,
      run: hydratedRun,
      turn: hydratedTurn,
    };
  }, [fullRunsById, rawInspectedNode]);

  const inspectedEdge = inspectedEdgeId
    ? edgeMap.get(inspectedEdgeId) || null
    : null;

  const handleQuickSend = async (e: React.FormEvent) => {
    e.preventDefault();
    const body = quickMessage.trim();
    if (!body || !inspectedNode?.run || sendingQuick) return;
    setSendingQuick(true);
    try {
      const target = inspectedNode.run;
      if (
        inspectedNode.kind === "convergence" ||
        inspectedNode.kind === "task"
      ) {
        await api.postBoard({
          project_id: target.project_id,
          root_run_id: inspectedNode.clusterId,
          channel: `team:${inspectedNode.clusterId}`,
          to_run: "*",
          kind: "broadcast",
          body,
        });
        pushToast("已向全队广播协作指令", "green");
      } else if (target.status === "idle") {
        await api.postBoard({
          project_id: target.project_id,
          root_run_id: inspectedNode.clusterId,
          channel: `team:${inspectedNode.clusterId}`,
          to_run: target.id,
          kind: "question",
          body,
        });
        pushToast(`已投递信箱并唤醒 ${target.label || target.id}`, "green");
      } else if (isTerminalStatus(target.status)) {
        await api.steerRun(target.id, body);
        pushToast(`已向 ${target.label || target.id} 追加 Steer 指令`, "green");
      } else {
        await api.postBoard({
          project_id: target.project_id,
          root_run_id: inspectedNode.clusterId,
          channel: `team:${inspectedNode.clusterId}`,
          to_run: target.id,
          kind: "message",
          body,
        });
        pushToast(
          `已写入 ${target.label || target.id} 信箱（空闲时自动送达）`,
          "green",
        );
      }
      setQuickMessage("");
      onRefresh();
    } catch (err) {
      pushToast(`发送失败: ${(err as Error).message}`, "red");
    } finally {
      setSendingQuick(false);
    }
  };

  const hasManualOffsets =
    Object.keys(nodeOffsets).length > 0 ||
    Object.keys(clusterOffsets).length > 0;
  const gridSpacing = Math.max(12, Math.round(24 * viewport.scale));
  const zoomPercent = Math.round(viewport.scale * 100);

  const minimap = useMemo(
    () => computeMinimapModel(graph, viewport, stageSize),
    [graph, stageSize, viewport],
  );

  const handleMinimapClick = (ev: ReactPointerEvent<SVGSVGElement>) => {
    if (!minimap) return;
    ev.stopPropagation();
    const rect = ev.currentTarget.getBoundingClientRect();
    const mx = ev.clientX - rect.left;
    const my = ev.clientY - rect.top;
    const worldX = minimap.minX + (mx - minimap.offsetX) / minimap.ratio;
    const worldY = minimap.minY + (my - minimap.offsetY) / minimap.ratio;
    setViewport((prev) => ({
      ...prev,
      x: Math.round(stageSize.width / 2 - worldX * prev.scale),
      y: Math.round(stageSize.height / 2 - worldY * prev.scale),
    }));
  };

  const visibleClusterSet = useMemo(() => {
    if (graph.clusters.length <= 6) return null;
    const scale = viewport.scale || 1;
    const pad = 300;
    const vx1 = -viewport.x / scale - pad;
    const vy1 = -viewport.y / scale - pad;
    const vx2 = (stageSize.width - viewport.x) / scale + pad;
    const vy2 = (stageSize.height - viewport.y) / scale + pad;
    const s = new Set<string>();
    for (const c of graph.clusters) {
      if (
        c.x + c.width >= vx1 &&
        c.x <= vx2 &&
        c.y + c.height >= vy1 &&
        c.y <= vy2
      ) {
        s.add(c.id);
      }
    }
    return s;
  }, [
    graph.clusters,
    stageSize.height,
    stageSize.width,
    viewport.scale,
    viewport.x,
    viewport.y,
  ]);

  const culledClusters = useMemo(
    () =>
      visibleClusterSet
        ? graph.clusters.filter((c) => visibleClusterSet.has(c.id))
        : graph.clusters,
    [graph.clusters, visibleClusterSet],
  );
  const culledSandboxZones = useMemo(
    () =>
      visibleClusterSet
        ? graph.sandboxZones.filter((z) => visibleClusterSet.has(z.clusterId))
        : graph.sandboxZones,
    [graph.sandboxZones, visibleClusterSet],
  );
  const culledSwimlanes = useMemo(
    () =>
      visibleClusterSet
        ? graph.swimlanes.filter((l) => visibleClusterSet.has(l.clusterId))
        : graph.swimlanes,
    [graph.swimlanes, visibleClusterSet],
  );
  const culledNodes = useMemo(
    () =>
      visibleClusterSet
        ? graph.nodes.filter((n) => visibleClusterSet.has(n.clusterId))
        : graph.nodes,
    [graph.nodes, visibleClusterSet],
  );

  const renderedEdges = useMemo(() => {
    return visibleEdges
      .filter(
        (edge) => !visibleClusterSet || visibleClusterSet.has(edge.clusterId),
      )
      .map((edge) => {
        const from = nodeMap.get(edge.fromId);
        const to = nodeMap.get(edge.toId);
        if (!from || !to) return null;
        const geom =
          edge.kind === "peer_mail"
            ? peerMailArcPath(from, to)
            : visualMode === "swimlane" && edge.kind !== "lifeline"
              ? swimlaneCausalPath(from, to)
              : bezierHorizontalPath(from, to);
        const highlighted =
          inspectedEdgeId === edge.id ||
          (Boolean(activeFocusNodeId) &&
            (edge.fromId === activeFocusNodeId ||
              edge.toId === activeFocusNodeId));
        const dimmed =
          (Boolean(activeFocusNodeId) || Boolean(inspectedEdgeId)) &&
          !highlighted;
        return { edge, geom, highlighted, dimmed };
      })
      .filter(Boolean) as RenderedTopologyEdge[];
  }, [
    activeFocusNodeId,
    inspectedEdgeId,
    nodeMap,
    visibleClusterSet,
    visibleEdges,
    visualMode,
  ]);

  return (
    <div
      ref={stageRef}
      data-testid="topology-canvas"
      data-visual-mode={visualMode}
      className={cn("topo-stage", isPanning && "is-panning")}
      style={{
        backgroundSize: `${gridSpacing}px ${gridSpacing}px`,
        backgroundPosition: `${viewport.x}px ${viewport.y}px`,
      }}
      onPointerDown={startPan}
      onPointerMove={handlePointerMove}
      onPointerUp={handlePointerUp}
      onPointerCancel={handlePointerUp}
      onClick={(ev) => {
        if (suppressClickNodeIdRef.current !== null) {
          suppressClickNodeIdRef.current = null;
          return;
        }
        const target = ev.target as HTMLElement | null;
        if (!target?.closest("[data-topo-interactive]")) {
          setInspectedNodeId(null);
          setInspectedEdgeId(null);
        }
      }}
      onDoubleClick={(ev) => {
        const target = ev.target as HTMLElement | null;
        if (!target?.closest("[data-topo-interactive]")) {
          fitView();
        }
      }}
    >
      <TopologyTopToolbar
        visualMode={visualMode}
        effectiveScope={effectiveScope}
        focusedRoot={focusedRoot}
        selectedProjId={selectedProjId}
        projectOnly={projectOnly}
        counts={graph.counts}
        showDispatchEdges={showDispatchEdges}
        showPeerMailEdges={showPeerMailEdges}
        showTaskEdges={showTaskEdges}
        showConvergeEdges={showConvergeEdges}
        onSwitchVisualMode={switchVisualMode}
        onSwitchScope={switchScope}
        onToggleDispatch={() => setShowDispatchEdges((v) => !v)}
        onTogglePeerMail={() => setShowPeerMailEdges((v) => !v)}
        onToggleTask={() => setShowTaskEdges((v) => !v)}
        onToggleConverge={() => setShowConvergeEdges((v) => !v)}
        onToggleProjectOnly={() => {
          invalidateAutoFit();
          setProjectOnly((v) => !v);
        }}
        hideCompleted={topologyHideCompleted}
        onToggleHideCompleted={() => setTopologyHideCompleted(!topologyHideCompleted)}
      />

      {graph.clusters.length === 0 ? (
        <TopologyEmptyState
          effectiveScope={effectiveScope}
          allClustersCount={graph.counts.allClusters}
          onShowAll={() => switchScope("all")}
        />
      ) : (
        <TopologyWorldPlane
          viewport={viewport}
          culledClusters={culledClusters}
          culledSandboxZones={culledSandboxZones}
          culledSwimlanes={culledSwimlanes}
          culledNodes={culledNodes}
          renderedEdges={renderedEdges}
          connectedSet={connectedSet}
          inspectedNodeId={inspectedNodeId}
          selectedRunId={selectedRunId}
          nowMs={nowMs}
          liveHeadlines={liveHeadlines}
          runLabelMap={runLabelMap}
          onStartClusterDrag={startClusterDrag}
          onStartNodeDrag={startNodeDrag}
          onHoverNode={setHoveredNodeId}
          onClickNode={handleNodeClick}
          onDoubleClickNode={handleNodeDoubleClick}
          onClickEdgePill={handleEdgePillClick}
        />
      )}

      <TopologyInspectorDrawer
        inspectedNode={inspectedNode}
        inspectedEdge={inspectedEdge}
        posts={overview.posts}
        runLabelMap={runLabelMap}
        quickMessage={quickMessage}
        sendingQuick={sendingQuick}
        onChangeQuickMessage={setQuickMessage}
        onQuickSend={handleQuickSend}
        onOpenInWorkspace={(runId) => {
          selectRun(runId);
          setViewMode("workspace");
        }}
        onClose={() => {
          setInspectedNodeId(null);
          setInspectedEdgeId(null);
        }}
        onRefresh={onRefresh}
      />

      <TopologyBottomHud
        visualMode={visualMode}
        graph={graph}
        minimap={minimap}
        showMinimap={showMinimap}
        drawerOpen={Boolean(inspectedNode || inspectedEdge)}
        zoomPercent={zoomPercent}
        hasManualOffsets={hasManualOffsets}
        onMinimapClick={handleMinimapClick}
        onZoomBy={(factor) => zoomBy(factor)}
        onResetZoom100={() => setViewport((prev) => ({ ...prev, scale: 1 }))}
        onFitView={fitView}
        onToggleMinimap={() => setShowMinimap((v) => !v)}
        onResetLayout={resetLayout}
      />
    </div>
  );
}
