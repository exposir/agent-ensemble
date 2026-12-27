// [INPUT]: 依赖 react、motion/react、lucide-react、../lib/api、../lib/attachments、../lib/utils、../store/use-toast-store 与 ./ui/NovaSelect
// [OUTPUT]: 导出 ComposerBar 底部会话组长对话、新建会话（含 Swarm Gateway 自动/手动人数）、子成员定向插话、蜂群只读问入口/收口补查/黑板投递切换（统一 getSwarmDeliverCopy 文案）与多模态附件上传输入栏组件
// [POS]: web/src/components 的主指令输入器，支持附件选择、粘贴、拖拽与预览，检视子成员时默认锚定当前会话组长，蜂群会话默认只读询问入口代理且切换会话自动回落，主输入框收口横向溢流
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

import { api, type SteerDeliver } from "../lib/api";
import { appendAttachmentsToPrompt, fmtFileSize } from "../lib/attachments";
import { cn, resolveRootRun } from "../lib/utils";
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

interface PendingAttachment {
  localId: string;
  name: string;
  size: number;
  mimeType: string;
  status: "uploading" | "ready";
  meta?: AttachmentMeta;
}

const SWARM_DELIVER_MODES = ["gateway", "blackboard"] as const;

const SWARM_DELIVER_COPY = {
  gateway: {
    label: "只读问入口",
    activeClass: "bg-[var(--green-bg)] text-[var(--green)]",
    hint: "只读问入口 · 不打断运行中工蜂 · Enter 发送",
    banner: "向蜂群入口代理询问进展或追问（只读，不打断运行中工蜂）",
    toast: "已向蜂群入口代理发送只读查询（未打断运行中工蜂）",
  },
  blackboard: {
    label: "投递黑板",
    activeClass: "bg-[var(--amber-bg)] text-[var(--amber)]",
    hint: "投递共享黑板 · 写入高优任务并广播唤醒平级工蜂 · Enter 发送",
    banner: "向共享黑板投递新任务（写入任务板并广播唤醒平级工蜂）",
    toast: "已投递到蜂群共享黑板并唤醒工蜂",
  },
};

const SWARM_SETTLED_GATEWAY_COPY = {
  label: "问入口/补查",
  activeClass: "bg-[var(--green-bg)] text-[var(--green)]",
  hint: "蜂群已收口 · 问入口可直答细节，要求补查将自动写黑板唤醒全部热工蜂 · Enter 发送",
  banner: "向蜂群入口代理追问细节，或直接要求补查遗漏（自动投递黑板唤醒全队）",
  toast: "已发送给蜂群入口代理（可直答或自动发起补查）",
};

export function getSwarmDeliverCopy(mode: SteerDeliver, isSettled: boolean) {
  return mode === "gateway" && isSettled
    ? SWARM_SETTLED_GATEWAY_COPY
    : SWARM_DELIVER_COPY[mode];
}

