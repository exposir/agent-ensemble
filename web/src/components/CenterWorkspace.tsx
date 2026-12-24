import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import {
  ArrowDown,
  ArrowUpLeft,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Layers,
  ListTodo,
  Mail,
  MessageSquareMore,
  Radio,
  Send,
  ShieldCheck,
  Sparkles,
  Terminal,
  Users,
} from "lucide-react";

import { api } from "../lib/api";
import {
  collectTeamRuns,
  fmtDur,
  fmtTok,
  isManagedWorktree,
  isTerminalStatus,
  relTime,
  resolveRootRun,
  runRootGoal,
  statusLabel,
  statusTone,
} from "../lib/utils";
import { useEnsembleStore } from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import type { Post, Run } from "../types";
import { ApprovalCard } from "./ApprovalCard";
import { ComposerBar } from "./ComposerBar";
import { LiveStreamCard } from "./LiveStreamCard";
import { TeamTaskBoardCard } from "./TeamTaskBoardCard";
import { CopyButton } from "./ui/CopyButton";
import { DialogFrame } from "./ui/dialogs";
import { MarkdownView } from "./ui/MarkdownView";
import { Badge, Button, StatusDot, Textarea } from "./ui/primitives";
import { WorktreeDiffCard } from "./WorktreeDiffCard";

const STARTER_PROMPTS = [
  "审计当前仓库并发与错误处理隐患，拆任务让队友并行取证并交叉核验，给出验证结论",
  "排查最近提交引入的性能或测试稳定性问题，隔离分支补齐回归单测并跑通验证",
  "调研当前核心模块的架构演进方案，对比两种设计并在隔离分支给出可运行原型",
];

function TurnOutputCard({
  output,
  error,
  durationMs,
  tokens,
  costUsd,
}: {
  output?: string;
  error?: string;
  durationMs?: number;
  tokens: number;
  costUsd?: number;
}) {
  const lineCount = useMemo(
    () => (output ? output.split("\n").length : 0),
    [output],
  );
  const [collapsed, setCollapsed] = useState(false);

  return (
    <motion.div
      initial={{ opacity: 0, y: 5 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.14 }}
      className="group rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface)] px-4 py-3.5"
    >
      {output && (
        <div className={collapsed ? "max-h-36 overflow-hidden opacity-80" : ""}>
          <MarkdownView content={output} />
        </div>
      )}
      {error && (
        <div className="mt-2.5 whitespace-pre-wrap break-words rounded-[var(--radius-md)] border border-[var(--red-border)] bg-[var(--red-bg)] px-3 py-2 font-mono text-[12px] text-[var(--red)]">
          {error}
        </div>
      )}
      <div className="mt-2.5 flex items-center justify-between gap-2 border-t border-[var(--border)] pt-2">
        <div className="flex items-center gap-2 font-mono text-[11px] text-[var(--subtle-foreground)] tabular">
          {durationMs ? <span>{fmtDur(durationMs)}</span> : null}
          {tokens ? <span>· {fmtTok(tokens)}</span> : null}
          {costUsd ? <span>· ${costUsd.toFixed(2)}</span> : null}
        </div>
        <div className="flex items-center gap-1 opacity-75 transition-opacity group-hover:opacity-100">
          {lineCount > 24 && (
            <Button
              variant="ghost"
              size="xs"
              onClick={() => setCollapsed((v) => !v)}
            >
              {collapsed ? `展开全文 (${lineCount} 行)` : "折叠"}
            </Button>
          )}
          {output && <CopyButton text={output} showLabel label="复制回答" />}
        </div>
      </div>
    </motion.div>
  );
}

