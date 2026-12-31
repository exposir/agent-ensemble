import type { PluginTheme } from "@getpaseo/plugin";
import type { PluginScreenProps } from "@getpaseo/plugin/client";
import { Icon, ScrollView, TextInput } from "@getpaseo/plugin/client/ui";
import React, { useCallback, useEffect, useMemo, useState } from "react";
import { ActivityIndicator, Pressable, Text, View } from "react-native";
import type { Approval, Project, Run } from "../shared/contracts";
import {
  extractRunConclusion,
  formatConsoleActivitySummary,
  formatRelativeTime,
  formatRunDisplayTitle,
  formatTokensCompact,
  formatUsd,
  getRememberedConsolePrefs,
  groupRunFamilies,
  isActiveStatus,
  normalizeProjectFilter,
  rememberConsoleListScope,
  rememberConsoleProjectFilter,
  rememberConsoleSelectedRunId,
  resolveFamilyStatus,
  runDisplayAgent,
  runDisplayModel,
  sortProjectsByActivity,
  stripSwarmGoalBoilerplate,
  type RunFamilyGroup,
  type RunListScope,
} from "../shared/helpers";
import { stripMarkdownToPlain } from "../shared/markdown";
import { NewRunForm } from "./new-run-form";
import { RunDetail } from "./run-detail";
import { ChoiceChip, ConsoleButton, MetaChip, PluginErrorBoundary, StatusBadge, modeLabel, monoFontFamily, textSize } from "./ui-kit";
import { useEnsembleActions, useEnsembleOverview } from "./use-ensemble";

export interface EnsembleConsoleProps {
  theme: PluginTheme;
  compact: boolean;
  initialRunId?: string | null;
  initialProjectId?: string | null;
  lockedProjectId?: string | null;
  workspaceProjectId?: string | null;
  onUnlockProject?: () => void;
  onRelockProject?: () => void;
  openSettings?: () => void;
}

export interface EnsembleConsoleScreenProps extends PluginScreenProps {
  openSettings?: () => void;
}

export function EnsembleConsoleScreen({ theme, layout, params, openSettings }: EnsembleConsoleScreenProps) {
  return (
    <PluginErrorBoundary theme={theme} resetKey={params.runId ?? params.projectId ?? null} title="Agent Ensemble 控制台异常">
      <EnsembleConsole
        theme={theme}
        compact={layout.compact}
        initialRunId={params.runId ?? null}
        initialProjectId={params.projectId ?? null}
        openSettings={openSettings}
      />
    </PluginErrorBoundary>
  );
}

type CompactTab = "runs" | "detail" | "new";

