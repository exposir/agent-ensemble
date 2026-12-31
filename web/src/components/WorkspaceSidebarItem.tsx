// [INPUT]: 依赖 react、motion/react、@dnd-kit/sortable、lucide-react、../lib/run-display、../lib/utils、../types 与 ./ui/primitives
// [OUTPUT]: 导出 SortableWorkspaceItem 工作区可拖拽会话树项组件与 formatRunRowTitle 标题格式化器
// [POS]: web/src/components 左侧栏的工作区会话树渲染单元，以目录-根会话-子成员三级缩进导轨、字号与语义色区分层级，支持子智能体折叠、行内重命名、右键菜单入口与终态根会话悬停软归档
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import { useSortable } from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import {
  Archive,
  ChevronDown,
  ChevronRight,
  GripVertical,
  Pencil,
  Pin,
  Radar,
} from "lucide-react";

import { runDisplayTitle } from "../lib/run-display";
import {
  cn,
  isActivelyRunningStatus,
  isTerminalStatus,
  relTime,
} from "../lib/utils";
import type { Project, Run } from "../types";
import { StatusDot } from "./ui/primitives";

interface RunTreeGroup {
  root: Run;
  descendants: Run[];
}

function buildRunTreeGroups(runs: Run[]): RunTreeGroup[] {
  const byId = new Map<string, Run>();
  for (const r of runs) byId.set(r.id, r);

  const childrenByParent = new Map<string, Run[]>();
  const roots: Run[] = [];
  for (const r of runs) {
    if (r.parent_run_id && byId.has(r.parent_run_id)) {
      const arr = childrenByParent.get(r.parent_run_id);
      if (arr) arr.push(r);
      else childrenByParent.set(r.parent_run_id, [r]);
    } else {
      roots.push(r);
    }
  }

  return roots.map((root) => {
    const descendants: Run[] = [];
    const seen = new Set<string>([root.id]);
    const walk = (parentId: string) => {
      for (const child of childrenByParent.get(parentId) || []) {
        if (seen.has(child.id)) continue;
        seen.add(child.id);
        descendants.push(child);
        walk(child.id);
      }
    };
    walk(root.id);
    return { root, descendants };
  });
}

export function formatRunRowTitle(r: Run): string {
  const title = runDisplayTitle(r);
  const turnCnt =
    Array.isArray(r.turns) && r.turns.length > 1
      ? ` (${r.turns.length}轮)`
      : "";
  return title + turnCnt;
}

