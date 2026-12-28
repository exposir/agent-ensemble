import type {
  PluginClientContext,
  PluginScreenProps,
  PluginWorkspacePanelProps,
} from "@getpaseo/plugin/client";
import React from "react";
import { EnsembleConsoleScreen } from "./client/console-screen";
import { EnsembleSettingsScreen } from "./client/settings";
import {
  EnsembleComposerPill,
  EnsembleSidebarItem,
  EnsembleWorkspaceBadge,
} from "./client/sidebar";
import { EnsembleWorkspacePanel } from "./client/workspace-panel";
import { createRunRpc, getOverviewRpc } from "./shared/contracts";
import { matchProjectByDirectory } from "./shared/helpers";

const CONSOLE_SCREEN_ID = "console";
const SETTINGS_SCREEN_ID = "preferences";

export default function contribute(client: PluginClientContext) {
  const openSettings =
    typeof client.openSettings === "function" ? () => client.openSettings(SETTINGS_SCREEN_ID) : undefined;

  function ConsoleScreenHost(props: PluginScreenProps) {
    return <EnsembleConsoleScreen {...props} openSettings={openSettings} />;
  }

  function WorkspacePanelHost(props: PluginWorkspacePanelProps) {
    return <EnsembleWorkspacePanel {...props} openSettings={openSettings} />;
  }

  const stopScreen = client.addScreen({
    id: CONSOLE_SCREEN_ID,
    title: "Agent Ensemble",
    Component: ConsoleScreenHost,
  });

  const stopSidebar = client.addSidebarHeaderItem({
    id: "ensemble",
    title: "Agent Ensemble",
    Component: EnsembleSidebarItem,
  });

  const stopBadge = client.addWorkspaceRowBadgeItem({
    id: "ensemble-badge",
    title: "Agent Ensemble",
    icon: "Hexagon",
    Component: EnsembleWorkspaceBadge,
  });

  const stopPanel = client.addWorkspacePanel({
    id: "ensemble",
    title: "Agent Ensemble",
    icon: "Hexagon",
    locations: ["workspace", "explorer"],
    Component: WorkspacePanelHost,
  });

  const stopPill =
    typeof client.addComposerPillItem === "function"
      ? client.addComposerPillItem({
          id: "ensemble-pill",
          title: "Agent Ensemble",
          Component: EnsembleComposerPill,
        })
      : () => {};

  const stopCommand = client.addCommandCenterItem({
    id: "open-ensemble-console",
    title: "打开 Agent Ensemble 控制台",
    icon: "Hexagon",
    keywords: ["ensemble", "swarm", "team", "agents", "蜂群", "团队", "控制台"],
    context: "global",
    onSelect(context) {
      context.openScreen({ screenId: CONSOLE_SCREEN_ID });
    },
  });

  const stopSlash = client.addSlashCommand({
    name: "ensemble",
    description: "以无组长蜂群自动模式在当前工作区派发任务并打开控制台",
    argumentHint: "<目标>",
    context: "workspace",
    async onSubmit(context) {
      const goal = context.args.trim();
      let matchedProjectId: string | null = null;
      try {
        const overview = await context.rpc(getOverviewRpc, {});
        if (!overview.online || !overview.data) {
          context.openScreen({ screenId: CONSOLE_SCREEN_ID });
          return;
        }
        const project = matchProjectByDirectory(overview.data.projects, context.workspace.directory);
        if (!project) {
          context.openScreen({ screenId: CONSOLE_SCREEN_ID });
          return;
        }
        matchedProjectId = project.id;
        if (!goal) {
          context.openScreen({ screenId: CONSOLE_SCREEN_ID, params: { projectId: project.id } });
          return;
        }
        const created = await context.rpc(createRunRpc, {
          projectId: project.id,
          mode: "swarm",
          goal,
          workers: 0,
        });
        context.openScreen({
          screenId: CONSOLE_SCREEN_ID,
          params: { runId: created.run.id, projectId: project.id },
        });
      } catch {
        context.openScreen({
          screenId: CONSOLE_SCREEN_ID,
          params: matchedProjectId ? { projectId: matchedProjectId } : {},
        });
      }
    },
  });

  const stopSettings = client.addSettingsScreen({
    id: SETTINGS_SCREEN_ID,
    title: "Agent Ensemble",
    icon: "Settings",
    Component: EnsembleSettingsScreen,
  });

  return () => {
    void stopSettings();
    void stopSlash();
    void stopCommand();
    void stopPill();
    void stopPanel();
    void stopBadge();
    void stopSidebar();
    void stopScreen();
  };
}
