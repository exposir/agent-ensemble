import type { PluginTheme } from "@getpaseo/plugin";
import { Icon, ScrollView, TextInput } from "@getpaseo/plugin/client/ui";
import React, { useCallback, useEffect, useMemo, useState } from "react";
import { ActivityIndicator, Pressable, Text, View } from "react-native";
import type { Approval, Post, Run, RunTurn, TeamTask } from "../shared/contracts";
import {
  deriveTurnOrchestration,
  type TurnOrchestrationSummary,
} from "../shared/turn-orchestration";
import {
  buildSwarmWakeOptions,
  clearRememberedSteerDraft,
  extractCleanTurnPrompt,
  extractConclusionMeta,
  extractLatestWavePosts,
  extractRunConclusion,
  formatDurationShort,
  formatMemberDisplayName,
  formatRelativeTime,
  formatRunDisplayTitle,
  formatTokensCompact,
  formatTurnTitle,
  formatUsd,
  getRememberedDetailSection,
  getRememberedSteerDraft,
  getRememberedSwarmDeliverPrefs,
  getSwarmDeliverLabel,
  isActiveStatus,
  isGenericSwarmLabel,
  isSwarmDeliverSettled,
  isTerminalStatus,
  MAX_SWARM_WORKERS,
  rememberDetailSection,
  rememberSteerDraft,
  rememberSwarmDeliver,
  rememberSwarmWakeWorkers,
  resolveEffectiveSwarmDeliver,
  resolveFamilyStatus,
  runDisplayAgent,
  runDisplayModel,
  sortTasksForProgress,
  stripSwarmGoalBoilerplate,
  summarizeMemberProgress,
  summarizeTaskProgress,
  type DetailSection,
  type SwarmDeliverMode,
} from "../shared/helpers";
import { stripMarkdownToPlain, truncateMarkdownSafely } from "../shared/markdown";
import { MarkdownText } from "./markdown-text";
import { ChoiceChip, ConsoleButton, MetaChip, StatusBadge, modeLabel, monoFontFamily, textSize } from "./ui-kit";
import {
  errorText,
  useEnsembleActions,
  useEnsembleDiff,
  useEnsembleLiveLog,
  useEnsembleRunDetail,
  type RunActionKind,
  type SteerRunInput,
} from "./use-ensemble";

export interface RunDetailProps {
  theme: PluginTheme;
  runId: string;
  compact: boolean;
  liveHeadlines?: Record<string, string>;
  approvals?: Approval[];
  onBack?: () => void;
}

function OrchestrationFactRow({
  theme,
  summary,
  onSelectPeer,
}: {
  theme: PluginTheme;
  summary: TurnOrchestrationSummary;
  onSelectPeer?: (runId: string) => void;
}) {
  return (
    <View
      style={{
        paddingHorizontal: 8,
        paddingVertical: 6,
        borderRadius: 8,
        borderWidth: 1,
        borderColor: theme.colors.border,
        backgroundColor: theme.colors.surface0,
        gap: 6,
      }}
    >
      <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
        <Icon name="Layers" size={12} color={theme.colors.accent} />
        <Text
          style={{
            color: theme.colors.foregroundMuted,
            fontSize: textSize(theme, "sm"),
            flex: 1,
            lineHeight: 17,
          }}
        >
          {`本轮编排 · ${summary.headline}`}
        </Text>
      </View>
      {summary.peers.length > 0 ? (
        <View style={{ flexDirection: "row", flexWrap: "wrap", gap: 5 }}>
          {summary.peers.slice(0, 6).map((peer) => (
            <Pressable
              key={peer.id}
              accessibilityRole="button"
              accessibilityLabel={`查看成员 ${peer.label}`}
              onPress={() => onSelectPeer?.(peer.id)}
              style={{
                paddingHorizontal: 7,
                paddingVertical: 2,
                borderRadius: 999,
                borderWidth: 1,
                borderColor: theme.colors.border,
                backgroundColor: theme.colors.surface1,
              }}
            >
              <Text
                numberOfLines={1}
                style={{
                  color: theme.colors.foreground,
                  fontSize: textSize(theme, "sm"),
                  fontFamily: monoFontFamily(),
                }}
              >
                {peer.label}
              </Text>
            </Pressable>
          ))}
          {summary.peers.length > 6 ? (
            <MetaChip theme={theme} label={`+${summary.peers.length - 6}`} />
          ) : null}
        </View>
      ) : null}
    </View>
  );
}

function ProgressBar({
  theme,
  done,
  total,
  hasFailed,
}: {
  theme: PluginTheme;
  done: number;
  total: number;
  hasFailed?: boolean;
}) {
  const pct = total > 0 ? Math.min(100, Math.round((done / total) * 100)) : 0;
  return (
    <View
      style={{
        height: 6,
        borderRadius: 3,
        backgroundColor: theme.colors.surface2,
        overflow: "hidden",
      }}
    >
      <View
        style={{
          height: 6,
          width: `${pct}%`,
          borderRadius: 3,
          backgroundColor: hasFailed ? theme.colors.statusWarning : theme.colors.statusSuccess,
        }}
      />
    </View>
  );
}

function taskStatusLabel(status: string): string {
  switch (status) {
    case "done":
      return "已完成";
    case "in_progress":
      return "进行中";
    case "failed":
      return "失败";
    default:
      return "待认领";
  }
}