export function EnsembleConsole({
  theme,
  compact,
  initialRunId,
  initialProjectId,
  lockedProjectId,
  workspaceProjectId,
  onUnlockProject,
  onRelockProject,
  openSettings,
}: EnsembleConsoleProps) {
  const [selectedRunId, setSelectedRunId] = useState<string | null>(
    () => initialRunId ?? getRememberedConsolePrefs().selectedRunId,
  );
  const [projectFilter, setProjectFilter] = useState<string>(
    () => lockedProjectId ?? initialProjectId ?? getRememberedConsolePrefs().projectFilter,
  );
  const [listScope, setListScope] = useState<RunListScope>(() => getRememberedConsolePrefs().listScope);
  const [searchQuery, setSearchQuery] = useState("");
  const [compactTab, setCompactTab] = useState<CompactTab>(initialRunId ? "detail" : "runs");
  const [desktopPane, setDesktopPane] = useState<"detail" | "new">("detail");

  const { overview, online, baseUrl, error, isLoading, isFetching, liveHeadlines, refresh } =
    useEnsembleOverview(selectedRunId);
  const { startDaemon, setApprovalMode, decideApproval } = useEnsembleActions();

  useEffect(() => {
    if (!initialRunId) return;
    setSelectedRunId(rememberConsoleSelectedRunId(initialRunId));
    setCompactTab("detail");
    setDesktopPane("detail");
  }, [initialRunId]);

  useEffect(() => {
    if (lockedProjectId) {
      setProjectFilter(lockedProjectId);
      return;
    }
    if (initialProjectId) {
      setProjectFilter(rememberConsoleProjectFilter(initialProjectId));
    }
  }, [lockedProjectId, initialProjectId]);

  const projects = overview?.projects ?? [];
  const runs = overview?.runs ?? [];
  const archivedRuns = overview?.archived_runs ?? [];

  useEffect(() => {
    if (lockedProjectId || !overview) return;
    const valid = normalizeProjectFilter(projectFilter, overview.projects);
    if (valid !== projectFilter) {
      setProjectFilter(rememberConsoleProjectFilter(valid));
    }
  }, [lockedProjectId, overview, projectFilter]);

  const projectNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const p of projects) map.set(p.id, p.name);
    return map;
  }, [projects]);

  const approvals = useMemo<Approval[]>(
    () => (overview ? overview.approvals.filter((a) => a.status === "pending") : []),
    [overview],
  );
  const effectiveFilter = lockedProjectId ? lockedProjectId : projectFilter;
  const totalSpend = overview?.stats.total_spend_usd ?? 0;
  const approvalMode = overview?.approval_mode === "manual" ? "manual" : "auto";
  const lockedProject = lockedProjectId ? projects.find((p) => p.id === lockedProjectId) ?? null : null;

  const activeGroups = useMemo(
    () => groupRunFamilies(runs, effectiveFilter === "all" ? null : effectiveFilter),
    [runs, effectiveFilter],
  );
  const headerActivityLabel = useMemo(() => formatConsoleActivitySummary(activeGroups), [activeGroups]);
  const archivedGroups = useMemo(
    () => groupRunFamilies(archivedRuns, effectiveFilter === "all" ? null : effectiveFilter),
    [archivedRuns, effectiveFilter],
  );
  const groups = useMemo(() => {
    const base =
      listScope === "archived"
        ? archivedGroups
        : listScope === "active"
          ? activeGroups.filter((g) => g.activeCount > 0)
          : activeGroups;
    const q = searchQuery.trim().toLowerCase();
    if (!q) return base;
    return base.filter((g) => {
      const conclusion = extractRunConclusion(g.root);
      const displayTitle = formatRunDisplayTitle(g.root);
      const childHay = g.children
        .map((c) => `${c.id} ${c.label || ""} ${projectNameById.get(c.project_id) || ""}`)
        .join(" ");
      const hay = `${g.root.id} ${displayTitle} ${g.root.goal || ""} ${g.root.label || ""} ${conclusion} ${childHay}`.toLowerCase();
      return hay.includes(q);
    });
  }, [listScope, activeGroups, archivedGroups, searchQuery, projectNameById]);

  const handleListScopeChange = useCallback((next: RunListScope) => {
    setListScope(rememberConsoleListScope(next));
  }, []);

  const handleFilterChange = useCallback((next: string) => {
    setProjectFilter(rememberConsoleProjectFilter(next));
  }, []);

  const selectRun = useCallback(
    (runId: string) => {
      setSelectedRunId(rememberConsoleSelectedRunId(runId));
      if (compact) setCompactTab("detail");
      else setDesktopPane("detail");
    },
    [compact],
  );

  const openNew = useCallback(() => {
    if (compact) setCompactTab("new");
    else setDesktopPane("new");
  }, [compact]);

  const handleCreated = useCallback(
    (run: Run) => {
      setSelectedRunId(rememberConsoleSelectedRunId(run.id));
      if (compact) setCompactTab("detail");
      else setDesktopPane("detail");
      void refresh();
    },
    [compact, refresh],
  );

  const setApprovalModeMutate = setApprovalMode.mutateAsync;
  const startDaemonMutate = startDaemon.mutateAsync;
  const decideApprovalMutate = decideApproval.mutateAsync;

  const toggleApprovalMode = useCallback(() => {
    const next = approvalMode === "auto" ? "manual" : "auto";
    void setApprovalModeMutate({ mode: next }).catch(() => {});
  }, [approvalMode, setApprovalModeMutate]);

  const startDaemonNow = useCallback(() => {
    void startDaemonMutate().catch(() => {});
  }, [startDaemonMutate]);

  const decide = useCallback(
    (approvalId: string, decision: "approved" | "rejected") => {
      void decideApprovalMutate({ id: approvalId, decision }).catch(() => {});
    },
    [decideApprovalMutate],
  );

  const pad = compact ? 12 : 16;
  const defaultNewProjectId =
    lockedProjectId ?? (effectiveFilter !== "all" ? effectiveFilter : initialProjectId ?? null);

  const detailNode = selectedRunId ? (
    <PluginErrorBoundary
      theme={theme}
      resetKey={selectedRunId}
      title="会话详情渲染异常"
      onBack={compact ? () => setCompactTab("runs") : undefined}
    >
      <RunDetail
        key={selectedRunId}
        theme={theme}
        runId={selectedRunId}
        compact={compact}
        liveHeadlines={liveHeadlines}
        approvals={overview?.approvals}
        onBack={compact ? () => setCompactTab("runs") : undefined}
      />
    </PluginErrorBoundary>
  ) : (
    <EmptyDetail theme={theme} compact={compact} onNew={openNew} />
  );

  const newFormNode = (
    <NewRunForm
      theme={theme}
      compact={compact}
      projects={projects}
      runs={runs}
      defaultProjectId={defaultNewProjectId}
      onCreated={handleCreated}
      onCancel={compact ? undefined : () => setDesktopPane("detail")}
    />
  );

  const listNode = (
    <RunList
      theme={theme}
      compact={compact}
      projects={projects}
      runs={runs}
      groups={groups}
      allCount={activeGroups.length}
      runningGroupCount={activeGroups.filter((g) => g.activeCount > 0).length}
      archivedCount={archivedGroups.length}
      listScope={listScope}
      searchQuery={searchQuery}
      filter={effectiveFilter}
      lockedProjectId={lockedProjectId ?? null}
      selectedRunId={selectedRunId}
      liveHeadlines={liveHeadlines}
      onListScopeChange={handleListScopeChange}
      onSearchChange={setSearchQuery}
      onFilterChange={handleFilterChange}
      onSelectRun={selectRun}
    />
  );

  const hideCompactChrome = compact && compactTab === "detail" && Boolean(selectedRunId);

  return (
    <View style={{ flex: 1, backgroundColor: theme.colors.surface0 }}>
      {!hideCompactChrome ? (
        <View
          style={{
            flexDirection: "row",
            alignItems: "center",
            gap: 8,
            flexWrap: "wrap",
            paddingHorizontal: pad,
            paddingVertical: 8,
            borderBottomWidth: 1,
            borderBottomColor: theme.colors.border,
            backgroundColor: theme.colors.surface1,
          }}
        >
        <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
          <Icon name="Hexagon" size={16} color={theme.colors.accent} />
          <Text style={{ color: theme.colors.foreground, fontSize: textSize(theme, "lg"), fontWeight: "700" }}>
            {lockedProject ? lockedProject.name : "Agent Ensemble"}
          </Text>
          {lockedProject && onUnlockProject ? (
            <Pressable
              accessibilityRole="button"
              onPress={onUnlockProject}
              style={{
                paddingHorizontal: 8,
                paddingVertical: 3,
                borderRadius: 6,
                borderWidth: 1,
                borderColor: theme.colors.border,
                backgroundColor: theme.colors.surface0,
              }}
            >
              <Text style={{ color: theme.colors.accent, fontSize: textSize(theme, "sm"), fontWeight: "600" }}>
                全部工作区
              </Text>
            </Pressable>
          ) : !lockedProject && workspaceProjectId && onRelockProject ? (
            <Pressable
              accessibilityRole="button"
              onPress={onRelockProject}
              style={{
                paddingHorizontal: 8,
                paddingVertical: 3,
                borderRadius: 6,
                borderWidth: 1,
                borderColor: theme.colors.border,
                backgroundColor: theme.colors.surface0,
              }}
            >
              <Text style={{ color: theme.colors.accent, fontSize: textSize(theme, "sm"), fontWeight: "600" }}>
                仅当前工作区
              </Text>
            </Pressable>
          ) : null}
        </View>
        <View style={{ flexDirection: "row", alignItems: "center", gap: 4, flexWrap: "wrap", flex: 1 }}>
          <MetaChip
            theme={theme}
            label={headerActivityLabel}
            color={activeGroups.some((g) => g.activeCount > 0) ? theme.colors.accent : undefined}
          />
          {approvals.length > 0 ? (
            <MetaChip
              theme={theme}
              label={`${approvals.length} 待审`}
              color={theme.colors.statusWarning}
            />
          ) : null}
          {totalSpend > 0 ? <MetaChip theme={theme} label={formatUsd(totalSpend)} /> : null}
        </View>
        <View style={{ flexDirection: "row", alignItems: "center", gap: 6, flexWrap: "wrap" }}>
          <Pressable
            accessibilityRole="button"
            accessibilityLabel={
              approvalMode === "auto" ? "当前 Auto 审批，点击切换人工审批" : "当前人工审批，点击切换 Auto 审批"
            }
            onPress={toggleApprovalMode}
            style={{
              minHeight: compact ? 40 : 32,
              paddingHorizontal: 10,
              paddingVertical: 6,
              borderRadius: 8,
              borderWidth: 1,
              borderColor: approvalMode === "auto" ? theme.colors.statusSuccess : theme.colors.statusWarning,
              backgroundColor: theme.colors.surface0,
              flexDirection: "row",
              alignItems: "center",
              gap: 4,
            }}
          >
            <Icon
              name="ShieldAlert"
              size={12}
              color={approvalMode === "auto" ? theme.colors.statusSuccess : theme.colors.statusWarning}
            />
            <Text
              style={{
                color: approvalMode === "auto" ? theme.colors.statusSuccess : theme.colors.statusWarning,
                fontSize: textSize(theme, "sm"),
                fontWeight: "600",
              }}
            >
              {approvalMode === "auto" ? "Auto 审批" : "人工审批"}
            </Text>
          </Pressable>
          <ConsoleButton
            theme={theme}
            compact={compact}
            label="新建会话"
            icon="Plus"
            tone="accent"
            onPress={openNew}
          />
          {openSettings ? (
            <Pressable
              accessibilityRole="button"
              accessibilityLabel="Agent Ensemble 设置"
              onPress={openSettings}
              style={{
                minHeight: compact ? 40 : 32,
                minWidth: compact ? 40 : 32,
                alignItems: "center",
                justifyContent: "center",
                borderRadius: 8,
                borderWidth: 1,
                borderColor: theme.colors.border,
                backgroundColor: theme.colors.surface0,
              }}
            >
              <Icon name="Settings" size={15} color={theme.colors.foregroundMuted} />
            </Pressable>
          ) : null}
        </View>
      </View>
      ) : null}

      {!isLoading && !online ? (
        <View
          style={{
            marginHorizontal: pad,
            marginTop: 10,
            padding: 10,
            borderRadius: 10,
            borderWidth: 1,
            borderColor: theme.colors.statusWarning,
            backgroundColor: theme.colors.surface1,
            gap: 8,
          }}
        >
          <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
            <Icon name="ShieldAlert" size={15} color={theme.colors.statusWarning} />
            <Text
              style={{
                color: theme.colors.statusWarning,
                fontSize: textSize(theme, "base"),
                fontWeight: "600",
                flex: 1,
              }}
            >
              本机守护进程（:7337）未连接
            </Text>
          </View>
          <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm"), lineHeight: 18 }}>
            目标地址 {baseUrl}。{error ? `原因：${error}` : "请确认守护进程已启动，或一键拉起。"}
          </Text>
          <View style={{ flexDirection: "row", gap: 8, flexWrap: "wrap" }}>
            <ConsoleButton
              theme={theme}
              compact={compact}
              label="拉起本机守护进程"
              icon="Play"
              tone="accent"
              busy={startDaemon.isPending}
              onPress={startDaemonNow}
            />
            <ConsoleButton
              theme={theme}
              compact={compact}
              label="重试"
              icon="RefreshCw"
              tone="neutral"
              busy={isFetching}
              onPress={() => void refresh()}
            />
          </View>
        </View>
      ) : null}

      {approvals.length > 0 ? (
        <View style={{ paddingHorizontal: pad, paddingTop: 10, gap: 8 }}>
          {approvals.map((approval) => {
            const approving =
              decideApproval.isPending &&
              decideApproval.variables?.id === approval.id &&
              decideApproval.variables?.decision === "approved";
            const rejecting =
              decideApproval.isPending &&
              decideApproval.variables?.id === approval.id &&
              decideApproval.variables?.decision === "rejected";
            return (
              <View
                key={approval.id}
                style={{
                  padding: 10,
                  borderRadius: 10,
                  borderWidth: 1,
                  borderColor: theme.colors.statusWarning,
                  backgroundColor: theme.colors.surface1,
                  gap: 6,
                }}
              >
                <View style={{ flexDirection: "row", alignItems: "center", gap: 6, flexWrap: "wrap" }}>
                  <Icon name="ShieldAlert" size={14} color={theme.colors.statusWarning} />
                  <Text
                    numberOfLines={2}
                    style={{
                      color: theme.colors.foreground,
                      fontSize: textSize(theme, "base"),
                      fontWeight: "600",
                      flexShrink: 1,
                    }}
                  >
                    {approval.title}
                  </Text>
                  {approval.category ? <MetaChip theme={theme} label={approval.category} /> : null}
                  {approval.project_id ? (
                    <MetaChip
                      theme={theme}
                      label={projectNameById.get(approval.project_id) || approval.project_id}
                    />
                  ) : null}
                </View>
                {approval.context ? (
                  <Text
                    numberOfLines={compact ? 3 : 4}
                    style={{
                      color: theme.colors.foregroundMuted,
                      fontSize: textSize(theme, "sm"),
                      lineHeight: 18,
                    }}
                  >
                    {approval.context}
                  </Text>
                ) : null}
                {approval.exec_cmd ? (
                  <View style={{ gap: 2 }}>
                    <Text
                      numberOfLines={2}
                      style={{
                        color: theme.colors.foregroundMuted,
                        fontSize: textSize(theme, "code"),
                        fontFamily: monoFontFamily(),
                      }}
                    >
                      {approval.exec_cmd}
                    </Text>
                    {approval.exec_dir ? (
                      <Text
                        numberOfLines={2}
                        style={{
                          color: theme.colors.foregroundMuted,
                          fontSize: textSize(theme, "code"),
                          fontFamily: monoFontFamily(),
                        }}
                      >
                        {`DIR: ${approval.exec_dir}`}
                      </Text>
                    ) : null}
                  </View>
                ) : null}
                <View style={{ flexDirection: "row", gap: 8, flexWrap: "wrap" }}>
                  <ConsoleButton
                    theme={theme}
                    compact={compact}
                    label={approval.exec_cmd ? "批准并在宿主执行" : "批准"}
                    icon="Check"
                    tone="success"
                    busy={approving}
                    onPress={() => decide(approval.id, "approved")}
                  />
                  <ConsoleButton
                    theme={theme}
                    compact={compact}
                    label="拒绝"
                    icon="X"
                    tone="danger"
                    busy={rejecting}
                    onPress={() => decide(approval.id, "rejected")}
                  />
                </View>
              </View>
            );
          })}
        </View>
      ) : null}

      {isLoading && !overview ? (
        <View style={{ flex: 1, alignItems: "center", justifyContent: "center", gap: 8 }}>
          <ActivityIndicator color={theme.colors.foregroundMuted} />
          <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>加载总览…</Text>
        </View>
      ) : compact ? (
        <View style={{ flex: 1 }}>
          {!hideCompactChrome ? (
            <View style={{ flexDirection: "row", paddingHorizontal: pad, paddingVertical: 8, gap: 6 }}>
              {(["runs", "detail", "new"] as const).map((tab) => {
                const active = compactTab === tab;
                return (
                  <Pressable
                    key={tab}
                    accessibilityRole="tab"
                    accessibilityState={{ selected: active }}
                    onPress={() => setCompactTab(tab)}
                    style={{
                      flex: 1,
                      minHeight: 38,
                      alignItems: "center",
                      justifyContent: "center",
                      borderRadius: 8,
                      borderWidth: 1,
                      borderColor: active ? theme.colors.accent : theme.colors.border,
                      backgroundColor: active ? theme.colors.surface2 : theme.colors.surface1,
                    }}
                  >
                    <Text
                      style={{
                        color: active ? theme.colors.foreground : theme.colors.foregroundMuted,
                        fontSize: textSize(theme, "base"),
                        fontWeight: active ? "600" : "400",
                      }}
                    >
                      {tab === "runs" ? "会话" : tab === "detail" ? "详情" : "新建"}
                    </Text>
                  </Pressable>
                );
              })}
            </View>
          ) : null}
          <View style={{ flex: 1 }}>
            {compactTab === "runs" ? listNode : compactTab === "detail" ? detailNode : newFormNode}
          </View>
        </View>
      ) : (
        <View style={{ flex: 1, flexDirection: "row", minHeight: 0 }}>
          <View
            style={{
              width: 320,
              borderRightWidth: 1,
              borderRightColor: theme.colors.border,
              backgroundColor: theme.colors.surface0,
            }}
          >
            {listNode}
          </View>
          <View style={{ flex: 1, minWidth: 0 }}>{desktopPane === "new" ? newFormNode : detailNode}</View>
        </View>
      )}
    </View>
  );
}

