// [INPUT]: 依赖 react、motion/react、@dnd-kit/*、lucide-react、../lib/api、../lib/run-display、../store/use-ensemble-store 与 ./ui/*
// [OUTPUT]: 导出 LeftSidebar 左侧工作区、可折叠团队会话树与持久化/自动展开的已归档会话折叠区导航栏组件
// [POS]: web/src/components 的主导航边栏，支持工作区置顶/拖拽排序、历史子智能体折叠、软归档与恢复、全文过滤匹配与预算计量栏，纵向滚动区收口横向溢流
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useEffect, useMemo, useRef, useState } from "react";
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
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import {
  Archive,
  ArchiveRestore,
  ChevronDown,
  ChevronRight,
  EyeOff,
  FolderPlus,
  GitBranch,
  Pencil,
  Search,
  X,
} from "lucide-react";

import { api } from "../lib/api";
import { runDisplayTitle } from "../lib/run-display";
import {
  cn,
  relTime,
  resolveRootRun,
  runRootGoal,
  WORKSPACE_COLORS,
} from "../lib/utils";
import { useEnsembleStore } from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import type { Run } from "../types";
import { DialogFrame } from "./ui/dialogs";
import {
  Badge,
  Button,
  IconButton,
  Input,
  MicroLabel,
  StatusDot,
} from "./ui/primitives";
import {
  SortableWorkspaceItem,
  formatRunRowTitle,
} from "./WorkspaceSidebarItem";

function runFamilyContains(
  runs: Run[],
  selectedRunId: string | null,
  rootId: string,
): boolean {
  if (!selectedRunId) return false;
  if (selectedRunId === rootId) return true;
  const byId = new Map(runs.map((r) => [r.id, r]));
  let cur = byId.get(selectedRunId);
  for (let hop = 0; hop < 8 && cur?.parent_run_id; hop += 1) {
    if (cur.parent_run_id === rootId) return true;
    cur = byId.get(cur.parent_run_id);
  }
  return false;
}

