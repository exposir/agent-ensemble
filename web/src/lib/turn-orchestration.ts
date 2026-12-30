// [INPUT]: 依赖 ../types 中的 Approval、Post、Run、RunTurn 与 TeamTask 类型
// [OUTPUT]: 导出 TurnOrchestrationPeer、TurnOrchestrationSummary、TurnOrchestrationInput 与 deriveTurnOrchestration 纯计算函数
// [POS]: web/src/lib 的单轮编排事实归因模块，按时间窗口确定性计算每条回答的成员参与、DAG 依赖、质询与宿主执行摘要，供 CenterWorkspace 与 WorkspaceSubcards 消费
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type { Approval, Post, Run, RunTurn, TeamTask } from "../types";

export interface TurnOrchestrationPeer {
  id: string;
  label: string;
}

export interface TurnOrchestrationSummary {
  headline: string;
  badge: string;
  workerCount: number;
  totalWorkers: number;
  hostExecCount: number;
  peers: TurnOrchestrationPeer[];
  relation: string;
}

export interface TurnOrchestrationInput {
  curRun: Run;
  turn: RunTurn;
  turnIndex: number;
  turns: RunTurn[];
  childRuns: Run[];
  teamTasks: TeamTask[];
  teamPosts: Post[];
  approvals: Approval[];
  allFamilyRuns?: Run[];
}

const WINDOW_PAD_MS = 2_000;
const WAKE_ACTORS = new Set(["followup-wave", "task-board", "mailbox"]);

function parseMs(iso?: string | null): number {
  if (!iso) return Number.NaN;
  const ms = Date.parse(iso);
  return Number.isFinite(ms) ? ms : Number.NaN;
}

function inRange(ms: number, lo: number, hi: number): boolean {
  return Number.isFinite(ms) && ms >= lo && ms <= hi;
}

function peerLabel(run: Run): string {
  return (run.label || "").trim() || run.id;
}

function toSortedPeers(runs: Run[]): TurnOrchestrationPeer[] {
  const seen = new Set<string>();
  const out: TurnOrchestrationPeer[] = [];
  for (const r of runs) {
    if (seen.has(r.id)) continue;
    seen.add(r.id);
    out.push({ id: r.id, label: peerLabel(r) });
  }
  out.sort((a, b) => a.label.localeCompare(b.label, undefined, { numeric: true }));
  return out;
}

function normalizeActor(createdBy?: string | null): string {
  return (createdBy || "").trim().toLowerCase();
}

function isWakeActor(createdBy?: string | null): boolean {
  const actor = normalizeActor(createdBy);
  return WAKE_ACTORS.has(actor) || actor.startsWith("peer:");
}

function countHostExecs(
  approvals: Approval[],
  runId: string,
  lo: number,
  hi: number,
  allowTimeless: boolean,
): { total: number; approved: number; rejected: number } {
  let total = 0;
  let approved = 0;
  let rejected = 0;
  for (const a of approvals) {
    if (a.run_id !== runId) continue;
    if (!(a.exec_cmd || "").trim()) continue;
    const ts = parseMs(a.created_at);
    if (Number.isFinite(ts)) {
      if (!inRange(ts, lo, hi)) continue;
    } else if (!allowTimeless) {
      continue;
    }
    total += 1;
    if (a.status === "approved") approved += 1;
    else if (a.status === "rejected") rejected += 1;
  }
  return { total, approved, rejected };
}

function formatHostExecBreakdown(approved: number, rejected: number): string {
  if (rejected <= 0) return "";
  return `${approved} 放行 / ${rejected} 拦截`;
}

function formatDagSuffix(taskCount: number, dagEdgeCount: number): string {
  if (taskCount > 0 && dagEdgeCount > 0) {
    return ` · ${taskCount} 任务 / ${dagEdgeCount} 依赖`;
  }
  if (taskCount > 0) {
    return ` · ${taskCount} 任务`;
  }
  if (dagEdgeCount > 0) {
    return ` · ${dagEdgeCount} 依赖`;
  }
  return "";
}

