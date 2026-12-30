// [INPUT]: 依赖 react、lucide-react、../../lib/api、../../lib/topology-layout、../../lib/utils、../ui/primitives 与 ./TopologyNodeCard
// [OUTPUT]: 导出 TopologyRunMetaCard 运行态元数据面板与 TopologyLiveActivity 实时日志尾面板组件
// [POS]: web/src/components/topology 的运行态详情子模块，为检视抽屉提供结构化元数据网格与活跃流日志拉取
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useEffect, useState } from "react";
import {
  Activity,
  Bot,
  Box,
  ChevronDown,
  ChevronUp,
  Clock3,
  Coins,
  Cpu,
  Folder,
  FolderGit2,
  GitBranch,
  Layers,
  LoaderCircle,
  RefreshCw,
  Terminal,
} from "lucide-react";

import { api } from "../../lib/api";
import {
  type TopologyNode,
  topologySandboxLabel,
} from "../../lib/topology-layout";
import {
  fmtDur,
  fmtTok,
  isActivelyRunningStatus,
  isSwarmGatewayRun,
  liveElapsedMs,
  relTime,
  runAgentLabel,
  runModelLabel,
  statusLabel,
  statusTone,
} from "../../lib/utils";
import type { Run } from "../../types";
import { Badge, LivePingDot, LiveWaveBars } from "../ui/primitives";
import { extractLiveHeadline } from "./TopologyNodeCard";

function formatUsdCost(cost?: number): string {
  const value = cost || 0;
  if (value <= 0) return "$0.00";
  if (value < 0.01) return `$${value.toFixed(4)}`;
  return `$${value.toFixed(2)}`;
}

function formatRunRoleMode(run: Run): string {
  if (run.mode === "swarm") {
    return isSwarmGatewayRun(run)
      ? "无组长蜂群 · 入口"
      : `无组长蜂群 · 工蜂 d${run.depth}`;
  }
  if (run.mode === "team") return `组长协作 · d${run.depth}`;
  if (run.mode === "chief") return `常驻总管 · d${run.depth}`;
  return `单兵执行 · d${run.depth}`;
}

function trimLogTail(raw: string, maxChars = 4800): string {
  const text = raw.trim();
  if (text.length <= maxChars) return text;
  return `…\n${text.slice(text.length - maxChars)}`;
}

