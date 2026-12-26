// [INPUT]: 依赖 react、motion/react、lucide-react、../lib/api、../lib/utils、../store/use-ensemble-store 及 ./ApprovalCard、./AutopilotPanel、./ui/*
// [OUTPUT]: 导出 RightInspector 右侧多页签检视栏组件（团队进展拓扑树 / 巡航 Autopilot / 共享黑板 / STATE.md 编辑器），兼容归档家族完整成员与历史黑板注入
// [POS]: web/src/components 的三栏工作台右侧治理面板，支撑跨会话黑板过滤、零 Token 信号巡航配置与持久记忆文件读写，页签纵向滚动区收口横向溢流
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import React, { useEffect, useMemo, useState } from "react";
import { motion } from "motion/react";
import {
  CheckCircle2,
  Clock,
  FileText,
  ListChecks,
  MessageSquareMore,
  Pause,
  Play,
  Radar,
  Save,
  Search,
  Send,
} from "lucide-react";

import { api } from "../lib/api";
import {
  cn,
  collectTeamRuns,
  isTerminalStatus,
  mergeRunScope,
  relTime,
  runRootGoal,
  statusLabel,
  statusTone,
} from "../lib/utils";
import {
  useEnsembleStore,
  useSelectedRunFamily,
  type InspectorTab,
} from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import type { Post } from "../types";
import { ApprovalCard } from "./ApprovalCard";
import { AutopilotPanel } from "./AutopilotPanel";
import {
  Badge,
  Button,
  Input,
  MicroLabel,
  StatusDot,
  Textarea,
} from "./ui/primitives";

