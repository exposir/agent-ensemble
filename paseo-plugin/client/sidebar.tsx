import {
  useWorkspace,
  type PluginComposerPillItemProps,
  type PluginSidebarItemProps,
} from "@getpaseo/plugin/client";
import { ComposerPill, SidebarRow } from "@getpaseo/plugin/client/ui";
import React from "react";
import { Text, View } from "react-native";
import {
  resolveComposerPillDisplay,
  resolveSidebarTrailingBadge,
  type SidebarBadgeTone,
} from "../shared/helpers";
import { textSize } from "./ui-kit";
import { useEnsembleOverview, useEnsembleOverviewSnapshot } from "./use-ensemble";

function sidebarBadgeColor(theme: PluginSidebarItemProps["theme"], tone: SidebarBadgeTone): string {
  switch (tone) {
    case "danger":
      return theme.colors.statusDanger;
    case "warning":
      return theme.colors.statusWarning;
    case "accent":
      return theme.colors.accent;
    default:
      return theme.colors.foregroundMuted;
  }
}

export function EnsembleSidebarItem({ theme, currentScreen, openScreen }: PluginSidebarItemProps) {
  const { online, overview, isLoading } = useEnsembleOverview();
  const badge = resolveSidebarTrailingBadge(overview, online, isLoading);
  const badgeColor = badge ? sidebarBadgeColor(theme, badge.tone) : theme.colors.foregroundMuted;

  return (
    <SidebarRow
      icon="Hexagon"
      label="Agent Ensemble"
      active={currentScreen?.screenId === "console"}
      onPress={() => openScreen({ screenId: "console" })}
      trailing={
        badge ? (
          <View
            style={{
              flexDirection: "row",
              alignItems: "center",
              gap: 4,
              flexShrink: 0,
              paddingHorizontal: 6,
              paddingVertical: 2,
              borderRadius: 999,
              borderWidth: 1,
              borderColor: badgeColor,
              backgroundColor: theme.colors.surface1,
            }}
          >
            <View style={{ width: 5, height: 5, borderRadius: 2.5, backgroundColor: badgeColor }} />
            <Text
              numberOfLines={1}
              style={{
                color: badgeColor,
                fontSize: Math.max(10, textSize(theme, "sm") - 1),
                fontWeight: "600",
              }}
            >
              {badge.label}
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
