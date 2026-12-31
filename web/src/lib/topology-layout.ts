// [INPUT]: 依赖 ../types、./utils、./topology-types 与 ./topology-dag 空间布局器
// [OUTPUT]: 导出 buildTopologyGraph、computeFitViewport、bezierHorizontalPath、swimlaneCausalPath、peerMailArcPath、clusterToneClass 及全部拓扑类型
// [POS]: web/src/lib 的拓扑计算门面与时序泳道布局器，接入同源隐藏已完成裁剪，供 TopologyCanvasView 与单测直接引用
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type {
  Post,
  Project,
  Run,
  RunStatus,
  RunTurn,
  TeamTask,
} from "../types";
import { layoutDagCluster } from "./topology-dag";
import { applyTopologyVisibility } from "./topology-visibility";
import {
  buildTeamFamilies,
  buildTurnChips,
  type CanvasBounds,
  CLUSTER_GAP_X,
  CLUSTER_GAP_Y,
  CLUSTER_PAD_BOTTOM,
  CLUSTER_PAD_TOP,
  CLUSTER_PAD_X,
  compareStableRuns,
  createdMs,
  isRunLive,
  LANE_GAP,
  LANE_H,
  LANE_HEADER_W,
  matchesFamilySearch,
  PEER_H,
  type RawCluster,
  ROW_GAP,
  type TeamFamily,
  type TopologyCluster,
  type TopologyEdge,
  type TopologyGraph,
  type TopologyLayoutOptions,
  type TopologyNode,
  type TopologySandboxZone,
  type TopologySwimlaneRow,
  type TopologyVisualMode,
  topologyRoleLabel,
  topologySandboxLabel,
  TURN_COL_GAP,
  TURN_H,
  TURN_W,
  type TurnChip,
} from "./topology-types";
import { runAgentLabel, runModelLabel, runRootGoal, statusTone } from "./utils";

export * from "./topology-types";

