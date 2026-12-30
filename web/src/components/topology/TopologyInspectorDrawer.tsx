// [INPUT]: 依赖 react、lucide-react、../../lib/run-display、../../lib/topology-layout、../../lib/utils、../../store/use-ensemble-store、../ApprovalCard、../ui 基础组件与 ./TopologyRunMetaCard
// [OUTPUT]: 导出 TopologyInspectorDrawer 侧滑详情与快捷指令抽屉组件（集成运行态元数据面板、活跃流日志尾、持久化拖拽/一键加宽与 Swarm Gateway 角色标签）
// [POS]: web/src/components/topology 的右侧检视面板，展示节点/边协议详情、结构化运行态元数据、实时流日志、任务依赖、审批审计与信箱报文
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { type FormEvent, type PointerEvent as ReactPointerEvent, useEffect, useRef, useState } from "react";
import {
  ArrowUpRight,
  ChevronDown,
  ChevronUp,
  ListTodo,
  Mail,
  Maximize2,
  Minimize2,
  Send,
  ShieldCheck,
  X,
  Zap,
} from "lucide-react";

import { runDisplayTitle } from "../../lib/run-display";
import {
  type TopologyEdge,
  type TopologyNode,
} from "../../lib/topology-layout";
import {
  isActivelyRunningStatus,
  isSwarmGatewayRun,
  statusTone,
} from "../../lib/utils";
import { useEnsembleStore } from "../../store/use-ensemble-store";
import type { Post } from "../../types";
import { ApprovalAuditList } from "../ApprovalCard";
import { MarkdownView } from "../ui/MarkdownView";
import { Badge, Button, Input } from "../ui/primitives";
import {
  TopologyLiveActivity,
  TopologyRunMetaCard,
} from "./TopologyRunMetaCard";

const EMPTY_HEADLINES: Record<string, string> = {};