export function RightInspector({ onRefresh }: { onRefresh: () => void }) {
  const overview = useEnsembleStore((s) => s.overview);
  const rightTab = useEnsembleStore((s) => s.rightTab);
  const setRightTab = useEnsembleStore((s) => s.setRightTab);
  const selectedRunId = useEnsembleStore((s) => s.selectedRunId);
  const selectedProjId = useEnsembleStore((s) => s.selectedProjId);
  const selectRun = useEnsembleStore((s) => s.selectRun);
  const boardFilter = useEnsembleStore((s) => s.boardFilter);
  const setBoardFilter = useEnsembleStore((s) => s.setBoardFilter);
  const familyDetail = useSelectedRunFamily();
  const pushToast = useToastStore((s) => s.pushToast);

  // Blackboard compose form
  const [postBody, setPostBody] = useState("");
  const [postTag, setPostTag] = useState("");
  const [postRef, setPostRef] = useState("");
  const [posting, setPosting] = useState(false);

  // STATE.md editor state
  const [statePath, setStatePath] = useState("");
  const [stateContent, setStateContent] = useState("");
  const [savedContent, setSavedContent] = useState("");
  const [savingState, setSavingState] = useState(false);

  const curRun = useMemo(() => {
    const fromActive = overview.runs.find((r) => r.id === selectedRunId);
    if (fromActive) return fromActive;
    const fromArchived = (overview.archived_runs || []).find(
      (r) => r.id === selectedRunId,
    );
    if (fromArchived) {
      if (familyDetail?.run?.id === fromArchived.id) return familyDetail.run;
      return fromArchived;
    }
    if (familyDetail) {
      if (familyDetail.run?.id === selectedRunId) return familyDetail.run;
      const member = familyDetail.family_runs.find(
        (r) => r.id === selectedRunId,
      );
      if (member) return member;
    }
    return null;
  }, [overview.runs, overview.archived_runs, familyDetail, selectedRunId]);

  const curProj = useMemo(
    () =>
      overview.projects.find(
        (p) => p.id === (curRun ? curRun.project_id : selectedProjId),
      ) ||
      overview.projects[0] ||
      null,
    [curRun, overview.projects, selectedProjId],
  );

  const scopeRuns = useMemo(
    () => mergeRunScope(overview.runs, familyDetail),
    [overview.runs, familyDetail],
  );
  const scopePosts = familyDetail ? familyDetail.posts : overview.posts;
  const scopeTasks = familyDetail ? familyDetail.tasks : overview.tasks;

  const runLabelMap = useMemo(() => {
    const m = new Map<string, string>();
    for (const r of scopeRuns) m.set(r.id, r.label || r.id);
    return m;
  }, [scopeRuns]);

  const pendingApprovals = useMemo(
    () => (overview.approvals || []).filter((a) => a.status === "pending"),
    [overview.approvals],
  );

  // Load STATE.md whenever active workspace changes and tab is state
  useEffect(() => {
    if (!curProj?.name) return;
    let cancelled = false;
    api
      .getStateFile(curProj.name)
      .then((res) => {
        if (!cancelled) {
          setStatePath(res.path || "");
          setStateContent(res.content || "");
          setSavedContent(res.content || "");
        }
      })
      .catch(() => {
        // ignore
      });
    return () => {
      cancelled = true;
    };
  }, [curProj?.name]);

  const isStateDirty = stateContent !== savedContent;

  const handleSaveState = async () => {
    if (!curProj || savingState) return;
    setSavingState(true);
    try {
      await api.saveStateFile(curProj.name, stateContent);
      setSavedContent(stateContent);
      pushToast(`已保存 ${curProj.name} STATE.md`, "green");
    } catch (err) {
      pushToast(`保存失败: ${(err as Error).message}`, "red");
    } finally {
      setSavingState(false);
    }
  };

  const handlePublishPost = async (e: React.FormEvent) => {
    e.preventDefault();
    const body = postBody.trim();
    if (!body || posting) return;
    setPosting(true);
    try {
      await api.postBoard({
        project_id: curProj?.id,
        tag: postTag.trim() || undefined,
        ref: postRef.trim() || undefined,
        body,
      });
      setPostBody("");
      setPostTag("");
      setPostRef("");
      pushToast("已发布至共享黑板", "green");
      onRefresh();
    } catch (err) {
      pushToast(`发布失败: ${(err as Error).message}`, "red");
    } finally {
      setPosting(false);
    }
  };

  const handleTriggerSchedule = async (id: string, action: "run" | "toggle") => {
    try {
      await api.triggerSchedule(id, action);
      pushToast(
        action === "run" ? "已触发定时巡检任务" : "已切换定时任务开关",
        "green",
      );
      onRefresh();
    } catch (err) {
      pushToast(`操作失败: ${(err as Error).message}`, "red");
    }
  };

  // Execution steps for current run family (recursive across arbitrary team depth)
  const familySteps = useMemo(
    () => collectTeamRuns(scopeRuns, curRun),
    [curRun, scopeRuns],
  );

  const doneSteps = familySteps.filter((s) => s.status === "done").length;
  const pct =
    familySteps.length > 0
      ? Math.round((doneSteps / familySteps.length) * 100)
      : 0;

  // Filtered Blackboard posts
  const filteredPosts = useMemo(() => {
    const q = boardFilter.trim().toLowerCase();
    return (scopePosts || []).filter((p) => {
      if (!q) return true;
      return (
        (p.body || "").toLowerCase().includes(q) ||
        (p.tag || "").toLowerCase().includes(q) ||
        (p.channel || "").toLowerCase().includes(q) ||
        (p.kind || "").toLowerCase().includes(q) ||
        (runLabelMap.get(p.from_run) || p.from_run).toLowerCase().includes(q)
      );
    });
  }, [boardFilter, scopePosts, runLabelMap]);

  const workspaceSchedules = useMemo(() => {
    const all = overview.schedules || [];
    if (!curProj) return all;
    const scoped = all.filter((s) => s.project_id === curProj.id);
    return scoped.length > 0 ? scoped : all;
  }, [curProj, overview.schedules]);

  const enabledSchedulesCount = useMemo(
    () => workspaceSchedules.filter((s) => s.enabled).length,
    [workspaceSchedules],
  );

  const tabs: {
    id: InspectorTab;
    label: string;
    icon: typeof ListChecks;
    badge?: number;
  }[] = [
    {
      id: "progress",
      label: "进展",
      icon: ListChecks,
      badge: pendingApprovals.length || undefined,
    },
    {
      id: "autopilot",
      label: "巡航",
      icon: Radar,
      badge: enabledSchedulesCount || undefined,
    },
    {
      id: "board",
      label: "黑板",
      icon: MessageSquareMore,
      badge: scopePosts.length || undefined,
    },
    { id: "state", label: "STATE.md", icon: FileText },
  ];

  const renderKindTone = (kind?: Post["kind"]) => {
    switch (kind) {
      case "decision":
        return { tone: "green" as const, label: "自治决策" };
      case "broadcast":
        return { tone: "blue" as const, label: "全队广播" };
      case "message":
        return { tone: "blue" as const, label: "直连邮件" };
      case "critique":
        return { tone: "amber" as const, label: "质询" };
      case "rebuttal":
        return { tone: "purple" as const, label: "回应" };
      case "finding":
      case "hypothesis":
        return { tone: "blue" as const, label: "实证发现" };
      default:
        return { tone: "neutral" as const, label: "记录" };
    }
  };

  return (
    <aside className="flex h-full min-w-0 flex-col bg-[var(--surface)]">
      {/* Tab Header */}
      <div className="flex h-10 shrink-0 items-center gap-1 border-b border-[var(--border)] px-2.5 select-none">
        {tabs.map((tab) => {
          const Icon = tab.icon;
          const active = rightTab === tab.id;
          return (
            <button
              key={tab.id}
              type="button"
              onClick={() => setRightTab(tab.id)}
              className={cn(
                "relative flex h-7 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] px-2.5 text-[11.5px] font-medium transition-colors",
                active
                  ? "text-[var(--foreground)]"
                  : "text-[var(--subtle-foreground)] hover:text-[var(--muted-foreground)]",
              )}
            >
              {active && (
                <motion.span
                  layoutId="nova-inspector-tab"
                  transition={{ type: "spring", stiffness: 520, damping: 36 }}
                  className="absolute inset-0 rounded-[var(--radius-md)] border border-[var(--border-strong)] bg-[var(--surface-elevated)]"
                />
              )}
              <Icon className="relative z-10 h-3.5 w-3.5" />
              <span className="relative z-10">{tab.label}</span>
              {tab.badge !== undefined && (
                <span
                  className={cn(
                    "relative z-10 rounded-full px-1.5 font-mono text-[10px] tabular",
                    tab.id === "progress"
                      ? "bg-[var(--amber-bg)] text-[var(--amber)]"
                      : "bg-[var(--surface-active)] text-[var(--subtle-foreground)]",
                  )}
                >
                  {tab.badge}
                </span>
              )}
            </button>
          );
        })}
      </div>

      {/* Tab Body */}
      <div className="flex-1 overflow-x-hidden overflow-y-auto p-3">
        {rightTab === "progress" && (
          <div className="space-y-4">
            {/* Family Topology Tree Card */}
            <section className="rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface-elevated)] p-3">
              <div className="mb-2 flex items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <MicroLabel>当前任务拓扑</MicroLabel>
                  {curRun?.archived_at && (
                    <Badge tone="neutral">已归档 · 只读</Badge>
                  )}
                  {familySteps.length > 0 && (
                    <span className="font-mono text-[10.5px] text-[var(--subtle-foreground)] tabular">
                      {doneSteps}/{familySteps.length} · {pct}%
                    </span>
                  )}
                </div>
              </div>

              {familySteps.length === 0 ? (
                <p className="text-[12px] text-[var(--subtle-foreground)]">
                  选择左侧任务查看主控与派生队友拓扑。
                </p>
              ) : (
                <>
                  <div className="mb-2.5 h-1.5 w-full overflow-hidden rounded-full bg-[var(--background)]">
                    <div
                      style={{ width: `${pct}%` }}
                      className="h-full rounded-full bg-[var(--green)] transition-all duration-300"
                    />
                  </div>
                  <div className="space-y-1">
                    {familySteps.map((s) => {
                      const active = s.id === selectedRunId;
                      const isLead = s.depth === 0;
                      const mailCnt = (scopePosts || []).filter(
                        (p) =>
                          p.kind !== "decision" &&
                          (p.from_run === s.id || p.to_run === s.id),
                      ).length;
                      const ownedTask = (scopeTasks || []).find(
                        (t) => t.owner_run_id === s.id,
                      );
                      return (
                        <button
                          key={s.id}
                          type="button"
                          style={{
                            paddingLeft: `${8 + Math.min(2, s.depth) * 14}px`,
                          }}
                          onClick={() => selectRun(s.id)}
                          className={cn(
                            "flex w-full cursor-pointer items-start gap-2 rounded-[var(--radius-md)] py-1.5 pr-2 text-left text-[12px] transition-colors",
                            active
                              ? "bg-[var(--surface-active)] text-[var(--foreground)]"
                              : "text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)]",
                          )}
                        >
                          {!isLead && (
                            <span className="mt-0.5 shrink-0 font-mono text-[11px] text-[var(--subtle-foreground)]">
                              └─
                            </span>
                          )}
                          <StatusDot status={s.status} className="mt-1.5" />
                          <div className="min-w-0 flex-1">
                            <div className="flex items-center justify-between gap-1.5">
                              <span className="truncate font-medium">
                                {isLead
                                  ? `Lead · ${s.label || s.id}`
                                  : s.label || s.id}
                              </span>
                              <div className="flex shrink-0 items-center gap-1">
                                {mailCnt > 0 && (
                                  <span className="rounded bg-[var(--purple-bg)] px-1 font-mono text-[9.5px] text-[var(--purple)] tabular">
                                    ⇄{mailCnt}
                                  </span>
                                )}
                                <Badge tone={statusTone(s.status)}>
                                  {statusLabel(s.status)}
                                </Badge>
                              </div>
                            </div>
                            <p className="mt-0.5 line-clamp-1 text-[10.5px] text-[var(--subtle-foreground)]">
                              {ownedTask
                                ? `📋 ${ownedTask.title}`
                                : runRootGoal(s)}
                            </p>
                          </div>
                        </button>
                      );
                    })}
                  </div>
                </>
              )}
            </section>

            {/* Approval Queue */}
            <section className="space-y-2">
              <div className="flex items-center justify-between px-0.5">
                <MicroLabel>
                  {overview.approval_mode === "manual"
                    ? "手动审批门禁"
                    : "Auto 审批审计"}
                </MicroLabel>
                <Badge
                  tone={
                    pendingApprovals.length > 0
                      ? "amber"
                      : overview.approval_mode === "manual"
                        ? "neutral"
                        : "green"
                  }
                  mono
                >
                  {pendingApprovals.length > 0
                    ? `${pendingApprovals.length} 待处理`
                    : overview.approval_mode === "manual"
                      ? "手动模式"
                      : "Auto 自动判定"}
                </Badge>
              </div>
              {overview.approvals.length === 0 ? (
                <div className="rounded-[var(--radius-lg)] border border-dashed border-[var(--border)] p-4 text-center text-[11.5px] text-[var(--subtle-foreground)]">
                  Auto 审批模式已开启：常规操作自动放行，git push / 主分支变更 / 发布等红线自动拦截留痕
                </div>
              ) : (
                overview.approvals
                  .slice(0, 12)
                  .map((apr) => (
                    <ApprovalCard
                      key={apr.id}
                      approval={apr}
                      compact
                      onDecided={onRefresh}
                    />
                  ))
              )}
            </section>
          </div>
        )}

        {rightTab === "autopilot" && (
          <AutopilotPanel
            project={curProj}
            schedules={workspaceSchedules}
            onRefresh={onRefresh}
          />
        )}

        {rightTab === "board" && (
          <div className="space-y-3">
            {/* Search */}
            <div className="relative flex items-center">
              <Search className="pointer-events-none absolute left-2.5 h-3.5 w-3.5 text-[var(--subtle-foreground)]" />
              <Input
                value={boardFilter}
                onChange={(e) => setBoardFilter(e.target.value)}
                placeholder="筛选黑板观点、决策或 #tag..."
                className="w-full pl-8"
              />
            </div>

            {/* Publish Form */}
            <form
              onSubmit={handlePublishPost}
              className="space-y-2 rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface-elevated)] p-2.5"
            >
              <Textarea
                rows={2}
                value={postBody}
                onChange={(e) => setPostBody(e.target.value)}
                placeholder="向团队共享黑板写入人工约束或事实线索..."
                className="w-full resize-none text-[12px]"
              />
              <div className="flex items-center gap-1.5">
                <Input
                  value={postTag}
                  onChange={(e) => setPostTag(e.target.value)}
                  placeholder="#tag"
                  className="w-20 font-mono text-[11px]"
                />
                <Input
                  value={postRef}
                  onChange={(e) => setPostRef(e.target.value)}
                  placeholder="file:line / sha"
                  className="min-w-0 flex-1 font-mono text-[11px]"
                />
                <Button
                  type="submit"
                  variant="primary"
                  size="sm"
                  disabled={posting || !postBody.trim()}
                >
                  <Send className="h-3 w-3" />
                  发布
                </Button>
              </div>
            </form>

            {/* Posts Feed */}
            <div className="space-y-2">
              {filteredPosts.map((p) => {
                const kt = renderKindTone(p.kind);
                const fromName = runLabelMap.get(p.from_run) || p.from_run;
                const toName = p.to_run
                  ? runLabelMap.get(p.to_run) || p.to_run
                  : "";
                return (
                  <article
                    key={p.seq}
                    className={cn(
                      "rounded-[var(--radius-lg)] border bg-[var(--surface-elevated)] p-2.5",
                      p.kind === "decision"
                        ? "border-[var(--green-border)]"
                        : "border-[var(--border)]",
                    )}
                  >
                    <div className="mb-1.5 flex flex-wrap items-center gap-1.5 text-[10.5px] text-[var(--subtle-foreground)]">
                      <Badge tone={kt.tone}>{kt.label}</Badge>
                      <span className="truncate font-mono text-[var(--muted-foreground)]">
                        {fromName}
                        {toName ? ` → ${toName}` : ""}
                      </span>
                      {p.tag && (
                        <Badge tone="neutral" mono>
                          #{p.tag}
                        </Badge>
                      )}
                      <span className="ml-auto shrink-0 font-mono tabular">
                        #{p.seq} · {relTime(p.created_at)}
                      </span>
                    </div>
                    <div className="whitespace-pre-wrap break-words text-[12px] leading-relaxed text-[var(--foreground)]">
                      {p.body}
                    </div>
                    {p.ref && (
                      <div className="mt-1.5 truncate font-mono text-[10.5px] text-[var(--subtle-foreground)]">
                        ref: {p.ref}
                      </div>
                    )}
                  </article>
                );
              })}
            </div>
          </div>
        )}

        {rightTab === "state" && (
          <div className="space-y-4">
            {/* STATE.md Editor Card */}
            <section className="rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface-elevated)] p-3">
              <div className="mb-2 flex items-center justify-between gap-2">
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <span className="truncate text-[12.5px] font-semibold">
                      {curProj?.name || "workspace"}
                    </span>
                    {isStateDirty && (
                      <Badge tone="amber">未保存</Badge>
                    )}
                  </div>
                  <div
                    title={statePath}
                    className="truncate font-mono text-[10.5px] text-[var(--subtle-foreground)]"
                  >
                    {statePath || "~/.ensemble/projects/.../STATE.md"}
                  </div>
                </div>

                <Button
                  variant={isStateDirty ? "emerald" : "secondary"}
                  size="sm"
                  disabled={savingState || !curProj}
                  onClick={handleSaveState}
                >
                  <Save className="h-3.5 w-3.5" />
                  保存
                </Button>
              </div>

              <Textarea
                rows={13}
                value={stateContent}
                onChange={(e) => setStateContent(e.target.value)}
                onKeyDown={(e) => {
                  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
                    e.preventDefault();
                    void handleSaveState();
                  }
                }}
                placeholder="# Shared Workspace State..."
                className="w-full resize-y bg-[var(--code-bg)] font-mono text-[11.5px] leading-relaxed text-[var(--code-fg)]"
              />
            </section>

            {/* Recurring Schedules */}
            <section className="space-y-2">
              <div className="flex items-center justify-between px-0.5">
                <MicroLabel>定时巡检心跳</MicroLabel>
                <Badge tone="neutral" mono>
                  {workspaceSchedules.length}
                </Badge>
              </div>

              {workspaceSchedules.length === 0 ? (
                <div className="rounded-[var(--radius-lg)] border border-dashed border-[var(--border)] p-3 text-center text-[11.5px] text-[var(--subtle-foreground)]">
                  暂无定时巡检（可通过{" "}
                  <code>ensemble schedule add</code> 创建）
                </div>
              ) : (
                workspaceSchedules.map((sc) => (
                  <div
                    key={sc.id}
                    className="rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface-elevated)] p-3"
                  >
                    <div className="mb-1 flex items-center justify-between gap-2">
                      <div className="flex min-w-0 items-center gap-1.5">
                        <StatusDot
                          status={sc.enabled ? "done" : "cancelled"}
                        />
                        <span className="truncate text-[12px] font-semibold">
                          {sc.name}
                        </span>
                      </div>
                      <span className="inline-flex shrink-0 items-center gap-1 font-mono text-[10.5px] text-[var(--subtle-foreground)] tabular">
                        <Clock className="h-3 w-3" />
                        every {sc.interval_sec}s
                      </span>
                    </div>
                    <p className="mb-2.5 line-clamp-2 text-[11.5px] text-[var(--muted-foreground)]">
                      {sc.goal}
                    </p>
                    <div className="flex items-center gap-1.5">
                      <Button
                        variant="secondary"
                        size="xs"
                        onClick={() => handleTriggerSchedule(sc.id, "run")}
                      >
                        <Play className="h-3 w-3" />
                        立即运行
                      </Button>
                      <Button
                        variant="ghost"
                        size="xs"
                        onClick={() => handleTriggerSchedule(sc.id, "toggle")}
                      >
                        <Pause className="h-3 w-3" />
                        {sc.enabled ? "暂停" : "启用"}
                      </Button>
                    </div>
                  </div>
                ))
              )}
            </section>
          </div>
        )}
      </div>
    </aside>
  );
}
