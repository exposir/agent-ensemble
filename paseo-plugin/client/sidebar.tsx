import {
  useWorkspace,
  type PluginComposerPillItemProps,
  type PluginSidebarItemProps,
} from "@getpaseo/plugin/client";
import { ComposerPill, SidebarRow } from "@getpaseo/plugin/client/ui";
import React from "react";
import { Text, View } from "react-native";
import {
  formatConsoleActivitySummary,
  formatUsd,
  groupRunFamilies,
  resolveComposerPillDisplay,
} from "../shared/helpers";
import { textSize } from "./ui-kit";
import { useEnsembleOverview, useEnsembleOverviewSnapshot } from "./use-ensemble";

export function EnsembleSidebarItem({ theme, currentScreen, openScreen }: PluginSidebarItemProps) {
  const { online, overview, isLoading } = useEnsembleOverview();

  const activeGroups = overview ? groupRunFamilies(overview.runs) : [];
  const activeSessionCount = activeGroups.filter((g) => g.activeCount > 0).length;
  const pendingApprovals = overview ? overview.approvals.filter((a) => a.status === "pending").length : 0;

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
  } else if (activeSessionCount > 0) {
    summary = formatConsoleActivitySummary(activeGroups);
    tone = theme.colors.accent;
  } else if (overview) {
    const spend = overview.stats.total_spend_usd;
    summary = spend > 0 ? `${overview.projects.length} 项目 · ${formatUsd(spend)}` : `${overview.projects.length} 项目`;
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

export function EnsembleComposerPill({ workspaceId, openScreen }: PluginComposerPillItemProps) {
  const directory = useWorkspace(workspaceId, (w) => w.directory);
  const { online, overview } = useEnsembleOverviewSnapshot();
  const { label, icon, projectId } = resolveComposerPillDisplay(overview, online, directory);

  return (
    <ComposerPill
      icon={icon}
      label={label}
      title="打开 Agent Ensemble 控制台"
      onPress={() =>
        openScreen({
          screenId: "console",
          params: projectId ? { projectId } : {},
        })
      }
    />
  );
}
