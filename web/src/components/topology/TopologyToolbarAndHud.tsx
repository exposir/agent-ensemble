// [INPUT]: 依赖 react、lucide-react、../../lib/topology-layout、../../lib/utils 与 ../ui/primitives
// [OUTPUT]: 导出 TopologyTopToolbar、TopologyEmptyState、TopologyBottomHud 及 computeMinimapModel 辅助函数
// [POS]: web/src/components/topology 的空间拓扑/时序泳道双模态控制栏、隐藏已完成开关、空状态卡片、图例、缩略导航图与缩放 HUD 层
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type { PointerEvent as ReactPointerEvent } from "react";
import {
  Activity,
  Eye,
  EyeOff,
  GanttChart,
  History,
  LayoutGrid,
  Map as MapIcon,
  Maximize2,
  Minus,
  Network,
  Plus,
  Sparkles,
} from "lucide-react";

import type {
  TopologyGraph,
  TopologyScope,
  TopologyVisualMode,
} from "../../lib/topology-layout";
import { cn, isActivelyRunningStatus } from "../../lib/utils";
import type { Run } from "../../types";
import { Button } from "../ui/primitives";

export const MINIMAP_W = 196;
export const MINIMAP_H = 124;

export interface MinimapModel {
  minX: number;
  minY: number;
  ratio: number;
  offsetX: number;
  offsetY: number;
  toMiniX: (wx: number) => number;
  toMiniY: (wy: number) => number;
  viewRect: { x: number; y: number; w: number; h: number };
}

export function computeMinimapModel(
  graph: TopologyGraph,
  viewport: { x: number; y: number; scale: number },
  stageSize: { width: number; height: number },
): MinimapModel | null {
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
}