export function TopologyRunMetaCard({
  node,
  nowMs,
}: {
  node: TopologyNode;
  nowMs: number;
}) {
  const run = node.run;
  if (!run) return null;

  const isRunning = isActivelyRunningStatus(run.status);
  const agent = runAgentLabel(run);
  const model = runModelLabel(run);
  const sandbox = topologySandboxLabel(run);
  const roleMode = formatRunRoleMode(run);
  const totalTurns = Math.max(run.turns?.length || 0, node.turn?.seq || 1);
  const turnBadge =
    node.kind === "turn" && node.turn
      ? `第 ${node.turn.seq}/${totalTurns} 轮`
      : `${totalTurns} 轮`;

  const elapsedMs = liveElapsedMs(run, nowMs);
  const elapsedText = elapsedMs > 0 ? fmtDur(elapsedMs) : "<1s";
  const updatedText = relTime(run.updated_at);
  const inTok = run.input_tokens || 0;
  const outTok = run.output_tokens || 0;
  const totalTok = inTok + outTok;

  const turn = node.kind === "turn" ? node.turn : undefined;
  const turnElapsedMs = turn
    ? turn.duration_ms ||
      (!turn.finished_at && isRunning
        ? Math.max(
            1000,
            nowMs - new Date(turn.created_at || run.updated_at).getTime(),
          )
        : 0)
    : 0;
  const turnTokens =
    turn && ((turn.input_tokens || 0) > 0 || (turn.output_tokens || 0) > 0)
      ? (turn.input_tokens || 0) + (turn.output_tokens || 0)
      : 0;

  return (
    <section
      data-testid="topology-run-meta"
      className="space-y-2 rounded-lg border border-[var(--border)] bg-[var(--surface)]/90 p-2.5 text-[11px]"
    >
      <div className="flex flex-wrap items-center justify-between gap-1.5 border-b border-[var(--border)]/70 pb-2">
        <div className="flex flex-wrap items-center gap-1.5">
          <Badge tone={isRunning ? "green" : statusTone(run.status)} mono>
            {isRunning && (
              <LivePingDot
                tone={run.status === "verifying" ? "amber" : "green"}
              />
            )}
            {statusLabel(run.status)}
          </Badge>
          <span className="inline-flex items-center gap-1 rounded bg-[var(--surface-hover)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--foreground)]">
            <Layers className="h-2.5 w-2.5 text-[var(--subtle-foreground)]" />
            {roleMode}
          </span>
        </div>
        <span className="font-mono text-[10px] text-[var(--subtle-foreground)] tabular">
          {turnBadge}
        </span>
      </div>

      <div className="grid grid-cols-2 gap-x-3 gap-y-2">
        <div className="min-w-0">
          <div className="text-[9.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
            AGENT
          </div>
          <div className="mt-0.5 flex items-center gap-1 font-mono text-[11px] font-medium text-[var(--foreground)]">
            <Bot className="h-3 w-3 shrink-0 text-[var(--blue)]" />
            <span className="truncate" title={agent}>
              {agent}
            </span>
          </div>
        </div>

        <div className="min-w-0">
          <div className="text-[9.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
            MODEL
          </div>
          <div className="mt-0.5 flex items-center gap-1 font-mono text-[11px] font-medium text-[var(--foreground)]">
            <Cpu className="h-3 w-3 shrink-0 text-[var(--purple)]" />
            <span className="truncate" title={model}>
              {model}
            </span>
          </div>
        </div>

        <div className="min-w-0">
          <div className="text-[9.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
            SANDBOX
          </div>
          <div className="mt-0.5 flex items-center gap-1 font-mono text-[10.5px] text-[var(--muted-foreground)]">
            <Box className="h-3 w-3 shrink-0 text-[var(--subtle-foreground)]" />
            <span
              data-testid="topology-inspector-sandbox"
              className="truncate"
              title={`sandbox: ${sandbox}`}
            >
              sandbox: {sandbox}
            </span>
          </div>
        </div>

        <div className="min-w-0">
          <div className="text-[9.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
            耗时 / 更新
          </div>
          <div className="mt-0.5 flex items-center gap-1 font-mono text-[10.5px] text-[var(--foreground)] tabular">
            <Clock3
              className={`h-3 w-3 shrink-0 ${isRunning ? "text-[var(--green)]" : "text-[var(--subtle-foreground)]"}`}
            />
            <span className="truncate">
              {elapsedText}
              {updatedText ? ` · ${updatedText}` : ""}
            </span>
          </div>
        </div>

        <div className="min-w-0">
          <div className="text-[9.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
            TOKENS
          </div>
          <div
            className="mt-0.5 flex items-center gap-1 font-mono text-[10.5px] text-[var(--foreground)] tabular"
            title={`输入 ${inTok} / 输出 ${outTok} / 总计 ${totalTok}`}
          >
            <Activity className="h-3 w-3 shrink-0 text-[var(--subtle-foreground)]" />
            <span className="truncate">
              {totalTok > 0
                ? `${fmtTok(totalTok)} (${fmtTok(inTok) || `${inTok}`}/${fmtTok(outTok) || `${outTok}`})`
                : "0 tok"}
            </span>
          </div>
        </div>

        <div className="min-w-0">
          <div className="text-[9.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
            费用
          </div>
          <div className="mt-0.5 flex items-center gap-1 font-mono text-[10.5px] text-[var(--foreground)] tabular">
            <Coins className="h-3 w-3 shrink-0 text-[var(--amber)]" />
            <span>{formatUsdCost(run.cost_usd)}</span>
          </div>
        </div>
      </div>

      <div className="space-y-1 border-t border-[var(--border)]/70 pt-2 font-mono text-[10px] text-[var(--muted-foreground)]">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {node.projectName && (
            <span
              className="inline-flex min-w-0 items-center gap-1"
              title={`项目: ${node.projectName}`}
            >
              <FolderGit2 className="h-3 w-3 shrink-0 text-[var(--subtle-foreground)]" />
              <span className="truncate">{node.projectName}</span>
            </span>
          )}
          {run.branch_name && (
            <span
              className="inline-flex min-w-0 items-center gap-1 text-[var(--green)]"
              title={`分支: ${run.branch_name}`}
            >
              <GitBranch className="h-3 w-3 shrink-0" />
              <span className="truncate">{run.branch_name}</span>
            </span>
          )}
        </div>
        {run.worktree_path && (
          <div
            className="flex min-w-0 items-center gap-1 text-[var(--subtle-foreground)]"
            title={run.worktree_path}
          >
            <Folder className="h-3 w-3 shrink-0" />
            <span className="truncate">{run.worktree_path}</span>
          </div>
        )}
      </div>

      {turn && (
        <div
          data-testid="topology-turn-meta"
          className="flex flex-wrap items-center gap-x-2.5 gap-y-1 border-t border-[var(--border)]/70 pt-2 font-mono text-[10px] text-[var(--muted-foreground)] tabular"
        >
          <span className="font-semibold text-[var(--purple)]">
            Turn #{turn.seq}
          </span>
          <span>by {turn.created_by || "human"}</span>
          {turnElapsedMs > 0 && <span>耗时 {fmtDur(turnElapsedMs)}</span>}
          {turnTokens > 0 && <span>{fmtTok(turnTokens)}</span>}
          {turn.cost_usd ? (
            <span>费用 {formatUsdCost(turn.cost_usd)}</span>
          ) : null}
        </div>
      )}
    </section>
  );
}

