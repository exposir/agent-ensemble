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
  FolderPlus,
  GripVertical,
  Pin,
  Search,
  X,
} from "lucide-react";

import { api } from "../lib/api";
import {
  cn,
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

function SortableWorkspaceItem({
  project,
  color,
  runs,
  pinned,
  collapsed,
  selectedProjId,
  selectedRunId,
  onSelectProject,
  onToggleCollapse,
  onTogglePin,
  onSelectRun,
}: {
  project: Project;
  color: string;
  runs: Run[];
  pinned: boolean;
  collapsed: boolean;
  selectedProjId: string | null;
  selectedRunId: string | null;
  onSelectProject: () => void;
  onToggleCollapse: () => void;
  onTogglePin: () => void;
  onSelectRun: (id: string) => void;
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

  // Group parent runs followed immediately by their child runs
  const orderedRuns = useMemo(() => {
    const roots = runs.filter((r) => !r.parent_run_id);
    const byParent: Record<string, Run[]> = {};
    for (const r of runs) {
      if (r.parent_run_id) {
        (byParent[r.parent_run_id] ||= []).push(r);
      }
    }
    const out: Run[] = [];
    for (const rt of roots) {
      out.push(rt);
      for (const c of byParent[rt.id] || []) out.push(c);
    }
    for (const r of runs) {
      if (!out.includes(r)) out.push(r);
    }
    return out;
  }, [runs]);

  const hasRuns = orderedRuns.length > 0;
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
        {/* Drag Handle */}
        <button
          type="button"
          {...attributes}
          {...listeners}
          title="拖拽调整工作区顺序"
          className="grid h-5 w-4 shrink-0 cursor-grab place-items-center text-[var(--subtle-foreground)] opacity-0 transition-opacity group-hover:opacity-100 active:cursor-grabbing"
        >
          <GripVertical className="h-3 w-3" />
        </button>

        {/* Project Badge + Name */}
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
        </button>

        {/* Pin Button */}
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
            {orderedRuns.map((r) => {
              const baseGoal = runRootGoal(r);
              const turnCnt =
                Array.isArray(r.turns) && r.turns.length > 1
                  ? ` (${r.turns.length}轮)`
                  : "";
              const title =
                (r.label ? `${r.label} · ${baseGoal}` : baseGoal) + turnCnt;
              const active = selectedRunId === r.id;
              return (
                <button
                  key={r.id}
                  type="button"
                  onClick={() => onSelectRun(r.id)}
                  className={cn(
                    "flex h-7 w-full cursor-pointer items-center gap-2 rounded-[var(--radius-md)] px-2 text-left text-[12px] transition-all active:scale-[0.985]",
                    r.depth > 0 && "pl-5 text-[11.5px]",
                    active
                      ? "bg-[var(--surface-active)] font-medium text-[var(--foreground)]"
                      : "text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]",
                  )}
                >
                  <StatusDot status={r.status} />
                  <span className="min-w-0 flex-1 truncate">{title}</span>
                  <span className="shrink-0 font-mono text-[10.5px] text-[var(--subtle-foreground)] tabular">
                    {relTime(r.updated_at || r.created_at)}
                  </span>
                </button>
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
  const togglePin = useEnsembleStore((s) => s.togglePinProject);
  const setProjectOrder = useEnsembleStore((s) => s.setProjectOrder);
  const toggleCollapse = useEnsembleStore((s) => s.toggleCollapseProject);
  const pushToast = useToastStore((s) => s.pushToast);

  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
  );

  const pendingApprovals = useMemo(
    () => (overview.approvals || []).filter((a) => a.status === "pending"),
    [overview.approvals],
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
    const runs = overview.runs || [];
    return sortedProjects
      .map((proj, idx) => {
        const nameMatch = !q || proj.name.toLowerCase().includes(q);
        const pRuns = runs.filter(
          (r) =>
            r.project_id === proj.id &&
            (!q ||
              nameMatch ||
              runRootGoal(r).toLowerCase().includes(q) ||
              (r.goal || "").toLowerCase().includes(q) ||
              (r.label || "").toLowerCase().includes(q)),
        );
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
      {/* Search Bar */}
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

      {/* Scrollable Workspace & Run List */}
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
          <IconButton
            label="添加本地 Git 工作区"
            size="xs"
            onClick={() => setAddOpen(true)}
          >
            <FolderPlus className="h-3.5 w-3.5" />
          </IconButton>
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
                pinned={pinnedIds.includes(project.id)}
                collapsed={Boolean(collapsed[project.id])}
                selectedProjId={selectedProjId}
                selectedRunId={selectedRunId}
                onSelectProject={() => selectProject(project.id)}
                onToggleCollapse={() => toggleCollapse(project.id)}
                onTogglePin={() => togglePin(project.id)}
                onSelectRun={(id) => selectRun(id)}
              />
            ))}
          </SortableContext>
        </DndContext>
      </div>

      {/* Footer Telemetry */}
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

      {/* Add Workspace Modal */}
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
