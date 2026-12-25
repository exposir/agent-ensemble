// [INPUT]: 依赖 react、motion/react、@dnd-kit/*、lucide-react、../lib/api、../store/use-ensemble-store 与 ./ui/*
// [OUTPUT]: 导出 LeftSidebar 左侧工作区与可折叠/可一键隐藏子智能体的团队会话树导航栏组件
// [POS]: web/src/components 的主导航边栏，支持工作区置顶/拖拽排序、历史子智能体默认折叠、全局隐藏子智能体、全文过滤与预算计量栏
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useMemo, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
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
  ChevronDown,
  ChevronRight,
  EyeOff,
  FolderPlus,
  GitBranch,
  GripVertical,
  Pin,
  Radar,
  Search,
  X,
} from "lucide-react";

import { api } from "../lib/api";
import {
  cn,
  isTerminalStatus,
  relTime,
  runRootGoal,
  WORKSPACE_COLORS,
} from "../lib/utils";
import { useEnsembleStore } from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import type { Project, Run } from "../types";
import { DialogFrame } from "./ui/dialogs";
import {
  Badge,
  Button,
  IconButton,
  Input,
  MicroLabel,
  StatusDot,
} from "./ui/primitives";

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

function formatRunRowTitle(r: Run): string {
  const baseGoal = runRootGoal(r);
  const turnCnt =
    Array.isArray(r.turns) && r.turns.length > 1
      ? ` (${r.turns.length}轮)`
      : "";
  return (r.label ? `${r.label} · ${baseGoal}` : baseGoal) + turnCnt;
}

