// [INPUT]: 依赖 react、react-dom、motion/react、lucide-react、../lib/api 与 ../store/use-ensemble-store
// [OUTPUT]: 导出 CommandPalette 全局命令面板（⌘K）组件
// [POS]: web/src/components 的键盘优先检索与动作派发浮层，支持秒级跳转工作区、会话、视图模式与审批开关，结果列表收口横向溢流
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import React, { useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { AnimatePresence, motion } from "motion/react";
import {
  CheckCircle2,
  FolderGit2,
  Kanban,
  Keyboard,
  MessageSquareText,
  Moon,
  Network,
  PanelRight,
  Plus,
  Search,
  Sun,
  Terminal,
  Zap,
} from "lucide-react";

import { api } from "../lib/api";
import { cn, runRootGoal, statusLabel } from "../lib/utils";
import { useEnsembleStore } from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import { StatusDot } from "./ui/primitives";

interface PaletteItem {
  id: string;
  group: "快捷操作" | "任务会话" | "工作区";
  title: string;
  subtitle?: string;
  shortcut?: string;
  icon: React.ReactNode;
  run: () => void;
}

export function CommandPalette({
  open,
  onClose,
  onToggleInspector,
  onOpenShortcuts,
  onRefresh,
}: {
  open: boolean;
  onClose: () => void;
  onToggleInspector: () => void;
  onOpenShortcuts: () => void;
  onRefresh: () => void;
}) {
  const [query, setQuery] = useState("");
  const [activeIdx, setActiveIdx] = useState(0);
  const inputRef = useRef<HTMLInputElement | null>(null);

  const overview = useEnsembleStore((s) => s.overview);
  const theme = useEnsembleStore((s) => s.theme);
  const toggleTheme = useEnsembleStore((s) => s.toggleTheme);
  const viewMode = useEnsembleStore((s) => s.viewMode);
  const setViewMode = useEnsembleStore((s) => s.setViewMode);
  const selectedRunId = useEnsembleStore((s) => s.selectedRunId);
  const selectRun = useEnsembleStore((s) => s.selectRun);
  const selectProject = useEnsembleStore((s) => s.selectProject);
  const startNewGoal = useEnsembleStore((s) => s.startNewGoal);
  const pushToast = useToastStore((s) => s.pushToast);

  useEffect(() => {
    if (!open) return;
    setQuery("");
    setActiveIdx(0);
    requestAnimationFrame(() => inputRef.current?.focus());
  }, [open]);

  const curRun = useMemo(
    () => overview.runs.find((r) => r.id === selectedRunId) || null,
    [overview.runs, selectedRunId],
  );

  const allItems = useMemo<PaletteItem[]>(() => {
    const approvalMode =
      overview.approval_mode === "manual" ? "manual" : "auto";
    const items: PaletteItem[] = [
      {
        id: "act-new",
        group: "快捷操作",
        title: "新建自治任务",
        subtitle: "在当前工作区发起新的 Team 或 Solo 任务",
        shortcut: "⌘N",
        icon: <Plus className="h-3.5 w-3.5" />,
        run: () => startNewGoal(),
      },
      {
        id: "act-view-topo",
        group: "快捷操作",
        title: "切换到多智能体无限拓扑图画布",
        subtitle: "查看 Lead 派生关系、队友点对点质询通信弧与共享任务池汇聚图",
        shortcut: "⌘2",
        icon: <Network className="h-3.5 w-3.5 text-[var(--blue)]" />,
        run: () => setViewMode("topology"),
      },
      {
        id: "act-view",
        group: "快捷操作",
        title:
          viewMode === "board"
            ? "切换到三栏对话工作台视图"
            : "切换到四列看板视图",
        shortcut: viewMode === "board" ? "⌘1" : "⌘3",
        icon:
          viewMode === "board" ? (
            <MessageSquareText className="h-3.5 w-3.5" />
          ) : (
            <Kanban className="h-3.5 w-3.5" />
          ),
        run: () =>
          setViewMode(viewMode === "board" ? "workspace" : "board"),
      },
      {
        id: "act-approval",
        group: "快捷操作",
        title:
          approvalMode === "auto"
            ? "切换审批模式 → 手动审批"
            : "切换审批模式 → Auto 自动审批",
        subtitle: "Auto 模式安全动作自动放行，红线自动拦截",
        icon: <Zap className="h-3.5 w-3.5 text-[var(--green)]" />,
        run: () => {
          const next = approvalMode === "auto" ? "manual" : "auto";
          void api
            .setApprovalMode(next)
            .then(() => {
              pushToast(
                next === "auto" ? "已切回 Auto 审批模式" : "已切换为手动审批模式",
                next === "auto" ? "green" : "amber",
              );
              onRefresh();
            })
            .catch((err) =>
              pushToast(`切换失败: ${(err as Error).message}`, "red"),
            );
        },
      },
      {
        id: "act-theme",
        group: "快捷操作",
        title: theme === "dark" ? "切换浅色主题 (Light)" : "切换深色主题 (Dark)",
        shortcut: "⌘⇧L",
        icon:
          theme === "dark" ? (
            <Sun className="h-3.5 w-3.5" />
          ) : (
            <Moon className="h-3.5 w-3.5" />
          ),
        run: () => toggleTheme(),
      },
      {
        id: "act-inspector",
        group: "快捷操作",
        title: "展开 / 收起右侧检查器",
        shortcut: "⌘I",
        icon: <PanelRight className="h-3.5 w-3.5" />,
        run: () => onToggleInspector(),
      },
      {
        id: "act-shortcuts",
        group: "快捷操作",
        title: "查看键盘快捷键速查",
        shortcut: "⌘/",
        icon: <Keyboard className="h-3.5 w-3.5" />,
        run: () => onOpenShortcuts(),
      },
    ];

    if (curRun && curRun.status === "idle") {
      items.splice(1, 0, {
        id: "act-close-team",
        group: "快捷操作",
        title: `收口并归档当前团队 (${curRun.label || curRun.id})`,
        icon: <CheckCircle2 className="h-3.5 w-3.5 text-[var(--green)]" />,
        run: () => {
          void api
            .closeTeam(curRun.parent_run_id || curRun.id)
            .then((res) => {
              pushToast(`已收口团队 (${res.closed} 个节点)`, "green");
              onRefresh();
            })
            .catch((err) =>
              pushToast(`收口失败: ${(err as Error).message}`, "red"),
            );
        },
      });
    }

    const projMap = new Map(overview.projects.map((p) => [p.id, p.name]));

    for (const r of overview.runs.slice(0, 30)) {
      const pName = projMap.get(r.project_id) || r.project_id;
      items.push({
        id: `run-${r.id}`,
        group: "任务会话",
        title: r.label ? `${r.label} · ${runRootGoal(r)}` : runRootGoal(r),
        subtitle: `${pName} · ${statusLabel(r.status)} · ${r.id}`,
        icon: <StatusDot status={r.status} />,
        run: () => selectRun(r.id),
      });
    }

    for (const p of overview.projects) {
      items.push({
        id: `proj-${p.id}`,
        group: "工作区",
        title: p.name,
        subtitle: p.path,
        icon: <FolderGit2 className="h-3.5 w-3.5 text-[var(--muted-foreground)]" />,
        run: () => {
          selectProject(p.id);
          setViewMode("workspace");
        },
      });
    }

    return items;
  }, [
    curRun,
    onOpenShortcuts,
    onRefresh,
    onToggleInspector,
    overview.approval_mode,
    overview.projects,
    overview.runs,
    pushToast,
    selectProject,
    selectRun,
    setViewMode,
    startNewGoal,
    theme,
    toggleTheme,
    viewMode,
  ]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return allItems.slice(0, 18);
    return allItems
      .filter(
        (it) =>
          it.title.toLowerCase().includes(q) ||
          (it.subtitle || "").toLowerCase().includes(q) ||
          it.group.toLowerCase().includes(q),
      )
      .slice(0, 24);
  }, [allItems, query]);

  useEffect(() => {
    setActiveIdx(0);
  }, [query]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        onClose();
      } else if (e.key === "ArrowDown") {
        e.preventDefault();
        setActiveIdx((i) =>
          filtered.length > 0 ? (i + 1) % filtered.length : 0,
        );
      } else if (e.key === "ArrowUp") {
        e.preventDefault();
        setActiveIdx((i) =>
          filtered.length > 0 ? (i - 1 + filtered.length) % filtered.length : 0,
        );
      } else if (e.key === "Enter") {
        e.preventDefault();
        const picked = filtered[activeIdx];
        if (picked) {
          onClose();
          picked.run();
        }
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [activeIdx, filtered, onClose, open]);

  return createPortal(
    <AnimatePresence>
      {open && (
        <motion.div
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={{ opacity: 0 }}
          transition={{ duration: 0.12 }}
          className="fixed inset-0 z-[90] flex items-start justify-center bg-black/55 px-4 pt-[13vh] backdrop-blur-[2px]"
          onMouseDown={(e) => {
            if (e.currentTarget === e.target) onClose();
          }}
        >
          <motion.div
            initial={{ opacity: 0, y: -8, scale: 0.98 }}
            animate={{ opacity: 1, y: 0, scale: 1 }}
            exit={{ opacity: 0, y: -6, scale: 0.985 }}
            transition={{ duration: 0.14 }}
            role="dialog"
            aria-modal="true"
            aria-label="命令面板"
            className="w-full max-w-[560px] overflow-hidden rounded-[var(--radius-xl)] border border-[var(--border-strong)] bg-[var(--surface-elevated)] shadow-[0_24px_80px_rgba(0,0,0,0.55)]"
          >
            <div className="flex h-11 items-center gap-2.5 border-b border-[var(--border)] px-3.5">
              <Search className="h-4 w-4 shrink-0 text-[var(--subtle-foreground)]" />
              <input
                ref={inputRef}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="搜索工作区、任务会话或快捷指令..."
                className="min-w-0 flex-1 bg-transparent text-[13px] text-[var(--foreground)] outline-none placeholder:text-[var(--subtle-foreground)]"
              />
              <kbd className="rounded-[4px] border border-[var(--border)] bg-[var(--surface)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--subtle-foreground)]">
                ESC
              </kbd>
            </div>

            <div className="max-h-[380px] overflow-x-hidden overflow-y-auto p-1.5">
              {filtered.length === 0 ? (
                <div className="flex h-24 items-center justify-center gap-2 text-[12px] text-[var(--subtle-foreground)]">
                  <Terminal className="h-4 w-4 opacity-60" />
                  没有匹配的工作区、任务或命令
                </div>
              ) : (
                filtered.map((item, idx) => {
                  const prevGroup = idx > 0 ? filtered[idx - 1].group : null;
                  const active = idx === activeIdx;
                  return (
                    <React.Fragment key={item.id}>
                      {item.group !== prevGroup && (
                        <div className="px-2.5 pt-2 pb-1 text-[9.5px] font-semibold uppercase tracking-[0.11em] text-[var(--subtle-foreground)]">
                          {item.group}
                        </div>
                      )}
                      <button
                        type="button"
                        onMouseEnter={() => setActiveIdx(idx)}
                        onClick={() => {
                          onClose();
                          item.run();
                        }}
                        className={cn(
                          "flex w-full cursor-pointer items-center gap-2.5 rounded-[var(--radius-md)] px-2.5 py-2 text-left transition-colors",
                          active
                            ? "bg-[var(--surface-active)] text-[var(--foreground)]"
                            : "text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)]",
                        )}
                      >
                        <span className="grid h-5 w-5 shrink-0 place-items-center">
                          {item.icon}
                        </span>
                        <div className="min-w-0 flex-1">
                          <div className="truncate text-[12.5px] font-medium">
                            {item.title}
                          </div>
                          {item.subtitle && (
                            <div className="truncate font-mono text-[10.5px] text-[var(--subtle-foreground)]">
                              {item.subtitle}
                            </div>
                          )}
                        </div>
                        {item.shortcut && (
                          <kbd className="shrink-0 rounded-[4px] border border-[var(--border)] bg-[var(--surface)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--subtle-foreground)]">
                            {item.shortcut}
                          </kbd>
                        )}
                      </button>
                    </React.Fragment>
                  );
                })
              )}
            </div>
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>,
    document.body,
  );
}