export function RunDetail({ theme, runId, compact, liveHeadlines, approvals, onBack }: RunDetailProps) {
  const { detail, isLoading, isFetching, error, refresh } = useEnsembleRunDetail(runId);
  const { steerRun, runAction, renameRun, scaleSwarm } = useEnsembleActions();

  const [section, setSectionState] = useState<DetailSection>(() => getRememberedDetailSection());
  const [selectedMemberId, setSelectedMemberId] = useState<string | null>(null);
  const [expandedTurns, setExpandedTurns] = useState<Record<string, boolean>>({});
  const [expandedPosts, setExpandedPosts] = useState<Record<string, boolean>>({});
  const [showFullConclusion, setShowFullConclusion] = useState(false);
  const [showPrevConclusion, setShowPrevConclusion] = useState(false);
  const [showAllDoneTasks, setShowAllDoneTasks] = useState(false);
  const [visiblePostCount, setVisiblePostCount] = useState(30);
  const [confirmAction, setConfirmAction] = useState<"cancel" | "close" | null>(null);
  const [renaming, setRenaming] = useState(false);
  const [renameDraft, setRenameDraft] = useState("");
  const [deliver, setDeliverState] = useState<SwarmDeliverMode>(
    () => getRememberedSwarmDeliverPrefs().deliver,
  );
  const [wakeWorkers, setWakeWorkersState] = useState<number>(
    () => getRememberedSwarmDeliverPrefs().wakeWorkers,
  );
  const [steerText, setSteerTextState] = useState<string>(() => getRememberedSteerDraft(runId));

  const selectSection = useCallback((next: DetailSection) => {
    setSectionState(rememberDetailSection(next));
  }, []);

  const selectDeliver = useCallback((next: SwarmDeliverMode) => {
    setDeliverState(rememberSwarmDeliver(next));
  }, []);

  const selectWakeWorkers = useCallback((next: number) => {
    setWakeWorkersState(rememberSwarmWakeWorkers(next));
  }, []);

  const handleSteerTextChange = useCallback(
    (next: string) => {
      setSteerTextState(next);
      rememberSteerDraft(runId, next);
    },
    [runId],
  );

  useEffect(() => {
    setSelectedMemberId(null);
    setExpandedTurns({});
    setExpandedPosts({});
    setShowFullConclusion(false);
    setShowPrevConclusion(false);
    setShowAllDoneTasks(false);
    setVisiblePostCount(30);
    setConfirmAction(null);
    setRenaming(false);
    setRenameDraft("");
    setSteerTextState(getRememberedSteerDraft(runId));
  }, [runId]);

  useEffect(() => {
    if (!confirmAction) return;
    const t = setTimeout(() => setConfirmAction(null), 3500);
    return () => clearTimeout(t);
  }, [confirmAction]);

  const allRuns = useMemo<Run[]>(() => {
    if (!detail) return [];
    const byId = new Map<string, Run>();
    for (const r of [detail.run, ...detail.family_runs]) byId.set(r.id, r);
    const list = Array.from(byId.values());
    list.sort((a, b) => {
      if (a.depth !== b.depth) return a.depth - b.depth;
      return (a.label || a.id).localeCompare(b.label || b.id);
    });
    return list;
  }, [detail]);

  const root = useMemo<Run | null>(() => {
    const explicitRoot = allRuns.find((r) => r.depth === 0);
    return explicitRoot ?? detail?.run ?? null;
  }, [allRuns, detail]);

  const children = useMemo<Run[]>(() => {
    if (!root) return [];
    return allRuns.filter((r) => r.id !== root.id);
  }, [allRuns, root]);

  const anchorRun = useMemo<Run | null>(() => {
    if (selectedMemberId) {
      const hit = allRuns.find((r) => r.id === selectedMemberId);
      if (hit) return hit;
    }
    return root;
  }, [allRuns, root, selectedMemberId]);

  const anchorId = anchorRun?.id ?? runId;
  const anchorActive = anchorRun ? isActiveStatus(anchorRun.status) : false;
  const rootActive = root ? isActiveStatus(root.status) : false;
  const rootTerminal = root ? isTerminalStatus(root.status) : false;
  const anyFailed = allRuns.some((r) => r.status === "failed");
  const isSwarm = root?.mode === "swarm";
  const canDeliverBlackboard = isSwarm && children.length > 0;
  const swarmSettled = root ? isSwarmDeliverSettled(root, children) : false;
  const { effectiveStatus, activeMembers, familyActive } = useMemo(
    () => resolveFamilyStatus(root, allRuns),
    [root, allRuns],
  );

  const totals = useMemo(() => {
    let costUsd = 0;
    let tokens = 0;
    for (const r of allRuns) {
      costUsd += r.cost_usd || 0;
      tokens += (r.input_tokens || 0) + (r.output_tokens || 0);
    }
    return { costUsd, tokens };
  }, [allRuns]);

  const tasks: TeamTask[] = detail?.tasks ?? [];
  const posts: Post[] = detail?.posts ?? [];
  const sortedTasks = useMemo(() => sortTasksForProgress(tasks), [tasks]);
  const latestWavePosts = useMemo(() => extractLatestWavePosts(posts, 3), [posts]);
  const taskProg = useMemo(() => summarizeTaskProgress(tasks), [tasks]);
  const memberProg = useMemo(
    () => summarizeMemberProgress(children.length > 0 ? children : allRuns),
    [children, allRuns],
  );
  const conclusionMeta = useMemo(() => extractConclusionMeta(anchorRun), [anchorRun]);
  const conclusionText = conclusionMeta.text;
  const previewChunk = useMemo(() => truncateMarkdownSafely(conclusionText, 2400), [conclusionText]);
  const humanFollowupPosts = useMemo(
    () => posts.filter((p) => p.from_run === "human" && p.tag === "followup"),
    [posts],
  );
  const anchorChildRuns = useMemo<Run[]>(() => {
    if (!anchorRun || !root) return [];
    if (anchorRun.id === root.id) return children;
    return allRuns.filter((r) => r.parent_run_id === anchorRun.id);
  }, [anchorRun, root, children, allRuns]);
  const anchorApprovals = useMemo<Approval[]>(() => {
    if (!anchorRun || !approvals || approvals.length === 0) return [];
    return approvals.filter((a) => a.run_id === anchorRun.id);
  }, [anchorRun, approvals]);
  const effectiveAnchorTurns = useMemo<RunTurn[]>(() => {
    if (!anchorRun) return [];
    if (Array.isArray(anchorRun.turns) && anchorRun.turns.length > 0) {
      return anchorRun.turns;
    }
    return [
      {
        seq: 1,
        prompt: anchorRun.goal,
        created_by: anchorRun.created_by,
        output: anchorRun.output,
        error: anchorRun.last_error,
        cost_usd: anchorRun.cost_usd,
        input_tokens: anchorRun.input_tokens,
        output_tokens: anchorRun.output_tokens,
        duration_ms: anchorRun.duration_ms,
        created_at: anchorRun.created_at,
      },
    ];
  }, [anchorRun]);
  const turnOrchestrations = useMemo<TurnOrchestrationSummary[]>(() => {
    if (!anchorRun) return [];
    return effectiveAnchorTurns.map((turn, turnIndex) =>
      deriveTurnOrchestration({
        curRun: anchorRun,
        turn,
        turnIndex,
        turns: effectiveAnchorTurns,
        childRuns: anchorChildRuns,
        teamTasks: tasks,
        teamPosts: posts,
        approvals: anchorApprovals,
        allFamilyRuns: allRuns,
      }),
    );
  }, [anchorRun, effectiveAnchorTurns, anchorChildRuns, tasks, posts, anchorApprovals, allRuns]);
  const conclusionOrchestration = useMemo<TurnOrchestrationSummary | null>(() => {
    if (turnOrchestrations.length === 0) return null;
    for (let i = effectiveAnchorTurns.length - 1; i >= 0; i -= 1) {
      if ((effectiveAnchorTurns[i]?.output ?? "").trim()) {
        return turnOrchestrations[i] ?? null;
      }
    }
    return turnOrchestrations[turnOrchestrations.length - 1] ?? null;
  }, [effectiveAnchorTurns, turnOrchestrations]);

  const liveLog = useEnsembleLiveLog(anchorId, anchorActive);
  const diff = useEnsembleDiff(anchorId, section === "board");

  const steerMutate = steerRun.mutateAsync;
  const runActionMutate = runAction.mutateAsync;

  const sendSteer = useCallback(() => {
    const message = steerText.trim();
    if (!message || !anchorRun) return;
    const input: SteerRunInput = { id: anchorRun.id, message };
    if (isSwarm && root && anchorRun.id === root.id) {
      const effectiveDeliver = resolveEffectiveSwarmDeliver(deliver, canDeliverBlackboard);
      input.deliver = effectiveDeliver;
      if (effectiveDeliver === "blackboard" && swarmSettled) {
        input.wakeWorkers = wakeWorkers;
      }
    }
    void steerMutate(input)
      .then(() => {
        clearRememberedSteerDraft(runId);
        setSteerTextState("");
        if (input.deliver === "blackboard") {
          setSelectedMemberId(null);
          selectSection("summary");
          setShowPrevConclusion(false);
        }
        void refresh();
        setTimeout(() => void refresh(), 700);
      })
      .catch(() => {});
  }, [
    steerText,
    anchorRun,
    isSwarm,
    root,
    deliver,
    canDeliverBlackboard,
    swarmSettled,
    wakeWorkers,
    steerMutate,
    runId,
    selectSection,
    refresh,
  ]);

  const performAction = useCallback(
    (id: string, action: RunActionKind) => {
      if (action === "cancel" || action === "close") {
        if (confirmAction !== action) {
          setConfirmAction(action);
          return;
        }
        setConfirmAction(null);
      }
      void runActionMutate({ id, action })
        .then(() => {
          void refresh();
          if (action === "archive" && compact && onBack) {
            onBack();
          }
        })
        .catch(() => {});
    },
    [confirmAction, runActionMutate, refresh, compact, onBack],
  );

  if (isLoading && !detail) {
    return (
      <View
        style={{
          flex: 1,
          backgroundColor: theme.colors.surface0,
          alignItems: "center",
          justifyContent: "center",
          gap: 8,
        }}
      >
        <ActivityIndicator color={theme.colors.foregroundMuted} />
        <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>加载会话详情…</Text>
      </View>
    );
  }

  if (!detail || !root || !anchorRun) {
    return (
      <View style={{ flex: 1, backgroundColor: theme.colors.surface0, padding: 16, gap: 10 }}>
        {compact && onBack ? (
          <ConsoleButton theme={theme} compact label="返回会话列表" icon="ChevronLeft" tone="neutral" onPress={onBack} />
        ) : null}
        <Text style={{ color: theme.colors.statusDanger, fontSize: textSize(theme, "base") }}>
          {error || "未找到该会话"}
        </Text>
        <ConsoleButton
          theme={theme}
          compact={compact}
          label="重试"
          icon="RefreshCw"
          tone="neutral"
          onPress={() => void refresh()}
        />
      </View>
    );
  }

  const pad = compact ? 12 : 16;
  const headline = anchorActive ? liveHeadlines?.[anchorId] ?? "" : "";
  const turns = anchorRun.turns ?? [];
  const latestTurnSeq = turns.length > 0 ? String(turns[turns.length - 1].seq) : "";
  const conclusionLong = previewChunk.truncated;
  const visibleConclusion = conclusionLong && !showFullConclusion ? previewChunk.text : conclusionText;
  const isChildSelected = anchorRun.id !== root.id;
  const workersRunningWave = !isChildSelected && familyActive && !anchorActive;
  const activeTaskList = sortedTasks.filter((t) => t.status !== "done");
  const doneTaskList = sortedTasks.filter((t) => t.status === "done");
  const visibleTasks =
    showAllDoneTasks || doneTaskList.length <= 4
      ? sortedTasks
      : [...activeTaskList, ...doneTaskList.slice(0, 4)];
  const hiddenDoneTaskCount = sortedTasks.length - visibleTasks.length;

  const childSteerBlocked = isChildSelected && anchorActive;
  const anchorDisplayName = formatMemberDisplayName(anchorRun.id, allRuns);

  const steerHint = childSteerBlocked
    ? `成员 ${anchorDisplayName} 运行中 · 请切回主控或稍候`
    : isSwarm
      ? isChildSelected
        ? `定向插话 · ${anchorDisplayName}`
        : deliver === "blackboard" && canDeliverBlackboard
          ? swarmSettled
            ? "按选定名额唤醒工蜂"
            : "工蜂自由认领"
          : swarmSettled
            ? "自动评估直答或按需唤醒"
            : "不打断工蜂"
      : isChildSelected
        ? `定向插话 · ${anchorDisplayName}`
        : "发给组长";
  const steerPlaceholder =
    isSwarm && !isChildSelected
      ? deliver === "blackboard" && canDeliverBlackboard
        ? "投递新任务到共享黑板…"
        : "向入口追问…"
      : isChildSelected
        ? `向 ${anchorDisplayName} 发送纠偏指令…`
        : "继续追问或追加任务…";

  const sectionTabs: Array<{ id: DetailSection; label: string }> = [
    { id: "summary", label: compact ? "结论" : "结论与进展" },
    { id: "turns", label: `过程 (${turns.length})` },
    { id: "members", label: `成员 (${allRuns.length})` },
    {
      id: "board",
      label: compact
        ? posts.length > 0
          ? `黑板 (${posts.length})`
          : "黑板"
        : posts.length > 0
          ? `黑板/Diff (${posts.length})`
          : "黑板/Diff",
    },
  ];

  return (
    <View style={{ flex: 1, backgroundColor: theme.colors.surface0 }}>
      <View
        style={{
          flexDirection: "row",
          alignItems: "center",
          gap: 8,
          paddingHorizontal: pad,
          paddingVertical: 8,
          borderBottomWidth: 1,
          borderBottomColor: theme.colors.border,
          backgroundColor: theme.colors.surface1,
        }}
      >
        {compact && onBack ? (
          <Pressable
            accessibilityRole="button"
            accessibilityLabel="返回会话列表"
            onPress={onBack}
            style={{
              minHeight: 36,
              paddingHorizontal: 8,
              borderRadius: 8,
              borderWidth: 1,
              borderColor: theme.colors.border,
              backgroundColor: theme.colors.surface0,
              flexDirection: "row",
              alignItems: "center",
              gap: 2,
            }}
          >
            <Icon name="ChevronLeft" size={16} color={theme.colors.foreground} />
            <Text style={{ color: theme.colors.foreground, fontSize: textSize(theme, "sm"), fontWeight: "600" }}>
              列表
            </Text>
          </Pressable>
        ) : null}
        <View style={{ flex: 1, gap: 2 }}>
          {renaming ? (
            <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
              <TextInput
                autoFocus
                value={renameDraft}
                onChangeText={setRenameDraft}
                placeholder="输入新的会话标题…"
                returnKeyType="done"
                maxLength={160}
                onSubmitEditing={() => {
                  const next = renameDraft.replace(/\s+/g, " ").trim();
                  if (!next || renameRun.isPending) {
                    setRenaming(false);
                    return;
                  }
                  void renameRun
                    .mutateAsync({ id: root.id, label: next })
                    .then(() => {
                      setRenaming(false);
                      void refresh();
                    })
                    .catch(() => {});
                }}
                style={{
                  flex: 1,
                  minHeight: 32,
                  paddingHorizontal: 8,
                  paddingVertical: 4,
                  borderRadius: 6,
                  borderWidth: 1,
                  borderColor: theme.colors.accent,
                  backgroundColor: theme.colors.surface0,
                  color: theme.colors.foreground,
                  fontSize: textSize(theme, "sm"),
                }}
              />
              <Pressable
                accessibilityRole="button"
                accessibilityLabel="保存名称"
                disabled={renameRun.isPending}
                onPress={() => {
                  const next = renameDraft.replace(/\s+/g, " ").trim();
                  if (!next || renameRun.isPending) {
                    setRenaming(false);
                    return;
                  }
                  void renameRun
                    .mutateAsync({ id: root.id, label: next })
                    .then(() => {
                      setRenaming(false);
                      void refresh();
                    })
                    .catch(() => {});
                }}
                style={{
                  minHeight: 30,
                  minWidth: 30,
                  borderRadius: 6,
                  borderWidth: 1,
                  borderColor: theme.colors.accent,
                  backgroundColor: theme.colors.surface0,
                  alignItems: "center",
                  justifyContent: "center",
                }}
              >
                <Icon name="Check" size={14} color={theme.colors.accent} />
              </Pressable>
              <Pressable
                accessibilityRole="button"
                accessibilityLabel="取消重命名"
                onPress={() => setRenaming(false)}
                style={{
                  minHeight: 30,
                  minWidth: 30,
                  borderRadius: 6,
                  borderWidth: 1,
                  borderColor: theme.colors.border,
                  backgroundColor: theme.colors.surface0,
                  alignItems: "center",
                  justifyContent: "center",
                }}
              >
                <Icon name="X" size={14} color={theme.colors.foregroundMuted} />
              </Pressable>
            </View>
          ) : (
            <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
              <Text
                numberOfLines={1}
                style={{
                  color: theme.colors.foreground,
                  fontSize: textSize(theme, "base"),
                  fontWeight: "700",
                  flexShrink: 1,
                }}
              >
                {formatRunDisplayTitle(root)}
              </Text>
              <Pressable
                accessibilityRole="button"
                accessibilityLabel="重命名会话"
                onPress={() => {
                  setRenameDraft(formatRunDisplayTitle(root));
                  setRenaming(true);
                }}
                style={{
                  padding: 4,
                  borderRadius: 6,
                  alignItems: "center",
                  justifyContent: "center",
                }}
              >
                <Icon name="Pencil" size={13} color={theme.colors.foregroundMuted} />
              </Pressable>
              <StatusBadge theme={theme} status={effectiveStatus} />
              {familyActive && !rootActive ? (
                <MetaChip theme={theme} label={`${activeMembers.length} 工蜂运行中`} color={theme.colors.accent} />
              ) : null}
            </View>
          )}
          <Text numberOfLines={1} style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>
            {[
              modeLabel(root.mode),
              `${runDisplayAgent(anchorRun)}/${runDisplayModel(anchorRun)}`,
              totals.costUsd > 0 ? `整队 ${formatUsd(totals.costUsd)}` : "",
              totals.tokens > 0 ? `${formatTokensCompact(totals.tokens)} tok` : "",
            ]
              .filter(Boolean)
              .join(" · ")}
          </Text>
        </View>
        <Pressable
          accessibilityRole="button"
          accessibilityLabel="刷新详情"
          onPress={() => void refresh()}
          style={{
            minHeight: 36,
            minWidth: 36,
            borderRadius: 8,
            borderWidth: 1,
            borderColor: theme.colors.border,
            backgroundColor: theme.colors.surface0,
            alignItems: "center",
            justifyContent: "center",
          }}
        >
          {isFetching ? (
            <ActivityIndicator size="small" color={theme.colors.foregroundMuted} />
          ) : (
            <Icon name="RefreshCw" size={14} color={theme.colors.foregroundMuted} />
          )}
        </Pressable>
      </View>

      <View
        style={{
          flexDirection: "row",
          paddingHorizontal: pad,
          paddingVertical: 6,
          gap: 6,
          borderBottomWidth: 1,
          borderBottomColor: theme.colors.border,
          backgroundColor: theme.colors.surface0,
        }}
      >
        {sectionTabs.map((tab) => {
          const active = section === tab.id;
          return (
            <Pressable
              key={tab.id}
              accessibilityRole="tab"
              accessibilityState={{ selected: active }}
              onPress={() => selectSection(tab.id)}
              style={{
                flex: 1,
                minHeight: compact ? 34 : 30,
                paddingHorizontal: 4,
                borderRadius: 7,
                borderWidth: 1,
                borderColor: active ? theme.colors.accent : theme.colors.border,
                backgroundColor: active ? theme.colors.surface2 : theme.colors.surface1,
                alignItems: "center",
                justifyContent: "center",
              }}
            >
              <Text
                numberOfLines={1}
                style={{
                  color: active ? theme.colors.accent : theme.colors.foregroundMuted,
                  fontSize: textSize(theme, "sm"),
                  fontWeight: active ? "700" : "500",
                }}
              >
                {tab.label}
              </Text>
            </Pressable>
          );
        })}
      </View>

      <ScrollView style={{ flex: 1 }} contentContainerStyle={{ padding: pad, gap: 12, paddingBottom: 24 }}>
        {error ? (
          <Text style={{ color: theme.colors.statusWarning, fontSize: textSize(theme, "sm") }}>
            刷新失败：{error}
          </Text>
        ) : null}

        {(anchorRun.last_error || conclusionMeta.error) ? (
          <View
            style={{
              padding: 10,
              borderRadius: 8,
              borderWidth: 1,
              borderColor: theme.colors.statusDanger,
              backgroundColor: theme.colors.surface1,
            }}
          >
            <Text selectable style={{ color: theme.colors.statusDanger, fontSize: textSize(theme, "sm"), lineHeight: 18 }}>
              {anchorRun.last_error || conclusionMeta.error}
            </Text>
          </View>
        ) : null}

        {section === "summary" ? (
          <>
            {allRuns.length > 1 ? (
              <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={{ gap: 6 }}>
                {allRuns.map((member) => {
                  const selected = member.id === anchorRun.id;
                  const memberIsRoot = member.id === root.id;
                  const doneMark =
                    member.status === "done"
                      ? " ✓"
                      : member.status === "failed"
                        ? " !"
                        : isActiveStatus(member.status)
                          ? " ●"
                          : "";
                  return (
                    <ChoiceChip
                      key={member.id}
                      theme={theme}
                      compact={false}
                      label={`${memberIsRoot ? "主控结论" : formatMemberDisplayName(member.id, allRuns)}${doneMark}`}
                      selected={selected}
                      onPress={() => setSelectedMemberId(memberIsRoot ? null : member.id)}
                    />
                  );
                })}
              </ScrollView>
            ) : null}

            {workersRunningWave ? (
              <View
                style={{
                  padding: 12,
                  borderRadius: 10,
                  borderWidth: 1,
                  borderColor: theme.colors.accent,
                  backgroundColor: theme.colors.surface1,
                  gap: 10,
                }}
              >
                <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
                  <Icon name="Play" size={14} color={theme.colors.accent} />
                  <Text
                    style={{
                      color: theme.colors.foreground,
                      fontSize: textSize(theme, "base"),
                      fontWeight: "700",
                      flex: 1,
                      minWidth: 0,
                    }}
                  >
                    {`本波次运行中（${activeMembers.length} 名工蜂干活中）`}
                  </Text>
                  <ActivityIndicator size="small" color={theme.colors.accent} />
                </View>

                <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm"), lineHeight: 18 }}>
                  入口代理处于静默待命态，等全部工蜂收口后会自动汇总新版终稿；点击下方工蜂可直看实时流日志。
                </Text>

                <View style={{ flexDirection: "row", flexWrap: "wrap", gap: 6 }}>
                  {activeMembers.map((m) => (
                    <ChoiceChip
                      key={m.id}
                      theme={theme}
                      compact={false}
                      label={`${formatMemberDisplayName(m.id, allRuns)} ●`}
                      selected={false}
                      onPress={() => setSelectedMemberId(m.id)}
                    />
                  ))}
                </View>

                {latestWavePosts.length > 0 ? (
                  <View style={{ gap: 6 }}>
                    <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between" }}>
                      <Text
                        style={{
                          color: theme.colors.foreground,
                          fontSize: textSize(theme, "sm"),
                          fontWeight: "700",
                        }}
                      >
                        最新黑板动态
                      </Text>
                      <Pressable accessibilityRole="button" onPress={() => selectSection("board")}>
                        <Text style={{ color: theme.colors.accent, fontSize: textSize(theme, "sm"), fontWeight: "600" }}>
                          {`查看全部 (${posts.length})`}
                        </Text>
                      </Pressable>
                    </View>
                    {latestWavePosts.map((post) => {
                      const sender = formatMemberDisplayName(post.from_run, allRuns);
                      return (
                        <View
                          key={String(post.seq)}
                          style={{
                            padding: 8,
                            borderRadius: 8,
                            borderWidth: 1,
                            borderColor: theme.colors.border,
                            backgroundColor: theme.colors.surface0,
                            gap: 4,
                          }}
                        >
                          <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
                            <MetaChip theme={theme} label={`#${post.seq}`} />
                            <Text
                              style={{
                                color: theme.colors.foreground,
                                fontSize: textSize(theme, "sm"),
                                fontWeight: "600",
                                flex: 1,
                              }}
                            >
                              {sender}
                            </Text>
                            {formatRelativeTime(post.created_at) ? (
                              <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>
                                {formatRelativeTime(post.created_at)}
                              </Text>
                            ) : null}
                          </View>
                          <Text
                            numberOfLines={3}
                            style={{
                              color: theme.colors.foregroundMuted,
                              fontSize: textSize(theme, "sm"),
                              lineHeight: 17,
                            }}
                          >
                            {stripMarkdownToPlain(post.body || "")}
                          </Text>
                        </View>
                      );
                    })}
                  </View>
                ) : null}
              </View>
            ) : (
              <View
                style={{
                  padding: 12,
                  borderRadius: 10,
                  borderWidth: 1,
                  borderColor: anchorActive ? theme.colors.accent : theme.colors.border,
                  backgroundColor: theme.colors.surface1,
                  gap: 8,
                }}
              >
                <View style={{ flexDirection: "row", alignItems: "center", gap: 6, flexWrap: "wrap" }}>
                  <Icon
                    name={anchorActive ? "Play" : "Check"}
                    size={14}
                    color={anchorActive ? theme.colors.accent : theme.colors.statusSuccess}
                  />
                  <Text
                    style={{
                      color: theme.colors.foreground,
                      fontSize: textSize(theme, "base"),
                      fontWeight: "700",
                      flexGrow: 1,
                      flexShrink: 1,
                    }}
                  >
                    {isChildSelected
                      ? `成员输出 · ${anchorDisplayName}`
                      : anchorActive
                        ? "实时进展"
                        : conclusionMeta.isFallback
                          ? "收口兜底汇总"
                          : "最终结论"}
                  </Text>
                  {anchorActive ? <ActivityIndicator size="small" color={theme.colors.accent} /> : null}
                  {conclusionMeta.isFallback ? (
                    <MetaChip theme={theme} label="非 LLM 终稿" color={theme.colors.statusWarning} />
                  ) : null}
                  <MetaChip theme={theme} label={`共 ${turns.length} 轮`} />
                </View>

                {conclusionOrchestration ? (
                  <OrchestrationFactRow
                    theme={theme}
                    summary={conclusionOrchestration}
                    onSelectPeer={(id) => setSelectedMemberId(id === root.id ? null : id)}
                  />
                ) : null}

                {headline ? (
                  <Text style={{ color: theme.colors.accent, fontSize: textSize(theme, "sm"), lineHeight: 18 }}>
                    {headline}
                  </Text>
                ) : null}

                {anchorActive && liveLog.log ? (
                  <View
                    style={{
                      padding: 8,
                      borderRadius: 8,
                      borderWidth: 1,
                      borderColor: theme.colors.border,
                      backgroundColor: theme.colors.surface0,
                    }}
                  >
                    <Text
                      selectable
                      style={{
                        color: theme.colors.foreground,
                        fontSize: textSize(theme, "code"),
                        fontFamily: monoFontFamily(),
                        lineHeight: 17,
                      }}
                    >
                      {liveLog.log}
                    </Text>
                  </View>
                ) : null}

                {visibleConclusion ? (
                  <MarkdownText theme={theme} content={visibleConclusion} size="base" />
                ) : (
                  <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm"), lineHeight: 18 }}>
                    {anchorActive
                      ? "正在执行中，尚未生成本轮终稿，实时进展会自动刷新…"
                      : "该成员尚无文本结论输出，可切换「过程」或「黑板/Diff」查看详情。"}
                  </Text>
                )}

                {conclusionLong ? (
                  <View style={{ flexDirection: "row" }}>
                    <ConsoleButton
                      theme={theme}
                      compact={false}
                      label={showFullConclusion ? "收起长文" : `展开全文（共 ${conclusionText.length} 字）`}
                      icon={showFullConclusion ? "ChevronDown" : "ChevronRight"}
                      tone="neutral"
                      onPress={() => setShowFullConclusion((v) => !v)}
                    />
                  </View>
                ) : null}
              </View>
            )}

            <View
              style={{
                padding: 12,
                borderRadius: 10,
                borderWidth: 1,
                borderColor: theme.colors.border,
                backgroundColor: theme.colors.surface1,
                gap: 8,
              }}
            >
              <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 8 }}>
                <Text style={{ color: theme.colors.foreground, fontSize: textSize(theme, "base"), fontWeight: "700" }}>
                  整体进展
                </Text>
                <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>
                  {children.length > 0 ? "工蜂" : "成员"} {memberProg.done}/{memberProg.total} 完成
                  {memberProg.running > 0 ? ` · ${memberProg.running} 运行中` : ""}
                  {memberProg.queued > 0 ? ` · ${memberProg.queued} 排队` : ""}
                  {memberProg.failed > 0 ? ` · ${memberProg.failed} 失败` : ""}
                  {taskProg.total > 0 ? ` · 任务 ${taskProg.done}/${taskProg.total}` : ""}
                </Text>
              </View>
              <ProgressBar
                theme={theme}
                done={taskProg.total > 0 ? taskProg.done : memberProg.done}
                total={taskProg.total > 0 ? taskProg.total : memberProg.total}
                hasFailed={taskProg.failed > 0 || memberProg.failed > 0}
              />

              {visibleTasks.length > 0 ? (
                <View style={{ gap: 6, marginTop: 2 }}>
                  {visibleTasks.map((task) => {
                    const ownerLabel = task.owner_run_id
                      ? formatMemberDisplayName(task.owner_run_id, allRuns)
                      : "";
                    return (
                      <View
                        key={task.id}
                        style={{
                          padding: 8,
                          borderRadius: 8,
                          borderWidth: 1,
                          borderColor: task.status === "in_progress" ? theme.colors.accent : theme.colors.border,
                          backgroundColor: theme.colors.surface0,
                          gap: 4,
                        }}
                      >
                        <View style={{ flexDirection: "row", alignItems: "flex-start", gap: 6 }}>
                          <Text
                            numberOfLines={2}
                            style={{
                              color: theme.colors.foreground,
                              fontSize: textSize(theme, "sm"),
                              fontWeight: "600",
                              flex: 1,
                              minWidth: 0,
                            }}
                          >
                            {task.title}
                          </Text>
                          <MetaChip
                            theme={theme}
                            label={taskStatusLabel(task.status)}
                            color={
                              task.status === "done"
                                ? theme.colors.statusSuccess
                                : task.status === "in_progress"
                                  ? theme.colors.accent
                                  : task.status === "failed"
                                    ? theme.colors.statusDanger
                                    : undefined
                            }
                          />
                        </View>
                        {ownerLabel || task.assignee || (task.blocked_by && task.blocked_by.length > 0) ? (
                          <View style={{ flexDirection: "row", alignItems: "center", gap: 5, flexWrap: "wrap" }}>
                            {ownerLabel ? <MetaChip theme={theme} label={ownerLabel} /> : null}
                            {!ownerLabel && task.assignee ? <MetaChip theme={theme} label={`指派:${task.assignee}`} /> : null}
                            {(task.blocked_by ?? []).map((dep) => (
                              <MetaChip
                                key={dep}
                                theme={theme}
                                label={`依赖 ${dep}`}
                                color={theme.colors.statusWarning}
                              />
                            ))}
                          </View>
                        ) : null}
                        {task.result ? (
                          <Text
                            numberOfLines={3}
                            style={{
                              color: theme.colors.foregroundMuted,
                              fontSize: textSize(theme, "sm"),
                              lineHeight: 17,
                            }}
                          >
                            {stripMarkdownToPlain(task.result)}
                          </Text>
                        ) : null}
                      </View>
                    );
                  })}
                  {hiddenDoneTaskCount > 0 ? (
                    <View style={{ flexDirection: "row" }}>
                      <ConsoleButton
                        theme={theme}
                        compact={false}
                        label={`展开其余 ${hiddenDoneTaskCount} 条已完成任务`}
                        icon="ChevronRight"
                        tone="neutral"
                        onPress={() => setShowAllDoneTasks(true)}
                      />
                    </View>
                  ) : showAllDoneTasks && doneTaskList.length > 4 ? (
                    <View style={{ flexDirection: "row" }}>
                      <ConsoleButton
                        theme={theme}
                        compact={false}
                        label="收起历史已完成任务"
                        icon="ChevronDown"
                        tone="neutral"
                        onPress={() => setShowAllDoneTasks(false)}
                      />
                    </View>
                  ) : null}
                </View>
              ) : (
                <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>
                  无独立任务单，按成员自主协作推进（点「成员」可查看各工蜂输出与费用）。
                </Text>
              )}
            </View>

            {workersRunningWave && visibleConclusion ? (
              <View
                style={{
                  borderRadius: 10,
                  borderWidth: 1,
                  borderColor: theme.colors.border,
                  backgroundColor: theme.colors.surface1,
                }}
              >
                <Pressable
                  accessibilityRole="button"
                  accessibilityState={{ expanded: showPrevConclusion }}
                  onPress={() => setShowPrevConclusion((v) => !v)}
                  style={{
                    paddingHorizontal: 12,
                    paddingVertical: 10,
                    flexDirection: "row",
                    alignItems: "center",
                    gap: 6,
                  }}
                >
                  <Icon
                    name={showPrevConclusion ? "ChevronDown" : "ChevronRight"}
                    size={14}
                    color={theme.colors.foregroundMuted}
                  />
                  <Text
                    numberOfLines={1}
                    style={{
                      color: theme.colors.foregroundMuted,
                      fontSize: textSize(theme, "sm"),
                      fontWeight: "600",
                      flex: 1,
                    }}
                  >
                    {`上一轮收口结论（共 ${conclusionText.length} 字 · 本波次完成后自动更新）`}
                  </Text>
                </Pressable>
                {showPrevConclusion ? (
                  <View
                    style={{
                      paddingHorizontal: 12,
                      paddingBottom: 12,
                      paddingTop: 8,
                      borderTopWidth: 1,
                      borderTopColor: theme.colors.border,
                      gap: 8,
                    }}
                  >
                    <MarkdownText theme={theme} content={visibleConclusion} size="base" />
                    {conclusionLong ? (
                      <View style={{ flexDirection: "row" }}>
                        <ConsoleButton
                          theme={theme}
                          compact={false}
                          label={showFullConclusion ? "收起长文" : `展开全文（共 ${conclusionText.length} 字）`}
                          icon={showFullConclusion ? "ChevronDown" : "ChevronRight"}
                          tone="neutral"
                          onPress={() => setShowFullConclusion((v) => !v)}
                        />
                      </View>
                    ) : null}
                  </View>
                ) : null}
              </View>
            ) : null}

            <View style={{ flexDirection: "row", gap: 8, flexWrap: "wrap", alignItems: "center" }}>
              {anchorActive ? (
                <ConsoleButton
                  theme={theme}
                  compact={false}
                  label={confirmAction === "cancel" ? "确认取消？" : "取消"}
                  icon="Square"
                  tone="danger"
                  busy={runAction.isPending && runAction.variables?.action === "cancel"}
                  onPress={() => performAction(anchorId, "cancel")}
                />
              ) : null}
              {(familyActive || rootActive) && (root.mode === "swarm" || root.mode === "team" || children.length > 0) ? (
                <ConsoleButton
                  theme={theme}
                  compact={false}
                  label={confirmAction === "close" ? "确认关闭团队？" : "关闭团队"}
                  icon="X"
                  tone="warning"
                  busy={runAction.isPending && runAction.variables?.action === "close"}
                  onPress={() => performAction(root.id, "close")}
                />
              ) : null}
              {rootTerminal && anyFailed ? (
                <ConsoleButton
                  theme={theme}
                  compact={false}
                  label="重试失败分片"
                  icon="RefreshCw"
                  tone="accent"
                  busy={runAction.isPending && runAction.variables?.action === "retry-failed"}
                  onPress={() => performAction(root.id, "retry-failed")}
                />
              ) : null}
              {rootTerminal && !root.archived_at ? (
                <ConsoleButton
                  theme={theme}
                  compact={false}
                  label="归档"
                  icon="Archive"
                  tone="neutral"
                  busy={runAction.isPending && runAction.variables?.action === "archive"}
                  onPress={() => performAction(root.id, "archive")}
                />
              ) : null}
              {root.archived_at ? (
                <ConsoleButton
                  theme={theme}
                  compact={false}
                  label="恢复归档"
                  icon="RefreshCw"
                  tone="accent"
                  busy={runAction.isPending && runAction.variables?.action === "unarchive"}
                  onPress={() => performAction(root.id, "unarchive")}
                />
              ) : null}
            </View>
          </>
        ) : null}

        {section === "turns" ? (
          <View style={{ gap: 8 }}>
            {!isChildSelected && humanFollowupPosts.length > 0 ? (
              <View style={{ gap: 6 }}>
                {humanFollowupPosts.map((fp) => (
                  <View
                    key={`fp-${fp.seq}`}
                    style={{
                      padding: 10,
                      borderRadius: 8,
                      borderWidth: 1,
                      borderColor: theme.colors.statusWarning,
                      backgroundColor: theme.colors.surface1,
                      gap: 4,
                    }}
                  >
                    <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
                      <MetaChip theme={theme} label={`投递黑板 #${fp.seq}`} color={theme.colors.statusWarning} />
                      <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>
                        {formatRelativeTime(fp.created_at)}
                      </Text>
                    </View>
                    <Text selectable style={{ color: theme.colors.foreground, fontSize: textSize(theme, "sm"), lineHeight: 19 }}>
                      {fp.body}
                    </Text>
                  </View>
                ))}
              </View>
            ) : null}
            {turns.length === 0 ? (
              <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>暂无对话记录</Text>
            ) : (
              turns.map((turn, turnIdx) => {
                const key = String(turn.seq);
                const expanded = expandedTurns[key] ?? key === latestTurnSeq;
                const turnOrch = turnOrchestrations[turnIdx] ?? null;
                return (
                  <View
                    key={key}
                    style={{
                      borderRadius: 8,
                      borderWidth: 1,
                      borderColor: theme.colors.border,
                      backgroundColor: theme.colors.surface1,
                    }}
                  >
                    <Pressable
                      accessibilityRole="button"
                      accessibilityState={{ expanded }}
                      onPress={() =>
                        setExpandedTurns((prev) => ({ ...prev, [key]: !(prev[key] ?? key === latestTurnSeq) }))
                      }
                      style={{
                        minHeight: compact ? 40 : 34,
                        paddingHorizontal: 10,
                        paddingVertical: 8,
                        flexDirection: "row",
                        alignItems: "center",
                        gap: 6,
                      }}
                    >
                      <Icon
                        name={expanded ? "ChevronDown" : "ChevronRight"}
                        size={14}
                        color={theme.colors.foregroundMuted}
                      />
                      <Text style={{ color: theme.colors.foreground, fontSize: textSize(theme, "sm"), fontWeight: "700" }}>
                        T{turn.seq}
                      </Text>
                      <Text
                        numberOfLines={1}
                        style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm"), flex: 1 }}
                      >
                        {formatTurnTitle(turn)}
                      </Text>
                      {formatDurationShort(turn.duration_ms) ? (
                        <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>
                          {formatDurationShort(turn.duration_ms)}
                        </Text>
                      ) : null}
                      {turn.cost_usd ? (
                        <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>
                          {formatUsd(turn.cost_usd)}
                        </Text>
                      ) : null}
                    </Pressable>
                    {expanded ? (
                      <View
                        style={{
                          paddingHorizontal: 10,
                          paddingBottom: 10,
                          paddingTop: 8,
                          gap: 8,
                          borderTopWidth: 1,
                          borderTopColor: theme.colors.border,
                        }}
                      >
                        {extractCleanTurnPrompt(turn) ? (
                          <View
                            style={{
                              padding: 8,
                              borderRadius: 6,
                              backgroundColor: theme.colors.surface0,
                            }}
                          >
                            <Text
                              selectable
                              style={{
                                color: theme.colors.foregroundMuted,
                                fontSize: textSize(theme, "sm"),
                                lineHeight: 18,
                              }}
                            >
                              提问：{extractCleanTurnPrompt(turn)}
                            </Text>
                          </View>
                        ) : null}
                        {(turn.output || turn.error) && turnOrch ? (
                          <OrchestrationFactRow
                            theme={theme}
                            summary={turnOrch}
                            onSelectPeer={(id) => setSelectedMemberId(id === root.id ? null : id)}
                          />
                        ) : null}
                        {turn.output ? (
                          <MarkdownText theme={theme} content={turn.output} size="sm" />
                        ) : null}
                        {turn.error ? (
                          <Text
                            selectable
                            style={{
                              color: theme.colors.statusDanger,
                              fontSize: textSize(theme, "sm"),
                              lineHeight: 18,
                            }}
                          >
                            {turn.error}
                          </Text>
                        ) : null}
                      </View>
                    ) : null}
                  </View>
                );
              })
            )}

            {liveLog.log ? (
              <View style={{ gap: 4, marginTop: 4 }}>
                <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm"), fontWeight: "600" }}>
                  实时流日志
                </Text>
                <View
                  style={{
                    padding: 8,
                    borderRadius: 8,
                    borderWidth: 1,
                    borderColor: theme.colors.border,
                    backgroundColor: theme.colors.surface1,
                  }}
                >
                  <Text
                    selectable
                    style={{
                      color: theme.colors.foreground,
                      fontSize: textSize(theme, "code"),
                      fontFamily: monoFontFamily(),
                      lineHeight: 17,
                    }}
                  >
                    {liveLog.log}
                  </Text>
                </View>
              </View>
            ) : null}
          </View>
        ) : null}

        {section === "members" ? (
          <View style={{ gap: 8 }}>
            {allRuns.map((member) => {
              const selected = member.id === anchorRun.id;
              const memberIsRoot = member.id === root.id;
              const snippet = stripMarkdownToPlain(
                stripSwarmGoalBoilerplate(extractRunConclusion(member)),
              );
              const memberTokens = (member.input_tokens || 0) + (member.output_tokens || 0);
              const rawMemberLabel = (member.label ?? "").trim();
              const memberHeading = memberIsRoot
                ? rawMemberLabel && !isGenericSwarmLabel(rawMemberLabel)
                  ? `主控 · ${rawMemberLabel}`
                  : formatMemberDisplayName(member.id, allRuns)
                : `成员 · ${formatMemberDisplayName(member.id, allRuns)}`;
              return (
                <Pressable
                  key={member.id}
                  accessibilityRole="button"
                  accessibilityState={{ selected }}
                  onPress={() => {
                    setSelectedMemberId(memberIsRoot ? null : member.id);
                    selectSection("summary");
                  }}
                  style={{
                    padding: 10,
                    borderRadius: 10,
                    borderWidth: 1,
                    borderColor: selected ? theme.colors.accent : theme.colors.border,
                    backgroundColor: selected ? theme.colors.surface2 : theme.colors.surface1,
                    gap: 6,
                  }}
                >
                  <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
                    <Icon
                      name={memberIsRoot ? "Hexagon" : "Bot"}
                      size={14}
                      color={selected ? theme.colors.accent : theme.colors.foregroundMuted}
                    />
                    <Text
                      numberOfLines={1}
                      style={{
                        color: theme.colors.foreground,
                        fontSize: textSize(theme, "sm"),
                        fontWeight: "700",
                        flex: 1,
                      }}
                    >
                      {memberHeading}
                    </Text>
                    <StatusBadge theme={theme} status={member.status} />
                  </View>
                  <View style={{ flexDirection: "row", alignItems: "center", gap: 4, flexWrap: "wrap" }}>
                    <MetaChip theme={theme} label={`${runDisplayAgent(member)} / ${runDisplayModel(member)}`} />
                    {(member.cost_usd || 0) > 0 ? (
                      <MetaChip theme={theme} label={formatUsd(member.cost_usd || 0)} />
                    ) : null}
                    {memberTokens > 0 ? (
                      <MetaChip theme={theme} label={`${formatTokensCompact(memberTokens)} tok`} />
                    ) : null}
                  </View>
                  {snippet ? (
                    <Text
                      numberOfLines={3}
                      style={{
                        color: theme.colors.foregroundMuted,
                        fontSize: textSize(theme, "sm"),
                        lineHeight: 17,
                      }}
                    >
                      {snippet}
                    </Text>
                  ) : null}
                </Pressable>
              );
            })}
          </View>
        ) : null}

        {section === "board" ? (
          <View style={{ gap: 12 }}>
            <View style={{ gap: 6 }}>
              <Text style={{ color: theme.colors.foreground, fontSize: textSize(theme, "base"), fontWeight: "700" }}>
                共享黑板（{posts.length}）
              </Text>
              {posts.length === 0 ? (
                <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>
                  暂无黑板帖子
                </Text>
              ) : (
                [...posts]
                  .reverse()
                  .slice(0, visiblePostCount)
                  .map((post) => {
                    const postKey = String(post.seq);
                    const postExpanded = expandedPosts[postKey] === true;
                    const postChunk = truncateMarkdownSafely(post.body || "", 1200);
                    const postContent = postChunk.truncated && !postExpanded ? postChunk.text : post.body || "";
                    return (
                      <View
                        key={postKey}
                        style={{
                          padding: 10,
                          borderRadius: 8,
                          borderWidth: 1,
                          borderColor: theme.colors.border,
                          backgroundColor: theme.colors.surface1,
                          gap: 6,
                        }}
                      >
                        <View style={{ flexDirection: "row", alignItems: "center", gap: 6, flexWrap: "wrap" }}>
                          <MetaChip theme={theme} label={`#${post.seq}`} />
                          <Text
                            style={{
                              color: theme.colors.foreground,
                              fontSize: textSize(theme, "sm"),
                              fontWeight: "600",
                            }}
                          >
                            {formatMemberDisplayName(post.from_run, allRuns)}
                          </Text>
                          {post.kind ? <MetaChip theme={theme} label={post.kind} /> : null}
                          {post.tag ? <MetaChip theme={theme} label={post.tag} /> : null}
                          {formatRelativeTime(post.created_at) ? (
                            <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>
                              {formatRelativeTime(post.created_at)}
                            </Text>
                          ) : null}
                        </View>
                        <MarkdownText theme={theme} content={postContent} size="sm" />
                        {postChunk.truncated ? (
                          <View style={{ flexDirection: "row" }}>
                            <ConsoleButton
                              theme={theme}
                              compact={false}
                              label={postExpanded ? "收起帖子" : `展开全文（共 ${(post.body || "").length} 字）`}
                              icon={postExpanded ? "ChevronDown" : "ChevronRight"}
                              tone="neutral"
                              onPress={() => setExpandedPosts((prev) => ({ ...prev, [postKey]: !postExpanded }))}
                            />
                          </View>
                        ) : null}
                      </View>
                    );
                  })
              )}
              {posts.length > visiblePostCount ? (
                <View style={{ flexDirection: "row" }}>
                  <ConsoleButton
                    theme={theme}
                    compact={false}
                    label={`加载更早 30 条（已显示 ${visiblePostCount}/${posts.length}）`}
                    icon="ChevronDown"
                    tone="neutral"
                    onPress={() => setVisiblePostCount((n) => n + 30)}
                  />
                </View>
              ) : null}
            </View>

            <View style={{ gap: 6 }}>
              <Text style={{ color: theme.colors.foreground, fontSize: textSize(theme, "base"), fontWeight: "700" }}>
                代码改动 Diff
              </Text>
              {diff.isLoading ? (
                <ActivityIndicator color={theme.colors.foregroundMuted} />
              ) : diff.error ? (
                <Text style={{ color: theme.colors.statusDanger, fontSize: textSize(theme, "sm") }}>{diff.error}</Text>
              ) : diff.diff ? (
                <View
                  style={{
                    padding: 10,
                    borderRadius: 8,
                    borderWidth: 1,
                    borderColor: theme.colors.border,
                    backgroundColor: theme.colors.surface1,
                    gap: 6,
                  }}
                >
                  {diff.diff.branch_name ? (
                    <Text style={{ color: theme.colors.foreground, fontSize: textSize(theme, "sm"), fontWeight: "600" }}>
                      分支 {diff.diff.branch_name}
                      {diff.diff.base_ref ? ` · 基线 ${diff.diff.base_ref}` : ""}
                    </Text>
                  ) : null}
                  {!diff.diff.exists ? (
                    <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>
                      工作区不存在或已回收（纯只读/无改动自动清理）
                    </Text>
                  ) : !diff.diff.has_changes ? (
                    <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>
                      暂无未提交或领先变更
                    </Text>
                  ) : null}
                  {diff.diff.changed_files.map((file) => (
                    <Text
                      key={file}
                      style={{
                        color: theme.colors.foregroundMuted,
                        fontSize: textSize(theme, "code"),
                        fontFamily: monoFontFamily(),
                      }}
                    >
                      {file}
                    </Text>
                  ))}
                  {diff.diff.stat ? (
                    <Text
                      selectable
                      style={{
                        color: theme.colors.foregroundMuted,
                        fontSize: textSize(theme, "code"),
                        fontFamily: monoFontFamily(),
                        lineHeight: 16,
                      }}
                    >
                      {diff.diff.stat}
                    </Text>
                  ) : null}
                  {diff.diff.patch ? (
                    <Text
                      selectable
                      style={{
                        color: theme.colors.foreground,
                        fontSize: textSize(theme, "code"),
                        fontFamily: monoFontFamily(),
                        lineHeight: 16,
                      }}
                    >
                      {diff.diff.patch}
                    </Text>
                  ) : null}
                </View>
              ) : null}
            </View>
          </View>
        ) : null}
      </ScrollView>

      <View
        style={{
          borderTopWidth: 1,
          borderTopColor: theme.colors.border,
          backgroundColor: theme.colors.surface1,
          paddingHorizontal: pad,
          paddingVertical: 8,
          gap: 6,
        }}
      >
        {canDeliverBlackboard && !isChildSelected ? (
          <View style={{ flexDirection: "row", gap: 6, alignItems: "center", flexWrap: "wrap" }}>
            <ChoiceChip
              theme={theme}
              compact={false}
              label={getSwarmDeliverLabel("gateway", swarmSettled)}
              selected={deliver === "gateway"}
              onPress={() => selectDeliver("gateway")}
            />
            <ChoiceChip
              theme={theme}
              compact={false}
              label={getSwarmDeliverLabel("blackboard", swarmSettled)}
              selected={deliver === "blackboard"}
              onPress={() => selectDeliver("blackboard")}
            />
            {deliver === "blackboard" && swarmSettled
              ? buildSwarmWakeOptions(children.length, wakeWorkers).map((opt) => (
                  <ChoiceChip
                    key={String(opt.value)}
                    theme={theme}
                    compact={false}
                    label={opt.label}
                    selected={wakeWorkers === opt.value}
                    onPress={() => selectWakeWorkers(opt.value)}
                  />
                ))
              : null}
            {!swarmSettled && children.length > 0 ? (
              <>
                {children.length < MAX_SWARM_WORKERS ? (
                  <ChoiceChip
                    theme={theme}
                    compact={false}
                    label={scaleSwarm.isPending ? "扩容中…" : "+1 工蜂"}
                    selected={false}
                    onPress={() => {
                      if (scaleSwarm.isPending) return;
                      void scaleSwarm
                        .mutateAsync({ id: root.id, add: 1 })
                        .then(() => void refresh())
                        .catch(() => {});
                    }}
                  />
                ) : null}
                {activeMembers.length >= 2 ? (
                  <ChoiceChip
                    theme={theme}
                    compact={false}
                    label="-1 缩容"
                    selected={false}
                    onPress={() => {
                      if (scaleSwarm.isPending) return;
                      void scaleSwarm
                        .mutateAsync({ id: root.id, target: activeMembers.length - 1 })
                        .then(() => void refresh())
                        .catch(() => {});
                    }}
                  />
                ) : null}
              </>
            ) : null}
          </View>
        ) : null}
        <Text numberOfLines={1} style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm") }}>
          {steerHint}
        </Text>
        {steerRun.error ? (
          <Text style={{ color: theme.colors.statusDanger, fontSize: textSize(theme, "sm") }}>
            {errorText(steerRun.error)}
          </Text>
        ) : null}
        <View style={{ flexDirection: "row", alignItems: "flex-end", gap: 8 }}>
          <TextInput
            value={steerText}
            onChangeText={handleSteerTextChange}
            placeholder={steerPlaceholder}
            placeholderTextColor={theme.colors.foregroundMuted}
            multiline
            style={{
              flex: 1,
              minHeight: compact ? 38 : 36,
              maxHeight: 110,
              paddingHorizontal: 10,
              paddingVertical: 7,
              borderRadius: 8,
              borderWidth: 1,
              borderColor: theme.colors.border,
              backgroundColor: theme.colors.surface0,
              color: theme.colors.foreground,
              fontSize: textSize(theme, "base"),
            }}
          />
          <ConsoleButton
            theme={theme}
            compact={compact}
            label="发送"
            icon="Send"
            tone="accent"
            disabled={!steerText.trim() || childSteerBlocked}
            busy={steerRun.isPending}
            onPress={sendSteer}
          />
        </View>
      </View>
    </View>
  );
}