function layoutSwimlaneCluster(fam: TeamFamily): RawCluster {
  const { root, members, parentOf, tasks, posts, approvals, rollup } = fam;

  interface TurnItem {
    nodeId: string;
    run: Run;
    laneIdx: number;
    turn: RunTurn;
    chip: TurnChip;
    ts: number;
  }

  const allTurnItems: TurnItem[] = [];
  members.forEach((m, laneIdx) => {
    const chips = buildTurnChips(m);
    const rawTurns: RunTurn[] =
      Array.isArray(m.turns) && m.turns.length > 0
        ? m.turns
        : [
            {
              seq: 1,
              prompt: m.goal,
              created_by: m.created_by,
              output: m.output,
              error: m.last_error,
              cost_usd: m.cost_usd,
              input_tokens: m.input_tokens,
              output_tokens: m.output_tokens,
              duration_ms: m.duration_ms,
              created_at: m.created_at,
              finished_at: m.finished_at,
            },
          ];
    rawTurns.forEach((t, idx) => {
      const seq = t.seq || idx + 1;
      const chip = chips[idx] || {
        seq,
        trigger: "init",
        label: `T${seq}`,
      };
      allTurnItems.push({
        nodeId: `turn:${m.id}:${seq}`,
        run: m,
        laneIdx,
        turn: t,
        chip,
        ts: createdMs(t.created_at) || createdMs(m.created_at) + idx * 1000,
      });
    });
  });

  const sorted = [...allTurnItems].sort((a, b) => {
    if (a.ts !== b.ts) return a.ts - b.ts;
    if (a.laneIdx !== b.laneIdx) return a.laneIdx - b.laneIdx;
    return a.chip.seq - b.chip.seq;
  });

  const colOfNode = new Map<string, number>();
  const lastColInLane = new Map<number, number>();
  let curCol = 0;
  let curColAnchorTs = sorted[0]?.ts ?? 0;

  sorted.forEach((item, idx) => {
    if (idx === 0) {
      curCol = 0;
      curColAnchorTs = item.ts;
    } else {
      const minAllowed = (lastColInLane.get(item.laneIdx) ?? -1) + 1;
      const parallelWindow = Math.abs(item.ts - curColAnchorTs) <= 3500;
      if (!parallelWindow) {
        curCol = Math.max(curCol + 1, minAllowed);
        curColAnchorTs = item.ts;
      } else if (minAllowed > curCol) {
        curCol = minAllowed;
        curColAnchorTs = item.ts;
      }
    }
    colOfNode.set(item.nodeId, curCol);
    lastColInLane.set(item.laneIdx, curCol);
  });

  const totalCols = Math.max(1, curCol + 1);
  const trackStartX = CLUSTER_PAD_X + LANE_HEADER_W + 24;
  const lanesWidth =
    LANE_HEADER_W +
    24 +
    totalCols * TURN_W +
    Math.max(0, totalCols - 1) * TURN_COL_GAP +
    24;

  const swimlanes: TopologySwimlaneRow[] = [];
  const nodes: TopologyNode[] = [];
  const edges: TopologyEdge[] = [];

  members.forEach((m, laneIdx) => {
    const ly = CLUSTER_PAD_TOP + laneIdx * (LANE_H + LANE_GAP);
    swimlanes.push({
      id: `lane:${m.id}`,
      clusterId: root.id,
      run: m,
      label: m.label || (m.depth === 0 ? runRootGoal(m).slice(0, 22) : m.id),
      roleLabel: topologyRoleLabel(m),
      agentLabel: runAgentLabel(m),
      modelLabel: runModelLabel(m),
      sandboxLabel: topologySandboxLabel(m),
      status: m.status,
      x: CLUSTER_PAD_X,
      y: ly,
      width: lanesWidth,
      height: LANE_H,
    });
  });

  const turnsByRun = new Map<string, TurnItem[]>();
  for (const item of allTurnItems) {
    const col = colOfNode.get(item.nodeId) ?? 0;
    const x = trackStartX + col * (TURN_W + TURN_COL_GAP);
    const y =
      CLUSTER_PAD_TOP +
      item.laneIdx * (LANE_H + LANE_GAP) +
      Math.round((LANE_H - TURN_H) / 2);

    nodes.push({
      id: item.nodeId,
      kind: "turn",
      clusterId: root.id,
      run: item.run,
      turn: item.turn,
      turnChips: [item.chip],
      approvals: item.run.depth === 0 ? approvals : undefined,
      projectName: fam.projectNamesById?.get(item.run.project_id) || rollup.projectName,
      rollup,
      claimedTasks: tasks.filter((t) => t.owner_run_id === item.run.id),
      clusterTasks: tasks,
      clusterPosts: posts,
      x,
      y,
      width: TURN_W,
      height: TURN_H,
      depth: col,
    });

    const arr = turnsByRun.get(item.run.id);
    if (arr) arr.push(item);
    else turnsByRun.set(item.run.id, [item]);
  }

  for (const items of turnsByRun.values()) {
    for (let i = 0; i < items.length - 1; i++) {
      edges.push({
        id: `life:${items[i].nodeId}->${items[i + 1].nodeId}`,
        clusterId: root.id,
        fromId: items[i].nodeId,
        toId: items[i + 1].nodeId,
        kind: "lifeline",
        tone: "neutral",
        animated: false,
        dashed: true,
        label: "idle",
      });
    }
  }

  for (const item of allTurnItems) {
    if (item.chip.seq === 1 && item.run.depth > 0) {
      const pid = parentOf.get(item.run.id) || root.id;
      const pTurns = turnsByRun.get(pid) || [];
      let spawner = pTurns[0];
      for (const pt of pTurns) {
        if (pt.ts <= item.ts + 1000) spawner = pt;
      }
      if (spawner) {
        const dispatchLive = !item.turn.finished_at && isRunLive(item.run.status);
        edges.push({
          id: `cspawn:${spawner.nodeId}->${item.nodeId}`,
          clusterId: root.id,
          fromId: spawner.nodeId,
          toId: item.nodeId,
          kind: "dispatch",
          tone: dispatchLive ? "blue" : "green",
          animated: dispatchLive,
          label: "派生",
        });
      }
    }

    if (item.chip.trigger === "mailbox") {
      const candidates = posts
        .filter(
          (p) =>
            p.from_run !== item.run.id &&
            p.from_run !== "human" &&
            (p.to_run === item.run.id || p.to_run === "*") &&
            createdMs(p.created_at) <= item.ts + 2000,
        )
        .sort((a, b) => createdMs(a.created_at) - createdMs(b.created_at) || a.seq - b.seq);
      const triggerPost = candidates[candidates.length - 1];
      if (triggerPost) {
        const senderTurns = turnsByRun.get(triggerPost.from_run) || [];
        let senderTurn = senderTurns[senderTurns.length - 1];
        for (const st of senderTurns) {
          if (st.ts <= createdMs(triggerPost.created_at) + 2000) senderTurn = st;
        }
        if (senderTurn) {
          edges.push({
            id: `cwake:${senderTurn.nodeId}->${item.nodeId}`,
            clusterId: root.id,
            fromId: senderTurn.nodeId,
            toId: item.nodeId,
            kind: "causal_wake",
            tone: "purple",
            animated: !item.turn.finished_at && isRunLive(item.run.status),
            pairRunIds: [triggerPost.from_run, item.run.id],
            label: `#${triggerPost.seq} ${triggerPost.kind || "mail"}`,
          });
        }
      }
    }

    if (item.chip.trigger === "quiesced") {
      for (const m of members.slice(1)) {
        const mTurns = turnsByRun.get(m.id) || [];
        const lastMateTurn = mTurns[mTurns.length - 1];
        if (lastMateTurn && lastMateTurn.ts <= item.ts + 2000) {
          edges.push({
            id: `cquiesce:${lastMateTurn.nodeId}->${item.nodeId}`,
            clusterId: root.id,
            fromId: lastMateTurn.nodeId,
            toId: item.nodeId,
            kind: "converge",
            tone: "amber",
            animated: false,
            dashed: true,
          });
        }
      }
    }
  }

  const width = CLUSTER_PAD_X * 2 + lanesWidth;
  const height =
    CLUSTER_PAD_TOP +
    members.length * LANE_H +
    Math.max(0, members.length - 1) * LANE_GAP +
    CLUSTER_PAD_BOTTOM;

  return {
    id: root.id,
    root,
    rollup,
    width,
    height,
    isLive: isRunLive(rollup.effectiveStatus),
    hiddenMemberCount: 0,
    sandboxZones: [],
    swimlanes,
    nodes,
    edges,
  };
}

