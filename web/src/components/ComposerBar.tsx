// [INPUT]: 依赖 react、motion/react、lucide-react、../lib/api、../lib/attachments、../lib/composer-options、../lib/run-display、../lib/utils、../store/use-ensemble-store、../store/use-toast-store 与 ./ui/NovaSelect
// [OUTPUT]: 导出 ComposerBar 底部会话组长对话、新建会话（含 Swarm Gateway 自动/手动人数）、子成员定向插话、蜂群入口/黑板投递切换、按目标分桶保活草稿与多模态附件上传输入栏组件
// [POS]: web/src/components 的主指令输入器，支持附件选择、粘贴、拖拽与预览，按会话/目标分桶读写内存草稿，蜂群会话持久化记忆上次入口/黑板投递与唤醒人数选择，主输入框收口横向溢流
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import {
  ArrowUp,
  Bot,
  CornerDownRight,
  Cpu,
  Eye,
  FileText,
  GitBranch,
  Hexagon,
  LoaderCircle,
  Megaphone,
  Paperclip,
  Plus,
  Terminal,
  Users,
  X,
} from "lucide-react";

import { api } from "../lib/api";
import { appendAttachmentsToPrompt, fmtFileSize } from "../lib/attachments";
import {
  COMPOSER_AGENT_OPTIONS,
  COMPOSER_MODE_OPTIONS,
  COMPOSER_MODEL_OPTIONS,
  COMPOSER_SANDBOX_OPTIONS,
  COMPOSER_WORKER_OPTIONS,
  MAX_SWARM_WORKERS,
  SWARM_DELIVER_MODES,
  buildSwarmWakeOptions,
  getSwarmDeliverCopy,
} from "../lib/composer-options";
import { runDisplayTitle } from "../lib/run-display";
import { cn, isTerminalStatus, resolveRootRun } from "../lib/utils";
import { useEnsembleStore } from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import type {
  AttachmentMeta,
  Project,
  Run,
  RunMode,
  SandboxMode,
} from "../types";
import { NovaSelect } from "./ui/NovaSelect";

export { getSwarmDeliverCopy };

interface PendingAttachment {
  localId: string;
  name: string;
  size: number;
  mimeType: string;
  status: "uploading" | "ready";
  meta?: AttachmentMeta;
}

