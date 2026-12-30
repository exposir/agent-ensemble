import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { TopologyNode } from "../lib/topology-layout";
import type { Run, TeamTask } from "../types";
import { ActiveWaveSection } from "./ActiveWaveSection";
import { TeamTaskBoardCard } from "./TeamTaskBoardCard";
import { TopologyInspectorDrawer } from "./topology/TopologyInspectorDrawer";

afterEach(() => {
  cleanup();
});

const longTask: TeamTask = {
  id: "task_f599043d",
  root_run_id: "run_root_1",
  project_id: "proj_1",
  title: "红队审视与综合评估：反证前述全部发现并给出可执行路线图",
  body: "详细任务契约",
  status: "open",
  priority: 80,
  assignee: "red-team-dd",
  owner_run_id: "",
  blocked_by: [
    "task_8dec64ed",
    "task_23e332e8",
    "task_091d3586",
    "task_aabbccdd",
  ],
  result: "",
  created_by: "run_root_1",
  created_at: "2026-12-30T08:00:00Z",
  updated_at: "2026-12-30T08:00:00Z",
};

describe("TeamTaskBoardCard and Flexbox anti-squeeze regressions", () => {
  it("separates TeamTaskBoardCard title row from meta/blocked_by row and renders per-dependency wrapping chips", () => {
    render(
      <TeamTaskBoardCard
        rootRunId="run_root_1"
        tasks={[longTask]}
        resolveActor={(id) => id || ""}
        allowAdd={false}
        onRefresh={vi.fn()}
      />,
    );

    const item = screen.getByTestId("task-board-item-task_f599043d");
    const mainRow = within(item).getByTestId("task-board-main-row");
    const metaRow = within(item).getByTestId("task-board-meta-row");

    // Main row must NOT mix flex-wrap with min-w-0 flex-1 (prevents 0px basis vertical squeeze).
    expect(mainRow).not.toHaveClass("flex-wrap");
    expect(mainRow).toHaveClass("flex", "items-start");

    const titleEl = within(mainRow).getByText(longTask.title);
    expect(titleEl).toHaveClass("min-w-0", "flex-1", "break-words");

    const assigneeText = within(mainRow).getByText("指派:red-team-dd");
    expect(assigneeText).toHaveClass("truncate");
    expect(assigneeText.closest("span.max-w-\\[160px\\]")).not.toBeNull();

    // Dependencies and task ID live in the separate wrapping meta row as individual chips.
    expect(within(mainRow).queryByText("task_8dec64ed")).toBeNull();
    expect(metaRow).toHaveClass("flex-wrap");
    expect(within(metaRow).getByText("task_f599043d")).toBeInTheDocument();
    for (const dep of longTask.blocked_by!) {
      expect(within(metaRow).getByText(dep)).toBeInTheDocument();
    }
    expect(
      within(metaRow).queryByText(/task_8dec64ed, task_23e332e8/),
    ).toBeNull();
  });

  it("avoids flex-wrap + flex-1 squeeze in ActiveWaveSection task preview rows", () => {
    const rootRun: Run = {
      id: "run_root_1",
      project_id: "proj_1",
      depth: 0,
      mode: "swarm",
      label: "无组长蜂群",
      goal: "评估方案",
      sandbox_mode: "worktree",
      status: "idle",
      priority: 70,
      cost_usd: 0,
      input_tokens: 0,
      output_tokens: 0,
      duration_ms: 0,
      created_by: "human",
      created_at: "2026-12-30T08:00:00Z",
      updated_at: "2026-12-30T08:00:00Z",
    };
    const childRun: Run = {
      ...rootRun,
      id: "run_peer_1",
      parent_run_id: "run_root_1",
      depth: 1,
      label: "very-long-specialist-peer-label-name",
      status: "running",
    };
    const activeTask: TeamTask = {
      ...longTask,
      id: "task_wave_1",
      status: "in_progress",
      owner_run_id: "run_peer_1",
    };

    render(
      <ActiveWaveSection
        curRun={rootRun}
        childRuns={[childRun]}
        activeChildRuns={[childRun]}
        followupBoardPosts={[]}
        activeWaveTasks={[activeTask]}
        latestWavePosts={[]}
        totalTeamPosts={0}
        liveHeadlines={{}}
        resolveActor={() => "very-long-specialist-peer-label-name"}
        onSelectRun={vi.fn()}
        onOpenBoard={vi.fn()}
      />,
    );

    const row = screen.getByTestId("active-wave-task-task_wave_1");
    expect(row).not.toHaveClass("flex-wrap");
    const ownerEl = within(row).getByText(
      "@very-long-specialist-peer-label-name",
    );
    expect(ownerEl).toHaveClass("truncate");
    expect(ownerEl.closest("span.max-w-\\[140px\\]")).not.toBeNull();
  });

  it("renders per-dependency chips and break-words title in TopologyInspectorDrawer task cards", () => {
    const taskNode: TopologyNode = {
      id: longTask.id,
      clusterId: "run_root_1",
      projectName: "demo",
      kind: "task",
      x: 0,
      y: 0,
      width: 220,
      height: 100,
      depth: 1,
      task: longTask,
      claimedTasks: [longTask],
      clusterTasks: [longTask],
      clusterPosts: [],
      approvals: [],
      rollup: {
        projectName: "demo",
        totalAgents: 1,
        runningAgents: 1,
        idleAgents: 0,
        pendingAgents: 0,
        doneAgents: 0,
        failedAgents: 0,
        totalTurns: 1,
        totalTokens: 0,
        totalCostUsd: 0,
        postsCount: 0,
        peerMailCount: 0,
        noWakeCount: 0,
        hasDecision: false,
        approvalsCount: 0,
        deniedApprovalsCount: 0,
        tasksTotal: 1,
        tasksDone: 0,
        effectiveStatus: "running",
      },
    };

    render(
      <TopologyInspectorDrawer
        inspectedNode={taskNode}
        inspectedEdge={null}
        posts={[]}
        runLabelMap={new Map()}
        quickMessage=""
        sendingQuick={false}
        onChangeQuickMessage={vi.fn()}
        onQuickSend={vi.fn()}
        onOpenInWorkspace={vi.fn()}
        onClose={vi.fn()}
        onRefresh={vi.fn()}
      />,
    );

    const depsBox = screen.getByTestId("drawer-task-deps");
    expect(depsBox).toHaveClass("flex-wrap");
    for (const dep of longTask.blocked_by!) {
      expect(within(depsBox).getByText(dep)).toBeInTheDocument();
    }
    const drawerTitle = screen
      .getAllByText(longTask.title)
      .find((el) => el.classList.contains("break-words"));
    expect(drawerTitle).toBeDefined();
    expect(drawerTitle).toHaveClass("min-w-0", "flex-1", "break-words");
  });
});