export function buildTopologyGraph(
  runs: Run[],
  projects: Project[],
  tasks: TeamTask[],
  posts: Post[],
  options: TopologyLayoutOptions,
): TopologyGraph {
  const visualMode: TopologyVisualMode = options.visualMode || "dag";
  const families = buildTeamFamilies(
    runs,
    projects,
    tasks,
    posts,
    options.approvals || [],
  );
  const q = (options.searchQuery || "").trim().toLowerCase();

  const filtered = families.filter((fam) => {
    if (
      options.scope !== "focused" &&
      options.projectId &&
      fam.root.project_id !== options.projectId
    ) {
      return false;
    }
    return matchesFamilySearch(fam, q);
  });

  const activeFamilies = filtered.filter((f) =>
    isRunLive(f.rollup.effectiveStatus),
  );

  let chosenBase: TeamFamily[] = [];
  if (options.scope === "focused" && options.focusedRootId) {
    const exact = families.find((f) => f.root.id === options.focusedRootId);
    chosenBase = exact ? [exact] : filtered.slice(0, 1);
  } else if (options.scope === "active") {
    chosenBase = [...activeFamilies].sort((a, b) =>
      compareStableRuns(a.root, b.root),
    );
  } else {
    const limit = Math.max(1, options.limit ?? 14);
    chosenBase = [...filtered]
      .sort((a, b) => {
        const aLive = isRunLive(a.rollup.effectiveStatus) ? 0 : 1;
        const bLive = isRunLive(b.rollup.effectiveStatus) ? 0 : 1;
        if (aLive !== bLive) return aLive - bLive;
        const aTeam =
          a.members.length > 1 || a.tasks.length > 0 || a.posts.length > 0
            ? 0
            : 1;
        const bTeam =
          b.members.length > 1 || b.tasks.length > 0 || b.posts.length > 0
            ? 0
            : 1;
        if (aTeam !== bTeam) return aTeam - bTeam;
        return createdMs(b.root.created_at) - createdMs(a.root.created_at);
      })
      .slice(0, limit)
      .sort((a, b) => {
        const aLive = isRunLive(a.rollup.effectiveStatus) ? 0 : 1;
        const bLive = isRunLive(b.rollup.effectiveStatus) ? 0 : 1;
        if (aLive !== bLive) return aLive - bLive;
        return createdMs(b.root.created_at) - createdMs(a.root.created_at);
      });
  }

  const pinnedIndex = new Map<string, number>();
  if (options.pinnedClusterOrder) {
    options.pinnedClusterOrder.forEach((id, idx) => {
      if (!pinnedIndex.has(id)) pinnedIndex.set(id, idx);
    });
  }
  const chosen =
    pinnedIndex.size > 0 && options.scope !== "focused"
      ? [...chosenBase].sort((a, b) => {
          const ia = pinnedIndex.get(a.root.id);
          const ib = pinnedIndex.get(b.root.id);
          if (ia !== undefined && ib !== undefined) return ia - ib;
          if (ia !== undefined) return -1;
          if (ib !== undefined) return 1;
          return compareStableRuns(a.root, b.root);
        })
      : chosenBase;

  const visibility = applyTopologyVisibility(chosen, {
    hideCompleted: options.hideCompleted,
    keepRunIds: options.keepRunIds,
  });
  const rawClusters = visibility.families.map(({ family, hiddenMembers }) => ({
    ...(visualMode === "swimlane"
      ? layoutSwimlaneCluster(family)
      : layoutDagCluster(family)),
    hiddenMemberCount: hiddenMembers,
  }));

  const colCount =
    visualMode === "swimlane" ? 1 : rawClusters.length >= 3 ? 2 : 1;
  const colY = new Array<number>(colCount).fill(0);
  const colMaxW = new Array<number>(colCount).fill(0);
  const placements: Array<{ raw: RawCluster; col: number; y: number }> = [];

  for (const raw of rawClusters) {
    let targetCol = 0;
    for (let c = 1; c < colCount; c++) {
      if (colY[c] < colY[targetCol]) targetCol = c;
    }
    placements.push({ raw, col: targetCol, y: colY[targetCol] });
    colY[targetCol] += raw.height + CLUSTER_GAP_Y;
    if (raw.width > colMaxW[targetCol]) colMaxW[targetCol] = raw.width;
  }

  const colX: number[] = [];
  let accumX = 0;
  for (let c = 0; c < colCount; c++) {
    colX.push(accumX);
    accumX += colMaxW[c] + CLUSTER_GAP_X;
  }

  const clusters: TopologyCluster[] = [];
  const sandboxZones: TopologySandboxZone[] = [];
  const swimlanes: TopologySwimlaneRow[] = [];
  const nodes: TopologyNode[] = [];
  const edges: TopologyEdge[] = [];
  const nodeOffsets = options.nodeOffsets || {};
  const clusterOffsets = options.clusterOffsets || {};

  let minX = Number.POSITIVE_INFINITY;
  let minY = Number.POSITIVE_INFINITY;
  let maxX = Number.NEGATIVE_INFINITY;
  let maxY = Number.NEGATIVE_INFINITY;
  let totalAgents = 0;
  let totalTasks = 0;
  let runningAgents = 0;
  let peerMessages = 0;

  for (const { raw, col, y: baseY } of placements) {
    const cOff = clusterOffsets[raw.id] || { dx: 0, dy: 0 };
    const cx = colX[col] + cOff.dx;
    const cy = baseY + cOff.dy;

    let cMinX = cx;
    let cMinY = cy;
    let cMaxX = cx + raw.width;
    let cMaxY = cy + raw.height;

    for (const sz of raw.sandboxZones) {
      sandboxZones.push({ ...sz, x: cx + sz.x, y: cy + sz.y });
    }
    for (const sl of raw.swimlanes) {
      swimlanes.push({ ...sl, x: cx + sl.x, y: cy + sl.y });
    }

    for (const node of raw.nodes) {
      const nOff = nodeOffsets[node.id] || { dx: 0, dy: 0 };
      const nx = cx + node.x + nOff.dx;
      const ny = cy + node.y + nOff.dy;
      nodes.push({ ...node, x: nx, y: ny });

      cMinX = Math.min(cMinX, nx - CLUSTER_PAD_X);
      cMinY = Math.min(cMinY, ny - CLUSTER_PAD_TOP);
      cMaxX = Math.max(cMaxX, nx + node.width + CLUSTER_PAD_X);
      cMaxY = Math.max(cMaxY, ny + node.height + CLUSTER_PAD_BOTTOM);
    }

    totalAgents += raw.rollup.totalAgents;
    totalTasks += raw.rollup.tasksTotal;
    runningAgents += raw.rollup.runningAgents;
    peerMessages += raw.rollup.peerMailCount;

    clusters.push({
      id: raw.id,
      root: raw.root,
      rollup: raw.rollup,
      x: cMinX,
      y: cMinY,
      width: cMaxX - cMinX,
      height: cMaxY - cMinY,
      isLive: raw.isLive,
      hiddenMemberCount: raw.hiddenMemberCount,
    });
    edges.push(...raw.edges);

    minX = Math.min(minX, cMinX);
    minY = Math.min(minY, cMinY);
    maxX = Math.max(maxX, cMaxX);
    maxY = Math.max(maxY, cMaxY);
  }

  const bounds: CanvasBounds =
    clusters.length > 0
      ? {
          minX,
          minY,
          maxX,
          maxY,
          width: Math.max(1, maxX - minX),
          height: Math.max(1, maxY - minY),
        }
      : { minX: 0, minY: 0, maxX: 0, maxY: 0, width: 0, height: 0 };

  return {
    visualMode,
    clusters,
    sandboxZones,
    swimlanes,
    nodes,
    edges,
    bounds,
    counts: {
      activeClusters: activeFamilies.length,
      allClusters: filtered.length,
      totalAgents,
      totalTasks,
      runningAgents,
      peerMessages,
      hiddenMembers: visibility.hiddenMembers,
      hideableMembers: visibility.hideableMembers,
    },
  };
}