export function CenterWorkspace({ onRefresh }: { onRefresh: () => void }) {
  const overview = useEnsembleStore((s) => s.overview);
  const selectedRunId = useEnsembleStore((s) => s.selectedRunId);
  const selectedProjId = useEnsembleStore((s) => s.selectedProjId);
  const fullRunsById = useEnsembleStore((s) => s.fullRunsById);
  const cacheFullRun = useEnsembleStore((s) => s.cacheFullRun);
  const selectRun = useEnsembleStore((s) => s.selectRun);
  const pushToast = useToastStore((s) => s.pushToast);

  const [teammatesOpen, setTeammatesOpen] = useState(true);
  const [debateOpen, setDebateOpen] = useState(true);
  const [draftSeed, setDraftSeed] = useState("");
  const [showJumpBottom, setShowJumpBottom] = useState(false);

  // Direct human -> specific peer mailbox modal
  const [mailTarget, setMailTarget] = useState<Run | null>(null);
  const [mailBody, setMailBody] = useState("");
  const [mailSending, setMailSending] = useState(false);

  const scrollRef = useRef<HTMLDivElement | null>(null);
  const stickBottomRef = useRef(true);

  const slimRun = useMemo(
    () => overview.runs.find((r) => r.id === selectedRunId) || null,
    [overview.runs, selectedRunId],
  );

  // Lazy full-turn hydration (at most once per (run.id, run.updated_at) — immune to "..." literals or clock skew)
  const hydratedStampRef = useRef<Record<string, string>>({});
  useEffect(() => {
    if (!slimRun) return;
    const stamp = `${slimRun.updated_at}:${slimRun.turns?.length || 0}`;
    if (hydratedStampRef.current[slimRun.id] === stamp) return;
    const cached = useEnsembleStore.getState().fullRunsById[slimRun.id];
    if (
      cached &&
      (cached.turns?.length || 0) >= (slimRun.turns?.length || 0) &&
      cached.updated_at >= slimRun.updated_at
    ) {
      hydratedStampRef.current[slimRun.id] = stamp;
      return;
    }
    const looksCompacted =
      (slimRun.output || "").endsWith("...") ||
      (slimRun.goal || "").endsWith("...") ||
      (slimRun.turns || []).some(
        (t) =>
          (t.output || "").endsWith("...") || (t.prompt || "").endsWith("..."),
      );
    if (!looksCompacted) return;
    hydratedStampRef.current[slimRun.id] = stamp;
    let cancelled = false;
    api
      .getRun(slimRun.id)
      .then((full) => {
        if (!cancelled && full?.id) cacheFullRun(full);
      })
      .catch(() => {
        delete hydratedStampRef.current[slimRun.id];
      });
    return () => {
      cancelled = true;
    };
  }, [cacheFullRun, slimRun]);

  const curRun = useMemo(() => {
    if (!slimRun) return null;
    const full = fullRunsById[slimRun.id];
    if (!full) return slimRun;
    return {
      ...slimRun,
      goal: full.goal || slimRun.goal,
      output: full.output || slimRun.output,
      last_error: full.last_error || slimRun.last_error,
      turns: full.turns && full.turns.length >= (slimRun.turns?.length || 0) ? full.turns : slimRun.turns,
    };
  }, [fullRunsById, slimRun]);

  const curProj = useMemo(
    () =>
      overview.projects.find(
        (p) => p.id === (curRun ? curRun.project_id : selectedProjId),
      ) ||
      overview.projects[0] ||
      null,
    [curRun, overview.projects, selectedProjId],
  );

  const runLabelById = useMemo(() => {
    const m = new Map<string, string>();
    for (const r of overview.runs) m.set(r.id, r.label || r.id);
    return m;
  }, [overview.runs]);

  const resolveActor = useCallback(
    (id?: string) => (id ? runLabelById.get(id) || id : ""),
    [runLabelById],
  );

  const parentRun = useMemo(
    () =>
      curRun?.parent_run_id
        ? overview.runs.find((r) => r.id === curRun.parent_run_id) || null
        : null,
    [curRun, overview.runs],
  );

  const rootRun = useMemo(
    () => resolveRootRun(overview.runs, curRun),
    [curRun, overview.runs],
  );

  const teamMembers = useMemo(
    () => collectTeamRuns(overview.runs, curRun),
    [curRun, overview.runs],
  );

  const childRuns = useMemo(
    () =>
      !curRun
        ? []
        : curRun.id === rootRun?.id
          ? teamMembers.filter((r) => r.id !== rootRun.id)
          : overview.runs.filter((r) => r.parent_run_id === curRun.id),
    [curRun, overview.runs, rootRun?.id, teamMembers],
  );

  const rootRunId = rootRun?.id || "";

  const teamPosts = useMemo(() => {
    if (!rootRunId) return [];
    const memberIds = new Set(teamMembers.map((m) => m.id));
    return overview.posts
      .filter(
        (p) =>
          p.root_run_id === rootRunId ||
          p.channel === `team:${rootRunId}` ||
          memberIds.has(p.from_run),
      )
      .slice()
      .reverse();
  }, [overview.posts, rootRunId, teamMembers]);

  const decisionPosts = useMemo(
    () => teamPosts.filter((p) => p.kind === "decision"),
    [teamPosts],
  );
  const debatePosts = useMemo(
    () => teamPosts.filter((p) => p.kind !== "decision"),
    [teamPosts],
  );
  const teamTasks = useMemo(
    () =>
      rootRunId
        ? overview.tasks.filter((t) => t.root_run_id === rootRunId)
        : [],
    [overview.tasks, rootRunId],
  );

  const runApprovals = useMemo(
    () =>
      curRun
        ? overview.approvals.filter((a) => a.run_id === curRun.id)
        : [],
    [curRun, overview.approvals],
  );

  const turns = useMemo(() => {
    if (!curRun) return [];
    if (Array.isArray(curRun.turns) && curRun.turns.length > 0) {
      return curRun.turns;
    }
    return [
      {
        seq: 1,
        prompt: curRun.goal,
        created_by: curRun.created_by,
        output: curRun.output,
        error: curRun.last_error,
        cost_usd: curRun.cost_usd,
        input_tokens: curRun.input_tokens,
        output_tokens: curRun.output_tokens,
        duration_ms: curRun.duration_ms,
        created_at: curRun.created_at,
        finished_at: curRun.finished_at,
      },
    ];
  }, [curRun]);

  // Smart stick-to-bottom tracking
  const handleScroll = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    const dist = el.scrollHeight - el.scrollTop - el.clientHeight;
    stickBottomRef.current = dist < 96;
    setShowJumpBottom(dist > 220);
  }, []);

  const scrollToBottom = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
    stickBottomRef.current = true;
    setShowJumpBottom(false);
  }, []);

  useEffect(() => {
    if (!stickBottomRef.current || !scrollRef.current) return;
    scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
  }, [turns.length, teamPosts.length, teamTasks.length, curRun?.status]);

  const handleSendDirectPeerMail = async (e: React.FormEvent) => {
    e.preventDefault();
    const body = mailBody.trim();
    if (!mailTarget || !body || mailSending) return;
    setMailSending(true);
    try {
      await api.postBoard({
        project_id: mailTarget.project_id,
        root_run_id: rootRunId,
        channel: `team:${rootRunId}`,
        from_run: "human",
        to_run: mailTarget.id,
        kind: "message",
        tag: "human-mail",
        body,
      });
      pushToast(
        `已直发邮件给 ${mailTarget.label || mailTarget.id}（空闲将自动热唤醒）`,
        "green",
      );
      setMailTarget(null);
      setMailBody("");
      onRefresh();
    } catch (err) {
      pushToast(`发送失败: ${(err as Error).message}`, "red");
    } finally {
      setMailSending(false);
    }
  };

  const renderPostBadge = (p: Post) => {
    const toLabel =
      p.to_run === "*" ? "全队广播" : p.to_run ? resolveActor(p.to_run) : "";
    switch (p.kind) {
      case "broadcast":
        return (
          <Badge tone="blue">
            <Radio className="h-3 w-3" />
            {resolveActor(p.from_run)} → 全队
          </Badge>
        );
      case "message":
        return (
          <Badge tone="blue">
            <Mail className="h-3 w-3" />
            直连 {resolveActor(p.from_run)}
            {toLabel ? ` → ${toLabel}` : ""}
          </Badge>
        );
      case "critique":
        return (
          <Badge tone="amber">
            质询 {resolveActor(p.from_run)}
            {toLabel ? ` → ${toLabel}` : ""}
          </Badge>
        );
      case "rebuttal":
        return (
          <Badge tone="purple">
            回应 {resolveActor(p.from_run)}
            {toLabel ? ` → ${toLabel}` : ""}
          </Badge>
        );
      case "finding":
      case "hypothesis":
        return (
          <Badge tone="blue">实证发现 · {resolveActor(p.from_run)}</Badge>
        );
      default:
        return (
          <Badge tone="neutral">黑板同步 · {resolveActor(p.from_run)}</Badge>
        );
    }
  };

  const renderTurnLabel = (
    createdBy: string | undefined,
    seq: number,
    isFirst: boolean,
  ) => {
    if (isFirst) return `Turn #${seq || 1}`;
    if (createdBy === "mailbox") return `邮箱唤醒 #${seq}`;
    if (createdBy === "task-board") return `任务解锁唤醒 #${seq}`;
    if (createdBy === "team-quiesced") return `全队收敛汇总 #${seq}`;
    return `Steer #${seq}`;
  };

  return (
    <main className="relative flex h-full min-w-0 flex-1 flex-col bg-[var(--background)]">
      <div
        ref={scrollRef}
        onScroll={handleScroll}
        className="flex-1 overflow-y-auto px-5 py-6"
      >
        <div className="mx-auto flex w-full max-w-[820px] flex-col gap-4">
          {!curRun ? (
            <motion.div
              initial={{ opacity: 0, y: 8 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: 0.18 }}
              className="my-10 space-y-4 rounded-[var(--radius-xl)] border border-[var(--border)] bg-[var(--surface)] p-6"
            >
              <div className="flex items-center gap-2.5">
                <div className="grid h-9 w-9 place-items-center rounded-[var(--radius-lg)] border border-[var(--border-strong)] bg-[var(--surface-elevated)] text-[var(--foreground)]">
                  <Layers className="h-4 w-4" />
                </div>
                <div>
                  <h2 className="text-[14.5px] font-semibold tracking-[-0.01em]">
                    平级多智能体自治协作工作台
                  </h2>
                  <p className="text-[12px] text-[var(--subtle-foreground)]">
                    当前工作区:{" "}
                    <span className="font-mono text-[var(--muted-foreground)]">
                      {curProj ? `${curProj.name} (${curProj.path})` : "未选择"}
                    </span>
                  </p>
                </div>
              </div>

              <div className="grid gap-2.5 sm:grid-cols-3">
                <div className="rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface-elevated)] p-3">
                  <div className="mb-1 flex items-center gap-1.5 text-[12px] font-medium">
                    <Mail className="h-3.5 w-3.5 text-[var(--purple)]" />
                    平级点对点邮箱直连
                  </div>
                  <p className="text-[11.5px] leading-relaxed text-[var(--subtle-foreground)]">
                    队友间通过 <code>msg send</code> / <code>broadcast</code>{" "}
                    直连互怼，收到邮件自动从 <code>idle</code>{" "}
                    热唤醒，不经 Lead 转述。
                  </p>
                </div>

                <div className="rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface-elevated)] p-3">
                  <div className="mb-1 flex items-center gap-1.5 text-[12px] font-medium">
                    <ListTodo className="h-3.5 w-3.5 text-[var(--green)]" />
                    共享任务池原子自认领
                  </div>
                  <p className="text-[11.5px] leading-relaxed text-[var(--subtle-foreground)]">
                    共享 <code>team_tasks</code> 支持依赖解锁，空闲队友自动醒来{" "}
                    <code>task claim</code> 推进，全队自然收敛。
                  </p>
                </div>

                <div className="rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface-elevated)] p-3">
                  <div className="mb-1 flex items-center gap-1.5 text-[12px] font-medium">
                    <ShieldCheck className="h-3.5 w-3.5 text-[var(--blue)]" />
                    Auto 审批 + 四层主干底线
                  </div>
                  <p className="text-[11.5px] leading-relaxed text-[var(--subtle-foreground)]">
                    仅在 <code>ensemble/*</code> 隔离分支改码测试，Auto
                    模式自动放行安全动作并拦截 push / 主分支 / 发布。
                  </p>
                </div>
              </div>

              {/* Quick Starter Prompt Chips */}
              <div className="border-t border-[var(--border)] pt-3">
                <div className="mb-2 flex items-center gap-1.5 text-[11px] font-medium text-[var(--subtle-foreground)]">
                  <Sparkles className="h-3 w-3" />
                  一键填入示例目标
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {STARTER_PROMPTS.map((sample) => (
                    <button
                      key={sample}
                      type="button"
                      onClick={() => setDraftSeed(sample)}
                      className="cursor-pointer rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface-elevated)] px-2.5 py-1.5 text-left text-[11.5px] text-[var(--muted-foreground)] transition-all hover:border-[var(--border-strong)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)] active:scale-[0.985]"
                    >
                      {sample}
                    </button>
                  ))}
                </div>
              </div>
            </motion.div>
          ) : (
            <motion.div
              key={curRun.id}
              initial={{ opacity: 0, y: 4 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: 0.14 }}
              className="flex flex-col gap-4"
            >
              {parentRun && (
                <div>
                  <Button
                    variant="secondary"
                    size="xs"
                    onClick={() => selectRun(parentRun.id)}
                  >
                    <ArrowUpLeft className="h-3.5 w-3.5" />
                    返回主控任务 {parentRun.label || parentRun.id}
                  </Button>
                </div>
              )}

              {turns.map((t, idx) => {
                const isFirst = idx === 0;
                const isLast = idx === turns.length - 1;
                const turnToks =
                  (t.input_tokens || 0) + (t.output_tokens || 0);

                return (
                  <React.Fragment key={t.seq || idx}>
                    <div className="ml-auto w-full max-w-[86%] rounded-[var(--radius-xl)] border border-[var(--border-strong)] bg-[var(--surface-elevated)] px-4 py-3">
                      <div className="mb-1.5 flex flex-wrap items-center gap-1.5 font-mono text-[10.5px] text-[var(--subtle-foreground)]">
                        <Badge
                          tone={
                            isFirst
                              ? "neutral"
                              : t.created_by === "mailbox"
                                ? "purple"
                                : t.created_by === "team-quiesced"
                                  ? "green"
                                  : "blue"
                          }
                          mono
                        >
                          {renderTurnLabel(
                            t.created_by,
                            t.seq || idx + 1,
                            isFirst,
                          )}
                        </Badge>
                        <span>{t.created_by || curRun.created_by}</span>
                        <span>·</span>
                        <span>{curRun.id}</span>
                        <span>·</span>
                        <span>
                          {curRun.agent_cli || "claude"} /{" "}
                          {curRun.model || "group/deepseek1214"}
                        </span>
                        <span>·</span>
                        <span>{curRun.sandbox_mode || "worktree"}</span>
                      </div>
                      <div className="whitespace-pre-wrap break-words text-[13.5px] leading-relaxed text-[var(--foreground)]">
                        {t.prompt}
                      </div>
                      {isFirst && curRun.verify_cmd && (
                        <div className="mt-2 inline-flex items-center gap-1.5 rounded-[var(--radius-sm)] border border-[var(--border)] bg-[var(--code-bg)] px-2 py-0.5 font-mono text-[11px] text-[var(--subtle-foreground)]">
                          <Terminal className="h-3 w-3" />
                          verify: {curRun.verify_cmd}
                        </div>
                      )}
                    </div>

                    {isFirst && (
                      <TeamTaskBoardCard
                        rootRunId={rootRunId}
                        tasks={teamTasks}
                        resolveActor={resolveActor}
                        allowAdd={!isTerminalStatus(curRun.status)}
                        onRefresh={onRefresh}
                      />
                    )}

                    {isFirst && childRuns.length > 0 && (
                      <section className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface)]">
                        <button
                          type="button"
                          onClick={() => setTeammatesOpen((v) => !v)}
                          className="flex h-9 w-full cursor-pointer items-center justify-between px-3.5 text-left text-[12px] font-medium text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)]"
                        >
                          <span className="flex items-center gap-2">
                            <Users className="h-3.5 w-3.5 text-[var(--purple)]" />
                            平级常驻队友 ({childRuns.length})
                          </span>
                          {teammatesOpen ? (
                            <ChevronDown className="h-3.5 w-3.5 text-[var(--subtle-foreground)]" />
                          ) : (
                            <ChevronRight className="h-3.5 w-3.5 text-[var(--subtle-foreground)]" />
                          )}
                        </button>
                        <AnimatePresence initial={false}>
                          {teammatesOpen && (
                            <motion.div
                              initial={{ height: 0, opacity: 0 }}
                              animate={{ height: "auto", opacity: 1 }}
                              exit={{ height: 0, opacity: 0 }}
                              transition={{ duration: 0.16 }}
                              className="divide-y divide-[var(--border)] border-t border-[var(--border)]"
                            >
                              {childRuns.map((c) => (
                                <div
                                  key={c.id}
                                  onClick={() => selectRun(c.id)}
                                  className="group flex cursor-pointer items-center gap-2 px-3.5 py-2 hover:bg-[var(--surface-hover)]"
                                >
                                  <button
                                    type="button"
                                    onClick={(e) => {
                                      e.stopPropagation();
                                      selectRun(c.id);
                                    }}
                                    className="flex min-w-0 flex-1 cursor-pointer items-center gap-2.5 text-left text-[12px]"
                                  >
                                    <StatusDot status={c.status} />
                                    <span className="shrink-0 font-medium text-[var(--foreground)]">
                                      {c.label || c.id}
                                    </span>
                                    {Array.isArray(c.turns) &&
                                      c.turns.length > 1 && (
                                        <Badge tone="purple" mono>
                                          {c.turns.length} 轮交锋
                                        </Badge>
                                      )}
                                    <span className="min-w-0 flex-1 truncate text-[var(--subtle-foreground)]">
                                      {runRootGoal(c)}
                                    </span>
                                  </button>
                                  {!isTerminalStatus(c.status) && (
                                    <Button
                                      variant="ghost"
                                      size="xs"
                                      onClick={(e) => {
                                        e.stopPropagation();
                                        setMailTarget(c);
                                      }}
                                      title={`直接发邮件给 ${c.label || c.id}`}
                                      className="opacity-0 transition-opacity group-hover:opacity-100"
                                    >
                                      <Mail className="h-3 w-3" />
                                      发信
                                    </Button>
                                  )}
                                  <Badge tone={statusTone(c.status)}>
                                    {statusLabel(c.status)}
                                  </Badge>
                                  {c.duration_ms > 0 && (
                                    <span className="shrink-0 font-mono text-[11px] text-[var(--subtle-foreground)] tabular">
                                      {fmtDur(c.duration_ms)}
                                    </span>
                                  )}
                                </div>
                              ))}
                            </motion.div>
                          )}
                        </AnimatePresence>
                      </section>
                    )}

                    {isFirst &&
                      !curRun.parent_run_id &&
                      debatePosts.length > 0 && (
                        <section className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface)]">
                          <button
                            type="button"
                            onClick={() => setDebateOpen((v) => !v)}
                            className="flex h-9 w-full cursor-pointer items-center justify-between px-3.5 text-left text-[12px] font-medium text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)]"
                          >
                            <span className="flex items-center gap-2">
                              <MessageSquareMore className="h-3.5 w-3.5 text-[var(--amber)]" />
                              点对点邮箱与协作记录 ({debatePosts.length})
                            </span>
                            {debateOpen ? (
                              <ChevronDown className="h-3.5 w-3.5 text-[var(--subtle-foreground)]" />
                            ) : (
                              <ChevronRight className="h-3.5 w-3.5 text-[var(--subtle-foreground)]" />
                            )}
                          </button>
                          <AnimatePresence initial={false}>
                            {debateOpen && (
                              <motion.div
                                initial={{ height: 0, opacity: 0 }}
                                animate={{ height: "auto", opacity: 1 }}
                                exit={{ height: 0, opacity: 0 }}
                                transition={{ duration: 0.16 }}
                                className="divide-y divide-[var(--border)] border-t border-[var(--border)]"
                              >
                                {debatePosts.map((p) => (
                                  <div
                                    key={p.seq}
                                    className="group px-3.5 py-2.5"
                                  >
                                    <div className="mb-1.5 flex flex-wrap items-center gap-1.5 text-[11px] text-[var(--subtle-foreground)]">
                                      {renderPostBadge(p)}
                                      {p.tag && (
                                        <Badge tone="neutral" mono>
                                          #{p.tag}
                                        </Badge>
                                      )}
                                      {p.ref && (
                                        <span className="font-mono text-[10.5px]">
                                          {p.ref}
                                        </span>
                                      )}
                                      <span className="ml-auto flex items-center gap-1 font-mono text-[10.5px] tabular">
                                        #{p.seq} · {relTime(p.created_at)}
                                        <CopyButton
                                          text={p.body}
                                          className="opacity-0 group-hover:opacity-100"
                                        />
                                      </span>
                                    </div>
                                    <MarkdownView content={p.body} compact />
                                  </div>
                                ))}
                              </motion.div>
                            )}
                          </AnimatePresence>
                        </section>
                      )}

                    {isFirst &&
                      !curRun.parent_run_id &&
                      decisionPosts.map((dp) => (
                        <section
                          key={dp.seq}
                          className="group rounded-[var(--radius-lg)] border border-[var(--green-border)] bg-[var(--green-bg)] p-4"
                        >
                          <div className="mb-2 flex flex-wrap items-center gap-2">
                            <Badge tone="green">
                              <CheckCircle2 className="h-3 w-3" />
                              Team 自治决策结论
                            </Badge>
                            {dp.tag && (
                              <Badge tone="green" mono>
                                #{dp.tag}
                              </Badge>
                            )}
                            <span className="font-mono text-[11px] text-[var(--subtle-foreground)]">
                              by {resolveActor(dp.from_run)}
                              {dp.ref ? ` · ${dp.ref}` : ""} · #{dp.seq}
                            </span>
                            <div className="ml-auto">
                              <CopyButton
                                text={dp.body}
                                showLabel
                                label="复制结论"
                              />
                            </div>
                          </div>
                          <MarkdownView content={dp.body} />
                        </section>
                      ))}

                    {isLast &&
                      !isTerminalStatus(curRun.status) &&
                      curRun.status !== "idle" && (
                        <LiveStreamCard run={curRun} />
                      )}

                    {(t.output || t.error) && (
                      <TurnOutputCard
                        output={t.output}
                        error={t.error}
                        durationMs={t.duration_ms}
                        tokens={turnToks}
                        costUsd={t.cost_usd}
                      />
                    )}
                  </React.Fragment>
                );
              })}

              {runApprovals.map((apr) => (
                <ApprovalCard
                  key={apr.id}
                  approval={apr}
                  onDecided={onRefresh}
                />
              ))}

              {isManagedWorktree(curRun) && (
                <WorktreeDiffCard run={curRun} onRefresh={onRefresh} />
              )}
            </motion.div>
          )}
        </div>
      </div>

      {/* Floating Scroll-to-Bottom Pill */}
      <AnimatePresence>
        {showJumpBottom && (
          <motion.button
            type="button"
            initial={{ opacity: 0, y: 10 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: 8 }}
            transition={{ duration: 0.14 }}
            onClick={scrollToBottom}
            className="absolute right-7 bottom-[118px] z-20 inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-full border border-[var(--border-strong)] bg-[var(--surface-elevated)] px-3 text-[11.5px] font-medium text-[var(--foreground)] shadow-[0_8px_24px_rgba(0,0,0,0.4)] transition-colors hover:bg-[var(--surface-hover)]"
          >
            <ArrowDown className="h-3.5 w-3.5" />
            回到底部
          </motion.button>
        )}
      </AnimatePresence>

      <ComposerBar
        curRun={curRun}
        curProj={curProj}
        draftSeed={draftSeed}
        onDraftConsumed={() => setDraftSeed("")}
        onRefresh={onRefresh}
      />

      {/* Direct Human -> Peer Mailbox Modal */}
      <DialogFrame
        open={mailTarget !== null}
        title={`直发邮件给 ${mailTarget?.label || mailTarget?.id || ""}`}
        eyebrow="direct peer mailbox"
        onClose={() => setMailTarget(null)}
        busy={mailSending}
        footer={
          <>
            <Button
              variant="ghost"
              onClick={() => setMailTarget(null)}
              disabled={mailSending}
            >
              取消
            </Button>
            <Button
              variant="primary"
              onClick={handleSendDirectPeerMail}
              disabled={mailSending || !mailBody.trim()}
            >
              <Send className="h-3.5 w-3.5" />
              发送并唤醒
            </Button>
          </>
        }
      >
        <form onSubmit={handleSendDirectPeerMail} className="space-y-3">
          <p className="text-[12px] text-[var(--muted-foreground)]">
            直接向该队友邮箱投递人工线索或追问（若其处于 <code>idle</code>{" "}
            态，宿主将在下一拍自动热唤醒它继续协作）。
          </p>
          <Textarea
            rows={4}
            value={mailBody}
            onChange={(e) => setMailBody(e.target.value)}
            placeholder="例如：请重点核实 store/team.go:371 的事务边界，并直接同步给 sibling..."
            className="w-full"
            autoFocus
          />
        </form>
      </DialogFrame>
    </main>
  );
}
