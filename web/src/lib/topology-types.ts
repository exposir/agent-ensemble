// [INPUT]: 依赖 ../types 领域实体类型与 ./utils 状态/时间格式化工具
// [OUTPUT]: 导出拓扑画布全部数据结构（含 hiddenMemberCount 与隐藏计数）、布局常量、buildTurnChips、topologyRoleLabel、topologySandboxLabel、buildTeamFamilies、computeTaskRanks 与 resolveTaskAgentId
// [POS]: web/src/lib 拓扑引擎的类型与家族树聚合底座，供 topology-dag.ts、topology-visibility.ts 与 topology-layout.ts 共享
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type {
  Approval,
  Post,
  Project,
  Run,
  RunStatus,
  RunTurn,
  TeamTask,
} from "../types";
import {
  isSwarmGatewayRun,
  isTerminalStatus,
  runRootGoal,
  runSandboxLabel,
} from "./utils";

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
  agentLabel: string;
  modelLabel: string;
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
  hiddenMemberCount: number;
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
    hiddenMembers: number;
    hideableMembers: number;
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
  hideCompleted?: boolean;
  keepRunIds?: readonly string[];
}

export const LEAD_W = 294;
export const LEAD_H = 156;
export const PEER_W = 278;
export const PEER_H = 140;
export const TASK_W = 236;
export const TASK_H = 86;
export const CONV_W = 252;
export const CONV_H = 152;

export const COL_GAP = 104;
export const TASK_COL_GAP = 68;
export const SUBCOL_GAP = 28;
export const ROW_GAP = 36;
export const TASK_ROW_GAP = 20;
export const CLUSTER_PAD_X = 28;
export const CLUSTER_PAD_TOP = 54;
export const CLUSTER_PAD_BOTTOM = 28;
export const CLUSTER_GAP_X = 72;
export const CLUSTER_GAP_Y = 58;
export const MAX_SINGLE_COL_PEERS = 6;

export const LANE_HEADER_W = 212;
export const TURN_W = 224;
export const TURN_H = 96;
export const TURN_COL_GAP = 54;
export const LANE_H = 122;
export const LANE_GAP = 12;

export function createdMs(iso?: string): number {
  const t = Date.parse(iso || "");
  return Number.isFinite(t) ? t : 0;
}

export function compareStableRuns(a: Run, b: Run): number {
  const d = createdMs(a.created_at) - createdMs(b.created_at);
  if (d !== 0) return d;
  return a.id.localeCompare(b.id);
}

export function isRunLive(status: RunStatus): boolean {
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
      const initLabel = isSwarmGatewayRun(run)
        ? "评估派发"
        : run.depth === 0
          ? "拆解"
          : "执行";
      return {
        seq,
        trigger: "init",
        label: `T${seq} ${initLabel}`,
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

export function topologyRoleLabel(run: Run): string {
  if (isSwarmGatewayRun(run)) return "SWARM GATEWAY";
  return run.depth === 0 ? "TEAM LEAD" : `PEER · d${run.depth}`;
}

export function topologySandboxLabel(run: Run): string {
  return runSandboxLabel(run, "shared-wt");
}

export function edgeToneForRun(run: Run): { tone: EdgeTone; animated: boolean } {
  switch (run.status) {
    case "running":
    case "claimed":
    case "verifying":
      return { tone: "blue", animated: true };
    case "idle":
      return { tone: "purple", animated: false };
    case "pending":
      return { tone: "amber", animated: false };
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

export function dominantMailKindLabel(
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

export interface TeamFamily {
  root: Run;
  members: Run[];
  parentOf: Map<string, string>;
  depthOf: Map<string, number>;
  tasks: TeamTask[];
  posts: Post[];
  approvals: Approval[];
  rollup: TopologyClusterRollup;
  projectNamesById?: Map<string, string>;
  preserveConvergence?: boolean;
}

export interface RawCluster {
  id: string;
  root: Run;
  rollup: TopologyClusterRollup;
  width: number;
  height: number;
  isLive: boolean;
  hiddenMemberCount: number;
  sandboxZones: TopologySandboxZone[];
  swimlanes: TopologySwimlaneRow[];
  nodes: TopologyNode[];
  edges: TopologyEdge[];
}

export function buildTeamFamilies(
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
      projectNamesById: projNameById,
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

export function computeTaskRanks(tasks: TeamTask[]): Map<string, number> {
  const byId = new Map<string, TeamTask>();
  for (const t of tasks) byId.set(t.id, t);
  const memo = new Map<string, number>();
  const visiting = new Set<string>();

  const rankOf = (id: string): number => {
    if (memo.has(id)) return memo.get(id)!;
    if (visiting.has(id)) return 0;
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

export function resolveTaskAgentId(
  task: TeamTask,
  members: Run[],
): string | null {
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

export function matchesFamilySearch(fam: TeamFamily, q: string): boolean {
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
      m.id.toLowerCase().includes(q) ||
      (fam.projectNamesById?.get(m.project_id) || "")
        .toLowerCase()
        .includes(q),
  );
}
