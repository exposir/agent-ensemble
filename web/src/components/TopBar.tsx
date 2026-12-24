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
  isTerminalStatus,
  resolveRootRun,
  statusLabel,
  statusTone,
} from "../lib/utils";
import {
  useEnsembleStore,
  type ViewMode,
} from "../store/use-ensemble-store";
import { useToastStore } from "../store/use-toast-store";
import { NovaSelect } from "./ui/NovaSelect";
import { Badge, Button, IconButton } from "./ui/primitives";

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
  const pushToast = useToastStore((s) => s.pushToast);

  const curRun = overview.runs.find((r) => r.id === selectedRunId);
  const curProj = overview.projects.find(
    (p) => p.id === (curRun ? curRun.project_id : selectedProjId),
  );

  const rootRun = useMemo(
    () => resolveRootRun(overview.runs, curRun),
    [curRun, overview.runs],
  );

  const teamPeers = useMemo(() => {
    const members = collectTeamRuns(overview.runs, curRun);
    return members.length > 1 ? members : [];
  }, [curRun, overview.runs]);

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
      pushToast(`已收口团队并归档 (${res.closed} 个节点)`, "green");
      onRefresh();
    } catch (err) {
      pushToast(`收口失败: ${(err as Error).message}`, "red");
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

  const totalTokens =
    (curRun?.input_tokens || 0) + (curRun?.output_tokens || 0);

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

      {/* Active Context Breadcrumb */}
      <div className="flex min-w-0 flex-1 items-center gap-2 pl-1">
        {curProj && (
          <span className="truncate text-[12px] text-[var(--subtle-foreground)]">
            {curProj.name}
          </span>
        )}
        {curRun && (
          <>
            <span className="text-[var(--border-strong)]">/</span>
            {teamPeers.length > 1 ? (
              <NovaSelect
                value={curRun.id}
                placement="bottom"
                icon={<Users className="h-3 w-3 text-[var(--purple)]" />}
                title="快速切换平级团队成员"
                options={teamPeers.map((m) => ({
                  value: m.id,
                  label: `${m.depth === 0 ? "Lead · " : ""}${m.label || m.id}`,
                  sub: `${statusLabel(m.status)} · ${m.turns?.length || 1} 轮`,
                }))}
                onChange={(id) => selectRun(id)}
              />
            ) : (
              <span className="truncate text-[12.5px] font-medium text-[var(--foreground)]">
                {curRun.label || curRun.id}
              </span>
            )}
            {curRun.mode === "team" && teamPeers.length <= 1 && (
              <Badge tone="purple">平级多智能体团队</Badge>
            )}
            <Badge tone={statusTone(curRun.status)}>
              {statusLabel(curRun.status)}
            </Badge>
            {curRun.status === "idle" && (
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
          </>
        )}
      </div>

      {/* Right Metrics & Actions */}
      <div className="ml-auto flex shrink-0 items-center gap-1.5">
        {curRun && (
          <div className="mr-2 hidden items-center gap-2 font-mono text-[11px] text-[var(--subtle-foreground)] tabular md:flex">
            {Array.isArray(curRun.turns) && curRun.turns.length > 1 && (
              <span>{curRun.turns.length} 轮</span>
            )}
            {curRun.duration_ms > 0 && <span>{fmtDur(curRun.duration_ms)}</span>}
            {totalTokens > 0 && <span>{fmtTok(totalTokens)}</span>}
            {curRun.cost_usd > 0 && (
              <span>${curRun.cost_usd.toFixed(2)}</span>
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
          {approvalMode === "auto" ? "Auto 审批" : "手动审批"}
        </Button>

        <Button
          variant="secondary"
          size="xs"
          onClick={() => startNewGoal()}
          title="新建自治任务"
        >
          <Plus className="h-3.5 w-3.5" />
          新建任务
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
