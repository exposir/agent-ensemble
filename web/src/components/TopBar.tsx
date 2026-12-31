// [INPUT]: 依赖 react、motion/react、lucide-react、../lib/api、../store/use-ensemble-store 与 ./ui/*
// [OUTPUT]: 导出 TopBar 顶部 macOS 原生风格窗口标题栏组件
// [POS]: web/src/components 的全局顶栏，集成工作台/拓扑图/看板三模态切换、队友快速切换、失败分片一键补跑、Auto 审批开关与主题控制
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useMemo } from "react";
import { motion } from "motion/react";
import {
  Bell,
  CheckCircle2,
  Kanban,
  Layers,
  MessageSquareText,
  Moon,
  Network,
  PanelRight,
  Plus,
  RotateCcw,
  Search,
  ShieldCheck,
  Sun,
  Users,
  XCircle,
  Zap,
} from "lucide-react";

import { api } from "../lib/api";
import {
  collectTeamRuns,
  fmtDur,
  fmtTok,
  isActivelyRunningStatus,
  isTerminalStatus,
  mergeRunScope,
  resolveRootRun,
  statusLabel,
  statusTone,
} from "../lib/utils";
import {
  useEnsembleStore,
  useSelectedRunFamily,
  type ViewMode,
} from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import { NovaSelect } from "./ui/NovaSelect";
import { Badge, Button, IconButton, LivePingDot } from "./ui/primitives";

