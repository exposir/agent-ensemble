// [INPUT]: 依赖 react、motion/react、lucide-react、../types、../lib/turn-orchestration、../lib/utils 及 ./ui 基础组件
// [OUTPUT]: 导出 WorkspaceWelcomeHero、TurnOutputCard 与 WorkspaceCollaborationSections 子视图组件
// [POS]: web/src/components 的工作台内容卡片层，由 CenterWorkspace 组合装配
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useMemo, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import {
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Layers,
  ListTodo,
  Mail,
  MessageSquareMore,
  Radio,
  ShieldCheck,
  Sparkles,
  Terminal,
  Users,
} from "lucide-react";

import type { TurnOrchestrationSummary } from "../lib/turn-orchestration";

import {
  fmtDur,
  fmtTok,
  isTerminalStatus,
  relTime,
  runRootGoal,
  statusLabel,
  statusTone,
} from "../lib/utils";
import type { Post, Project, Run } from "../types";
import { CopyButton } from "./ui/CopyButton";
import { MarkdownView } from "./ui/MarkdownView";
import { Badge, Button, StatusDot } from "./ui/primitives";

const STARTER_PROMPTS = [
  "审计当前仓库并发与错误处理隐患，拆任务让队友并行取证并交叉核验，给出验证结论",
  "排查最近提交引入的性能或测试稳定性问题，隔离分支补齐回归单测并跑通验证",
  "调研当前核心模块的架构演进方案，对比两种设计并在隔离分支给出可运行原型",
];

export function WorkspaceWelcomeHero({
  curProj,
  onPickPrompt,
}: {
  curProj: Project | null;
  onPickPrompt: (prompt: string) => void;
}) {
  return (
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
            直连互怼，收到邮件自动从 <code>idle</code> 热唤醒，不经 Lead 转述。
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
              onClick={() => onPickPrompt(sample)}
              className="cursor-pointer rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface-elevated)] px-2.5 py-1.5 text-left text-[11.5px] text-[var(--muted-foreground)] transition-all hover:border-[var(--border-strong)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)] active:scale-[0.985]"
            >
              {sample}
            </button>
          ))}
        </div>
      </div>
    </motion.div>
  );
}