export function ComposerBar({
  curRun,
  curProj,
  draftSeed,
  onDraftConsumed,
  onRefresh,
}: {
  curRun: Run | null;
  curProj: Project | null;
  draftSeed?: string;
  onDraftConsumed?: () => void;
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
  const pushToast = useToastStore((s) => s.pushToast);

  const [promptText, setPromptText] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [attachments, setAttachments] = useState<PendingAttachment[]>([]);
  const [dragActive, setDragActive] = useState(false);
  const [swarmDeliver, setSwarmDeliver] = useState<SteerDeliver>("gateway");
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
  const swarmSessionRunId =
    isSessionLead && targetLeadRun?.mode === "swarm" ? targetLeadRun.id : null;
  const isSwarmSession = Boolean(swarmSessionRunId);
  const isSwarmSettled = Boolean(
    isSwarmSession &&
      targetLeadRun &&
      (targetLeadRun.status === "done" ||
        targetLeadRun.status === "failed" ||
        targetLeadRun.status === "cancelled"),
  );
  const swarmCopy = getSwarmDeliverCopy(swarmDeliver, isSwarmSettled);
  const isSwarmBlackboard = isSwarmSession && swarmDeliver === "blackboard";
  const BannerIcon = isSwarmSession ? (isSwarmBlackboard ? Megaphone : Eye) : Users;
  const bannerIconClass = isSwarmSession ? (isSwarmBlackboard ? "text-[var(--amber)]" : "text-[var(--green)]") : "text-[var(--blue)]";
  const hasText = promptText.trim().length > 0;
  const hasVerify = Boolean(verifyCmd.trim());

  // Any switch to another session must fall back to read-only gateway queries before paint so a stray Enter can't wake workers.
  useLayoutEffect(() => {
    setSwarmDeliver("gateway");
  }, [swarmSessionRunId]);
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
    setPromptText(draftSeed);
    onDraftConsumed?.();
    requestAnimationFrame(() => textareaRef.current?.focus());
  }, [draftSeed, onDraftConsumed]);

  // Smooth auto-resize textarea up to 220px
  useLayoutEffect(() => {
    const el = textareaRef.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(220, Math.max(44, el.scrollHeight))}px`;
  }, [promptText]);

  const modeOptions = useMemo(
    () => [
      { value: "team", label: "组长协作", sub: "Claude Agent Teams · 入口组长纯编排派队、零改码并汇总收口" },
      { value: "swarm", label: "无组长蜂群", sub: "只读入口/收口代理 · 自动定人数、不打断工蜂自治、收官结构化汇总" },
    ],
    [],
  );

  const workerOptions = useMemo(
    () => [
      { value: "0", label: "自动人数", sub: "入口代理按任务复杂度自动决定工蜂数" },
      { value: "2", label: "2 工蜂", sub: "手动指定 · 0 秒直发 · 轻量双路并行" },
      { value: "3", label: "3 工蜂", sub: "手动指定 · 0 秒直发 · 三路均衡吞吐" },
      { value: "4", label: "4 工蜂", sub: "手动指定 · 0 秒直发 · 四路高并发清队列" },
      { value: "6", label: "6 工蜂", sub: "手动指定 · 0 秒直发 · 大规模批量攻坚" },
    ],
    [],
  );

  const agentOptions = useMemo(
    () => [
      { value: "", label: "claude", sub: "Peer 持久会话 · 默认经 magpie" },
      { value: "codex", label: "codex", sub: "Peer 持久会话 · OpenAI Codex" },
      { value: "pi", label: "pi", sub: "Peer 持久会话 · Pi" },
      { value: "opencode", label: "opencode", sub: "Peer 持久会话 · OpenCode" },
      { value: "qoder", label: "qoder", sub: "Peer 持久会话 · Qoder" },
      { value: "dst", label: "dst", sub: "Peer 持久会话 · DeepSeek Harness" },
    ],
    [],
  );

  const modelOptions = useMemo(
    () => [
      { value: "group/deepseek1214", label: "DeepSeek 1214", sub: "默认高吞吐主力" },
      { value: "claude-sonnet-4-6", label: "Sonnet 4.6", sub: "Claude Sonnet 4.6" },
      { value: "gpt-5.4", label: "GPT-5.4", sub: "OpenAI GPT-5.4" },
      { value: "", label: "CLI 默认", sub: "跟随底层 CLI 配置" },
    ],
    [],
  );

  const sandboxOptions = useMemo(
    () => [
      { value: "", label: "隔离分支", sub: "git worktree (零改动自动回收)" },
      { value: "readonly", label: "只读调研", sub: "无写入 · 适合查证与审计" },
      { value: "orbstack", label: "容器沙盒", sub: "OrbStack 无网强隔离" },
    ],
    [],
  );

  const normalizedAgentValue = agentCli === "claude" ? "" : agentCli;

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
          await api.steerRun(targetLeadRun.id, text, swarmDeliver);
        } else {
          await api.steerRun(targetLeadRun.id, text);
        }
        setPromptText("");
        setAttachments([]);
        pushToast(
          isSwarmSession
            ? swarmCopy.toast
            : isIntervenePeer
              ? `已向子成员 ${targetLeadRun.label || targetLeadRun.id} 发送插话指令`
              : `已发送给会话组长 ${targetLeadRun.label || targetLeadRun.id}`,
          isSwarmBlackboard ? "amber" : "green",
        );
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
        setPromptText("");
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
          <div className="mb-1.5 flex items-center justify-between gap-2 border-b border-[var(--border)] pb-1.5 text-[11px]">
            <div className="flex min-w-0 items-center gap-1.5 text-[var(--subtle-foreground)]">
              {isIntervenePeer ? (
                <>
                  <CornerDownRight className="h-3 w-3 shrink-0 text-[var(--amber)]" />
                  <span className="truncate" data-testid="composer-peer-banner">
                    插话干预子成员{" "}
                    <span className="font-medium text-[var(--foreground)]">
                      {curRun.label || curRun.id}
                    </span>
                  </span>
                </>
              ) : isSessionLead && targetLeadRun ? (
                <>
                  <BannerIcon className={cn("h-3 w-3 shrink-0", bannerIconClass)} />
                  <span className={cn("truncate", isSwarmBlackboard && "text-[var(--amber)]")} data-testid="composer-lead-banner">
                    {isSwarmSession ? (
                      <>
                        {swarmCopy.label}{" "}
                        <span className={cn("font-medium", isSwarmBlackboard ? "text-[var(--amber)]" : "text-[var(--foreground)]")}>
                          {targetLeadRun.label || targetLeadRun.id}
                        </span>
                        {" · "}
                        {swarmCopy.banner}
                      </>
                    ) : (
                      <>
                        发给当前会话组长{" "}
                        <span className="font-medium text-[var(--foreground)]">
                          {targetLeadRun.label || targetLeadRun.id}
                        </span>
                        {isChildView
                          ? `（正在检视 ${curRun.label || curRun.id}，对话仍默认归口本会话组长）`
                          : "（独立分支与热上下文 · 自动直答或按需拉队）"}
                      </>
                    )}
                  </span>
                </>
              ) : (
                <>
                  <Plus className="h-3 w-3 shrink-0 text-[var(--green)]" />
                  <span className="truncate">
                    在{" "}
                    <span className="font-medium text-[var(--foreground)]">
                      {curProj?.name || "当前工作区"}
                    </span>{" "}
                    新建独立会话（自带专属组长与隔离分支）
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
                          "inline-flex cursor-pointer items-center gap-1 rounded-[3px] px-1.5 py-0.5 font-medium transition-colors",
                          swarmDeliver === mode
                            ? copy.activeClass
                            : "text-[var(--subtle-foreground)] hover:text-[var(--foreground)]",
                        )}
                      >
                        {mode === "blackboard" ? <Megaphone className="h-3 w-3" /> : <Eye className="h-3 w-3" />}
                        {copy.label}
                      </button>
                    );
                  })}
                </div>
              )}
              {isChildView && !isIntervenePeer && (
                <button
                  type="button"
                  data-testid="composer-intervene-peer"
                  onClick={() => setComposerMode("steer")}
                  className="shrink-0 cursor-pointer rounded-[var(--radius-sm)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--muted-foreground)] transition-colors hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
                >
                  插话干预此成员
                </button>
              )}
              {isIntervenePeer && (
                <button
                  type="button"
                  data-testid="composer-back-lead"
                  onClick={() => setComposerMode("lead")}
                  className="shrink-0 cursor-pointer rounded-[var(--radius-sm)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--blue)] transition-colors hover:bg-[var(--surface-hover)]"
                >
                  切回会话组长
                </button>
              )}
              {(isSessionLead || isIntervenePeer) ? (
                <button
                  type="button"
                  data-testid="composer-new-session"
                  onClick={() => startNewGoal()}
                  className="shrink-0 cursor-pointer rounded-[var(--radius-sm)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--muted-foreground)] transition-colors hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
                >
                  新建会话
                </button>
              ) : (
                <button
                  type="button"
                  onClick={() => setComposerMode("lead")}
                  className="shrink-0 cursor-pointer rounded-[var(--radius-sm)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--muted-foreground)] transition-colors hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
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
          onChange={(e) => setPromptText(e.target.value)}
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
              ? `向子成员 ${curRun.label || curRun.id} 追加纠偏或补充要求…`
              : isSessionLead && targetLeadRun
                ? isSwarmSession
                  ? `${swarmCopy.banner}…`
                  : `向当前会话组长 ${targetLeadRun.label || targetLeadRun.id} 继续追问或追加任务…`
                : normalizedRunMode === "swarm"
                  ? swarmWorkers === 0
                    ? `在 ${curProj?.name || "当前工作区"} 启动无组长蜂群（入口代理自动评估人数，工蜂全自主协作，收官结构化汇总）…`
                    : `在 ${curProj?.name || "当前工作区"} 启动无组长蜂群（${swarmWorkers} 名工蜂 0 秒直发，入口代理只读待命并收官汇总）…`
                  : `在 ${curProj?.name || "当前工作区"} 开启新会话（组长自动判断直答或拉小队）…`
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

        <div className="mt-1.5 flex items-center justify-between gap-2">
          <div className="flex min-w-0 flex-1 items-center gap-0.5">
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
              <span className={cn("truncate px-0.5 text-[11px]", isSwarmBlackboard ? "text-[var(--amber)]" : "text-[var(--subtle-foreground)]")}>
                {isIntervenePeer
                  ? "定向插话子成员 · Enter 发送"
                  : isSwarmSession
                    ? swarmCopy.hint
                    : "复用当前会话热上下文与独立分支 · 忙时自动入箱排队 · Enter 发送"}
              </span>
            ) : (
              <>
                <NovaSelect
                  variant="ghost"
                  value={normalizedRunMode}
                  options={modeOptions}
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
                    value={String(swarmWorkers)}
                    options={workerOptions}
                    onChange={(v) => {
                      const n = Number(v);
                      setSwarmWorkers(Number.isFinite(n) ? n : 0);
                    }}
                    title="平级工蜂数量"
                  />
                )}

                <span className="mx-0.5 h-3 w-px shrink-0 bg-[var(--border)]" />

                <NovaSelect
                  variant="ghost"
                  value={normalizedAgentValue}
                  options={agentOptions}
                  onChange={(v) => setAgentCli(v)}
                  icon={<Bot className="h-3.5 w-3.5" />}
                  title="底层 Agent 引擎"
                />

                <NovaSelect
                  variant="ghost"
                  value={model}
                  options={modelOptions}
                  onChange={(v) => setModel(v)}
                  icon={<Cpu className="h-3.5 w-3.5" />}
                  title="推理模型"
                />

                <span className="mx-0.5 h-3 w-px shrink-0 bg-[var(--border)]" />

                <NovaSelect
                  variant="ghost"
                  value={sandboxMode}
                  options={sandboxOptions}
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
