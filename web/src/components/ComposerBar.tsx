import React, { useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import { ArrowUp, LoaderCircle, Sparkles } from "lucide-react";

import { api } from "../lib/api";
import { cn } from "../lib/utils";
import { useEnsembleStore } from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import type { Project, Run, RunMode, SandboxMode } from "../types";
import {
  Button,
  Input,
  MicroLabel,
  Select,
  Textarea,
} from "./ui/primitives";

export function ComposerBar({
  curRun,
  curProj,
  onRefresh,
}: {
  curRun: Run | null;
  curProj: Project | null;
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

  const isSteer = Boolean(curRun && composerMode === "steer");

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
            ? "已派发多智能体 Team 讨论决策任务"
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
        className="mx-auto max-w-[820px] rounded-[var(--radius-xl)] border border-[var(--border-strong)] bg-[var(--surface-elevated)] p-2.5 transition-colors focus-within:border-[var(--subtle-foreground)]"
      >
        <Textarea
          rows={2}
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
              : "输入议题或工程目标，智能体团队将自动在隔离分支展开多轮辩论、验证并形成决策 (Enter 发送，Shift+Enter 换行)..."
          }
          className="max-h-40 min-h-[52px] w-full resize-none border-none bg-transparent px-1.5 py-1 text-[13px] focus:border-none focus-visible:outline-none"
        />

        <AnimatePresence initial={false}>
          {!isSteer && verifyOpen && (
            <motion.div
              initial={{ height: 0, opacity: 0 }}
              animate={{ height: "auto", opacity: 1 }}
              exit={{ height: 0, opacity: 0 }}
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
                <Select
                  value={curProj?.id || ""}
                  onChange={(e) => selectProject(e.target.value)}
                  title="目标工作区"
                >
                  {projects.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </Select>

                <Select
                  value={runMode}
                  onChange={(e) => setRunMode(e.target.value as RunMode)}
                  title="协作模式"
                >
                  <option value="team">Team 讨论决策</option>
                  <option value="solo">Solo 单兵执行</option>
                </Select>

                <Select
                  value={agentCli}
                  onChange={(e) => setAgentCli(e.target.value)}
                  title="Peer 底层 Agent"
                >
                  <option value="">Peer · claude (默认)</option>
                  <option value="claude">Peer · claude</option>
                  <option value="codex">Peer · codex</option>
                  <option value="pi">Peer · pi</option>
                  <option value="opencode">Peer · opencode</option>
                  <option value="qoder">Peer · qoder</option>
                  <option value="dst">Peer · dst</option>
                </Select>

                <Select
                  value={model}
                  onChange={(e) => setModel(e.target.value)}
                  title="推理模型"
                >
                  <option value="group/deepseek1214">
                    DeepSeek 1214 (默认)
                  </option>
                  <option value="claude-sonnet-4-6">Claude Sonnet 4.6</option>
                  <option value="gpt-5.4">GPT-5.4</option>
                  <option value="">CLI 默认模型</option>
                </Select>

                <Select
                  value={sandboxMode}
                  onChange={(e) =>
                    setSandboxMode(e.target.value as SandboxMode)
                  }
                  title="沙盒隔离级别"
                >
                  <option value="">隔离分支 (worktree)</option>
                  <option value="readonly">只读讨论 (readonly)</option>
                  <option value="orbstack">容器沙盒 (orbstack)</option>
                </Select>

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
            className="grid h-7 w-7 shrink-0 cursor-pointer place-items-center rounded-full bg-[var(--primary)] text-[var(--primary-foreground)] transition-opacity hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-35"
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
