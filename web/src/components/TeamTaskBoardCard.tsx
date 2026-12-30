// [INPUT]: 依赖 react、motion/react、lucide-react、../lib/api、../store/use-toast-store、../types 与 ./ui/primitives
// [OUTPUT]: 导出 TeamTaskBoardCard 共享任务池（team_tasks）折叠清单与在线投单卡片组件
// [POS]: web/src/components 的共享任务池视图单元，嵌入 CenterWorkspace 展示依赖门、认领人与结果摘要
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import React, { useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import {
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Circle,
  Clock,
  ListTodo,
  Plus,
  XCircle,
} from "lucide-react";

import { api } from "../lib/api";
import { useToastStore } from "../store/use-toast-store";
import type { TeamTask } from "../types";
import { Badge, Button, Input } from "./ui/primitives";

export function TeamTaskBoardCard({
  rootRunId,
  tasks,
  resolveActor,
  allowAdd,
  onRefresh,
}: {
  rootRunId: string;
  tasks: TeamTask[];
  resolveActor: (id?: string) => string;
  allowAdd: boolean;
  onRefresh: () => void;
}) {
  const [open, setOpen] = useState(true);
  const [showAllDone, setShowAllDone] = useState(false);
  const [adding, setAdding] = useState(false);
  const [title, setTitle] = useState("");
  const [busy, setBusy] = useState(false);
  const pushToast = useToastStore((s) => s.pushToast);

  const doneCnt = tasks.filter((t) => t.status === "done").length;
  const sortedTasks = React.useMemo(() => {
    const rank = (status: string) =>
      status === "in_progress"
        ? 0
        : status === "open" || status === "pending"
          ? 1
          : status === "failed"
            ? 2
            : 3;
    return [...tasks].sort((a, b) => {
      const ra = rank(a.status);
      const rb = rank(b.status);
      if (ra !== rb) return ra - rb;
      return (b.priority || 50) - (a.priority || 50);
    });
  }, [tasks]);
  const activeTasks = sortedTasks.filter((t) => t.status !== "done");
  const doneTasks = sortedTasks.filter((t) => t.status === "done");
  const visibleTasks =
    showAllDone || doneTasks.length <= 4
      ? sortedTasks
      : [...activeTasks, ...doneTasks.slice(0, 4)];
  const hiddenDoneCount = sortedTasks.length - visibleTasks.length;

  const handleAddTask = async (e: React.FormEvent) => {
    e.preventDefault();
    const t = title.trim();
    if (!t || busy) return;
    setBusy(true);
    try {
      await api.createTask({ root_run_id: rootRunId, title: t });
      setTitle("");
      setAdding(false);
      pushToast("已写入共享任务池（空闲队友将自动认领）", "green");
      onRefresh();
    } catch (err) {
      pushToast(`添加任务失败: ${(err as Error).message}`, "red");
    } finally {
      setBusy(false);
    }
  };

  if (tasks.length === 0 && !adding) return null;

  const renderStatus = (t: TeamTask) => {
    switch (t.status) {
      case "done":
        return (
          <Badge tone="green">
            <CheckCircle2 className="h-3 w-3" />
            完成
          </Badge>
        );
      case "in_progress":
        return (
          <Badge tone="blue">
            <Clock className="h-3 w-3" />
            进行中
          </Badge>
        );
      case "failed":
        return (
          <Badge tone="red">
            <XCircle className="h-3 w-3" />
            失败
          </Badge>
        );
      default:
        return (
          <Badge tone="neutral">
            <Circle className="h-3 w-3" />
            待认领
          </Badge>
        );
    }
  };

  return (
    <section className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface)]">
      <div className="flex h-9 items-center justify-between px-3.5">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className="flex flex-1 cursor-pointer items-center gap-2 text-left text-[12px] font-medium text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
        >
          <ListTodo className="h-3.5 w-3.5 text-[var(--blue)]" />
          共享任务池 ({doneCnt}/{tasks.length})
        </button>
        <div className="flex items-center gap-1.5">
          {allowAdd && (
            <Button
              variant="ghost"
              size="xs"
              onClick={() => {
                setOpen(true);
                setAdding((v) => !v);
              }}
            >
              <Plus className="h-3 w-3" />
              追加任务
            </Button>
          )}
          <button
            type="button"
            onClick={() => setOpen((v) => !v)}
            className="cursor-pointer text-[var(--subtle-foreground)]"
          >
            {open ? (
              <ChevronDown className="h-3.5 w-3.5" />
            ) : (
              <ChevronRight className="h-3.5 w-3.5" />
            )}
          </button>
        </div>
      </div>

      <AnimatePresence initial={false}>
        {open && (
          <motion.div
            initial={{ height: 0, opacity: 0 }}
            animate={{ height: "auto", opacity: 1 }}
            exit={{ height: 0, opacity: 0 }}
            transition={{ duration: 0.16 }}
            className="divide-y divide-[var(--border)] border-t border-[var(--border)]"
          >
            {adding && (
              <form
                onSubmit={handleAddTask}
                className="flex items-center gap-2 bg-[var(--surface-elevated)] px-3.5 py-2.5"
              >
                <Input
                  value={title}
                  onChange={(e) => setTitle(e.target.value)}
                  placeholder="输入要投入共享任务池的新工作项..."
                  className="flex-1"
                  autoFocus
                />
                <Button
                  type="submit"
                  variant="primary"
                  size="xs"
                  disabled={busy || !title.trim()}
                >
                  投放
                </Button>
              </form>
            )}

            {visibleTasks.map((t) => {
              const ownerLabel = t.owner_run_id
                ? `@${resolveActor(t.owner_run_id)}`
                : t.assignee
                  ? `指派:${t.assignee}`
                  : "";
              return (
                <div key={t.id} data-testid={`task-board-item-${t.id}`} className="px-3.5 py-2.5">
                  <div
                    data-testid="task-board-main-row"
                    className="flex items-start gap-2 text-[11.5px]"
                  >
                    {renderStatus(t)}
                    <span className="min-w-0 flex-1 break-words font-medium leading-snug text-[var(--foreground)]">
                      {t.title}
                    </span>
                    {ownerLabel && (
                      <Badge
                        tone={t.owner_run_id ? "purple" : "blue"}
                        mono
                        title={ownerLabel}
                        className="max-w-[160px]"
                      >
                        <span className="truncate">{ownerLabel}</span>
                      </Badge>
                    )}
                  </div>
                  <div
                    data-testid="task-board-meta-row"
                    className="mt-1.5 flex flex-wrap items-center gap-1.5 font-mono text-[10.5px] text-[var(--subtle-foreground)]"
                  >
                    <span>{t.id}</span>
                    {Array.isArray(t.blocked_by) && t.blocked_by.length > 0 && (
                      <>
                        <span className="text-[var(--amber)]">依赖</span>
                        {t.blocked_by.map((dep) => (
                          <Badge
                            key={dep}
                            tone="amber"
                            mono
                            title={`依赖 ${dep}`}
                            className="h-[18px] max-w-full px-1.5 text-[10px]"
                          >
                            <span className="truncate">{dep}</span>
                          </Badge>
                        ))}
                      </>
                    )}
                  </div>
                  {t.result && (
                    <div className="mt-1.5 whitespace-pre-wrap break-words rounded-[var(--radius-sm)] bg-[var(--code-bg)] px-2.5 py-1.5 font-mono text-[11px] text-[var(--muted-foreground)]">
                      {t.result}
                    </div>
                  )}
                </div>
              );
            })}
            {hiddenDoneCount > 0 && (
              <div className="px-3.5 py-2">
                <button
                  type="button"
                  onClick={() => setShowAllDone(true)}
                  className="cursor-pointer text-[11px] font-medium text-[var(--blue)] hover:underline"
                >
                  展开其余 {hiddenDoneCount} 条已完成任务
                </button>
              </div>
            )}
          </motion.div>
        )}
      </AnimatePresence>
    </section>
  );
}
