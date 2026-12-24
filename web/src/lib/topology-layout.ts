import type {
  Approval,
  Post,
  Project,
  Run,
  RunStatus,
  RunTurn,
  TeamTask,
} from "../types";
import { isTerminalStatus, runRootGoal, statusTone } from "./utils";

export type TopologyScope = "focused" | "active" | "all";
export type TopologyVisualMode = "dag" | "swimlane";

export interface PointOffset {
  dx: number;
  dy: number;
}

export type EdgeTone =
  | "green"
  | "blue"
  | "purple"
  | "amber"
  | "red"
  | "neutral";

export interface TurnChip {
  seq: number;
  trigger: "init" | "mailbox" | "task" | "quiesced" | "human";
  label: string;
}

export interface TopologyClusterRollup {
  projectName: string;
  totalAgents: number;
  runningAgents: number;
  idleAgents: number;
  pendingAgents: number;
  doneAgents: number;
  failedAgents: number;
  totalTurns: number;
  totalTokens: number;
  totalCostUsd: number;
  postsCount: number;
  peerMailCount: number;
  noWakeCount: number;
  hasDecision: boolean;
  approvalsCount: number;
  deniedApprovalsCount: number;
  tasksTotal: number;
  tasksDone: number;
  effectiveStatus: RunStatus;
}

