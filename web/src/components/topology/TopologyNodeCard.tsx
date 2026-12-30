// [INPUT]: 依赖 react、lucide-react、../../lib/run-display、../../lib/topology-layout、../../lib/utils 与 ../ui/primitives
// [OUTPUT]: 导出 TopologyNodeCard 组件及 extractLiveHeadline / cleanSnippet 文本提取工具（含 Swarm Gateway 只读角色徽标、清洗后展示标题与 agent·model 展示）
// [POS]: web/src/components/topology 的多态画布卡片渲染器（支持 Swarm Gateway / Team Lead、Peer、Task DAG、静默收敛门与泳道轮次块）
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type {
  MouseEvent as ReactMouseEvent,
  PointerEvent as ReactPointerEvent,
} from "react";
import {
  Bot,
  Clock3,
  Coins,
  FolderGit2,
  GitBranch,
  ListTodo,
  ShieldCheck,
} from "lucide-react";

import {
  runDisplayTitle,
  stripSwarmGoalBoilerplate,
} from "../../lib/run-display";
import type { TopologyNode } from "../../lib/topology-layout";
import {
  cn,
  fmtDur,
  fmtTok,
  isActivelyRunningStatus,
  isSwarmGatewayRun,
  isTerminalStatus,
  liveElapsedMs,
  relTime,
  runAgentLabel,
  runModelLabel,
  runRootGoal,
  statusLabel,
  statusTone,
} from "../../lib/utils";
import { Badge, LivePingDot, LiveWaveBars } from "../ui/primitives";