function EmptyDetail({ theme, compact, onNew }: { theme: PluginTheme; compact: boolean; onNew: () => void }) {
  return (
    <View
      style={{
        flex: 1,
        backgroundColor: theme.colors.surface0,
        alignItems: "center",
        justifyContent: "center",
        padding: compact ? 16 : 24,
        gap: 10,
      }}
    >
      <Icon name="Hexagon" size={28} color={theme.colors.foregroundMuted} />
      <Text style={{ color: theme.colors.foreground, fontSize: textSize(theme, "base"), fontWeight: "600" }}>
        选择左侧会话查看详情
      </Text>
      <Text
        style={{
          color: theme.colors.foregroundMuted,
          fontSize: textSize(theme, "sm"),
          textAlign: "center",
          lineHeight: 18,
        }}
      >
        或新建一个无组长蜂群 / 组长协作会话，远程监控并下达指令。
      </Text>
      <ConsoleButton theme={theme} compact={compact} label="新建会话" icon="Plus" tone="accent" onPress={onNew} />
    </View>
  );
}

interface RunListProps {
  theme: PluginTheme;
  compact: boolean;
  projects: Project[];
  runs: Run[];
  groups: RunFamilyGroup[];
  allCount: number;
  runningGroupCount: number;
  archivedCount: number;
  listScope: RunListScope;
  searchQuery: string;
  filter: string;
  lockedProjectId: string | null;
  selectedRunId: string | null;
  liveHeadlines: Record<string, string>;
  onListScopeChange: (scope: RunListScope) => void;
  onSearchChange: (q: string) => void;
  onFilterChange: (projectId: string) => void;
  onSelectRun: (runId: string) => void;
}

