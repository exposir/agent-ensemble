import {
  useWorkspace,
  type PluginComposerPillItemProps,
  type PluginSidebarItemProps,
  type PluginWorkspaceRowBadgeItemProps,
} from "@getpaseo/plugin/client";
import { ComposerPill, SidebarRow, WorkspaceRowBadge } from "@getpaseo/plugin/client/ui";
import React from "react";
import { Text, View } from "react-native";
import { formatUsd, isActiveStatus, summarizeProjectActivity } from "../shared/helpers";
import { textSize } from "./ui-kit";
import { useEnsembleOverview, useEnsembleOverviewSnapshot } from "./use-ensemble";

export function EnsembleSidebarItem({ theme, currentScreen, openScreen }: PluginSidebarItemProps) {
  const { online, overview, isLoading } = useEnsembleOverview();

  const activeRuns = overview ? overview.runs.filter((r) => isActiveStatus(r.status)) : [];
  const pendingApprovals = overview ? overview.approvals.filter((a) => a.status === "pending").length : 0;
  const activeProjects = new Set(activeRuns.map((r) => r.project_id)).size;

  let summary = "";
  let tone = theme.colors.foregroundMuted;
  if (isLoading && !overview) {
    summary = "…";
  } else if (!online) {
    summary = "离线";
    tone = theme.colors.statusDanger;
  } else if (pendingApprovals > 0) {
    summary = `${pendingApprovals} 待审`;
    tone = theme.colors.statusWarning;
  } else if (activeRuns.length > 0) {
    summary = `${activeRuns.length} 运行中`;
    tone = theme.colors.accent;
  } else if (overview) {
    const projects = activeProjects > 0 ? `${activeProjects} 活跃项目` : `${overview.projects.length} 项目`;
    summary = `${projects} · ${formatUsd(overview.stats.total_spend_usd)}`;
  }

  return (
    <SidebarRow
      icon="Hexagon"
      label="Agent Ensemble"
      active={currentScreen?.screenId === "console"}
      onPress={() => openScreen({ screenId: "console" })}
      trailing={
        summary ? (
          <View style={{ flexDirection: "row", alignItems: "center", gap: 4 }}>
            <View style={{ width: 6, height: 6, borderRadius: 3, backgroundColor: tone }} />
            <Text numberOfLines={1} style={{ color: tone, fontSize: textSize(theme, "sm") }}>
              {summary}
            </Text>
          </View>
        ) : null
      }
    />
  );
}

export function EnsembleWorkspaceBadge({ workspaceId }: PluginWorkspaceRowBadgeItemProps) {
  const directory = useWorkspace(workspaceId, (w) => w.directory);
  const { overview } = useEnsembleOverviewSnapshot();
  const { activeRuns, pendingApprovals } = summarizeProjectActivity(overview ?? undefined, directory);

  if (pendingApprovals > 0) {
    return <WorkspaceRowBadge icon="ShieldAlert" label={`${pendingApprovals} 待审`} tone="warning" />;
  }
  if (activeRuns > 0) {
    return <WorkspaceRowBadge icon="Hexagon" label={`${activeRuns} 运行中`} tone="info" />;
  }
  return null;
}

export function EnsembleComposerPill({ workspaceId, openScreen }: PluginComposerPillItemProps) {
  const directory = useWorkspace(workspaceId, (w) => w.directory);
  const { online, overview } = useEnsembleOverviewSnapshot();
  const { project, activeRuns, pendingApprovals } = summarizeProjectActivity(
    overview ?? undefined,
    directory,
  );
  const totalActive = overview ? overview.runs.filter((r) => isActiveStatus(r.status)).length : 0;
  const totalPending = overview ? overview.approvals.filter((a) => a.status === "pending").length : 0;

  let label = "Ensemble";
  let icon = "Hexagon";
  if (!online && overview === null) {
    label = "Ensemble";
  } else if (pendingApprovals > 0 || totalPending > 0) {
    label = `Ensemble · ${pendingApprovals || totalPending} 待审`;
    icon = "ShieldAlert";
  } else if (activeRuns > 0) {
    label = `Ensemble · ${activeRuns} 运行中`;
  } else if (totalActive > 0) {
    label = `Ensemble · ${totalActive} 运行中`;
  }

  return (
    <ComposerPill
      icon={icon}
      label={label}
      title="打开 Agent Ensemble 控制台"
      onPress={() =>
        openScreen({
          screenId: "console",
          params: project ? { projectId: project.id } : {},
        })
      }
    />
  );
}