export function TurnOutputCard({
  output,
  error,
  durationMs,
  tokens,
  costUsd,
  orchestration,
  onSelectRun,
}: {
  output?: string;
  error?: string;
  durationMs?: number;
  tokens: number;
  costUsd?: number;
  orchestration?: TurnOrchestrationSummary;
  onSelectRun?: (id: string) => void;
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
      {orchestration && (
        <div
          data-testid="turn-orchestration-bar"
          className="mb-3 flex flex-wrap items-center gap-x-2 gap-y-1.5 rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface-elevated)] px-2.5 py-1.5 text-[11.5px] text-[var(--muted-foreground)]"
        >
          <span className="inline-flex min-w-0 items-center gap-1.5">
            {orchestration.workerCount > 0 ? (
              <Users className="h-3.5 w-3.5 shrink-0 text-[var(--purple)]" />
            ) : orchestration.hostExecCount > 0 ? (
              <Terminal className="h-3.5 w-3.5 shrink-0 text-[var(--amber)]" />
            ) : (
              <Layers className="h-3.5 w-3.5 shrink-0 text-[var(--blue)]" />
            )}
            <span className="min-w-0 break-words font-medium text-[var(--foreground)]">
              {orchestration.headline}
            </span>
          </span>
          {orchestration.peers.length > 0 && (
            <span className="flex flex-wrap items-center gap-1">
              {orchestration.peers.slice(0, 6).map((peer) => (
                <button
                  key={peer.id}
                  type="button"
                  data-testid={`turn-orchestration-peer-${peer.id}`}
                  onClick={() => onSelectRun?.(peer.id)}
                  className="inline-flex max-w-[140px] cursor-pointer items-center truncate rounded-full border border-[var(--border)] bg-[var(--surface)] px-2 py-0.5 font-mono text-[10.5px] text-[var(--muted-foreground)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
                  title={`跳转到 ${peer.label}`}
                >
                  {peer.label}
                </button>
              ))}
              {orchestration.peers.length > 6 && (
                <span
                  data-testid="turn-orchestration-peer-overflow"
                  className="rounded-full border border-[var(--border)] bg-[var(--surface)] px-1.5 py-0.5 font-mono text-[10.5px] text-[var(--subtle-foreground)]"
                >
                  +{orchestration.peers.length - 6}
                </span>
              )}
            </span>
          )}
        </div>
      )}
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

export function WorkspaceCollaborationSections({
  curRun,
  childRuns,
  debatePosts,
  decisionPosts,
  resolveActor,
  onSelectRun,
  onMailPeer,
}: {
  curRun: Run;
  childRuns: Run[];
  debatePosts: Post[];
  decisionPosts: Post[];
  resolveActor: (id?: string) => string;
  onSelectRun: (id: string) => void;
  onMailPeer: (peer: Run) => void;
}) {
  const [teammatesOpen, setTeammatesOpen] = useState(true);
  const [debateOpen, setDebateOpen] = useState(true);

  const renderPostBadge = (p: Post) => {
    const fromLabel = resolveActor(p.from_run);
    const toLabel =
      p.to_run === "*" ? "全队广播" : p.to_run ? resolveActor(p.to_run) : "";
    switch (p.kind) {
      case "broadcast": {
        const text = `${fromLabel} → 全队`;
        return (
          <Badge tone="blue" title={text} className="max-w-full">
            <Radio className="h-3 w-3 shrink-0" />
            <span className="truncate">{text}</span>
          </Badge>
        );
      }
      case "message": {
        const text = `直连 ${fromLabel}${toLabel ? ` → ${toLabel}` : ""}`;
        return (
          <Badge tone="blue" title={text} className="max-w-full">
            <Mail className="h-3 w-3 shrink-0" />
            <span className="truncate">{text}</span>
          </Badge>
        );
      }
      case "critique": {
        const text = `质询 ${fromLabel}${toLabel ? ` → ${toLabel}` : ""}`;
        return (
          <Badge tone="amber" title={text} className="max-w-full">
            <span className="truncate">{text}</span>
          </Badge>
        );
      }
      case "rebuttal": {
        const text = `回应 ${fromLabel}${toLabel ? ` → ${toLabel}` : ""}`;
        return (
          <Badge tone="purple" title={text} className="max-w-full">
            <span className="truncate">{text}</span>
          </Badge>
        );
      }
      case "finding":
      case "hypothesis": {
        const text = `实证发现 · ${fromLabel}`;
        return (
          <Badge tone="blue" title={text} className="max-w-full">
            <span className="truncate">{text}</span>
          </Badge>
        );
      }
      default: {
        const text = `黑板同步 · ${fromLabel}`;
        return (
          <Badge tone="neutral" title={text} className="max-w-full">
            <span className="truncate">{text}</span>
          </Badge>
        );
      }
    }
  };

  return (
    <>
      {childRuns.length > 0 && (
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
                    onClick={() => onSelectRun(c.id)}
                    className="group flex cursor-pointer items-center gap-2 px-3.5 py-2 hover:bg-[var(--surface-hover)]"
                  >
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation();
                        onSelectRun(c.id);
                      }}
                      className="flex min-w-0 flex-1 cursor-pointer items-center gap-2.5 overflow-hidden text-left text-[12px]"
                    >
                      <StatusDot status={c.status} />
                      <span className="max-w-[140px] shrink-0 truncate font-medium text-[var(--foreground)]">
                        {c.label || c.id}
                      </span>
                      {Array.isArray(c.turns) && c.turns.length > 1 && (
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
                          onMailPeer(c);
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

      {!curRun.parent_run_id && debatePosts.length > 0 && (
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
                  <div key={p.seq} className="group px-3.5 py-2.5">
                    <div className="mb-1.5 flex flex-wrap items-center gap-1.5 text-[11px] text-[var(--subtle-foreground)]">
                      {renderPostBadge(p)}
                      {p.tag && (
                        <Badge tone="neutral" mono title={`#${p.tag}`} className="max-w-[160px]">
                          <span className="truncate">#{p.tag}</span>
                        </Badge>
                      )}
                      {p.ref && (
                        <span className="min-w-0 break-all font-mono text-[10.5px]">{p.ref}</span>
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

      {!curRun.parent_run_id &&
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
              <span className="min-w-0 break-all font-mono text-[11px] text-[var(--subtle-foreground)]">
                by {resolveActor(dp.from_run)}
                {dp.ref ? ` · ${dp.ref}` : ""} · #{dp.seq}
              </span>
              <div className="ml-auto">
                <CopyButton text={dp.body} showLabel label="复制结论" />
              </div>
            </div>
            <MarkdownView content={dp.body} />
          </section>
        ))}
    </>
  );
}