export function ComposerBar({
  curRun,
  curProj,
  draftSeed,
  onDraftConsumed,
  onMessageSent,
  onRefresh,
}: {
  curRun: Run | null;
  curProj: Project | null;
  draftSeed?: string;
  onDraftConsumed?: () => void;
  onMessageSent?: () => void;
  onRefresh: () => void;
}) {
  const overviewRuns = useEnsembleStore((s) => s.overview.runs);
  const composerMode = useEnsembleStore((s) => s.composerMode);
  const setComposerMode = useEnsembleStore((s) => s.setComposerMode);
  const selectRun = useEnsembleStore((s) => s.selectRun);
  const startNewGoal = useEnsembleStore((s) => s.startNewGoal);
  const runMode = useEnsembleStore((s) => s.runMode);
  const setRunMode = useEnsembleStore((s) => s.setRunMode);
  const swarmWorkers = useEnsembleStore((s) => s.swarmWorkers);
  const setSwarmWorkers = useEnsembleStore((s) => s.setSwarmWorkers);
  const swarmDeliver = useEnsembleStore((s) => s.swarmDeliver);
  const setSwarmDeliver = useEnsembleStore((s) => s.setSwarmDeliver);
  const swarmWakeWorkers = useEnsembleStore((s) => s.swarmWakeWorkers);
  const setSwarmWakeWorkers = useEnsembleStore((s) => s.setSwarmWakeWorkers);
  const agentCli = useEnsembleStore((s) => s.agentCli);
  const setAgentCli = useEnsembleStore((s) => s.setAgentCli);
  const model = useEnsembleStore((s) => s.model);
  const setModel = useEnsembleStore((s) => s.setModel);
  const sandboxMode = useEnsembleStore((s) => s.sandboxMode);
  const setSandboxMode = useEnsembleStore((s) => s.setSandboxMode);
  const verifyOpen = useEnsembleStore((s) => s.verifyOpen);
  const setVerifyOpen = useEnsembleStore((s) => s.setVerifyOpen);
  const verifyCmd = useEnsembleStore((s) => s.verifyCmd);
  const setVerifyCmd = useEnsembleStore((s) => s.setVerifyCmd);
  const setComposerDraft = useEnsembleStore((s) => s.setComposerDraft);
  const clearComposerDraft = useEnsembleStore((s) => s.clearComposerDraft);
  const pushToast = useToastStore((s) => s.pushToast);

  const [submitting, setSubmitting] = useState(false);
  const [scaling, setScaling] = useState(false);
  const [attachments, setAttachments] = useState<PendingAttachment[]>([]);
  const [dragActive, setDragActive] = useState(false);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const uploadSeqRef = useRef(0);

  const rootRun = useMemo(
    () => resolveRootRun(overviewRuns, curRun),
    [overviewRuns, curRun],
  );
  // Normalize any legacy persisted "chief" or "solo" mode cleanly to our 2 multi-agent paradigms.
  const normalizedRunMode: RunMode = runMode === "swarm" ? "swarm" : "team";
  const isChildView = Boolean(curRun && curRun.depth > 0);
  const isIntervenePeer = Boolean(isChildView && composerMode === "steer");
  const isSessionLead = Boolean(
    curRun &&
      (composerMode === "lead" ||
        (composerMode === "steer" && !isChildView)),
  );
  const targetLeadRun = isIntervenePeer ? curRun : rootRun || curRun;
  const draftKey =
    isIntervenePeer && curRun
      ? `steer:${curRun.id}`
      : isSessionLead && targetLeadRun
        ? `lead:${targetLeadRun.id}`
        : `goal:${curProj?.id || "__default__"}`;
  const promptText = useEnsembleStore((s) => s.composerDrafts[draftKey] ?? "");
  const curRunTitle = runDisplayTitle(curRun);
  const targetLeadTitle = runDisplayTitle(targetLeadRun);
  const swarmSessionRunId =
    isSessionLead && targetLeadRun?.mode === "swarm" ? targetLeadRun.id : null;
  const isSwarmSession = Boolean(swarmSessionRunId);
  const { swarmPoolSize, swarmActiveWorkers } = useMemo(() => {
    if (!swarmSessionRunId) return { swarmPoolSize: 0, swarmActiveWorkers: 0 };
    let pool = 0;
    let active = 0;
    for (const r of overviewRuns) {
      if (r.depth <= 0 || resolveRootRun(overviewRuns, r)?.id !== swarmSessionRunId) continue;
      pool++;
      if (!isTerminalStatus(r.status)) active++;
    }
    return { swarmPoolSize: pool, swarmActiveWorkers: active };
  }, [overviewRuns, swarmSessionRunId]);
  const isSwarmSettled = Boolean(
    isSwarmSession && targetLeadRun && isTerminalStatus(targetLeadRun.status) && swarmActiveWorkers === 0,
  );
  const swarmWakeOptions = useMemo(
    () => buildSwarmWakeOptions(swarmPoolSize, swarmWakeWorkers),
    [swarmPoolSize, swarmWakeWorkers],
  );
  const swarmCopy = getSwarmDeliverCopy(swarmDeliver, isSwarmSettled);
  const isSwarmBlackboard = isSwarmSession && swarmDeliver === "blackboard";
  const BannerIcon = isSwarmSession ? (isSwarmBlackboard ? Megaphone : Eye) : Users;
  const bannerIconClass = isSwarmSession ? (isSwarmBlackboard ? "text-[var(--amber)]" : "text-[var(--green)]") : "text-[var(--blue)]";
  const hasText = promptText.trim().length > 0;
  const hasVerify = Boolean(verifyCmd.trim());

  const readyAttachments = useMemo(
    () =>
      attachments.flatMap((item) =>
        item.status === "ready" && item.meta ? [item.meta] : [],
      ),
    [attachments],
  );
  const uploadingAttachments = attachments.some(
    (item) => item.status === "uploading",
  );
  const canSend = (hasText || readyAttachments.length > 0) && !uploadingAttachments;

  // Accept one-click starter prompt from empty state
  useEffect(() => {
    if (!draftSeed) return;
    setComposerDraft(draftKey, draftSeed);
    onDraftConsumed?.();
    requestAnimationFrame(() => textareaRef.current?.focus());
  }, [draftKey, draftSeed, onDraftConsumed, setComposerDraft]);

  // Smooth auto-resize textarea up to 220px
  useLayoutEffect(() => {
    const el = textareaRef.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(220, Math.max(44, el.scrollHeight))}px`;
  }, [promptText]);

  const handleScaleSwarm = async (payload: { add?: number; target?: number }) => {
    if (!targetLeadRun || scaling) return;
    setScaling(true);
    try {
      const res = await api.scaleSwarm(targetLeadRun.id, payload);
      const msg = res.cancelled.length > 0
        ? `已缩减 ${res.cancelled.length} 名工蜂（当前活跃 ${res.active_size} 人）`
        : `已扩容 ${res.spawned.length} 名新工蜂（池内共 ${res.pool_size} 人）`;
      pushToast(msg, "green");
      onRefresh();
    } catch (err) {
      pushToast(`扩缩容失败: ${(err as Error).message}`, "red");
    } finally {
      setScaling(false);
    }
  };

  const uploadFiles = async (files: File[]) => {
    const incoming = files.filter(Boolean);
    if (!incoming.length) return;
    const drafts = incoming.map((file) => {
      uploadSeqRef.current += 1;
      const seq = uploadSeqRef.current;
      return {
        localId: `att_local_${seq}`,
        file,
        name: file.name || `attachment_${seq}`,
      };
    });
    setAttachments((prev) => [
      ...prev,
      ...drafts.map(({ localId, file, name }) => ({
        localId,
        name,
        size: file.size,
        mimeType: file.type,
        status: "uploading" as const,
      })),
    ]);
    await Promise.all(
      drafts.map(async ({ localId, file }) => {
        try {
          const meta = await api.uploadAttachment(file);
          setAttachments((prev) =>
            prev.map((item) =>
              item.localId === localId
                ? { ...item, status: "ready", meta }
                : item,
            ),
          );
        } catch (err) {
          setAttachments((prev) =>
            prev.filter((item) => item.localId !== localId),
          );
          pushToast(`附件上传失败: ${(err as Error).message}`, "red");
        }
      }),
    );
  };

  const removeAttachment = (localId: string) => {
    setAttachments((prev) => prev.filter((item) => item.localId !== localId));
  };

  const handleFileInputChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(e.target.files || []);
    e.target.value = "";
    if (files.length) void uploadFiles(files);
  };

  const handlePaste = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const cd =
      e.clipboardData ||
      (e.nativeEvent as ClipboardEvent | undefined)?.clipboardData;
    if (!cd) return;
    const files: File[] = [];
    if (cd.items && cd.items.length) {
      for (const item of Array.from(cd.items)) {
        if (item.kind === "file") {
          const file = item.getAsFile?.();
          if (file) files.push(file);
        }
      }
    }
    if (!files.length && cd.files?.length) {
      files.push(...Array.from(cd.files));
    }
    if (files.length) {
      e.preventDefault();
      void uploadFiles(files);
    }
  };

  const handleDragOver = (e: React.DragEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!dragActive) setDragActive(true);
  };

  const handleDragLeave = (e: React.DragEvent<HTMLFormElement>) => {
    const next = e.relatedTarget as Node | null;
    if (!next || !e.currentTarget.contains(next)) {
      setDragActive(false);
    }
  };

  const handleDrop = (e: React.DragEvent<HTMLFormElement>) => {
    e.preventDefault();
    setDragActive(false);
    const files = Array.from(e.dataTransfer?.files || []);
    if (files.length) void uploadFiles(files);
  };

  const handleSubmit = async (e?: React.FormEvent) => {
    e?.preventDefault();
    const trimmedText = promptText.trim();
    if (submitting) return;
    if (uploadingAttachments) {
      pushToast("附件仍在上传中，请稍候", "amber");
      return;
    }
    if (!trimmedText && readyAttachments.length === 0) return;
    const baseText = trimmedText || "请分析以下附件";
    const text = appendAttachmentsToPrompt(baseText, readyAttachments);

    setSubmitting(true);
    try {
      if ((isIntervenePeer || isSessionLead) && targetLeadRun) {
        if (isSwarmSession) {
          await api.steerRun(
            targetLeadRun.id,
            text,
            swarmDeliver,
            swarmDeliver === "blackboard" && isSwarmSettled ? swarmWakeWorkers : undefined,
          );
        } else {
          await api.steerRun(targetLeadRun.id, text);
        }
        clearComposerDraft(draftKey);
        setAttachments([]);
        pushToast(
          isSwarmSession
            ? swarmCopy.toast
            : isIntervenePeer
              ? `已向子成员 ${targetLeadTitle} 发送插话指令`
              : `已发送给会话组长 ${targetLeadTitle}`,
          isSwarmBlackboard ? "amber" : "green",
        );
        onMessageSent?.();
        onRefresh();
      } else {
        if (!curProj) {
          pushToast("请先在左侧选择或注册一个工作区", "amber");
          return;
        }
        const created = await api.createRun({
          project_id: curProj.id,
          mode: normalizedRunMode,
          goal: text,
          workers: normalizedRunMode === "swarm" ? swarmWorkers : undefined,
          agent_cli: agentCli || undefined,
          model: model || undefined,
          sandbox_mode: sandboxMode || undefined,
          verify_cmd:
            verifyOpen && verifyCmd.trim() ? verifyCmd.trim() : undefined,
        });
        clearComposerDraft(draftKey);
        setAttachments([]);
        setVerifyCmd("");
        selectRun(created.id);
        pushToast(
          normalizedRunMode === "swarm"
            ? swarmWorkers === 0
              ? `已在 ${curProj.name} 启动无组长蜂群（入口代理自动评估人数，工蜂全自主协作，收官结构化汇总）`
              : `已在 ${curProj.name} 启动无组长蜂群（${swarmWorkers} 名平级工蜂 · 0 秒直发 · 入口代理只读待命）`
            : `已在 ${curProj.name} 启动新会话组长`,
          "green",
        );
        onMessageSent?.();
        onRefresh();
      }
    } catch (err) {
      pushToast(`提交失败: ${(err as Error).message}`, "red");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="shrink-0 bg-[var(--background)] px-5 pt-2 pb-3.5">
      <form
        onSubmit={handleSubmit}
        onDragOver={handleDragOver}
        onDragLeave={handleDragLeave}
        onDrop={handleDrop}
        data-testid="composer-card"
        className={cn(
          "mx-auto max-w-[780px] rounded-2xl border border-[var(--border-strong)] bg-[var(--surface-elevated)] px-3.5 pt-2.5 pb-2 shadow-[0_6px_24px_rgba(0,0,0,0.22)] transition-colors focus-within:border-[var(--subtle-foreground)]",
          dragActive &&
            "border-[var(--green)] shadow-[0_0_0_3px_var(--green-bg)]",
        )}
      >
        <input
          ref={fileInputRef}
          type="file"
          multiple
          data-testid="composer-file-input"
          className="hidden"
          onChange={handleFileInputChange}
        />
        {curRun && (
          <div data-testid="composer-header" className="mb-1.5 flex items-center justify-between gap-2 border-b border-[var(--border)] pb-1.5 text-[11px]">
            <div className="flex min-w-0 flex-1 items-center gap-1.5 text-[var(--subtle-foreground)]">
              {isIntervenePeer ? (
                <>
                  <CornerDownRight className="h-3 w-3 shrink-0 text-[var(--amber)]" />
                  <span className="min-w-0 truncate" title={`插话 · ${curRunTitle}`} data-testid="composer-peer-banner">
                    插话 · <span className="font-medium text-[var(--foreground)]">{curRunTitle}</span>
                  </span>
                </>
              ) : isSessionLead && targetLeadRun ? (
                <>
                  <BannerIcon className={cn("h-3 w-3 shrink-0", bannerIconClass)} />
                  <span
                    className={cn("min-w-0 truncate", isSwarmBlackboard && "text-[var(--amber)]")}
                    title={isSwarmSession ? (isSwarmBlackboard ? "蜂群 · 黑板" : "蜂群") : isChildView ? `发给组长 · 正在看 ${curRunTitle}` : "发给组长"}
                    data-testid="composer-lead-banner"
                  >
                    {isSwarmSession ? (
                      <span className={cn("font-medium", isSwarmBlackboard ? "text-[var(--amber)]" : "text-[var(--foreground)]")}>
                        {isSwarmBlackboard ? "蜂群 · 黑板" : "蜂群"}
                      </span>
                    ) : (
                      <>
                        <span className="font-medium text-[var(--foreground)]">发给组长</span>
                        {isChildView ? ` · 正在看 ${curRunTitle}` : ""}
                      </>
                    )}
                  </span>
                </>
              ) : (
                <>
                  <Plus className="h-3 w-3 shrink-0 text-[var(--green)]" />
                  <span className="min-w-0 truncate">
                    新建会话 · <span className="font-medium text-[var(--foreground)]">{curProj?.name || "当前工作区"}</span>
                  </span>
                </>
              )}
            </div>
            <div className="flex shrink-0 items-center gap-1">
              {isSwarmSession && (
                <div role="group" aria-label="蜂群发送目标" className="inline-flex shrink-0 items-center rounded-[var(--radius-sm)] border border-[var(--border)] bg-[var(--background)] p-0.5 text-[10.5px]">
                  {SWARM_DELIVER_MODES.map((mode) => {
                    const copy = getSwarmDeliverCopy(mode, isSwarmSettled);
                    return (
                      <button
                        key={mode}
                        type="button"
                        data-testid={`composer-swarm-deliver-${mode}`}
                        aria-pressed={swarmDeliver === mode}
                        onClick={() => setSwarmDeliver(mode)}
                        className={cn(
                          "inline-flex cursor-pointer items-center gap-1 whitespace-nowrap rounded-[3px] px-1.5 py-0.5 font-medium transition-colors",
                          swarmDeliver === mode
                            ? copy.activeClass
                            : "text-[var(--subtle-foreground)] hover:text-[var(--foreground)]",
                        )}
                      >
                        {mode === "blackboard" ? <Megaphone className="h-3 w-3 shrink-0" /> : <Eye className="h-3 w-3 shrink-0" />}
                        {copy.label}
                      </button>
                    );
                  })}
                </div>
              )}
              {isSwarmBlackboard && isSwarmSettled && (
                <NovaSelect
                  testId="composer-swarm-wake-select"
                  value={String(swarmWakeWorkers)}
                  placement="top"
                  align="right"
                  title="蜂群黑板唤醒与弹性扩容并发"
                  className="text-[10.5px]"
                  options={swarmWakeOptions}
                  onChange={(v) => setSwarmWakeWorkers(Number(v))}
                />
              )}
              {isSwarmSession && !isSwarmSettled && swarmPoolSize > 0 && (
                <div role="group" aria-label="运行中弹性扩缩容" className="inline-flex shrink-0 items-center rounded-[var(--radius-sm)] border border-[var(--border)] bg-[var(--background)] p-0.5 text-[10.5px]">
                  {swarmActiveWorkers >= 2 && (
                    <button type="button" data-testid="composer-swarm-scale-down" disabled={scaling} title="缩减 1 名运行中工蜂（释放其任务回黑板）" onClick={() => void handleScaleSwarm({ target: swarmActiveWorkers - 1 })} className="cursor-pointer whitespace-nowrap rounded-[3px] px-1.5 py-0.5 font-medium text-[var(--subtle-foreground)] transition-colors hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)] disabled:opacity-40">-1</button>
                  )}
                  {swarmPoolSize < MAX_SWARM_WORKERS && (
                    <button type="button" data-testid="composer-swarm-scale-up" disabled={scaling} title="立即增援 1 名平级工蜂加入当前蜂群" onClick={() => void handleScaleSwarm({ add: 1 })} className="cursor-pointer whitespace-nowrap rounded-[3px] px-1.5 py-0.5 font-medium text-[var(--blue)] transition-colors hover:bg-[var(--blue-bg)] disabled:opacity-40">+1 工蜂</button>
                  )}
                </div>
              )}
              {isChildView && !isIntervenePeer && (
                <button
                  type="button"
                  data-testid="composer-intervene-peer"
                  onClick={() => setComposerMode("steer")}
                  className="shrink-0 cursor-pointer whitespace-nowrap rounded-[var(--radius-sm)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--muted-foreground)] transition-colors hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
                >
                  插话干预此成员
                </button>
              )}
              {isIntervenePeer && (
                <button
                  type="button"
                  data-testid="composer-back-lead"
                  onClick={() => setComposerMode("lead")}
                  className="shrink-0 cursor-pointer whitespace-nowrap rounded-[var(--radius-sm)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--blue)] transition-colors hover:bg-[var(--surface-hover)]"
                >
                  切回会话组长
                </button>
              )}
              {(isSessionLead || isIntervenePeer) ? (
                <button
                  type="button"
                  data-testid="composer-new-session"
                  onClick={() => startNewGoal()}
                  className="shrink-0 cursor-pointer whitespace-nowrap rounded-[var(--radius-sm)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--muted-foreground)] transition-colors hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
                >
                  新建会话
                </button>
              ) : (
                <button
                  type="button"
                  onClick={() => setComposerMode("lead")}
                  className="shrink-0 cursor-pointer whitespace-nowrap rounded-[var(--radius-sm)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--muted-foreground)] transition-colors hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
                >
                  切回当前会话
                </button>
              )}
            </div>
          </div>
        )}

        {attachments.length > 0 && (
          <div
            data-testid="composer-attachments"
            className="mb-2 flex flex-wrap items-center gap-2 rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] p-2"
          >
            {attachments.map((item) => (
              <div
                key={item.localId}
                data-testid="composer-attachment-chip"
                className="flex min-w-0 items-center gap-2 rounded-[var(--radius-md)] border border-[var(--border-strong)] bg-[var(--surface-elevated)] py-1 pr-1 pl-2"
              >
                {item.status === "uploading" ? (
                  <LoaderCircle className="h-4 w-4 shrink-0 animate-spin text-[var(--subtle-foreground)]" />
                ) : item.meta?.is_image ? (
                  <img
                    src={item.meta.url}
                    alt={item.meta.name}
                    data-testid="composer-attachment-thumb"
                    className="h-9 w-9 shrink-0 rounded-[var(--radius-sm)] object-cover"
                  />
                ) : (
                  <FileText className="h-4 w-4 shrink-0 text-[var(--subtle-foreground)]" />
                )}
                <div className="min-w-0">
                  <div
                    className="max-w-[180px] truncate text-[11.5px] font-medium text-[var(--foreground)]"
                    title={item.name}
                  >
                    {item.name}
                  </div>
                  <div className="text-[10.5px] text-[var(--subtle-foreground)]">
                    {item.status === "uploading"
                      ? "上传中…"
                      : item.meta
                        ? `${item.meta.mime_type}, ${fmtFileSize(item.meta.size)}`
                        : fmtFileSize(item.size)}
                  </div>
                </div>
                <button
                  type="button"
                  title={`移除 ${item.name}`}
                  aria-label={`移除 ${item.name}`}
                  onClick={() => removeAttachment(item.localId)}
                  className="grid h-5 w-5 shrink-0 cursor-pointer place-items-center rounded text-[var(--subtle-foreground)] transition-colors hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
                >
                  <X className="h-3 w-3" />
                </button>
              </div>
            ))}
          </div>
        )}

        <textarea
          ref={textareaRef}
          rows={1}
          value={promptText}
          onChange={(e) => setComposerDraft(draftKey, e.target.value)}
          onPaste={handlePaste}
          onKeyDown={(e) => {
            if (
              e.key === "Enter" &&
              !e.shiftKey &&
              !e.nativeEvent.isComposing
            ) {
              e.preventDefault();
              void handleSubmit();
            }
          }}
          placeholder={
            isIntervenePeer && curRun
              ? `向 ${curRunTitle} 发送纠偏指令…`
              : isSessionLead && targetLeadRun
                ? isSwarmSession
                  ? swarmCopy.placeholder
                  : "继续追问或追加任务…"
                : normalizedRunMode === "swarm"
                  ? `在 ${curProj?.name || "当前工作区"} 发起蜂群任务…`
                  : `在 ${curProj?.name || "当前工作区"} 输入任务…`
          }
          className="block max-h-[220px] min-h-[44px] w-full resize-none overflow-x-hidden border-none bg-transparent px-0.5 py-1 text-[13.5px] leading-relaxed text-[var(--foreground)] outline-none placeholder:text-[var(--subtle-foreground)]"
        />

        <AnimatePresence initial={false}>
          {!(isSessionLead || isIntervenePeer) && verifyOpen && (
            <motion.div
              initial={{ height: 0, opacity: 0 }}
              animate={{ height: "auto", opacity: 1 }}
              exit={{ height: 0, opacity: 0 }}
              transition={{ duration: 0.14 }}
              className="overflow-hidden"
            >
              <div className="mt-1 flex items-center gap-2 rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] px-2.5 py-1">
                <Terminal className="h-3.5 w-3.5 shrink-0 text-[var(--subtle-foreground)]" />
                <input
                  value={verifyCmd}
                  onChange={(e) => setVerifyCmd(e.target.value)}
                  placeholder="完成前必过验证命令，例如 go test ./... 或 npm test"
                  className="h-6 min-w-0 flex-1 border-none bg-transparent font-mono text-[11.5px] text-[var(--foreground)] outline-none placeholder:text-[var(--subtle-foreground)]"
                />
                <button
                  type="button"
                  title="关闭验证门禁"
                  onClick={() => {
                    setVerifyCmd("");
                    setVerifyOpen(false);
                  }}
                  className="cursor-pointer rounded p-0.5 text-[var(--subtle-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            </motion.div>
          )}
        </AnimatePresence>

        <div className="mt-1.5 flex items-end justify-between gap-2">
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-0.5 gap-y-1">
            <button
              type="button"
              data-testid="composer-attach-btn"
              title="上传图片或文件附件"
              onClick={() => fileInputRef.current?.click()}
              className={cn(
                "inline-flex h-7 w-7 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-md)] transition-colors",
                attachments.length > 0
                  ? "bg-[var(--green-bg)] text-[var(--green)]"
                  : "text-[var(--subtle-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]",
              )}
            >
              <Paperclip className="h-3.5 w-3.5" />
            </button>
            {isSessionLead || isIntervenePeer ? (
              <span
                data-testid="composer-footer-hint"
                className={cn("min-w-0 flex-1 truncate px-0.5 text-[11px]", isSwarmBlackboard ? "text-[var(--amber)]" : "text-[var(--subtle-foreground)]")}
              >
                {isIntervenePeer
                  ? "定向插话 · Enter 发送"
                  : isSwarmSession
                    ? swarmCopy.hint
                    : "Enter 发送 · Shift+Enter 换行"}
              </span>
            ) : (
              <>
                <NovaSelect
                  variant="ghost"
                  className="min-w-0 shrink"
                  value={normalizedRunMode}
                  options={COMPOSER_MODE_OPTIONS}
                  onChange={(v) => {
                    setRunMode(v as RunMode);
                    setComposerMode("goal");
                  }}
                  icon={
                    normalizedRunMode === "swarm" ? (
                      <Hexagon className="h-3.5 w-3.5 text-[var(--green)]" />
                    ) : (
                      <Users className="h-3.5 w-3.5" />
                    )
                  }
                  title="协作模式"
                />

                {normalizedRunMode === "swarm" && (
                  <NovaSelect
                    variant="ghost"
                    className="min-w-0 shrink"
                    value={String(swarmWorkers)}
                    options={COMPOSER_WORKER_OPTIONS}
                    onChange={(v) => {
                      const n = Number(v);
                      setSwarmWorkers(Number.isFinite(n) ? n : 0);
                    }}
                    title="平级工蜂数量"
                  />
                )}

                <span className="mx-0.5 hidden h-3 w-px shrink-0 bg-[var(--border)] xl:inline-block" />

                <NovaSelect
                  variant="ghost"
                  className="min-w-0 shrink"
                  value={agentCli}
                  options={COMPOSER_AGENT_OPTIONS}
                  onChange={(v) => {
                    setAgentCli(v);
                    const lm = model.toLowerCase();
                    if ((v === "" || v === "agy") && (lm.startsWith("group/deepseek") || lm.startsWith("claude-") || lm.startsWith("gpt-"))) {
                      setModel("");
                    } else if (v === "claude" && (lm.startsWith("gemini-") || lm.startsWith("gpt-"))) {
                      setModel("");
                    }
                  }}
                  icon={<Bot className="h-3.5 w-3.5" />}
                  title="底层 Agent 引擎"
                />

                <NovaSelect
                  variant="ghost"
                  className="min-w-0 shrink"
                  value={model}
                  options={COMPOSER_MODEL_OPTIONS}
                  onChange={(v) => setModel(v)}
                  icon={<Cpu className="h-3.5 w-3.5" />}
                  title="推理模型"
                />

                <span className="mx-0.5 hidden h-3 w-px shrink-0 bg-[var(--border)] xl:inline-block" />

                <NovaSelect
                  variant="ghost"
                  className="min-w-0 shrink"
                  value={sandboxMode}
                  options={COMPOSER_SANDBOX_OPTIONS}
                  onChange={(v) => setSandboxMode(v as SandboxMode)}
                  icon={<GitBranch className="h-3.5 w-3.5" />}
                  title="沙盒隔离级别"
                />

                <button
                  type="button"
                  title="设置自动验收测试命令"
                  onClick={() => setVerifyOpen(!verifyOpen)}
                  className={cn(
                    "inline-flex h-7 shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-md)] px-2 text-[11.5px] font-medium transition-colors",
                    verifyOpen || hasVerify
                      ? "bg-[var(--green-bg)] text-[var(--green)]"
                      : "text-[var(--subtle-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]",
                  )}
                >
                  <Terminal className="h-3.5 w-3.5" />
                  <span>门禁</span>
                </button>
              </>
            )}
          </div>

          <button
            type="submit"
            disabled={submitting || !canSend}
            title={
              isIntervenePeer
                ? "发送定向插话指令"
                : isSessionLead
                  ? isSwarmSession
                    ? swarmCopy.label
                    : "发送给当前会话组长"
                  : "启动新会话"
            }
            className={cn(
              "grid h-7 w-7 shrink-0 place-items-center rounded-full transition-all",
              canSend && !submitting
                ? isSwarmBlackboard
                  ? "cursor-pointer bg-[var(--amber)] text-[var(--background)] shadow-sm hover:opacity-90 active:scale-[0.94]"
                  : "cursor-pointer bg-[var(--primary)] text-[var(--primary-foreground)] shadow-sm hover:opacity-90 active:scale-[0.94]"
                : "cursor-not-allowed bg-[var(--surface-active)] text-[var(--subtle-foreground)]",
            )}
          >
            {submitting ? (
              <LoaderCircle className="h-3.5 w-3.5 animate-spin" />
            ) : (
              <ArrowUp className="h-4 w-4" strokeWidth={2.25} />
            )}
          </button>
        </div>
      </form>
    </div>
  );
}
