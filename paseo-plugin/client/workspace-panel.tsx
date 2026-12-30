import type { PluginWorkspacePanelProps } from "@getpaseo/plugin/client";
import { useWorkspace } from "@getpaseo/plugin/client";
import { Icon } from "@getpaseo/plugin/client/ui";
import React, { useCallback, useEffect, useState } from "react";
import { Text, View } from "react-native";
import {
  getRememberedWorkspaceShowGlobal,
  rememberWorkspaceShowGlobal,
  summarizeProjectActivity,
} from "../shared/helpers";
import { EnsembleConsole } from "./console-screen";
import { ConsoleButton, PluginErrorBoundary, textSize } from "./ui-kit";
import { useEnsembleOverviewSnapshot } from "./use-ensemble";

export interface EnsembleWorkspacePanelProps extends PluginWorkspacePanelProps {
  openSettings?: () => void;
}

export function EnsembleWorkspacePanel({
  theme,
  layout,
  workspaceId,
  openScreen,
  openSettings,
}: EnsembleWorkspacePanelProps) {
  const directory = useWorkspace(workspaceId, (w) => w.directory);
  const { overview, isLoading } = useEnsembleOverviewSnapshot();
  const [showGlobal, setShowGlobalState] = useState<boolean>(() =>
    getRememberedWorkspaceShowGlobal(workspaceId),
  );

  useEffect(() => {
    setShowGlobalState(getRememberedWorkspaceShowGlobal(workspaceId));
  }, [workspaceId]);

  const setShowGlobal = useCallback(
    (next: boolean) => {
      setShowGlobalState(rememberWorkspaceShowGlobal(workspaceId, next));
    },
    [workspaceId],
  );
  const { project } = summarizeProjectActivity(overview ?? undefined, directory);
  const compact = layout.compact;

  if (project || showGlobal) {
    return (
      <PluginErrorBoundary theme={theme} resetKey={workspaceId} title="Agent Ensemble 面板异常">
        <EnsembleConsole
          theme={theme}
          compact={compact}
          initialProjectId={project?.id ?? null}
          lockedProjectId={showGlobal ? null : (project?.id ?? null)}
          workspaceProjectId={project?.id ?? null}
          onUnlockProject={() => setShowGlobal(true)}
          onRelockProject={project ? () => setShowGlobal(false) : undefined}
          openSettings={openSettings}
        />
      </PluginErrorBoundary>
    );
  }

  return (
    <View
      style={{
        flex: 1,
        backgroundColor: theme.colors.surface0,
        padding: compact ? 12 : 16,
        gap: 12,
      }}
    >
      <View style={{ flexDirection: "row", alignItems: "center", gap: 8 }}>
        <Icon name="Hexagon" size={18} color={theme.colors.accent} />
        <Text style={{ color: theme.colors.foreground, fontSize: textSize(theme, "lg"), fontWeight: "700" }}>
          Agent Ensemble
        </Text>
      </View>
      <Text
        style={{
          color: theme.colors.foregroundMuted,
          fontSize: textSize(theme, "base"),
          lineHeight: 20,
        }}
      >
        {isLoading
          ? "正在匹配当前工作区…"
          : directory
            ? `当前工作区 ${directory} 尚未注册到 Agent Ensemble。`
            : "无法读取当前工作区目录。"}
      </Text>
      <View style={{ flexDirection: "row", gap: 8, flexWrap: "wrap" }}>
        <ConsoleButton
          theme={theme}
          compact={compact}
          label="切到全局视图"
          icon="Layers"
          tone="accent"
          onPress={() => setShowGlobal(true)}
        />
        {typeof openScreen === "function" ? (
          <ConsoleButton
            theme={theme}
            compact={compact}
            label="打开全屏控制台"
            icon="Hexagon"
            tone="neutral"
            onPress={() => openScreen({ screenId: "console" })}
          />
        ) : null}
      </View>
    </View>
  );
}