export function computeFitViewport(
  bounds: CanvasBounds,
  viewportW: number,
  viewportH: number,
  padding = 60,
): { x: number; y: number; scale: number } {
  if (
    bounds.width <= 0 ||
    bounds.height <= 0 ||
    viewportW <= 0 ||
    viewportH <= 0
  ) {
    return { x: 48, y: 68, scale: 1 };
  }
  const availW = Math.max(140, viewportW - padding * 2);
  const availH = Math.max(140, viewportH - padding * 2 - 48);
  const rawScale = Math.min(availW / bounds.width, availH / bounds.height);
  const scale = Math.max(0.22, Math.min(1.06, Number(rawScale.toFixed(3))));
  const scaledW = bounds.width * scale;
  const scaledH = bounds.height * scale;
  const x = Math.round((viewportW - scaledW) / 2 - bounds.minX * scale);
  const y = Math.round((viewportH - scaledH) / 2 - bounds.minY * scale + 18);
  return { x, y, scale };
}

export function bezierHorizontalPath(
  from: Pick<TopologyNode, "x" | "y" | "width" | "height">,
  to: Pick<TopologyNode, "x" | "y" | "width" | "height">,
): { d: string; midX: number; midY: number } {
  const x1 = from.x + from.width;
  const y1 = from.y + from.height / 2;
  const x2 = to.x;
  const y2 = to.y + to.height / 2;
  const dx = Math.max(36, Math.abs(x2 - x1) * 0.46);
  return {
    d: `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`,
    midX: Math.round((x1 + x2) / 2),
    midY: Math.round((y1 + y2) / 2),
  };
}

