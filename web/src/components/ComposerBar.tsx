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
import { cn } from "../lib/utils";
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
  const composerMode = useEnsembleStore((s) => s.composerMode);
  const setComposerMode = useEnsembleStore((s) => s.setComposerMode);
  const selectRun = useEnsembleStore((s) => s.selectRun);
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

  const isSteer = Boolean(curRun && composerMode === "steer");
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
      { value: "team", label: "平级团队", sub: "共享任务池 + 点对点交叉核验" },
      { value: "solo", label: "单兵直跑", sub: "单会话快速闭环" },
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
      if (isSteer && curRun) {
        await api.steerRun(curRun.id, text);
        setPromptText("");
        pushToast(`已向 ${curRun.label || curRun.id} 发送纠偏指令`, "green");
        onRefresh();
      } else {
        if (!curProj) {
          pushToast("请先在左侧选择或注册一个工作区", "amber");
          return;
        }
        const created = await api.createRun({
          project_id: curProj.id,
          mode: runMode,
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
          runMode === "team"
            ? "已派发平级多智能体团队任务"
            : "已派发单兵任务",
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
              {isSteer ? (
                <>
                  <CornerDownRight className="h-3 w-3 shrink-0 text-[var(--blue)]" />
                  <span className="truncate">
                    继续向{" "}
                    <span className="font-medium text-[var(--foreground)]">
                      {curRun.label || curRun.id}
                    </span>{" "}
                    追加指令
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
                    新建独立任务
                  </span>
                </>
              )}
            </div>
            <button
              type="button"
              onClick={() => setComposerMode(isSteer ? "goal" : "steer")}
              className="shrink-0 cursor-pointer rounded-[var(--radius-sm)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--muted-foreground)] transition-colors hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
            >
              {isSteer ? "改为新建任务" : "切回追问当前会话"}
            </button>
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
            isSteer && curRun
              ? `向 ${curRun.label || curRun.id} 追加纠偏或补充要求…`
              : `在 ${curProj?.name || "当前工作区"} 输入任务目标、调研议题或工程问题…`
          }
          className="block max-h-[220px] min-h-[44px] w-full resize-none border-none bg-transparent px-0.5 py-1 text-[13.5px] leading-relaxed text-[var(--foreground)] outline-none placeholder:text-[var(--subtle-foreground)]"
        />

        <AnimatePresence initial={false}>
          {!isSteer && verifyOpen && (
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
            {isSteer ? (
              <span className="truncate px-0.5 text-[11px] text-[var(--subtle-foreground)]">
                复用热上下文与原分支 · Enter 发送
              </span>
            ) : (
              <>
                <NovaSelect
                  variant="ghost"
                  value={runMode}
                  options={modeOptions}
                  onChange={(v) => setRunMode(v as RunMode)}
                  icon={
                    runMode === "team" ? (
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
            title={isSteer ? "发送纠偏指令" : "启动自治任务"}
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