function RunList({
  theme,
  compact,
  projects,
  runs,
  groups,
  allCount,
  runningGroupCount,
  archivedCount,
  listScope,
  searchQuery,
  filter,
  lockedProjectId,
  selectedRunId,
  liveHeadlines,
  onListScopeChange,
  onSearchChange,
  onFilterChange,
  onSelectRun,
}: RunListProps) {
  const pad = compact ? 12 : 16;
  const sortedProjects = useMemo(() => sortProjectsByActivity(projects, runs), [projects, runs]);
  const visibleProjects = useMemo(() => {
    if (lockedProjectId) return sortedProjects.filter((x) => x.project.id === lockedProjectId);
    const withRuns = sortedProjects.filter((x) => x.runCount > 0 || x.project.id === filter);
    return withRuns.length > 0 ? withRuns : sortedProjects;
  }, [sortedProjects, lockedProjectId, filter]);

  return (
    <ScrollView style={{ flex: 1 }} contentContainerStyle={{ padding: pad, gap: 10, paddingBottom: 28 }}>
      {!lockedProjectId && visibleProjects.length > 0 ? (
        <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={{ gap: 6 }}>
          <ChoiceChip
            theme={theme}
            compact={false}
            label="全部"
            selected={filter === "all"}
            onPress={() => onFilterChange("all")}
          />
          {visibleProjects.map(({ project, runCount }) => (
            <ChoiceChip
              key={project.id}
              theme={theme}
              compact={false}
              label={runCount > 0 ? `${project.name} (${runCount})` : project.name}
              selected={filter === project.id}
              onPress={() => onFilterChange(project.id)}
            />
          ))}
        </ScrollView>
      ) : null}

      <View style={{ flexDirection: "row", gap: 6, alignItems: "center" }}>
        <ChoiceChip
          theme={theme}
          compact={false}
          label={`全部 (${allCount})`}
          selected={listScope === "all"}
          onPress={() => onListScopeChange("all")}
        />
        <ChoiceChip
          theme={theme}
          compact={false}
          label={`运行中 (${runningGroupCount})`}
          selected={listScope === "active"}
          onPress={() => onListScopeChange("active")}
        />
        <ChoiceChip
          theme={theme}
          compact={false}
          label={`已归档 (${archivedCount})`}
          selected={listScope === "archived"}
          onPress={() => onListScopeChange("archived")}
        />
      </View>

      <TextInput
        value={searchQuery}
        onChangeText={onSearchChange}
        placeholder="搜索会话目标或结论关键词…"
        placeholderTextColor={theme.colors.foregroundMuted}
        style={{
          minHeight: 36,
          paddingHorizontal: 10,
          paddingVertical: 6,
          borderRadius: 8,
          borderWidth: 1,
          borderColor: theme.colors.border,
          backgroundColor: theme.colors.surface1,
          color: theme.colors.foreground,
          fontSize: textSize(theme, "sm"),
        }}
      />

      {groups.length === 0 ? (
        <View
          style={{
            padding: 16,
            borderRadius: 10,
            borderWidth: 1,
            borderColor: theme.colors.border,
            backgroundColor: theme.colors.surface1,
            gap: 6,
          }}
        >
          <Text style={{ color: theme.colors.foreground, fontSize: textSize(theme, "base"), fontWeight: "600" }}>
            {searchQuery.trim()
              ? "没有匹配的会话"
              : listScope === "active"
                ? "当前没有运行中的会话"
                : listScope === "archived"
                  ? "暂无已归档会话"
                  : "暂无会话"}
          </Text>
          <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm"), lineHeight: 18 }}>
            {searchQuery.trim()
              ? "清空关键词或切换工作区查看其他会话。"
              : "点击顶部「新建会话」派发一个无组长蜂群或组长协作会话。"}
          </Text>
        </View>
      ) : (
        groups.map((group) => {
          const { activeMembers } = resolveFamilyStatus(group.root, [group.root, ...group.children]);
          const familyHeadline =
            activeMembers.map((m) => liveHeadlines[m.id]).find((h) => Boolean(h)) || "";
          return (
            <FamilyCard
              key={group.root.id}
              theme={theme}
              compact={compact}
              group={group}
              selected={group.root.id === selectedRunId}
              headline={familyHeadline}
              onPress={() => onSelectRun(group.root.id)}
            />
          );
        })
      )}
    </ScrollView>
  );
}

