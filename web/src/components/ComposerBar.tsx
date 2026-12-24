import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import {
  ArrowUp,
  Bot,
  Cpu,
  FolderGit2,
  GitBranch,
  LoaderCircle,
  Sparkles,
  Users,
} from "lucide-react";

import { api } from "../lib/api";
import { cn } from "../lib/utils";
import { useEnsembleStore } from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import type { Project, Run, RunMode, SandboxMode } from "../types";
import { NovaSelect } from "./ui/NovaSelect";
import { Button, Input, MicroLabel } from "./ui/primitives";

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
  const projects = useEnsembleStore((s) => s.overview.projects);
  const composerMode = useEnsembleStore((s) => s.composerMode);
  const setComposerMode = useEnsembleStore((s) => s.setComposerMode);
  const selectRun = useEnsembleStore((s) => s.selectRun);
  const selectProject = useEnsembleStore((s) => s.selectProject);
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
    el.style.height = `${Math.min(220, Math.max(48, el.scrollHeight))}px`;
  }, [promptText]);

  const projectOptions = useMemo(
    () =>
      projects.map((p) => ({
        value: p.id,
        label: p.name,
        sub: p.path,
      })),
    [projects],
  );

  const modeOptions = useMemo(
    () => [
      { value: "team", label: "平级团队", sub: "共享任务池 + 点对点直连" },
      { value: "solo", label: "Solo 单兵", sub: "单会话独立完成" },
    ],
    [],
  );

  const agentOptions = useMemo(
    () => [
      { value: "", label: "Peer · claude", sub: "默认经 magpie" },
      { value: "claude", label: "Peer · claude" },
      { value: "codex", label: "Peer · codex" },
      { value: "pi", label: "Peer · pi" },
      { value: "opencode", label: "Peer · opencode" },
      { value: "qoder", label: "Peer · qoder" },
      { value: "dst", label: "Peer · dst" },
    ],
    [],
  );

  const modelOptions = useMemo(
    () => [
      { value: "group/deepseek1214", label: "DeepSeek 1214", sub: "默认高性价比" },
      { value: "claude-sonnet-4-6", label: "Claude Sonnet 4.6" },
      { value: "gpt-5.4", label: "GPT-5.4" },
      { value: "", label: "CLI 默认模型" },
    ],
    [],
  );

  const sandboxOptions = useMemo(
    () => [
      { value: "", label: "隔离分支", sub: "git worktree (默认)" },
      { value: "readonly", label: "只读调研", sub: "readonly 无写入" },
      { value: "orbstack", label: "容器沙盒", sub: "OrbStack 无网隔离" },
    ],
    [],
  );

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
    <div className="shrink-0 border-t border-[var(--border)] bg-[var(--background)] px-5 py-3">
      <form
        onSubmit={handleSubmit}
        className="mx-auto max-w-[820px] rounded-[var(--radius-xl)] border border-[var(--border-strong)] bg-[var(--surface-elevated)] p-2.5 shadow-[0_8px_30px_rgba(0,0,0,0.16)] transition-all focus-within:border-[var(--subtle-foreground)]"
      >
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
              ? `向当前会话 (${curRun.label || curRun.id}) 追加纠偏或补充要求（保留原隔离分支与热上下文）...`
              : "输入工程目标或待验证议题，按 Enter 发送、Shift+Enter 换行，⌘K 打开全局命令面板..."
          }
          className="max-h-[220px] min-h-[48px] w-full resize-none border-none bg-transparent px-1.5 py-1 text-[13px] leading-relaxed text-[var(--foreground)] outline-none placeholder:text-[var(--subtle-foreground)]"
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
              <div className="mt-1.5 flex items-center gap-2 border-t border-[var(--border)] pt-2">
                <MicroLabel className="pl-1">Verify Gate</MicroLabel>
                <Input
                  value={verifyCmd}
                  onChange={(e) => setVerifyCmd(e.target.value)}
                  placeholder="可选验证门禁命令，例如: go test ./... 或 npm test"
                  className="flex-1 font-mono text-[11.5px]"
                />
              </div>
            </motion.div>
          )}
        </AnimatePresence>

        <div className="mt-2 flex flex-wrap items-center justify-between gap-2 pt-0.5">
          <div className="flex flex-wrap items-center gap-1.5">
            {curRun && (
              <div className="flex items-center rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] p-0.5">
                <button
                  type="button"
                  onClick={() => setComposerMode("steer")}
                  className={cn(
                    "h-6 cursor-pointer rounded-[var(--radius-sm)] px-2 text-[11px] font-medium transition-colors",
                    isSteer
                      ? "bg-[var(--surface-active)] text-[var(--foreground)]"
                      : "text-[var(--subtle-foreground)] hover:text-[var(--foreground)]",
                  )}
                >
                  Steer 当前会话
                </button>
                <button
                  type="button"
                  onClick={() => setComposerMode("goal")}
                  className={cn(
                    "h-6 cursor-pointer rounded-[var(--radius-sm)] px-2 text-[11px] font-medium transition-colors",
                    !isSteer
                      ? "bg-[var(--surface-active)] text-[var(--foreground)]"
                      : "text-[var(--subtle-foreground)] hover:text-[var(--foreground)]",
                  )}
                >
                  新建 Goal
                </button>
              </div>
            )}

            {!isSteer && (
              <>
                <NovaSelect
                  value={curProj?.id || ""}
                  options={projectOptions}
                  onChange={(id) => selectProject(id)}
                  icon={<FolderGit2 className="h-3 w-3" />}
                  title="目标工作区"
                />
                <NovaSelect
                  value={runMode}
                  options={modeOptions}
                  onChange={(v) => setRunMode(v as RunMode)}
                  icon={<Users className="h-3 w-3" />}
                  title="协作模式"
                />
                <NovaSelect
                  value={agentCli}
                  options={agentOptions}
                  onChange={(v) => setAgentCli(v)}
                  icon={<Bot className="h-3 w-3" />}
                  title="Peer 底层 Agent"
                />
                <NovaSelect
                  value={model}
                  options={modelOptions}
                  onChange={(v) => setModel(v)}
                  icon={<Cpu className="h-3 w-3" />}
                  title="推理模型"
                />
                <NovaSelect
                  value={sandboxMode}
                  options={sandboxOptions}
                  onChange={(v) => setSandboxMode(v as SandboxMode)}
                  icon={<GitBranch className="h-3 w-3" />}
                  title="沙盒隔离级别"
                />

                <Button
                  variant={verifyOpen ? "secondary" : "ghost"}
                  size="xs"
                  onClick={() => setVerifyOpen(!verifyOpen)}
                >
                  <Sparkles className="h-3 w-3" />
                  Verify
                </Button>
              </>
            )}
          </div>

          <button
            type="submit"
            disabled={submitting || !promptText.trim()}
            title={isSteer ? "发送纠偏指令" : "启动自治任务"}
            className="grid h-7 w-7 shrink-0 cursor-pointer place-items-center rounded-full bg-[var(--primary)] text-[var(--primary-foreground)] transition-all hover:opacity-90 active:scale-[0.94] disabled:cursor-not-allowed disabled:opacity-35"
          >
            {submitting ? (
              <LoaderCircle className="h-3.5 w-3.5 animate-spin" />
            ) : (
              <ArrowUp className="h-4 w-4" />
            )}
          </button>
        </div>
      </form>
    </div>
  );
}