function SortableWorkspaceItem({
  project,
  color,
  runs,
  autopilotCount,
  pinned,
  collapsed,
  hideSubagents,
  expandedRunTeams,
  hasActiveSearch,
  selectedProjId,
  selectedRunId,
  onSelectProject,
  onToggleCollapse,
  onTogglePin,
  onSelectRun,
  onSetTeamExpanded,
}: {
  project: Project;
  color: string;
  runs: Run[];
  autopilotCount: number;
  pinned: boolean;
  collapsed: boolean;
  hideSubagents: boolean;
  expandedRunTeams: Record<string, boolean>;
  hasActiveSearch: boolean;
  selectedProjId: string | null;
  selectedRunId: string | null;
  onSelectProject: () => void;
  onToggleCollapse: () => void;
  onTogglePin: () => void;
  onSelectRun: (id: string) => void;
  onSetTeamExpanded: (rootRunId: string, expanded: boolean) => void;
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

  return (
    <div
      ref={setNodeRef}
      style={style}
      className={cn("mb-0.5", isDragging && "z-30 opacity-75")}
    >
      <div
        className={cn(
          "group flex h-7 items-center gap-1.5 rounded-[var(--radius-md)] px-1.5 text-[12.5px] font-medium transition-colors",
          isProjSelected
            ? "bg-[var(--surface-active)] text-[var(--foreground)]"
            : "text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]",
        )}
      >
        <button
          type="button"
          {...attributes}
          {...listeners}
          title="拖拽调整工作区顺序"
          className="grid h-5 w-4 shrink-0 cursor-grab place-items-center text-[var(--subtle-foreground)] opacity-0 transition-opacity group-hover:opacity-100 active:cursor-grabbing"
        >
          <GripVertical className="h-3 w-3" />
        </button>

        <button
          type="button"
          onClick={() => {
            if (hasRuns) onToggleCollapse();
            onSelectProject();
          }}
          title={`${project.name} (${project.default_agent || "claude"} · ${project.default_model || "group/deepseek1214"})`}
          className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 text-left"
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
            className="mt-0.5 space-y-0.5 overflow-hidden pl-4"
          >
            {groups.map(({ root, descendants }) => {
              const childCount = descendants.length;
              const childSelected = descendants.some(
                (c) => c.id === selectedRunId,
              );
              const teamLive =
                !isTerminalStatus(root.status) ||
                descendants.some((c) => !isTerminalStatus(c.status));
              const explicit = expandedRunTeams[root.id];
              const autoExpand =
                hasActiveSearch ||
                teamLive ||
                selectedRunId === root.id ||
                childSelected;
              const isExpanded =
                !hideSubagents &&
                childCount > 0 &&
                (explicit !== undefined ? explicit : autoExpand);
              const rootActive =
                selectedRunId === root.id ||
                ((hideSubagents || !isExpanded) && childSelected);
              const rootTitle = formatRunRowTitle(root);

              return (
                <div key={root.id} className="space-y-0.5">
                  <div
                    className={cn(
                      "group/run flex h-7 w-full items-center gap-1 rounded-[var(--radius-md)] px-1.5 text-[12px] transition-colors",
                      rootActive
                        ? "bg-[var(--surface-active)] font-medium text-[var(--foreground)]"
                        : "text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]",
                    )}
                  >
                    <button
                      type="button"
                      onClick={() => onSelectRun(root.id)}
                      className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 text-left"
                    >
                      <StatusDot status={root.status} />
                      {root.mode === "swarm" && (
                        <span
                          data-testid="swarm-badge"
                          className="shrink-0 rounded bg-[var(--green-bg)] px-1 py-0.2 font-mono text-[9px] font-semibold text-[var(--green)]"
                        >
                          蜂群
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

                    {childCount > 0 &&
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

                    <span className="shrink-0 font-mono text-[10.5px] text-[var(--subtle-foreground)] tabular">
                      {relTime(root.updated_at || root.created_at)}
                    </span>
                  </div>

                  <AnimatePresence initial={false}>
                    {isExpanded && (
                      <motion.div
                        initial={{ height: 0, opacity: 0 }}
                        animate={{ height: "auto", opacity: 1 }}
                        exit={{ height: 0, opacity: 0 }}
                        transition={{ duration: 0.13 }}
                        className="ml-2.5 space-y-0.5 overflow-hidden border-l border-[var(--border)] pl-1.5"
                      >
                        {descendants.map((c) => {
                          const active = selectedRunId === c.id;
                          return (
                            <button
                              key={c.id}
                              type="button"
                              onClick={() => onSelectRun(c.id)}
                              style={{
                                paddingLeft: `${8 + Math.max(0, c.depth - 1) * 10}px`,
                              }}
                              className={cn(
                                "flex h-6.5 w-full cursor-pointer items-center gap-2 rounded-[var(--radius-md)] pr-1.5 text-left text-[11.5px] transition-all active:scale-[0.985]",
                                active
                                  ? "bg-[var(--surface-active)] font-medium text-[var(--foreground)]"
                                  : "text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]",
                              )}
                            >
                              <StatusDot status={c.status} />
                              <span className="min-w-0 flex-1 truncate">
                                {formatRunRowTitle(c)}
                              </span>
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

export function LeftSidebar({ onRefresh }: { onRefresh: () => void }) {
  const [addOpen, setAddOpen] = useState(false);
  const [newPath, setNewPath] = useState("");
  const [newName, setNewName] = useState("");
  const [adding, setAdding] = useState(false);

  const overview = useEnsembleStore((s) => s.overview);
  const searchQuery = useEnsembleStore((s) => s.searchQuery);
  const setSearchQuery = useEnsembleStore((s) => s.setSearchQuery);
  const selectedProjId = useEnsembleStore((s) => s.selectedProjId);
  const selectedRunId = useEnsembleStore((s) => s.selectedRunId);
  const selectProject = useEnsembleStore((s) => s.selectProject);
  const selectRun = useEnsembleStore((s) => s.selectRun);
  const setRightTab = useEnsembleStore((s) => s.setRightTab);
  const pinnedIds = useEnsembleStore((s) => s.pinnedProjectIds);
  const projectOrder = useEnsembleStore((s) => s.projectOrder);
  const collapsed = useEnsembleStore((s) => s.collapsedProjects);
  const hideSubagents = useEnsembleStore((s) => s.hideSubagents);
  const expandedRunTeams = useEnsembleStore((s) => s.expandedRunTeams);
  const togglePin = useEnsembleStore((s) => s.togglePinProject);
  const setProjectOrder = useEnsembleStore((s) => s.setProjectOrder);
  const toggleCollapse = useEnsembleStore((s) => s.toggleCollapseProject);
  const toggleHideSubagents = useEnsembleStore((s) => s.toggleHideSubagents);
  const setRunTeamExpanded = useEnsembleStore((s) => s.setRunTeamExpanded);
  const pushToast = useToastStore((s) => s.pushToast);

  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
  );

  const pendingApprovals = useMemo(
    () => (overview.approvals || []).filter((a) => a.status === "pending"),
    [overview.approvals],
  );

  const hasAnySubagents = useMemo(
    () => (overview.runs || []).some((r) => Boolean(r.parent_run_id)),
    [overview.runs],
  );

  const q = searchQuery.trim().toLowerCase();

  const sortedProjects = useMemo(() => {
    const projs = [...(overview.projects || [])];
    const runs = overview.runs || [];
    const orderMap = new Map(projectOrder.map((id, idx) => [id, idx]));

    projs.sort((a, b) => {
      const aPin = pinnedIds.includes(a.id) ? 1 : 0;
      const bPin = pinnedIds.includes(b.id) ? 1 : 0;
      if (aPin !== bPin) return bPin - aPin;

      const aOrd = orderMap.get(a.id);
      const bOrd = orderMap.get(b.id);
      if (aOrd !== undefined && bOrd !== undefined) return aOrd - bOrd;
      if (aOrd !== undefined) return -1;
      if (bOrd !== undefined) return 1;

      const aHas = runs.some((r) => r.project_id === a.id) ? 1 : 0;
      const bHas = runs.some((r) => r.project_id === b.id) ? 1 : 0;
      if (aHas !== bHas) return bHas - aHas;
      return a.name.localeCompare(b.name);
    });
    return projs;
  }, [overview.projects, overview.runs, pinnedIds, projectOrder]);

  const visibleEntries = useMemo(() => {
    const allRuns = overview.runs || [];
    const runById = new Map<string, Run>();
    for (const r of allRuns) runById.set(r.id, r);

    return sortedProjects
      .map((proj, idx) => {
        const nameMatch = !q || proj.name.toLowerCase().includes(q);
        const projRuns = allRuns.filter((r) => r.project_id === proj.id);
        let pRuns = projRuns;
        if (q && !nameMatch) {
          const matchedIds = new Set<string>();
          for (const r of projRuns) {
            const hit =
              runRootGoal(r).toLowerCase().includes(q) ||
              (r.goal || "").toLowerCase().includes(q) ||
              (r.label || "").toLowerCase().includes(q);
            if (hit) {
              matchedIds.add(r.id);
              let cur = r.parent_run_id;
              for (let hop = 0; hop < 8 && cur; hop++) {
                matchedIds.add(cur);
                cur = runById.get(cur)?.parent_run_id;
              }
            }
          }
          pRuns = projRuns.filter((r) => matchedIds.has(r.id));
        }
        if (q && !nameMatch && pRuns.length === 0) return null;
        return {
          project: proj,
          runs: pRuns,
          color: WORKSPACE_COLORS[idx % WORKSPACE_COLORS.length],
        };
      })
      .filter((x): x is NonNullable<typeof x> => x !== null);
  }, [overview.runs, q, sortedProjects]);

  const handleDragEnd = (event: DragEndEvent) => {
    const { active, over } = event;
    if (!over || active.id === over.id) return;
    const ids = sortedProjects.map((p) => p.id);
    const oldIdx = ids.indexOf(String(active.id));
    const newIdx = ids.indexOf(String(over.id));
    if (oldIdx < 0 || newIdx < 0) return;
    setProjectOrder(arrayMove(ids, oldIdx, newIdx));
  };

  const handleCreateProject = async (e: React.FormEvent) => {
    e.preventDefault();
    const pathTrim = newPath.trim();
    if (!pathTrim) return;
    const derived =
      newName.trim() ||
      pathTrim.replace(/\/+$/, "").split("/").pop() ||
      "workspace";
    setAdding(true);
    try {
      const created = await api.createProject({
        name: derived,
        path: pathTrim,
      });
      selectProject(created.id);
      setAddOpen(false);
      setNewPath("");
      setNewName("");
      pushToast(`已注册工作区 ${created.name}`, "green");
      onRefresh();
    } catch (err) {
      pushToast(`注册失败: ${(err as Error).message}`, "red");
    } finally {
      setAdding(false);
    }
  };

  const maxTotal = (overview.projects || []).reduce(
    (acc, p) => acc + (p.max_budget_usd || 0),
    0,
  );
  const st = overview.stats;

  return (
    <aside className="flex h-full min-w-0 flex-col bg-[var(--surface)] select-none">
      <div className="p-2.5 pb-1.5">
        <div className="relative flex items-center">
          <Search className="pointer-events-none absolute left-2.5 h-3.5 w-3.5 text-[var(--subtle-foreground)]" />
          <Input
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            placeholder="搜索任务或工作区..."
            className="w-full pr-7 pl-8"
          />
          {searchQuery && (
            <button
              type="button"
              onClick={() => setSearchQuery("")}
              className="absolute right-2 cursor-pointer text-[var(--subtle-foreground)] hover:text-[var(--foreground)]"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
      </div>

      <div className="flex-1 overflow-y-auto px-2 pb-3">
        {pendingApprovals.length > 0 && (
          <div className="mb-2">
            <div className="flex items-center justify-between px-2 py-1.5">
              <MicroLabel>待人工审批</MicroLabel>
              <Badge tone="amber" mono>
                {pendingApprovals.length}
              </Badge>
            </div>
            {pendingApprovals.map((a) => (
              <button
                key={a.id}
                type="button"
                onClick={() =>
                  a.run_id ? selectRun(a.run_id) : setRightTab("progress")
                }
                className="flex h-7 w-full cursor-pointer items-center gap-2 rounded-[var(--radius-md)] px-2 text-left text-[12px] text-[var(--amber)] hover:bg-[var(--surface-hover)]"
              >
                <StatusDot status="waiting_approval" />
                <span className="min-w-0 flex-1 truncate">{a.title}</span>
                <span className="shrink-0 font-mono text-[10.5px] opacity-80">
                  {relTime(a.created_at)}
                </span>
              </button>
            ))}
          </div>
        )}

        <div className="flex items-center justify-between px-2 py-1.5">
          <MicroLabel>工作区 ({overview.projects.length})</MicroLabel>
          <div className="flex items-center gap-1">
            {hasAnySubagents && (
              <button
                type="button"
                data-testid="toggle-hide-subagents"
                aria-label={
                  hideSubagents ? "显示子智能体" : "隐藏全部子智能体"
                }
                title={
                  hideSubagents
                    ? "当前已隐藏子智能体（点击显示）"
                    : "一键隐藏侧栏全部子智能体"
                }
                onClick={toggleHideSubagents}
                className={cn(
                  "inline-flex h-5 cursor-pointer items-center gap-1 rounded px-1.5 text-[10.5px] transition-colors",
                  hideSubagents
                    ? "bg-[var(--surface-active)] font-medium text-[var(--foreground)]"
                    : "text-[var(--subtle-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]",
                )}
              >
                {hideSubagents ? (
                  <EyeOff className="h-3 w-3" />
                ) : (
                  <GitBranch className="h-3 w-3" />
                )}
                <span>{hideSubagents ? "已藏子项" : "子Agent"}</span>
              </button>
            )}
            <IconButton
              label="添加本地 Git 工作区"
              size="xs"
              onClick={() => setAddOpen(true)}
            >
              <FolderPlus className="h-3.5 w-3.5" />
            </IconButton>
          </div>
        </div>

        <DndContext
          sensors={sensors}
          collisionDetection={closestCenter}
          onDragEnd={handleDragEnd}
        >
          <SortableContext
            items={visibleEntries.map((e) => e.project.id)}
            strategy={verticalListSortingStrategy}
          >
            {visibleEntries.map(({ project, runs, color }) => (
              <SortableWorkspaceItem
                key={project.id}
                project={project}
                color={color}
                runs={runs}
                autopilotCount={
                  (overview.schedules || []).filter(
                    (s) => s.project_id === project.id && s.enabled,
                  ).length
                }
                pinned={pinnedIds.includes(project.id)}
                collapsed={Boolean(collapsed[project.id])}
                hideSubagents={hideSubagents}
                expandedRunTeams={expandedRunTeams}
                hasActiveSearch={Boolean(q)}
                selectedProjId={selectedProjId}
                selectedRunId={selectedRunId}
                onSelectProject={() => selectProject(project.id)}
                onToggleCollapse={() => toggleCollapse(project.id)}
                onTogglePin={() => togglePin(project.id)}
                onSelectRun={(id) => selectRun(id)}
                onSetTeamExpanded={setRunTeamExpanded}
              />
            ))}
          </SortableContext>
        </DndContext>
      </div>

      <div className="flex h-9 shrink-0 items-center justify-between gap-2 border-t border-[var(--border)] px-3 text-[11.5px] text-[var(--subtle-foreground)]">
        <span className="truncate">
          用量{" "}
          <strong className="font-mono font-medium text-[var(--muted-foreground)] tabular">
            ${(st.total_spend_usd || 0).toFixed(2)}
          </strong>
          {maxTotal > 0 ? ` / $${maxTotal.toFixed(0)}` : ""}
        </span>
        <span className="shrink-0 font-mono tabular">
          {st.waiting_runs > 0
            ? `${st.running_runs} 运行 · ${st.waiting_runs} 待批`
            : `${st.running_runs || 0} 运行中`}
        </span>
      </div>

      <DialogFrame
        open={addOpen}
        title="注册本地 Git 工作区"
        eyebrow="workspace boundary"
        onClose={() => setAddOpen(false)}
        busy={adding}
        footer={
          <>
            <Button
              variant="ghost"
              onClick={() => setAddOpen(false)}
              disabled={adding}
            >
              取消
            </Button>
            <Button
              variant="primary"
              onClick={handleCreateProject}
              disabled={adding || !newPath.trim()}
            >
              注册工作区
            </Button>
          </>
        }
      >
        <form onSubmit={handleCreateProject} className="space-y-3">
          <div>
            <label className="mb-1 block text-[11.5px] text-[var(--muted-foreground)]">
              本地仓库绝对路径
            </label>
            <Input
              value={newPath}
              onChange={(e) => setNewPath(e.target.value)}
              placeholder="/Users/expo/ai-home/repos/my-repo"
              className="w-full font-mono"
              autoFocus
            />
          </div>
          <div>
            <label className="mb-1 block text-[11.5px] text-[var(--muted-foreground)]">
              工作区名称（可选，留空自动取目录名）
            </label>
            <Input
              value={newName}
              onChange={(e) => setNewName(e.target.value)}
              placeholder="my-repo"
              className="w-full"
            />
          </div>
          <p className="text-[11px] text-[var(--subtle-foreground)]">
            默认绑定 <code>Peer · claude</code> +{" "}
            <code>group/deepseek1214</code> 与独立 <code>worktree</code>{" "}
            分支隔离。
          </p>
        </form>
      </DialogFrame>
    </aside>
  );
}