export function TopologyTopToolbar({
  visualMode,
  effectiveScope,
  focusedRoot,
  selectedProjId,
  projectOnly,
  counts,
  showDispatchEdges,
  showPeerMailEdges,
  showTaskEdges,
  showConvergeEdges,
  hideCompleted,
  onSwitchVisualMode,
  onSwitchScope,
  onToggleDispatch,
  onTogglePeerMail,
  onToggleTask,
  onToggleConverge,
  onToggleProjectOnly,
  onToggleHideCompleted,
}: {
  visualMode: TopologyVisualMode;
  effectiveScope: TopologyScope;
  focusedRoot: Run | null;
  selectedProjId: string | null;
  projectOnly: boolean;
  counts: TopologyGraph["counts"];
  showDispatchEdges: boolean;
  showPeerMailEdges: boolean;
  showTaskEdges: boolean;
  showConvergeEdges: boolean;
  hideCompleted: boolean;
  onSwitchVisualMode: (next: TopologyVisualMode) => void;
  onSwitchScope: (next: TopologyScope) => void;
  onToggleDispatch: () => void;
  onTogglePeerMail: () => void;
  onToggleTask: () => void;
  onToggleConverge: () => void;
  onToggleProjectOnly: () => void;
  onToggleHideCompleted: () => void;
}) {
  return (
    <div
      data-topo-interactive
      onPointerDown={(e) => e.stopPropagation()}
      className="absolute top-3 left-3 z-20 flex flex-wrap items-center gap-2"
    >
      <div className="inline-flex items-center gap-0.5 rounded-full border border-[var(--border-strong)] bg-[var(--surface-elevated)]/94 p-1 shadow-[0_4px_16px_rgba(0,0,0,0.3)] backdrop-blur-md">
        <button
          type="button"
          onClick={() => onSwitchVisualMode("dag")}
          className={cn(
            "inline-flex h-6 cursor-pointer items-center gap-1.5 rounded-full px-2.5 text-[11px] font-medium transition-colors",
            visualMode === "dag"
              ? "bg-[var(--primary)] text-[var(--primary-foreground)]"
              : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
          )}
        >
          <Network className="h-3 w-3" />
          <span>空间拓扑</span>
        </button>
        <button
          type="button"
          onClick={() => onSwitchVisualMode("swimlane")}
          className={cn(
            "inline-flex h-6 cursor-pointer items-center gap-1.5 rounded-full px-2.5 text-[11px] font-medium transition-colors",
            visualMode === "swimlane"
              ? "bg-[var(--primary)] text-[var(--primary-foreground)]"
              : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
          )}
        >
          <GanttChart className="h-3 w-3" />
          <span>时序泳道</span>
        </button>
      </div>

      <div className="inline-flex items-center gap-0.5 rounded-full border border-[var(--border-strong)] bg-[var(--surface-elevated)]/94 p-1 shadow-[0_4px_16px_rgba(0,0,0,0.3)] backdrop-blur-md">
        <button
          type="button"
          data-topo-hide-completed
          aria-pressed={hideCompleted}
          title="隐藏或显示混合活跃团队簇中的已完成成员与任务"
          onClick={onToggleHideCompleted}
          className={cn(
            "inline-flex h-6 cursor-pointer items-center gap-1.5 rounded-full px-2.5 text-[11px] font-medium transition-colors",
            hideCompleted
              ? "bg-[var(--primary)] text-[var(--primary-foreground)]"
              : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
          )}
        >
          {hideCompleted ? (
            <EyeOff className="h-3 w-3" />
          ) : (
            <Eye className="h-3 w-3" />
          )}
          <span>
            {hideCompleted && counts.hiddenMembers > 0
              ? `已藏 ${counts.hiddenMembers} 个已完成`
              : "隐藏已完成"}
          </span>
        </button>
      </div>

      <div className="inline-flex items-center gap-0.5 rounded-full border border-[var(--border-strong)] bg-[var(--surface-elevated)]/92 p-1 shadow-[0_4px_16px_rgba(0,0,0,0.25)] backdrop-blur-md">
        {focusedRoot && (
          <button
            type="button"
            onClick={() => onSwitchScope("focused")}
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
          onClick={() => onSwitchScope("active")}
          className={cn(
            "inline-flex h-6 cursor-pointer items-center gap-1.5 rounded-full px-2.5 text-[11px] font-medium transition-colors",
            effectiveScope === "active"
              ? "bg-[var(--surface-active)] text-[var(--foreground)]"
              : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
          )}
        >
          <Activity className="h-3 w-3 text-[var(--blue)]" />
          <span>实时运行</span>
          <span className="rounded-full bg-[var(--surface-hover)] px-1.5 font-mono text-[10px] tabular">
            {counts.activeClusters}
          </span>
        </button>
        <button
          type="button"
          onClick={() => onSwitchScope("all")}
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
            {counts.allClusters}
          </span>
        </button>
      </div>

      <div className="inline-flex items-center gap-1 rounded-full border border-[var(--border)] bg-[var(--surface)]/90 px-2 py-1 text-[10.5px] backdrop-blur-md">
        <button
          type="button"
          onClick={onToggleDispatch}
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
          onClick={onTogglePeerMail}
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
            onClick={onToggleTask}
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
          onClick={onToggleConverge}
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
            onClick={onToggleProjectOnly}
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
  );
}

export function TopologyEmptyState({
  effectiveScope,
  allClustersCount,
  onShowAll,
}: {
  effectiveScope: TopologyScope;
  allClustersCount: number;
  onShowAll: () => void;
}) {
  return (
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
            ? "切换到「全局拓扑」即可在无限画布上查看多智能体沙盒域、独立任务依赖 DAG、点对点质询唤醒弧与时序泳道。"
            : "在工作台发起任务后，全套编排与调度因果关系将在此实时展开。"}
        </p>
        {effectiveScope === "active" && allClustersCount > 0 && (
          <Button variant="secondary" size="sm" onClick={onShowAll}>
            <History className="h-3.5 w-3.5" />
            查看全局 {allClustersCount} 组团队拓扑
          </Button>
        )}
      </div>
    </div>
  );
}

export function TopologyBottomHud({
  visualMode,
  graph,
  minimap,
  showMinimap,
  drawerOpen,
  zoomPercent,
  hasManualOffsets,
  onMinimapClick,
  onZoomBy,
  onResetZoom100,
  onFitView,
  onToggleMinimap,
  onResetLayout,
}: {
  visualMode: TopologyVisualMode;
  graph: TopologyGraph;
  minimap: MinimapModel | null;
  showMinimap: boolean;
  drawerOpen: boolean;
  zoomPercent: number;
  hasManualOffsets: boolean;
  onMinimapClick: (ev: ReactPointerEvent<SVGSVGElement>) => void;
  onZoomBy: (factor: number) => void;
  onResetZoom100: () => void;
  onFitView: () => void;
  onToggleMinimap: () => void;
  onResetLayout: () => void;
}) {
  return (
    <>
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

      {showMinimap && minimap && !drawerOpen && (
        <div
          data-topo-interactive
          data-testid="topology-minimap"
          onPointerDown={(e) => e.stopPropagation()}
          className="absolute right-3.5 bottom-14 z-20 cursor-crosshair overflow-hidden rounded-xl border border-[var(--border-strong)] bg-[var(--surface-elevated)]/90 shadow-xl backdrop-blur-md"
        >
          <svg
            width={MINIMAP_W}
            height={MINIMAP_H}
            onPointerDown={onMinimapClick}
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
                    ? n.task?.status === "done"
                      ? "var(--green)"
                      : "var(--blue)"
                    : n.run && isActivelyRunningStatus(n.run.status)
                      ? "var(--blue)"
                      : n.run?.status === "done"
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

      <div
        data-topo-interactive
        onPointerDown={(e) => e.stopPropagation()}
        className="absolute right-3.5 bottom-3.5 z-20 inline-flex h-8.5 items-center gap-0.5 rounded-full border border-[var(--border-strong)] bg-[var(--surface-elevated)]/94 px-1.5 shadow-xl backdrop-blur-md"
      >
        <button
          type="button"
          aria-label="缩小画布"
          onClick={() => onZoomBy(0.84)}
          className="grid h-6.5 w-6.5 cursor-pointer place-items-center rounded-full text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
        >
          <Minus className="h-3.5 w-3.5" />
        </button>
        <button
          type="button"
          aria-label="重置缩放为 100%"
          onClick={onResetZoom100}
          className="h-6.5 min-w-[44px] cursor-pointer rounded-full px-1.5 font-mono text-[10.5px] font-medium text-[var(--foreground)] tabular hover:bg-[var(--surface-hover)]"
        >
          {zoomPercent}%
        </button>
        <button
          type="button"
          aria-label="放大画布"
          onClick={() => onZoomBy(1.18)}
          className="grid h-6.5 w-6.5 cursor-pointer place-items-center rounded-full text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
        >
          <Plus className="h-3.5 w-3.5" />
        </button>
        <span className="mx-1 h-3.5 w-px bg-[var(--border-strong)]" />
        <button
          type="button"
          title="自适应居中 (双击空白处也可触发)"
          onClick={onFitView}
          className="inline-flex h-6.5 cursor-pointer items-center gap-1 rounded-full px-2 text-[11px] font-medium text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
        >
          <Maximize2 className="h-3 w-3" />
          Fit
        </button>
        <button
          type="button"
          title="显示/隐藏缩略导航图"
          onClick={onToggleMinimap}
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
          onClick={onResetLayout}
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
    </>
  );
}