export function extractLiveHeadline(rawLog: string): string {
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

export function cleanSnippet(raw?: string, maxLen = 104): string {
  if (!raw) return "";
  return raw
    .replace(/^#+\s+/gm, "")
    .replace(/[*`>_~]/g, "")
    .replace(/\s+/g, " ")
    .trim()
    .slice(0, maxLen);
}

export function TopologyNodeCard({
  node,
  dimmed,
  isSelected,
  nowMs,
  liveHeadlines,
  runLabelMap,
  onStartNodeDrag,
  onHoverNode,
  onClickNode,
  onDoubleClickNode,
}: {
  node: TopologyNode;
  dimmed: boolean;
  isSelected: boolean;
  nowMs: number;
  liveHeadlines: Record<string, string>;
  runLabelMap: Map<string, string>;
  onStartNodeDrag: (ev: ReactPointerEvent<HTMLElement>, nodeId: string) => void;
  onHoverNode: (nodeId: string | null) => void;
  onClickNode: (node: TopologyNode) => void;
  onDoubleClickNode: (ev: ReactMouseEvent, node: TopologyNode) => void;
}) {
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
        data-topo-interactive
        data-topo-node={node.id}
        data-topo-kind="task"
        onPointerDown={(ev) => onStartNodeDrag(ev, node.id)}
        onPointerEnter={() => onHoverNode(node.id)}
        onPointerLeave={() => onHoverNode(null)}
        onClick={() => onClickNode(node)}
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

  if (node.kind === "convergence") {
    const root = node.run!;
    const converged = isTerminalStatus(root.status) && root.status === "done";
    return (
      <article
        data-topo-interactive
        data-topo-node={node.id}
        data-topo-kind="convergence"
        onPointerDown={(ev) => onStartNodeDrag(ev, node.id)}
        onPointerEnter={() => onHoverNode(node.id)}
        onPointerLeave={() => onHoverNode(null)}
        onClick={() => onClickNode(node)}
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

        <div className="flex items-center justify-between gap-2 font-mono text-[9.5px] text-[var(--subtle-foreground)]">
          <span className="shrink-0 whitespace-nowrap">
            {node.rollup.doneAgents}/{node.rollup.totalAgents} 节点终态
          </span>
          {root.branch_name && root.worktree_path ? (
            <span className="min-w-0 truncate text-[var(--green)]">
              {root.branch_name}
            </span>
          ) : (
            <span className="shrink-0 whitespace-nowrap">空沙盒已回收</span>
          )}
        </div>
      </article>
    );
  }

  if (node.kind === "turn" && node.run && node.turn) {
    const run = node.run;
    const turn = node.turn;
    const chip = node.turnChips?.[0];
    const isLastTurn = (run.turns?.length || 1) === (turn.seq || 1);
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
        data-topo-interactive
        data-topo-node={node.id}
        data-topo-kind="turn"
        onPointerDown={(ev) => onStartNodeDrag(ev, node.id)}
        onPointerEnter={() => onHoverNode(node.id)}
        onPointerLeave={() => onHoverNode(null)}
        onClick={() => onClickNode(node)}
        onDoubleClick={(ev) => onDoubleClickNode(ev, node)}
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
        <div className="flex items-center justify-between gap-2 font-mono text-[9px] text-[var(--subtle-foreground)] tabular">
          <span className="min-w-0 truncate">by {turn.created_by || "human"}</span>
          {turn.cost_usd ? <span className="shrink-0">${turn.cost_usd.toFixed(2)}</span> : null}
        </div>
      </article>
    );
  }

  const run = node.run!;
  const isLead = node.kind === "lead";
  const isActivelyRunning = isActivelyRunningStatus(run.status);
  const tone = isActivelyRunning ? "green" : statusTone(run.status);
  const title = runDisplayTitle(run);
  const liveLine = isActivelyRunning
    ? liveHeadlines[run.id] ||
      (run.status === "verifying"
        ? "正在执行自动验收门禁..."
        : "正在推理与调度工具...")
    : "";
  const elapsedMs = liveElapsedMs(run, nowMs);
  const runTokens = (run.input_tokens || 0) + (run.output_tokens || 0);
  const agentLabel = runAgentLabel(run);
  const modelLabel = runModelLabel(run);
  const agentModelText = `${agentLabel} · ${modelLabel}`;
  const peerCount = Math.max(0, node.rollup.totalAgents - 1);
  const donePeers = Math.max(
    0,
    node.rollup.doneAgents - (run.status === "done" ? 1 : 0),
  );
  const chips = node.turnChips || [];

  return (
    <article
      data-topo-interactive
      data-topo-node={node.id}
      data-topo-kind={node.kind}
      onPointerDown={(ev) => onStartNodeDrag(ev, node.id)}
      onPointerEnter={() => onHoverNode(node.id)}
      onPointerLeave={() => onHoverNode(null)}
      onClick={() => onClickNode(node)}
      onDoubleClick={(ev) => onDoubleClickNode(ev, node)}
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
      <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          {isActivelyRunning && (
            <LivePingDot
              tone={run.status === "verifying" ? "amber" : "green"}
            />
          )}
          <Badge tone={tone} mono>
            {statusLabel(run.status)}
          </Badge>
          {isLead && (
            <Badge tone={isSwarmGatewayRun(run) ? "green" : "neutral"} mono>
              {isSwarmGatewayRun(run) ? "SWARM GATEWAY" : "TEAM LEAD"}
            </Badge>
          )}
          {isLead && peerCount > 0 && (
            <Badge
              tone={node.rollup.runningAgents > 0 ? "green" : "neutral"}
              mono
            >
              <GitBranch className="h-2.5 w-2.5" />
              {donePeers}/{peerCount}
            </Badge>
          )}
          {isLead && isSwarmGatewayRun(run) && (
            <span className="shrink-0 font-mono text-[9.5px] text-[var(--subtle-foreground)]">
              readonly
            </span>
          )}
          {!isLead && (
            <span className="shrink-0 font-mono text-[9.5px] text-[var(--subtle-foreground)]">
              {run.sandbox_mode === "readonly" ? "只读" : `d${node.depth}`}
            </span>
          )}
        </div>
        <span
          className="inline-flex min-w-0 max-w-full items-center gap-1 font-mono text-[10px] text-[var(--subtle-foreground)]"
          title={agentModelText}
        >
          <Bot className="h-3 w-3 shrink-0" />
          <span className="truncate">{agentModelText}</span>
        </span>
      </div>

      <div
        className="truncate text-[12.5px] font-semibold text-[var(--foreground)]"
        title={`${title} (${run.id})`}
      >
        {title}
      </div>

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
              stripSwarmGoalBoilerplate(runRootGoal(run)) ||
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
          {elapsedMs > 0 ? fmtDur(elapsedMs) : relTime(run.updated_at)}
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
}