export function LeftSidebar({ onRefresh }: { onRefresh: () => void }) {
  const [addOpen, setAddOpen] = useState(false);
  const [newPath, setNewPath] = useState("");
  const [newName, setNewName] = useState("");
  const [adding, setAdding] = useState(false);
  const [busyRunId, setBusyRunId] = useState<string | null>(null);
  const [renamingRunId, setRenamingRunId] = useState<string | null>(null);
  const [runMenu, setRunMenu] = useState<{
    root: Run;
    canArchive: boolean;
    x: number;
    y: number;
  } | null>(null);
  const runMenuRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (!runMenu) return;
    const onPointerDown = (e: Event) => {
      if (runMenuRef.current?.contains(e.target as Node)) return;
      setRunMenu(null);
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setRunMenu(null);
    };
    const onClose = () => setRunMenu(null);
    window.addEventListener("pointerdown", onPointerDown, true);
    window.addEventListener("keydown", onKeyDown);
    window.addEventListener("scroll", onClose, true);
    window.addEventListener("resize", onClose);
    return () => {
      window.removeEventListener("pointerdown", onPointerDown, true);
      window.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("scroll", onClose, true);
      window.removeEventListener("resize", onClose);
    };
  }, [runMenu]);

  const overview = useEnsembleStore((s) => s.overview);
  const archivedOpen = useEnsembleStore((s) => s.archivedOpen);
  const setArchivedOpen = useEnsembleStore((s) => s.setArchivedOpen);
  const searchQuery = useEnsembleStore((s) => s.searchQuery);
  const setSearchQuery = useEnsembleStore((s) => s.setSearchQuery);
  const selectedProjId = useEnsembleStore((s) => s.selectedProjId);
  const selectedRunId = useEnsembleStore((s) => s.selectedRunId);
  const selectProject = useEnsembleStore((s) => s.selectProject);
  const selectRun = useEnsembleStore((s) => s.selectRun);
  const setViewMode = useEnsembleStore((s) => s.setViewMode);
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

  const activeRuns = useMemo(
    () => (overview.runs || []).filter((r) => !r.archived_at),
    [overview.runs],
  );

  const archivedRuns = useMemo(
    () =>
      (overview.archived_runs || []).filter(
        (r) => r.depth === 0 && !r.parent_run_id,
      ),
    [overview.archived_runs],
  );

  const isSelectedArchived = useMemo(
    () =>
      Boolean(
        selectedRunId && archivedRuns.some((r) => r.id === selectedRunId),
      ),
    [archivedRuns, selectedRunId],
  );

  useEffect(() => {
    if (isSelectedArchived) {
      setArchivedOpen(true);
    }
  }, [isSelectedArchived, selectedRunId, setArchivedOpen]);

  const q = searchQuery.trim().toLowerCase();

  const filteredArchivedRuns = useMemo(() => {
    if (!q) return archivedRuns;
    const projectNames = new Map(
      (overview.projects || []).map((p) => [p.id, p.name.toLowerCase()]),
    );
    return archivedRuns.filter((r) => {
      const title = formatRunRowTitle(r).toLowerCase();
      const goal = (r.goal || "").toLowerCase();
      const id = r.id.toLowerCase();
      const label = (r.label || "").toLowerCase();
      const project = projectNames.get(r.project_id) || "";
      return (
        title.includes(q) ||
        goal.includes(q) ||
        id.includes(q) ||
        label.includes(q) ||
        project.includes(q)
      );
    });
  }, [archivedRuns, overview.projects, q]);

  const archivedCount = Math.max(
    overview.stats?.archived_runs || 0,
    archivedRuns.length,
  );

  const hasAnySubagents = useMemo(
    () => activeRuns.some((r) => Boolean(r.parent_run_id)),
    [activeRuns],
  );

  const projNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const p of overview.projects || []) map.set(p.id, p.name);
    return map;
  }, [overview.projects]);

  // Bucket every active run by its family root's project_id so cross-repo subagents
  // stay nested under their initiating root workspace rather than turning into ghost roots.
  const runsByRootProject = useMemo(() => {
    const map = new Map<string, Run[]>();
    for (const r of activeRuns) {
      const root = resolveRootRun(activeRuns, r) || r;
      const bucket = map.get(root.project_id);
      if (bucket) bucket.push(r);
      else map.set(root.project_id, [r]);
    }
    return map;
  }, [activeRuns]);

  const sortedProjects = useMemo(() => {
    const projs = [...(overview.projects || [])];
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

      const aHas = (runsByRootProject.get(a.id)?.length || 0) > 0 ? 1 : 0;
      const bHas = (runsByRootProject.get(b.id)?.length || 0) > 0 ? 1 : 0;
      if (aHas !== bHas) return bHas - aHas;
      return a.name.localeCompare(b.name);
    });
    return projs;
  }, [overview.projects, runsByRootProject, pinnedIds, projectOrder]);

  const visibleEntries = useMemo(() => {
    const allRuns = activeRuns;
    const runById = new Map<string, Run>();
    for (const r of allRuns) runById.set(r.id, r);

    return sortedProjects
      .map((proj, idx) => {
        const nameMatch = !q || proj.name.toLowerCase().includes(q);
        const projRuns = runsByRootProject.get(proj.id) || [];
        let pRuns = projRuns;
        if (q && !nameMatch) {
          const matchedIds = new Set<string>();
          for (const r of projRuns) {
            const memberProjName = (
              projNameById.get(r.project_id) || ""
            ).toLowerCase();
            const hit =
              runRootGoal(r).toLowerCase().includes(q) ||
              (r.goal || "").toLowerCase().includes(q) ||
              (r.label || "").toLowerCase().includes(q) ||
              r.id.toLowerCase().includes(q) ||
              memberProjName.includes(q);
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
  }, [activeRuns, projNameById, q, runsByRootProject, sortedProjects]);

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

  const handleArchiveRun = async (root: Run) => {
    if (busyRunId) return;
    setBusyRunId(root.id);
    try {
      await api.archiveRun(root.id, true);
      pushToast(
        `已归档会话「${runDisplayTitle(root).slice(0, 24)}」`,
        "green",
      );
      if (runFamilyContains(activeRuns, selectedRunId, root.id)) {
        const next = activeRuns.find(
          (r) => !r.parent_run_id && r.id !== root.id,
        );
        if (next) selectRun(next.id);
        else selectRun(null);
      }
      await onRefresh();
    } catch (err) {
      pushToast(`归档失败: ${(err as Error).message}`, "red");
    } finally {
      setBusyRunId(null);
    }
  };

  const handleCommitRenameRun = async (root: Run, label: string) => {
    setRenamingRunId(null);
    try {
      await api.renameRun(root.id, label);
      pushToast("已重命名会话", "green");
      onRefresh();
    } catch (err) {
      pushToast(`重命名失败: ${(err as Error).message}`, "red");
    }
  };

  const handleRestoreRun = async (root: Run, e: React.MouseEvent) => {
    e.stopPropagation();
    if (busyRunId) return;
    setBusyRunId(root.id);
    try {
      await api.archiveRun(root.id, false);
      pushToast(
        `已恢复会话「${runDisplayTitle(root).slice(0, 24)}」`,
        "green",
      );
      await onRefresh();
    } catch (err) {
      pushToast(`恢复失败: ${(err as Error).message}`, "red");
    } finally {
      setBusyRunId(null);
    }
  };

  const openArchivedRun = (root: Run) => {
    selectRun(root.id);
    setViewMode("workspace");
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

      <div className="flex-1 overflow-x-hidden overflow-y-auto px-2 pb-3">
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
                projectNamesById={projNameById}
                autopilotCount={
                  (overview.schedules || []).filter(
                    (s) => s.project_id === project.id && s.enabled,
                  ).length
                }
                pinned={pinnedIds.includes(project.id)}
                collapsed={Boolean(collapsed[project.id])}
                hideSubagents={hideSubagents}
                expandedRunTeams={expandedRunTeams}
                selectedProjId={selectedProjId}
                selectedRunId={selectedRunId}
                archivingId={busyRunId}
                renamingRunId={renamingRunId}
                onSelectProject={() => selectProject(project.id)}
                onToggleCollapse={() => toggleCollapse(project.id)}
                onTogglePin={() => togglePin(project.id)}
                onSelectRun={(id) => selectRun(id)}
                onSetTeamExpanded={setRunTeamExpanded}
                onArchiveRun={(root) => void handleArchiveRun(root)}
                onStartRenameRun={(root) => {
                  setRunMenu(null);
                  setRenamingRunId(root.id);
                }}
                onCancelRenameRun={() => setRenamingRunId(null)}
                onCommitRenameRun={handleCommitRenameRun}
                onOpenRunContextMenu={(root, canArchive, pos) =>
                  setRunMenu({ root, canArchive, x: pos.x, y: pos.y })
                }
              />
            ))}
          </SortableContext>
        </DndContext>
      </div>

      {archivedCount > 0 && (
        <div
          data-testid="archived-runs-section"
          className="shrink-0 border-t border-[var(--border)] bg-[var(--surface)] px-2 py-1.5"
        >
          <button
            type="button"
            data-testid="archived-runs-toggle"
            onClick={() => setArchivedOpen(!archivedOpen)}
            className="flex h-6 w-full cursor-pointer items-center justify-between rounded-[var(--radius-md)] px-1.5 text-[11px] font-medium text-[var(--subtle-foreground)] transition-colors hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
          >
            <span className="inline-flex items-center gap-1.5">
              <Archive className="h-3 w-3" />
              已归档 ({archivedCount})
              {q && (
                <span
                  data-testid="archived-match-count"
                  className="font-normal text-[var(--subtle-foreground)]"
                >
                  匹配 {filteredArchivedRuns.length}
                </span>
              )}
            </span>
            {archivedOpen ? (
              <ChevronDown className="h-3 w-3" />
            ) : (
              <ChevronRight className="h-3 w-3" />
            )}
          </button>
          <AnimatePresence initial={false}>
            {archivedOpen && (
              <motion.div
                initial={{ height: 0, opacity: 0 }}
                animate={{ height: "auto", opacity: 1 }}
                exit={{ height: 0, opacity: 0 }}
                transition={{ duration: 0.13 }}
                className="overflow-hidden"
              >
                <div
                  data-testid="archived-runs-list"
                  className="mt-1 max-h-[168px] space-y-0.5 overflow-x-hidden overflow-y-auto"
                >
                  {filteredArchivedRuns.length === 0 ? (
                    <p className="px-2 py-1 text-[10.5px] text-[var(--subtle-foreground)]">
                      {archivedRuns.length === 0
                        ? "正在加载已归档会话…"
                        : `无匹配「${searchQuery.trim()}」的已归档会话`}
                    </p>
                  ) : (
                    filteredArchivedRuns.map((root) => {
                      const active = selectedRunId === root.id;
                      return (
                        <div
                          key={root.id}
                          data-testid={`archived-run-${root.id}`}
                          className={cn(
                            "flex h-7 items-center gap-1 rounded-[var(--radius-md)] pr-1 pl-1.5 text-[11.5px] transition-colors",
                            active
                              ? "bg-[var(--surface-active)] text-[var(--foreground)]"
                              : "text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)]",
                          )}
                        >
                          <button
                            type="button"
                            onClick={() => openArchivedRun(root)}
                            className="flex min-w-0 flex-1 cursor-pointer items-center gap-1.5 text-left"
                          >
                            <StatusDot status={root.status} />
                            <span className="min-w-0 flex-1 truncate">
                              {formatRunRowTitle(root)}
                            </span>
                          </button>
                          <span className="shrink-0 font-mono text-[10px] text-[var(--subtle-foreground)] tabular">
                            {relTime(
                              root.archived_at ||
                                root.updated_at ||
                                root.created_at,
                            )}
                          </span>
                          <button
                            type="button"
                            title="恢复会话"
                            aria-label={`恢复会话 ${root.id}`}
                            data-testid={`restore-run-${root.id}`}
                            disabled={busyRunId === root.id}
                            onClick={(e) => void handleRestoreRun(root, e)}
                            className="grid h-5 w-5 shrink-0 cursor-pointer place-items-center rounded text-[var(--subtle-foreground)] transition-colors hover:bg-[var(--surface-elevated)] hover:text-[var(--green)] disabled:cursor-not-allowed disabled:opacity-40"
                          >
                            <ArchiveRestore className="h-3 w-3" />
                          </button>
                        </div>
                      );
                    })
                  )}
                </div>
              </motion.div>
            )}
          </AnimatePresence>
        </div>
      )}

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
            默认绑定 <code>Peer · agy</code> +{" "}
            <code>gemini-4-neon-high</code> 与独立 <code>worktree</code>{" "}
            分支隔离。
          </p>
        </form>
      </DialogFrame>
      {runMenu && (
        <div
          ref={runMenuRef}
          role="menu"
          data-testid="sidebar-run-context-menu"
          style={{
            left: Math.max(
              8,
              Math.min(
                runMenu.x,
                (typeof window !== "undefined" ? window.innerWidth : 1200) - 156,
              ),
            ),
            top: Math.max(
              8,
              Math.min(
                runMenu.y,
                (typeof window !== "undefined" ? window.innerHeight : 800) - 88,
              ),
            ),
          }}
          className="fixed z-50 min-w-[140px] rounded-[var(--radius-md)] border border-[var(--border-strong)] bg-[var(--surface-elevated)] p-1 shadow-[var(--shadow-popover)]"
        >
          <button
            type="button"
            role="menuitem"
            data-testid="context-menu-rename"
            onClick={() => {
              const target = runMenu.root;
              setRunMenu(null);
              setRenamingRunId(target.id);
            }}
            className="flex w-full cursor-pointer items-center gap-2 rounded-[var(--radius-sm)] px-2 py-1.5 text-left text-[12px] text-[var(--foreground)] transition-colors hover:bg-[var(--surface-hover)]"
          >
            <Pencil className="h-3.5 w-3.5 text-[var(--muted-foreground)]" />
            <span>重命名</span>
          </button>
          {runMenu.canArchive && (
            <button
              type="button"
              role="menuitem"
              data-testid="context-menu-archive"
              onClick={() => {
                const target = runMenu.root;
                setRunMenu(null);
                void handleArchiveRun(target);
              }}
              className="flex w-full cursor-pointer items-center gap-2 rounded-[var(--radius-sm)] px-2 py-1.5 text-left text-[12px] text-[var(--foreground)] transition-colors hover:bg-[var(--surface-hover)]"
            >
              <Archive className="h-3.5 w-3.5 text-[var(--muted-foreground)]" />
              <span>归档</span>
            </button>
          )}
        </div>
      )}
    </aside>
  );
}