export function SortableWorkspaceItem({
  project,
  color,
  runs,
  projectNamesById,
  autopilotCount,
  pinned,
  collapsed,
  hideSubagents,
  expandedRunTeams,
  selectedProjId,
  selectedRunId,
  archivingId,
  renamingRunId,
  onSelectProject,
  onToggleCollapse,
  onTogglePin,
  onSelectRun,
  onSetTeamExpanded,
  onArchiveRun,
  onStartRenameRun,
  onCancelRenameRun,
  onCommitRenameRun,
  onOpenRunContextMenu,
}: {
  project: Project;
  color: string;
  runs: Run[];
  projectNamesById?: Map<string, string>;
  autopilotCount: number;
  pinned: boolean;
  collapsed: boolean;
  hideSubagents: boolean;
  expandedRunTeams: Record<string, boolean>;
  selectedProjId: string | null;
  selectedRunId: string | null;
  archivingId?: string | null;
  renamingRunId?: string | null;
  onSelectProject: () => void;
  onToggleCollapse: () => void;
  onTogglePin: () => void;
  onSelectRun: (id: string) => void;
  onSetTeamExpanded: (rootRunId: string, expanded: boolean) => void;
  onArchiveRun?: (root: Run) => void;
  onStartRenameRun?: (root: Run) => void;
  onCancelRenameRun?: () => void;
  onCommitRenameRun?: (root: Run, label: string) => Promise<void> | void;
  onOpenRunContextMenu?: (
    root: Run,
    canArchive: boolean,
    pos: { x: number; y: number },
  ) => void;
}) {
  const {
    attributes,
    listeners,
    setNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortable({ id: project.id });

  const style = {
    transform: CSS.Transform.toString(transform),
    transition,
  };

  const groups = useMemo(() => buildRunTreeGroups(runs), [runs]);
  const hasRuns = groups.length > 0;
  const isProjSelected = !selectedRunId && selectedProjId === project.id;

  const [renameDraft, setRenameDraft] = useState("");
  const [renameInitial, setRenameInitial] = useState("");
  const renameInputRef = useRef<HTMLInputElement | null>(null);
  const renameComposingRef = useRef(false);
  const renameDoneRef = useRef(false);

  const activeRenamingRoot = useMemo(
    () =>
      renamingRunId
        ? groups.find((g) => g.root.id === renamingRunId)?.root || null
        : null,
    [groups, renamingRunId],
  );

  useEffect(() => {
    if (!activeRenamingRoot) return;
    const initial = runDisplayTitle(activeRenamingRoot);
    setRenameInitial(initial);
    setRenameDraft(initial);
    renameDoneRef.current = false;
    renameComposingRef.current = false;
    requestAnimationFrame(() => {
      renameInputRef.current?.focus();
      renameInputRef.current?.select();
    });
  }, [activeRenamingRoot?.id]);

  const finishRename = (root: Run, commit: boolean) => {
    if (renameDoneRef.current) return;
    renameDoneRef.current = true;
    const next = renameDraft.replace(/\s+/g, " ").trim();
    if (!commit || !next || next === renameInitial.trim()) {
      onCancelRenameRun?.();
      return;
    }
    void onCommitRenameRun?.(root, next);
  };

  return (
    <div
      ref={setNodeRef}
      style={style}
      className={cn("mb-0.5", isDragging && "z-30 opacity-75")}
    >
      <div
        className={cn(
          "group relative flex h-7 items-center gap-1 rounded-[var(--radius-md)] pr-1 pl-3 text-[12.5px] font-semibold transition-colors",
          isProjSelected
            ? "bg-[var(--surface-active)] text-[var(--foreground)]"
            : "text-[var(--foreground)] hover:bg-[var(--surface-hover)]",
        )}
      >
        <button
          type="button"
          {...attributes}
          {...listeners}
          title="拖拽调整工作区顺序"
          className="absolute top-1/2 left-0 grid h-5 w-3 -translate-y-1/2 cursor-grab place-items-center text-[var(--subtle-foreground)] opacity-0 transition-opacity group-hover:opacity-100 active:cursor-grabbing"
        >
          <GripVertical className="h-3 w-3" />
        </button>

        <button
          type="button"
          onClick={onSelectProject}
          title={`${project.name} (${project.default_agent || "agy"} · ${project.default_model || "gemini-4-neon-high"})`}
          className="flex min-w-0 flex-1 cursor-pointer items-center gap-1.5 text-left"
        >
          <span
            style={{ backgroundColor: color }}
            className="grid h-4 w-4 shrink-0 place-items-center rounded-[4px] text-[10px] font-bold text-white"
          >
            {(project.name || "?")[0].toUpperCase()}
          </span>
          <span className="min-w-0 flex-1 truncate">{project.name}</span>
          {autopilotCount > 0 && (
            <span
              data-testid={`workspace-autopilot-${project.id}`}
              title={`已开启 ${autopilotCount} 条常驻巡航`}
              className="inline-flex shrink-0 items-center gap-0.5 rounded bg-[var(--green-bg)] px-1 py-0.2 font-mono text-[9px] text-[var(--green)]"
            >
              <Radar className="h-2.5 w-2.5" />
              {autopilotCount}
            </span>
          )}
        </button>

        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            onTogglePin();
          }}
          title={pinned ? "取消置顶" : "置顶工作区"}
          className={cn(
            "grid h-5 w-5 shrink-0 cursor-pointer place-items-center rounded-[4px] transition-opacity hover:bg-[var(--surface)]",
            pinned
              ? "text-[var(--amber)] opacity-100"
              : "text-[var(--subtle-foreground)] opacity-0 group-hover:opacity-100",
          )}
        >
          <Pin className="h-3 w-3" />
        </button>

        {hasRuns && (
          <button
            type="button"
            data-testid={`toggle-workspace-${project.id}`}
            aria-label={collapsed ? "展开工作区" : "折叠工作区"}
            title={collapsed ? "展开工作区" : "折叠工作区"}
            onClick={onToggleCollapse}
            className="grid h-5 w-5 shrink-0 cursor-pointer place-items-center text-[var(--subtle-foreground)]"
          >
            {collapsed ? (
              <ChevronRight className="h-3.5 w-3.5" />
            ) : (
              <ChevronDown className="h-3.5 w-3.5" />
            )}
          </button>
        )}
      </div>

      <AnimatePresence initial={false}>
        {hasRuns && !collapsed && (
          <motion.div
            initial={{ height: 0, opacity: 0 }}
            animate={{ height: "auto", opacity: 1 }}
            exit={{ height: 0, opacity: 0 }}
            transition={{ duration: 0.14 }}
            className="mt-0.5 ml-[19px] space-y-0.5 overflow-hidden border-l border-[var(--border)] pl-1.5"
          >
            {groups.map(({ root, descendants }) => {
              const childCount = descendants.length;
              const childSelected = descendants.some(
                (c) => c.id === selectedRunId,
              );
              const activeDescCount = descendants.filter((c) =>
                isActivelyRunningStatus(c.status),
              ).length;
              const effectiveDotStatus =
                !isActivelyRunningStatus(root.status) && activeDescCount > 0
                  ? "running"
                  : root.status;
              const isExpanded =
                !hideSubagents &&
                childCount > 0 &&
                Boolean(expandedRunTeams[root.id]);
              const rootActive =
                selectedRunId === root.id ||
                ((hideSubagents || !isExpanded) && childSelected);
              const rootTitle = formatRunRowTitle(root);
              const canArchive =
                isTerminalStatus(root.status) &&
                descendants.every((c) => isTerminalStatus(c.status));

              const isEditing = renamingRunId === root.id;

              return (
                <div key={root.id} className="space-y-0.5">
                  <div
                    onContextMenu={(e) => {
                      if (!onOpenRunContextMenu) return;
                      e.preventDefault();
                      e.stopPropagation();
                      onOpenRunContextMenu(root, canArchive, {
                        x: e.clientX,
                        y: e.clientY,
                      });
                    }}
                    className={cn(
                      "group/run flex h-6.5 w-full items-center gap-1 rounded-[var(--radius-md)] px-1 text-[11.5px] transition-colors",
                      rootActive
                        ? "bg-[var(--surface-active)] font-medium text-[var(--foreground)]"
                        : "text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]",
                    )}
                  >
                    {isEditing ? (
                      <div className="flex min-w-0 flex-1 items-center gap-1.5">
                        <StatusDot status={effectiveDotStatus} />
                        <input
                          ref={renameInputRef}
                          type="text"
                          data-testid={`rename-input-${root.id}`}
                          aria-label={`编辑会话标题 ${root.id}`}
                          value={renameDraft}
                          maxLength={160}
                          onChange={(e) => setRenameDraft(e.target.value)}
                          onCompositionStart={() => {
                            renameComposingRef.current = true;
                          }}
                          onCompositionEnd={() => {
                            renameComposingRef.current = false;
                          }}
                          onKeyDown={(e) => {
                            if (
                              e.nativeEvent.isComposing ||
                              renameComposingRef.current ||
                              e.keyCode === 229
                            ) {
                              return;
                            }
                            if (e.key === "Enter") {
                              e.preventDefault();
                              finishRename(root, true);
                            } else if (e.key === "Escape") {
                              e.preventDefault();
                              finishRename(root, false);
                            }
                          }}
                          onBlur={() => finishRename(root, true)}
                          className="h-5.5 min-w-0 flex-1 rounded border border-[var(--blue-border)] bg-[var(--background)] px-1.5 text-[11.5px] font-medium text-[var(--foreground)] outline-none"
                        />
                      </div>
                    ) : (
                      <button
                        type="button"
                        onClick={() => onSelectRun(root.id)}
                        className="flex min-w-0 flex-1 cursor-pointer items-center gap-1.5 text-left"
                      >
                        <StatusDot status={effectiveDotStatus} />
                        {root.mode === "swarm" && (
                          <span
                            data-testid="swarm-badge"
                            className="shrink-0 rounded bg-[var(--green-bg)] px-1 py-0.2 font-mono text-[9px] font-semibold text-[var(--green)]"
                          >
                            蜂群
                          </span>
                        )}
                        {activeDescCount > 0 && !isExpanded && (
                          <span
                            title={`${activeDescCount} 名子工蜂正在运行`}
                            className="shrink-0 rounded bg-[var(--blue-bg)] px-1 py-0.2 font-mono text-[9px] font-semibold text-[var(--blue)] tabular"
                          >
                            {activeDescCount}运行
                          </span>
                        )}
                        {root.created_by?.startsWith("schedule:") && (
                          <span
                            data-testid="autopilot-session-badge"
                            className="shrink-0 rounded bg-[var(--green-bg)] px-1 py-0.2 font-mono text-[9px] font-semibold text-[var(--green)]"
                          >
                            巡航
                          </span>
                        )}
                        <span className="min-w-0 flex-1 truncate">
                          {rootTitle}
                        </span>
                      </button>
                    )}

                    {!isEditing &&
                      childCount > 0 &&
                      (hideSubagents ? (
                        <span
                          title={`已隐藏 ${childCount} 个子智能体`}
                          className="inline-flex h-4.5 shrink-0 items-center rounded bg-[var(--surface-elevated)] px-1 font-mono text-[9.5px] text-[var(--subtle-foreground)] tabular"
                        >
                          +{childCount}
                        </span>
                      ) : (
                        <button
                          type="button"
                          data-testid={`toggle-team-${root.id}`}
                          aria-label={
                            isExpanded ? "折叠子智能体" : "展开子智能体"
                          }
                          title={
                            isExpanded
                              ? `折叠 ${childCount} 个子智能体`
                              : `展开 ${childCount} 个子智能体`
                          }
                          onClick={(e) => {
                            e.stopPropagation();
                            onSetTeamExpanded(root.id, !isExpanded);
                          }}
                          className={cn(
                            "inline-flex h-4.5 shrink-0 cursor-pointer items-center gap-0.5 rounded px-1 font-mono text-[9.5px] tabular transition-colors",
                            isExpanded
                              ? "bg-[var(--surface-elevated)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                              : "bg-[var(--surface)] text-[var(--subtle-foreground)] hover:bg-[var(--surface-elevated)] hover:text-[var(--foreground)]",
                          )}
                        >
                          {isExpanded ? (
                            <ChevronDown className="h-2.5 w-2.5" />
                          ) : (
                            <ChevronRight className="h-2.5 w-2.5" />
                          )}
                          <span>{childCount}</span>
                        </button>
                      ))}

                    {!isEditing && onStartRenameRun && (
                      <button
                        type="button"
                        data-testid={`rename-run-${root.id}`}
                        title="重命名会话"
                        aria-label={`重命名会话 ${root.id}`}
                        onClick={(e) => {
                          e.stopPropagation();
                          onStartRenameRun(root);
                        }}
                        className="grid h-5 w-5 shrink-0 cursor-pointer place-items-center rounded text-[var(--subtle-foreground)] opacity-0 transition-all hover:bg-[var(--surface)] hover:text-[var(--foreground)] focus-visible:opacity-100 group-hover/run:opacity-100"
                      >
                        <Pencil className="h-3 w-3" />
                      </button>
                    )}

                    {!isEditing && canArchive && (
                      <button
                        type="button"
                        data-testid={`archive-run-${root.id}`}
                        title="归档会话"
                        aria-label={`归档会话 ${root.id}`}
                        disabled={archivingId === root.id}
                        onClick={(e) => {
                          e.stopPropagation();
                          onArchiveRun?.(root);
                        }}
                        className="grid h-5 w-5 shrink-0 cursor-pointer place-items-center rounded text-[var(--subtle-foreground)] opacity-0 transition-all hover:bg-[var(--surface)] hover:text-[var(--foreground)] focus-visible:opacity-100 group-hover/run:opacity-100 disabled:cursor-not-allowed disabled:opacity-40"
                      >
                        <Archive className="h-3 w-3" />
                      </button>
                    )}

                    {!isEditing && (
                      <span className="shrink-0 font-mono text-[10.5px] text-[var(--subtle-foreground)] tabular">
                        {relTime(root.updated_at || root.created_at)}
                      </span>
                    )}
                  </div>

                  <AnimatePresence initial={false}>
                    {isExpanded && (
                      <motion.div
                        initial={{ height: 0, opacity: 0 }}
                        animate={{ height: "auto", opacity: 1 }}
                        exit={{ height: 0, opacity: 0 }}
                        transition={{ duration: 0.13 }}
                        className="ml-[7px] space-y-0.5 overflow-hidden border-l border-[var(--border)] pl-1"
                      >
                        {descendants.map((c) => {
                          const active = selectedRunId === c.id;
                          const crossRepoName =
                            c.project_id && c.project_id !== project.id
                              ? projectNamesById?.get(c.project_id) ||
                                c.project_id
                              : "";
                          return (
                            <button
                              key={c.id}
                              type="button"
                              onClick={() => onSelectRun(c.id)}
                              style={{
                                paddingLeft: `${4 + Math.max(0, c.depth - 1) * 8}px`,
                              }}
                              className={cn(
                                "flex h-6 w-full cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] pr-1 text-left text-[11px] transition-all active:scale-[0.985]",
                                active
                                  ? "bg-[var(--surface-active)] font-medium text-[var(--foreground)]"
                                  : "text-[var(--subtle-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]",
                              )}
                            >
                              <StatusDot status={c.status} />
                              <span className="min-w-0 flex-1 truncate">
                                {formatRunRowTitle(c)}
                              </span>
                              {crossRepoName && (
                                <span
                                  data-testid={`cross-repo-badge-${c.id}`}
                                  title={`跨仓执行：${crossRepoName}`}
                                  className="max-w-[78px] shrink-0 truncate rounded bg-[var(--surface-elevated)] px-1 py-0.2 font-mono text-[9px] text-[var(--muted-foreground)]"
                                >
                                  {crossRepoName}
                                </span>
                              )}
                              <span className="shrink-0 font-mono text-[10px] text-[var(--subtle-foreground)] tabular">
                                {relTime(c.updated_at || c.created_at)}
                              </span>
                            </button>
                          );
                        })}
                      </motion.div>
                    )}
                  </AnimatePresence>
                </div>
              );
            })}
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  );
}
