// [INPUT]: 依赖 react、motion/react、lucide-react、../lib/*、../store/use-ensemble-store、./useWorkspaceScroll 及工作台子组件
// [OUTPUT]: 导出 CenterWorkspace 主对话、isSystemWakeActor、summarizeSystemWakePrompt、extractWrappedHumanPrompt 与多轮协作工作台容器组件
// [POS]: web/src/components 的工作台中央主视图，承载选中会话按需 Gzip 懒加载、滚动状态机接入、多轮对话流、附件缩略图与差异落地，主滚动区收口横向溢流
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import { ArrowDown, ArrowUpLeft, FileText, Send, Terminal } from "lucide-react";

import { api } from "../lib/api";
import { extractAttachmentsFromPrompt } from "../lib/attachments";
import {
  collectTeamRuns,
  isManagedWorktree,
  isSwarmGatewayRun,
  isTerminalStatus,
  mergeRunScope,
  resolveRootRun,
  runAgentLabel,
  runModelLabel,
} from "../lib/utils";
import {
  extractWrappedHumanPrompt,
  formatPromptSize,
  isSystemWakeActor,
  summarizeSystemWakePrompt,
} from "../lib/turn-prompts";
import { deriveTurnOrchestration } from "../lib/turn-orchestration";
import {
  useEnsembleStore,
  useSelectedRunFamily,
} from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import type { Run } from "../types";
import {
  ActiveWaveSection,
  FollowupTimelineCard,
  deriveActiveWaveData,
} from "./ActiveWaveSection";
import { ApprovalAuditList } from "./ApprovalCard";
import { ComposerBar } from "./ComposerBar";
import { LiveStreamCard } from "./LiveStreamCard";
import { TeamTaskBoardCard } from "./TeamTaskBoardCard";
import { DialogFrame } from "./ui/dialogs";
import { Badge, Button, Textarea } from "./ui/primitives";
import { useWorkspaceScroll } from "./useWorkspaceScroll";
import {
  TurnOutputCard,
  WorkspaceCollaborationSections,
  WorkspaceWelcomeHero,
} from "./WorkspaceSubcards";
import { WorktreeDiffCard } from "./WorktreeDiffCard";

export {
  extractWrappedHumanPrompt,
  isSystemWakeActor,
  summarizeSystemWakePrompt,
} from "../lib/turn-prompts";