export function TopBar({
  onToggleInspector,
  onOpenPalette,
  onRefresh,
}: {
  onToggleInspector: () => void;
  onOpenPalette: () => void;
  onRefresh: () => void;
}) {
  const overview = useEnsembleStore((s) => s.overview);
  const sseConnected = useEnsembleStore((s) => s.sseConnected);
  const viewMode = useEnsembleStore((s) => s.viewMode);
  const setViewMode = useEnsembleStore((s) => s.setViewMode);
  const selectedRunId = useEnsembleStore((s) => s.selectedRunId);
  const selectedProjId = useEnsembleStore((s) => s.selectedProjId);
  const inspectorOpen = useEnsembleStore((s) => s.inspectorOpen);
  const theme = useEnsembleStore((s) => s.theme);
  const toggleTheme = useEnsembleStore((s) => s.toggleTheme);
  const notifyEnabled = useEnsembleStore((s) => s.notifyEnabled);
  const setNotifyEnabled = useEnsembleStore((s) => s.setNotifyEnabled);
  const startNewGoal = useEnsembleStore((s) => s.startNewGoal);
  const selectRun = useEnsembleStore((s) => s.selectRun);
  const familyDetail = useSelectedRunFamily();
  const pushToast = useToastStore((s) => s.pushToast);

  const scopeRuns = useMemo(
    () => mergeRunScope(overview.runs, familyDetail),
    [overview.runs, familyDetail],
  );
  const curRun =
    scopeRuns.find((r) => r.id === selectedRunId) ||
    (overview.archived_runs || []).find((r) => r.id === selectedRunId);
  const curProj = overview.projects.find(
    (p) => p.id === (curRun ? curRun.project_id : selectedProjId),
  );

  const rootRun = useMemo(
    () => resolveRootRun(scopeRuns, curRun),
    [curRun, scopeRuns],
  );

  const teamPeers = useMemo(() => {
    const members = collectTeamRuns(scopeRuns, curRun);
    return members.length > 1 ? members : [];
  }, [curRun, scopeRuns]);

  const failedRunsCount = useMemo(() => {
    if (!curRun) return 0;
    if (teamPeers.length > 1) {
      const failedChildren = teamPeers.filter(
        (m) => m.depth > 0 && m.status === "failed",
      ).length;
      if (failedChildren > 0) return failedChildren;
      return rootRun?.status === "failed" ? 1 : 0;
    }
    return curRun.status === "failed" ? 1 : 0;
  }, [curRun, rootRun, teamPeers]);

  const handleToggleNotify = async () => {
    if (!("Notification" in window)) {
      pushToast("当前环境不支持浏览器 Notification API", "amber");
      return;
    }
    if (!notifyEnabled) {
      const perm =
        Notification.permission === "granted"
          ? "granted"
          : await Notification.requestPermission();
      if (perm !== "granted") {
        pushToast("未授予通知权限", "amber");
        return;
      }
      setNotifyEnabled(true);
      pushToast("已开启审批与异常通知", "green");
    } else {
      setNotifyEnabled(false);
      pushToast("已关闭桌面通知");
    }
  };

  const approvalMode = overview.approval_mode === "manual" ? "manual" : "auto";

  const handleToggleApprovalMode = async () => {
    const next = approvalMode === "auto" ? "manual" : "auto";
    try {
      await api.setApprovalMode(next);
      pushToast(
        next === "auto"
          ? "已切换为 Auto 审批模式（安全操作自动放行，红线自动拦截）"
          : "已切换为手动审批模式",
        next === "auto" ? "green" : "amber",
      );
      onRefresh();
    } catch (err) {
      pushToast(`切换审批模式失败: ${(err as Error).message}`, "red");
    }
  };

  const handleCloseTeam = async () => {
    if (!curRun) return;
    try {
      const res = await api.closeTeam(rootRun?.id || curRun.id);
      pushToast(`已收口团队 (${res.closed} 个节点)`, "green");
      onRefresh();
    } catch (err) {
      pushToast(`收口失败: ${(err as Error).message}`, "red");
    }
  };

  const handleRetryFailed = async () => {
    if (!curRun) return;
    try {
      const res = await api.retryFailedTeam(rootRun?.id || curRun.id);
      pushToast(
        `已断点续跑 ${res.retried} 个失败分片（已完成节点保持不动）`,
        "green",
      );
      onRefresh();
    } catch (err) {
      pushToast(`补跑失败分片出错: ${(err as Error).message}`, "red");
    }
  };

  const handleCancel = async () => {
    if (!curRun) return;
    try {
      await api.cancelRun(curRun.id);
      pushToast(`已终止任务 ${curRun.id}`, "amber");
      onRefresh();
    } catch (err) {
      pushToast(`取消失败: ${(err as Error).message}`, "red");
    }
  };

  const views: { id: ViewMode; label: string; icon: typeof MessageSquareText }[] =
    [
      { id: "workspace", label: "工作台", icon: MessageSquareText },
      { id: "topology", label: "拓扑图", icon: Network },
      { id: "board", label: "看板", icon: Kanban },
    ];

  const showFamilyMetrics = Boolean(
    curRun && curRun.depth === 0 && teamPeers.length > 1,
  );
  const activePeersCount = useMemo(() => {
    if (!curRun || curRun.depth !== 0 || teamPeers.length <= 1) return 0;
    return teamPeers.filter(
      (m) => m.depth > 0 && isActivelyRunningStatus(m.status),
    ).length;
  }, [curRun, teamPeers]);
  const awaitingApprovalPeer = useMemo(
    () =>
      Boolean(
        curRun &&
          curRun.depth === 0 &&
          teamPeers.some((m) => m.status === "waiting_approval"),
      ),
    [curRun, teamPeers],
  );
  const familyWaveActive = Boolean(
    curRun &&
      curRun.depth === 0 &&
      !isActivelyRunningStatus(curRun.status) &&
      curRun.status !== "waiting_approval" &&
      activePeersCount > 0,
  );
  const effectiveStatus = awaitingApprovalPeer
    ? "waiting_approval"
    : familyWaveActive
      ? "running"
      : curRun?.status;
  const effectiveStatusText = awaitingApprovalPeer
    ? "待审批"
    : familyWaveActive
      ? `运行中 (${activePeersCount})`
      : curRun
        ? statusLabel(curRun.status)
        : "";
  const totalTokens = showFamilyMetrics
    ? teamPeers.reduce(
        (sum, m) => sum + (m.input_tokens || 0) + (m.output_tokens || 0),
        0,
      )
    : (curRun?.input_tokens || 0) + (curRun?.output_tokens || 0);
  const displayCost = showFamilyMetrics
    ? teamPeers.reduce((sum, m) => sum + (m.cost_usd || 0), 0)
    : curRun?.cost_usd || 0;
  const workerCount = showFamilyMetrics
    ? teamPeers.filter((m) => m.depth > 0).length
    : 0;
  const rootOwnCost = curRun?.cost_usd || 0;
  const workerCost = Math.max(0, displayCost - rootOwnCost);
  const costTooltip = showFamilyMetrics
    ? `整队总计 $${displayCost.toFixed(2)}（${curRun?.mode === "swarm" ? "入口" : "组长"} $${rootOwnCost.toFixed(2)} + ${workerCount} 名成员 $${workerCost.toFixed(2)}）`
    : undefined;

  const projActivity = useMemo(() => {
    if (!curProj) return { running: 0, pending: 0 };
    let running = 0;
    let pending = 0;
    for (const r of overview.runs || []) {
      const ownerProjId = (resolveRootRun(overview.runs, r) || r).project_id;
      if (ownerProjId !== curProj.id) continue;
      if (isActivelyRunningStatus(r.status)) running++;
      else if (r.status === "pending") pending++;
    }
    return { running, pending };
  }, [curProj, overview.runs]);
  const globalRunningCount = overview.stats?.running_runs || 0;
  const globalPendingCount = overview.stats?.pending_runs || 0;

  return (
    <header className="nova-titlebar flex h-[43px] shrink-0 items-center gap-3 border-b border-[var(--border)] bg-[var(--surface)] px-3 select-none">
      {/* Brand + SSE indicator */}
      <div className="flex shrink-0 items-center gap-2">
        <div className="grid h-7 w-7 place-items-center rounded-[var(--radius-md)] border border-[var(--border-strong)] bg-[var(--surface-elevated)] text-[var(--foreground)]">
          <Layers className="h-3.5 w-3.5" />
        </div>
        <div className="flex items-center gap-1.5">
          <span className="text-[12.5px] font-semibold tracking-[-0.01em]">
            Agent Ensemble
          </span>
          <span
            title={sseConnected ? "实时事件流已连接" : "实时事件流重连中"}
            className={`h-1.5 w-1.5 rounded-full ${
              sseConnected ? "bg-[var(--green)]" : "bg-[var(--red)]"
            }`}
          />
        </div>
      </div>

      {/* View Switcher with Motion spring pill */}
      <div className="flex shrink-0 items-center rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--background)] p-0.5">
        {views.map((v) => {
          const Icon = v.icon;
          const active = viewMode === v.id;
          return (
            <button
              key={v.id}
              type="button"
              onClick={() => setViewMode(v.id)}
              className={`relative flex h-6 cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] px-2.5 text-[11.5px] font-medium transition-colors ${
                active
                  ? "text-[var(--foreground)]"
                  : "text-[var(--subtle-foreground)] hover:text-[var(--muted-foreground)]"
              }`}
            >
              {active && (
                <motion.span
                  layoutId="nova-view-pill"
                  transition={{ type: "spring", stiffness: 520, damping: 36 }}
                  className="absolute inset-0 rounded-[var(--radius-sm)] border border-[var(--border-strong)] bg-[var(--surface-elevated)]"
                />
              )}
              <Icon className="relative z-10 h-3.5 w-3.5" />
              <span className="relative z-10">{v.label}</span>
            </button>
          );
        })}
      </div>

      {/* Active Context Breadcrumb + single scoped status slot (only this region shrinks) */}
      <div className="flex min-w-0 flex-1 items-center gap-1.5 pl-1">
        {curRun ? (
          <>
            {curProj && (
              <>
                <span className="hidden max-w-[120px] truncate text-[12px] text-[var(--subtle-foreground)] 2xl:inline">
                  {curProj.name}
                </span>
                <span className="hidden shrink-0 text-[var(--border-strong)] 2xl:inline">/</span>
              </>
            )}
            {teamPeers.length > 1 ? (
              <NovaSelect
                value={curRun.id}
                placement="bottom"
                className="min-w-0 max-w-[168px] shrink"
                icon={<Users className="h-3 w-3 text-[var(--purple)]" />}
                title="快速切换平级团队成员"
                options={teamPeers.map((m) => ({
                  value: m.id,
                  label: `${m.depth === 0 ? (m.mode === "swarm" ? "蜂群 · " : "组长 · ") : ""}${m.label || m.id}`,
                  sub: `${statusLabel(m.status)} · ${m.turns?.length || 1} 轮`,
                }))}
                onChange={(id) => selectRun(id)}
              />
            ) : (
              <span className="min-w-0 truncate text-[12.5px] font-medium text-[var(--foreground)]">
                {curRun.label || curRun.id}
              </span>
            )}
            {curRun.mode === "swarm" && (
              <Badge tone="green" className="hidden xl:inline-flex">
                无组长蜂群
              </Badge>
            )}
            {(curRun.mode === "team" || curRun.mode === "chief") &&
              teamPeers.length <= 1 && (
                <Badge tone="purple" className="hidden xl:inline-flex">
                  组长会话
                </Badge>
              )}
            {effectiveStatus && (
              <span data-testid="topbar-status" className="inline-flex shrink-0">
                <Badge
                  tone={statusTone(effectiveStatus)}
                  title={
                    familyWaveActive
                      ? `入口待命中，${activePeersCount} 名子工蜂正在运行`
                      : undefined
                  }
                >
                  {isActivelyRunningStatus(effectiveStatus) && (
                    <LivePingDot tone="blue" />
                  )}
                  {effectiveStatusText}
                </Badge>
              </span>
            )}
          </>
        ) : curProj ? (
          <>
            <span
              data-testid="topbar-project-name"
              className="max-w-[180px] truncate text-[12.5px] font-medium text-[var(--foreground)]"
            >
              {curProj.name}
            </span>
            <span data-testid="topbar-status" className="inline-flex shrink-0">
              {projActivity.running > 0 ? (
                <Badge
                  tone="blue"
                  title={
                    projActivity.pending > 0
                      ? `${curProj.name} 当前 ${projActivity.running} 个 Agent 运行中，${projActivity.pending} 个排队中`
                      : `${curProj.name} 当前 ${projActivity.running} 个 Agent 运行中`
                  }
                >
                  <LivePingDot tone="blue" />
                  运行中 ({projActivity.running})
                </Badge>
              ) : projActivity.pending > 0 ? (
                <Badge
                  tone="amber"
                  title={`${curProj.name} 当前 ${projActivity.pending} 个任务排队中`}
                >
                  排队中 ({projActivity.pending})
                </Badge>
              ) : (
                <Badge tone="neutral" title={`${curProj.name} 当前空闲`}>
                  空闲
                </Badge>
              )}
            </span>
          </>
        ) : (
          <span data-testid="topbar-status" className="inline-flex shrink-0">
            {globalRunningCount > 0 ? (
              <Badge
                tone="blue"
                title={
                  globalPendingCount > 0
                    ? `全局 ${globalRunningCount} 个 Agent 运行中，${globalPendingCount} 个排队中`
                    : `全局 ${globalRunningCount} 个 Agent 运行中`
                }
              >
                <LivePingDot tone="blue" />
                运行中 ({globalRunningCount})
              </Badge>
            ) : globalPendingCount > 0 ? (
              <Badge
                tone="amber"
                title={`全局 ${globalPendingCount} 个任务排队中`}
              >
                排队中 ({globalPendingCount})
              </Badge>
            ) : (
              <Badge tone="neutral" title="当前无运行中的 Agent">
                空闲
              </Badge>
            )}
          </span>
        )}
      </div>

      {/* Run Controls — dedicated shrink-0 group so buttons never overflow onto right metrics */}
      {curRun &&
        !curRun.archived_at &&
        (failedRunsCount > 0 ||
          (curRun.depth === 0 && curRun.status === "idle" && !familyWaveActive) ||
          !isTerminalStatus(curRun.status)) && (
          <div
            data-testid="topbar-run-actions"
            className="flex shrink-0 items-center gap-1.5"
          >
            {failedRunsCount > 0 && (
              <Button
                variant="amber"
                size="xs"
                data-testid="topbar-retry-failed"
                title="仅原地热唤醒失败分片续跑，保留已完成队友产出"
                onClick={handleRetryFailed}
              >
                <RotateCcw className="h-3 w-3" />
                补跑失败 ({failedRunsCount})
              </Button>
            )}
            {curRun.depth === 0 && curRun.status === "idle" && !familyWaveActive && (
              <Button variant="emerald" size="xs" onClick={handleCloseTeam}>
                <CheckCircle2 className="h-3 w-3" />
                收口团队
              </Button>
            )}
            {!isTerminalStatus(curRun.status) && (
              <Button variant="danger" size="xs" onClick={handleCancel}>
                <XCircle className="h-3 w-3" />
                取消
              </Button>
            )}
          </div>
        )}

      {/* Right Metrics & Actions */}
      <div className="flex shrink-0 items-center gap-1.5">
        {curRun && (
          <div className="mr-1 hidden items-center gap-2 font-mono text-[11px] whitespace-nowrap text-[var(--subtle-foreground)] tabular lg:flex">
            {Array.isArray(curRun.turns) && curRun.turns.length > 1 && (
              <span className="hidden 2xl:inline">{curRun.turns.length} 轮</span>
            )}
            {curRun.duration_ms > 0 && (
              <span className="hidden 2xl:inline">{fmtDur(curRun.duration_ms)}</span>
            )}
            {totalTokens > 0 && (
              <span
                data-testid="topbar-tokens"
                title={costTooltip}
                className="hidden xl:inline"
              >
                {fmtTok(totalTokens)}
              </span>
            )}
            {displayCost > 0 && (
              <span data-testid="topbar-cost" title={costTooltip}>
                {showFamilyMetrics ? `整队 $${displayCost.toFixed(2)}` : `$${displayCost.toFixed(2)}`}
              </span>
            )}
          </div>
        )}

        <Button
          variant="ghost"
          size="xs"
          onClick={onOpenPalette}
          title="全局命令面板 (⌘K)"
          className="border border-[var(--border)] bg-[var(--background)] px-2 text-[var(--subtle-foreground)] hover:text-[var(--foreground)]"
        >
          <Search className="h-3 w-3" />
          <span className="hidden font-mono text-[10px] sm:inline">⌘K</span>
        </Button>

        <Button
          variant={approvalMode === "auto" ? "emerald" : "amber"}
          size="xs"
          onClick={handleToggleApprovalMode}
          title={
            approvalMode === "auto"
              ? "Auto 审批模式：安全操作自动放行，push/主分支/发布红线自动拦截（点击切手动）"
              : "手动审批模式（点击切回 Auto 模式）"
          }
        >
          {approvalMode === "auto" ? (
            <Zap className="h-3 w-3" />
          ) : (
            <ShieldCheck className="h-3 w-3" />
          )}
          {approvalMode === "auto" ? (
            <>
              Auto<span className="hidden xl:inline"> 审批</span>
            </>
          ) : (
            <>
              手动<span className="hidden xl:inline">审批</span>
            </>
          )}
        </Button>

        <Button
          variant="secondary"
          size="xs"
          onClick={() => startNewGoal()}
          title="在当前工作区开启新会话（自带独立组长与隔离分支）"
        >
          <Plus className="h-3.5 w-3.5" />
          <span>
            新建<span className="hidden xl:inline">会话</span>
          </span>
        </Button>

        <IconButton
          label="审批与异常通知"
          size="sm"
          active={notifyEnabled}
          onClick={handleToggleNotify}
        >
          <Bell className="h-3.5 w-3.5" />
        </IconButton>

        <IconButton
          label={theme === "dark" ? "切换浅色主题" : "切换深色主题"}
          size="sm"
          onClick={toggleTheme}
        >
          {theme === "dark" ? (
            <Sun className="h-3.5 w-3.5" />
          ) : (
            <Moon className="h-3.5 w-3.5" />
          )}
        </IconButton>

        {viewMode === "workspace" && (
          <IconButton
            label="切换右侧检查器"
            size="sm"
            active={inspectorOpen}
            onClick={onToggleInspector}
          >
            <PanelRight className="h-3.5 w-3.5" />
          </IconButton>
        )}
      </div>
    </header>
  );
}