export function swimlaneCausalPath(
  from: Pick<TopologyNode, "x" | "y" | "width" | "height">,
  to: Pick<TopologyNode, "x" | "y" | "width" | "height">,
): { d: string; midX: number; midY: number } {
  if (to.x >= from.x + from.width - 8) {
    return bezierHorizontalPath(from, to);
  }
  const goingDown = to.y > from.y;
  const x1 = from.x + from.width * 0.65;
  const y1 = goingDown ? from.y + from.height : from.y;
  const x2 = to.x + to.width * 0.35;
  const y2 = goingDown ? to.y : to.y + to.height;
  const dy = Math.max(24, Math.abs(y2 - y1) * 0.45);
  const c1y = goingDown ? y1 + dy : y1 - dy;
  const c2y = goingDown ? y2 - dy : y2 + dy;
  return {
    d: `M ${x1} ${y1} C ${x1} ${c1y}, ${x2} ${c2y}, ${x2} ${y2}`,
    midX: Math.round((x1 + x2) / 2),
    midY: Math.round((y1 + y2) / 2),
  };
}

export function peerMailArcPath(
  from: Pick<TopologyNode, "x" | "y" | "width" | "height">,
  to: Pick<TopologyNode, "x" | "y" | "width" | "height">,
): { d: string; midX: number; midY: number } {
  const sameColumn = Math.abs(from.x - to.x) < 60;
  if (sameColumn) {
    const topNode = from.y <= to.y ? from : to;
    const botNode = from.y <= to.y ? to : from;
    const distY = Math.abs(botNode.y - topNode.y);
    const adjacent = distY <= PEER_H + ROW_GAP + 16;

    if (adjacent) {
      const x1 = topNode.x + topNode.width / 2;
      const y1 = topNode.y + topNode.height;
      const x2 = botNode.x + botNode.width / 2;
      const y2 = botNode.y;
      return {
        d: `M ${x1} ${y1} L ${x2} ${y2}`,
        midX: Math.round((x1 + x2) / 2),
        midY: Math.round((y1 + y2) / 2),
      };
    }

    const x1 = from.x + from.width;
    const y1 = from.y + from.height * 0.65;
    const x2 = to.x + to.width;
    const y2 = to.y + to.height * 0.35;
    const bow = Math.min(50, 26 + distY * 0.08);
    const cx = Math.max(x1, x2) + bow;
    return {
      d: `M ${x1} ${y1} C ${cx} ${y1}, ${cx} ${y2}, ${x2} ${y2}`,
      midX: Math.round(Math.max(x1, x2) + bow * 0.76),
      midY: Math.round((y1 + y2) / 2),
    };
  }

  const left = from.x <= to.x ? from : to;
  const right = from.x <= to.x ? to : from;
  const x1 = left.x + left.width * 0.85;
  const y1 = left.y;
  const x2 = right.x + right.width * 0.15;
  const y2 = right.y;
  const lift = 36;
  const cy = Math.min(y1, y2) - lift;
  return {
    d: `M ${x1} ${y1} Q ${(x1 + x2) / 2} ${cy}, ${x2} ${y2}`,
    midX: Math.round((x1 + x2) / 2),
    midY: Math.round(cy + lift * 0.45),
  };
}

export function clusterToneClass(status: RunStatus): string {
  return statusTone(status);
}