export function CenterWorkspace({ onRefresh }: { onRefresh: () => void }) {
  const overview = useEnsembleStore((s) => s.overview);
  const selectedRunId = useEnsembleStore((s) => s.selectedRunId);
  const selectedProjId = useEnsembleStore((s) => s.selectedProjId);
  const fullRunsById = useEnsembleStore((s) => s.fullRunsById);
  const cacheFullRun = useEnsembleStore((s) => s.cacheFullRun);
  const selectRun = useEnsembleStore((s) => s.selectRun);
  const setRightTab = useEnsembleStore((s) => s.setRightTab);
  const liveHeadlines = useEnsembleStore((s) => s.liveHeadlines);
  const familyDetail = useSelectedRunFamily();
  const pushToast = useToastStore((s) => s.pushToast);

  const [draftSeed, setDraftSeed] = useState("");
  const [expandedSystemPrompts, setExpandedSystemPrompts] = useState<
    Record<string, boolean>
  >({});

  const [mailTarget, setMailTarget] = useState<{ run: Run; rootRunId: string } | null>(null);
  const [mailBody, setMailBody] = useState("");
  const [mailSending, setMailSending] = useState(false);
  const [unarchiving, setUnarchiving] = useState(false);

  const archivedRootSelected = useMemo(
    () =>
      Boolean(
        selectedRunId &&
          (overview.archived_runs || []).some((r) => r.id === selectedRunId),
      ),
    [overview.archived_runs, selectedRunId],
  );

  const slimRun = useMemo(() => {
    const fromActive = overview.runs.find((r) => r.id === selectedRunId);
    if (fromActive) return fromActive;
    const fromArchived = (overview.archived_runs || []).find(
      (r) => r.id === selectedRunId,
    );
    if (fromArchived) return fromArchived;
    if (familyDetail) {
      return (
        familyDetail.family_runs.find((r) => r.id === selectedRunId) ||
        (familyDetail.run?.id === selectedRunId ? familyDetail.run : null) ||
        null
      );
    }
    return null;
  }, [overview.runs, overview.archived_runs, familyDetail, selectedRunId]);

  const hydratedStampRef = useRef<Record<string, string>>({});
  useEffect(() => {
    if (!slimRun) return;
    // Archived families hydrate completely through GET /api/runs/{id}?family=1
    if (archivedRootSelected || familyDetail) return;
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
  }, [archivedRootSelected, cacheFullRun, familyDetail, slimRun]);

  const curRun = useMemo(() => {
    if (!slimRun) return null;
    const familyRun = familyDetail
      ? familyDetail.run?.id === slimRun.id
        ? familyDetail.run
        : familyDetail.family_runs.find((r) => r.id === slimRun.id)
      : undefined;
    const full = familyRun || fullRunsById[slimRun.id];
    if (!full) return slimRun;
    return {
      ...slimRun,
      goal: full.goal || slimRun.goal,
      output: full.output || slimRun.output,
      last_error: full.last_error || slimRun.last_error,
      archived_at: full.archived_at || slimRun.archived_at,
      turns:
        full.turns && full.turns.length >= (slimRun.turns?.length || 0)
          ? full.turns
          : slimRun.turns,
    };
  }, [familyDetail, fullRunsById, slimRun]);

  const curProj = useMemo(
    () =>
      overview.projects.find(
        (p) => p.id === (curRun ? curRun.project_id : selectedProjId),
      ) ||
      overview.projects[0] ||
      null,
    [curRun, overview.projects, selectedProjId],
  );

  const scopeRuns = useMemo(
    () => mergeRunScope(overview.runs, familyDetail),
    [overview.runs, familyDetail],
  );
  const scopePosts = familyDetail ? familyDetail.posts : overview.posts;
  const scopeTasks = familyDetail ? familyDetail.tasks : overview.tasks;

  const runLabelById = useMemo(() => {
    const m = new Map<string, string>();
    for (const r of scopeRuns) m.set(r.id, r.label || r.id);
    return m;
  }, [scopeRuns]);

  const resolveActor = useCallback(
    (id?: string) => (id ? runLabelById.get(id) || id : ""),
    [runLabelById],
  );

  const parentRun = useMemo(
    () =>
      curRun?.parent_run_id
        ? scopeRuns.find((r) => r.id === curRun.parent_run_id) || null
        : null,
    [curRun, scopeRuns],
  );

  const rootRun = useMemo(
    () => resolveRootRun(scopeRuns, curRun),
    [curRun, scopeRuns],
  );

  const teamMembers = useMemo(
    () => collectTeamRuns(scopeRuns, curRun),
    [curRun, scopeRuns],
  );

  const childRuns = useMemo(
    () =>
      !curRun
        ? []
        : curRun.id === rootRun?.id
          ? teamMembers.filter((r) => r.id !== rootRun.id)
          : scopeRuns.filter((r) => r.parent_run_id === curRun.id),
    [curRun, scopeRuns, rootRun?.id, teamMembers],
  );

  const rootRunId = rootRun?.id || "";

  const teamPosts = useMemo(() => {
    if (!rootRunId) return [];
    const memberIds = new Set(teamMembers.map((m) => m.id));
    return scopePosts
      .filter(
        (p) =>
          p.root_run_id === rootRunId ||
          p.channel === `team:${rootRunId}` ||
          memberIds.has(p.from_run),
      )
      .slice()
      .sort((a, b) => a.seq - b.seq);
  }, [scopePosts, rootRunId, teamMembers]);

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
        ? scopeTasks.filter((t) => t.root_run_id === rootRunId)
        : [],
    [scopeTasks, rootRunId],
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

  const waveData = useMemo(
    () => deriveActiveWaveData(curRun, childRuns, turns, teamPosts, teamTasks),
    [curRun, childRuns, turns, teamPosts, teamTasks],
  );
  const turnOrchestrations = useMemo(
    () => (curRun ? turns.map((turn, turnIndex) => deriveTurnOrchestration({ curRun, turn, turnIndex, turns, childRuns, teamTasks, teamPosts, approvals: runApprovals, allFamilyRuns: teamMembers })) : []),
    [curRun, turns, childRuns, teamTasks, teamPosts, runApprovals, teamMembers],
  );
  const { activeChildRuns, followupsBeforeTurn, followupBoardPosts, activeWaveTasks, latestWavePosts, show: showActiveWaveSection } = waveData;

  const isLiveOrPending = Boolean(
    curRun &&
      ((!isTerminalStatus(curRun.status) && curRun.status !== "idle") ||
        activeChildRuns.length > 0 ||
        runApprovals.some((a) => a.status === "pending")),
  );
  const hydrated = Boolean(
    !curRun || familyDetail || fullRunsById[curRun.id] ||
      !((curRun.output || "").endsWith("...") || (curRun.goal || "").endsWith("...") ||
        (curRun.turns || []).some((t) => (t.output || "").endsWith("...") || (t.prompt || "").endsWith("..."))),
  );
  const lastTurn = turns[turns.length - 1];
  const lastTurnOutputLen = (lastTurn?.output?.length || 0) + (lastTurn?.error?.length || 0);
  let latestAnchorTurnIdx = turns.length - 1;
  for (let i = turns.length - 1; i >= 0; i--) {
    if (turns[i].output || turns[i].error) { latestAnchorTurnIdx = i; break; }
  }

  const { scrollRef, contentRef, latestTurnRef, showJumpBottom, handleScroll, scrollToBottom, onMessageSent } =
    useWorkspaceScroll({
      runId: curRun?.id,
      isLiveOrPending,
      isMultiTurn: turns.length > 1,
      hydrated,
      contentDeps: [turns.length, followupBoardPosts.length, activeChildRuns.length, curRun?.status, lastTurnOutputLen],
    });

  useEffect(() => {
    setMailTarget(null);
  }, [curRun?.id]);

  const handleSendDirectPeerMail = async (e: React.FormEvent) => {
    e.preventDefault();
    const body = mailBody.trim();
    if (!mailTarget || !body || mailSending) return;
    setMailSending(true);
    try {
      await api.postBoard({
        project_id: mailTarget.run.project_id,
        root_run_id: mailTarget.rootRunId,
        channel: `team:${mailTarget.rootRunId}`,
        from_run: "human",
        to_run: mailTarget.run.id,
        kind: "message",
        tag: "human-mail",
        body,
      });
      pushToast(
        `已直发邮件给 ${mailTarget.run.label || mailTarget.run.id}（空闲将自动热唤醒）`,
        "green",
      );
      setMailTarget(null);
      setMailBody("");
      onMessageSent();
      onRefresh();
    } catch (err) {
      pushToast(`发送失败: ${(err as Error).message}`, "red");
    } finally {
      setMailSending(false);
    }
  };

  const handleUnarchiveRun = async () => {
    if (!curRun || unarchiving) return;
    setUnarchiving(true);
    try {
      await api.archiveRun(rootRunId || curRun.id, false);
      pushToast("已恢复归档会话，现在可以继续追问", "green");
      onRefresh();
    } catch (err) {
      pushToast(`恢复归档失败: ${(err as Error).message}`, "red");
    } finally {
      setUnarchiving(false);
    }
  };

  const toggleSystemPrompt = useCallback((key: string) => {
    setExpandedSystemPrompts((prev) => ({ ...prev, [key]: !prev[key] }));
  }, []);

  const renderTurnLabel = (
    createdBy: string | undefined,
    seq: number,
    isFirst: boolean,
  ) => {
    const n = seq || 1;
    const actor = (createdBy || "").trim().toLowerCase();
    if (actor === "mailbox") return `邮箱唤醒 #${n}`;
    if (actor === "task-board") return `任务解锁唤醒 #${n}`;
    if (actor === "team-quiesced") return `全队收敛汇总 #${n}`;
    if (actor === "followup-wave") return `二次补查唤醒 #${n}`;
    if (actor.startsWith("peer:")) return `同伴质询 #${n}`;
    if (actor.startsWith("schedule:")) return `定时巡航 #${n}`;
    if (isFirst) return `Turn #${n}`;
    return `Steer #${n}`;
  };

  return (
    <main className="relative flex h-full min-w-0 flex-1 flex-col bg-[var(--background)]">
      <div
        data-testid="workspace-scroll-viewport"
        className="relative min-h-0 flex-1"
      >
        <div
          ref={scrollRef}
          onScroll={handleScroll}
          className="h-full overflow-x-hidden overflow-y-auto px-5 py-6"
        >
        <div
          ref={contentRef}
          className="mx-auto flex w-full max-w-[820px] flex-col gap-4"
        >
          {!curRun ? (
            <WorkspaceWelcomeHero
              curProj={curProj}
              onPickPrompt={setDraftSeed}
            />
          ) : (
            <motion.div
              key={curRun.id}
              initial={{ opacity: 0, y: 4 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: 0.14 }}
              className="flex flex-col gap-4"
            >
              {curRun.archived_at && (
                <div
                  data-testid="archived-family-banner"
                  className="flex flex-wrap items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface)] px-3 py-2 text-[11.5px] text-[var(--subtle-foreground)]"
                >
                  <Badge tone="neutral">已归档</Badge>
                  <span>
                    只读历史视图 · 已加载完整团队家族（{teamMembers.length} 名成员 ·{" "}
                    {teamTasks.length} 项任务 · {teamPosts.length} 条黑板）
                  </span>
                </div>
              )}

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
                const seq = t.seq || idx + 1;
                const actor = (t.created_by || "").trim().toLowerCase();
                const systemWake = isSystemWakeActor(t.created_by, isFirst);
                const promptKey = `${curRun.id}:${seq}`;
                const promptExpanded =
                  !systemWake || Boolean(expandedSystemPrompts[promptKey]);
                const badgeTone =
                  isFirst && !systemWake
                    ? "neutral"
                    : actor === "mailbox" || actor.startsWith("peer:")
                      ? "purple"
                      : actor === "team-quiesced" || actor === "followup-wave"
                        ? "green"
                        : actor === "task-board"
                          ? "blue"
                          : actor.startsWith("schedule:")
                            ? "amber"
                            : "blue";
                const turnToks =
                  (t.input_tokens || 0) + (t.output_tokens || 0);
                const wrappedHuman = !systemWake
                  ? extractWrappedHumanPrompt(t.prompt || "")
                  : null;
                const parsedPrompt = extractAttachmentsFromPrompt(
                  wrappedHuman ? wrappedHuman.humanText : t.prompt || "",
                );
                const wrappedContextExpanded = Boolean(
                  expandedSystemPrompts[`${promptKey}:ctx`],
                );
                const sandboxBadge = isSwarmGatewayRun(curRun)
                  ? "readonly"
                  : curRun.sandbox_mode || "worktree";

                const priorFollowups = followupsBeforeTurn.get(idx) || [];
                return (
                  <React.Fragment key={t.seq || idx}>
                    {priorFollowups.map((fp) => (
                      <FollowupTimelineCard key={fp.seq} post={fp} />
                    ))}
                    <div
                      ref={idx === latestAnchorTurnIdx ? latestTurnRef : undefined}
                      className="ml-auto w-full max-w-[86%] rounded-[var(--radius-xl)] border border-[var(--border-strong)] bg-[var(--surface-elevated)] px-4 py-3"
                    >
                      <div
                        data-testid={`turn-meta-${seq}`}
                        className="mb-1.5 flex flex-wrap items-center gap-1.5 font-mono text-[10.5px] text-[var(--subtle-foreground)]"
                      >
                        <Badge tone={badgeTone} mono>
                          {renderTurnLabel(t.created_by, seq, isFirst)}
                        </Badge>
                        <span>{t.created_by || curRun.created_by}</span>
                        <span>·</span>
                        <span>{curRun.id}</span>
                        <span>·</span>
                        <span>
                          {runAgentLabel(curRun)} /{" "}
                          {runModelLabel(curRun)}
                        </span>
                        <span>·</span>
                        <span>{sandboxBadge}</span>
                      </div>
                      {systemWake && (
                        <button
                          type="button"
                          data-testid={`system-prompt-toggle-${seq}`}
                          aria-expanded={promptExpanded}
                          onClick={() => toggleSystemPrompt(promptKey)}
                          className="flex w-full cursor-pointer items-center gap-2 rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] px-2.5 py-1.5 text-left transition-colors hover:border-[var(--border-strong)]"
                        >
                          <Badge tone={badgeTone} mono>
                            {t.created_by || "system"}
                          </Badge>
                          <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-[var(--muted-foreground)]">
                            {summarizeSystemWakePrompt(
                              t.created_by,
                              t.prompt || "",
                            )}
                          </span>
                          <span className="shrink-0 text-[11px] font-medium text-[var(--blue)]">
                            {promptExpanded ? "收起" : "展开上下文"}
                          </span>
                        </button>
                      )}
                      {(!systemWake || promptExpanded) &&
                        parsedPrompt.cleanText && (
                          <div
                            data-testid={`turn-prompt-${seq}`}
                            className={`${systemWake ? "mt-2 " : ""}whitespace-pre-wrap break-words text-[13.5px] leading-relaxed text-[var(--foreground)]`}
                          >
                            {parsedPrompt.cleanText}
                          </div>
                        )}
                      {wrappedHuman && (
                        <div className="mt-2">
                          <button
                            type="button"
                            data-testid={`wrapped-context-toggle-${seq}`}
                            aria-expanded={wrappedContextExpanded}
                            onClick={() =>
                              toggleSystemPrompt(`${promptKey}:ctx`)
                            }
                            className="flex w-full cursor-pointer items-center gap-2 rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] px-2.5 py-1 text-left transition-colors hover:border-[var(--border-strong)]"
                          >
                            <span className="min-w-0 flex-1 truncate font-mono text-[10.5px] text-[var(--subtle-foreground)]">
                              系统附带忙时入箱上下文 ·{" "}
                              {formatPromptSize(wrappedHuman.systemContext)}
                            </span>
                            <span className="shrink-0 text-[10.5px] font-medium text-[var(--blue)]">
                              {wrappedContextExpanded ? "收起" : "展开上下文"}
                            </span>
                          </button>
                          {wrappedContextExpanded && (
                            <div
                              data-testid={`wrapped-context-body-${seq}`}
                              className="mt-1.5 whitespace-pre-wrap break-words rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] px-2.5 py-2 font-mono text-[11px] leading-relaxed text-[var(--muted-foreground)]"
                            >
                              {wrappedHuman.systemContext}
                            </div>
                          )}
                        </div>
                      )}
                      {(!systemWake || promptExpanded) &&
                        parsedPrompt.attachments.length > 0 && (
                        <div
                          data-testid="turn-attachments"
                          className="mt-2 flex flex-wrap items-start gap-2"
                        >
                          {parsedPrompt.attachments.map((att, attIdx) =>
                            att.kind === "image" ? (
                              <a
                                key={`${att.url}-${attIdx}`}
                                href={att.url}
                                target="_blank"
                                rel="noopener noreferrer"
                                title={`${att.name} · ${att.meta}`}
                                data-testid="turn-attachment-image-link"
                                className="block overflow-hidden rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] transition-colors hover:border-[var(--border-strong)]"
                              >
                                <img
                                  src={att.url}
                                  alt={att.name}
                                  data-testid="turn-attachment-image"
                                  className="h-20 w-20 object-cover"
                                />
                              </a>
                            ) : (
                              <a
                                key={`${att.url}-${attIdx}`}
                                href={att.url}
                                target="_blank"
                                rel="noopener noreferrer"
                                title={att.path}
                                data-testid="turn-attachment-file"
                                className="inline-flex max-w-full items-center gap-1.5 rounded-full border border-[var(--border)] bg-[var(--surface)] px-2.5 py-1 text-[11.5px] text-[var(--foreground)] transition-colors hover:border-[var(--border-strong)]"
                              >
                                <FileText className="h-3.5 w-3.5 shrink-0 text-[var(--subtle-foreground)]" />
                                <span className="max-w-[220px] truncate">
                                  {att.name}
                                </span>
                                <span className="shrink-0 text-[10.5px] text-[var(--subtle-foreground)]">
                                  {att.meta}
                                </span>
                              </a>
                            ),
                          )}
                        </div>
                      )}
                      {isFirst && curRun.verify_cmd && (
                        <div className="mt-2 flex max-w-full items-start gap-1.5 rounded-[var(--radius-sm)] border border-[var(--border)] bg-[var(--code-bg)] px-2 py-0.5 font-mono text-[11px] text-[var(--subtle-foreground)]">
                          <Terminal className="mt-0.5 h-3 w-3 shrink-0" />
                          <span className="min-w-0 break-all">verify: {curRun.verify_cmd}</span>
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

                    {isFirst && (
                      <WorkspaceCollaborationSections
                        curRun={curRun}
                        childRuns={childRuns}
                        debatePosts={debatePosts}
                        decisionPosts={decisionPosts}
                        resolveActor={resolveActor}
                        onSelectRun={selectRun}
                        onMailPeer={(peer) =>
                          setMailTarget({ run: peer, rootRunId })
                        }
                      />
                    )}

                    {isLast &&
                      !isTerminalStatus(curRun.status) &&
                      curRun.status !== "idle" && <LiveStreamCard run={curRun} />}

                    {(t.output || t.error) && (
                      <TurnOutputCard
                        output={t.output}
                        error={t.error}
                        durationMs={t.duration_ms}
                        tokens={turnToks}
                        costUsd={t.cost_usd}
                        orchestration={turnOrchestrations[idx]}
                        onSelectRun={selectRun}
                      />
                    )}
                  </React.Fragment>
                );
              })}

              {showActiveWaveSection && (
                <ActiveWaveSection
                  curRun={curRun}
                  childRuns={childRuns}
                  activeChildRuns={activeChildRuns}
                  followupBoardPosts={followupBoardPosts}
                  activeWaveTasks={activeWaveTasks}
                  latestWavePosts={latestWavePosts}
                  totalTeamPosts={teamPosts.length}
                  liveHeadlines={liveHeadlines}
                  resolveActor={resolveActor}
                  onSelectRun={selectRun}
                  onOpenBoard={() => setRightTab("board")}
                />
              )}

              <ApprovalAuditList
                approvals={runApprovals}
                onDecided={onRefresh}
                mode="summary"
              />

              {isManagedWorktree(curRun) && !curRun.archived_at && (
                <WorktreeDiffCard run={curRun} onRefresh={onRefresh} />
              )}
            </motion.div>
          )}
        </div>
        </div>

        <AnimatePresence>
          {showJumpBottom && (
            <motion.div
              key="jump-to-bottom"
              initial={{ opacity: 0, y: 10 }}
              animate={{ opacity: 1, y: 0 }}
              exit={{ opacity: 0, y: 8 }}
              transition={{ duration: 0.14 }}
              className="pointer-events-none absolute inset-x-0 bottom-3 z-20 flex justify-center"
            >
              <button
                type="button"
                data-testid="jump-to-bottom-btn"
                onClick={scrollToBottom}
                className="pointer-events-auto inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-full border border-[var(--border-strong)] bg-[var(--surface-elevated)]/88 px-3.5 text-[11.5px] font-medium text-[var(--foreground)] shadow-[0_8px_24px_rgba(0,0,0,0.32)] backdrop-blur-md transition-colors hover:bg-[var(--surface-hover)]"
              >
                <ArrowDown className="h-3.5 w-3.5" />
                回到底部
              </button>
            </motion.div>
          )}
        </AnimatePresence>
      </div>

      {curRun?.archived_at ? (
        <div
          data-testid="archived-readonly-footer"
          className="flex shrink-0 items-center justify-between gap-3 border-t border-[var(--border)] bg-[var(--surface)] px-4 py-2.5 text-[12px] text-[var(--subtle-foreground)]"
        >
          <span className="min-w-0 truncate">
            当前为已归档历史会话（只读），恢复归档后可继续追问或投递黑板。
          </span>
          <Button
            variant="secondary"
            size="sm"
            disabled={unarchiving}
            onClick={handleUnarchiveRun}
          >
            {unarchiving ? "恢复中..." : "恢复归档并继续"}
          </Button>
        </div>
      ) : (
        <ComposerBar
          curRun={curRun}
          curProj={curProj}
          draftSeed={draftSeed}
          onDraftConsumed={() => setDraftSeed("")}
          onMessageSent={onMessageSent}
          onRefresh={onRefresh}
        />
      )}

      <DialogFrame
        open={mailTarget !== null}
        title={`直发邮件给 ${mailTarget?.run.label || mailTarget?.run.id || ""}`}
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
