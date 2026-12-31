// [INPUT]: 依赖 react、@dnd-kit/core、lucide-react、../lib/api、../lib/run-display、../lib/utils、../store/use-ensemble-store 与 ./ui/primitives
// [OUTPUT]: 导出 KanbanBoardView 多列状态拖拽看板视图组件
// [POS]: web/src/components 的第三视图模态，支持按运行态分列巡检、拖拽流转状态与单击直达会话现场，看板与列滚动区收口横向溢流
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useEffect, useMemo, useState } from "react";
import {
  closestCenter,
  DndContext,
  PointerSensor,
  useSensor,
  useSensors,
  type DragEndEvent,
} from "@dnd-kit/core";
import {
  arrayMove,
  SortableContext,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import {
  CheckCircle2,
  GitBranch,
  GripVertical,
  MessageSquareMore,
  Users,
} from "lucide-react";

import { api } from "../lib/api";
import {
  runDisplayTitle,
  stripSwarmGoalBoilerplate,
} from "../lib/run-display";
import {
  cn,
  fmtDur,
  fmtTok,
  isActivelyRunningStatus,
  liveElapsedMs,
  relTime,
  resolveRootRun,
  runRootGoal,
  statusLabel,
  statusTone,
} from "../lib/utils";
import { useEnsembleStore } from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import type { Post, Project, Run } from "../types";
import { Badge, LiveWaveBars, MicroLabel, StatusDot } from "./ui/primitives";

function KanbanRunCard({
  run,
  project,
  childCount,
  debateCount,
  hasDecision,
  nowMs,
  sortable,
  onOpen,
}: {
  run: Run;
  project?: Project;
  childCount: number;
  debateCount: number;
  hasDecision: boolean;
  nowMs: number;
  sortable?: boolean;
  onOpen: () => void;
}) {
  const {
    attributes,
    listeners,
    setNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortable({ id: run.id, disabled: !sortable });

  const style = {
    transform: CSS.Transform.toString(transform),
    transition,
  };

  const toks = (run.input_tokens || 0) + (run.output_tokens || 0);
  const running = isActivelyRunningStatus(run.status);
  const elapsedMs = liveElapsedMs(run, nowMs);
  const cardTitle = runDisplayTitle(run);
  const cardGoal = stripSwarmGoalBoilerplate(runRootGoal(run)) || runRootGoal(run);
  const showGoalBody = Boolean(cardGoal && cardGoal !== cardTitle);

  return (
    <div
      ref={setNodeRef}
      style={style}
      onClick={onOpen}
      className={cn(
        "group cursor-pointer rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface-elevated)] p-3 transition-colors hover:border-[var(--border-strong)]",
        running && "nova-running-card",
        isDragging && "z-30 opacity-75 shadow-xl",
      )}
    >
      <div className="mb-1.5 flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-1.5">
          {sortable && (
            <button
              type="button"
              {...attributes}
              {...listeners}
              onClick={(e) => e.stopPropagation()}
              title="拖拽调整排队优先级"
              className="cursor-grab text-[var(--subtle-foreground)] hover:text-[var(--foreground)] active:cursor-grabbing"
            >
              <GripVertical className="h-3.5 w-3.5" />
            </button>
          )}
          <StatusDot status={run.status} />
          <span className="truncate font-mono text-[11px] text-[var(--subtle-foreground)]">
            {project?.name || run.project_id}
          </span>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          {run.mode === "team" && <Badge tone="purple">Team</Badge>}
          <Badge tone={statusTone(run.status)}>
            {running && <LiveWaveBars className="mr-0.5" />}
            {statusLabel(run.status)}
          </Badge>
        </div>
      </div>

      <div className="mb-1 truncate text-[12.5px] font-semibold text-[var(--foreground)]">
        {cardTitle}
      </div>
      {showGoalBody && (
        <p className="mb-2.5 line-clamp-2 text-[12px] leading-relaxed text-[var(--muted-foreground)]">
          {cardGoal}
        </p>
      )}

      <div className="flex flex-wrap items-center gap-2 text-[11px] text-[var(--subtle-foreground)]">
        {childCount > 0 && (
          <span className="inline-flex items-center gap-1">
            <Users className="h-3 w-3" />
            {childCount} 队友
          </span>
        )}
        {debateCount > 0 && (
          <span className="inline-flex items-center gap-1">
            <MessageSquareMore className="h-3 w-3" />
            {debateCount} 交锋
          </span>
        )}
        {hasDecision && (
          <span className="inline-flex items-center gap-1 text-[var(--green)]">
            <CheckCircle2 className="h-3 w-3" />
            已拍板
          </span>
        )}
        {run.branch_name && (
          <span
            title={run.branch_name}
            className="inline-flex min-w-0 max-w-full items-center gap-1 font-mono"
          >
            <GitBranch className="h-3 w-3 shrink-0" />
            <span className="truncate">
              {run.branch_name.replace("ensemble/", "")}
            </span>
          </span>
        )}
      </div>

      <div className="mt-2 flex items-center justify-between border-t border-[var(--border)] pt-2 font-mono text-[10.5px] text-[var(--subtle-foreground)] tabular">
        <span className={cn(running && "font-medium text-[var(--blue)]")}>
          {[
            fmtDur(elapsedMs),
            toks ? fmtTok(toks) : "",
            run.cost_usd ? `$${run.cost_usd.toFixed(2)}` : "",
          ]
            .filter(Boolean)
            .join(" · ") || `prio ${run.priority}`}
        </span>
        <span>{relTime(run.updated_at || run.created_at)}</span>
      </div>
    </div>
  );
}

export function KanbanBoardView({ onRefresh }: { onRefresh: () => void }) {
  const overview = useEnsembleStore((s) => s.overview);
  const searchQuery = useEnsembleStore((s) => s.searchQuery);
  const selectRun = useEnsembleStore((s) => s.selectRun);
  const pushToast = useToastStore((s) => s.pushToast);

  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
  );

  const projMap = useMemo(
    () => new Map((overview.projects || []).map((p) => [p.id, p])),
    [overview.projects],
  );

  const descendantsByRoot = useMemo(() => {
    const allRuns = overview.runs || [];
    const m = new Map<string, Run[]>();
    for (const r of allRuns) {
      if (!r.parent_run_id) continue;
      const root = resolveRootRun(allRuns, r);
      if (!root || root.id === r.id) continue;
      const arr = m.get(root.id);
      if (arr) arr.push(r);
      else m.set(root.id, [r]);
    }
    return m;
  }, [overview.runs]);

  const rootRuns = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return (overview.runs || []).filter((r) => {
      if (r.parent_run_id) return false;
      if (!q) return true;
      const pName = projMap.get(r.project_id)?.name || "";
      if (
        pName.toLowerCase().includes(q) ||
        (r.label || "").toLowerCase().includes(q) ||
        runRootGoal(r).toLowerCase().includes(q)
      ) {
        return true;
      }
      const kids = descendantsByRoot.get(r.id) || [];
      return kids.some((k) => {
        const kpName = projMap.get(k.project_id)?.name || "";
        return (
          kpName.toLowerCase().includes(q) ||
          (k.label || "").toLowerCase().includes(q) ||
          k.id.toLowerCase().includes(q)
        );
      });
    });
  }, [descendantsByRoot, overview.runs, projMap, searchQuery]);

  const childCounts = useMemo(() => {
    const m = new Map<string, number>();
    for (const [rootId, kids] of descendantsByRoot.entries()) {
      m.set(rootId, kids.length);
    }
    return m;
  }, [descendantsByRoot]);

  const postsByRoot = useMemo(() => {
    const m = new Map<string, Post[]>();
    for (const p of overview.posts || []) {
      const rid = p.root_run_id || p.channel.replace(/^team:/, "");
      if (rid) {
        const arr = m.get(rid) || [];
        arr.push(p);
        m.set(rid, arr);
      }
    }
    return m;
  }, [overview.posts]);

  const pendingCol = useMemo(
    () =>
      rootRuns
        .filter((r) => r.status === "pending")
        .sort((a, b) => b.priority - a.priority),
    [rootRuns],
  );
  const activeCol = useMemo(
    () =>
      rootRuns.filter(
        (r) =>
          r.status === "claimed" ||
          r.status === "running" ||
          r.status === "idle" ||
          r.status === "verifying",
      ),
    [rootRuns],
  );
  const approvalCol = useMemo(
    () => rootRuns.filter((r) => r.status === "waiting_approval"),
    [rootRuns],
  );
  const doneCol = useMemo(
    () =>
      rootRuns.filter(
        (r) =>
          r.status === "done" ||
          r.status === "failed" ||
          r.status === "cancelled",
      ),
    [rootRuns],
  );

  const activeChildCounts = useMemo(() => {
    const m = new Map<string, number>();
    for (const [rootId, kids] of descendantsByRoot.entries()) {
      const cnt = kids.filter((k) => isActivelyRunningStatus(k.status)).length;
      if (cnt > 0) m.set(rootId, cnt);
    }
    return m;
  }, [descendantsByRoot]);

  const hasRunning = useMemo(
    () =>
      activeCol.some(
        (r) =>
          isActivelyRunningStatus(r.status) ||
          (activeChildCounts.get(r.id) || 0) > 0,
      ),
    [activeCol, activeChildCounts],
  );
  const [nowMs, setNowMs] = useState(() => Date.now());
  useEffect(() => {
    if (!hasRunning) return;
    setNowMs(Date.now());
    const t = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, [hasRunning]);

  const handlePendingDragEnd = async (e: DragEndEvent) => {
    const { active, over } = e;
    if (!over || active.id === over.id) return;
    const ids = pendingCol.map((r) => r.id);
    const oldIdx = ids.indexOf(String(active.id));
    const newIdx = ids.indexOf(String(over.id));
    if (oldIdx < 0 || newIdx < 0) return;

    const reordered = arrayMove(pendingCol, oldIdx, newIdx);
    try {
      await Promise.all(
        reordered.map((r, idx) =>
          api.setRunPriority(r.id, Math.max(10, 95 - idx * 5)),
        ),
      );
      pushToast("已更新排队执行优先级", "green");
      onRefresh();
    } catch (err) {
      pushToast(`更新优先级失败: ${(err as Error).message}`, "red");
    }
  };

  const columns = [
    {
      id: "pending",
      title: "排队中 (可拖拽调序)",
      tone: "neutral" as const,
      items: pendingCol,
      sortable: true,
    },
    {
      id: "active",
      title: "自治讨论 / 执行中",
      tone: "blue" as const,
      items: activeCol,
      sortable: false,
    },
    {
      id: "approval",
      title: "待人工审批",
      tone: "amber" as const,
      items: approvalCol,
      sortable: false,
    },
    {
      id: "done",
      title: "已收敛 / 归档",
      tone: "green" as const,
      items: doneCol,
      sortable: false,
    },
  ];

  return (
    <div className="grid h-full min-h-0 flex-1 grid-cols-1 gap-3 overflow-x-hidden overflow-y-auto bg-[var(--background)] p-4 md:grid-cols-2 xl:grid-cols-4">
      {columns.map((col) => (
        <section
          key={col.id}
          className="flex min-h-[260px] flex-col rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface)]"
        >
          <header className="flex h-10 shrink-0 items-center justify-between border-b border-[var(--border)] px-3">
            <MicroLabel>{col.title}</MicroLabel>
            <Badge tone={col.tone} mono>
              {col.items.length}
            </Badge>
          </header>

          <div className="flex-1 space-y-2.5 overflow-x-hidden overflow-y-auto p-2.5">
            {col.items.length === 0 ? (
              <div className="flex h-24 items-center justify-center rounded-[var(--radius-md)] border border-dashed border-[var(--border)] text-[11.5px] text-[var(--subtle-foreground)]">
                暂无任务
              </div>
            ) : col.sortable ? (
              <DndContext
                sensors={sensors}
                collisionDetection={closestCenter}
                onDragEnd={handlePendingDragEnd}
              >
                <SortableContext
                  items={col.items.map((r) => r.id)}
                  strategy={verticalListSortingStrategy}
                >
                  {col.items.map((r) => {
                    const rPosts = postsByRoot.get(r.id) || [];
                    return (
                      <KanbanRunCard
                        key={r.id}
                        run={r}
                        project={projMap.get(r.project_id)}
                        childCount={childCounts.get(r.id) || 0}
                        debateCount={
                          rPosts.filter((p) => p.kind !== "decision").length
                        }
                        hasDecision={rPosts.some((p) => p.kind === "decision")}
                        nowMs={nowMs}
                        sortable
                        onOpen={() => selectRun(r.id)}
                      />
                    );
                  })}
                </SortableContext>
              </DndContext>
            ) : (
              col.items.map((r) => {
                const rPosts = postsByRoot.get(r.id) || [];
                return (
                  <KanbanRunCard
                    key={r.id}
                    run={r}
                    project={projMap.get(r.project_id)}
                    childCount={childCounts.get(r.id) || 0}
                    debateCount={
                      rPosts.filter((p) => p.kind !== "decision").length
                    }
                    hasDecision={rPosts.some((p) => p.kind === "decision")}
                    nowMs={nowMs}
                    onOpen={() => selectRun(r.id)}
                  />
                );
              })
            )}
          </div>
        </section>
      ))}
    </div>
  );
}
