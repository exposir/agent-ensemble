// [INPUT]: 依赖 react、lucide-react、../../lib/topology-layout、../../lib/utils、../ui/primitives 与 ./TopologyNodeCard
// [OUTPUT]: 导出 TopologyWorldPlane 世界坐标图层组件及 RenderedTopologyEdge 类型
// [POS]: web/src/components/topology 的 GPU 合成世界平面，承载团队簇边框与已藏计数、沙盒隔离区、时序泳道、SVG 矢量弧与节点卡片
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type {
  MouseEvent as ReactMouseEvent,
  PointerEvent as ReactPointerEvent,
} from "react";
import { ArrowLeftRight } from "lucide-react";

import {
  clusterToneClass,
  type TopologyCluster,
  type TopologyEdge,
  type TopologyNode,
  type TopologySandboxZone,
  type TopologySwimlaneRow,
} from "../../lib/topology-layout";
import {
  cn,
  isActivelyRunningStatus,
  runRootGoal,
  statusLabel,
  statusTone,
} from "../../lib/utils";
import { Badge, LivePingDot, StatusDot } from "../ui/primitives";
import { TopologyNodeCard } from "./TopologyNodeCard";

export interface RenderedTopologyEdge {
  edge: TopologyEdge;
  geom: { d: string; midX: number; midY: number };
  highlighted: boolean;
  dimmed: boolean;
}

export function TopologyWorldPlane({
  viewport,
  culledClusters,
  culledSandboxZones,
  culledSwimlanes,
  culledNodes,
  renderedEdges,
  connectedSet,
  inspectedNodeId,
  selectedRunId,
  nowMs,
  liveHeadlines,
  runLabelMap,
  onStartClusterDrag,
  onStartNodeDrag,
  onHoverNode,
  onClickNode,
  onDoubleClickNode,
  onClickEdgePill,
}: {
  viewport: { x: number; y: number; scale: number };
  culledClusters: TopologyCluster[];
  culledSandboxZones: TopologySandboxZone[];
  culledSwimlanes: TopologySwimlaneRow[];
  culledNodes: TopologyNode[];
  renderedEdges: RenderedTopologyEdge[];
  connectedSet: Set<string> | null;
  inspectedNodeId: string | null;
  selectedRunId: string | null;
  nowMs: number;
  liveHeadlines: Record<string, string>;
  runLabelMap: Map<string, string>;
  onStartClusterDrag: (
    ev: ReactPointerEvent<HTMLElement>,
    clusterId: string,
  ) => void;
  onStartNodeDrag: (ev: ReactPointerEvent<HTMLElement>, nodeId: string) => void;
  onHoverNode: (nodeId: string | null) => void;
  onClickNode: (node: TopologyNode) => void;
  onDoubleClickNode: (ev: ReactMouseEvent, node: TopologyNode) => void;
  onClickEdgePill: (ev: ReactMouseEvent, edge: TopologyEdge) => void;
}) {
  return (
    <div
      className="topo-world"
      style={{
        transform: `translate3d(${viewport.x}px, ${viewport.y}px, 0) scale(${viewport.scale})`,
      }}
    >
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
              onPointerDown={(ev) => onStartClusterDrag(ev, cluster.id)}
              className="topo-cluster-head"
            >
              <StatusDot status={cluster.rollup.effectiveStatus} />
              <span className="min-w-0 flex-1 truncate text-[12px] font-semibold text-[var(--foreground)]">
                {title}
              </span>
              <span className="min-w-0 max-w-[60%] truncate font-mono text-[10px] text-[var(--subtle-foreground)] tabular">
                {cluster.rollup.projectName} · {cluster.rollup.totalAgents} Agent
                · {cluster.rollup.totalTurns} 轮调度
                {cluster.rollup.tasksTotal > 0
                  ? ` · 任务 ${cluster.rollup.tasksDone}/${cluster.rollup.tasksTotal}`
                  : ""}
                {cluster.rollup.peerMailCount > 0
                  ? ` · ${cluster.rollup.peerMailCount} 通信`
                  : ""}
                {cluster.rollup.totalCostUsd > 0
                  ? ` · $${cluster.rollup.totalCostUsd.toFixed(2)}`
                  : ""}
                {cluster.hiddenMemberCount > 0
                  ? ` · 已藏 ${cluster.hiddenMemberCount}`
                  : ""}
              </span>
            </header>
          </section>
        );
      })}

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
              <div
                className="truncate text-[12px] font-semibold text-[var(--foreground)]"
                title={lane.label}
              >
                {lane.label}
              </div>
              <div
                data-testid={`swimlane-agent-model-${lane.run?.id || lane.id}`}
                className="truncate font-mono text-[9.5px] text-[var(--muted-foreground)]"
                title={`${lane.agentLabel} · ${lane.modelLabel}`}
              >
                {lane.agentLabel} · {lane.modelLabel}
              </div>
              <div className="truncate font-mono text-[9.5px] text-[var(--subtle-foreground)]">
                sandbox: {lane.sandboxLabel}
              </div>
            </div>
          </div>
        );
      })}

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

      {renderedEdges.map(({ edge, geom, dimmed }) => {
        if (!edge.label) return null;
        return (
          <button
            key={`pill:${edge.id}`}
            type="button"
            data-topo-interactive
            data-topo-edge-pill={edge.id}
            onPointerDown={(e) => e.stopPropagation()}
            onClick={(e) => onClickEdgePill(e, edge)}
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

      {culledNodes.map((node) => {
        const dimmed = Boolean(connectedSet) && !connectedSet!.has(node.id);
        const isSelected =
          inspectedNodeId === node.id ||
          ((node.kind === "lead" || node.kind === "peer") &&
            selectedRunId === node.id);
        return (
          <TopologyNodeCard
            key={node.id}
            node={node}
            dimmed={dimmed}
            isSelected={isSelected}
            nowMs={nowMs}
            liveHeadlines={liveHeadlines}
            runLabelMap={runLabelMap}
            onStartNodeDrag={onStartNodeDrag}
            onHoverNode={onHoverNode}
            onClickNode={onClickNode}
            onDoubleClickNode={onDoubleClickNode}
          />
        );
      })}
    </div>
  );
}
