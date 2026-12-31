import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ComposerBar } from "../components/ComposerBar";
import { buildSwarmWakeOptions } from "../lib/composer-options";
import {
  isGenericSwarmLabel,
  runDisplayTitle,
  stripSwarmGoalBoilerplate,
} from "../lib/run-display";
import { runAgentLabel, runModelLabel } from "../lib/utils";
import {
  DEFAULT_TOPOLOGY_PREFS,
  useEnsembleStore,
} from "../store/use-ensemble-store";
import type { Project, Run } from "../types";

const project: Project = {
  id: "proj_1",
  name: "agent-ensemble",
  path: "/Users/expo/ai-home/repos/agent-ensemble",
  default_agent: "claude",
  default_model: "group/deepseek1214",
  sandbox_mode: "worktree",
  max_parallel: 3,
  max_depth: 2,
  max_budget_usd: 50,
  budget_used_usd: 0,
  created_at: "2026-12-28T00:00:00Z",
  updated_at: "2026-12-28T00:00:00Z",
};

function mockCreateRunFetch() {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    if (String(input) === "/api/runs" && init?.method === "POST") {
      return {
        ok: true,
        status: 200,
        json: async () => ({ id: "run_new", project_id: "proj_1", depth: 0, status: "pending" }),
      };
    }
    return { ok: true, status: 200, json: async () => ({}) };
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function lastCreateRunBody(fetchMock: ReturnType<typeof vi.fn>) {
  const call = fetchMock.mock.calls.find(
    ([u, init]) => String(u) === "/api/runs" && (init as RequestInit)?.method === "POST",
  );
  expect(call).toBeTruthy();
  return JSON.parse(String((call![1] as RequestInit).body)) as Record<string, unknown>;
}

describe("Composer defaults and legacy model migration", () => {
  beforeEach(() => {
    useEnsembleStore.setState({
      agentCli: "",
      model: "",
      composerModelVersion: 2,
      runMode: "team",
      swarmWorkers: 0,
      swarmDeliver: "gateway",
      swarmWakeWorkers: 0,
      sandboxMode: "",
      topologyPrefs: { ...DEFAULT_TOPOLOGY_PREFS },
      boardScope: "session",
      archivedOpen: false,
      composerDrafts: {},
      verifyOpen: false,
      verifyCmd: "",
      composerMode: "goal",
      selectedRunId: null,
    });
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("defaults to layered backend selection and sends agent_cli/model as undefined", async () => {
    const initial = useEnsembleStore.getInitialState();
    expect(initial.agentCli).toBe("");
    expect(initial.model).toBe("");
    expect(initial.composerModelVersion).toBe(2);

    const fetchMock = mockCreateRunFetch();
    render(<ComposerBar curRun={null} curProj={project} onRefresh={vi.fn()} />);

    expect(screen.getByTitle("底层 Agent 引擎")).toHaveTextContent("agy (默认)");
    expect(screen.getByTitle("推理模型")).toHaveTextContent("Neon High (默认)");

    const area = screen.getByPlaceholderText(/输入任务/);
    fireEvent.change(area, { target: { value: "默认分层新会话" } });
    fireEvent.keyDown(area, { key: "Enter" });

    await waitFor(() => expect(lastCreateRunBody(fetchMock)).toBeTruthy());
    const body = lastCreateRunBody(fetchMock);
    expect(body).toMatchObject({ project_id: "proj_1", mode: "team" });
    expect(body.agent_cli).toBeUndefined();
    expect(body.model).toBeUndefined();
    expect("agent_cli" in body).toBe(false);
    expect("model" in body).toBe(false);
  });

  it("keeps an explicit claude agent selection instead of normalizing it to empty", async () => {
    const fetchMock = mockCreateRunFetch();
    render(<ComposerBar curRun={null} curProj={project} onRefresh={vi.fn()} />);

    fireEvent.click(screen.getByTitle("底层 Agent 引擎"));
    const claudeOption = screen
      .getAllByRole("option")
      .find((opt) => opt.textContent?.includes("Peer 持久会话 · 默认经 magpie"));
    expect(claudeOption).toBeTruthy();
    fireEvent.click(claudeOption!);

    expect(useEnsembleStore.getState().agentCli).toBe("claude");
    expect(screen.getByTitle("底层 Agent 引擎")).toHaveTextContent(/^claude/);

    fireEvent.click(screen.getByTitle("推理模型"));
    const neonOption = screen
      .getAllByRole("option")
      .find((opt) => opt.textContent?.includes("高阶推理统一默认"));
    expect(neonOption).toBeTruthy();
    fireEvent.click(neonOption!);
    expect(useEnsembleStore.getState().model).toBe("gemini-4-neon-high");

    const area = screen.getByPlaceholderText(/输入任务/);
    fireEvent.change(area, { target: { value: "显式 claude 主控" } });
    fireEvent.keyDown(area, { key: "Enter" });

    await waitFor(() => expect(lastCreateRunBody(fetchMock)).toBeTruthy());
    const body = lastCreateRunBody(fetchMock);
    expect(body.agent_cli).toBe("claude");
    expect(body.model).toBe("gemini-4-neon-high");
  });

  it("migrates legacy persisted group/deepseek1214 once while honoring v2 manual choices", () => {
    const merge = useEnsembleStore.persist.getOptions().merge!;
    const current = useEnsembleStore.getState();

    const legacyNoVersion = merge({ model: "group/deepseek1214" }, current);
    expect(legacyNoVersion.model).toBe("");
    expect(legacyNoVersion.composerModelVersion).toBe(2);
    expect(typeof legacyNoVersion.setOverview).toBe("function");

    const legacyV1 = merge(
      { model: "group/deepseek1214", composerModelVersion: 1 },
      current,
    );
    expect(legacyV1.model).toBe("");
    expect(legacyV1.composerModelVersion).toBe(2);

    const v2Manual = merge(
      { model: "group/deepseek1214", composerModelVersion: 2 },
      current,
    );
    expect(v2Manual.model).toBe("group/deepseek1214");
    expect(v2Manual.composerModelVersion).toBe(2);

    const legacyOtherModel = merge({ model: "claude-sonnet-4-6" }, current);
    expect(legacyOtherModel.model).toBe("claude-sonnet-4-6");
    expect(legacyOtherModel.composerModelVersion).toBe(2);

    const emptyLegacy = merge({}, current);
    expect(emptyLegacy.model).toBe("");
    expect(emptyLegacy.composerModelVersion).toBe(2);

    const partialize = useEnsembleStore.persist.getOptions()
      .partialize as unknown as (s: typeof current) => Record<string, unknown>;
    const persisted = partialize({
      ...current,
      agentCli: "claude",
      model: "gpt-5.4",
      composerModelVersion: 2,
    });
    expect(persisted.agentCli).toBe("claude");
    expect(persisted.model).toBe("gpt-5.4");
    expect(persisted.composerModelVersion).toBe(2);
  });

  it("displays unified agy / gemini-4-neon-high defaults across all run depths", () => {
    expect(runAgentLabel({ depth: 0 })).toBe("agy");
    expect(runAgentLabel({ depth: 1 })).toBe("agy");
    expect(runAgentLabel({ depth: 1, model: "group/deepseek1214" })).toBe("claude");
    expect(runAgentLabel({ depth: 0, agent_cli: "claude" })).toBe("claude");
    expect(runModelLabel({ depth: 0 })).toBe("gemini-4-neon-high");
    expect(runModelLabel({ depth: 1 })).toBe("gemini-4-neon-high");
    expect(runModelLabel({ depth: 1, agent_cli: "claude" })).toBe("group/deepseek1214");
    expect(runModelLabel({ depth: 0, model: "gpt-5.4" })).toBe("gpt-5.4");
  });

  it("remembers swarm deliver mode and wake workers when switching between swarm sessions", async () => {
    const mkSwarmRun = (id: string, label: string): Run => ({
      id,
      project_id: "proj_1",
      depth: 0,
      mode: "swarm",
      label,
      goal: label,
      status: "done",
      priority: 70,
      cost_usd: 0,
      input_tokens: 0,
      output_tokens: 0,
      duration_ms: 0,
      created_by: "human",
      created_at: "2026-12-28T00:00:00Z",
      updated_at: "2026-12-28T00:00:00Z",
    });
    const swarmA = mkSwarmRun("run_swarm_a", "蜂群 A");
    const swarmB = mkSwarmRun("run_swarm_b", "蜂群 B");
    const workerA1: Run = { ...swarmA, id: "run_swarm_a_p1", parent_run_id: swarmA.id, depth: 1, label: "peer-1" };
    const workerA2: Run = { ...swarmA, id: "run_swarm_a_p2", parent_run_id: swarmA.id, depth: 1, label: "peer-2" };
    const workerB1: Run = { ...swarmB, id: "run_swarm_b_p1", parent_run_id: swarmB.id, depth: 1, label: "peer-1" };
    const workerB2: Run = { ...swarmB, id: "run_swarm_b_p2", parent_run_id: swarmB.id, depth: 1, label: "peer-2" };
    const workerB3: Run = { ...swarmB, id: "run_swarm_b_p3", parent_run_id: swarmB.id, depth: 1, label: "peer-3" };

    useEnsembleStore.setState({
      composerMode: "lead",
      selectedRunId: swarmA.id,
      overview: {
        ...useEnsembleStore.getState().overview,
        runs: [swarmA, workerA1, workerA2, swarmB, workerB1, workerB2, workerB3],
      },
    });

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input).includes("/steer") && init?.method === "POST") {
        return { ok: true, status: 200, json: async () => swarmB };
      }
      if (String(input).includes("/scale") && init?.method === "POST") {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            root: swarmB,
            woken: [],
            spawned: [workerB1],
            cancelled: [],
            pool_size: 4,
            active_size: 4,
          }),
        };
      }
      return { ok: true, status: 200, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);

    const { rerender } = render(
      <ComposerBar curRun={swarmA} curProj={project} onRefresh={vi.fn()} />,
    );

    fireEvent.click(screen.getByTestId("composer-swarm-deliver-blackboard"));
    fireEvent.click(screen.getByTestId("composer-swarm-wake-select"));
    const expandOpt = screen
      .getAllByRole("option")
      .find((opt) => opt.textContent?.includes("扩至 6人"));
    expect(expandOpt).toBeTruthy();
    fireEvent.click(expandOpt!);
    expect(useEnsembleStore.getState().swarmDeliver).toBe("blackboard");
    expect(useEnsembleStore.getState().swarmWakeWorkers).toBe(6);

    // Switch to another settled swarm session: previous choice (6) stays intact.
    useEnsembleStore.setState({ selectedRunId: swarmB.id });
    rerender(<ComposerBar curRun={swarmB} curProj={project} onRefresh={vi.fn()} />);

    expect(screen.getByTestId("composer-swarm-deliver-blackboard")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(screen.getByTestId("composer-swarm-wake-select")).toHaveTextContent("扩至 6人");

    const area = screen.getByPlaceholderText(/投递新任务到共享黑板/);
    fireEvent.change(area, { target: { value: "扩容到 6 人并行核对边缘场景" } });
    fireEvent.keyDown(area, { key: "Enter" });

    await waitFor(() =>
      expect(
        fetchMock.mock.calls.some(([u]) => String(u) === "/api/runs/run_swarm_b/steer"),
      ).toBe(true),
    );
    const steerCall = fetchMock.mock.calls.find(
      ([u]) => String(u) === "/api/runs/run_swarm_b/steer",
    )!;
    expect(JSON.parse(String((steerCall[1] as RequestInit).body))).toEqual({
      message: "扩容到 6 人并行核对边缘场景",
      deliver: "blackboard",
      wake_workers: 6,
    });

    // Live (non-settled) swarm exposes +1 工蜂 & -1 elastic scale controls calling POST /api/runs/{id}/scale
    const liveRoot: Run = { ...swarmB, status: "idle" };
    const liveW1: Run = { ...workerB1, status: "running" };
    const liveW2: Run = { ...workerB2, status: "running" };
    useEnsembleStore.setState({
      selectedRunId: liveRoot.id,
      overview: {
        ...useEnsembleStore.getState().overview,
        runs: [liveRoot, liveW1, liveW2, workerB3],
      },
    });
    rerender(<ComposerBar curRun={liveRoot} curProj={project} onRefresh={vi.fn()} />);
    fireEvent.click(screen.getByTestId("composer-swarm-scale-up"));
    await waitFor(() =>
      expect(
        fetchMock.mock.calls.some(([u]) => String(u) === "/api/runs/run_swarm_b/scale"),
      ).toBe(true),
    );
    const upCall = fetchMock.mock.calls.find(
      ([u]) => String(u) === "/api/runs/run_swarm_b/scale",
    )!;
    expect(JSON.parse(String((upCall[1] as RequestInit).body))).toEqual({ add: 1 });

    fireEvent.click(screen.getByTestId("composer-swarm-scale-down"));
    await waitFor(() =>
      expect(
        fetchMock.mock.calls.filter(([u]) => String(u) === "/api/runs/run_swarm_b/scale"),
      ).toHaveLength(2),
    );
    const downCall = fetchMock.mock.calls.filter(
      ([u]) => String(u) === "/api/runs/run_swarm_b/scale",
    )[1]!;
    expect(JSON.parse(String((downCall[1] as RequestInit).body))).toEqual({ target: 1 });
  });

  it("persists swarmDeliver and swarmWakeWorkers (0..16 and -1) and builds dynamic wake/scale tiers", () => {
    const merge = useEnsembleStore.persist.getOptions().merge!;
    const partialize = useEnsembleStore.persist.getOptions()
      .partialize as unknown as (
      s: ReturnType<typeof useEnsembleStore.getState>,
    ) => Record<string, unknown>;
    const current = useEnsembleStore.getState();

    const persisted = partialize({
      ...current,
      swarmDeliver: "blackboard",
      swarmWakeWorkers: 8,
    });
    expect(persisted.swarmDeliver).toBe("blackboard");
    expect(persisted.swarmWakeWorkers).toBe(8);

    const validMerged = merge(
      { swarmDeliver: "blackboard", swarmWakeWorkers: 16 },
      current,
    );
    expect(validMerged.swarmDeliver).toBe("blackboard");
    expect(validMerged.swarmWakeWorkers).toBe(16);

    const allMerged = merge(
      { swarmDeliver: "blackboard", swarmWakeWorkers: -1 },
      current,
    );
    expect(allMerged.swarmWakeWorkers).toBe(-1);

    const invalidMerged = merge(
      {
        swarmDeliver: "invalid" as unknown as "gateway",
        swarmWakeWorkers: 99,
      },
      current,
    );
    expect(invalidMerged.swarmDeliver).toBe("gateway");
    expect(invalidMerged.swarmWakeWorkers).toBe(0);

    const nanMerged = merge(
      {
        swarmDeliver: undefined,
        swarmWakeWorkers: Number.NaN,
      },
      current,
    );
    expect(nanMerged.swarmDeliver).toBe("gateway");
    expect(nanMerged.swarmWakeWorkers).toBe(0);

    // Dynamic options for 3-peer pool include auto, shrink (1/2), full pool (-1), and scale-up tiers
    const opts3 = buildSwarmWakeOptions(3);
    expect(opts3.map((o) => o.value)).toEqual(["0", "1", "2", "-1", "4", "5", "6", "8"]);
    expect(opts3.find((o) => o.value === "-1")?.label).toBe("全队 (3人)");
    expect(opts3.find((o) => o.value === "6")?.label).toBe("扩至 6人");

    // Pool at max 16 has no scale-up tiers beyond 16
    const opts16 = buildSwarmWakeOptions(16);
    expect(opts16.some((o) => Number(o.value) > 16)).toBe(false);
    expect(opts16.find((o) => o.value === "-1")?.label).toBe("全队 (16人)");
  });

  it("persists sandboxMode, topologyPrefs, boardScope, archivedOpen, and selection while normalizing invalid values and excluding composerDrafts", () => {
    const merge = useEnsembleStore.persist.getOptions().merge!;
    const partialize = useEnsembleStore.persist.getOptions()
      .partialize as unknown as (
      s: ReturnType<typeof useEnsembleStore.getState>,
    ) => Record<string, unknown>;
    const current = useEnsembleStore.getState();

    const persisted = partialize({
      ...current,
      sandboxMode: "readonly",
      topologyPrefs: {
        ...DEFAULT_TOPOLOGY_PREFS,
        visualMode: "swimlane",
        scope: "all",
        projectOnly: true,
        showMinimap: false,
        drawerExpanded: true,
        drawerWidth: 620,
      },
      boardScope: "workspace",
      archivedOpen: true,
      selectedProjId: "proj_1",
      selectedRunId: "run_1",
      composerDrafts: { "lead:run_1": "memory-only draft" },
    });

    expect(persisted.sandboxMode).toBe("readonly");
    expect(persisted.topologyPrefs).toMatchObject({
      visualMode: "swimlane",
      scope: "all",
      projectOnly: true,
      showMinimap: false,
      drawerExpanded: true,
      drawerWidth: 620,
    });
    expect(persisted.boardScope).toBe("workspace");
    expect(persisted.archivedOpen).toBe(true);
    expect(persisted.selectedProjId).toBe("proj_1");
    expect(persisted.selectedRunId).toBe("run_1");
    expect("composerDrafts" in persisted).toBe(false);

    // Valid values merge cleanly and selectedRunId sets composerMode to lead
    const validMerged = merge(persisted, current);
    expect(validMerged.sandboxMode).toBe("readonly");
    expect(validMerged.topologyPrefs.visualMode).toBe("swimlane");
    expect(validMerged.topologyPrefs.drawerWidth).toBe(620);
    expect(validMerged.boardScope).toBe("workspace");
    expect(validMerged.archivedOpen).toBe(true);
    expect(validMerged.selectedRunId).toBe("run_1");
    expect(validMerged.composerMode).toBe("lead");

    // Invalid persisted values normalize safely to defaults
    const invalidMerged = merge(
      {
        sandboxMode: "unsafe-shell" as unknown as "",
        topologyPrefs: {
          visualMode: "3d" as unknown as "dag",
          scope: "galaxy" as unknown as "focused",
          projectOnly: "yes" as unknown as boolean,
          showMinimap: 0 as unknown as boolean,
          showDispatchEdges: null as unknown as boolean,
          showPeerMailEdges: undefined as unknown as boolean,
          showTaskEdges: false,
          showConvergeEdges: "no" as unknown as boolean,
          drawerExpanded: 1 as unknown as boolean,
          drawerWidth: 9999,
        },
        boardScope: "invalid" as unknown as "session",
        archivedOpen: "true" as unknown as boolean,
        selectedProjId: "   ",
        selectedRunId: 42 as unknown as string,
      },
      current,
    );
    expect(invalidMerged.sandboxMode).toBe("");
    expect(invalidMerged.topologyPrefs).toEqual({
      ...DEFAULT_TOPOLOGY_PREFS,
      showTaskEdges: false,
    });
    expect(invalidMerged.boardScope).toBe("session");
    expect(invalidMerged.archivedOpen).toBe(false);
    expect(invalidMerged.selectedProjId).toBeNull();
    expect(invalidMerged.selectedRunId).toBeNull();
  });

  it("evicts composerDrafts FIFO beyond 32 buckets and cleans up cleared entries", () => {
    const { setComposerDraft, clearComposerDraft } = useEnsembleStore.getState();
    for (let i = 1; i <= 35; i += 1) {
      setComposerDraft(`lead:run_${i}`, `draft ${i}`);
    }
    const drafts = useEnsembleStore.getState().composerDrafts;
    const keys = Object.keys(drafts);
    expect(keys).toHaveLength(32);
    expect("lead:run_1" in drafts).toBe(false);
    expect("lead:run_2" in drafts).toBe(false);
    expect("lead:run_3" in drafts).toBe(false);
    expect(drafts["lead:run_4"]).toBe("draft 4");
    expect(drafts["lead:run_35"]).toBe("draft 35");

    clearComposerDraft("lead:run_35");
    expect("lead:run_35" in useEnsembleStore.getState().composerDrafts).toBe(false);
  });

  it("cleans generic swarm labels and Leaderless Peer Swarm Mission boilerplate", () => {
    expect(isGenericSwarmLabel("无组长蜂群（网关自动编队）")).toBe(true);
    expect(isGenericSwarmLabel("无组长蜂群 (3工蜂)")).toBe(true);
    expect(isGenericSwarmLabel("无组长蜂群 (2工蜂 · 自动)")).toBe(true);
    expect(isGenericSwarmLabel("自定义蜂群标题")).toBe(false);

    expect(
      stripSwarmGoalBoilerplate(
        "Leaderless Peer Swarm Mission (3 equal peers, NO Lead):\n分析并发锁竞争\n附带基准报告\n\nCheck `ensemble task list`, atomically claim an open task.",
      ),
    ).toBe("分析并发锁竞争");

    const mkRun = (overrides: Partial<Run>): Run => ({
      id: "run_x",
      project_id: "proj_1",
      depth: 0,
      mode: "swarm",
      label: "",
      goal: "",
      status: "running",
      priority: 50,
      cost_usd: 0,
      input_tokens: 0,
      output_tokens: 0,
      duration_ms: 0,
      created_by: "human",
      created_at: "2026-12-28T00:00:00Z",
      updated_at: "2026-12-28T00:00:00Z",
      ...overrides,
    });

    expect(
      runDisplayTitle(
        mkRun({ label: "无组长蜂群 (3工蜂)", goal: "重构拓扑缓存层" }),
      ),
    ).toBe("重构拓扑缓存层");
    expect(
      runDisplayTitle(
        mkRun({ label: "核心架构审计", goal: "很长的目标正文" }),
      ),
    ).toBe("核心架构审计");
    expect(
      runDisplayTitle(
        mkRun({
          id: "run_p1",
          parent_run_id: "run_x",
          depth: 1,
          label: "peer-1",
          goal: "Leaderless Peer Swarm Mission (2 equal peers, NO Lead):\n核验边界单测\n\nCheck `ensemble task list`",
        }),
      ),
    ).toBe("peer-1 · 核验边界单测");
  });

  it("keeps header single-line without flex-wrap and omits long session titles from banner and placeholder", () => {
    const longGoal =
      "这是一段非常长的会话目标标题，用来验证输入框顶栏和占位符绝对不会重复粘贴整段长标题并把新建会话按钮挤到第二行";
    const teamRun: Run = {
      id: "run_long_team",
      project_id: "proj_1",
      depth: 0,
      mode: "team",
      label: "",
      goal: longGoal,
      status: "idle",
      priority: 50,
      cost_usd: 0,
      input_tokens: 0,
      output_tokens: 0,
      duration_ms: 0,
      created_by: "human",
      created_at: "2026-12-31T00:00:00Z",
      updated_at: "2026-12-31T00:00:00Z",
    };
    const swarmRun: Run = {
      ...teamRun,
      id: "run_long_swarm",
      mode: "swarm",
      status: "running",
    };

    useEnsembleStore.setState({
      composerMode: "lead",
      selectedRunId: teamRun.id,
      overview: {
        ...useEnsembleStore.getState().overview,
        runs: [teamRun, swarmRun],
      },
    });

    const { rerender } = render(
      <ComposerBar curRun={teamRun} curProj={project} onRefresh={vi.fn()} />,
    );

    const header = screen.getByTestId("composer-header");
    expect(header).not.toHaveClass("flex-wrap");
    expect(screen.getByTestId("composer-lead-banner")).toHaveTextContent("发给组长");
    expect(screen.getByTestId("composer-lead-banner")).not.toHaveTextContent(longGoal);
    const teamArea = screen.getByPlaceholderText("继续追问或追加任务…");
    expect(teamArea.getAttribute("placeholder")).not.toContain(longGoal);
    expect(screen.getByTestId("composer-footer-hint")).toHaveTextContent(
      "Enter 发送 · Shift+Enter 换行",
    );

    useEnsembleStore.setState({ selectedRunId: swarmRun.id, swarmDeliver: "gateway" });
    rerender(<ComposerBar curRun={swarmRun} curProj={project} onRefresh={vi.fn()} />);

    expect(screen.getByTestId("composer-header")).not.toHaveClass("flex-wrap");
    expect(screen.getByTestId("composer-lead-banner")).toHaveTextContent(/^蜂群$/);
    expect(screen.getByTestId("composer-lead-banner")).not.toHaveTextContent(longGoal);
    expect(screen.getByPlaceholderText("向入口追问…")).toBeInTheDocument();
    expect(screen.getByTestId("composer-footer-hint")).toHaveTextContent(
      "不打断工蜂 · Enter 发送",
    );

    fireEvent.click(screen.getByTestId("composer-swarm-deliver-blackboard"));
    expect(screen.getByTestId("composer-lead-banner")).toHaveTextContent("蜂群 · 黑板");
    expect(screen.getByPlaceholderText("投递新任务到共享黑板…")).toBeInTheDocument();
    expect(screen.getByTestId("composer-footer-hint")).toHaveTextContent(
      "工蜂自由认领 · Enter 发送",
    );
  });
});
