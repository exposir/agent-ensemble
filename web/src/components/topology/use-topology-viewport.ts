// [INPUT]: 依赖 react（useCallback/useEffect/useRef/useState）与 ../../lib/topology-layout 视口拟合计算
// [OUTPUT]: 导出 useTopologyViewport 画布视口与延迟指针捕获拖拽 Hook
// [POS]: web/src/components/topology 的指针手势、触控板滚轮缩放、ResizeObserver 与节点/簇偏移状态引擎
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from "react";

import {
  type CanvasBounds,
  computeFitViewport,
  type PointOffset,
} from "../../lib/topology-layout";

const MIN_SCALE = 0.22;
const MAX_SCALE = 1.8;
const DRAG_THRESHOLD_PX = 6;

export interface ViewportTransform {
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

export function useTopologyViewport(
  bounds: CanvasBounds,
  clusterCount: number,
  autoFitKey: string,
) {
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
  const [isPanning, setIsPanning] = useState(false);

  const dragRef = useRef<DragSession | null>(null);
  const suppressClickNodeIdRef = useRef<string | null>(null);
  const viewportRef = useRef(viewport);
  viewportRef.current = viewport;
  const autoFitKeyRef = useRef<string | null>(null);

  const invalidateAutoFit = useCallback(() => {
    autoFitKeyRef.current = null;
  }, []);

  const fitView = useCallback(() => {
    const el = stageRef.current;
    const w = el?.clientWidth || stageSize.width;
    const h = el?.clientHeight || stageSize.height;
    setViewport(computeFitViewport(bounds, w, h));
  }, [bounds, stageSize.height, stageSize.width]);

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

  useEffect(() => {
    if (clusterCount === 0) return;
    if (autoFitKeyRef.current === autoFitKey) return;
    autoFitKeyRef.current = autoFitKey;
    const el = stageRef.current;
    const w = el?.clientWidth || stageSize.width;
    const h = el?.clientHeight || stageSize.height;
    setViewport(computeFitViewport(bounds, w, h));
  }, [autoFitKey, bounds, clusterCount, stageSize.height, stageSize.width]);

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

  return {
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
  };
}
