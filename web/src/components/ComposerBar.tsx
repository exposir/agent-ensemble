// [INPUT]: 依赖 react、motion/react、lucide-react、../lib/api、../lib/utils、../store/use-toast-store 与 ./ui/NovaSelect
// [OUTPUT]: 导出 ComposerBar 底部会话组长对话、新建会话与子成员定向插话输入栏组件
// [POS]: web/src/components 的主指令输入器，检视子成员时默认锚定当前会话组长，显式点击才插话干预子成员
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import {
  ArrowUp,
  Bot,
  CornerDownRight,
  Cpu,
  GitBranch,
  LoaderCircle,
  Plus,
  Terminal,
  User,
  Users,
  X,
} from "lucide-react";

import { api } from "../lib/api";
import { cn, resolveRootRun } from "../lib/utils";
import { useEnsembleStore } from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import type { Project, Run, RunMode, SandboxMode } from "../types";
import { NovaSelect } from "./ui/NovaSelect";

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
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);

  const rootRun = useMemo(
    () => resolveRootRun(overviewRuns, curRun),
    [overviewRuns, curRun],
  );
  // Normalize any legacy persisted "chief" mode cleanly to unified "team" (Session Lead).
  const normalizedRunMode: RunMode = runMode === "solo" ? "solo" : "team";
  const isChildView = Boolean(curRun && curRun.depth > 0);
  const isIntervenePeer = Boolean(isChildView && composerMode === "steer");
  const isSessionLead = Boolean(
    curRun &&
      (composerMode === "lead" ||
        (composerMode === "steer" && !isChildView)),
  );
  const targetLeadRun = isIntervenePeer ? curRun : rootRun || curRun;
  const hasText = promptText.trim().length > 0;
  const hasVerify = Boolean(verifyCmd.trim());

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
      { value: "team", label: "组长协作", sub: "每会话独立组长 · 简单事直答，大活自动拉队并支持多轮追问" },
      { value: "solo", label: "单兵直跑", sub: "单会话轻量直出，不拆小队" },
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

  const handleSubmit = async (e?: React.FormEvent) => {
    e?.preventDefault();
    const text = promptText.trim();
    if (!text || submitting) return;

    setSubmitting(true);
    try {
      if ((isIntervenePeer || isSessionLead) && targetLeadRun) {
        await api.steerRun(targetLeadRun.id, text);
        setPromptText("");
        pushToast(
          isIntervenePeer
            ? `已向子成员 ${targetLeadRun.label || targetLeadRun.id} 发送插话指令`
            : `已发送给会话组长 ${targetLeadRun.label || targetLeadRun.id}`,
          "green",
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
          agent_cli: agentCli || undefined,
          model: model || undefined,
          sandbox_mode: sandboxMode || undefined,
          verify_cmd:
            verifyOpen && verifyCmd.trim() ? verifyCmd.trim() : undefined,
        });
        setPromptText("");
        setVerifyCmd("");
        selectRun(created.id);
        pushToast(
          normalizedRunMode === "team"
            ? `已在 ${curProj.name} 启动新会话组长`
            : `已在 ${curProj.name} 启动单兵任务`,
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
        className="mx-auto max-w-[780px] rounded-2xl border border-[var(--border-strong)] bg-[var(--surface-elevated)] px-3.5 pt-2.5 pb-2 shadow-[0_6px_24px_rgba(0,0,0,0.22)] transition-colors focus-within:border-[var(--subtle-foreground)]"
      >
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
                  <Users className="h-3 w-3 shrink-0 text-[var(--blue)]" />
                  <span className="truncate" data-testid="composer-lead-banner">
                    发给当前会话组长{" "}
                    <span className="font-medium text-[var(--foreground)]">
                      {targetLeadRun.label || targetLeadRun.id}
                    </span>
                    {isChildView
                      ? `（正在检视 ${curRun.label || curRun.id}，对话仍默认归口本会话组长）`
                      : "（独立分支与热上下文 · 自动直答或按需拉队）"}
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

        <textarea
          ref={textareaRef}
          rows={1}
          value={promptText}
          onChange={(e) => setPromptText(e.target.value)}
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
                ? `向当前会话组长 ${targetLeadRun.label || targetLeadRun.id} 继续追问或追加任务…`
                : `在 ${curProj?.name || "当前工作区"} 开启新会话（组长自动判断直答或拉小队）…`
          }
          className="block max-h-[220px] min-h-[44px] w-full resize-none border-none bg-transparent px-0.5 py-1 text-[13.5px] leading-relaxed text-[var(--foreground)] outline-none placeholder:text-[var(--subtle-foreground)]"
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
            {isSessionLead || isIntervenePeer ? (
              <span className="truncate px-0.5 text-[11px] text-[var(--subtle-foreground)]">
                {isIntervenePeer
                  ? "定向插话子成员 · Enter 发送"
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
                    normalizedRunMode === "team" ? (
                      <Users className="h-3.5 w-3.5" />
                    ) : (
                      <User className="h-3.5 w-3.5" />
                    )
                  }
                  title="协作模式"
                />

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
            disabled={submitting || !hasText}
            title={
              isIntervenePeer
                ? "发送定向插话指令"
                : isSessionLead
                  ? "发送给当前会话组长"
                  : "启动新会话"
            }
            className={cn(
              "grid h-7 w-7 shrink-0 place-items-center rounded-full transition-all",
              hasText && !submitting
                ? "cursor-pointer bg-[var(--primary)] text-[var(--primary-foreground)] shadow-sm hover:opacity-90 active:scale-[0.94]"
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