export function TopologyInspectorDrawer({
  inspectedNode,
  inspectedEdge,
  posts,
  runLabelMap,
  nowMs,
  liveHeadlines = EMPTY_HEADLINES,
  quickMessage,
  sendingQuick,
  onChangeQuickMessage,
  onQuickSend,
  onOpenInWorkspace,
  onClose,
  onRefresh,
}: {
  inspectedNode: TopologyNode | null;
  inspectedEdge: TopologyEdge | null;
  posts: Post[];
  runLabelMap: Map<string, string>;
  nowMs?: number;
  liveHeadlines?: Record<string, string>;
  quickMessage: string;
  sendingQuick: boolean;
  onChangeQuickMessage: (val: string) => void;
  onQuickSend: (e: FormEvent) => void;
  onOpenInWorkspace: (runId: string) => void;
  onClose: () => void;
  onRefresh: () => void;
}) {
  const expanded = useEnsembleStore((s) => s.topologyPrefs.drawerExpanded);
  const customWidth = useEnsembleStore((s) => s.topologyPrefs.drawerWidth);
  const setTopologyPrefs = useEnsembleStore((s) => s.setTopologyPrefs);
  const [promptExpanded, setPromptExpanded] = useState(false);
  const [outputExpanded, setOutputExpanded] = useState(false);
  const [expandedPostSeqs, setExpandedPostSeqs] = useState<Record<number, boolean>>({});
  const dragCleanupRef = useRef<(() => void) | null>(null);

  const inspectKey = inspectedEdge
    ? `edge:${inspectedEdge.id}`
    : inspectedNode
      ? `node:${inspectedNode.kind}:${inspectedNode.id}:${inspectedNode.turn?.seq ?? ""}`
      : "";

  useEffect(() => {
    setPromptExpanded(false);
    setOutputExpanded(false);
    setExpandedPostSeqs({});
  }, [inspectKey]);

  useEffect(() => {
    return () => {
      dragCleanupRef.current?.();
    };
  }, []);

  if (!inspectedNode && !inspectedEdge) return null;

  const handleResizeStart = (e: ReactPointerEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.stopPropagation();
    dragCleanupRef.current?.();
    const startX = e.clientX;
    const asideEl = e.currentTarget.parentElement;
    const startWidth = asideEl ? asideEl.getBoundingClientRect().width : 480;
    const maxWidth = Math.max(480, Math.min(860, Math.floor(window.innerWidth * 0.72)));

    const onMove = (ev: PointerEvent) => {
      const next = Math.round(
        Math.min(maxWidth, Math.max(360, startWidth + (startX - ev.clientX))),
      );
      setTopologyPrefs({ drawerExpanded: false, drawerWidth: next });
    };
    const cleanup = () => {
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", cleanup);
      window.removeEventListener("pointercancel", cleanup);
      dragCleanupRef.current = null;
    };
    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", cleanup);
    window.addEventListener("pointercancel", cleanup);
    dragCleanupRef.current = cleanup;
  };

  const drawerWidthStyle = customWidth
    ? { width: `${customWidth}px` }
    : expanded
      ? { width: "min(760px, 64vw)" }
      : { width: "clamp(440px, 38vw, 540px)" };

  return (
    <aside
      data-topo-interactive
      data-topo-drawer-scroll
      data-testid="topology-inspector-drawer"
      data-drawer-expanded={expanded ? "true" : "false"}
      style={drawerWidthStyle}
      onPointerDown={(e) => e.stopPropagation()}
      className="absolute top-14 right-3.5 bottom-14 z-30 flex max-w-[calc(100%-28px)] flex-col overflow-hidden rounded-xl border border-[var(--border-strong)] bg-[var(--surface-elevated)]/96 shadow-[0_16px_48px_rgba(0,0,0,0.48)] backdrop-blur-xl"
    >
      <div
        role="separator"
        aria-orientation="vertical"
        aria-label="拖拽调整详情抽屉宽度"
        data-testid="topology-drawer-resize"
        onPointerDown={handleResizeStart}
        className="absolute top-0 bottom-0 left-0 z-10 w-1.5 cursor-col-resize transition-colors hover:bg-[var(--blue)]/40"
      />
      <div className="flex items-center justify-between gap-2 border-b border-[var(--border)] px-3.5 py-2.5">
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1.5">
            <Badge
              tone={
                inspectedEdge
                  ? "purple"
                  : inspectedNode?.kind === "convergence"
                    ? "amber"
                    : inspectedNode?.kind === "task"
                      ? "blue"
                      : inspectedNode?.kind === "turn"
                        ? "purple"
                        : statusTone(inspectedNode!.run!.status)
              }
              mono
            >
              {inspectedEdge
                ? "EDGE PROTOCOL"
                : inspectedNode?.kind === "convergence"
                  ? "QUIESCENCE & GUARD"
                  : inspectedNode?.kind === "task"
                    ? "TASK DAG NODE"
                    : inspectedNode?.kind === "turn"
                      ? `TURN #${inspectedNode.turn?.seq || 1}`
                      : inspectedNode?.kind === "lead"
                        ? isSwarmGatewayRun(inspectedNode.run)
                          ? "SWARM GATEWAY"
                          : "TEAM LEAD"
                        : "TEAMMATE"}
            </Badge>
            <span className="truncate font-mono text-[10.5px] text-[var(--subtle-foreground)]">
              {inspectedEdge
                ? inspectedEdge.label
                : inspectedNode?.task?.id || inspectedNode?.run?.id}
            </span>
          </div>
          <div className="mt-0.5 truncate text-[13px] font-semibold">
            {inspectedEdge
              ? `${runLabelMap.get(inspectedEdge.fromId) || inspectedEdge.fromId} ⇄ ${runLabelMap.get(inspectedEdge.toId) || inspectedEdge.toId}`
              : inspectedNode?.kind === "task"
                ? inspectedNode.task?.title
                : inspectedNode?.kind === "convergence"
                  ? `${inspectedNode.projectName} · 静默收敛与门禁审计`
                  : runDisplayTitle(inspectedNode?.run)}
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          {inspectedNode?.run && (
            <Button
              variant="secondary"
              size="xs"
              onClick={() => onOpenInWorkspace(inspectedNode.run!.id)}
            >
              工作台对话
              <ArrowUpRight className="h-3 w-3" />
            </Button>
          )}
          <button
            type="button"
            aria-label={expanded ? "还原抽屉宽度" : "加宽抽屉"}
            title={expanded ? "还原抽屉宽度" : "加宽抽屉"}
            data-testid="topology-drawer-expand"
            onClick={() => {
              setTopologyPrefs({ drawerWidth: null, drawerExpanded: !expanded });
            }}
            className="cursor-pointer rounded p-1 text-[var(--subtle-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
          >
            {expanded ? (
              <Minimize2 className="h-3.5 w-3.5" />
            ) : (
              <Maximize2 className="h-3.5 w-3.5" />
            )}
          </button>
          <button
            type="button"
            aria-label="关闭节点详情"
            onClick={onClose}
            className="cursor-pointer rounded p-1 text-[var(--subtle-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
      </div>

      <div
        data-topo-drawer-scroll
        className="min-h-0 flex-1 space-y-3 overflow-x-hidden overflow-y-auto px-3.5 py-3"
      >
        {inspectedNode?.run &&
          (inspectedNode.kind === "lead" ||
            inspectedNode.kind === "peer" ||
            inspectedNode.kind === "turn") && (
            <TopologyRunMetaCard
              node={inspectedNode}
              nowMs={nowMs ?? Date.now()}
            />
          )}

        {inspectedEdge && (
          <div className="space-y-2">
            <div className="text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
              双向质询与唤醒报文记录
            </div>
            {(() => {
              const pair = inspectedEdge.pairRunIds;
              const edgePosts = posts.filter((p) => {
                if (pair) {
                  return (
                    (p.from_run === pair[0] && p.to_run === pair[1]) ||
                    (p.from_run === pair[1] && p.to_run === pair[0])
                  );
                }
                return p.root_run_id === inspectedEdge.clusterId;
              });
              return edgePosts.length === 0 ? (
                <p className="text-[11.5px] text-[var(--subtle-foreground)]">
                  调度边（{inspectedEdge.kind}）
                </p>
              ) : (
                edgePosts.map((p) => (
                  <div
                    key={p.seq}
                    className="rounded-md border border-[var(--border)] bg-[var(--surface)] p-2.5 text-[11px]"
                  >
                    <div className="mb-1 flex flex-wrap items-center gap-1 font-mono text-[9.5px] text-[var(--subtle-foreground)]">
                      <span>#{p.seq}</span>
                      <Badge
                        tone={
                          p.no_wake
                            ? "neutral"
                            : p.kind === "critique"
                              ? "amber"
                              : "purple"
                        }
                        mono
                      >
                        {p.kind}
                        {p.no_wake ? " · 静默" : " · ⚡唤醒"}
                      </Badge>
                      <span className="min-w-0 break-all text-[var(--foreground)]">
                        {runLabelMap.get(p.from_run) || p.from_run} →{" "}
                        {runLabelMap.get(p.to_run || "") || p.to_run}
                      </span>
                    </div>
                    <div className="whitespace-pre-wrap break-words text-[var(--muted-foreground)]">
                      {p.body}
                    </div>
                  </div>
                ))
              );
            })()}
          </div>
        )}

        {inspectedNode?.kind === "turn" && inspectedNode.turn && (() => {
          const turn = inspectedNode.turn;
          const hasOutput = Boolean(turn.output && turn.output.trim());
          const hasError = Boolean(turn.error && turn.error.trim());
          const isTurnRunning =
            !hasOutput &&
            !hasError &&
            Boolean(
              inspectedNode.run &&
                (isActivelyRunningStatus(inspectedNode.run.status) ||
                  inspectedNode.run.status === "pending") &&
                (inspectedNode.run.turns?.length || 0) === turn.seq,
            );
          // Only fold long prompts when an output already exists below; otherwise let the prompt fill the drawer naturally.
          const shouldFoldPrompt =
            hasOutput && turn.prompt.length > 600 && !promptExpanded;
          const visiblePrompt = shouldFoldPrompt
            ? `${turn.prompt.slice(0, 600)}…`
            : turn.prompt;

          return (
            <div className="space-y-3">
              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                    <Zap className="h-3 w-3 text-[var(--purple)]" />
                    唤醒触发原因与输入 ({turn.created_by || "human"})
                  </div>
                  {hasOutput && turn.prompt.length > 600 && (
                    <button
                      type="button"
                      data-testid="topology-turn-prompt-toggle"
                      onClick={() => setPromptExpanded((v) => !v)}
                      className="inline-flex cursor-pointer items-center gap-0.5 text-[10.5px] font-medium text-[var(--blue)] hover:underline"
                    >
                      {promptExpanded ? (
                        <>
                          收起输入
                          <ChevronUp className="h-3 w-3" />
                        </>
                      ) : (
                        <>
                          展开完整输入 ({turn.prompt.length} 字)
                          <ChevronDown className="h-3 w-3" />
                        </>
                      )}
                    </button>
                  )}
                </div>
                <div
                  data-testid="topology-turn-prompt"
                  className="whitespace-pre-wrap break-words rounded-md border border-[var(--border)] bg-[var(--code-bg)] p-3 font-mono text-[11px] leading-relaxed text-[var(--muted-foreground)]"
                >
                  {visiblePrompt}
                </div>
              </div>

              {hasError && (
                <div className="space-y-1.5">
                  <div className="text-[10.5px] font-semibold uppercase tracking-wider text-[var(--red)]">
                    本轮错误
                  </div>
                  <div
                    data-testid="topology-turn-error"
                    className="whitespace-pre-wrap break-words rounded-md border border-[var(--red)]/35 bg-[var(--red-bg)] p-3 font-mono text-[11px] leading-relaxed text-[var(--red)]"
                  >
                    {turn.error}
                  </div>
                </div>
              )}

              {hasOutput ? (
                <div className="space-y-1.5">
                  <div className="text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                    本轮产出
                  </div>
                  <div
                    data-testid="topology-turn-output"
                    className="rounded-md border border-[var(--border)] bg-[var(--surface)] p-3"
                  >
                    <MarkdownView content={turn.output!} />
                  </div>
                </div>
              ) : isTurnRunning && inspectedNode.run ? (
                <TopologyLiveActivity
                  run={inspectedNode.run}
                  headline={liveHeadlines[inspectedNode.run.id]}
                  testId="topology-turn-running"
                />
              ) : null}
            </div>
          );
        })()}

        {inspectedNode &&
          inspectedNode.kind !== "turn" &&
          (inspectedNode.kind === "convergence"
            ? inspectedNode.clusterTasks
            : inspectedNode.claimedTasks
          ).length > 0 && (
            <div className="space-y-1.5">
              <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                <ListTodo className="h-3 w-3 text-[var(--blue)]" />
                {inspectedNode.kind === "convergence"
                  ? `共享任务依赖图 (${inspectedNode.rollup.tasksDone}/${inspectedNode.rollup.tasksTotal})`
                  : inspectedNode.kind === "task"
                    ? "任务节点契约与执行结果"
                    : "认领与指派任务"}
              </div>
              {(inspectedNode.kind === "convergence"
                ? inspectedNode.clusterTasks
                : inspectedNode.claimedTasks
              ).map((t) => (
                <div
                  key={t.id}
                  className="rounded-md border border-[var(--border)] bg-[var(--surface)] px-2.5 py-2 text-[11px]"
                >
                  <div className="flex items-start justify-between gap-2">
                    <span className="min-w-0 flex-1 break-words font-medium leading-snug text-[var(--foreground)]">
                      {t.title}
                    </span>
                    <Badge
                      tone={
                        t.status === "done"
                          ? "green"
                          : t.status === "in_progress"
                            ? "blue"
                            : t.status === "failed"
                              ? "red"
                              : "neutral"
                      }
                      mono
                    >
                      {t.status}
                    </Badge>
                  </div>
                  <div className="mt-1.5 flex flex-wrap items-center gap-1.5 font-mono text-[10px] text-[var(--subtle-foreground)]">
                    <span>{t.id}</span>
                    {t.owner_run_id && (
                      <span
                        title={`@${runLabelMap.get(t.owner_run_id) || t.owner_run_id}`}
                        className="max-w-[160px] truncate"
                      >
                        · @{runLabelMap.get(t.owner_run_id) || t.owner_run_id}
                      </span>
                    )}
                    {t.assignee && (
                      <span
                        title={`指派:${t.assignee}`}
                        className="max-w-[160px] truncate"
                      >
                        · 指派:{t.assignee}
                      </span>
                    )}
                  </div>
                  {t.blocked_by && t.blocked_by.length > 0 && (
                    <div
                      data-testid="drawer-task-deps"
                      className="mt-1 flex flex-wrap items-center gap-1 font-mono text-[10px]"
                    >
                      <span className="text-[var(--amber)]">依赖</span>
                      {t.blocked_by.map((dep) => (
                        <Badge
                          key={dep}
                          tone="amber"
                          mono
                          title={`依赖 ${dep}`}
                          className="h-[18px] max-w-full px-1.5 text-[9.5px]"
                        >
                          <span className="truncate">{dep}</span>
                        </Badge>
                      ))}
                    </div>
                  )}
                  {t.result && (
                    <div className="mt-1.5 whitespace-pre-wrap break-words rounded bg-[var(--code-bg)] px-2 py-1.5 font-mono text-[10px] text-[var(--muted-foreground)]">
                      {t.result}
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}

        {inspectedNode?.approvals && inspectedNode.approvals.length > 0 && (
          <div className="space-y-1.5">
            <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
              <ShieldCheck className="h-3 w-3 text-[var(--green)]" />
              安全门禁与 Auto 审批审计 ({inspectedNode.approvals.length})
            </div>
            <ApprovalAuditList
              approvals={inspectedNode.approvals}
              onDecided={onRefresh}
              mode="compact"
              maxInitial={5}
              compactCard
            />
          </div>
        )}

        {inspectedNode &&
          inspectedNode.kind !== "turn" &&
          inspectedNode.kind !== "task" &&
          (() => {
            const relatedPosts =
              inspectedNode.kind === "convergence"
                ? inspectedNode.clusterPosts
                : inspectedNode.clusterPosts.filter(
                    (p) =>
                      p.from_run === inspectedNode.id ||
                      p.to_run === inspectedNode.id ||
                      p.to_run === "*",
                  );
            if (relatedPosts.length === 0) return null;
            return (
              <div className="space-y-1.5">
                <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                  <Mail className="h-3 w-3 text-[var(--purple)]" />
                  点对点通信与决策流 ({relatedPosts.length})
                </div>
                <div className="space-y-1.5">
                  {relatedPosts
                    .slice()
                    .sort((a, b) => a.seq - b.seq)
                    .slice(-8)
                    .map((p) => (
                    <div
                      key={p.seq}
                      className="rounded-md border border-[var(--border)] bg-[var(--surface)] px-2.5 py-2 text-[11px]"
                    >
                      <div className="mb-1 flex flex-wrap items-center gap-1 font-mono text-[9.5px] text-[var(--subtle-foreground)]">
                        <span>#{p.seq}</span>
                        <Badge
                          tone={
                            p.kind === "decision"
                              ? "green"
                              : p.no_wake
                                ? "neutral"
                                : p.kind === "critique"
                                  ? "amber"
                                  : "purple"
                          }
                          mono
                        >
                          {p.kind || "msg"}
                          {p.no_wake ? "·静默" : ""}
                        </Badge>
                        <span className="min-w-0 break-all text-[var(--foreground)]">
                          {runLabelMap.get(p.from_run) || p.from_run}
                        </span>
                        {p.to_run && (
                          <>
                            <span>→</span>
                            <span className="min-w-0 break-all text-[var(--foreground)]">
                              {p.to_run === "*"
                                ? "ALL"
                                : runLabelMap.get(p.to_run) || p.to_run}
                            </span>
                          </>
                        )}
                      </div>
                      {(() => {
                        const isLong = p.body.length > 280;
                        const isPostOpen = Boolean(expandedPostSeqs[p.seq]);
                        return (
                          <>
                            <div className="whitespace-pre-wrap break-words text-[var(--muted-foreground)]">
                              {isLong && !isPostOpen
                                ? `${p.body.slice(0, 280)}…`
                                : p.body}
                            </div>
                            {isLong && (
                              <button
                                type="button"
                                onClick={() =>
                                  setExpandedPostSeqs((prev) => ({
                                    ...prev,
                                    [p.seq]: !prev[p.seq],
                                  }))
                                }
                                className="mt-1 inline-flex cursor-pointer items-center gap-0.5 text-[10px] font-medium text-[var(--blue)] hover:underline"
                              >
                                {isPostOpen ? "收起" : `展开全文 (${p.body.length} 字)`}
                              </button>
                            )}
                          </>
                        );
                      })()}
                    </div>
                  ))}
                </div>
              </div>
            );
          })()}

        {inspectedNode &&
          (inspectedNode.kind === "lead" || inspectedNode.kind === "peer") &&
          inspectedNode.run &&
          !inspectedNode.run.output?.trim() &&
          isActivelyRunningStatus(inspectedNode.run.status) && (
            <TopologyLiveActivity
              run={inspectedNode.run}
              headline={liveHeadlines[inspectedNode.run.id]}
            />
          )}

        {inspectedNode &&
          (inspectedNode.kind === "lead" || inspectedNode.kind === "peer") &&
          inspectedNode.run?.output && (() => {
            const fullOutput = inspectedNode.run!.output!;
            const isLongOutput = fullOutput.length > 4000;
            const visibleOutput =
              isLongOutput && !outputExpanded
                ? `${fullOutput.slice(0, 4000)}\n\n…`
                : fullOutput;
            return (
              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <div className="text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                    最新输出摘要
                  </div>
                  {isLongOutput && (
                    <button
                      type="button"
                      data-testid="topology-node-output-toggle"
                      onClick={() => setOutputExpanded((v) => !v)}
                      className="inline-flex cursor-pointer items-center gap-0.5 text-[10.5px] font-medium text-[var(--blue)] hover:underline"
                    >
                      {outputExpanded
                        ? "收起长文"
                        : `展开全部 (${fullOutput.length} 字)`}
                    </button>
                  )}
                </div>
                <div
                  data-testid="topology-node-output"
                  className="rounded-md border border-[var(--border)] bg-[var(--surface)] p-3"
                >
                  <MarkdownView content={visibleOutput} />
                </div>
              </div>
            );
          })()}
      </div>

      {inspectedNode?.run && (
        <form
          onSubmit={onQuickSend}
          className="flex items-center gap-1.5 border-t border-[var(--border)] bg-[var(--surface)] p-2.5"
        >
          <Input
            value={quickMessage}
            onChange={(e) => onChangeQuickMessage(e.target.value)}
            placeholder={
              inspectedNode.kind === "convergence" ||
              inspectedNode.kind === "task"
                ? "向全队广播指令或事实..."
                : `直接向 ${runDisplayTitle(inspectedNode.run)} 发信或纠偏...`
            }
            className="flex-1 text-[11.5px]"
          />
          <Button
            type="submit"
            variant="primary"
            size="xs"
            disabled={sendingQuick || !quickMessage.trim()}
          >
            <Send className="h-3 w-3" />
            发送
          </Button>
        </form>
      )}
    </aside>
  );
}