export function TopologyLiveActivity({
  run,
  headline,
  testId,
}: {
  run: Run;
  headline?: string;
  testId?: string;
}) {
  const [logText, setLogText] = useState("");
  const [loading, setLoading] = useState(true);
  const [logOpen, setLogOpen] = useState(true);
  const [refreshTick, setRefreshTick] = useState(0);
  const isRunning = isActivelyRunningStatus(run.status);

  useEffect(() => {
    setLogText("");
    setLoading(true);
  }, [run.id]);

  useEffect(() => {
    if (!isRunning) {
      setLoading(false);
      return;
    }
    let cancelled = false;
    const pull = async () => {
      try {
        const res = await api.getLiveLog(run.id);
        if (!cancelled) {
          setLogText(res?.log || "");
          setLoading(false);
        }
      } catch {
        if (!cancelled) setLoading(false);
      }
    };
    void pull();
    const timer = window.setInterval(() => void pull(), 2500);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [isRunning, refreshTick, run.id]);

  const activeHeadline =
    headline ||
    extractLiveHeadline(logText) ||
    (run.status === "verifying"
      ? "正在执行自动验收门禁..."
      : run.status === "pending"
        ? "等待调度槽位启动..."
        : "正在推理与调度工具...");
  const visibleTail = trimLogTail(logText);

  return (
    <section
      data-testid={testId || "topology-live-activity"}
      className="space-y-2 rounded-lg border border-[var(--green)]/30 bg-[var(--green-bg)]/35 p-2.5"
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-1.5 text-[11px] font-medium text-[var(--green)]">
          {isRunning ? (
            <LiveWaveBars />
          ) : (
            <LoaderCircle className="h-3.5 w-3.5 shrink-0 animate-spin" />
          )}
          <span className="truncate" title={activeHeadline}>
            {activeHeadline}
          </span>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          {isRunning && (
            <button
              type="button"
              aria-label="刷新实时日志"
              title="刷新实时日志"
              onClick={() => setRefreshTick((v) => v + 1)}
              className="cursor-pointer rounded p-1 text-[var(--subtle-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
            >
              <RefreshCw className="h-3 w-3" />
            </button>
          )}
          <button
            type="button"
            data-testid="topology-live-log-toggle"
            onClick={() => setLogOpen((v) => !v)}
            className="inline-flex cursor-pointer items-center gap-0.5 rounded px-1.5 py-0.5 font-mono text-[10px] text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
          >
            <Terminal className="h-3 w-3" />
            {logOpen ? "收起日志" : "实时日志"}
            {logOpen ? (
              <ChevronUp className="h-3 w-3" />
            ) : (
              <ChevronDown className="h-3 w-3" />
            )}
          </button>
        </div>
      </div>

      {logOpen && (
        <pre
          data-testid="topology-live-log"
          className="max-h-56 overflow-y-auto whitespace-pre-wrap break-words rounded-md border border-[var(--border)] bg-[var(--code-bg)] p-2.5 font-mono text-[10.5px] leading-relaxed text-[var(--muted-foreground)]"
        >
          {visibleTail ||
            (loading ? "正在加载实时流日志..." : "等待实时流输出...")}
        </pre>
      )}
    </section>
  );
}