export interface TopologySandboxZone {
  id: string;
  clusterId: string;
  kind: "shared_worktree" | "readonly" | "isolated";
  label: string;
  branch?: string;
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface TopologySwimlaneRow {
  id: string;
  clusterId: string;
  run?: Run;
  label: string;
  roleLabel: string;
  sandboxLabel: string;
  status: RunStatus;
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface TopologyCluster {
  id: string;
  root: Run;
  rollup: TopologyClusterRollup;
  x: number;
  y: number;
  width: number;
  height: number;
  isLive: boolean;
}

export type TopologyNodeKind =
  | "lead"
  | "peer"
  | "task"
  | "convergence"
  | "turn";

export interface TopologyNode {
  id: string;
  kind: TopologyNodeKind;
  clusterId: string;
  run?: Run;
  task?: TeamTask;
  turn?: RunTurn;
  turnChips?: TurnChip[];
  approvals?: Approval[];
  projectName: string;
  rollup: TopologyClusterRollup;
  claimedTasks: TeamTask[];
  clusterTasks: TeamTask[];
  clusterPosts: Post[];
  x: number;
  y: number;
  width: number;
  height: number;
  depth: number;
}

export type TopologyEdgeKind =
  | "dispatch"
  | "peer_mail"
  | "task_claim"
  | "task_dep"
  | "converge"
  | "lifeline"
  | "causal_wake";

export interface TopologyEdge {
  id: string;
  clusterId: string;
  fromId: string;
  toId: string;
  kind: TopologyEdgeKind;
  tone: EdgeTone;
  animated: boolean;
  dashed?: boolean;
  label?: string;
  count?: number;
  bidirectional?: boolean;
  pairRunIds?: [string, string];
}

export interface CanvasBounds {
  minX: number;
  minY: number;
  maxX: number;
  maxY: number;
  width: number;
  height: number;
}

export interface TopologyGraph {
  visualMode: TopologyVisualMode;
  clusters: TopologyCluster[];
  sandboxZones: TopologySandboxZone[];
  swimlanes: TopologySwimlaneRow[];
  nodes: TopologyNode[];
  edges: TopologyEdge[];
  bounds: CanvasBounds;
  counts: {
    activeClusters: number;
    allClusters: number;
    totalAgents: number;
    totalTasks: number;
    runningAgents: number;
    peerMessages: number;
  };
}

export interface TopologyLayoutOptions {
  visualMode?: TopologyVisualMode;
  scope: TopologyScope;
  focusedRootId?: string | null;
  projectId?: string | null;
  searchQuery?: string;
  limit?: number;
  approvals?: Approval[];
  pinnedClusterOrder?: readonly string[];
  nodeOffsets?: Record<string, PointOffset>;
  clusterOffsets?: Record<string, PointOffset>;
}

const LEAD_W = 294;
const LEAD_H = 156;
const PEER_W = 278;
const PEER_H = 140;
const TASK_W = 236;
const TASK_H = 86;
const CONV_W = 252;
const CONV_H = 152;

const COL_GAP = 104;
const TASK_COL_GAP = 68;
const SUBCOL_GAP = 28;
const ROW_GAP = 36;
const TASK_ROW_GAP = 20;
const CLUSTER_PAD_X = 28;
const CLUSTER_PAD_TOP = 54;
const CLUSTER_PAD_BOTTOM = 28;
const CLUSTER_GAP_X = 72;
const CLUSTER_GAP_Y = 58;
const MAX_SINGLE_COL_PEERS = 6;

// Swimlane constants
const LANE_HEADER_W = 212;
const TURN_W = 224;
const TURN_H = 96;
const TURN_COL_GAP = 54;
const LANE_H = 122;
const LANE_GAP = 12;

function createdMs(iso?: string): number {
  const t = Date.parse(iso || "");
  return Number.isFinite(t) ? t : 0;
}

function compareStableRuns(a: Run, b: Run): number {
  const d = createdMs(a.created_at) - createdMs(b.created_at);
  if (d !== 0) return d;
  return a.id.localeCompare(b.id);
}

function isRunLive(status: RunStatus): boolean {
  return !isTerminalStatus(status);
}

export function buildTurnChips(run: Run): TurnChip[] {
  const turns =
    Array.isArray(run.turns) && run.turns.length > 0
      ? run.turns
      : [
          {
            seq: 1,
            prompt: run.goal,
            created_by: run.created_by,
            created_at: run.created_at,
          },
        ];
  return turns.map((t, idx) => {
    const seq = t.seq || idx + 1;
    const actor = (t.created_by || "").toLowerCase();
    if (idx === 0) {
      return {
        seq,
        trigger: "init",
        label: run.depth === 0 ? `T${seq} 拆解` : `T${seq} 执行`,
      };
    }
    if (actor === "mailbox" || actor.startsWith("peer:")) {
      return { seq, trigger: "mailbox", label: `T${seq} ⚡信箱` };
    }
    if (actor === "task-board") {
      return { seq, trigger: "task", label: `T${seq} ⚡接单` };
    }
    if (actor === "team-quiesced") {
      return { seq, trigger: "quiesced", label: `T${seq} ⚡合成` };
    }
    return { seq, trigger: "human", label: `T${seq} ⚡追问` };
  });
}

function edgeToneForRun(run: Run): { tone: EdgeTone; animated: boolean } {
  switch (run.status) {
    case "running":
    case "claimed":
    case "verifying":
      return { tone: "green", animated: true };
    case "idle":
      return { tone: "purple", animated: false };
    case "pending":
      return { tone: "blue", animated: true };
    case "waiting_approval":
      return { tone: "amber", animated: true };
    case "failed":
    case "cancelled":
      return { tone: "red", animated: false };
    case "done":
      return { tone: "green", animated: false };
    default:
      return { tone: "neutral", animated: false };
  }
}

function dominantMailKindLabel(
  kinds: Set<string>,
  count: number,
  allNoWake: boolean,
): string {
  if (allNoWake) return `${count} 静默结案`;
  if (kinds.has("critique") && kinds.has("rebuttal")) {
    return `${count} 质询⇄反证`;
  }
  if (kinds.has("critique")) return `${count} 质询唤醒`;
  if (kinds.has("rebuttal")) return `${count} 举证反驳`;
  if (kinds.has("blocker") || kinds.has("question")) return `${count} 阻塞提问`;
  if (kinds.has("finding")) return `${count} 交叉核验`;
  return `${count} 点对点通信`;
}

interface TeamFamily {
  root: Run;
  members: Run[];
  parentOf: Map<string, string>;
  depthOf: Map<string, number>;
  tasks: TeamTask[];
  posts: Post[];
  approvals: Approval[];
  rollup: TopologyClusterRollup;
}

function buildTeamFamilies(
  runs: Run[],
  projects: Project[],
  tasks: TeamTask[],
  posts: Post[],
  approvals: Approval[],
): TeamFamily[] {
  const projNameById = new Map<string, string>();
  for (const p of projects) projNameById.set(p.id, p.name);

  const runById = new Map<string, Run>();
  for (const r of runs) runById.set(r.id, r);

  const childrenByParent = new Map<string, Run[]>();
  const roots: Run[] = [];

  for (const r of runs) {
    if (r.parent_run_id && runById.has(r.parent_run_id)) {
      const list = childrenByParent.get(r.parent_run_id);
      if (list) list.push(r);
      else childrenByParent.set(r.parent_run_id, [r]);
    } else {
      roots.push(r);
    }
  }

  const tasksByRoot = new Map<string, TeamTask[]>();
  for (const t of tasks) {
    if (!t.root_run_id) continue;
    const arr = tasksByRoot.get(t.root_run_id);
    if (arr) arr.push(t);
    else tasksByRoot.set(t.root_run_id, [t]);
  }

  const families: TeamFamily[] = [];

  for (const root of roots) {
    const members: Run[] = [root];
    const seen = new Set<string>([root.id]);
    const parentOf = new Map<string, string>();
    const depthOf = new Map<string, number>([[root.id, 0]]);

    for (let i = 0; i < members.length; i++) {
      const cur = members[i];
      const curDepth = depthOf.get(cur.id) ?? 0;
      const kids = [...(childrenByParent.get(cur.id) || [])].sort(
        compareStableRuns,
      );
      for (const k of kids) {
        if (seen.has(k.id)) continue;
        seen.add(k.id);
        parentOf.set(k.id, cur.id);
        depthOf.set(k.id, curDepth + 1);
        members.push(k);
      }
    }

    const memberSet = new Set(members.map((m) => m.id));
    const famTasks = tasksByRoot.get(root.id) || [];
    const famPosts = posts.filter(
      (p) =>
        p.root_run_id === root.id ||
        p.channel === `team:${root.id}` ||
        memberSet.has(p.from_run) ||
        (p.to_run && memberSet.has(p.to_run)),
    );
    const famApprovals = approvals.filter(
      (a) => a.run_id && memberSet.has(a.run_id),
    );

    let runningAgents = 0;
    let idleAgents = 0;
    let pendingAgents = 0;
    let doneAgents = 0;
    let failedAgents = 0;
    let waitingAgents = 0;
    let totalTurns = 0;
    let totalTokens = 0;
    let totalCostUsd = 0;

    for (const m of members) {
      totalTurns += m.turns && m.turns.length > 0 ? m.turns.length : 1;
      totalTokens += (m.input_tokens || 0) + (m.output_tokens || 0);
      totalCostUsd += m.cost_usd || 0;
      switch (m.status) {
        case "running":
        case "claimed":
        case "verifying":
          runningAgents++;
          break;
        case "idle":
          idleAgents++;
          break;
        case "pending":
          pendingAgents++;
          break;
        case "waiting_approval":
          waitingAgents++;
          break;
        case "done":
          doneAgents++;
          break;
        case "failed":
        case "cancelled":
          failedAgents++;
          break;
      }
    }

    let effectiveStatus: RunStatus = root.status;
    if (waitingAgents > 0) effectiveStatus = "waiting_approval";
    else if (runningAgents > 0) effectiveStatus = "running";
    else if (pendingAgents > 0) effectiveStatus = "pending";
    else if (idleAgents > 0) effectiveStatus = "idle";
    else if (failedAgents > 0 && root.status === "failed")
      effectiveStatus = "failed";

    const nonDecisionPosts = famPosts.filter(
      (p) => p.kind !== "decision" && (p.to_run || p.root_run_id === root.id),
    );
    const noWakeCount = nonDecisionPosts.filter(
      (p) => p.no_wake || p.kind === "ack" || p.kind === "fyi",
    ).length;
    const hasDecision = famPosts.some((p) => p.kind === "decision");
    const tasksDone = famTasks.filter((t) => t.status === "done").length;

    families.push({
      root,
      members,
      parentOf,
      depthOf,
      tasks: famTasks,
      posts: famPosts,
      approvals: famApprovals,
      rollup: {
        projectName: projNameById.get(root.project_id) || root.project_id,
        totalAgents: members.length,
        runningAgents,
        idleAgents,
        pendingAgents,
        doneAgents,
        failedAgents,
        totalTurns,
        totalTokens,
        totalCostUsd,
        postsCount: famPosts.length,
        peerMailCount: nonDecisionPosts.length,
        noWakeCount,
        hasDecision,
        approvalsCount: famApprovals.length,
        deniedApprovalsCount: famApprovals.filter(
          (a) => a.status === "rejected",
        ).length,
        tasksTotal: famTasks.length,
        tasksDone,
        effectiveStatus,
      },
    });
  }

  return families;
}

interface RawCluster {
  id: string;
  root: Run;
  rollup: TopologyClusterRollup;
  width: number;
  height: number;
  isLive: boolean;
  sandboxZones: TopologySandboxZone[];
  swimlanes: TopologySwimlaneRow[];
  nodes: TopologyNode[];
  edges: TopologyEdge[];
}

/**
 * Computes topological dependency rank (0, 1, 2...) for each TeamTask
 * safely handling cycles or missing task IDs without infinite recursion.
 */
function computeTaskRanks(tasks: TeamTask[]): Map<string, number> {
  const byId = new Map<string, TeamTask>();
  for (const t of tasks) byId.set(t.id, t);
  const memo = new Map<string, number>();
  const visiting = new Set<string>();

  const rankOf = (id: string): number => {
    if (memo.has(id)) return memo.get(id)!;
    if (visiting.has(id)) return 0; // cycle guard
    const t = byId.get(id);
    if (!t || !t.blocked_by || t.blocked_by.length === 0) {
      memo.set(id, 0);
      return 0;
    }
    visiting.add(id);
    let maxParent = -1;
    for (const depId of t.blocked_by) {
      if (byId.has(depId)) {
        maxParent = Math.max(maxParent, rankOf(depId));
      }
    }
    visiting.delete(id);
    const r = maxParent + 1;
    memo.set(id, r);
    return r;
  };

  for (const t of tasks) rankOf(t.id);
  return memo;
}

function resolveTaskAgentId(task: TeamTask, members: Run[]): string | null {
  if (task.owner_run_id && members.some((m) => m.id === task.owner_run_id)) {
    return task.owner_run_id;
  }
  if (task.assignee) {
    const asg = task.assignee.trim().toLowerCase();
    if (asg === "lead" || asg === "root") return members[0]?.id || null;
    const hit = members.find(
      (m) =>
        m.id.toLowerCase() === asg ||
        (m.label && m.label.toLowerCase() === asg),
    );
    if (hit) return hit.id;
  }
  return null;
}

function layoutDagCluster(fam: TeamFamily): RawCluster {
  const { root, members, parentOf, depthOf, tasks, posts, approvals, rollup } =
    fam;
  const descendants = members.slice(1);
  const hasOrchestration =
    descendants.length > 0 ||
    tasks.length > 0 ||
    posts.length > 0 ||
    approvals.length > 0;

  const tasksByOwner = new Map<string, TeamTask[]>();
  for (const t of tasks) {
    const aid = resolveTaskAgentId(t, members);
    if (!aid) continue;
    const arr = tasksByOwner.get(aid);
    if (arr) arr.push(t);
    else tasksByOwner.set(aid, [t]);
  }

  // 1. Agent Depth Columns
  const byDepth = new Map<number, Run[]>();
  let maxAgentDepth = 0;
  for (const peer of descendants) {
    const d = Math.max(1, depthOf.get(peer.id) ?? 1);
    if (d > maxAgentDepth) maxAgentDepth = d;
    const list = byDepth.get(d);
    if (list) list.push(peer);
    else byDepth.set(d, [peer]);
  }

  interface DepthCol {
    depth: number;
    items: Run[];
    subCols: number;
    rowsPerCol: number;
    width: number;
    height: number;
  }
  const agentCols: DepthCol[] = [];
  for (let d = 1; d <= maxAgentDepth; d++) {
    const items = [...(byDepth.get(d) || [])].sort(compareStableRuns);
    if (items.length === 0) continue;
    const subCols =
      items.length > MAX_SINGLE_COL_PEERS
        ? Math.min(3, Math.ceil(items.length / MAX_SINGLE_COL_PEERS))
        : 1;
    const rowsPerCol = Math.ceil(items.length / subCols);
    const width = subCols * PEER_W + (subCols - 1) * SUBCOL_GAP;
    const height = rowsPerCol * PEER_H + Math.max(0, rowsPerCol - 1) * ROW_GAP;
    agentCols.push({ depth: d, items, subCols, rowsPerCol, width, height });
  }

  // 2. First-Class Task DAG Columns (grouped by dependency rank 0, 1, 2...)
  const taskRanks = computeTaskRanks(tasks);
  const tasksByRank = new Map<number, TeamTask[]>();
  let maxTaskRank = -1;
  for (const t of tasks) {
    const rk = taskRanks.get(t.id) ?? 0;
    if (rk > maxTaskRank) maxTaskRank = rk;
    const list = tasksByRank.get(rk);
    if (list) list.push(t);
    else tasksByRank.set(rk, [t]);
  }

  interface TaskRankCol {
    rank: number;
    items: TeamTask[];
    height: number;
  }
  const taskCols: TaskRankCol[] = [];
  for (let rk = 0; rk <= maxTaskRank; rk++) {
    const items = tasksByRank.get(rk) || [];
    if (items.length === 0) continue;
    const height =
      items.length * TASK_H + Math.max(0, items.length - 1) * TASK_ROW_GAP;
    taskCols.push({ rank: rk, items, height });
  }

  const contentHeight = Math.max(
    LEAD_H,
    hasOrchestration ? CONV_H : 0,
    ...agentCols.map((c) => c.height),
    ...taskCols.map((c) => c.height),
  );

  const nodes: TopologyNode[] = [];
  const edges: TopologyEdge[] = [];
  const sandboxZones: TopologySandboxZone[] = [];

  // Column 0: Team Lead
  const leadX = CLUSTER_PAD_X;
  const leadY = CLUSTER_PAD_TOP + Math.round((contentHeight - LEAD_H) / 2);
  nodes.push({
    id: root.id,
    kind: "lead",
    clusterId: root.id,
    run: root,
    turnChips: buildTurnChips(root),
    approvals,
    projectName: rollup.projectName,
    rollup,
    claimedTasks: tasksByOwner.get(root.id) || [],
    clusterTasks: tasks,
    clusterPosts: posts,
    x: leadX,
    y: leadY,
    width: LEAD_W,
    height: LEAD_H,
    depth: 0,
  });

  let cursorX = leadX + LEAD_W;
  const agentNodeIds = new Set<string>([root.id]);
  const spawnedChildrenCount = new Map<string, number>();

  // Column 1..K: Persistent Teammate Mesh
  for (const col of agentCols) {
    cursorX += COL_GAP;
    const startY =
      CLUSTER_PAD_TOP + Math.round((contentHeight - col.height) / 2);
    col.items.forEach((peer, idx) => {
      const cIdx = Math.floor(idx / col.rowsPerCol);
      const rIdx = idx % col.rowsPerCol;
      const x = cursorX + cIdx * (PEER_W + SUBCOL_GAP);
      const y = startY + rIdx * (PEER_H + ROW_GAP);

      nodes.push({
        id: peer.id,
        kind: "peer",
        clusterId: root.id,
        run: peer,
        turnChips: buildTurnChips(peer),
        projectName: rollup.projectName,
        rollup,
        claimedTasks: tasksByOwner.get(peer.id) || [],
        clusterTasks: tasks,
        clusterPosts: posts,
        x,
        y,
        width: PEER_W,
        height: PEER_H,
        depth: col.depth,
      });
      agentNodeIds.add(peer.id);

      const parentId = parentOf.get(peer.id);
      const fromId = parentId && agentNodeIds.has(parentId) ? parentId : root.id;
      spawnedChildrenCount.set(
        fromId,
        (spawnedChildrenCount.get(fromId) || 0) + 1,
      );
      const style = edgeToneForRun(peer);
      const depLabel =
        peer.status === "pending" &&
        Array.isArray(peer.depends_on) &&
        peer.depends_on.length > 0
          ? "⏳ depends_on"
          : undefined;
      edges.push({
        id: `dispatch:${fromId}->${peer.id}`,
        clusterId: root.id,
        fromId,
        toId: peer.id,
        kind: "dispatch",
        tone: style.tone,
        animated: style.animated,
        label: depLabel,
      });
    });
    cursorX += col.width;
  }

  // Compute Sandbox Isolation Domain Frame around Agent Nodes when team has peers
  if (descendants.length > 0) {
    const agentNodes = nodes.filter(
      (n) => n.kind === "lead" || n.kind === "peer",
    );
    const readonlyCount = agentNodes.filter(
      (n) => n.run?.sandbox_mode === "readonly",
    ).length;
    const isolatedCount = agentNodes.filter(
      (n) =>
        n.run?.sandbox_mode === "isolated" ||
        n.run?.sandbox_mode === "orbstack",
    ).length;
    let minAX = Infinity,
      minAY = Infinity,
      maxAX = -Infinity,
      maxAY = -Infinity;
    for (const an of agentNodes) {
      minAX = Math.min(minAX, an.x);
      minAY = Math.min(minAY, an.y);
      maxAX = Math.max(maxAX, an.x + an.width);
      maxAY = Math.max(maxAY, an.y + an.height);
    }
    const branchTag = root.branch_name || `ensemble/${root.id}`;
    const zoneLabel =
      isolatedCount > 0
        ? `沙盒拓扑: 共享主干 ${branchTag} + ${isolatedCount} 独立子沙盒`
        : readonlyCount > 0
          ? `沙盒拓扑: ${branchTag} (${readonlyCount} 只读核验节点)`
          : `团队共享隔离工作树 · ${branchTag}`;
    sandboxZones.push({
      id: `sb:${root.id}`,
      clusterId: root.id,
      kind:
        isolatedCount > 0
          ? "isolated"
          : readonlyCount === descendants.length
            ? "readonly"
            : "shared_worktree",
      label: zoneLabel,
      branch: branchTag,
      x: minAX - 12,
      y: minAY - 24,
      width: maxAX - minAX + 24,
      height: maxAY - minAY + 34,
    });
  }

  // Peer-to-Peer Protocol Arcs (Critique / Rebuttal / Finding / Ack No-Wake)
  interface PairStat {
    a: string;
    b: string;
    aToB: number;
    bToA: number;
    noWakeCount: number;
    kinds: Set<string>;
  }
  const pairStats = new Map<string, PairStat>();
  for (const post of posts) {
    if (post.kind === "decision") continue;
    const from = post.from_run;
    const to = post.to_run;
    if (!from || !to || to === "*" || from === to) continue;
    if (!agentNodeIds.has(from) || !agentNodeIds.has(to)) continue;

    const [a, b] = from < to ? [from, to] : [to, from];
    const involvesLead = a === root.id || b === root.id;
    const k = (post.kind || "message").toLowerCase();
    if (
      involvesLead &&
      k !== "critique" &&
      k !== "rebuttal" &&
      k !== "question" &&
      k !== "blocker"
    ) {
      continue;
    }

    const key = `${a}::${b}`;
    let st = pairStats.get(key);
    if (!st) {
      st = { a, b, aToB: 0, bToA: 0, noWakeCount: 0, kinds: new Set<string>() };
      pairStats.set(key, st);
    }
    if (from === a) st.aToB++;
    else st.bToA++;
    if (post.no_wake || k === "ack" || k === "fyi") st.noWakeCount++;
    st.kinds.add(k);
  }

  for (const st of pairStats.values()) {
    const total = st.aToB + st.bToA;
    const bidir = st.aToB > 0 && st.bToA > 0;
    const fromId = st.aToB >= st.bToA ? st.a : st.b;
    const toId = fromId === st.a ? st.b : st.a;
    const allNoWake = st.noWakeCount === total;
    const hasDebate = st.kinds.has("critique") || st.kinds.has("rebuttal");
    edges.push({
      id: `mail:${st.a}<->${st.b}`,
      clusterId: root.id,
      fromId,
      toId,
      kind: "peer_mail",
      tone: allNoWake ? "neutral" : hasDebate ? "purple" : "blue",
      animated: !allNoWake && isRunLive(rollup.effectiveStatus),
      dashed: true,
      count: total,
      bidirectional: bidir,
      pairRunIds: [st.a, st.b],
      label: dominantMailKindLabel(st.kinds, total, allNoWake),
    });
  }

  // Column K+1..M: First-Class Shared Task DAG Nodes & Claim / Dependency Edges
  const taskNodeIds = new Set<string>();
  const upstreamOfSomeTask = new Set<string>();

  if (taskCols.length > 0) {
    taskCols.forEach((tcol, colIdx) => {
      cursorX += colIdx === 0 ? COL_GAP : TASK_COL_GAP;
      const startY =
        CLUSTER_PAD_TOP + Math.round((contentHeight - tcol.height) / 2);
      tcol.items.forEach((task, rIdx) => {
        const x = cursorX;
        const y = startY + rIdx * (TASK_H + TASK_ROW_GAP);
        const nodeId = `task:${task.id}`;
        taskNodeIds.add(task.id);
        nodes.push({
          id: nodeId,
          kind: "task",
          clusterId: root.id,
          run: root,
          task,
          projectName: rollup.projectName,
          rollup,
          claimedTasks: [task],
          clusterTasks: tasks,
          clusterPosts: posts,
          x,
          y,
          width: TASK_W,
          height: TASK_H,
          depth: maxAgentDepth + 1 + tcol.rank,
        });

        // Agent -> Task Claim / Assignee Edge
        const agentId = resolveTaskAgentId(task, members);
        if (agentId && agentNodeIds.has(agentId)) {
          const isAssignedOnly = !task.owner_run_id && Boolean(task.assignee);
          edges.push({
            id: `claim:${agentId}->${nodeId}`,
            clusterId: root.id,
            fromId: agentId,
            toId: nodeId,
            kind: "task_claim",
            tone:
              task.status === "done"
                ? "green"
                : task.status === "in_progress"
                  ? "blue"
                  : "purple",
            animated: task.status === "in_progress",
            dashed: isAssignedOnly,
            label: isAssignedOnly ? `指派:${task.assignee}` : undefined,
          });
        }
      });
      cursorX += TASK_W;
    });

    // Task -> Task Dependency Gate Edges (`blocked_by`)
    for (const task of tasks) {
      if (!task.blocked_by) continue;
      for (const depId of task.blocked_by) {
        if (!taskNodeIds.has(depId)) continue;
        upstreamOfSomeTask.add(depId);
        edges.push({
          id: `tdep:task:${depId}->task:${task.id}`,
          clusterId: root.id,
          fromId: `task:${depId}`,
          toId: `task:${task.id}`,
          kind: "task_dep",
          tone:
            task.status === "done"
              ? "green"
              : task.status === "failed"
                ? "red"
                : "amber",
          animated: task.status === "in_progress",
          label: "解锁",
        });
      }
    }
  }

  // Final Column: Quiescence Synthesis, Safety Guard & Deliverable Hub
  if (hasOrchestration) {
    cursorX += COL_GAP;
    const convId = `conv:${root.id}`;
    const convY = CLUSTER_PAD_TOP + Math.round((contentHeight - CONV_H) / 2);
    nodes.push({
      id: convId,
      kind: "convergence",
      clusterId: root.id,
      run: root,
      approvals,
      projectName: rollup.projectName,
      rollup,
      claimedTasks: [],
      clusterTasks: tasks,
      clusterPosts: posts,
      x: cursorX,
      y: convY,
      width: CONV_W,
      height: CONV_H,
      depth: maxAgentDepth + taskCols.length + 2,
    });

    const converged = isTerminalStatus(root.status) && root.status === "done";
    if (tasks.length > 0) {
      // Connect terminal sink tasks in the Task DAG into the Quiescence & Guard Gate
      const sinkTasks = tasks.filter((t) => !upstreamOfSomeTask.has(t.id));
      for (const st of sinkTasks) {
        edges.push({
          id: `conv:task:${st.id}->${convId}`,
          clusterId: root.id,
          fromId: `task:${st.id}`,
          toId: convId,
          kind: "converge",
          tone: converged
            ? "green"
            : st.status === "in_progress"
              ? "blue"
              : "amber",
          animated: st.status === "in_progress",
          dashed: true,
        });
      }
      // Also connect any leaf agent that did not claim a task (e.g. pure reviewer) into convergence
      const agentsWithTasks = new Set<string>();
      for (const t of tasks) {
        const aid = resolveTaskAgentId(t, members);
        if (aid) agentsWithTasks.add(aid);
      }
      for (const peer of descendants) {
        if (!agentsWithTasks.has(peer.id) && !spawnedChildrenCount.get(peer.id)) {
          const st = edgeToneForRun(peer);
          edges.push({
            id: `conv:${peer.id}->${convId}`,
            clusterId: root.id,
            fromId: peer.id,
            toId: convId,
            kind: "converge",
            tone: st.animated ? st.tone : converged ? "green" : "amber",
            animated: st.animated,
            dashed: true,
          });
        }
      }
    } else {
      const leafAgents =
        descendants.length > 0
          ? descendants.filter((p) => !spawnedChildrenCount.get(p.id))
          : [root];
      for (const src of leafAgents) {
        const st = edgeToneForRun(src);
        edges.push({
          id: `conv:${src.id}->${convId}`,
          clusterId: root.id,
          fromId: src.id,
          toId: convId,
          kind: "converge",
          tone: st.animated ? st.tone : converged ? "green" : "amber",
          animated: st.animated,
          dashed: true,
        });
      }
    }
    cursorX += CONV_W;
  }

  const extraTop = sandboxZones.length > 0 ? 12 : 0;
  const width = cursorX + CLUSTER_PAD_X;
  const height = CLUSTER_PAD_TOP + contentHeight + CLUSTER_PAD_BOTTOM + extraTop;

  return {
    id: root.id,
    root,
    rollup,
    width,
    height,
    isLive: isRunLive(rollup.effectiveStatus),
    sandboxZones,
    swimlanes: [],
    nodes,
    edges,
  };
}

/**
 * Mode 2: Temporal Multi-Turn Wakeup & Causality Swimlanes
 * Plots each Actor (Lead + Teammates) as a horizontal lane and arranges every
 * scheduled Turn (`Turn #1..#N`) chronologically left-to-right with cross-lane
 * causal arrows showing WHO woke WHOM (spawn, mailbox critique, task unblock, quiescence).
 */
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

  // Sort globally by timestamp (breaking ties by laneIdx then seq) and assign compact causal columns
  const sorted = [...allTurnItems].sort((a, b) => {
    if (a.ts !== b.ts) return a.ts - b.ts;
    if (a.laneIdx !== b.laneIdx) return a.laneIdx - b.laneIdx;
    return a.chip.seq - b.chip.seq;
  });

  // Compact column assignment: turns within 2.5s on DIFFERENT lanes can share a parallel time slice column;
  // turns on the SAME lane strictly advance column index!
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
      roleLabel: m.depth === 0 ? "TEAM LEAD" : `PEER · d${m.depth}`,
      sandboxLabel: m.sandbox_mode || "shared-wt",
      status: m.status,
      x: CLUSTER_PAD_X,
      y: ly,
      width: lanesWidth,
      height: LANE_H,
    });
  });

  // Place Turn Block Nodes along their lanes & connect same-agent Idle Lifelines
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
      projectName: rollup.projectName,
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

  // 1. Same-agent Lifeline rails (`Turn k --idle--> Turn k+1`)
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

  // 2. Cross-lane Causal Arrows (Spawn, Mailbox Wakeup, Quiescence Wakeup)
  for (const item of allTurnItems) {
    // a) Spawn causality: Parent's active turn -> Child's Turn #1
    if (item.chip.seq === 1 && item.run.depth > 0) {
      const pid = parentOf.get(item.run.id) || root.id;
      const pTurns = turnsByRun.get(pid) || [];
      let spawner = pTurns[0];
      for (const pt of pTurns) {
        if (pt.ts <= item.ts + 1000) spawner = pt;
      }
      if (spawner) {
        edges.push({
          id: `cspawn:${spawner.nodeId}->${item.nodeId}`,
          clusterId: root.id,
          fromId: spawner.nodeId,
          toId: item.nodeId,
          kind: "dispatch",
          tone: "green",
          animated: !item.turn.finished_at && isRunLive(item.run.status),
          label: "派生",
        });
      }
    }

    // b) Mailbox Wakeup causality: latest incoming Post from a peer before this turn started -> this Turn!
    if (item.chip.trigger === "mailbox") {
      const candidates = posts.filter(
        (p) =>
          p.from_run !== item.run.id &&
          p.from_run !== "human" &&
          (p.to_run === item.run.id || p.to_run === "*") &&
          createdMs(p.created_at) <= item.ts + 2000,
      );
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

    // c) Quiescence Synthesis causality: last completed teammate turn -> Lead's `team-quiesced` synthesis turn!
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
    if (!q) return true;
    const goalText = runRootGoal(fam.root).toLowerCase();
    const labelText = (fam.root.label || "").toLowerCase();
    const projText = fam.rollup.projectName.toLowerCase();
    if (
      goalText.includes(q) ||
      labelText.includes(q) ||
      projText.includes(q) ||
      fam.root.id.toLowerCase().includes(q)
    ) {
      return true;
    }
    return fam.members.some(
      (m) =>
        (m.label || "").toLowerCase().includes(q) ||
        m.id.toLowerCase().includes(q),
    );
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

  const rawClusters = chosen.map((fam) =>
    visualMode === "swimlane" ? layoutSwimlaneCluster(fam) : layoutDagCluster(fam),
  );

  // Swimlanes stack cleanly in 1 column; spatial DAG uses 2 columns when >= 3 clusters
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
  // Vertical or slight overlap between parallel turns on different swimlanes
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
