// [INPUT]: 依赖 react、lucide-react、../../lib/topology-layout、../../lib/utils、../ApprovalCard 与 ../ui 基础组件
// [OUTPUT]: 导出 TopologyInspectorDrawer 侧滑详情与快捷指令抽屉组件（含 Swarm Gateway / Team Lead 角色与沙盒标签）
// [POS]: web/src/components/topology 的右侧检视面板，展示节点/边协议详情、任务依赖、审批审计与信箱报文，纵向详情区收口横向溢流
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type { FormEvent } from "react";
import {
  ArrowUpRight,
  ListTodo,
  Mail,
  Send,
  ShieldCheck,
  X,
  Zap,
} from "lucide-react";

import {
  type TopologyEdge,
  type TopologyNode,
  topologySandboxLabel,
} from "../../lib/topology-layout";
import { isSwarmGatewayRun, runRootGoal, statusTone } from "../../lib/utils";
import type { Post } from "../../types";
import { ApprovalCard } from "../ApprovalCard";
import { MarkdownView } from "../ui/MarkdownView";
import { Badge, Button, Input } from "../ui/primitives";

export function TopologyInspectorDrawer({
  inspectedNode,
  inspectedEdge,
  posts,
  runLabelMap,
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
  quickMessage: string;
  sendingQuick: boolean;
  onChangeQuickMessage: (val: string) => void;
  onQuickSend: (e: FormEvent) => void;
  onOpenInWorkspace: (runId: string) => void;
  onClose: () => void;
  onRefresh: () => void;
}) {
  if (!inspectedNode && !inspectedEdge) return null;

  return (
    <aside
      data-topo-interactive
      data-topo-drawer-scroll
      data-testid="topology-inspector-drawer"
      onPointerDown={(e) => e.stopPropagation()}
      className="absolute top-14 right-3.5 bottom-14 z-30 flex w-[368px] flex-col overflow-hidden rounded-xl border border-[var(--border-strong)] bg-[var(--surface-elevated)]/96 shadow-[0_16px_48px_rgba(0,0,0,0.48)] backdrop-blur-xl"
    >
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
                  : inspectedNode?.run?.label ||
                    runRootGoal(inspectedNode?.run).split("\n")[0]}
          </div>
          {inspectedNode?.run &&
            (inspectedNode.kind === "lead" ||
              inspectedNode.kind === "peer" ||
              inspectedNode.kind === "turn") && (
              <div className="mt-1 flex flex-wrap items-center gap-1.5 font-mono text-[9.5px] text-[var(--subtle-foreground)]">
                <span data-testid="topology-inspector-sandbox">
                  sandbox: {topologySandboxLabel(inspectedNode.run)}
                </span>
              </div>
            )}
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
                      <span className="text-[var(--foreground)]">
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

        {inspectedNode?.kind === "turn" && inspectedNode.turn && (
          <div className="space-y-2.5">
            <div className="space-y-1">
              <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                <Zap className="h-3 w-3 text-[var(--purple)]" />
                唤醒触发原因与输入 ({inspectedNode.turn.created_by || "human"})
              </div>
              <div className="max-h-40 overflow-x-hidden overflow-y-auto whitespace-pre-wrap break-words rounded-md border border-[var(--border)] bg-[var(--code-bg)] p-2.5 font-mono text-[10.5px] text-[var(--muted-foreground)]">
                {inspectedNode.turn.prompt}
              </div>
            </div>
            {inspectedNode.turn.output && (
              <div className="space-y-1">
                <div className="text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                  本轮产出
                </div>
                <div className="max-h-64 overflow-x-hidden overflow-y-auto rounded-md border border-[var(--border)] bg-[var(--surface)] p-2.5">
                  <MarkdownView content={inspectedNode.turn.output} />
                </div>
              </div>
            )}
          </div>
        )}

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
                  <div className="flex items-center justify-between gap-1.5">
                    <span className="font-medium text-[var(--foreground)]">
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
                  <div className="mt-1 flex flex-wrap gap-1.5 font-mono text-[10px] text-[var(--subtle-foreground)]">
                    <span>{t.id}</span>
                    {t.owner_run_id && (
                      <span>
                        · @{runLabelMap.get(t.owner_run_id) || t.owner_run_id}
                      </span>
                    )}
                    {t.assignee && <span>· 指派:{t.assignee}</span>}
                    {t.blocked_by && t.blocked_by.length > 0 && (
                      <span className="text-[var(--amber)]">
                        · 依赖 {t.blocked_by.join(", ")}
                      </span>
                    )}
                  </div>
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
            {inspectedNode.approvals.map((apr) => (
              <ApprovalCard
                key={apr.id}
                approval={apr}
                compact
                onDecided={onRefresh}
              />
            ))}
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
                        <span className="text-[var(--foreground)]">
                          {runLabelMap.get(p.from_run) || p.from_run}
                        </span>
                        {p.to_run && (
                          <>
                            <span>→</span>
                            <span className="text-[var(--foreground)]">
                              {p.to_run === "*"
                                ? "ALL"
                                : runLabelMap.get(p.to_run) || p.to_run}
                            </span>
                          </>
                        )}
                      </div>
                      <div className="line-clamp-4 whitespace-pre-wrap break-words text-[var(--muted-foreground)]">
                        {p.body}
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            );
          })()}

        {inspectedNode &&
          (inspectedNode.kind === "lead" || inspectedNode.kind === "peer") &&
          inspectedNode.run?.output && (
            <div className="space-y-1.5">
              <div className="text-[10.5px] font-semibold uppercase tracking-wider text-[var(--subtle-foreground)]">
                最新输出摘要
              </div>
              <div className="max-h-56 overflow-x-hidden overflow-y-auto rounded-md border border-[var(--border)] bg-[var(--surface)] p-2.5">
                <MarkdownView content={inspectedNode.run.output.slice(0, 2400)} />
              </div>
            </div>
          )}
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
                : `直接向 ${inspectedNode.run.label || inspectedNode.run.id} 发信或纠偏...`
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