function taskInWindow(
  task: TeamTask,
  lo: number,
  hi: number,
  allowTimeless: boolean,
): boolean {
  const cMs = parseMs(task.created_at);
  const uMs = parseMs(task.updated_at);
  if (!Number.isFinite(cMs) && !Number.isFinite(uMs)) {
    return allowTimeless;
  }
  return inRange(cMs, lo, hi) || inRange(uMs, lo, hi);
}

function countWindowTasksAndDag(
  tasks: TeamTask[],
  lo: number,
  hi: number,
  allowTimeless: boolean,
): { taskCount: number; dagEdgeCount: number } {
  let taskCount = 0;
  let dagEdgeCount = 0;
  for (const t of tasks) {
    if (!taskInWindow(t, lo, hi, allowTimeless)) continue;
    taskCount += 1;
    if (Array.isArray(t.blocked_by) && t.blocked_by.length > 0) {
      dagEdgeCount += t.blocked_by.length;
    }
  }
  return { taskCount, dagEdgeCount };
}

function childActiveInWindow(
  child: Run,
  lo: number,
  hi: number,
  windowPostSenders: Set<string>,
  allowTimeless: boolean,
): boolean {
  const createdMs = parseMs(child.created_at);
  if (inRange(createdMs, lo, hi)) return true;

  const hasTurns = Array.isArray(child.turns) && child.turns.length > 0;
  if (hasTurns) {
    for (const ct of child.turns!) {
      const ctStart = parseMs(ct.created_at);
      const ctEnd = parseMs(ct.finished_at);
      if (inRange(ctStart, lo, hi) || inRange(ctEnd, lo, hi)) return true;
      if (
        Number.isFinite(ctStart) &&
        Number.isFinite(ctEnd) &&
        ctStart <= hi &&
        ctEnd >= lo
      ) {
        return true;
      }
    }
  } else {
    const updatedMs = parseMs(child.updated_at);
    const finishedMs = parseMs(child.finished_at);
    if (inRange(updatedMs, lo, hi) || inRange(finishedMs, lo, hi)) return true;
    if (!Number.isFinite(createdMs) && !Number.isFinite(updatedMs) && allowTimeless) {
      return true;
    }
  }

  return windowPostSenders.has(child.id);
}

function deriveChildRunOrchestration(
  input: TurnOrchestrationInput,
  hostExec: { total: number; approved: number; rejected: number },
): TurnOrchestrationSummary {
  const { curRun, teamTasks, allFamilyRuns = [] } = input;
  const root = allFamilyRuns.find((r) => r.depth === 0 || !r.parent_run_id);
  const isSwarmFamily = curRun.mode === "swarm" || root?.mode === "swarm";
  const siblings = allFamilyRuns.filter(
    (r) => r.depth > 0 && r.id !== curRun.id,
  );
  const siblingCount = siblings.length;
  const label = peerLabel(curRun);

  let ownedTaskCount = 0;
  for (const t of teamTasks) {
    if (
      t.owner_run_id === curRun.id ||
      (!t.owner_run_id &&
        t.assignee &&
        curRun.label &&
        t.assignee.trim() === curRun.label.trim())
    ) {
      ownedTaskCount += 1;
    }
  }

  const hostSuffix =
    hostExec.total > 0
      ? ` · 宿主执行 ${hostExec.total} 次${
          hostExec.rejected > 0
            ? `（${formatHostExecBreakdown(hostExec.approved, hostExec.rejected)}）`
            : ""
        }`
      : "";

  const headline = isSwarmFamily
    ? `平级工蜂 · ${label}（与 ${siblingCount} 名同伴共享黑板 · 认领 ${ownedTaskCount} 任务）${hostSuffix}`
    : `团队成员 · ${label}（直属组长 · 同队 ${siblingCount} 名同伴 · 认领 ${ownedTaskCount} 任务）${hostSuffix}`;

  return {
    headline,
    badge: isSwarmFamily ? "平级工蜂" : "团队成员",
    workerCount: 1,
    totalWorkers: siblingCount + 1,
    hostExecCount: hostExec.total,
    peers: toSortedPeers(siblings),
    relation: isSwarmFamily ? "swarm-peer" : "team-member",
  };
}

