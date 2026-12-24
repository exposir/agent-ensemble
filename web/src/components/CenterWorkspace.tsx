import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import {
  ArrowUpLeft,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Layers,
  ListTodo,
  Mail,
  MessageSquareMore,
  Radio,
  ShieldCheck,
  Terminal,
  Users,
} from "lucide-react";

import { api } from "../lib/api";
import {
  fmtDur,
  fmtTok,
  isManagedWorktree,
  isTerminalStatus,
  relTime,
  runRootGoal,
  statusLabel,
  statusTone,
} from "../lib/utils";
import { useEnsembleStore } from "../store/use-ensemble-store";
import type { Post } from "../types";
import { ApprovalCard } from "./ApprovalCard";
import { ComposerBar } from "./ComposerBar";
import { TeamTaskBoardCard } from "./TeamTaskBoardCard";
import { Badge, Button, StatusDot } from "./ui/primitives";
import { WorktreeDiffCard } from "./WorktreeDiffCard";

export function CenterWorkspace({ onRefresh }: { onRefresh: () => void }) {
  const overview = useEnsembleStore((s) => s.overview);
  const selectedRunId = useEnsembleStore((s) => s.selectedRunId);
  const selectedProjId = useEnsembleStore((s) => s.selectedProjId);
  const selectRun = useEnsembleStore((s) => s.selectRun);

  const [teammatesOpen, setTeammatesOpen] = useState(true);
  const [debateOpen, setDebateOpen] = useState(true);
  const [liveLog, setLiveLog] = useState("");
  const livePreRef = useRef<HTMLPreElement | null>(null);

  const curRun = useMemo(
    () => overview.runs.find((r) => r.id === selectedRunId) || null,
    [overview.runs, selectedRunId],
  );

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

  const childRuns = useMemo(
    () =>
      curRun
        ? overview.runs.filter((r) => r.parent_run_id === curRun.id)
        : [],
    [curRun, overview.runs],
  );

  const rootRunId = curRun?.parent_run_id || curRun?.id || "";

  const teamPosts = useMemo(() => {
    if (!rootRunId) return [];
    const childIds = new Set(childRuns.map((c) => c.id));
    return overview.posts
      .filter(
        (p) =>
          p.root_run_id === rootRunId ||
          p.channel === `team:${rootRunId}` ||
          p.from_run === curRun?.id ||
          childIds.has(p.from_run),
      )
      .slice()
      .reverse();
  }, [childRuns, curRun?.id, overview.posts, rootRunId]);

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

  // Poll live streaming log while current run is executing
  useEffect(() => {
    if (!curRun || isTerminalStatus(curRun.status)) {
      setLiveLog("");
      return;
    }
    let cancelled = false;
    const poll = async () => {
      try {
        const res = await api.getLiveLog(curRun.id);
        if (!cancelled) {
          setLiveLog(res.log || "");
          if (livePreRef.current) {
            livePreRef.current.scrollTop = livePreRef.current.scrollHeight;
          }
        }
      } catch {
        // ignore transient poll failures
      }
    };
    void poll();
    const timer = window.setInterval(poll, 1500);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [curRun?.id, curRun?.status]);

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
    <main className="flex h-full min-w-0 flex-1 flex-col bg-[var(--background)]">
      <div className="flex-1 overflow-y-auto px-5 py-6">
        <div className="mx-auto flex w-full max-w-[820px] flex-col gap-4">
          {!curRun ? (
            <div className="my-12 rounded-[var(--radius-xl)] border border-[var(--border)] bg-[var(--surface)] p-6">
              <div className="mb-3 flex items-center gap-2.5">
                <div className="grid h-9 w-9 place-items-center rounded-[var(--radius-lg)] border border-[var(--border-strong)] bg-[var(--surface-elevated)] text-[var(--foreground)]">
                  <Layers className="h-4 w-4" />
                </div>
                <div>
                  <h2 className="text-[14.5px] font-semibold tracking-[-0.01em]">
                    多智能体自治讨论与决策工作台
                  </h2>
                  <p className="text-[12px] text-[var(--subtle-foreground)]">
                    当前工作区:{" "}
                    <span className="font-mono text-[var(--muted-foreground)]">
                      {curProj ? `${curProj.name} (${curProj.path})` : "未选择"}
                    </span>
                  </p>
                </div>
              </div>

              <div className="grid gap-2.5 pt-2 sm:grid-cols-3">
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
                    四层主干安全边界
                  </div>
                  <p className="text-[11.5px] leading-relaxed text-[var(--subtle-foreground)]">
                    仅在 <code>ensemble/*</code>{" "}
                    隔离分支改码测试，机器级拦截主分支提交、<code>git push</code>{" "}
                    与发布动作。
                  </p>
                </div>
              </div>
            </div>
          ) : (
            <>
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

                    {isFirst && !curRun.parent_run_id && (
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
                                <button
                                  key={c.id}
                                  type="button"
                                  onClick={() => selectRun(c.id)}
                                  className="flex w-full cursor-pointer items-center gap-2.5 px-3.5 py-2 text-left text-[12px] hover:bg-[var(--surface-hover)]"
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
                                  <Badge tone={statusTone(c.status)}>
                                    {statusLabel(c.status)}
                                  </Badge>
                                  {c.duration_ms > 0 && (
                                    <span className="shrink-0 font-mono text-[11px] text-[var(--subtle-foreground)] tabular">
                                      {fmtDur(c.duration_ms)}
                                    </span>
                                  )}
                                </button>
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
                                  <div key={p.seq} className="px-3.5 py-2.5">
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
                                      <span className="ml-auto font-mono text-[10.5px] tabular">
                                        #{p.seq} · {relTime(p.created_at)}
                                      </span>
                                    </div>
                                    <div className="whitespace-pre-wrap break-words text-[12.5px] leading-relaxed text-[var(--muted-foreground)]">
                                      {p.body}
                                    </div>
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
                          className="rounded-[var(--radius-lg)] border border-[var(--green-border)] bg-[var(--green-bg)] p-4"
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
                          </div>
                          <div className="whitespace-pre-wrap break-words text-[13px] leading-relaxed text-[var(--foreground)]">
                            {dp.body}
                          </div>
                        </section>
                      ))}

                    {isLast &&
                      !isTerminalStatus(curRun.status) &&
                      curRun.status !== "idle" && (
                        <section className="rounded-[var(--radius-lg)] border border-[var(--blue-border)] bg-[var(--surface)] p-3">
                        <div className="mb-2 flex items-center justify-between text-[11.5px]">
                          <span className="flex items-center gap-2 font-medium text-[var(--blue)]">
                            <StatusDot status="running" />
                            实时执行流 ({statusLabel(curRun.status)})
                          </span>
                          <span className="font-mono text-[10.5px] text-[var(--subtle-foreground)]">
                            1.5s 自动刷新
                          </span>
                        </div>
                        <pre
                          ref={livePreRef}
                          className="max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--code-bg)] p-3 font-mono text-[11.5px] leading-relaxed text-[var(--code-fg)]"
                        >
                          {liveLog || "智能体正在初始化沙盒与上下文..."}
                        </pre>
                      </section>
                    )}

                    {(t.output || t.error) && (
                      <div className="rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface)] px-4 py-3.5">
                        {t.output && (
                          <div className="whitespace-pre-wrap break-words text-[13px] leading-[1.68] text-[var(--foreground)]">
                            {t.output}
                          </div>
                        )}
                        {t.error && (
                          <div className="mt-2.5 whitespace-pre-wrap break-words rounded-[var(--radius-md)] border border-[var(--red-border)] bg-[var(--red-bg)] px-3 py-2 font-mono text-[12px] text-[var(--red)]">
                            {t.error}
                          </div>
                        )}
                        {(t.duration_ms || turnToks || t.cost_usd) && (
                          <div className="mt-2.5 flex items-center gap-2 border-t border-[var(--border)] pt-2 font-mono text-[11px] text-[var(--subtle-foreground)] tabular">
                            {t.duration_ms ? (
                              <span>{fmtDur(t.duration_ms)}</span>
                            ) : null}
                            {turnToks ? <span>· {fmtTok(turnToks)}</span> : null}
                            {t.cost_usd ? (
                              <span>· ${t.cost_usd.toFixed(2)}</span>
                            ) : null}
                          </div>
                        )}
                      </div>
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
            </>
          )}
        </div>
      </div>

      <ComposerBar curRun={curRun} curProj={curProj} onRefresh={onRefresh} />
    </main>
  );
}
