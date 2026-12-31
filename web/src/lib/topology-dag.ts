// [INPUT]: 依赖 ../types 实体类型、./utils 终态判定与 ./topology-types 布局常量和家族树模型
// [OUTPUT]: 导出空间编排 DAG 簇布局算法 layoutDagCluster（含沙盒域框、质询唤醒弧、共享任务池 DAG 与静默收敛门）
// [POS]: web/src/lib 的空间拓扑 DAG 布局器，保留隐藏已完成后的收敛门语义，由 topology-layout.ts 在 visualMode === "dag" 时调用
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type { Run, TeamTask } from "../types";
import { isSwarmGatewayRun, isTerminalStatus, runSandboxLabel } from "./utils";
import {
  buildTurnChips,
  CLUSTER_PAD_BOTTOM,
  CLUSTER_PAD_TOP,
  CLUSTER_PAD_X,
  COL_GAP,
  compareStableRuns,
  computeTaskRanks,
  CONV_H,
  CONV_W,
  dominantMailKindLabel,
  edgeToneForRun,
  isRunLive,
  LEAD_H,
  LEAD_W,
  MAX_SINGLE_COL_PEERS,
  PEER_H,
  PEER_W,
  type RawCluster,
  resolveTaskAgentId,
  ROW_GAP,
  SUBCOL_GAP,
  TASK_COL_GAP,
  TASK_H,
  TASK_ROW_GAP,
  TASK_W,
  type TeamFamily,
  type TopologyEdge,
  type TopologyNode,
  type TopologySandboxZone,
} from "./topology-types";

export function layoutDagCluster(fam: TeamFamily): RawCluster {
  const { root, members, parentOf, depthOf, tasks, posts, approvals, rollup } =
    fam;
  const descendants = members.slice(1);
  const hasOrchestration =
    descendants.length > 0 ||
    tasks.length > 0 ||
    posts.length > 0 ||
    approvals.length > 0 ||
    Boolean(fam.preserveConvergence);

  const tasksByOwner = new Map<string, TeamTask[]>();
  for (const t of tasks) {
    const aid = resolveTaskAgentId(t, members);
    if (!aid) continue;
    const arr = tasksByOwner.get(aid);
    if (arr) arr.push(t);
    else tasksByOwner.set(aid, [t]);
  }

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
        projectName: fam.projectNamesById?.get(peer.project_id) || rollup.projectName,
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

  if (descendants.length > 0) {
    const agentNodes = nodes.filter(
      (n) => n.kind === "lead" || n.kind === "peer",
    );
    const gatewayRoot = isSwarmGatewayRun(root);
    const readonlyCount = agentNodes.filter(
      (n) => runSandboxLabel(n.run, "shared-wt") === "readonly",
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
    const zoneLabel = gatewayRoot
      ? isolatedCount > 0
        ? `沙盒拓扑: 只读入口 + ${isolatedCount} 独立子沙盒`
        : readonlyCount > 0
          ? `沙盒拓扑: 只读入口 (${readonlyCount} 只读节点)`
          : "沙盒拓扑: 只读入口代理"
      : isolatedCount > 0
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
          : readonlyCount === agentNodes.length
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
    hiddenMemberCount: 0,
    sandboxZones,
    swimlanes: [],
    nodes,
    edges,
  };
}