export function deriveTurnOrchestration(
  input: TurnOrchestrationInput,
): TurnOrchestrationSummary {
  const {
    curRun,
    turn,
    turnIndex,
    turns,
    childRuns,
    teamTasks,
    teamPosts,
    approvals,
  } = input;

  const rawTurnStart = parseMs(turn.created_at);
  const turnStart = Number.isFinite(rawTurnStart)
    ? rawTurnStart
    : turnIndex === 0
      ? parseMs(curRun.created_at)
      : Number.NaN;
  const nextTurnStart =
    turnIndex + 1 < turns.length ? parseMs(turns[turnIndex + 1]?.created_at) : Number.NaN;
  const rawTurnEnd = parseMs(turn.finished_at);
  const turnEnd = Number.isFinite(rawTurnEnd)
    ? Number.isFinite(turnStart)
      ? Math.max(turnStart, rawTurnEnd)
      : rawTurnEnd
    : Number.isFinite(nextTurnStart)
      ? nextTurnStart
      : Number.POSITIVE_INFINITY;

  const allowTimeless = turns.length <= 1 && !Number.isFinite(turnStart);
  const turnLo = Number.isFinite(turnStart)
    ? turnStart - WINDOW_PAD_MS
    : allowTimeless
      ? Number.NEGATIVE_INFINITY
      : Number.POSITIVE_INFINITY;
  const turnHi = Number.isFinite(turnEnd)
    ? turnEnd + WINDOW_PAD_MS
    : Number.POSITIVE_INFINITY;

  const hostExec = countHostExecs(
    approvals,
    curRun.id,
    turnLo,
    turnHi,
    allowTimeless,
  );

  if (curRun.depth > 0) {
    return deriveChildRunOrchestration(input, hostExec);
  }

  const mode = (curRun.mode || "solo").toLowerCase();
  const isSwarm = mode === "swarm";
  const isTeamLike = mode === "team" || mode === "chief";
  const totalWorkers = childRuns.length;
  const actor = normalizeActor(turn.created_by);

  // Case 1: Quiescence summary turn (`team-quiesced`)
  if (actor === "team-quiesced") {
    let winStart = 0;
    let padStart = WINDOW_PAD_MS;
    for (let i = turnIndex - 1; i >= 0; i -= 1) {
      const prev = turns[i];
      const prevActor = normalizeActor(prev.created_by);
      if (prevActor === "team-quiesced") {
        const prevEnd = parseMs(prev.finished_at) || parseMs(prev.created_at);
        if (Number.isFinite(prevEnd)) {
          winStart = prevEnd;
          padStart = 0;
        }
        break;
      }
      const prevStart = parseMs(prev.created_at);
      if (Number.isFinite(prevStart)) {
        winStart = prevStart;
        padStart = WINDOW_PAD_MS;
      }
      break;
    }

    const qLo = winStart > 0 ? winStart - padStart : 0;
    const qHi = turnHi;

    let critiqueCount = 0;
    const windowPostSenders = new Set<string>();
    for (const p of teamPosts) {
      const pMs = parseMs(p.created_at);
      if (Number.isFinite(pMs)) {
        if (!inRange(pMs, qLo, qHi)) continue;
      } else if (winStart > 0) {
        continue;
      }
      if (p.from_run) windowPostSenders.add(p.from_run);
      if (p.kind === "critique" || p.kind === "rebuttal") {
        critiqueCount += 1;
      }
    }

    const activeWorkers = childRuns.filter((child) =>
      childActiveInWindow(child, qLo, qHi, windowPostSenders, winStart === 0),
    );
    const { taskCount, dagEdgeCount } = countWindowTasksAndDag(
      teamTasks,
      qLo,
      qHi,
      winStart === 0,
    );
    const dagText = formatDagSuffix(taskCount, dagEdgeCount);
    const critiqueText = critiqueCount > 0 ? ` · ${critiqueCount} 次交叉质询` : "";
    const hostSuffix =
      hostExec.total > 0
        ? ` · 宿主执行 ${hostExec.total} 次${
            hostExec.rejected > 0
              ? `（${formatHostExecBreakdown(hostExec.approved, hostExec.rejected)}）`
              : ""
          }`
        : "";

    const active = activeWorkers.length;
    const peers = toSortedPeers(activeWorkers);
    if (isSwarm) {
      return {
        headline: `无组长蜂群 · ${active}/${totalWorkers} 工蜂参与（平级并行${dagText}${critiqueText}）→ Gateway 静默收口${hostSuffix}`,
        badge: "蜂群静默收口",
        workerCount: active,
        totalWorkers,
        hostExecCount: hostExec.total,
        peers,
        relation: "swarm-quiesced",
      };
    }

    return {
      headline: `组长编排 · ${active}/${totalWorkers} 队友参与（Lead → 队友${dagText}${critiqueText} → Lead 收口）${hostSuffix}`,
      badge: "团队收口",
      workerCount: active,
      totalWorkers,
      hostExecCount: hostExec.total,
      peers,
      relation: "team-quiesced",
    };
  }

  // Case 2: Normal human / schedule / steer turn
  const spawned: Run[] = [];
  const spawnedIds = new Set<string>();
  for (const child of childRuns) {
    const createdMs = parseMs(child.created_at);
    if (
      inRange(createdMs, turnLo, turnHi) ||
      (!Number.isFinite(createdMs) && allowTimeless)
    ) {
      spawned.push(child);
      spawnedIds.add(child.id);
    }
  }

  const followupPostMsList: number[] = [];
  for (const p of teamPosts) {
    if (p.tag !== "followup") continue;
    const pMs = parseMs(p.created_at);
    if (inRange(pMs, turnLo, turnHi)) {
      followupPostMsList.push(pMs);
    }
  }
  const earliestFollowupMs =
    followupPostMsList.length > 0 ? Math.min(...followupPostMsList) : Number.NaN;
  const postWakeHi = Number.isFinite(nextTurnStart)
    ? nextTurnStart + WINDOW_PAD_MS
    : Number.POSITIVE_INFINITY;

  const woken: Run[] = [];
  for (const child of childRuns) {
    if (spawnedIds.has(child.id)) continue;
    const hasTurns = Array.isArray(child.turns) && child.turns.length > 0;
    let isWoken = false;
    if (hasTurns) {
      for (const ct of child.turns!) {
        const ctStart = parseMs(ct.created_at);
        if (isWakeActor(ct.created_by) && inRange(ctStart, turnLo, turnHi)) {
          isWoken = true;
          break;
        }
        if (
          Number.isFinite(earliestFollowupMs) &&
          inRange(ctStart, earliestFollowupMs - WINDOW_PAD_MS, postWakeHi)
        ) {
          isWoken = true;
          break;
        }
      }
    } else if (Number.isFinite(earliestFollowupMs)) {
      const uMs = parseMs(child.updated_at);
      if (inRange(uMs, earliestFollowupMs - WINDOW_PAD_MS, postWakeHi)) {
        isWoken = true;
      }
    }
    if (isWoken) woken.push(child);
  }

  const activeList = [...spawned, ...woken];
  const activeCount = activeList.length;
  const { taskCount, dagEdgeCount } = countWindowTasksAndDag(
    teamTasks,
    turnLo,
    turnHi,
    allowTimeless,
  );
  const dagText = formatDagSuffix(taskCount, dagEdgeCount);
  const hostRejectText = formatHostExecBreakdown(
    hostExec.approved,
    hostExec.rejected,
  );
  const hostInlineSuffix =
    hostExec.total > 0
      ? ` · 宿主执行 ${hostExec.total} 次${hostRejectText ? `（${hostRejectText}）` : ""}`
      : "";

  if (activeCount > 0) {
    const peers = toSortedPeers(activeList);
    if (isSwarm) {
      if (spawned.length > 0) {
        return {
          headline: `无组长蜂群 · 本轮派发 ${activeCount} 工蜂（平级并行${dagText}）${hostInlineSuffix}`,
          badge: "无组长蜂群",
          workerCount: activeCount,
          totalWorkers,
          hostExecCount: hostExec.total,
          peers,
          relation: "swarm-dispatch",
        };
      }
      const wakeDetail = dagText ? `（${dagText.replace(/^ · /, "")}）` : "";
      return {
        headline: `无组长蜂群 · 定向唤醒 ${activeCount}/${totalWorkers} 热工蜂${wakeDetail}${hostInlineSuffix}`,
        badge: "定向唤醒",
        workerCount: activeCount,
        totalWorkers,
        hostExecCount: hostExec.total,
        peers,
        relation: "swarm-wake",
      };
    }

    if (isTeamLike) {
      if (spawned.length > 0) {
        return {
          headline: `组长编排 · 本轮派发 ${activeCount} 队友（Lead → 队友${dagText}）${hostInlineSuffix}`,
          badge: "组长编排",
          workerCount: activeCount,
          totalWorkers,
          hostExecCount: hostExec.total,
          peers,
          relation: "team-dispatch",
        };
      }
      return {
        headline: `组长编排 · 定向唤醒 ${activeCount}/${totalWorkers} 队友（Lead → 队友${dagText}）${hostInlineSuffix}`,
        badge: "组长唤醒",
        workerCount: activeCount,
        totalWorkers,
        hostExecCount: hostExec.total,
        peers,
        relation: "team-wake",
      };
    }

    return {
      headline: `协作编排 · 本轮派发 ${activeCount} 成员${dagText ? `（${dagText.replace(/^ · /, "")}）` : ""}${hostInlineSuffix}`,
      badge: "协作编排",
      workerCount: activeCount,
      totalWorkers,
      hostExecCount: hostExec.total,
      peers,
      relation: "dispatch",
    };
  }

  // N === 0: Direct execution / direct answer
  if (hostExec.total > 0) {
    const rejectPrefix = hostRejectText ? `${hostRejectText} · ` : "";
    if (isSwarm) {
      return {
        headline: `入口直办 · 0 工蜂 · 宿主执行 ${hostExec.total} 次（${rejectPrefix}Gateway → Host Exec）`,
        badge: "入口直办",
        workerCount: 0,
        totalWorkers,
        hostExecCount: hostExec.total,
        peers: [],
        relation: "gateway-host-exec",
      };
    }
    if (isTeamLike) {
      return {
        headline: `组长直办 · 0 队友 · 宿主执行 ${hostExec.total} 次（${rejectPrefix}Lead → Host Exec）`,
        badge: "组长直办",
        workerCount: 0,
        totalWorkers,
        hostExecCount: hostExec.total,
        peers: [],
        relation: "lead-host-exec",
      };
    }
    return {
      headline: `单兵直办 · 0 队友 · 宿主执行 ${hostExec.total} 次（${rejectPrefix}Solo → Host Exec）`,
      badge: "单兵直办",
      workerCount: 0,
      totalWorkers,
      hostExecCount: hostExec.total,
      peers: [],
      relation: "solo-host-exec",
    };
  }

  if (isSwarm) {
    return {
      headline: "入口直答 · 0 工蜂",
      badge: "入口直答",
      workerCount: 0,
      totalWorkers,
      hostExecCount: 0,
      peers: [],
      relation: "gateway-direct",
    };
  }
  if (isTeamLike) {
    return {
      headline: "组长直答 · 0 队友",
      badge: "组长直答",
      workerCount: 0,
      totalWorkers,
      hostExecCount: 0,
      peers: [],
      relation: "lead-direct",
    };
  }
  return {
    headline: "单兵直办 · 0 队友",
    badge: "单兵直办",
    workerCount: 0,
    totalWorkers,
    hostExecCount: 0,
    peers: [],
    relation: "solo-direct",
  };
}