interface FamilyCardProps {
  theme: PluginTheme;
  compact: boolean;
  group: RunFamilyGroup;
  selected: boolean;
  headline: string;
  onPress: () => void;
}

function FamilyCard({ theme, compact, group, selected, headline, onPress }: FamilyCardProps) {
  const root = group.root;
  const { effectiveStatus, familyActive } = resolveFamilyStatus(root, [root, ...group.children]);
  const failedChildren = group.children.filter((c) => c.status === "failed").length;
  const conclusion = stripMarkdownToPlain(stripSwarmGoalBoilerplate(extractRunConclusion(root)));
  const relTime = formatRelativeTime(root.updated_at || root.created_at);
  const title = formatRunDisplayTitle(root);
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityState={{ selected }}
      onPress={onPress}
      style={{
        minHeight: compact ? 40 : undefined,
        padding: 10,
        borderRadius: 10,
        borderWidth: 1,
        borderColor: selected ? theme.colors.accent : familyActive ? theme.colors.accent : theme.colors.border,
        backgroundColor: selected ? theme.colors.surface2 : theme.colors.surface1,
        gap: 6,
      }}
    >
      <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
        <Text
          numberOfLines={1}
          style={{
            color: theme.colors.foreground,
            fontSize: textSize(theme, "base"),
            fontWeight: "700",
            flex: 1,
          }}
        >
          {title}
        </Text>
        {relTime ? (
          <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>{relTime}</Text>
        ) : null}
        <StatusBadge theme={theme} status={effectiveStatus} />
      </View>
      {headline ? (
        <Text numberOfLines={2} style={{ color: theme.colors.accent, fontSize: textSize(theme, "sm"), lineHeight: 17 }}>
          {headline}
        </Text>
      ) : familyActive && !isActiveStatus(root.status) ? (
        <Text numberOfLines={2} style={{ color: theme.colors.accent, fontSize: textSize(theme, "sm"), lineHeight: 17 }}>
          {group.runningCount > 0
            ? `${group.runningCount} 名工蜂正在并行执行黑板波次${group.queuedCount > 0 ? `（另有 ${group.queuedCount} 排队）` : ""}，点击查看实时进展…`
            : `${group.queuedCount || group.activeCount} 名工蜂排队等待调度中，点击查看实时进展…`}
        </Text>
      ) : conclusion ? (
        <Text
          numberOfLines={2}
          style={{
            color: theme.colors.foregroundMuted,
            fontSize: textSize(theme, "sm"),
            lineHeight: 17,
          }}
        >
          结论：{conclusion}
        </Text>
      ) : null}
      <View style={{ flexDirection: "row", alignItems: "center", gap: 4, flexWrap: "wrap" }}>
        <MetaChip theme={theme} icon="Hexagon" label={modeLabel(root.mode)} />
        <MetaChip theme={theme} icon="Bot" label={`${runDisplayAgent(root)} / ${runDisplayModel(root)}`} />
        {group.children.length > 0 ? <MetaChip theme={theme} label={`${group.children.length} 成员`} /> : null}
        {group.runningCount > 0 ? (
          <MetaChip theme={theme} label={`${group.runningCount} 运行中`} color={theme.colors.accent} />
        ) : null}
        {group.queuedCount > 0 ? (
          <MetaChip theme={theme} label={`${group.queuedCount} 排队`} color={theme.colors.statusWarning} />
        ) : null}
        {group.activeCount > 0 && group.runningCount === 0 && group.queuedCount === 0 ? (
          <MetaChip theme={theme} label={`${group.activeCount} 待处理`} color={theme.colors.statusWarning} />
        ) : null}
        {failedChildren > 0 ? (
          <MetaChip theme={theme} label={`${failedChildren} 失败`} color={theme.colors.statusWarning} />
        ) : null}
        {group.totalCostUsd > 0 ? <MetaChip theme={theme} label={formatUsd(group.totalCostUsd)} /> : null}
        {group.totalTokens > 0 ? (
          <MetaChip theme={theme} label={`${formatTokensCompact(group.totalTokens)} tok`} />
        ) : null}
      </View>
    </Pressable>
  );
}
