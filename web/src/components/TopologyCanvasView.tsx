import React, {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from "react";
import {
  Activity,
  ArrowLeftRight,
  ArrowUpRight,
  Bot,
  CheckCircle2,
  Circle,
  Clock3,
  Coins,
  FolderGit2,
  GitBranch,
  GanttChart,
  History,
  LayoutGrid,
  ListTodo,
  Mail,
  Map as MapIcon,
  Maximize2,
  Minus,
  Network,
  Plus,
  Radio,
  Send,
  ShieldCheck,
  Sparkles,
  X,
  XCircle,
  Zap,
} from "lucide-react";

import { api } from "../lib/api";
import {
  bezierHorizontalPath,
  buildTopologyGraph,
  clusterToneClass,
  computeFitViewport,
  peerMailArcPath,
  swimlaneCausalPath,
  type PointOffset,
  type TopologyEdge,
  type TopologyNode,
  type TopologyScope,
  type TopologyVisualMode,
} from "../lib/topology-layout";
import {
  cn,
  fmtDur,
  fmtTok,
  isActivelyRunningStatus,
  isTerminalStatus,
  liveElapsedMs,
  relTime,
  resolveRootRun,
  runRootGoal,
  statusLabel,
  statusTone,
} from "../lib/utils";
import { useEnsembleStore } from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import type { Run } from "../types";
import { ApprovalCard } from "./ApprovalCard";
import { MarkdownView } from "./ui/MarkdownView";
import {
  Badge,
  Button,
  Input,
  LivePingDot,
  LiveWaveBars,
  StatusDot,
} from "./ui/primitives";

const MIN_SCALE = 0.22;
const MAX_SCALE = 1.8;
const DRAG_THRESHOLD_PX = 6;
const MINIMAP_W = 196;
const MINIMAP_H = 124;

interface ViewportTransform {
  x: number;
  y: number;
  scale: number;
}

type DragSession =
  | {
      kind: "pan";
      pointerId: number;
      startClientX: number;
      startClientY: number;
      originX: number;
      originY: number;
      moved: boolean;
      captured: boolean;
    }
  | {
      kind: "node";
      pointerId: number;
      nodeId: string;
      startClientX: number;
      startClientY: number;
      originOffset: PointOffset;
      moved: boolean;
      captured: boolean;
    }
  | {
      kind: "cluster";
      pointerId: number;
      clusterId: string;
      startClientX: number;
      startClientY: number;
      originOffset: PointOffset;
      moved: boolean;
      captured: boolean;
    };

function clampScale(next: number): number {
  return Math.max(MIN_SCALE, Math.min(MAX_SCALE, Number(next.toFixed(3))));
}

function extractLiveHeadline(rawLog: string): string {
  if (!rawLog) return "";
  const lines = rawLog
    .split("\n")
    .map((l) => l.trim())
    .filter(Boolean);
  for (let i = lines.length - 1; i >= 0; i--) {
    const line = lines[i];
    if (line.startsWith("[tool:")) {
      return line.replace(/^\[tool:\s*/, "").replace(/\]$/, "");
    }
  }
  for (let i = lines.length - 1; i >= 0; i--) {
    const line = lines[i];
    if (
      !line.startsWith("=== Turn") &&
      !line.startsWith("[peer live stream]") &&
      !line.startsWith("{")
    ) {
      return line.slice(0, 88);
    }
  }
  return "";
}

function cleanSnippet(raw?: string, maxLen = 104): string {
  if (!raw) return "";
  return raw
    .replace(/^#+\s+/gm, "")
    .replace(/[*`>_~]/g, "")
    .replace(/\s+/g, " ")
    .trim()
    .slice(0, maxLen);
}

export function TopologyCanvasView({ onRefresh }: { onRefresh: () => void }) {
  const overview = useEnsembleStore((s) => s.overview);
  const storeLiveHeadlines = useEnsembleStore((s) => s.liveHeadlines);
  const sseConnected = useEnsembleStore((s) => s.sseConnected);
  const fullRunsById = useEnsembleStore((s) => s.fullRunsById);
  const cacheFullRun = useEnsembleStore((s) => s.cacheFullRun);
  const selectedRunId = useEnsembleStore((s) => s.selectedRunId);
  const selectedProjId = useEnsembleStore((s) => s.selectedProjId);
  const searchQuery = useEnsembleStore((s) => s.searchQuery);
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

  const stageRef = useRef<HTMLDivElement | null>(null);
  const [stageSize, setStageSize] = useState({ width: 1080, height: 680 });
  const [viewport, setViewport] = useState<ViewportTransform>({
    x: 56,
    y: 72,
    scale: 1,
  });
  const [nodeOffsets, setNodeOffsets] = useState<Record<string, PointOffset>>(
    {},
  );
  const [clusterOffsets, setClusterOffsets] = useState<
    Record<string, PointOffset>
  >({});
  const [pinnedClusterOrder, setPinnedClusterOrder] = useState<string[]>([]);
  const [isPanning, setIsPanning] = useState(false);

  const dragRef = useRef<DragSession | null>(null);
  const suppressClickNodeIdRef = useRef<string | null>(null);
  const viewportRef = useRef(viewport);
  viewportRef.current = viewport;
  const autoFitKeyRef = useRef<string | null>(null);

  useEffect(() => {
    if (focusedRoot && scope === "focused") {
      autoFitKeyRef.current = null;
    }
  }, [focusedRoot?.id, scope]);

  const effectiveScope: TopologyScope =
    scope === "focused" && !focusedRoot ? "all" : scope;

  const graph = useMemo(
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
          nodeOffsets,
          clusterOffsets,
        },
      ),
    [
      clusterOffsets,
      effectiveScope,
      focusedRoot?.id,
      nodeOffsets,
      overview.approvals,
      overview.posts,
      overview.projects,
      overview.runs,
      overview.tasks,
      pinnedClusterOrder,
      projectOnly,
      searchQuery,
      selectedProjId,
      visualMode,
    ],
  );

  // Pin cluster order so SSE refreshes never reshuffle visible clusters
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

  // Poll live streaming tool headlines ONLY for visible running agents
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

  // Live 1s tabular clock tick ONLY while at least one visible node is actively running
  const [nowMs, setNowMs] = useState(() => Date.now());
  useEffect(() => {
    if (!hasActiveCanvasMotion) return;
    setNowMs(Date.now());
    const t = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, [hasActiveCanvasMotion]);

  // When SSE is connected, live tool headlines stream incrementally via `run.live` SSE events (0 polling!).
  // Only fall back to HTTP `/live` pull on initial attach or when SSE is disconnected.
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

  const fitView = useCallback(() => {
    const el = stageRef.current;
    const w = el?.clientWidth || stageSize.width;
    const h = el?.clientHeight || stageSize.height;
    setViewport(computeFitViewport(graph.bounds, w, h));
  }, [graph.bounds, stageSize.height, stageSize.width]);

  const resetLayout = useCallback(() => {
    setNodeOffsets({});
    setClusterOffsets({});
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
      },
    );
    const el = stageRef.current;
    const w = el?.clientWidth || stageSize.width;
    const h = el?.clientHeight || stageSize.height;
    setViewport(computeFitViewport(fresh.bounds, w, h));
  }, [
    effectiveScope,
    focusedRoot?.id,
    overview.approvals,
    overview.posts,
    overview.projects,
    overview.runs,
    overview.tasks,
    projectOnly,
    searchQuery,
    selectedProjId,
    stageSize.height,
    stageSize.width,
    visualMode,
  ]);

  const zoomBy = useCallback(
    (factor: number, anchor?: { x: number; y: number }) => {
      setViewport((prev) => {
        const nextScale = clampScale(prev.scale * factor);
        if (nextScale === prev.scale) return prev;
        const cx = anchor ? anchor.x : stageSize.width / 2;
        const cy = anchor ? anchor.y : stageSize.height / 2;
        const wx = (cx - prev.x) / prev.scale;
        const wy = (cy - prev.y) / prev.scale;
        return {
          scale: nextScale,
          x: Math.round(cx - wx * nextScale),
          y: Math.round(cy - wy * nextScale),
        };
      });
    },
    [stageSize.height, stageSize.width],
  );

  useEffect(() => {
    const el = stageRef.current;
    if (!el) return;
    const measure = () => {
      if (el.clientWidth > 0 && el.clientHeight > 0) {
        setStageSize((prev) =>
          Math.abs(prev.width - el.clientWidth) > 2 ||
          Math.abs(prev.height - el.clientHeight) > 2
            ? { width: el.clientWidth, height: el.clientHeight }
            : prev,
        );
      }
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  // Auto-fit once per visualMode / scope / target transition
  useEffect(() => {
    if (graph.clusters.length === 0) return;
    const key = `${visualMode}:${effectiveScope}:${effectiveScope === "focused" ? focusedRoot?.id || "" : projectOnly ? selectedProjId || "" : "all"}`;
    if (autoFitKeyRef.current === key) return;
    autoFitKeyRef.current = key;
    const el = stageRef.current;
    const w = el?.clientWidth || stageSize.width;
    const h = el?.clientHeight || stageSize.height;
    setViewport(computeFitViewport(graph.bounds, w, h));
  }, [
    effectiveScope,
    focusedRoot?.id,
    graph.bounds,
    graph.clusters.length,
    projectOnly,
    selectedProjId,
    stageSize.height,
    stageSize.width,
    visualMode,
  ]);

  useEffect(() => {
    const el = stageRef.current;
    if (!el) return;
    const onWheel = (ev: WheelEvent) => {
      const target = ev.target as HTMLElement | null;
      if (target?.closest("[data-topo-drawer-scroll]")) return;
      ev.preventDefault();
      if (ev.ctrlKey || ev.metaKey) {
        const rect = el.getBoundingClientRect();
        const factor = Math.exp(-ev.deltaY * 0.008);
        zoomBy(factor, {
          x: ev.clientX - rect.left,
          y: ev.clientY - rect.top,
        });
      } else {
        setViewport((prev) => ({
          ...prev,
          x: Math.round(prev.x - ev.deltaX),
          y: Math.round(prev.y - ev.deltaY),
        }));
      }
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, [zoomBy]);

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

  /**
   * CRITICAL POINTER ARCHITECTURE:
   * Never call `setPointerCapture` inside `pointerdown`! Capturing on `stageRef`
   * before `DRAG_THRESHOLD_PX` hijacks `pointerup` away from the clicked card,
   * preventing W3C/WebKit/Chromium from synthesizing `click` on `<article>`.
   * Instead, acquire pointer capture lazily inside `handlePointerMove` ONLY when
   * pointer displacement crosses `DRAG_THRESHOLD_PX`.
   */
  const startPan = (ev: ReactPointerEvent<HTMLDivElement>) => {
    if (ev.button !== 0 && ev.button !== 1) return;
    suppressClickNodeIdRef.current = null;
    const target = ev.target as HTMLElement | null;
    if (target?.closest("[data-topo-interactive]")) return;
    dragRef.current = {
      kind: "pan",
      pointerId: ev.pointerId ?? 0,
      startClientX: ev.clientX,
      startClientY: ev.clientY,
      originX: viewportRef.current.x,
      originY: viewportRef.current.y,
      moved: false,
      captured: false,
    };
  };

  const startNodeDrag = (ev: ReactPointerEvent<HTMLElement>, nodeId: string) => {
    if (ev.button !== 0) return;
    ev.stopPropagation();
    suppressClickNodeIdRef.current = null;
    dragRef.current = {
      kind: "node",
      pointerId: ev.pointerId ?? 0,
      nodeId,
      startClientX: ev.clientX,
      startClientY: ev.clientY,
      originOffset: nodeOffsets[nodeId] || { dx: 0, dy: 0 },
      moved: false,
      captured: false,
    };
  };

  const startClusterDrag = (
    ev: ReactPointerEvent<HTMLElement>,
    clusterId: string,
  ) => {
    if (ev.button !== 0) return;
    ev.stopPropagation();
    suppressClickNodeIdRef.current = null;
    dragRef.current = {
      kind: "cluster",
      pointerId: ev.pointerId ?? 0,
      clusterId,
      startClientX: ev.clientX,
      startClientY: ev.clientY,
      originOffset: clusterOffsets[clusterId] || { dx: 0, dy: 0 },
      moved: false,
      captured: false,
    };
  };

  const handlePointerMove = (ev: ReactPointerEvent<HTMLDivElement>) => {
    const drag = dragRef.current;
    const pid = ev.pointerId ?? 0;
    if (!drag || drag.pointerId !== pid) return;
    const rawDx = ev.clientX - drag.startClientX;
    const rawDy = ev.clientY - drag.startClientY;
    if (!drag.moved && Math.hypot(rawDx, rawDy) < DRAG_THRESHOLD_PX) return;

    if (!drag.moved) {
      drag.moved = true;
      if (!drag.captured) {
        drag.captured = true;
        stageRef.current?.setPointerCapture?.(drag.pointerId);
      }
      if (drag.kind === "pan") setIsPanning(true);
    }

    if (drag.kind === "pan") {
      setViewport((prev) => ({
        ...prev,
        x: Math.round(drag.originX + rawDx),
        y: Math.round(drag.originY + rawDy),
      }));
      return;
    }

    const scale = viewportRef.current.scale || 1;
    const worldDx = Math.round(rawDx / scale);
    const worldDy = Math.round(rawDy / scale);

    if (drag.kind === "node") {
      setNodeOffsets((prev) => ({
        ...prev,
        [drag.nodeId]: {
          dx: drag.originOffset.dx + worldDx,
          dy: drag.originOffset.dy + worldDy,
        },
      }));
      return;
    }
    setClusterOffsets((prev) => ({
      ...prev,
      [drag.clusterId]: {
        dx: drag.originOffset.dx + worldDx,
        dy: drag.originOffset.dy + worldDy,
      },
    }));
  };

  const handlePointerUp = (ev: ReactPointerEvent<HTMLDivElement>) => {
    const drag = dragRef.current;
    const pid = ev.pointerId ?? 0;
    if (!drag || drag.pointerId !== pid) return;
    if (drag.moved) {
      const draggedToken = drag.kind === "node" ? drag.nodeId : "__stage__";
      suppressClickNodeIdRef.current = draggedToken;
      window.setTimeout(() => {
        if (suppressClickNodeIdRef.current === draggedToken) {
          suppressClickNodeIdRef.current = null;
        }
      }, 0);
    }
    const wasCaptured = drag.captured;
    dragRef.current = null;
    setIsPanning(false);
    if (wasCaptured) {
      try {
        stageRef.current?.releasePointerCapture?.(pid);
      } catch {
        // ignore
      }
    }
  };

  const handleNodeClick = (node: TopologyNode) => {
    if (suppressClickNodeIdRef.current === node.id) {
      suppressClickNodeIdRef.current = null;
      return;
    }
    setInspectedEdgeId(null);
    setInspectedNodeId(node.id);
    if (node.run) {
      selectRun(node.run.id);
    }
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

  const handleEdgePillClick = (
    ev: React.MouseEvent,
    edge: TopologyEdge,
  ) => {
    ev.stopPropagation();
    setInspectedNodeId(null);
    setInspectedEdgeId(edge.id);
  };

  const switchScope = (next: TopologyScope) => {
    autoFitKeyRef.current = null;
    setPinnedClusterOrder([]);
    setScope(next);
  };

  const switchVisualMode = (next: TopologyVisualMode) => {
    if (next === visualMode) return;
    autoFitKeyRef.current = null;
    setNodeOffsets({});
    setClusterOffsets({});
    setInspectedNodeId(null);
    setInspectedEdgeId(null);
    setVisualMode(next);
  };

  const rawInspectedNode = inspectedNodeId
    ? nodeMap.get(inspectedNodeId) || null
    : null;

  // Lazy full-turn hydration when user opens drawer on a compacted run (at most once per updated_at stamp)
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
        full.turns && full.turns.length >= (rawInspectedNode.run.turns?.length || 0)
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

  const minimap = useMemo(() => {
    if (graph.clusters.length === 0) return null;
    const pad = 80;
    const minX = graph.bounds.minX - pad;
    const minY = graph.bounds.minY - pad;
    const spanW = Math.max(1, graph.bounds.width + pad * 2);
    const spanH = Math.max(1, graph.bounds.height + pad * 2);
    const ratio = Math.min((MINIMAP_W - 12) / spanW, (MINIMAP_H - 12) / spanH);
    const offsetX = (MINIMAP_W - spanW * ratio) / 2;
    const offsetY = (MINIMAP_H - spanH * ratio) / 2;
    const toMiniX = (wx: number) => offsetX + (wx - minX) * ratio;
    const toMiniY = (wy: number) => offsetY + (wy - minY) * ratio;

    const viewWorldX = -viewport.x / viewport.scale;
    const viewWorldY = -viewport.y / viewport.scale;
    const viewWorldW = stageSize.width / viewport.scale;
    const viewWorldH = stageSize.height / viewport.scale;

    return {
      minX,
      minY,
      ratio,
      offsetX,
      offsetY,
      toMiniX,
      toMiniY,
      viewRect: {
        x: toMiniX(viewWorldX),
        y: toMiniY(viewWorldY),
        w: Math.max(12, viewWorldW * ratio),
        h: Math.max(8, viewWorldH * ratio),
      },
    };
  }, [
    graph.bounds,
    graph.clusters.length,
    stageSize.height,
    stageSize.width,
    viewport.scale,
    viewport.x,
    viewport.y,
  ]);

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

  // Viewport Frustum Culling for large multi-cluster canvases (>6 clusters):
  // Only mount DOM cards & SVG paths of clusters intersecting the visible viewport (+300px overscan),
  // keeping 120fps pan/zoom even across hundreds of historical teams while Minimap shows all clusters.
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
      .filter(Boolean) as Array<{
      edge: TopologyEdge;
      geom: { d: string; midX: number; midY: number };
      highlighted: boolean;
      dimmed: boolean;
    }>;
  }, [activeFocusNodeId, inspectedEdgeId, nodeMap, visibleEdges, visualMode]);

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
      {/* Top-Left Floating Dual-Mode & Multi-Layer Controls */}
      <div
        data-topo-interactive
        onPointerDown={(e) => e.stopPropagation()}
        className="absolute top-3 left-3 z-20 flex flex-wrap items-center gap-2"
      >
        {/* Dual Modality Switcher: Spatial Orchestration DAG vs Temporal Causality Swimlanes */}
        <div className="inline-flex items-center gap-0.5 rounded-full border border-[var(--border-strong)] bg-[var(--surface-elevated)]/94 p-1 shadow-[0_4px_16px_rgba(0,0,0,0.3)] backdrop-blur-md">
          <button
            type="button"
            onClick={() => switchVisualMode("dag")}
            className={cn(
              "inline-flex h-6 cursor-pointer items-center gap-1.5 rounded-full px-2.5 text-[11px] font-medium transition-colors",
              visualMode === "dag"
                ? "bg-[var(--primary)] text-[var(--primary-foreground)]"
                : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
            )}
          >
            <Network className="h-3 w-3" />
            <span>空间编排拓扑</span>
          </button>
          <button
            type="button"
            onClick={() => switchVisualMode("swimlane")}
            className={cn(
              "inline-flex h-6 cursor-pointer items-center gap-1.5 rounded-full px-2.5 text-[11px] font-medium transition-colors",
              visualMode === "swimlane"
                ? "bg-[var(--primary)] text-[var(--primary-foreground)]"
                : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
            )}
          >
            <GanttChart className="h-3 w-3" />
            <span>多轮唤醒因果泳道</span>
          </button>
        </div>

        {/* Scope Switcher */}
        <div className="inline-flex items-center gap-0.5 rounded-full border border-[var(--border-strong)] bg-[var(--surface-elevated)]/92 p-1 shadow-[0_4px_16px_rgba(0,0,0,0.25)] backdrop-blur-md">
          {focusedRoot && (
            <button
              type="button"
              onClick={() => switchScope("focused")}
              className={cn(
                "inline-flex h-6 cursor-pointer items-center gap-1.5 rounded-full px-2.5 text-[11px] font-medium transition-colors",
                effectiveScope === "focused"
                  ? "bg-[var(--surface-active)] text-[var(--foreground)]"
                  : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
              )}
            >
              <span>当前团队</span>
            </button>
          )}
          <button
            type="button"
            onClick={() => switchScope("active")}
            className={cn(
              "inline-flex h-6 cursor-pointer items-center gap-1.5 rounded-full px-2.5 text-[11px] font-medium transition-colors",
              effectiveScope === "active"
                ? "bg-[var(--surface-active)] text-[var(--foreground)]"
                : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
            )}
          >
            <Activity className="h-3 w-3 text-[var(--green)]" />
            <span>实时运行</span>
            <span className="rounded-full bg-[var(--surface-hover)] px-1.5 font-mono text-[10px] tabular">
              {graph.counts.activeClusters}
            </span>
          </button>
          <button
            type="button"
            onClick={() => switchScope("all")}
            className={cn(
              "inline-flex h-6 cursor-pointer items-center gap-1.5 rounded-full px-2.5 text-[11px] font-medium transition-colors",
              effectiveScope === "all"
                ? "bg-[var(--surface-active)] text-[var(--foreground)]"
                : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
            )}
          >
            <History className="h-3 w-3" />
            <span>全局拓扑</span>
            <span className="rounded-full bg-[var(--surface-hover)] px-1.5 font-mono text-[10px] tabular">
              {graph.counts.allClusters}
            </span>
          </button>
        </div>

        {/* Plane Layer Toggles */}
        <div className="inline-flex items-center gap-1 rounded-full border border-[var(--border)] bg-[var(--surface)]/90 px-2 py-1 text-[10.5px] backdrop-blur-md">
          <button
            type="button"
            onClick={() => setShowDispatchEdges((v) => !v)}
            className={cn(
              "inline-flex h-5 cursor-pointer items-center gap-1.5 rounded-full px-2 transition-colors",
              showDispatchEdges
                ? "bg-[var(--surface-active)] text-[var(--foreground)]"
                : "text-[var(--subtle-foreground)] opacity-55 hover:opacity-100",
            )}
          >
            <span className="h-1.5 w-2.5 rounded-full bg-[var(--green)]" />
            派生
          </button>
          <button
            type="button"
            onClick={() => setShowPeerMailEdges((v) => !v)}
            className={cn(
              "inline-flex h-5 cursor-pointer items-center gap-1.5 rounded-full px-2 transition-colors",
              showPeerMailEdges
                ? "bg-[var(--surface-active)] text-[var(--foreground)]"
                : "text-[var(--subtle-foreground)] opacity-55 hover:opacity-100",
            )}
          >
            <span className="h-1.5 w-2.5 rounded-full bg-[var(--purple)]" />
            质询唤醒
          </button>
          {visualMode === "dag" && (
            <button
              type="button"
              onClick={() => setShowTaskEdges((v) => !v)}
              className={cn(
                "inline-flex h-5 cursor-pointer items-center gap-1.5 rounded-full px-2 transition-colors",
                showTaskEdges
                  ? "bg-[var(--surface-active)] text-[var(--foreground)]"
                  : "text-[var(--subtle-foreground)] opacity-55 hover:opacity-100",
              )}
            >
              <span className="h-1.5 w-2.5 rounded-full bg-[var(--blue)]" />
              任务DAG
            </button>
          )}
          <button
            type="button"
            onClick={() => setShowConvergeEdges((v) => !v)}
            className={cn(
              "inline-flex h-5 cursor-pointer items-center gap-1.5 rounded-full px-2 transition-colors",
              showConvergeEdges
                ? "bg-[var(--surface-active)] text-[var(--foreground)]"
                : "text-[var(--subtle-foreground)] opacity-55 hover:opacity-100",
            )}
          >
            <span className="h-1.5 w-2.5 rounded-full bg-[var(--amber)]" />
            收敛门
          </button>
          {effectiveScope !== "focused" && selectedProjId && (
            <button
              type="button"
              onClick={() => {
                autoFitKeyRef.current = null;
                setProjectOnly((v) => !v);
              }}
              className={cn(
                "inline-flex h-5 cursor-pointer items-center gap-1 rounded-full px-2 transition-colors",
                projectOnly
                  ? "bg-[var(--blue-bg)] text-[var(--blue)]"
                  : "text-[var(--subtle-foreground)] hover:text-[var(--foreground)]",
              )}
            >
              仅当前工作区
            </button>
          )}
        </div>
      </div>

      {/* Empty State */}
      {graph.clusters.length === 0 ? (
        <div
          data-topo-interactive
          onPointerDown={(e) => e.stopPropagation()}
          className="absolute inset-0 z-10 grid place-items-center p-6"
        >
          <div className="flex max-w-[390px] flex-col items-center gap-2.5 rounded-xl border border-[var(--border-strong)] bg-[var(--surface-elevated)]/95 p-6 text-center shadow-2xl backdrop-blur-md">
            <div className="grid h-10 w-10 place-items-center rounded-lg border border-[var(--blue-border)] bg-[var(--blue-bg)] text-[var(--blue)]">
              <Sparkles className="h-5 w-5" />
            </div>
            <h3 className="text-[13.5px] font-semibold">
              {effectiveScope === "active"
                ? "当前没有正在运行或待命的智能体团队"
                : "当前筛选条件下暂无拓扑节点"}
            </h3>
            <p className="text-[11.5px] leading-relaxed text-[var(--muted-foreground)]">
              {effectiveScope === "active"
                ? "切换到「全局拓扑」即可在无限画布上查看多智能体沙盒域、独立任务依赖 DAG、点对点质询唤醒弧与多轮时序因果泳道。"
                : "在工作台发起任务后，全套编排与调度因果关系将在此实时展开。"}
            </p>
            {effectiveScope === "active" && graph.counts.allClusters > 0 && (
              <Button
                variant="secondary"
                size="sm"
                onClick={() => switchScope("all")}
              >
                <History className="h-3.5 w-3.5" />
                查看全局 {graph.counts.allClusters} 组团队拓扑
              </Button>
            )}
          </div>
        </div>
      ) : (
        /* Infinite GPU-Composited World Plane */
        <div
          className="topo-world"
          style={{
            transform: `translate3d(${viewport.x}px, ${viewport.y}px, 0) scale(${viewport.scale})`,
          }}
        >
          {/* 1. Team Cluster Frames */}
          {culledClusters.map((cluster) => {
            const tone = clusterToneClass(cluster.rollup.effectiveStatus);
            const title =
              cluster.root.label ||
              runRootGoal(cluster.root).split("\n")[0].slice(0, 56) ||
              cluster.root.id;
            return (
              <section
                key={cluster.id}
                className={cn(
                  "topo-cluster",
                  cluster.isLive && "is-live",
                  `tone-${tone}`,
                )}
                style={{
                  left: `${cluster.x}px`,
                  top: `${cluster.y}px`,
                  width: `${cluster.width}px`,
                  height: `${cluster.height}px`,
                }}
              >
                <header
                  data-topo-interactive
                  title="拖拽标题栏可整组移动该团队拓扑簇"
                  onPointerDown={(ev) => startClusterDrag(ev, cluster.id)}
                  className="topo-cluster-head"
                >
                  <StatusDot status={cluster.rollup.effectiveStatus} />
                  <span className="min-w-0 flex-1 truncate text-[12px] font-semibold text-[var(--foreground)]">
                    {title}
                  </span>
                  <span className="shrink-0 font-mono text-[10px] text-[var(--subtle-foreground)] tabular">
                    {cluster.rollup.projectName} · {cluster.rollup.totalAgents}{" "}
                    Agent · {cluster.rollup.totalTurns} 轮调度
                    {cluster.rollup.tasksTotal > 0
                      ? ` · 任务 ${cluster.rollup.tasksDone}/${cluster.rollup.tasksTotal}`
                      : ""}
                    {cluster.rollup.peerMailCount > 0
                      ? ` · ${cluster.rollup.peerMailCount} 通信`
                      : ""}
                    {cluster.rollup.totalCostUsd > 0
                      ? ` · $${cluster.rollup.totalCostUsd.toFixed(2)}`
                      : ""}
                  </span>
                </header>
              </section>
            );
          })}

          {/* 2. Sandbox Isolation Domain Zones (Spatial DAG Mode) */}
          {culledSandboxZones.map((sz) => (
            <div
              key={sz.id}
              style={{
                left: `${sz.x}px`,
                top: `${sz.y}px`,
                width: `${sz.width}px`,
                height: `${sz.height}px`,
              }}
              className="topo-sandbox-zone"
            >
              <span className="topo-sandbox-label font-mono">{sz.label}</span>
            </div>
          ))}

          {/* 3. Temporal Swimlane Rows (Swimlane Mode) */}
          {culledSwimlanes.map((lane) => {
            const laneLive = isActivelyRunningStatus(lane.status);
            return (
              <div
                key={lane.id}
                style={{
                  left: `${lane.x}px`,
                  top: `${lane.y}px`,
                  width: `${lane.width}px`,
                  height: `${lane.height}px`,
                }}
                className={cn("topo-swimlane", laneLive && "is-live")}
              >
                <div className="topo-swimlane-head">
                  <div className="flex items-center justify-between gap-1.5">
                    <span className="inline-flex items-center gap-1.5 font-mono text-[9.5px] font-semibold text-[var(--subtle-foreground)]">
                      {laneLive && <LivePingDot />}
                      {lane.roleLabel}
                    </span>
                    <Badge tone={laneLive ? "green" : statusTone(lane.status)} mono>
                      {statusLabel(lane.status)}
                    </Badge>
                  </div>
                  <div className="truncate text-[12px] font-semibold text-[var(--foreground)]">
                    {lane.label}
                  </div>
                  <div className="truncate font-mono text-[9.5px] text-[var(--subtle-foreground)]">
                    sandbox: {lane.sandboxLabel}
                  </div>
                </div>
              </div>
            );
          })}

          {/* 4. Dynamic Multi-Plane SVG Edges */}
          <svg className="topo-edges-svg" overflow="visible" aria-hidden="true">
            <defs>
              <marker
                id="topo-arrow-purple"
                viewBox="0 0 10 10"
                refX="7"
                refY="5"
                markerWidth="5"
                markerHeight="5"
                orient="auto-start-reverse"
              >
                <path d="M 0 1.5 L 8 5 L 0 8.5 z" fill="var(--purple)" />
              </marker>
              <marker
                id="topo-arrow-amber"
                viewBox="0 0 10 10"
                refX="7"
                refY="5"
                markerWidth="5"
                markerHeight="5"
                orient="auto-start-reverse"
              >
                <path d="M 0 1.5 L 8 5 L 0 8.5 z" fill="var(--amber)" />
              </marker>
            </defs>
            {renderedEdges.map(({ edge, geom, highlighted, dimmed }) => (
              <path
                key={edge.id}
                d={geom.d}
                markerEnd={
                  edge.kind === "peer_mail" || edge.kind === "causal_wake"
                    ? "url(#topo-arrow-purple)"
                    : edge.kind === "task_dep"
                      ? "url(#topo-arrow-amber)"
                      : undefined
                }
                markerStart={
                  edge.kind === "peer_mail" && edge.bidirectional
                    ? "url(#topo-arrow-purple)"
                    : undefined
                }
                className={cn(
                  "topo-edge",
                  `kind-${edge.kind}`,
                  `tone-${edge.tone}`,
                  edge.animated && "is-animated",
                  highlighted && "is-highlighted",
                  dimmed && "is-dimmed",
                )}
              />
            ))}
          </svg>

          {/* 5. Clickable Midpoint Edge Pills */}
          {renderedEdges.map(({ edge, geom, dimmed }) => {
            if (!edge.label) return null;
            return (
              <button
                key={`pill:${edge.id}`}
                type="button"
                data-topo-interactive
                data-topo-edge-pill={edge.id}
                onPointerDown={(e) => e.stopPropagation()}
                onClick={(e) => handleEdgePillClick(e, edge)}
                style={{ left: `${geom.midX}px`, top: `${geom.midY}px` }}
                className={cn(
                  "topo-edge-pill font-mono tabular",
                  edge.kind === "task_dep" &&
                    "border-[var(--amber-border)] text-[var(--amber)]",
                  edge.kind === "lifeline" &&
                    "border-[var(--border)] text-[var(--subtle-foreground)]",
                  dimmed && "opacity-25",
                )}
              >
                {edge.kind === "peer_mail" || edge.kind === "causal_wake" ? (
                  <ArrowLeftRight className="h-2.5 w-2.5 text-[var(--purple)]" />
                ) : null}
                <span>{edge.label}</span>
              </button>
            );
          })}

          {/* 6. Interactive Nodes (Agents, First-Class Task DAG Cards, Convergence Gates, Swimlane Turn Blocks) */}
          {culledNodes.map((node) => {
            const dimmed =
              Boolean(connectedSet) && !connectedSet!.has(node.id);
            const isSelected =
              inspectedNodeId === node.id ||
              ((node.kind === "lead" || node.kind === "peer") &&
                selectedRunId === node.id);

            // A) First-Class Shared Task DAG Node (`kind === "task"`)
            if (node.kind === "task" && node.task) {
              const task = node.task;
              const taskRunning = task.status === "in_progress";
              const ownerLabel = task.owner_run_id
                ? runLabelMap.get(task.owner_run_id) || task.owner_run_id
                : task.assignee
                  ? `指派:${task.assignee}`
                  : "待自认领";
              const taskTone =
                task.status === "done"
                  ? "green"
                  : taskRunning
                    ? "green"
                    : task.status === "failed"
                      ? "red"
                      : "neutral";
              return (
                <article
                  key={node.id}
                  data-topo-interactive
                  data-topo-node={node.id}
                  data-topo-kind="task"
                  onPointerDown={(ev) => startNodeDrag(ev, node.id)}
                  onPointerEnter={() => setHoveredNodeId(node.id)}
                  onPointerLeave={() => setHoveredNodeId(null)}
                  onClick={() => handleNodeClick(node)}
                  style={{
                    left: `${node.x}px`,
                    top: `${node.y}px`,
                    width: `${node.width}px`,
                    minHeight: `${node.height}px`,
                  }}
                  className={cn(
                    "topo-node is-task",
                    taskRunning && "is-running",
                    `tone-${taskTone}`,
                    isSelected && "is-selected",
                    dimmed && "is-dimmed",
                  )}
                >
                  <div className="flex items-center justify-between gap-1.5">
                    <span className="inline-flex items-center gap-1 font-mono text-[9.5px] font-semibold text-[var(--blue)]">
                      {taskRunning ? (
                        <LivePingDot />
                      ) : (
                        <ListTodo className="h-3 w-3" />
                      )}
                      TASK · {task.id.replace("task_", "")}
                    </span>
                    <Badge tone={taskTone} mono>
                      {task.status === "done"
                        ? "已完成"
                        : taskRunning
                          ? "执行中"
                          : task.status === "failed"
                            ? "失败"
                            : "待认领"}
                    </Badge>
                  </div>
                  <div
                    className="line-clamp-2 text-[11.5px] font-medium leading-snug text-[var(--foreground)]"
                    title={task.title}
                  >
                    {task.title}
                  </div>
                  <div className="flex items-center justify-between gap-1 font-mono text-[9.5px] text-[var(--subtle-foreground)]">
                    <span className="truncate">@{ownerLabel}</span>
                    {task.blocked_by && task.blocked_by.length > 0 && (
                      <span className="shrink-0 text-[var(--amber)]">
                        前置 {task.blocked_by.length} 项
                      </span>
                    )}
                  </div>
                </article>
              );
            }

            // B) Quiescence Gate, Safety Guard & Deliverable Hub (`kind === "convergence"`)
            if (node.kind === "convergence") {
              const root = node.run!;
              const converged =
                isTerminalStatus(root.status) && root.status === "done";
              return (
                <article
                  key={node.id}
                  data-topo-interactive
                  data-topo-node={node.id}
                  data-topo-kind="convergence"
                  onPointerDown={(ev) => startNodeDrag(ev, node.id)}
                  onPointerEnter={() => setHoveredNodeId(node.id)}
                  onPointerLeave={() => setHoveredNodeId(null)}
                  onClick={() => handleNodeClick(node)}
                  style={{
                    left: `${node.x}px`,
                    top: `${node.y}px`,
                    width: `${node.width}px`,
                    minHeight: `${node.height}px`,
                  }}
                  className={cn(
                    "topo-node is-convergence",
                    converged && "is-converged",
                    isSelected && "is-selected",
                    dimmed && "is-dimmed",
                  )}
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="inline-flex items-center gap-1.5 font-mono text-[9.5px] font-semibold tracking-wider text-[var(--muted-foreground)]">
                      <ShieldCheck className="h-3.5 w-3.5 text-[var(--green)]" />
                      QUIESCENCE & GUARD
                    </span>
                    <Badge tone={converged ? "green" : "amber"} mono>
                      {converged ? "静默已收敛" : "等待静默"}
                    </Badge>
                  </div>

                  <div className="space-y-1 text-[10.5px] text-[var(--muted-foreground)]">
                    <div className="flex items-center justify-between font-mono tabular">
                      <span>信箱与黑板</span>
                      <strong className="text-[var(--foreground)]">
                        {node.rollup.postsCount} 条
                        {node.rollup.noWakeCount > 0
                          ? ` (${node.rollup.noWakeCount} 静默)`
                          : ""}
                      </strong>
                    </div>
                    <div className="flex items-center justify-between font-mono tabular">
                      <span>共享任务 DAG</span>
                      <strong className="text-[var(--foreground)]">
                        {node.rollup.tasksDone}/{node.rollup.tasksTotal} 完成
                      </strong>
                    </div>
                    <div className="flex items-center justify-between font-mono tabular">
                      <span>Auto 安全门禁</span>
                      <span
                        className={
                          node.rollup.deniedApprovalsCount > 0
                            ? "text-[var(--red)]"
                            : "text-[var(--green)]"
                        }
                      >
                        {node.rollup.deniedApprovalsCount > 0
                          ? `拦截 ${node.rollup.deniedApprovalsCount} 次越界`
                          : "主干零污染"}
                      </span>
                    </div>
                  </div>

                  {node.rollup.hasDecision && (
                    <div className="rounded bg-[var(--green-bg)] px-2 py-0.5 font-mono text-[9.5px] text-[var(--green)]">
                      ✓ 自治决策已归档 STATE.md
                    </div>
                  )}

                  <div className="flex items-center justify-between font-mono text-[9.5px] text-[var(--subtle-foreground)]">
                    <span>
                      {node.rollup.doneAgents}/{node.rollup.totalAgents} 节点终态
                    </span>
                    {root.branch_name && root.worktree_path ? (
                      <span className="truncate text-[var(--green)]">
                        {root.branch_name}
                      </span>
                    ) : (
                      <span>空沙盒已回收</span>
                    )}
                  </div>
                </article>
              );
            }

            // C) Swimlane Scheduled Turn Block (`kind === "turn"`)
            if (node.kind === "turn" && node.run && node.turn) {
              const run = node.run;
              const turn = node.turn;
              const chip = node.turnChips?.[0];
              const isLastTurn =
                (run.turns?.length || 1) === (turn.seq || 1);
              const isRunningNow =
                isLastTurn &&
                !turn.finished_at &&
                (run.status === "running" ||
                  run.status === "claimed" ||
                  run.status === "verifying");
              const tone = isRunningNow
                ? "green"
                : chip?.trigger === "mailbox"
                  ? "purple"
                  : chip?.trigger === "quiesced"
                    ? "green"
                    : chip?.trigger === "task"
                      ? "blue"
                      : "neutral";
              return (
                <article
                  key={node.id}
                  data-topo-interactive
                  data-topo-node={node.id}
                  data-topo-kind="turn"
                  onPointerDown={(ev) => startNodeDrag(ev, node.id)}
                  onPointerEnter={() => setHoveredNodeId(node.id)}
                  onPointerLeave={() => setHoveredNodeId(null)}
                  onClick={() => handleNodeClick(node)}
                  onDoubleClick={(ev) => handleNodeDoubleClick(ev, node)}
                  style={{
                    left: `${node.x}px`,
                    top: `${node.y}px`,
                    width: `${node.width}px`,
                    minHeight: `${node.height}px`,
                  }}
                  className={cn(
                    "topo-node is-turn",
                    isRunningNow && "is-running",
                    `tone-${tone}`,
                    isSelected && "is-selected",
                    dimmed && "is-dimmed",
                  )}
                >
                  <div className="flex items-center justify-between gap-1">
                    <span className="inline-flex items-center gap-1.5">
                      {isRunningNow && <LivePingDot />}
                      <Badge tone={tone} mono>
                        {chip?.label || `Turn #${turn.seq}`}
                      </Badge>
                    </span>
                    <span
                      className={cn(
                        "font-mono text-[9.5px] tabular",
                        isRunningNow
                          ? "font-medium text-[var(--green)]"
                          : "text-[var(--subtle-foreground)]",
                      )}
                    >
                      {turn.duration_ms
                        ? fmtDur(turn.duration_ms)
                        : isRunningNow
                          ? fmtDur(
                              Math.max(
                                1000,
                                nowMs -
                                  new Date(
                                    turn.created_at || run.updated_at,
                                  ).getTime(),
                              ),
                            ) || "运行中"
                          : ""}
                    </span>
                  </div>
                  <p className="line-clamp-2 text-[10.5px] leading-snug text-[var(--muted-foreground)]">
                    {cleanSnippet(turn.output || turn.prompt, 84)}
                  </p>
                  <div className="flex items-center justify-between font-mono text-[9px] text-[var(--subtle-foreground)] tabular">
                    <span>by {turn.created_by || "human"}</span>
                    {turn.cost_usd ? (
                      <span>${turn.cost_usd.toFixed(2)}</span>
                    ) : null}
                  </div>
                </article>
              );
            }

            // D) Lead / Persistent Teammate Actor Card (`kind === "lead" | "peer"`)
            const run = node.run!;
            const isLead = node.kind === "lead";
            const isActivelyRunning = isActivelyRunningStatus(run.status);
            const tone = isActivelyRunning ? "green" : statusTone(run.status);
            const title = isLead
              ? run.label || runRootGoal(run).split("\n")[0] || run.id
              : run.label || run.id;
            const liveLine = isActivelyRunning
              ? liveHeadlines[run.id] ||
                (run.status === "verifying"
                  ? "正在执行自动验收门禁..."
                  : "正在推理与调度工具...")
              : "";
            const elapsedMs = liveElapsedMs(run, nowMs);
            const runTokens =
              (run.input_tokens || 0) + (run.output_tokens || 0);
            const peerCount = Math.max(0, node.rollup.totalAgents - 1);
            const donePeers = Math.max(
              0,
              node.rollup.doneAgents - (run.status === "done" ? 1 : 0),
            );
            const chips = node.turnChips || [];

            return (
              <article
                key={node.id}
                data-topo-interactive
                data-topo-node={node.id}
                data-topo-kind={node.kind}
                onPointerDown={(ev) => startNodeDrag(ev, node.id)}
                onPointerEnter={() => setHoveredNodeId(node.id)}
                onPointerLeave={() => setHoveredNodeId(null)}
                onClick={() => handleNodeClick(node)}
                onDoubleClick={(ev) => handleNodeDoubleClick(ev, node)}
                style={{
                  left: `${node.x}px`,
                  top: `${node.y}px`,
                  width: `${node.width}px`,
                  minHeight: `${node.height}px`,
                }}
                className={cn(
                  "topo-node",
                  isLead && "is-lead",
                  isActivelyRunning && "is-running",
                  `tone-${tone}`,
                  isSelected && "is-selected",
                  dimmed && "is-dimmed",
                )}
              >
                <div className="flex items-center justify-between gap-1.5">
                  <div className="flex min-w-0 items-center gap-1.5">
                    {isActivelyRunning && (
                      <LivePingDot
                        tone={run.status === "verifying" ? "amber" : "green"}
                      />
                    )}
                    <Badge tone={tone} mono>
                      {statusLabel(run.status)}
                    </Badge>
                    {isLead && peerCount > 0 ? (
                      <Badge
                        tone={
                          node.rollup.runningAgents > 0 ? "green" : "neutral"
                        }
                        mono
                      >
                        <GitBranch className="h-2.5 w-2.5" />
                        {donePeers}/{peerCount}
                      </Badge>
                    ) : !isLead ? (
                      <span className="font-mono text-[9.5px] text-[var(--subtle-foreground)]">
                        {run.sandbox_mode === "readonly" ? "只读" : `d${node.depth}`}
                      </span>
                    ) : null}
                  </div>
                  <span className="inline-flex shrink-0 items-center gap-1 font-mono text-[10px] text-[var(--subtle-foreground)]">
                    <Bot className="h-3 w-3" />
                    {run.agent_cli || "claude"}
                  </span>
                </div>

                <div
                  className="truncate text-[12.5px] font-semibold text-[var(--foreground)]"
                  title={`${title} (${run.id})`}
                >
                  {title}
                </div>

                {/* Inline Multi-Turn Wakeup Lifecycle Track */}
                {chips.length > 0 && (
                  <div className="flex flex-wrap items-center gap-1">
                    {chips.slice(0, 4).map((c) => {
                      const isCurrentActiveChip =
                        isActivelyRunning && c.seq === chips[chips.length - 1].seq;
                      return (
                        <span
                          key={c.seq}
                          className={cn(
                            "rounded px-1.5 py-0.5 font-mono text-[9px] leading-none",
                            isCurrentActiveChip
                              ? "border border-[var(--green-border)] bg-[var(--green-bg)] font-semibold text-[var(--green)]"
                              : c.trigger === "mailbox"
                                ? "bg-[var(--purple-bg)] text-[var(--purple)]"
                                : c.trigger === "quiesced"
                                  ? "bg-[var(--green-bg)] text-[var(--green)]"
                                  : c.trigger === "task"
                                    ? "bg-[var(--blue-bg)] text-[var(--blue)]"
                                    : "bg-[var(--surface)] text-[var(--subtle-foreground)]",
                          )}
                        >
                          {c.label}
                        </span>
                      );
                    })}
                    {chips.length > 4 && (
                      <span
                        className={cn(
                          "font-mono text-[9px]",
                          isActivelyRunning
                            ? "font-semibold text-[var(--green)]"
                            : "text-[var(--subtle-foreground)]",
                        )}
                      >
                        +{chips.length - 4}轮
                      </span>
                    )}
                  </div>
                )}

                {/* Live Tool Call Strip (with sweep sheen + micro activity equalizer) or Snippet */}
                {isActivelyRunning ? (
                  <div
                    data-testid={`live-tool-strip-${run.id}`}
                    className="nova-live-tool-bar flex items-center gap-1.5 rounded-[5px] border px-2 py-1 font-mono text-[10px] text-[var(--foreground)]"
                    title={liveLine}
                  >
                    <LiveWaveBars />
                    <span className="relative z-10 truncate">{liveLine}</span>
                  </div>
                ) : (
                  <p className="line-clamp-2 text-[10.5px] leading-[1.38] text-[var(--muted-foreground)]">
                    {cleanSnippet(
                      (run.turns && run.turns.length > 0
                        ? run.turns[run.turns.length - 1].output
                        : "") ||
                        run.output ||
                        runRootGoal(run),
                    )}
                  </p>
                )}

                <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 font-mono text-[9.5px] text-[var(--subtle-foreground)] tabular">
                  <span
                    className={cn(
                      "inline-flex items-center gap-1",
                      isActivelyRunning && "font-medium text-[var(--green)]",
                    )}
                  >
                    <Clock3 className="h-2.5 w-2.5" />
                    {elapsedMs > 0
                      ? fmtDur(elapsedMs)
                      : relTime(run.updated_at)}
                  </span>
                  <span className="inline-flex items-center gap-1">
                    <FolderGit2 className="h-2.5 w-2.5" />
                    {node.projectName.slice(0, 14)}
                  </span>
                  {(runTokens > 0 || run.cost_usd > 0) && (
                    <span className="inline-flex items-center gap-1">
                      <Coins className="h-2.5 w-2.5" />
                      {runTokens > 0 ? `${fmtTok(runTokens)} · ` : ""}$
                      {run.cost_usd.toFixed(2)}
                    </span>
                  )}
                </div>
              </article>
            );
          })}
        </div>
      )}

      {/* Slide-Over Inspector Drawer (Works for Agent Nodes, Task Nodes, Turn Blocks, Convergence Gate, AND Clicked Edge Pills!) */}
      {(inspectedNode || inspectedEdge) && (
        <aside
          data-topo-interactive
          data-topo-drawer-scroll
          data-testid="topology-inspector-drawer"
          onPointerDown={(e) => e.stopPropagation()}
          className="absolute top-14 right-3.5 bottom-14 z-30 flex w-[368px] flex-col overflow-hidden rounded-xl border border-[var(--border-strong)] bg-[var(--surface-elevated)]/96 shadow-[0_16px_48px_rgba(0,0,0,0.48)] backdrop-blur-xl"
        >
          <div className="flex items-center justify-between gap-2 border-b border-[var(--border)] px-3.5 py-2.5">
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-1.5">
                <Badge
                  tone={
                    inspectedEdge
                      ? "purple"
                      : inspectedNode?.kind === "convergence"
                        ? "amber"
                        : inspectedNode?.kind === "task"
                          ? "blue"
                          : inspectedNode?.kind === "turn"
                            ? "purple"
                            : statusTone(inspectedNode!.run!.status)
                  }
                  mono
                >
                  {inspectedEdge
                    ? "EDGE PROTOCOL"
                    : inspectedNode?.kind === "convergence"
                      ? "QUIESCENCE & GUARD"
                      : inspectedNode?.kind === "task"
                        ? "TASK DAG NODE"
                        : inspectedNode?.kind === "turn"
                          ? `TURN #${inspectedNode.turn?.seq || 1}`
                          : inspectedNode?.kind === "lead"
                            ? "TEAM LEAD"
                            : "TEAMMATE"}
                </Badge>
                <span className="truncate font-mono text-[10.5px] text-[var(--subtle-foreground)]">
                  {inspectedEdge
                    ? inspectedEdge.label
                    : inspectedNode?.task?.id || inspectedNode?.run?.id}
                </span>
              </div>
              <div className="mt-0.5 truncate text-[13px] font-semibold">
                {inspectedEdge
                  ? `${runLabelMap.get(inspectedEdge.fromId) || inspectedEdge.fromId} ⇄ ${runLabelMap.get(inspectedEdge.toId) || inspectedEdge.toId}`
                  : inspectedNode?.kind === "task"
                    ? inspectedNode.task?.title
                    : inspectedNode?.kind === "convergence"
                      ? `${inspectedNode.projectName} · 静默收敛与门禁审计`
                      : inspectedNode?.run?.label ||
                        runRootGoal(inspectedNode?.run).split("\n")[0]}
              </div>
            </div>
            <div className="flex shrink-0 items-center gap-1">
              {inspectedNode?.run && (
                <Button
                  variant="secondary"
                  size="xs"
                  onClick={() => {
                    selectRun(inspectedNode.run!.id);
                    setViewMode("workspace");
                  }}
                >
                  工作台对话
                  <ArrowUpRight className="h-3 w-3" />
                </Button>
              )}
              <button
                type="button"
                aria-label="关闭节点详情"
                onClick={() => {
                  setInspectedNodeId(null);
                  setInspectedEdgeId(null);
                }}
                className="cursor-pointer rounded p-1 text-[var(--subtle-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
          </div>

          <div
            data-topo-drawer-scroll
            className="min-h-0 flex-1 space-y-3 overflow-y-auto px-3.5 py-3"
          >
            {/* Edge Pair Inspection */}
            {inspectedEdge && (
              <div className="space-y-2">
                <div className="text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                  双向质询与唤醒报文记录
                </div>
                {(() => {
                  const pair = inspectedEdge.pairRunIds;
                  const posts = overview.posts.filter((p) => {
                    if (pair) {
                      return (
                        (p.from_run === pair[0] && p.to_run === pair[1]) ||
                        (p.from_run === pair[1] && p.to_run === pair[0])
                      );
                    }
                    return p.root_run_id === inspectedEdge.clusterId;
                  });
                  return posts.length === 0 ? (
                    <p className="text-[11.5px] text-[var(--subtle-foreground)]">
                      调度边（{inspectedEdge.kind}）
                    </p>
                  ) : (
                    posts.map((p) => (
                      <div
                        key={p.seq}
                        className="rounded-md border border-[var(--border)] bg-[var(--surface)] p-2.5 text-[11px]"
                      >
                        <div className="mb-1 flex flex-wrap items-center gap-1 font-mono text-[9.5px] text-[var(--subtle-foreground)]">
                          <span>#{p.seq}</span>
                          <Badge
                            tone={
                              p.no_wake
                                ? "neutral"
                                : p.kind === "critique"
                                  ? "amber"
                                  : "purple"
                            }
                            mono
                          >
                            {p.kind}
                            {p.no_wake ? " · 静默" : " · ⚡唤醒"}
                          </Badge>
                          <span className="text-[var(--foreground)]">
                            {runLabelMap.get(p.from_run) || p.from_run} →{" "}
                            {runLabelMap.get(p.to_run || "") || p.to_run}
                          </span>
                        </div>
                        <div className="whitespace-pre-wrap break-words text-[var(--muted-foreground)]">
                          {p.body}
                        </div>
                      </div>
                    ))
                  );
                })()}
              </div>
            )}

            {/* Turn Block Specific Wakeup Trigger & Output */}
            {inspectedNode?.kind === "turn" && inspectedNode.turn && (
              <div className="space-y-2.5">
                <div className="space-y-1">
                  <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                    <Zap className="h-3 w-3 text-[var(--purple)]" />
                    唤醒触发原因与输入 ({inspectedNode.turn.created_by || "human"})
                  </div>
                  <div className="max-h-40 overflow-y-auto whitespace-pre-wrap break-words rounded-md border border-[var(--border)] bg-[var(--code-bg)] p-2.5 font-mono text-[10.5px] text-[var(--muted-foreground)]">
                    {inspectedNode.turn.prompt}
                  </div>
                </div>
                {inspectedNode.turn.output && (
                  <div className="space-y-1">
                    <div className="text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                      本轮产出
                    </div>
                    <div className="max-h-64 overflow-y-auto rounded-md border border-[var(--border)] bg-[var(--surface)] p-2.5">
                      <MarkdownView content={inspectedNode.turn.output} />
                    </div>
                  </div>
                )}
              </div>
            )}

            {/* Tasks Section */}
            {inspectedNode &&
              inspectedNode.kind !== "turn" &&
              (inspectedNode.kind === "convergence"
                ? inspectedNode.clusterTasks
                : inspectedNode.claimedTasks
              ).length > 0 && (
                <div className="space-y-1.5">
                  <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                    <ListTodo className="h-3 w-3 text-[var(--blue)]" />
                    {inspectedNode.kind === "convergence"
                      ? `共享任务依赖图 (${inspectedNode.rollup.tasksDone}/${inspectedNode.rollup.tasksTotal})`
                      : inspectedNode.kind === "task"
                        ? "任务节点契约与执行结果"
                        : "认领与指派任务"}
                  </div>
                  {(inspectedNode.kind === "convergence"
                    ? inspectedNode.clusterTasks
                    : inspectedNode.claimedTasks
                  ).map((t) => (
                    <div
                      key={t.id}
                      className="rounded-md border border-[var(--border)] bg-[var(--surface)] px-2.5 py-2 text-[11px]"
                    >
                      <div className="flex items-center justify-between gap-1.5">
                        <span className="font-medium text-[var(--foreground)]">
                          {t.title}
                        </span>
                        <Badge
                          tone={
                            t.status === "done"
                              ? "green"
                              : t.status === "in_progress"
                                ? "blue"
                                : t.status === "failed"
                                  ? "red"
                                  : "neutral"
                          }
                          mono
                        >
                          {t.status}
                        </Badge>
                      </div>
                      <div className="mt-1 flex flex-wrap gap-1.5 font-mono text-[10px] text-[var(--subtle-foreground)]">
                        <span>{t.id}</span>
                        {t.owner_run_id && (
                          <span>
                            · @{runLabelMap.get(t.owner_run_id) || t.owner_run_id}
                          </span>
                        )}
                        {t.assignee && <span>· 指派:{t.assignee}</span>}
                        {t.blocked_by && t.blocked_by.length > 0 && (
                          <span className="text-[var(--amber)]">
                            · 依赖 {t.blocked_by.join(", ")}
                          </span>
                        )}
                      </div>
                      {t.result && (
                        <div className="mt-1.5 whitespace-pre-wrap break-words rounded bg-[var(--code-bg)] px-2 py-1.5 font-mono text-[10px] text-[var(--muted-foreground)]">
                          {t.result}
                        </div>
                      )}
                    </div>
                  ))}
                </div>
              )}

            {/* Safety & Auto-Approval Audit inside Convergence Drawer */}
            {inspectedNode?.approvals && inspectedNode.approvals.length > 0 && (
              <div className="space-y-1.5">
                <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                  <ShieldCheck className="h-3 w-3 text-[var(--green)]" />
                  安全门禁与 Auto 审批审计 ({inspectedNode.approvals.length})
                </div>
                {inspectedNode.approvals.map((apr) => (
                  <ApprovalCard
                    key={apr.id}
                    approval={apr}
                    compact
                    onDecided={onRefresh}
                  />
                ))}
              </div>
            )}

            {/* Peer-to-Peer Mailbox Log */}
            {inspectedNode &&
              inspectedNode.kind !== "turn" &&
              inspectedNode.kind !== "task" &&
              (() => {
                const relatedPosts =
                  inspectedNode.kind === "convergence"
                    ? inspectedNode.clusterPosts
                    : inspectedNode.clusterPosts.filter(
                        (p) =>
                          p.from_run === inspectedNode.id ||
                          p.to_run === inspectedNode.id ||
                          p.to_run === "*",
                      );
                if (relatedPosts.length === 0) return null;
                return (
                  <div className="space-y-1.5">
                    <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                      <Mail className="h-3 w-3 text-[var(--purple)]" />
                      点对点通信与决策流 ({relatedPosts.length})
                    </div>
                    <div className="space-y-1.5">
                      {relatedPosts.slice(-8).map((p) => (
                        <div
                          key={p.seq}
                          className="rounded-md border border-[var(--border)] bg-[var(--surface)] px-2.5 py-2 text-[11px]"
                        >
                          <div className="mb-1 flex flex-wrap items-center gap-1 font-mono text-[9.5px] text-[var(--subtle-foreground)]">
                            <span>#{p.seq}</span>
                            <Badge
                              tone={
                                p.kind === "decision"
                                  ? "green"
                                  : p.no_wake
                                    ? "neutral"
                                    : p.kind === "critique"
                                      ? "amber"
                                      : "purple"
                              }
                              mono
                            >
                              {p.kind || "msg"}
                              {p.no_wake ? "·静默" : ""}
                            </Badge>
                            <span className="text-[var(--foreground)]">
                              {runLabelMap.get(p.from_run) || p.from_run}
                            </span>
                            {p.to_run && (
                              <>
                                <span>→</span>
                                <span className="text-[var(--foreground)]">
                                  {p.to_run === "*"
                                    ? "ALL"
                                    : runLabelMap.get(p.to_run) || p.to_run}
                                </span>
                              </>
                            )}
                          </div>
                          <div className="line-clamp-4 whitespace-pre-wrap break-words text-[var(--muted-foreground)]">
                            {p.body}
                          </div>
                        </div>
                      ))}
                    </div>
                  </div>
                );
              })()}

            {/* Agent Output Preview */}
            {inspectedNode &&
              (inspectedNode.kind === "lead" ||
                inspectedNode.kind === "peer") &&
              inspectedNode.run?.output && (
                <div className="space-y-1.5">
                  <div className="text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                    最新输出摘要
                  </div>
                  <div className="max-h-56 overflow-y-auto rounded-md border border-[var(--border)] bg-[var(--surface)] p-2.5">
                    <MarkdownView
                      content={inspectedNode.run.output.slice(0, 2400)}
                    />
                  </div>
                </div>
              )}
          </div>

          {inspectedNode?.run && (
            <form
              onSubmit={handleQuickSend}
              className="flex items-center gap-1.5 border-t border-[var(--border)] bg-[var(--surface)] p-2.5"
            >
              <Input
                value={quickMessage}
                onChange={(e) => setQuickMessage(e.target.value)}
                placeholder={
                  inspectedNode.kind === "convergence" ||
                  inspectedNode.kind === "task"
                    ? "向全队广播指令或事实..."
                    : `直接向 ${inspectedNode.run.label || inspectedNode.run.id} 发信或纠偏...`
                }
                className="flex-1 text-[11.5px]"
              />
              <Button
                type="submit"
                variant="primary"
                size="xs"
                disabled={sendingQuick || !quickMessage.trim()}
              >
                <Send className="h-3 w-3" />
                发送
              </Button>
            </form>
          )}
        </aside>
      )}

      {/* Bottom-Left Multi-Plane Legend */}
      <div
        data-topo-interactive
        onPointerDown={(e) => e.stopPropagation()}
        className="absolute bottom-3.5 left-3.5 z-20 hidden items-center gap-3 rounded-full border border-[var(--border)] bg-[var(--surface-elevated)]/90 px-3 py-1.5 font-mono text-[10px] text-[var(--muted-foreground)] shadow-lg backdrop-blur-md sm:inline-flex"
      >
        <span className="inline-flex items-center gap-1.5">
          <span className="h-0.5 w-3.5 rounded bg-[var(--green)]" />
          Actor 派生
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="h-0.5 w-3.5 border-t-2 border-dashed border-[var(--purple)]" />
          质询唤醒弧
        </span>
        {visualMode === "dag" ? (
          <>
            <span className="inline-flex items-center gap-1.5">
              <span className="h-0.5 w-3.5 rounded bg-[var(--blue)]" />
              任务认领
            </span>
            <span className="inline-flex items-center gap-1.5">
              <span className="h-0.5 w-3.5 rounded bg-[var(--amber)]" />
              blocked_by 依赖门
            </span>
          </>
        ) : (
          <span className="inline-flex items-center gap-1.5">
            <span className="h-0.5 w-3.5 border-t border-dashed border-[var(--subtle-foreground)]" />
            Idle 待命生命线
          </span>
        )}
      </div>

      {/* Bottom-Right Minimap */}
      {showMinimap && minimap && !inspectedNode && !inspectedEdge && (
        <div
          data-topo-interactive
          data-testid="topology-minimap"
          onPointerDown={(e) => e.stopPropagation()}
          className="absolute right-3.5 bottom-14 z-20 cursor-crosshair overflow-hidden rounded-xl border border-[var(--border-strong)] bg-[var(--surface-elevated)]/90 shadow-xl backdrop-blur-md"
        >
          <svg
            width={MINIMAP_W}
            height={MINIMAP_H}
            onPointerDown={handleMinimapClick}
          >
            {graph.clusters.map((c) => (
              <rect
                key={c.id}
                x={minimap.toMiniX(c.x)}
                y={minimap.toMiniY(c.y)}
                width={Math.max(4, c.width * minimap.ratio)}
                height={Math.max(4, c.height * minimap.ratio)}
                rx={3}
                fill="color-mix(in srgb, var(--border) 60%, transparent)"
                stroke="var(--border-strong)"
                strokeWidth={0.7}
              />
            ))}
            {graph.nodes.map((n) => {
              const fill =
                n.kind === "convergence"
                  ? "var(--amber)"
                  : n.kind === "task"
                    ? "var(--blue)"
                    : n.run?.status === "running"
                      ? "var(--green)"
                      : n.run?.status === "idle"
                        ? "var(--purple)"
                        : "var(--muted-foreground)";
              return (
                <rect
                  key={n.id}
                  x={minimap.toMiniX(n.x)}
                  y={minimap.toMiniY(n.y)}
                  width={Math.max(3, n.width * minimap.ratio)}
                  height={Math.max(2, n.height * minimap.ratio)}
                  rx={1.5}
                  fill={fill}
                />
              );
            })}
            <rect
              x={minimap.viewRect.x}
              y={minimap.viewRect.y}
              width={minimap.viewRect.w}
              height={minimap.viewRect.h}
              rx={2}
              fill="color-mix(in srgb, var(--blue) 16%, transparent)"
              stroke="var(--blue)"
              strokeWidth={1.2}
            />
          </svg>
        </div>
      )}

      {/* Bottom-Right Zoom / Fit / Map / Auto HUD */}
      <div
        data-topo-interactive
        onPointerDown={(e) => e.stopPropagation()}
        className="absolute right-3.5 bottom-3.5 z-20 inline-flex h-8.5 items-center gap-0.5 rounded-full border border-[var(--border-strong)] bg-[var(--surface-elevated)]/94 px-1.5 shadow-xl backdrop-blur-md"
      >
        <button
          type="button"
          aria-label="缩小画布"
          onClick={() => zoomBy(0.84)}
          className="grid h-6.5 w-6.5 cursor-pointer place-items-center rounded-full text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
        >
          <Minus className="h-3.5 w-3.5" />
        </button>
        <button
          type="button"
          aria-label="重置缩放为 100%"
          onClick={() => setViewport((prev) => ({ ...prev, scale: 1 }))}
          className="h-6.5 min-w-[44px] cursor-pointer rounded-full px-1.5 font-mono text-[10.5px] font-medium text-[var(--foreground)] tabular hover:bg-[var(--surface-hover)]"
        >
          {zoomPercent}%
        </button>
        <button
          type="button"
          aria-label="放大画布"
          onClick={() => zoomBy(1.18)}
          className="grid h-6.5 w-6.5 cursor-pointer place-items-center rounded-full text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
        >
          <Plus className="h-3.5 w-3.5" />
        </button>
        <span className="mx-1 h-3.5 w-px bg-[var(--border-strong)]" />
        <button
          type="button"
          title="自适应居中 (双击空白处也可触发)"
          onClick={fitView}
          className="inline-flex h-6.5 cursor-pointer items-center gap-1 rounded-full px-2 text-[11px] font-medium text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
        >
          <Maximize2 className="h-3 w-3" />
          Fit
        </button>
        <button
          type="button"
          title="显示/隐藏缩略导航图"
          onClick={() => setShowMinimap((v) => !v)}
          className={cn(
            "inline-flex h-6.5 cursor-pointer items-center gap-1 rounded-full px-2 text-[11px] font-medium transition-colors",
            showMinimap
              ? "bg-[var(--surface-hover)] text-[var(--foreground)]"
              : "text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]",
          )}
        >
          <MapIcon className="h-3 w-3" />
          Map
        </button>
        <button
          type="button"
          title="恢复自动拓扑排布"
          onClick={resetLayout}
          className={cn(
            "inline-flex h-6.5 cursor-pointer items-center gap-1 rounded-full px-2 text-[11px] font-medium transition-colors",
            hasManualOffsets
              ? "text-[var(--blue)] hover:bg-[var(--surface-hover)]"
              : "text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]",
          )}
        >
          <LayoutGrid className="h-3 w-3" />
          Auto
        </button>
      </div>
    </div>
  );
}
