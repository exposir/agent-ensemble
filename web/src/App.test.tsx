import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
// @ts-expect-error - web tsconfig omits @types/node; Vitest runs this test under Node.
import { readFileSync } from "node:fs";

import { App } from "./App";
import {
  isSystemWakeActor,
  summarizeSystemWakePrompt,
} from "./components/CenterWorkspace";
import { TopologyInspectorDrawer } from "./components/topology/TopologyInspectorDrawer";
import { resetWorkspaceScrollMemory } from "./components/useWorkspaceScroll";
import { MarkdownView } from "./components/ui/MarkdownView";
import {
  DEFAULT_TOPOLOGY_PREFS,
  useEnsembleStore,
} from "./store/use-ensemble-store";
import { useToastStore } from "./store/use-toast-store";

function makeOverviewFixture(overrides: Record<string, unknown> = {}) {
  const now = new Date().toISOString();
  return {
    stats: {
      projects: 2,
      pending_runs: 2,
      running_runs: 0,
      idle_runs: 0,
      waiting_runs: 0,
      done_runs: 1,
      failed_runs: 0,
      pending_approvals: 0,
      total_posts: 3,
      open_tasks: 0,
      enabled_schedules: 1,
      total_spend_usd: 0.42,
    },
    projects: [
      {
        id: "proj_1",
        name: "agent-ensemble",
        path: "/Users/expo/ai-home/repos/agent-ensemble",
        default_agent: "claude",
        default_model: "group/deepseek1214",
        sandbox_mode: "worktree",
        max_parallel: 3,
        max_depth: 2,
        max_budget_usd: 50,
        budget_used_usd: 0.42,
        created_at: now,
        updated_at: now,
      },
      {
        id: "proj_2",
        name: "agent-peer",
        path: "/Users/expo/ai-home/repos/agent-peer",
        default_agent: "claude",
        default_model: "group/deepseek1214",
        sandbox_mode: "worktree",
        max_parallel: 3,
        max_depth: 2,
        max_budget_usd: 50,
        budget_used_usd: 0,
        created_at: now,
        updated_at: now,
      },
    ],
    runs: [
      {
        id: "run_root1",
        project_id: "proj_1",
        depth: 0,
        mode: "team",
        label: "sqlite-pool-debate",
        goal: "Debate SQLite busy_timeout vs dual connection pool",
        status: "done",
        priority: 80,
        branch_name: "ensemble/run_root1",
        worktree_path: "/Users/expo/.ensemble/worktrees/run_root1",
        output: "### Summary\n\n**Verified** `_txlock=immediate` fix:\n\n```go\ndb.SetMaxOpenConns(1)\n```",
        cost_usd: 0.42,
        input_tokens: 12000,
        output_tokens: 3400,
        duration_ms: 48000,
        created_by: "human",
        created_at: now,
        updated_at: now,
      },
      {
        id: "run_child1",
        project_id: "proj_1",
        parent_run_id: "run_root1",
        depth: 1,
        mode: "solo",
        label: "advocate-single-conn",
        goal: "Defend single writer pool with _txlock=immediate",
        status: "done",
        priority: 60,
        cost_usd: 0.12,
        input_tokens: 4000,
        output_tokens: 1000,
        duration_ms: 15000,
        created_by: "run_root1",
        created_at: now,
        updated_at: now,
      },
      {
        id: "run_pend1",
        project_id: "proj_2",
        depth: 0,
        mode: "team",
        label: "queued-audit",
        goal: "Audit peer lock contention",
        status: "pending",
        priority: 50,
        cost_usd: 0,
        input_tokens: 0,
        output_tokens: 0,
        duration_ms: 0,
        created_by: "human",
        created_at: now,
        updated_at: now,
      },
    ],
    approvals: null,
    posts: [
      {
        seq: 1,
        project_id: "proj_1",
        root_run_id: "run_root1",
        channel: "team:run_root1",
        from_run: "run_child1",
        kind: "hypothesis",
        tag: "hypothesis",
        body: "Single writer with _txlock=immediate eliminates busy retry storms.",
        created_at: now,
      },
      {
        seq: 2,
        project_id: "proj_1",
        root_run_id: "run_root1",
        channel: "team:run_root1",
        from_run: "run_root1",
        to_run: "run_child1",
        kind: "critique",
        tag: "critique",
        body: "What happens under concurrent read queries during WAL checkpoint?",
        created_at: now,
      },
      {
        seq: 3,
        project_id: "proj_1",
        root_run_id: "run_root1",
        channel: "team:run_root1",
        from_run: "run_root1",
        kind: "decision",
        tag: "decision",
        ref: "internal/store/store.go:42",
        body: "Adopt _txlock=immediate with single writer lock.",
        created_at: now,
      },
    ],
    schedules: null,
    tasks: [
      {
        id: "task_1",
        root_run_id: "run_root1",
        project_id: "proj_1",
        title: "Benchmark _txlock=immediate under concurrent writers",
        status: "done",
        priority: 50,
        owner_run_id: "run_child1",
        result: "0 busy errors across 500 concurrent transactions",
        created_by: "run_root1",
        created_at: now,
        updated_at: now,
      },
    ],
    ...overrides,
  };
}

describe("Agent Ensemble Nova UI", () => {
  let fetchMock: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    window.scrollTo = vi.fn();
    resetWorkspaceScrollMemory();
    useToastStore.setState({ toasts: [] });
    if (typeof window.PointerEvent === "undefined") {
      class PolyfillPointerEvent extends MouseEvent {
        pointerId: number;
        pointerType: string;
        constructor(type: string, params: PointerEventInit = {}) {
          super(type, params);
          this.pointerId = params.pointerId ?? 1;
          this.pointerType = params.pointerType ?? "mouse";
        }
      }
      (
        window as unknown as { PointerEvent: typeof PolyfillPointerEvent }
      ).PointerEvent = PolyfillPointerEvent;
    }

    useEnsembleStore.setState({
      overview: {
        stats: {
          projects: 0,
          pending_runs: 0,
          running_runs: 0,
          idle_runs: 0,
          waiting_runs: 0,
          done_runs: 0,
          failed_runs: 0,
          pending_approvals: 0,
          total_posts: 0,
          open_tasks: 0,
          enabled_schedules: 0,
          total_spend_usd: 0,
        },
        projects: [],
        runs: [],
        approvals: [],
        posts: [],
        schedules: [],
        tasks: [],
      },
      fullRunsById: {},
      runFamilyById: {},
      liveHeadlines: {},
      theme: "dark",
      viewMode: "workspace",
      inspectorOpen: true,
      rightTab: "progress",
      selectedRunId: null,
      selectedProjId: null,
      composerMode: "goal",
      topologyHideCompleted: true,
      topologyPrefs: { ...DEFAULT_TOPOLOGY_PREFS },
      boardScope: "session",
      archivedOpen: false,
      composerDrafts: {},
      pinnedProjectIds: [],
      projectOrder: [],
      collapsedProjects: {},
      hideSubagents: false,
      expandedRunTeams: {},
      searchQuery: "",
      boardFilter: "",
      runMode: "team",
      swarmWorkers: 0,
      swarmDeliver: "gateway",
      swarmWakeWorkers: 0,
      agentCli: "",
      model: "",
      composerModelVersion: 2,
      sandboxMode: "",
      verifyOpen: false,
      verifyCmd: "",
    });

    fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/overview") {
        return { ok: true, json: async () => makeOverviewFixture() };
      }
      if (url.startsWith("/api/runs/run_root1/diff")) {
        return {
          ok: true,
          json: async () => ({
            work_dir: "/Users/expo/.ensemble/worktrees/run_root1",
            branch_name: "ensemble/run_root1",
            commits_ahead: 1,
            uncommitted: 0,
            changed_files: ["internal/store/store.go"],
            stat: "internal/store/store.go | 2 +-",
            patch:
              "diff --git a/internal/store/store.go b/internal/store/store.go\n@@ -1,2 +1,2 @@\n-old\n+new",
            has_changes: true,
            exists: true,
          }),
        };
      }
      if (url.startsWith("/api/state")) {
        if (init?.method === "PUT") {
          return {
            ok: true,
            json: async () => ({ path: "/tmp/STATE.md", status: "saved" }),
          };
        }
        return {
          ok: true,
          json: async () => ({
            project: "agent-ensemble",
            path: "/Users/expo/.ensemble/projects/agent-ensemble/STATE.md",
            content: "# agent-ensemble\ninitial state",
          }),
        };
      }
      if (url === "/api/board" && init?.method === "POST") {
        return {
          ok: true,
          json: async () => ({
            seq: 4,
            from_run: "human",
            body: "New human fact",
            created_at: new Date().toISOString(),
          }),
        };
      }
      if (url === "/api/runs/run_root1/steer" && init?.method === "POST") {
        return { ok: true, json: async () => ({ id: "run_root1", status: "pending" }) };
      }
      if (url === "/api/runs/run_root1/land" && init?.method === "POST") {
        return {
          ok: true,
          json: async () => ({
            commit_sha: "abcdef123456",
            fast_forward: true,
            already_up_to_date: false,
            cleaned: true,
          }),
        };
      }
      return { ok: true, json: async () => ({}) };
    });

    vi.stubGlobal("fetch", fetchMock);
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("normalizes null backend arrays, renders team debate & decision, and switches views", async () => {
    render(<App />);
    expect(await screen.findByText("Agent Ensemble")).toBeInTheDocument();
    expect(await screen.findByText("Team 自治决策结论")).toBeInTheDocument();
    expect(
      screen.getByText(/Adopt _txlock=immediate with single writer lock/),
    ).toBeInTheDocument();
    expect(screen.getByText("共享任务池 (1/1)")).toBeInTheDocument();
    expect(screen.getByText("平级常驻队友 (1)")).toBeInTheDocument();
    expect(screen.getByText("点对点邮箱与协作记录 (2)")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Auto 审批" })).toBeInTheDocument();

    // Normalized non-null empty arrays in Zustand store
    const st = useEnsembleStore.getState();
    expect(Array.isArray(st.overview.approvals)).toBe(true);
    expect(Array.isArray(st.overview.schedules)).toBe(true);

    // Switch to Kanban board view
    fireEvent.click(screen.getByRole("button", { name: "看板" }));
    expect(useEnsembleStore.getState().viewMode).toBe("board");
    expect(await screen.findByText("排队中 (可拖拽调序)")).toBeInTheDocument();
    expect(screen.getAllByText("queued-audit").length).toBeGreaterThanOrEqual(1);
  });

  it("expands syntax-colored worktree diff and confirms local land without push", async () => {
    render(<App />);
    const viewDiffBtn = await screen.findByRole("button", { name: "查看 Diff" });
    fireEvent.click(viewDiffBtn);
    expect(
      await screen.findByText(/diff --git a\/internal\/store\/store\.go/),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "合入本地分支" }));
    expect(
      await screen.findByText("合入隔离分支改动到本地当前分支"),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "确认本地合入" }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/runs/run_root1/land",
        expect.objectContaining({ method: "POST" }),
      );
    });
  });

  it("edits and saves STATE.md and posts to shared blackboard in RightInspector", async () => {
    render(<App />);
    await screen.findByText("Team 自治决策结论");

    // Blackboard post flow
    fireEvent.click(screen.getByRole("button", { name: /黑板/ }));
    const boardInput = await screen.findByPlaceholderText(/向团队共享黑板写入/);
    fireEvent.change(boardInput, { target: { value: "Verify WAL lock behavior" } });
    fireEvent.click(screen.getByRole("button", { name: "发布" }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/board",
        expect.objectContaining({ method: "POST" }),
      );
    });

    // STATE.md edit + save flow
    fireEvent.click(screen.getByRole("button", { name: "STATE.md" }));
    const stateArea = await screen.findByDisplayValue(/initial state/);
    fireEvent.change(stateArea, { target: { value: "# agent-ensemble\nupdated line" } });
    expect(screen.getByText("未保存")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/state",
        expect.objectContaining({ method: "PUT" }),
      );
    });
  });

  it("toggles Nova Dark/Light theme and pins workspaces in LeftSidebar", async () => {
    render(<App />);
    await screen.findByText("工作区 (2)");

    // Theme toggle
    expect(document.documentElement.dataset.theme).toBe("dark");
    fireEvent.click(screen.getByRole("button", { name: "切换浅色主题" }));
    expect(document.documentElement.dataset.theme).toBe("light");

    // Toggle Auto -> Manual approval mode
    fireEvent.click(screen.getByRole("button", { name: "Auto 审批" }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/settings/approval-mode",
        expect.objectContaining({ method: "POST" }),
      );
    });

    // Pin workspace & filter search
    const pinButtons = screen.getAllByTitle("置顶工作区");
    fireEvent.click(pinButtons[1]);
    expect(useEnsembleStore.getState().pinnedProjectIds).toContain("proj_2");

    const searchInput = screen.getByPlaceholderText("搜索任务或工作区...");
    fireEvent.change(searchInput, { target: { value: "agent-peer" } });
    expect(screen.getByText("agent-peer")).toBeInTheDocument();
  });

  it("submits steer instructions on active run via ComposerBar", async () => {
    render(<App />);
    await screen.findByText("Team 自治决策结论");

    const textarea = screen.getByPlaceholderText(/继续追问或追加任务/);
    fireEvent.change(textarea, { target: { value: "Add concurrent reader benchmark" } });
    fireEvent.click(screen.getByTitle("发送给当前会话组长"));

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/runs/run_root1/steer",
        expect.objectContaining({ method: "POST" }),
      );
    });
  });

  it("clips horizontal overflow in ComposerBar, shared Textarea, and vertical scroll panels", async () => {
    render(<App />);
    await screen.findByText("Team 自治决策结论");

    const composerTextarea = screen.getByPlaceholderText(/继续追问或追加任务/);
    expect(composerTextarea).toHaveClass("overflow-x-hidden");

    const sidebar = screen
      .getByPlaceholderText("搜索任务或工作区...")
      .closest("aside");
    const sidebarScroll = sidebar?.querySelector(":scope > .overflow-y-auto");
    expect(sidebarScroll).not.toBeNull();
    expect(sidebarScroll).toHaveClass("overflow-x-hidden");

    fireEvent.click(screen.getByRole("button", { name: "STATE.md" }));
    const sharedTextarea = await screen.findByDisplayValue(/initial state/);
    expect(sharedTextarea).toHaveClass("overflow-x-hidden");

    for (const panel of Array.from(document.querySelectorAll(".overflow-y-auto"))) {
      expect(panel).toHaveClass("overflow-x-hidden");
    }

    const indexCss = readFileSync("src/index.css", "utf8");
    expect(indexCss).toMatch(/(?:^|\n)\s*textarea\s*\{[^}]*overflow-x:\s*hidden/);
    expect(indexCss).toMatch(/(?:^|\n)\s*textarea\s*\{[^}]*overflow-y:\s*auto/);
  });

  it("renders GFM markdown code blocks, opens Cmd+K command palette, and switches team peers via TopBar", async () => {
    render(<App />);
    await screen.findByText("Team 自治决策结论");

    // Markdown rendered heading, bold, and fenced Go code block
    expect(screen.getByText("Summary")).toBeInTheDocument();
    expect(screen.getByText("db.SetMaxOpenConns(1)")).toBeInTheDocument();

    // Open Cmd+K Command Palette & jump to Kanban view
    fireEvent.keyDown(window, { key: "k", metaKey: true });
    const searchBox = await screen.findByPlaceholderText(
      /搜索工作区、任务会话或快捷指令/,
    );
    fireEvent.change(searchBox, { target: { value: "看板" } });
    fireEvent.keyDown(window, { key: "Enter" });
    expect(useEnsembleStore.getState().viewMode).toBe("board");

    // Open Cmd+/ Shortcuts reference dialog
    fireEvent.keyDown(window, { key: "/", metaKey: true });
    expect(await screen.findByText("键盘快捷键")).toBeInTheDocument();
  });

  it("renders three-tier sidebar hierarchy with positive rail indent and lists zoom shortcuts", async () => {
    render(<App />);
    await screen.findByText("Team 自治决策结论");
    const sidebar = document.querySelector("aside")!;

    // Tier 1: workspace directory is the strongest visual anchor
    const projectRow = within(sidebar)
      .getByText("agent-ensemble")
      .closest("div.group") as HTMLElement;
    expect(projectRow).toHaveClass(
      "h-7",
      "text-[12.5px]",
      "font-semibold",
      "text-[var(--foreground)]",
    );

    // Root conversation tree indents positively under the workspace badge with a vertical rail
    const tree = projectRow.nextElementSibling as HTMLElement;
    expect(tree).toHaveClass("ml-[19px]", "border-l", "pl-1.5");
    const activeRootRow = within(tree)
      .getByText(/sqlite-pool-debate/)
      .closest('div[class*="group/run"]') as HTMLElement;
    expect(activeRootRow).toHaveClass("h-6.5", "text-[11.5px]");

    // Tier 2: non-selected root conversation uses muted text
    const project2Row = within(sidebar)
      .getByText("agent-peer")
      .closest("div.group") as HTMLElement;
    const project2Tree = project2Row.nextElementSibling as HTMLElement;
    const idleRootRow = within(project2Tree)
      .getByText(/queued-audit/)
      .closest('div[class*="group/run"]') as HTMLElement;
    expect(idleRootRow).toHaveClass(
      "h-6.5",
      "text-[11.5px]",
      "text-[var(--muted-foreground)]",
    );

    // Tier 3: sub-agent row is collapsed by default; expand explicitly then verify styling
    fireEvent.click(screen.getByTestId("toggle-team-run_root1"));
    const childRow = (await within(tree).findByText(/advocate-single-conn/)).closest(
      "button",
    ) as HTMLElement;
    expect(childRow).toHaveClass(
      "h-6",
      "text-[11px]",
      "text-[var(--subtle-foreground)]",
    );

    // Shortcuts dialog documents zoom shortcuts
    fireEvent.keyDown(window, { key: "/", metaKey: true });
    expect(await screen.findByText("键盘快捷键")).toBeInTheDocument();
    expect(screen.getByText("⌘ =")).toBeInTheDocument();
    expect(screen.getByText("⌘ -")).toBeInTheDocument();
    expect(screen.getByText("⌘ 0")).toBeInTheDocument();
    expect(screen.getByText("放大界面（⌘ ⇧ + 等效）")).toBeInTheDocument();
    expect(screen.getByText("缩小界面")).toBeInTheDocument();
    expect(screen.getByText("恢复界面实际大小")).toBeInTheDocument();
  });

  it("renders infinite multi-agent topology canvas with dispatch, peer mail, and shared board nodes", async () => {
    render(<App />);
    await screen.findByText("Team 自治决策结论");

    // Switch to Infinite Topology Canvas view
    fireEvent.click(screen.getByRole("button", { name: "拓扑图" }));
    expect(useEnsembleStore.getState().viewMode).toBe("topology");
    const canvas = await screen.findByTestId("topology-canvas");
    expect(canvas).toBeInTheDocument();
    expect(screen.getByText("QUIESCENCE & GUARD")).toBeInTheDocument();
    expect(screen.getByText(/自治决策已归档 STATE\.md/)).toBeInTheDocument();

    // P0: Simulate real browser W3C pointerdown -> pointerup -> click sequence WITH setPointerCapture spy
    // verifying setPointerCapture is NOT called on click (< 6px threshold) so card onClick ALWAYS opens the drawer!
    const captureSpy = vi.fn();
    const releaseSpy = vi.fn();
    canvas.setPointerCapture = captureSpy;
    canvas.releasePointerCapture = releaseSpy;

    const peerCard = canvas.querySelector(
      '[data-topo-node="run_child1"]',
    ) as HTMLElement;
    expect(peerCard).toBeTruthy();

    fireEvent.pointerDown(peerCard, {
      button: 0,
      pointerId: 1,
      clientX: 300,
      clientY: 240,
    });
    fireEvent.pointerMove(canvas, {
      pointerId: 1,
      clientX: 302,
      clientY: 241,
    }); // < 6px micro-jitter
    expect(captureSpy).not.toHaveBeenCalled();
    fireEvent.pointerUp(canvas, {
      pointerId: 1,
      clientX: 302,
      clientY: 241,
    });
    fireEvent.click(peerCard);

    expect(useEnsembleStore.getState().viewMode).toBe("topology");
    const drawer = await screen.findByTestId("topology-inspector-drawer");
    expect(drawer).toBeInTheDocument();
    expect(screen.getByText("TEAMMATE")).toBeInTheDocument();
    expect(screen.getByText(/认领与指派任务/)).toBeInTheDocument();

    // P0: Click first-class Task DAG card on canvas -> drawer switches to TASK DAG NODE
    const taskCard = canvas.querySelector(
      '[data-topo-node="task:task_1"]',
    ) as HTMLElement;
    expect(taskCard).toBeTruthy();
    fireEvent.pointerDown(taskCard, { button: 0, pointerId: 2, clientX: 500, clientY: 240 });
    fireEvent.pointerUp(canvas, { pointerId: 2, clientX: 500, clientY: 240 });
    fireEvent.click(taskCard);
    expect(await screen.findByText("TASK DAG NODE")).toBeInTheDocument();
    expect(screen.getByText(/0 busy errors across 500 concurrent transactions/)).toBeInTheDocument();

    // P0: Real drag (>= 6px) lazily acquires setPointerCapture, updates node coordinates, suppresses ghost click, and enables Auto reset
    const origLeft = peerCard.style.left;
    fireEvent.pointerDown(peerCard, {
      button: 0,
      pointerId: 3,
      clientX: 300,
      clientY: 240,
    });
    fireEvent.pointerMove(canvas, {
      pointerId: 3,
      clientX: 360,
      clientY: 280,
    });
    expect(captureSpy).toHaveBeenCalledTimes(1);
    fireEvent.pointerUp(canvas, {
      pointerId: 3,
      clientX: 360,
      clientY: 280,
    });
    // Immediate post-drag synthetic click on peerCard MUST be suppressed (drawer stays on TASK DAG NODE)
    fireEvent.click(peerCard);
    expect(screen.getByText("TASK DAG NODE")).toBeInTheDocument();
    expect(peerCard.style.left).not.toBe(origLeft);
    fireEvent.click(screen.getByTitle("恢复自动拓扑排布"));
    expect(peerCard.style.left).toBe(origLeft);

    // P1: Fresh pointerdown + click on Edge Protocol Pill (`质询唤醒`) opens EDGE PROTOCOL drawer immediately
    const edgePill = canvas.querySelector(
      "[data-topo-edge-pill]",
    ) as HTMLElement;
    expect(edgePill).toBeTruthy();
    fireEvent.pointerDown(edgePill, { button: 0, pointerId: 4, clientX: 340, clientY: 220 });
    fireEvent.pointerUp(edgePill, { button: 0, pointerId: 4, clientX: 340, clientY: 220 });
    fireEvent.click(edgePill);
    expect(await screen.findByText("EDGE PROTOCOL")).toBeInTheDocument();

    // P1: Switch to Temporal Swimlane mode (`时序泳道`) and click a Turn block
    fireEvent.click(screen.getByRole("button", { name: /时序泳道/ }));
    expect(canvas.getAttribute("data-visual-mode")).toBe("swimlane");
    expect(await screen.findByText("TEAM LEAD")).toBeInTheDocument();
    const turnBlock = canvas.querySelector(
      '[data-topo-node="turn:run_root1:1"]',
    ) as HTMLElement;
    expect(turnBlock).toBeTruthy();
    fireEvent.click(turnBlock);
    expect(await screen.findByText("TURN #1")).toBeInTheDocument();

    // Escape closes the drawer cleanly
    fireEvent.keyDown(window, { key: "Escape" });
    await waitFor(() => {
      expect(
        screen.queryByTestId("topology-inspector-drawer"),
      ).not.toBeInTheDocument();
    });
  });

  it("P2/P3: covers Kanban card click-to-open, workspace teammate row click, Composer NovaSelect/Verify/IME guards, shortcuts, and empty/error states", async () => {
    render(<App />);
    await screen.findByText("Team 自治决策结论");

    // 1. P2: Workspace teammate row click -> switches to child -> "返回主控任务" returns to root; RightInspector has no duplicate topology entry
    const mateRowBtn = screen
      .getAllByText("advocate-single-conn")
      .find((el) => el.closest("section"))!;
    fireEvent.click(mateRowBtn);
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_child1");
    const backBtn = await screen.findByRole("button", {
      name: /返回主控任务/,
    });
    fireEvent.click(backBtn);
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_root1");
    expect(
      screen.queryByRole("button", { name: /无限拓扑图/ }),
    ).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "拓扑图" }));
    expect(useEnsembleStore.getState().viewMode).toBe("topology");

    // 2. P3: Topology "实时运行" shows active run_pend1; when all runs are terminal, shows empty state & fallback button
    fireEvent.click(screen.getByRole("button", { name: /实时运行/ }));
    await waitFor(() => {
      const liveCanvas = screen.getByTestId("topology-canvas");
      expect(
        liveCanvas.querySelector('[data-topo-node="run_pend1"]'),
      ).toBeTruthy();
    });

    const curOv = useEnsembleStore.getState().overview;
    useEnsembleStore.setState({
      overview: {
        ...curOv,
        runs: curOv.runs.map((r) =>
          r.id === "run_pend1" ? { ...r, status: "done" } : r,
        ),
      },
    });
    const fallbackAllBtn = await screen.findByRole("button", {
      name: /查看全局 .* 组团队拓扑/,
    });
    fireEvent.click(fallbackAllBtn);
    expect(await screen.findByText("QUIESCENCE & GUARD")).toBeInTheDocument();

    // Double-clicking an agent node on Topology Canvas jumps straight into Workspace view for that run
    const topoCanvas = screen.getByTestId("topology-canvas");
    const childTopoNode = topoCanvas.querySelector(
      '[data-topo-node="run_child1"]',
    ) as HTMLElement;
    fireEvent.doubleClick(childTopoNode);
    expect(useEnsembleStore.getState().viewMode).toBe("workspace");
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_child1");

    // Restore pending status for Kanban check
    useEnsembleStore.setState({ overview: curOv });

    // 3. P3: Global keyboard shortcuts Cmd+2 -> Cmd+3 (Kanban Board) -> Cmd+I (Inspector toggle) -> click Kanban card -> opens run in Workspace!
    fireEvent.keyDown(window, { key: "2", metaKey: true });
    expect(useEnsembleStore.getState().viewMode).toBe("topology");
    fireEvent.keyDown(window, { key: "3", metaKey: true });
    expect(useEnsembleStore.getState().viewMode).toBe("board");
    const initialInspOpen = useEnsembleStore.getState().inspectorOpen;
    fireEvent.keyDown(window, { key: "i", metaKey: true });
    expect(useEnsembleStore.getState().inspectorOpen).toBe(!initialInspOpen);
    fireEvent.keyDown(window, { key: "i", metaKey: true });

    const queuedCards = await screen.findAllByText("queued-audit");
    const kanbanCard = queuedCards.find((el) => !el.closest("aside"))!;
    fireEvent.click(kanbanCard);
    expect(useEnsembleStore.getState().viewMode).toBe("workspace");
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_pend1");

    // Verify TopBar inspector toggle button reliably unmounts & remounts RightInspector across view transitions
    expect(screen.getByText("当前任务拓扑")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "切换右侧检查器" }));
    expect(screen.queryByText("当前任务拓扑")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "切换右侧检查器" }));
    expect(await screen.findByText("当前任务拓扑")).toBeInTheDocument();

    // 4. P2/P3: Cmd+N starts New Goal -> Verify gate drawer -> NovaSelect popover -> Shift+Enter & IME isComposing do NOT submit -> HTTP 500 surfaces toast without crashing
    fireEvent.keyDown(window, { key: "n", metaKey: true });
    expect(useEnsembleStore.getState().selectedRunId).toBeNull();

    fireEvent.click(screen.getByTitle("设置自动验收测试命令"));
    const verifyInput = await screen.findByPlaceholderText(/完成前必过验证命令/);
    fireEvent.change(verifyInput, { target: { value: "go test -race ./..." } });

    fireEvent.click(screen.getByTitle("推理模型"));
    const sonnetOption = await screen.findByText("Sonnet 4.6");
    fireEvent.click(sonnetOption);
    expect(useEnsembleStore.getState().model).toBe("claude-sonnet-4-6");

    const goalArea = screen.getByPlaceholderText(/输入任务/);
    fireEvent.change(goalArea, { target: { value: "Run P3 matrix verification" } });
    // Shift+Enter must NOT submit
    fireEvent.keyDown(goalArea, { key: "Enter", shiftKey: true });
    // IME composition Enter must NOT submit
    fireEvent.keyDown(goalArea, { key: "Enter", isComposing: true });
    expect(fetchMock).not.toHaveBeenCalledWith(
      "/api/runs",
      expect.objectContaining({ method: "POST" }),
    );

    // P3: Simulate HTTP 500 backend error on POST /api/runs -> surfaces non-crashing error toast
    fetchMock.mockImplementationOnce(async () => ({
      ok: false,
      status: 500,
      text: async () => "simulated sqlite busy timeout",
    }));
    fireEvent.keyDown(goalArea, { key: "Enter" });
    expect(
      await screen.findByText(/simulated sqlite busy timeout/),
    ).toBeInTheDocument();
  });

  it("renders live motion indicators, tool sheen bar, and elapsed clock on actively running cards across Topology & Kanban", async () => {
    const tenSecAgo = new Date(Date.now() - 10_000).toISOString();
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/overview") {
        const base = makeOverviewFixture();
        return {
          ok: true,
          json: async () => ({
            ...base,
            runs: base.runs.map((r) =>
              r.id === "run_root1"
                ? {
                    ...r,
                    status: "running",
                    duration_ms: 60_000,
                    updated_at: tenSecAgo,
                    turns: [
                      {
                        seq: 1,
                        prompt: r.goal,
                        created_by: "human",
                        created_at: tenSecAgo,
                      },
                    ],
                  }
                : r,
            ),
            tasks: base.tasks.map((t) => ({ ...t, status: "in_progress" })),
          }),
        };
      }
      if (url.includes("/api/runs/run_root1/live")) {
        return {
          ok: true,
          json: async () => ({
            log: "[tool: Bash — Re-snapshot outdated packages]",
          }),
        };
      }
      return { ok: true, json: async () => ({}) };
    });

    render(<App />);
    await screen.findByText("Agent Ensemble");

    // Topology view: selected running Lead card retains .is-running alongside .is-selected + live tool strip + radar ping + wave bars
    fireEvent.click(screen.getByRole("button", { name: "拓扑图" }));
    const canvas = await screen.findByTestId("topology-canvas");
    const leadCard = canvas.querySelector(
      '[data-topo-node="run_root1"]',
    ) as HTMLElement;
    expect(leadCard).toHaveClass("is-running");
    expect(leadCard).toHaveClass("tone-blue");
    expect(leadCard).not.toHaveClass("tone-green");
    expect(leadCard).toHaveClass("is-selected");
    expect(leadCard.querySelector(".nova-radar-ring")).toBeTruthy();
    expect(leadCard.querySelector(".nova-wave-bar")).toBeTruthy();

    const strip = await screen.findByTestId("live-tool-strip-run_root1");
    expect(strip).toHaveClass("nova-live-tool-bar");
    await waitFor(() => {
      expect(strip.textContent).toContain("Bash — Re-snapshot outdated packages");
    });
    // Base 60s + ~10s live turn elapsed => >= 1m 10s
    expect(leadCard.textContent).toMatch(/1m 1\ds/);

    // In-progress Task DAG card also gets .is-running + blue tone + radar ping
    const taskCard = canvas.querySelector(
      '[data-topo-node="task:task_1"]',
    ) as HTMLElement;
    expect(taskCard).toHaveClass("is-running");
    expect(taskCard).toHaveClass("tone-blue");
    expect(taskCard).not.toHaveClass("tone-green");
    expect(taskCard.querySelector(".nova-radar-ring")).toBeTruthy();

    // Kanban view: running card gets .nova-running-card + wave equalizer
    fireEvent.click(screen.getByRole("button", { name: "看板" }));
    await screen.findByText("自治讨论 / 执行中");
    expect(document.querySelector(".nova-running-card")).toBeTruthy();
  });

  it("P2/P3: covers Topology pan, zoom HUD, Ctrl+Wheel zoom, Minimap toggle, plane layer filters, cluster drag, and drawer quick-send", async () => {
    render(<App />);
    await screen.findByText("Team 自治决策结论");

    fireEvent.click(screen.getByRole("button", { name: "拓扑图" }));
    const canvas = await screen.findByTestId("topology-canvas");
    const world = canvas.querySelector(".topo-world") as HTMLElement;
    expect(world).toBeTruthy();

    // 1. Background stage pan (`pointerdown` -> `pointermove` -> `pointerup`) updates world transform
    const beforeTransform = world.style.transform;
    fireEvent.pointerDown(canvas, { button: 0, pointerId: 10, clientX: 600, clientY: 400 });
    fireEvent.pointerMove(canvas, { pointerId: 10, clientX: 710, clientY: 460 });
    fireEvent.pointerUp(canvas, { pointerId: 10, clientX: 710, clientY: 460 });
    expect(world.style.transform).not.toBe(beforeTransform);

    // 2. Zoom HUD buttons (+ / - / 100% reset) and Ctrl+Wheel zoom
    fireEvent.click(screen.getByLabelText("重置缩放为 100%"));
    expect(screen.getByLabelText("重置缩放为 100%").textContent).toBe("100%");
    fireEvent.click(screen.getByLabelText("放大画布"));
    expect(screen.getByLabelText("重置缩放为 100%").textContent).toBe("118%");
    fireEvent.click(screen.getByLabelText("缩小画布"));
    fireEvent.wheel(canvas, { ctrlKey: true, deltaY: -60, clientX: 400, clientY: 300 });
    expect(screen.getByLabelText("重置缩放为 100%").textContent).not.toBe("100%");

    // 3. Minimap toggle (`Map`)
    expect(screen.getByTestId("topology-minimap")).toBeInTheDocument();
    fireEvent.click(screen.getByTitle("显示/隐藏缩略导航图"));
    expect(screen.queryByTestId("topology-minimap")).not.toBeInTheDocument();
    fireEvent.click(screen.getByTitle("显示/隐藏缩略导航图"));
    expect(screen.getByTestId("topology-minimap")).toBeInTheDocument();

    // 4. Plane Layer Filter toggles (`派生` / `质询唤醒` / `任务DAG` / `收敛门`) dynamically filter SVG edges
    const initialEdgeCount = canvas.querySelectorAll("path.topo-edge").length;
    expect(initialEdgeCount).toBeGreaterThan(2);
    fireEvent.click(screen.getByRole("button", { name: "派生" }));
    expect(canvas.querySelectorAll("path.topo-edge").length).toBeLessThan(initialEdgeCount);
    fireEvent.click(screen.getByRole("button", { name: "派生" }));
    expect(canvas.querySelectorAll("path.topo-edge").length).toBe(initialEdgeCount);

    // 5. Cluster header drag shifts cluster frame coordinates
    const clusterEl = canvas.querySelector(".topo-cluster") as HTMLElement;
    const clusterHead = canvas.querySelector(".topo-cluster-head") as HTMLElement;
    const origClusterLeft = clusterEl.style.left;
    fireEvent.pointerDown(clusterHead, { button: 0, pointerId: 11, clientX: 200, clientY: 120 });
    fireEvent.pointerMove(canvas, { pointerId: 11, clientX: 290, clientY: 170 });
    fireEvent.pointerUp(canvas, { pointerId: 11, clientX: 290, clientY: 170 });
    expect(clusterEl.style.left).not.toBe(origClusterLeft);

    // 6. Drawer quick-send posts direct steer/mail instruction to inspected agent
    const leadNode = canvas.querySelector('[data-topo-node="run_root1"]') as HTMLElement;
    fireEvent.click(leadNode);
    const quickInput = await screen.findByPlaceholderText(/直接向 .* 发信或纠偏/);
    fireEvent.change(quickInput, { target: { value: "Verify WAL checkpoint latency" } });
    fireEvent.click(screen.getByRole("button", { name: "发送" }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/runs/run_root1/steer",
        expect.objectContaining({ method: "POST" }),
      );
    });
  });

  it("P2/P3: covers Manual Approval decision card, Schedule manual run/toggle, and Blackboard search filter", async () => {
    const now = new Date().toISOString();
    fetchMock.mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/overview") {
        return {
          ok: true,
          json: async () =>
            makeOverviewFixture({
              approval_mode: "manual",
              approvals: [
                {
                  id: "apr_p3",
                  project_id: "proj_1",
                  run_id: "run_root1",
                  category: "external_write",
                  title: "Execute host migration check",
                  context: "Needs manual confirmation",
                  exec_cmd: "echo migration-ok",
                  exec_dir: "/tmp/approval-workdir",
                  status: "pending",
                  recommended: "A",
                  created_at: now,
                },
              ],
              schedules: [
                {
                  id: "sch_p3",
                  project_id: "proj_1",
                  name: "nightly-health-scan",
                  interval_sec: 3600,
                  goal: "Check dependency CVEs",
                  sandbox_mode: "readonly",
                  enabled: true,
                  next_run_at: now,
                  created_at: now,
                },
              ],
            }),
        };
      }
      if (url.startsWith("/api/state")) {
        return {
          ok: true,
          json: async () => ({
            project: "agent-ensemble",
            path: "/tmp/STATE.md",
            content: "# state",
          }),
        };
      }
      return { ok: true, json: async () => ({ status: "ok", enabled: false }) };
    });

    render(<App />);
    expect(
      (await screen.findAllByText("Execute host migration check")).length,
    ).toBeGreaterThan(0);
    expect(screen.getAllByText(/HOST DIR: \/tmp\/approval-workdir/).length).toBeGreaterThan(0);

    // 1. Approve pending manual approval with note
    const noteInputs = screen.getAllByPlaceholderText("可选审批备注...");
    fireEvent.change(noteInputs[0], { target: { value: "LGTM proceed" } });
    fireEvent.click(screen.getAllByRole("button", { name: "批准并在宿主执行" })[0]);
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/approvals/apr_p3/decide",
        expect.objectContaining({ method: "POST" }),
      );
    });

    // 2. Blackboard search filter (`筛选黑板观点`) narrows visible posts inside RightInspector
    fireEvent.click(screen.getByRole("button", { name: /黑板/ }));
    const filterBox = await screen.findByPlaceholderText(/筛选黑板观点/);
    fireEvent.change(filterBox, { target: { value: "WAL checkpoint" } });
    const rightAside = filterBox.closest("aside")!;
    expect(rightAside.textContent).toContain(
      "What happens under concurrent read queries during WAL checkpoint",
    );
    expect(rightAside.textContent).not.toContain(
      "Single writer with _txlock=immediate eliminates",
    );

    // 3. STATE.md tab no longer duplicates legacy schedules; schedules live in 巡航 tab (`立即试跑` & `暂停`)
    fireEvent.click(screen.getByRole("button", { name: "STATE.md" }));
    expect(screen.queryByText("定时巡检心跳")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /巡航/ }));
    expect(await screen.findByText("nightly-health-scan")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "立即试跑" }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/schedules/sch_p3/run",
        expect.objectContaining({ method: "POST" }),
      );
    });
    fireEvent.click(screen.getByRole("button", { name: "暂停" }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/schedules/sch_p3/toggle",
        expect.objectContaining({ method: "POST" }),
      );
    });
  });

  it("applies typed SSE entity deltas in O(1) memory with zero /api/overview HTTP refetch and lazily hydrates compacted runs", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/overview") {
        const base = makeOverviewFixture();
        return {
          ok: true,
          json: async () => ({
            ...base,
            runs: base.runs.map((r) =>
              r.id === "run_root1"
                ? {
                    ...r,
                    output: "Compacted preview...",
                    turns: [
                      {
                        seq: 1,
                        prompt: "Compacted prompt...",
                        created_by: "human",
                        output: "Compacted preview...",
                        created_at: r.created_at,
                      },
                    ],
                  }
                : r,
            ),
          }),
        };
      }
      if (url === "/api/runs/run_root1") {
        const base = makeOverviewFixture();
        return {
          ok: true,
          json: async () => ({
            ...base.runs[0],
            output: "FULL_HYDRATED_MARKDOWN_OUTPUT",
            turns: [
              {
                seq: 1,
                prompt: base.runs[0].goal,
                created_by: "human",
                output: "FULL_HYDRATED_MARKDOWN_OUTPUT",
                created_at: base.runs[0].created_at,
              },
            ],
          }),
        };
      }
      return { ok: true, json: async () => ({}) };
    });

    render(<App />);
    // Lazy hydration automatically fetches GET /api/runs/run_root1 for the compacted selected run!
    expect(
      await screen.findByText("FULL_HYDRATED_MARKDOWN_OUTPUT"),
    ).toBeInTheDocument();

    const overviewCallsBefore = fetchMock.mock.calls.filter(
      (c) => String(c[0]) === "/api/overview",
    ).length;

    // Apply typed SSE deltas directly into Zustand store -> O(1) update, ZERO new /api/overview HTTP calls!
    const st = useEnsembleStore.getState();
    expect(
      st.applySseEvent({
        type: "run.live",
        ref_id: "run_root1",
        headline: "Grep — fast incremental cursor",
      }),
    ).toBe(true);
    expect(useEnsembleStore.getState().liveHeadlines.run_root1).toBe(
      "Grep — fast incremental cursor",
    );

    expect(
      st.applySseEvent({
        type: "post.created",
        post: {
          seq: 99,
          project_id: "proj_1",
          root_run_id: "run_root1",
          channel: "team:run_root1",
          from_run: "run_child1",
          kind: "finding",
          body: "O1_SSE_DELTA_POST_BODY",
          created_at: new Date().toISOString(),
        },
      }),
    ).toBe(true);
    expect(useEnsembleStore.getState().overview.posts[0].body).toBe(
      "O1_SSE_DELTA_POST_BODY",
    );

    expect(
      st.applySseEvent({
        type: "task.updated",
        task: {
          id: "task_delta_1",
          root_run_id: "run_root1",
          project_id: "proj_1",
          title: "Delta task node",
          status: "in_progress",
          priority: 60,
          created_by: "run_root1",
          created_at: new Date().toISOString(),
          updated_at: new Date().toISOString(),
        },
      }),
    ).toBe(true);
    expect(useEnsembleStore.getState().overview.stats.open_tasks).toBe(1);

    const overviewCallsAfter = fetchMock.mock.calls.filter(
      (c) => String(c[0]) === "/api/overview",
    ).length;
    expect(overviewCallsAfter).toBe(overviewCallsBefore);
  });

  it("collapses all subagent menus by default, never auto-collapses on run switch or completion, and decouples workspace click from collapse", async () => {
    const now = new Date().toISOString();
    fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/overview") {
        const base = makeOverviewFixture();
        return {
          ok: true,
          json: async () => ({
            ...base,
            runs: [
              ...base.runs,
              {
                id: "run_hist_root",
                project_id: "proj_1",
                depth: 0,
                mode: "team",
                label: "history-news-team",
                goal: "Historical news summary",
                status: "done",
                priority: 50,
                cost_usd: 0.12,
                duration_ms: 4000,
                created_by: "human",
                created_at: now,
                updated_at: now,
              },
              {
                id: "run_hist_child",
                project_id: "proj_1",
                parent_run_id: "run_hist_root",
                depth: 1,
                mode: "solo",
                label: "hidden-history-worker",
                goal: "Collect world news",
                status: "done",
                priority: 70,
                cost_usd: 0.04,
                duration_ms: 2000,
                created_by: "run_hist_root",
                created_at: now,
                updated_at: now,
              },
            ],
          }),
        };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    await screen.findByText("Team 自治决策结论");
    const sidebar = document.querySelector("aside")!;

    // 1. Both selected/active team (run_root1) and historical team (run_hist_root) default to collapsed
    expect(sidebar.textContent).not.toContain("advocate-single-conn");
    expect(sidebar.textContent).not.toContain("hidden-history-worker");

    // 2. Manual toggle expands teams and persists across run switch + status transitioning to done (never auto-collapses!)
    fireEvent.click(screen.getByTestId("toggle-team-run_root1"));
    await waitFor(() => {
      expect(sidebar.textContent).toContain("advocate-single-conn");
    });

    // Switch selection to run_hist_root -> run_root1 stays expanded!
    const histRootBtn = [...sidebar.querySelectorAll("button")].find((b) =>
      b.textContent?.includes("history-news-team"),
    )!;
    fireEvent.click(histRootBtn);
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_hist_root");
    expect(sidebar.textContent).toContain("advocate-single-conn");
    expect(sidebar.textContent).not.toContain("hidden-history-worker");

    // Transition run_root1 & run_child1 to done -> run_root1 STILL stays expanded!
    useEnsembleStore.getState().applySseEvent({
      type: "run.done",
      run: {
        ...useEnsembleStore.getState().overview.runs.find((r) => r.id === "run_root1")!,
        status: "done",
      },
    });
    useEnsembleStore.getState().applySseEvent({
      type: "run.done",
      run: {
        ...useEnsembleStore.getState().overview.runs.find((r) => r.id === "run_child1")!,
        status: "done",
      },
    });
    await waitFor(() => {
      expect(sidebar.textContent).toContain("advocate-single-conn");
    });

    // Manual toggle on run_hist_root expands it; manual toggle on run_root1 collapses it
    fireEvent.click(screen.getByTestId("toggle-team-run_hist_root"));
    await waitFor(() => {
      expect(sidebar.textContent).toContain("hidden-history-worker");
    });

    fireEvent.click(screen.getByTestId("toggle-team-run_root1"));
    await waitFor(() => {
      expect(sidebar.textContent).not.toContain("advocate-single-conn");
    });

    // 3. Global hide-subagents toggle hides ALL subagents across every team in 1 click, and restores manual expansions when clicked again
    fireEvent.click(screen.getByTestId("toggle-hide-subagents"));
    await waitFor(() => {
      expect(sidebar.textContent).not.toContain("hidden-history-worker");
      expect(sidebar.textContent).toContain("+1");
    });

    fireEvent.click(screen.getByTestId("toggle-hide-subagents"));
    await waitFor(() => {
      expect(sidebar.textContent).toContain("hidden-history-worker");
    });

    // 4. Clicking workspace name selects workspace WITHOUT collapsing its runs; only the dedicated chevron toggles collapse
    const projBtn = [...sidebar.querySelectorAll("button")].find((b) =>
      b.getAttribute("title")?.startsWith("agent-ensemble ("),
    )!;
    fireEvent.click(projBtn);
    expect(useEnsembleStore.getState().selectedProjId).toBe("proj_1");
    expect(useEnsembleStore.getState().selectedRunId).toBeNull();
    expect(useEnsembleStore.getState().collapsedProjects["proj_1"]).toBeFalsy();
    expect(sidebar.textContent).toContain("history-news-team");

    fireEvent.click(screen.getByTestId("toggle-workspace-proj_1"));
    await waitFor(() => {
      expect(useEnsembleStore.getState().collapsedProjects["proj_1"]).toBe(true);
      expect(sidebar.textContent).not.toContain("history-news-team");
    });
    fireEvent.click(screen.getByTestId("toggle-workspace-proj_1"));
    await waitFor(() => {
      expect(sidebar.textContent).toContain("history-news-team");
    });
  });

  it("renders one-click retry-failed button in TopBar when a team shard fails and calls POST /api/runs/:id/retry-failed", async () => {
    const now = new Date().toISOString();
    fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/overview") {
        const base = makeOverviewFixture();
        return {
          ok: true,
          json: async () => ({
            ...base,
            runs: [
              ...base.runs,
              {
                id: "run_child_failed",
                project_id: "proj_1",
                parent_run_id: "run_root1",
                depth: 1,
                mode: "solo",
                label: "shard-web-failed",
                goal: "Audit web/src invariants",
                status: "failed",
                last_error: "network timeout",
                priority: 60,
                cost_usd: 0.03,
                duration_ms: 8000,
                created_by: "run_root1",
                created_at: now,
                updated_at: now,
              },
            ],
          }),
        };
      }
      if (url === "/api/runs/run_root1/retry-failed" && init?.method === "POST") {
        return {
          ok: true,
          json: async () => ({
            retried: 1,
            runs: [{ id: "run_child_failed", status: "pending" }],
          }),
        };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    const retryBtn = await screen.findByTestId("topbar-retry-failed");
    expect(retryBtn).toHaveTextContent("补跑失败 (1)");

    fireEvent.click(retryBtn);
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/runs/run_root1/retry-failed",
        expect.objectContaining({ method: "POST" }),
      );
    });
  });

  it("auto-expands live or search-matched subagents, transfers active highlight when hidden, and counts multiple failed shards excluding cancelled ones", async () => {
    const now = new Date().toISOString();
    fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/overview") {
        const base = makeOverviewFixture();
        return {
          ok: true,
          json: async () => ({
            ...base,
            runs: [
              ...base.runs,
              // 2 failed + 1 cancelled under run_root1 (plus existing done run_child1 = 4 children total)
              {
                id: "run_child_fail_a",
                project_id: "proj_1",
                parent_run_id: "run_root1",
                depth: 1,
                mode: "solo",
                label: "shard-fail-a",
                goal: "Audit module A",
                status: "failed",
                priority: 60,
                cost_usd: 0.02,
                duration_ms: 4000,
                created_by: "run_root1",
                created_at: now,
                updated_at: now,
              },
              {
                id: "run_child_fail_b",
                project_id: "proj_1",
                parent_run_id: "run_root1",
                depth: 1,
                mode: "solo",
                label: "shard-fail-b",
                goal: "Audit module B",
                status: "failed",
                priority: 60,
                cost_usd: 0.02,
                duration_ms: 4000,
                created_by: "run_root1",
                created_at: now,
                updated_at: now,
              },
              {
                id: "run_child_cancelled",
                project_id: "proj_1",
                parent_run_id: "run_root1",
                depth: 1,
                mode: "solo",
                label: "shard-cancelled",
                goal: "Cancelled shard",
                status: "cancelled",
                priority: 60,
                cost_usd: 0,
                duration_ms: 1000,
                created_by: "run_root1",
                created_at: now,
                updated_at: now,
              },
              // Unselected finished historical team -> subagent collapsed by default
              {
                id: "run_hist_root",
                project_id: "proj_1",
                depth: 0,
                mode: "team",
                label: "history-news-team",
                goal: "Historical news summary",
                status: "done",
                priority: 50,
                cost_usd: 0.1,
                duration_ms: 4000,
                created_by: "human",
                created_at: now,
                updated_at: now,
              },
              {
                id: "run_hist_child",
                project_id: "proj_1",
                parent_run_id: "run_hist_root",
                depth: 1,
                mode: "solo",
                label: "deep-arch-needle",
                goal: "Verify WAL checkpoint edge case",
                status: "done",
                priority: 70,
                cost_usd: 0.03,
                duration_ms: 2000,
                created_by: "run_hist_root",
                created_at: now,
                updated_at: now,
              },
              // Unselected background team with an ACTIVE running subagent -> auto-expands by default!
              {
                id: "run_live_bg_root",
                project_id: "proj_1",
                depth: 0,
                mode: "team",
                label: "bg-live-team",
                goal: "Background crawler team",
                status: "idle",
                priority: 50,
                cost_usd: 0.05,
                duration_ms: 3000,
                created_by: "human",
                created_at: now,
                updated_at: now,
              },
              {
                id: "run_live_bg_child",
                project_id: "proj_1",
                parent_run_id: "run_live_bg_root",
                depth: 1,
                mode: "solo",
                label: "live-bg-crawler",
                goal: "Crawl latest CVE feed",
                status: "running",
                priority: 75,
                cost_usd: 0.01,
                duration_ms: 1000,
                created_by: "run_live_bg_root",
                created_at: now,
                updated_at: now,
              },
            ],
          }),
        };
      }
      if (url === "/api/runs/run_root1/retry-failed" && init?.method === "POST") {
        return {
          ok: true,
          json: async () => ({ retried: 2, runs: [] }),
        };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    await screen.findByText("工作区 (2)");
    const sidebar = document.querySelector("aside")!;

    // Select run_root1 so run_live_bg_root is genuinely an unselected background team!
    const selectRoot1Btn = [...sidebar.querySelectorAll("button")].find((b) =>
      b.textContent?.includes("sqlite-pool-debate"),
    )!;
    fireEvent.click(selectRoot1Btn);

    const retryBtn = await screen.findByTestId("topbar-retry-failed");

    // 1. Counts ONLY the 2 failed shards (never the cancelled or done siblings)
    expect(retryBtn).toHaveTextContent("补跑失败 (2)");

    // 2. Unselected background team with live running child stays collapsed by default (showing "1运行" badge), and finished historical team stays collapsed
    expect(sidebar.textContent).not.toContain("live-bg-crawler");
    expect(sidebar.textContent).toContain("1运行");
    expect(sidebar.textContent).not.toContain("deep-arch-needle");

    // 3. User explicitly expands and collapses the live background team on demand
    fireEvent.click(screen.getByTestId("toggle-team-run_live_bg_root"));
    await waitFor(() => {
      expect(sidebar.textContent).toContain("live-bg-crawler");
    });
    fireEvent.click(screen.getByTestId("toggle-team-run_live_bg_root"));
    await waitFor(() => {
      expect(sidebar.textContent).not.toContain("live-bg-crawler");
    });

    // 4. Searching a subagent's label filters to its ancestor team without silently mutating collapse state; explicit toggle reveals it and clearing search keeps user's expansion
    const searchInput = screen.getByPlaceholderText("搜索任务或工作区...");
    fireEvent.change(searchInput, { target: { value: "deep-arch-needle" } });
    await waitFor(() => {
      expect(sidebar.textContent).toContain("history-news-team");
      expect(sidebar.textContent).not.toContain("deep-arch-needle");
    });
    fireEvent.click(screen.getByTestId("toggle-team-run_hist_root"));
    await waitFor(() => {
      expect(sidebar.textContent).toContain("deep-arch-needle");
    });
    fireEvent.change(searchInput, { target: { value: "" } });
    await waitFor(() => {
      expect(sidebar.textContent).toContain("deep-arch-needle");
    });

    // 5. Explicitly expand run_root1, select a child shard, trigger retry-failed from child view (still targets team root!), and hide subagents -> active highlight transfers to root row
    fireEvent.click(screen.getByTestId("toggle-team-run_root1"));
    const childBtn = await waitFor(() => {
      const btn = [...sidebar.querySelectorAll("button")].find((b) =>
        b.textContent?.includes("advocate-single-conn"),
      );
      expect(btn).toBeTruthy();
      return btn!;
    });
    fireEvent.click(childBtn);
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_child1");

    fireEvent.click(screen.getByTestId("topbar-retry-failed"));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/runs/run_root1/retry-failed",
        expect.objectContaining({ method: "POST" }),
      );
    });

    fireEvent.click(screen.getByTestId("toggle-hide-subagents"));
    await waitFor(() => {
      expect(sidebar.textContent).toContain("+4");
    });
    const rootBtn = [...sidebar.querySelectorAll("button")].find((b) =>
      b.textContent?.includes("sqlite-pool-debate"),
    )!;
    expect(rootBtn.parentElement?.className).toContain("bg-[var(--surface-active)]");
  });

  it("anchors Composer on current session Lead when inspecting child teammates, supports explicit peer intervention and launching parallel new sessions", async () => {
    const now = new Date().toISOString();
    fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/overview") {
        const base = makeOverviewFixture();
        return {
          ok: true,
          json: async () => ({
            ...base,
            runs: [
              ...base.runs,
              {
                id: "run_sched_1",
                project_id: "proj_1",
                depth: 0,
                mode: "team",
                label: "巡航 · git-commit-audit",
                goal: "Audit latest commit",
                status: "idle",
                priority: 50,
                cost_usd: 0.15,
                duration_ms: 5000,
                created_by: "schedule:sch_git_1",
                created_at: now,
                updated_at: now,
              },
            ],
          }),
        };
      }
      if (url === "/api/runs" && init?.method === "POST") {
        return {
          ok: true,
          json: async () => ({
            id: "run_parallel_new",
            project_id: "proj_1",
            depth: 0,
            mode: "team",
            status: "pending",
          }),
        };
      }
      return { ok: true, json: async () => ({ id: "run_root1", status: "pending" }) };
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    const autopilotBadge = await screen.findByTestId("autopilot-session-badge");
    expect(autopilotBadge).toHaveTextContent("巡航");

    // Clicking a child subagent keeps Composer anchored on THIS session's Root Lead (run_root1), NOT child!
    const sidebar = document.querySelector("aside")!;
    fireEvent.click(screen.getByTestId("toggle-team-run_root1"));
    const childBtn = await waitFor(() => {
      const btn = [...sidebar.querySelectorAll("button")].find((b) =>
        b.textContent?.includes("advocate-single-conn"),
      );
      expect(btn).toBeTruthy();
      return btn!;
    });
    fireEvent.click(childBtn);
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_child1");
    expect(screen.getByTestId("composer-lead-banner")).toHaveTextContent("发给组长");
    expect(screen.getByTestId("composer-lead-banner")).toHaveTextContent("正在看 advocate-single-conn");

    // Sending message while inspecting child routes to POST /api/runs/run_root1/steer (session Lead)!
    const leadArea = screen.getByPlaceholderText(/继续追问或追加任务/);
    fireEvent.change(leadArea, { target: { value: "Audit auth module next" } });
    fireEvent.keyDown(leadArea, { key: "Enter" });
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/runs/run_root1/steer",
        expect.objectContaining({ method: "POST" }),
      );
    });

    // Explicitly click "插话干预此成员" -> routes to POST /api/runs/run_child1/steer!
    fireEvent.click(screen.getByTestId("composer-intervene-peer"));
    const steerArea = screen.getByPlaceholderText(/发送纠偏指令/);
    fireEvent.change(steerArea, { target: { value: "Double check mutex order" } });
    fireEvent.keyDown(steerArea, { key: "Enter" });
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/runs/run_child1/steer",
        expect.objectContaining({ method: "POST" }),
      );
    });

    // Click "新建会话" -> starts a brand-new parallel Session Lead via POST /api/runs with mode=team!
    fireEvent.click(screen.getByTestId("composer-new-session"));
    const newSessionArea = screen.getByPlaceholderText(/输入任务/);
    fireEvent.change(newSessionArea, { target: { value: "Parallel repo audit" } });
    fireEvent.keyDown(newSessionArea, { key: "Enter" });
    await waitFor(() => {
      const postCall = fetchMock.mock.calls.find(
        ([u, init]) => String(u) === "/api/runs" && (init as RequestInit)?.method === "POST",
      );
      expect(postCall).toBeTruthy();
      expect(JSON.parse(String((postCall![1] as RequestInit).body))).toMatchObject({
        project_id: "proj_1",
        mode: "team",
      });
    });
  });

  it("manages zero-token Autopilot presets, workspace radar badge, and DELETE schedule in RightInspector 巡航 tab", async () => {
    const now = new Date().toISOString();
    const ov = {
      ...makeOverviewFixture(),
      schedules: [
        {
          id: "sch_git_1",
          project_id: "proj_1",
          name: "git-commit-audit",
          goal: "Audit latest commit",
          interval_sec: 900,
          trigger_mode: "git_change",
          last_seen_sha: "abcdef1234567890",
          target_mode: "team",
          daily_budget_usd: 15,
          sandbox_mode: "worktree",
          enabled: true,
          next_run_at: now,
          created_at: now,
        },
      ],
    };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.startsWith("/api/overview")) {
        return { ok: true, json: async () => ov };
      }
      if (url === "/api/schedules" && init?.method === "POST") {
        return { ok: true, json: async () => ({ id: "sch_new_1", name: "git-commit-audit" }) };
      }
      if (url === "/api/schedules/sch_git_1" && init?.method === "DELETE") {
        return { ok: true, json: async () => ({ deleted: true }) };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);

    // Workspace row displays active Autopilot radar badge
    const radarBadge = await screen.findByTestId("workspace-autopilot-proj_1");
    expect(radarBadge).toHaveTextContent("1");

    // Open RightInspector 巡航 tab
    fireEvent.click(screen.getByRole("button", { name: /巡航/ }));
    expect(await screen.findByTestId("autopilot-card-sch_git_1")).toHaveTextContent("abcdef1");

    // Click one-click git preset -> POST /api/schedules with git_change + team (dedicated per-rule Lead) + $15
    fireEvent.click(screen.getByTestId("autopilot-preset-git"));
    await waitFor(() => {
      const postCall = fetchMock.mock.calls.find(
        ([u, init]) => String(u) === "/api/schedules" && (init as RequestInit)?.method === "POST",
      );
      expect(postCall).toBeTruthy();
      const body = JSON.parse(String((postCall![1] as RequestInit).body));
      expect(body).toMatchObject({
        project_id: "proj_1",
        trigger_mode: "git_change",
        target_mode: "team",
        daily_budget_usd: 15,
      });
    });

    // Delete existing schedule -> DELETE /api/schedules/sch_git_1
    fireEvent.click(screen.getByTestId("autopilot-delete-sch_git_1"));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/schedules/sch_git_1",
        expect.objectContaining({ method: "DELETE" }),
      );
    });
  });

  it("defaults new swarm sessions to auto workers (workers: 0) with gateway placeholder and toast", async () => {
    const now = new Date().toISOString();
    const base = makeOverviewFixture();
    const ov = {
      ...base,
      runs: [
        ...base.runs,
        {
          id: "run_swarm_1",
          project_id: "proj_1",
          depth: 0,
          mode: "swarm" as const,
          label: "无组长蜂群 (3工蜂)",
          goal: "- Fix parser\n- Fix lexer",
          status: "idle" as const,
          priority: 70,
          cost_usd: 0,
          input_tokens: 0,
          output_tokens: 0,
          duration_ms: 0,
          created_by: "human",
          created_at: now,
          updated_at: now,
        },
      ],
    };
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.startsWith("/api/overview")) {
        return { ok: true, json: async () => ov };
      }
      if (url === "/api/runs" && init?.method === "POST") {
        return { ok: true, json: async () => ({ id: "run_swarm_auto", mode: "swarm", status: "pending" }) };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    await screen.findByTestId("swarm-badge");

    fireEvent.click(screen.getByTestId("composer-new-session"));
    fireEvent.click(screen.getByTitle("协作模式"));
    fireEvent.click(await screen.findByText("无组长蜂群"));

    // Default swarm headcount must be "自动人数" (value 0), never coerced back to 3.
    const workerSelect = screen.getByTitle("平级工蜂数量");
    expect(workerSelect).toHaveTextContent("自动人数");
    fireEvent.click(workerSelect);
    expect(
      await screen.findByText("入口代理按任务复杂度自动决定工蜂数"),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("option", { name: /自动人数/ }));

    const swarmArea = screen.getByPlaceholderText(/发起蜂群任务/);
    fireEvent.change(swarmArea, { target: { value: "- Audit A\n- Audit B" } });
    fireEvent.keyDown(swarmArea, { key: "Enter" });

    await waitFor(() => {
      const postCall = fetchMock.mock.calls.find(
        ([u, init]) => String(u) === "/api/runs" && (init as RequestInit)?.method === "POST",
      );
      expect(postCall).toBeTruthy();
      const body = JSON.parse(String((postCall![1] as RequestInit).body));
      expect(body).toMatchObject({
        project_id: "proj_1",
        mode: "swarm",
        workers: 0,
      });
    });
    expect(
      await screen.findByText(
        /已在 agent-ensemble 启动无组长蜂群（入口代理自动评估人数，工蜂全自主协作，收官结构化汇总）/,
      ),
    ).toBeInTheDocument();
  });

  it("supports leaderless peer swarm mode with manual worker count selector and swarm badge", async () => {
    const now = new Date().toISOString();
    const base = makeOverviewFixture();
    const ov = {
      ...base,
      runs: [
        ...base.runs,
        {
          id: "run_swarm_1",
          project_id: "proj_1",
          depth: 0,
          mode: "swarm" as const,
          label: "无组长蜂群 (3工蜂)",
          goal: "- Fix parser\n- Fix lexer",
          status: "idle" as const,
          priority: 70,
          cost_usd: 0,
          duration_ms: 0,
          created_by: "human",
          created_at: now,
          updated_at: now,
        },
      ],
    };
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.startsWith("/api/overview")) {
        return { ok: true, json: async () => ov };
      }
      if (url === "/api/runs" && init?.method === "POST") {
        return { ok: true, json: async () => ({ id: "run_swarm_new", mode: "swarm", status: "idle" }) };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    const swarmBadge = await screen.findByTestId("swarm-badge");
    expect(swarmBadge).toHaveTextContent("蜂群");

    // Start new session -> verify ONLY 2 multi-agent modes exist (no 单兵直跑!) -> switch to 无组长蜂群 -> pick 4 工蜂 -> submit!
    fireEvent.click(screen.getByTestId("composer-new-session"));
    fireEvent.click(screen.getByTitle("协作模式"));
    expect(screen.queryByText("单兵直跑")).not.toBeInTheDocument();
    fireEvent.click(await screen.findByText("无组长蜂群"));
    fireEvent.click(screen.getByTitle("平级工蜂数量"));
    fireEvent.click(await screen.findByText("4 工蜂"));
    expect(screen.getByTitle("平级工蜂数量")).toHaveTextContent("4 工蜂");

    const swarmArea = screen.getByPlaceholderText(/发起蜂群任务/);
    fireEvent.change(swarmArea, { target: { value: "- Audit A\n- Audit B" } });
    fireEvent.keyDown(swarmArea, { key: "Enter" });

    await waitFor(() => {
      const postCall = fetchMock.mock.calls.find(
        ([u, init]) => String(u) === "/api/runs" && (init as RequestInit)?.method === "POST",
      );
      expect(postCall).toBeTruthy();
      expect(JSON.parse(String((postCall![1] as RequestInit).body))).toMatchObject({
        project_id: "proj_1",
        mode: "swarm",
        workers: 4,
      });
    });
    expect(
      await screen.findByText(
        /已在 agent-ensemble 启动无组长蜂群（4 名平级工蜂 · 0 秒直发 · 入口代理只读待命）/,
      ),
    ).toBeInTheDocument();
  });

  it("defaults swarmWorkers to auto (0) and preserves every persisted legal headcount while normalizing unknown values", async () => {
    expect(useEnsembleStore.getInitialState().swarmWorkers).toBe(0);

    const merge = useEnsembleStore.persist.getOptions().merge!;
    const current = useEnsembleStore.getState();

    // Missing legacy key falls back to auto mode without dropping store actions.
    const migratedOld = merge({}, current);
    expect(migratedOld.swarmWorkers).toBe(0);
    expect(typeof migratedOld.setOverview).toBe("function");

    for (const valid of [0, 2, 3, 4, 6]) {
      expect(merge({ swarmWorkers: valid }, current).swarmWorkers).toBe(valid);
    }
    expect(merge({ swarmWorkers: 5 }, current).swarmWorkers).toBe(0);
    expect(merge({ swarmWorkers: "3" }, current).swarmWorkers).toBe(3);
  });

  it("uploads image attachments via file input and paste, previews and removes chips, and renders inline thumbnails in CenterWorkspace", async () => {
    const now = new Date().toISOString();
    let sentPrompt = "";
    let uploadCount = 0;

    const fetchMock = vi.fn(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url === "/api/attachments" && init?.method === "POST") {
          uploadCount += 1;
          const body = init.body as FormData;
          const file = body.get("file") as File;
          const stored = `att_${uploadCount}_${file.name}`;
          return {
            ok: true,
            status: 201,
            json: async () => ({
              id: `att_${uploadCount}`,
              name: file.name,
              stored_name: stored,
              path: `/Users/expo/.ensemble/attachments/${stored}`,
              mime_type: "image/png",
              size: uploadCount === 1 ? 142 * 1024 : 2 * 1024,
              is_image: true,
              url: `/api/attachments/${stored}`,
            }),
          };
        }
        if (url === "/api/overview") {
          const base = makeOverviewFixture();
          if (sentPrompt) {
            return {
              ok: true,
              json: async () => ({
                ...base,
                runs: base.runs.map((r) =>
                  r.id === "run_root1"
                    ? {
                        ...r,
                        turns: [
                          {
                            seq: 1,
                            prompt: sentPrompt,
                            created_by: "human",
                            created_at: now,
                          },
                        ],
                      }
                    : r,
                ),
              }),
            };
          }
          return { ok: true, json: async () => base };
        }
        if (url === "/api/runs/run_root1/steer" && init?.method === "POST") {
          const payload = JSON.parse(String(init.body));
          sentPrompt = payload.message;
          return {
            ok: true,
            json: async () => ({ id: "run_root1", status: "pending" }),
          };
        }
        return { ok: true, json: async () => ({}) };
      },
    );
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    await screen.findByText("Team 自治决策结论");

    const imageFile = new File(["fake-png-bytes"], "screenshot.png", {
      type: "image/png",
    });
    const fileInput = screen.getByTestId("composer-file-input") as HTMLInputElement;
    Object.defineProperty(fileInput, "files", {
      value: [imageFile],
      configurable: true,
    });
    fireEvent.change(fileInput);
    await waitFor(() => {
      expect(screen.getAllByTestId("composer-attachment-chip")).toHaveLength(1);
      expect(screen.getByTestId("composer-attachment-thumb")).toHaveAttribute(
        "src",
        "/api/attachments/att_1_screenshot.png",
      );
    });

    const pastedFile = new File(["pasted-png"], "pasted.png", {
      type: "image/png",
    });
    const textarea = screen.getByPlaceholderText(/继续追问或追加任务/);
    fireEvent.paste(textarea, {
      clipboardData: {
        items: [
          {
            kind: "file",
            type: "image/png",
            getAsFile: () => pastedFile,
          },
        ],
        files: [pastedFile],
      },
    });
    await waitFor(() => {
      expect(screen.getAllByTestId("composer-attachment-chip")).toHaveLength(2);
    });
    expect(uploadCount).toBe(2);
    const uploadCalls = fetchMock.mock.calls.filter(
      ([u, init]) =>
        String(u) === "/api/attachments" &&
        (init as RequestInit)?.method === "POST",
    );
    expect(uploadCalls).toHaveLength(2);
    expect(
      ((uploadCalls[0][1] as RequestInit).body as FormData).get("file"),
    ).toMatchObject({ name: "screenshot.png" });
    expect(
      ((uploadCalls[1][1] as RequestInit).body as FormData).get("file"),
    ).toMatchObject({ name: "pasted.png" });

    fireEvent.click(screen.getByLabelText("移除 pasted.png"));
    await waitFor(() => {
      expect(screen.getAllByTestId("composer-attachment-chip")).toHaveLength(1);
    });
    expect(screen.queryByText("pasted.png")).not.toBeInTheDocument();

    fireEvent.click(screen.getByTitle("发送给当前会话组长"));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/runs/run_root1/steer",
        expect.objectContaining({ method: "POST" }),
      );
    });
    const steerCall = fetchMock.mock.calls.find(
      ([u, init]) =>
        String(u) === "/api/runs/run_root1/steer" &&
        (init as RequestInit)?.method === "POST",
    );
    const sent = JSON.parse(
      String((steerCall![1] as RequestInit).body),
    ).message as string;
    expect(sent).toContain("请分析以下附件");
    expect(sent).toContain(
      "## Attached Files (Inspect directly with Read/image tools)",
    );
    expect(sent).toContain(
      "- [image] screenshot.png (`image/png`, 142 KB) | url:/api/attachments/att_1_screenshot.png | path:`/Users/expo/.ensemble/attachments/att_1_screenshot.png`",
    );
    expect(sent).not.toContain("pasted.png");

    const inlineImage = await screen.findByTestId("turn-attachment-image");
    expect(inlineImage).toHaveAttribute(
      "src",
      "/api/attachments/att_1_screenshot.png",
    );
    expect(inlineImage).toHaveAttribute("alt", "screenshot.png");
    const imageLink = screen.getByTestId("turn-attachment-image-link");
    expect(imageLink).toHaveAttribute(
      "href",
      "/api/attachments/att_1_screenshot.png",
    );
    expect(imageLink).toHaveAttribute("target", "_blank");
    expect(screen.getByText("请分析以下附件")).toBeInTheDocument();
    expect(
      screen.queryByText(
        "## Attached Files (Inspect directly with Read/image tools)",
      ),
    ).not.toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByTestId("composer-attachments")).not.toBeInTheDocument();
    });
  });

  it("handles drag-and-drop multi-file upload, removes single chips, and surfaces 413 failures without polluting attachments", async () => {
    useToastStore.setState({ toasts: [] });
    const fetchMock = vi.fn(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url === "/api/overview") {
          return { ok: true, json: async () => makeOverviewFixture() };
        }
        if (url === "/api/attachments" && init?.method === "POST") {
          const file = (init.body as FormData).get("file") as File;
          if (file.name === "oversize.png") {
            return {
              ok: false,
              status: 413,
              text: async () =>
                JSON.stringify({ error: "attachment exceeds 25MB limit" }),
            };
          }
          const stored = `att_${file.name}`;
          return {
            ok: true,
            status: 201,
            json: async () => ({
              id: `att_${file.name}`,
              name: file.name,
              stored_name: stored,
              path: `/Users/expo/.ensemble/attachments/${stored}`,
              mime_type: "image/png",
              size: 2 * 1024,
              is_image: true,
              url: `/api/attachments/${stored}`,
            }),
          };
        }
        return { ok: true, json: async () => ({}) };
      },
    );
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    await screen.findByText("Team 自治决策结论");

    const files = [
      new File(["one"], "first.png", { type: "image/png" }),
      new File(["big"], "oversize.png", { type: "image/png" }),
      new File(["two"], "second.png", { type: "image/png" }),
    ];
    const card = screen.getByTestId("composer-card");
    fireEvent.dragOver(card, { dataTransfer: { files } });
    fireEvent.drop(card, { dataTransfer: { files } });

    await waitFor(() => {
      expect(screen.getAllByTestId("composer-attachment-chip")).toHaveLength(2);
      expect(screen.getAllByTestId("composer-attachment-thumb")).toHaveLength(2);
    });
    expect(
      await screen.findByText(
        /附件上传失败: attachment exceeds 25MB limit/,
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText("oversize.png")).not.toBeInTheDocument();

    const uploadCalls = fetchMock.mock.calls.filter(
      ([u, init]) =>
        String(u) === "/api/attachments" &&
        (init as RequestInit)?.method === "POST",
    );
    expect(uploadCalls).toHaveLength(3);
    const uploadedNames = uploadCalls
      .map(
        ([, init]) =>
          ((init as RequestInit).body as FormData).get("file") as File,
      )
      .map((file) => file.name)
      .sort();
    expect(uploadedNames).toEqual(["first.png", "oversize.png", "second.png"]);
    const strip = screen.getByTestId("composer-attachments");
    expect(strip).toHaveTextContent("first.png");
    expect(strip).toHaveTextContent("second.png");

    fireEvent.click(screen.getByLabelText("移除 second.png"));
    await waitFor(() => {
      expect(screen.getAllByTestId("composer-attachment-chip")).toHaveLength(1);
    });
    expect(screen.queryByText("second.png")).not.toBeInTheDocument();
    expect(screen.getByText("first.png")).toBeInTheDocument();
  });

  it("defaults active swarm sessions to read-only gateway queries, routes explicit blackboard deliveries, and remembers last deliver mode across session switches", async () => {
    const now = new Date().toISOString();
    const base = makeOverviewFixture();
    const ov = {
      ...base,
      runs: [
        ...base.runs,
        {
          id: "run_swarm_1",
          project_id: "proj_1",
          depth: 0,
          mode: "swarm" as const,
          label: "无组长蜂群 (3工蜂)",
          goal: "- Audit router",
          status: "idle" as const,
          priority: 70,
          cost_usd: 0,
          input_tokens: 0,
          output_tokens: 0,
          duration_ms: 0,
          created_by: "human",
          created_at: now,
          updated_at: now,
        },
      ],
    };
    const fetchMock = vi.fn(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url === "/api/overview") {
          return { ok: true, json: async () => ov };
        }
        if (url === "/api/runs/run_swarm_1/steer" && init?.method === "POST") {
          return {
            ok: true,
            json: async () => ({ id: "run_swarm_1", status: "idle" }),
          };
        }
        return { ok: true, json: async () => ({}) };
      },
    );
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    await screen.findByTestId("swarm-badge");
    const sidebar = document.querySelector("aside")!;
    const findSidebarRunButton = (text: string) =>
      [...sidebar.querySelectorAll("button")].find((b) =>
        b.textContent?.includes(text),
      )!;
    const steerCalls = () =>
      fetchMock.mock.calls
        .filter(
          ([u, init]) =>
            String(u) === "/api/runs/run_swarm_1/steer" &&
            (init as RequestInit)?.method === "POST",
        )
        .map(([, init]) => JSON.parse(String((init as RequestInit).body)));

    fireEvent.click(findSidebarRunButton("- Audit router"));
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_swarm_1");
    expect(
      within(screen.getByRole("banner")).getByText("无组长蜂群"),
    ).toBeInTheDocument();

    // Default target is the read-only entry agent: never wakes or interrupts workers.
    const banner = screen.getByTestId("composer-lead-banner");
    expect(banner).toHaveTextContent(/^蜂群$/);
    const gatewayBtn = screen.getByTestId("composer-swarm-deliver-gateway");
    const blackboardBtn = screen.getByTestId("composer-swarm-deliver-blackboard");
    expect(gatewayBtn).toHaveTextContent("只读问入口");
    expect(gatewayBtn).toHaveAttribute("aria-pressed", "true");
    expect(blackboardBtn).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByTestId("composer-footer-hint")).toHaveTextContent(
      "不打断工蜂 · Enter 发送",
    );

    let textarea = screen.getByPlaceholderText("向入口追问…");
    fireEvent.change(textarea, { target: { value: "现在进展如何？" } });
    fireEvent.keyDown(textarea, { key: "Enter" });
    await waitFor(() => expect(steerCalls()).toHaveLength(1));
    expect(steerCalls()[0]).toEqual({
      message: "现在进展如何？",
      deliver: "gateway",
    });
    expect(
      await screen.findByText("已向蜂群入口代理发送只读查询（未打断运行中工蜂）"),
    ).toBeInTheDocument();

    // Explicit blackboard switch highlights amber and carries deliver: "blackboard".
    fireEvent.click(blackboardBtn);
    expect(gatewayBtn).toHaveAttribute("aria-pressed", "false");
    expect(blackboardBtn).toHaveAttribute("aria-pressed", "true");
    const boardBanner = screen.getByTestId("composer-lead-banner");
    expect(boardBanner).toHaveTextContent("蜂群 · 黑板");
    expect(boardBanner).toHaveClass("text-[var(--amber)]");
    expect(screen.getByTestId("composer-footer-hint")).toHaveTextContent(
      "工蜂自动认领 · 按任务负载弹性增援 · Enter 发送",
    );
    textarea = screen.getByPlaceholderText("投递新任务到共享黑板…");
    fireEvent.change(textarea, { target: { value: "新增任务：补齐 parser 边界单测" } });
    fireEvent.keyDown(textarea, { key: "Enter" });
    await waitFor(() => expect(steerCalls()).toHaveLength(2));
    expect(steerCalls()[1]).toEqual({
      message: "新增任务：补齐 parser 边界单测",
      deliver: "blackboard",
    });
    expect(
      await screen.findByText("已投递到蜂群共享黑板"),
    ).toBeInTheDocument();

    // Switching to another session and returning preserves the remembered blackboard choice.
    fireEvent.click(findSidebarRunButton("sqlite-pool-debate"));
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_root1");
    expect(
      screen.queryByTestId("composer-swarm-deliver-gateway"),
    ).not.toBeInTheDocument();

    fireEvent.click(findSidebarRunButton("- Audit router"));
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_swarm_1");
    expect(screen.getByTestId("composer-swarm-deliver-gateway")).toHaveAttribute(
      "aria-pressed",
      "false",
    );
    expect(screen.getByTestId("composer-swarm-deliver-blackboard")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(screen.getByTestId("composer-lead-banner")).toHaveTextContent(
      "蜂群 · 黑板",
    );
    textarea = screen.getByPlaceholderText("投递新任务到共享黑板…");
    fireEvent.change(textarea, { target: { value: "追加一条黑板核验任务" } });
    fireEvent.keyDown(textarea, { key: "Enter" });
    await waitFor(() => expect(steerCalls()).toHaveLength(3));
    expect(steerCalls()[2]).toEqual({
      message: "追加一条黑板核验任务",
      deliver: "blackboard",
    });

    // Explicitly switching back to gateway is also remembered and sends deliver: "gateway".
    fireEvent.click(screen.getByTestId("composer-swarm-deliver-gateway"));
    expect(screen.getByTestId("composer-swarm-deliver-gateway")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    textarea = screen.getByPlaceholderText("向入口追问…");
    fireEvent.change(textarea, { target: { value: "收口前请汇总证据" } });
    fireEvent.keyDown(textarea, { key: "Enter" });
    await waitFor(() => expect(steerCalls()).toHaveLength(4));
    expect(steerCalls()[3]).toEqual({
      message: "收口前请汇总证据",
      deliver: "gateway",
    });
  });

  it("allows custom Autopilot rules with only team and swarm targets and submits target_mode swarm", async () => {
    const fetchMock = vi.fn(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url === "/api/overview") {
          return { ok: true, json: async () => makeOverviewFixture() };
        }
        if (url === "/api/schedules" && init?.method === "POST") {
          return {
            ok: true,
            json: async () => ({
              id: "sch_swarm_new",
              name: "nightly-swarm-audit",
              enabled: true,
            }),
          };
        }
        return { ok: true, json: async () => ({}) };
      },
    );
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    await screen.findByText("Team 自治决策结论");

    fireEvent.click(screen.getByRole("button", { name: /巡航/ }));
    fireEvent.click(screen.getByTestId("autopilot-custom-toggle"));

    const selects = screen.getAllByRole("combobox") as HTMLSelectElement[];
    const targetSelect = selects.find((sel) =>
      [...sel.options].some((opt) => opt.value === "swarm"),
    );
    expect(targetSelect).toBeTruthy();
    const options = [...targetSelect!.options];
    expect(options.map((opt) => opt.textContent?.trim())).toEqual([
      "组长协作（专属巡航组长）",
      "无组长蜂群（入口代理自动评估人数）",
    ]);
    expect(
      options.some(
        (opt) => opt.value === "solo" || /单兵直跑/.test(opt.textContent || ""),
      ),
    ).toBe(false);
    expect(screen.queryByText(/单兵直跑/)).not.toBeInTheDocument();

    fireEvent.change(targetSelect!, { target: { value: "swarm" } });
    expect(targetSelect!.value).toBe("swarm");
    fireEvent.change(screen.getByPlaceholderText(/巡航名称/), {
      target: { value: "nightly-swarm-audit" },
    });
    fireEvent.change(
      screen.getByPlaceholderText(/描述触发后要执行的长期巡航目标/),
      { target: { value: "夜间蜂群并行审计" } },
    );
    fireEvent.click(screen.getByRole("button", { name: /创建并启用巡航/ }));

    await waitFor(() => {
      const postCall = fetchMock.mock.calls.find(
        ([u, init]) =>
          String(u) === "/api/schedules" &&
          (init as RequestInit)?.method === "POST",
      );
      expect(postCall).toBeTruthy();
      expect(JSON.parse(String((postCall![1] as RequestInit).body))).toMatchObject({
        project_id: "proj_1",
        name: "nightly-swarm-audit",
        trigger_mode: "git_change",
        target_mode: "swarm",
        interval_sec: 900,
        daily_budget_usd: 15,
        sandbox_mode: "worktree",
        goal: "夜间蜂群并行审计",
      });
    });
  });

  it("soft-archives terminal root sessions with hover button, archived fold restore, and active guard", async () => {
    useToastStore.setState({ toasts: [] });
    const now = new Date().toISOString();
    const archivedRoot = {
      id: "run_arch1",
      project_id: "proj_1",
      depth: 0,
      mode: "team",
      label: "archived-old-session",
      goal: "Archived old mission",
      status: "done",
      priority: 50,
      cost_usd: 0.1,
      input_tokens: 100,
      output_tokens: 20,
      duration_ms: 1000,
      created_by: "human",
      created_at: now,
      updated_at: now,
      archived_at: now,
      output: "Archived final output",
    };
    const base = makeOverviewFixture();
    let overviewState: Record<string, unknown> = {
      ...base,
      stats: { ...base.stats, archived_runs: 1 },
      archived_runs: [archivedRoot],
    };

    const fetchMock = vi.fn(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url.startsWith("/api/overview")) {
          return { ok: true, json: async () => overviewState };
        }
        if (url === "/api/runs/run_root1/archive" && init?.method === "POST") {
          const runs = (overviewState.runs as Record<string, unknown>[]).filter(
            (r) => r.id !== "run_root1" && r.id !== "run_child1",
          );
          const rootRun = (overviewState.runs as Record<string, unknown>[]).find(
            (r) => r.id === "run_root1",
          )!;
          const archived = {
            ...rootRun,
            archived_at: now,
          };
          overviewState = {
            ...overviewState,
            runs,
            archived_runs: [archived, ...(overviewState.archived_runs as unknown[])],
            stats: {
              ...(overviewState.stats as Record<string, unknown>),
              archived_runs: 2,
            },
          };
          return {
            ok: true,
            json: async () => ({
              id: "run_root1",
              archived: true,
              affected: 2,
            }),
          };
        }
        if (url === "/api/runs/run_arch1/archive" && init?.method === "POST") {
          const body = JSON.parse(String(init.body)) as { archived?: boolean };
          if (body.archived === false) {
            overviewState = {
              ...overviewState,
              runs: [
                {
                  ...archivedRoot,
                  archived_at: undefined,
                },
                ...(overviewState.runs as Record<string, unknown>[]),
              ],
              archived_runs: (
                overviewState.archived_runs as Record<string, unknown>[]
              ).filter((r) => r.id !== "run_arch1"),
              stats: {
                ...(overviewState.stats as Record<string, unknown>),
                archived_runs: 1,
              },
            };
          }
          return {
            ok: true,
            json: async () => ({
              id: "run_arch1",
              archived: body.archived !== false,
              affected: 1,
            }),
          };
        }
        if (url === "/api/runs/run_arch1?family=1" && (!init || !init.method)) {
          return {
            ok: true,
            json: async () => ({
              run: archivedRoot,
              family_runs: [archivedRoot],
              tasks: [],
              posts: [],
            }),
          };
        }
        return { ok: true, json: async () => ({}) };
      },
    );
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    await screen.findByText("Team 自治决策结论");

    // Active pending session never shows the hover archive button.
    expect(screen.queryByTestId("archive-run-run_pend1")).not.toBeInTheDocument();
    const archiveBtn = await screen.findByTestId("archive-run-run_root1");
    expect(archiveBtn).toHaveAttribute("title", "归档会话");
    expect(
      screen.getByTestId("archived-runs-toggle"),
    ).toHaveTextContent("已归档 (1)");

    fireEvent.click(archiveBtn);
    await waitFor(() => {
      const postCall = fetchMock.mock.calls.find(
        ([u, init]) =>
          String(u) === "/api/runs/run_root1/archive" &&
          (init as RequestInit)?.method === "POST",
      );
      expect(postCall).toBeTruthy();
      expect(JSON.parse(String((postCall![1] as RequestInit).body))).toMatchObject({
        archived: true,
      });
    });
    expect(await screen.findByText(/已归档会话/)).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId("archived-runs-toggle")).toHaveTextContent(
        "已归档 (2)",
      );
    });
    // Archiving the currently selected session auto-switches to the next active root.
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_pend1");

    fireEvent.click(screen.getByTestId("archived-runs-toggle"));
    const archivedRow = await screen.findByTestId("archived-run-run_arch1");
    const openArchivedBtn = within(archivedRow).getAllByRole("button")[0];
    fireEvent.click(openArchivedBtn);
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_arch1");
    await waitFor(() => {
      const detailCall = fetchMock.mock.calls.find(
        ([u]) => String(u) === "/api/runs/run_arch1?family=1",
      );
      expect(detailCall).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("restore-run-run_arch1"));
    await waitFor(() => {
      const restoreCall = fetchMock.mock.calls.find(
        ([u, init]) =>
          String(u) === "/api/runs/run_arch1/archive" &&
          (init as RequestInit)?.method === "POST" &&
          JSON.parse(String((init as RequestInit).body)).archived === false,
      );
      expect(restoreCall).toBeTruthy();
    });
    expect(await screen.findByText(/已恢复会话/)).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId("archived-runs-toggle")).toHaveTextContent(
        "已归档 (1)",
      );
      expect(screen.queryByTestId("archived-run-run_arch1")).not.toBeInTheDocument();
    });
  });

  it("refetches overview on SSE reconnect, resync overflow, and visibility resume", async () => {
    const instances: Array<{
      url: string;
      onerror: ((ev: Event) => void) | null;
      emit: (type: string, payload?: unknown) => void;
      emitError: () => void;
    }> = [];
    class MockEventSource {
      url: string;
      onerror: ((ev: Event) => void) | null = null;
      closed = false;
      private listeners = new Map<string, Array<(ev: MessageEvent) => void>>();
      constructor(url: string) {
        this.url = url;
        instances.push(this);
      }
      addEventListener(type: string, cb: (ev: MessageEvent) => void) {
        const list = this.listeners.get(type) || [];
        list.push(cb);
        this.listeners.set(type, list);
      }
      emit(type: string, payload: unknown = {}) {
        const ev = { data: JSON.stringify(payload) } as MessageEvent;
        for (const cb of this.listeners.get(type) || []) cb(ev);
      }
      emitError() {
        this.onerror?.(new Event("error"));
      }
      close() {
        this.closed = true;
      }
    }
    vi.stubGlobal("EventSource", MockEventSource);

    render(<App />);
    await screen.findByText("Team 自治决策结论");
    expect(instances).toHaveLength(1);
    const es = instances[0];
    const overviewCalls = () =>
      fetchMock.mock.calls.filter(([u]) => String(u) === "/api/overview")
        .length;
    await waitFor(() => expect(overviewCalls()).toBe(1));

    // First healthy connect rides on the initial snapshot fetch.
    es.emit("connected");
    await new Promise((resolve) => setTimeout(resolve, 30));
    expect(overviewCalls()).toBe(1);

    // Reconnect after an SSE error pulls a fresh full overview.
    es.emitError();
    es.emit("connected");
    await waitFor(() => expect(overviewCalls()).toBe(2));

    // Overflow resync event pulls a fresh full overview.
    es.emit("resync");
    await waitFor(() => expect(overviewCalls()).toBe(3));

    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "hidden",
    });
    document.dispatchEvent(new Event("visibilitychange"));
    await new Promise((resolve) => setTimeout(resolve, 30));
    expect(overviewCalls()).toBe(3);

    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "visible",
    });
    document.dispatchEvent(new Event("visibilitychange"));
    await waitFor(() => expect(overviewCalls()).toBe(4));
  });

  it("hydrates archived team family via ?family=1 and filters archived drawer by search query", async () => {
    useToastStore.setState({ toasts: [] });
    const now = new Date().toISOString();
    const base = makeOverviewFixture();
    const archivedRoot = {
      id: "run_arch_root",
      project_id: "proj_1",
      depth: 0,
      mode: "team",
      label: "archived-team-lead",
      goal: "Historical archive mission",
      status: "done",
      priority: 50,
      cost_usd: 0.3,
      input_tokens: 1000,
      output_tokens: 200,
      duration_ms: 5000,
      created_by: "human",
      created_at: now,
      updated_at: now,
      archived_at: now,
    };
    const archivedSibling = {
      id: "run_arch_other",
      project_id: "proj_2",
      depth: 0,
      mode: "team",
      label: "other-archived",
      goal: "Unrelated legacy run",
      status: "cancelled",
      priority: 10,
      cost_usd: 0,
      input_tokens: 0,
      output_tokens: 0,
      duration_ms: 0,
      created_by: "human",
      created_at: now,
      updated_at: now,
      archived_at: now,
    };
    const memberAlpha = {
      id: "run_arch_alpha",
      project_id: "proj_1",
      parent_run_id: "run_arch_root",
      depth: 1,
      mode: "solo",
      label: "worker-alpha",
      goal: "Audit historical schema",
      status: "done",
      priority: 40,
      cost_usd: 0.08,
      input_tokens: 300,
      output_tokens: 80,
      duration_ms: 1200,
      created_by: "run_arch_root",
      created_at: now,
      updated_at: now,
      archived_at: now,
    };
    const memberBeta = {
      id: "run_arch_beta",
      project_id: "proj_1",
      parent_run_id: "run_arch_root",
      depth: 1,
      mode: "solo",
      label: "worker-beta",
      goal: "Verify archived migrations",
      status: "done",
      priority: 30,
      cost_usd: 0.07,
      input_tokens: 250,
      output_tokens: 70,
      duration_ms: 1100,
      created_by: "run_arch_root",
      created_at: now,
      updated_at: now,
      archived_at: now,
    };
    const familyRunRoot = {
      ...archivedRoot,
      turns: [
        {
          seq: 1,
          prompt: "Historical archive mission",
          created_by: "human",
          output: "Root final synthesis for archived mission",
          created_at: now,
          finished_at: now,
        },
        {
          seq: 2,
          prompt: "Follow-up verification",
          created_by: "human",
          output: "Root verified archived changes",
          created_at: now,
          finished_at: now,
        },
      ],
      output: "Root final synthesis for archived mission",
    };
    const familyPayload = {
      run: familyRunRoot,
      family_runs: [familyRunRoot, memberAlpha, memberBeta],
      tasks: [
        {
          id: "task_arch_1",
          root_run_id: "run_arch_root",
          project_id: "proj_1",
          title: "Historical archive task",
          status: "done",
          priority: 1,
          owner_run_id: "run_arch_alpha",
          created_by: "run_arch_root",
          created_at: now,
          updated_at: now,
        },
        {
          id: "task_arch_2",
          root_run_id: "run_arch_root",
          project_id: "proj_1",
          title: "Archived verification task",
          status: "done",
          priority: 2,
          owner_run_id: "run_arch_beta",
          created_by: "run_arch_root",
          created_at: now,
          updated_at: now,
        },
      ],
      posts: [
        {
          seq: 11,
          project_id: "proj_1",
          root_run_id: "run_arch_root",
          channel: "team:run_arch_root",
          from_run: "run_arch_alpha",
          kind: "finding",
          body: "Archived teammate found schema drift",
          created_at: now,
        },
        {
          seq: 12,
          project_id: "proj_1",
          root_run_id: "run_arch_root",
          channel: "team:run_arch_root",
          from_run: "run_arch_root",
          to_run: "*",
          kind: "decision",
          body: "Archived decision: keep historical schema",
          created_at: now,
        },
      ],
    };
    let familyFetches = 0;
    const fetchMock = vi.fn(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url === "/api/overview") {
          return {
            ok: true,
            json: async () => ({
              ...base,
              stats: { ...base.stats, archived_runs: 2 },
              archived_runs: [archivedRoot, archivedSibling],
            }),
          };
        }
        if (url === "/api/runs/run_arch_root?family=1") {
          familyFetches += 1;
          return { ok: true, json: async () => familyPayload };
        }
        if (url.startsWith("/api/state")) {
          return {
            ok: true,
            json: async () => ({
              project: "agent-ensemble",
              path: "/Users/expo/.ensemble/projects/agent-ensemble/STATE.md",
              content: "# state",
            }),
          };
        }
        return { ok: true, json: async () => ({}) };
      },
    );
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    await screen.findByText("Team 自治决策结论");
    expect(screen.getByTestId("archived-runs-toggle")).toHaveTextContent(
      "已归档 (2)",
    );

    const search = screen.getByPlaceholderText("搜索任务或工作区...");
    // Project name matches archived drawer entries as well.
    fireEvent.change(search, { target: { value: "agent-peer" } });
    expect(screen.getByTestId("archived-match-count")).toHaveTextContent(
      "匹配 1",
    );
    fireEvent.click(screen.getByTestId("archived-runs-toggle"));
    expect(
      await screen.findByTestId("archived-run-run_arch_other"),
    ).toBeInTheDocument();
    expect(
      screen.queryByTestId("archived-run-run_arch_root"),
    ).not.toBeInTheDocument();

    // Match by run ID and explain zero-match queries.
    fireEvent.change(search, { target: { value: "run_arch_root" } });
    expect(screen.getByTestId("archived-match-count")).toHaveTextContent(
      "匹配 1",
    );
    expect(
      await screen.findByTestId("archived-run-run_arch_root"),
    ).toBeInTheDocument();
    expect(
      screen.queryByTestId("archived-run-run_arch_other"),
    ).not.toBeInTheDocument();

    fireEvent.change(search, { target: { value: "no-such-session" } });
    expect(screen.getByTestId("archived-match-count")).toHaveTextContent(
      "匹配 0",
    );
    expect(
      await screen.findByText(/无匹配.*的已归档会话/),
    ).toBeInTheDocument();

    // Match by goal/title, then open the archived root for full-family read-only view.
    fireEvent.change(search, {
      target: { value: "Historical archive mission" },
    });
    const matchedRow = await screen.findByTestId(
      "archived-run-run_arch_root",
    );
    fireEvent.click(within(matchedRow).getAllByRole("button")[0]);

    await waitFor(() => expect(familyFetches).toBe(1));
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_arch_root");

    expect(await screen.findByTestId("archived-family-banner")).toHaveTextContent(
      "已归档",
    );
    expect(screen.getByText("平级常驻队友 (2)")).toBeInTheDocument();
    expect(screen.getAllByText("worker-alpha").length).toBeGreaterThan(0);
    expect(screen.getAllByText("worker-beta").length).toBeGreaterThan(0);
    expect(screen.getByText("Historical archive task")).toBeInTheDocument();
    expect(
      screen.getByText("Archived teammate found schema drift"),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/只读历史视图.*3 名成员/),
    ).toBeInTheDocument();
    expect(
      await screen.findByText("Lead · archived-team-lead"),
    ).toBeInTheDocument();
    expect(screen.getByText("已归档 · 只读")).toBeInTheDocument();
    expect(screen.getByText("3/3 · 100%")).toBeInTheDocument();

    // Restore then re-archive the same root in-session: family cache must re-fetch cleanly.
    const archivedOverview = {
      ...base,
      stats: { ...base.stats, archived_runs: 2 },
      archived_runs: [archivedRoot, archivedSibling],
    };
    const restoredOverview = {
      ...base,
      stats: { ...base.stats, archived_runs: 1 },
      runs: [
        ...base.runs,
        { ...archivedRoot, archived_at: null },
        { ...memberAlpha, archived_at: null },
        { ...memberBeta, archived_at: null },
      ],
      archived_runs: [archivedSibling],
    };
    act(() => {
      useEnsembleStore.getState().setOverview(restoredOverview as never);
    });
    expect(useEnsembleStore.getState().runFamilyById["run_arch_root"]).toBeUndefined();

    act(() => {
      useEnsembleStore.getState().setOverview(archivedOverview as never);
    });
    await waitFor(() => expect(familyFetches).toBe(2));
  });

  it("aligns topology terminology and toggles hide-completed across spatial DAG and temporal swimlane views", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/overview") {
        const base = makeOverviewFixture();
        return {
          ok: true,
          json: async () => ({
            ...base,
            runs: base.runs.map((r) =>
              r.id === "run_root1" ? { ...r, status: "running" } : r,
            ),
          }),
        };
      }
      return { ok: true, json: async () => ({}) };
    });

    render(<App />);
    await screen.findByText("Team 自治决策结论");
    fireEvent.click(screen.getByRole("button", { name: "拓扑图" }));
    const canvas = await screen.findByTestId("topology-canvas");
    expect(
      screen.getByRole("button", { name: /空间拓扑/ }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /时序泳道/ }),
    ).toBeInTheDocument();
    expect(screen.queryByText("空间编排拓扑")).not.toBeInTheDocument();
    expect(screen.queryByText("多轮唤醒因果泳道")).not.toBeInTheDocument();

    expect(
      canvas.querySelector('[data-topo-node="run_child1"]'),
    ).toBeNull();
    expect(canvas.querySelector('[data-topo-node="task:task_1"]')).toBeNull();
    const toggleOn = canvas.querySelector(
      "[data-topo-hide-completed]",
    ) as HTMLElement;
    expect(toggleOn).toBeTruthy();
    expect(toggleOn.getAttribute("aria-pressed")).toBe("true");
    expect(toggleOn.textContent).toContain("已藏 1 个已完成");
    expect(
      canvas.querySelector(".topo-cluster-head")?.textContent,
    ).toContain("已藏 1");

    fireEvent.click(toggleOn);
    expect(useEnsembleStore.getState().topologyHideCompleted).toBe(false);
    expect(
      canvas.querySelector('[data-topo-node="run_child1"]'),
    ).toBeTruthy();
    expect(
      canvas.querySelector('[data-topo-node="task:task_1"]'),
    ).toBeTruthy();
    const toggleOff = canvas.querySelector(
      "[data-topo-hide-completed]",
    ) as HTMLElement;
    expect(toggleOff.getAttribute("aria-pressed")).toBe("false");
    expect(toggleOff.textContent).toContain("隐藏已完成");

    fireEvent.click(toggleOff);
    expect(useEnsembleStore.getState().topologyHideCompleted).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: /时序泳道/ }));
    expect(canvas.getAttribute("data-visual-mode")).toBe("swimlane");
    expect(
      canvas.querySelector('[data-topo-node="turn:run_child1:1"]'),
    ).toBeNull();
    expect(
      canvas.querySelector('[data-topo-node="turn:run_root1:1"]'),
    ).toBeTruthy();
  });

  it("collapses system wake prompts by default in CenterWorkspace, expands on demand, keeps human turns open, and shows readonly gateway header", async () => {
    const now = new Date().toISOString();
    const longQuiescePrompt = `### Swarm Quiescence Report\n\n${"Worker evidence line with detailed findings.\n".repeat(420)}`;
    const base = makeOverviewFixture();
    const swarmRun = {
      id: "run_swarm_fold",
      project_id: "proj_1",
      depth: 0,
      mode: "swarm" as const,
      label: "蜂群折叠测试",
      goal: "- Audit router",
      status: "running" as const,
      priority: 70,
      sandbox_mode: "worktree" as const,
      cost_usd: 0,
      input_tokens: 0,
      output_tokens: 0,
      duration_ms: 0,
      created_by: "human",
      created_at: now,
      updated_at: now,
      turns: [
        {
          seq: 1,
          prompt: "原始人类首轮任务：审计路由",
          created_by: "human",
          created_at: now,
        },
        {
          seq: 2,
          prompt: longQuiescePrompt,
          created_by: "team-quiesced",
          created_at: now,
        },
        {
          seq: 3,
          prompt: "Mailbox 唤醒上下文：请复核锁顺序",
          created_by: "mailbox",
          created_at: now,
        },
        {
          seq: 4,
          prompt: "Follow-up wave 补查上下文：验证边界",
          created_by: "followup-wave",
          created_at: now,
        },
        {
          seq: 5,
          prompt: "人类追问：直接给我结论",
          created_by: "human",
          created_at: now,
        },
        {
          seq: 6,
          prompt: "Peer 质询上下文：反驳证据",
          created_by: "peer:worker-a",
          created_at: now,
        },
        {
          seq: 7,
          prompt: "Schedule 巡航上下文：周期巡检",
          created_by: "schedule:nightly",
          created_at: now,
        },
      ],
    };
    const ov = { ...base, runs: [...base.runs, swarmRun] };
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      if (String(input) === "/api/overview") {
        return { ok: true, json: async () => ov };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);

    // Exact actor classification: human/first turn stays open; only explicit schedule is foldable on turn 1.
    expect(isSystemWakeActor("human", true)).toBe(false);
    expect(isSystemWakeActor("team-quiesced", true)).toBe(false);
    expect(isSystemWakeActor("schedule:nightly", true)).toBe(true);
    for (const actor of [
      "team-quiesced",
      "mailbox",
      "task-board",
      "followup-wave",
      "peer:worker-a",
      "schedule:nightly",
    ]) {
      expect(isSystemWakeActor(actor, false)).toBe(true);
    }
    expect(isSystemWakeActor("human", false)).toBe(false);
    expect(summarizeSystemWakePrompt("team-quiesced", longQuiescePrompt)).toMatch(
      /^系统自动注入收敛汇总上下文 · \d+(\.\d)? KB$/,
    );

    render(<App />);
    await waitFor(() =>
      expect(useEnsembleStore.getState().overview.runs).toHaveLength(ov.runs.length),
    );
    const findSidebarRunButton = (text: string) => {
      const sidebar = document.querySelector("aside")!;
      return [...sidebar.querySelectorAll("button")].find((b) =>
        b.textContent?.includes(text),
      )!;
    };
    fireEvent.click(findSidebarRunButton("蜂群折叠测试"));
    await waitFor(() =>
      expect(useEnsembleStore.getState().selectedRunId).toBe("run_swarm_fold"),
    );

    // Human first turn and human follow-up stay fully expanded.
    expect(
      await screen.findByText("原始人类首轮任务：审计路由"),
    ).toBeInTheDocument();
    expect(screen.getByText("人类追问：直接给我结论")).toBeInTheDocument();
    expect(screen.getByText("Turn #1")).toBeInTheDocument();
    expect(screen.getByText("Steer #5")).toBeInTheDocument();

    // Swarm Gateway header shows readonly instead of worktree.
    const firstMeta = screen.getByTestId("turn-meta-1");
    expect(firstMeta).toHaveTextContent("readonly");
    expect(firstMeta).not.toHaveTextContent("worktree");

    // Turn labels for every system wake actor.
    expect(screen.getByText("全队收敛汇总 #2")).toBeInTheDocument();
    expect(screen.getByText("邮箱唤醒 #3")).toBeInTheDocument();
    expect(screen.getByText("二次补查唤醒 #4")).toBeInTheDocument();
    expect(screen.getByText("同伴质询 #6")).toBeInTheDocument();
    expect(screen.getByText("定时巡航 #7")).toBeInTheDocument();

    // System wake prompts stay collapsed; raw 16KB+ prompt is absent from the main stream.
    expect(document.body.textContent).not.toContain("### Swarm Quiescence Report");
    expect(
      screen.queryByText("Mailbox 唤醒上下文：请复核锁顺序"),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByText("Follow-up wave 补查上下文：验证边界"),
    ).not.toBeInTheDocument();
    expect(screen.queryByTestId("turn-prompt-2")).not.toBeInTheDocument();
    expect(screen.queryByTestId("turn-prompt-4")).not.toBeInTheDocument();
    const toggle4 = screen.getByTestId("system-prompt-toggle-4");
    expect(toggle4).toHaveTextContent("系统自动注入二次补查唤醒上下文");
    expect(toggle4).toHaveTextContent("展开上下文");
    expect(screen.queryByText("Follow-up wave 补查上下文：验证边界")).not.toBeInTheDocument();

    const toggle2 = screen.getByTestId("system-prompt-toggle-2");
    expect(toggle2).toHaveTextContent("系统自动注入收敛汇总上下文");
    expect(toggle2).toHaveTextContent(/KB/);
    expect(toggle2).toHaveTextContent("展开上下文");
    expect(toggle2).toHaveAttribute("aria-expanded", "false");

    // Clicking expands the full original prompt and flips the control copy.
    fireEvent.click(toggle2);
    const expandedPrompt = await screen.findByTestId("turn-prompt-2");
    expect(expandedPrompt).toHaveTextContent("### Swarm Quiescence Report");
    expect(expandedPrompt).toHaveTextContent("Worker evidence line with detailed findings.");
    expect(toggle2).toHaveAttribute("aria-expanded", "true");
    expect(toggle2).toHaveTextContent("收起");
    expect(screen.queryByTestId("turn-prompt-3")).not.toBeInTheDocument();

    // Independent per-turn expansion for mailbox wake, then collapse team-quiesced again.
    fireEvent.click(screen.getByTestId("system-prompt-toggle-3"));
    expect(await screen.findByTestId("turn-prompt-3")).toHaveTextContent(
      "Mailbox 唤醒上下文：请复核锁顺序",
    );
    fireEvent.click(toggle4);
    expect(await screen.findByTestId("turn-prompt-4")).toHaveTextContent(
      "Follow-up wave 补查上下文：验证边界",
    );
    expect(toggle4).toHaveTextContent("收起");
    fireEvent.click(toggle2);
    expect(screen.queryByTestId("turn-prompt-2")).not.toBeInTheDocument();
    expect(toggle2).toHaveTextContent("展开上下文");
    expect(screen.getByTestId("turn-prompt-3")).toBeInTheDocument();
  });

  it("unifies ComposerBar swarm deliver labels to 问入口/补查 after settlement while keeping 只读问入口 while running", async () => {
    const now = new Date().toISOString();
    const base = makeOverviewFixture();
    const mkSwarm = (id: string, label: string, status: "done" | "running") => ({
      id,
      project_id: "proj_1",
      depth: 0,
      mode: "swarm" as const,
      label,
      goal: "- Audit router",
      status,
      priority: 70,
      cost_usd: 0,
      input_tokens: 0,
      output_tokens: 0,
      duration_ms: 0,
      created_by: "human",
      created_at: now,
      updated_at: now,
    });
    const ov = {
      ...base,
      runs: [
        ...base.runs,
        mkSwarm("run_swarm_done", "已收口蜂群", "done"),
        mkSwarm("run_swarm_live", "运行中蜂群", "running"),
      ],
    };
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      if (String(input) === "/api/overview") {
        return { ok: true, json: async () => ov };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    await waitFor(() =>
      expect(useEnsembleStore.getState().overview.runs).toHaveLength(ov.runs.length),
    );
    const findSidebarRunButton = (text: string) => {
      const sidebar = document.querySelector("aside")!;
      return [...sidebar.querySelectorAll("button")].find((b) =>
        b.textContent?.includes(text),
      )!;
    };

    // Settled swarm: compact banner + segmented button shows 问入口/补查 + crisp hint.
    fireEvent.click(findSidebarRunButton("已收口蜂群"));
    await waitFor(() =>
      expect(useEnsembleStore.getState().selectedRunId).toBe("run_swarm_done"),
    );
    const settledBanner = screen.getByTestId("composer-lead-banner");
    expect(settledBanner).toHaveTextContent(/^蜂群$/);
    let gatewayBtn = screen.getByTestId("composer-swarm-deliver-gateway");
    let blackboardBtn = screen.getByTestId("composer-swarm-deliver-blackboard");
    expect(gatewayBtn).toHaveTextContent("问入口/补查");
    expect(gatewayBtn).not.toHaveTextContent("只读问入口");
    expect(blackboardBtn).toHaveTextContent("投递黑板");
    expect(screen.getByPlaceholderText("向入口追问…")).toBeInTheDocument();
    expect(screen.getByTestId("composer-footer-hint")).toHaveTextContent(
      "自动评估直答或按需唤醒 · Enter 发送",
    );

    fireEvent.click(blackboardBtn);
    expect(screen.getByTestId("composer-lead-banner")).toHaveTextContent("蜂群 · 黑板");
    expect(screen.getByTestId("composer-footer-hint")).toHaveTextContent(
      "按任务数自动弹性唤醒或扩容 · Enter 发送",
    );
    expect(screen.queryByTestId("composer-swarm-wake-select")).not.toBeInTheDocument();
    expect(screen.queryByTestId("composer-swarm-scale-up")).not.toBeInTheDocument();
    expect(screen.queryByTestId("composer-swarm-scale-down")).not.toBeInTheDocument();
    expect(gatewayBtn).toHaveTextContent("问入口/补查");
    expect(blackboardBtn).toHaveTextContent("投递黑板");

    // Running swarm remembers blackboard across session switches with zero manual scale buttons,
    // and keeps the original read-only gateway labels on the gateway button/hint.
    fireEvent.click(findSidebarRunButton("运行中蜂群"));
    await waitFor(() =>
      expect(useEnsembleStore.getState().selectedRunId).toBe("run_swarm_live"),
    );
    expect(screen.queryByTestId("composer-swarm-wake-select")).not.toBeInTheDocument();
    expect(screen.queryByTestId("composer-swarm-scale-up")).not.toBeInTheDocument();
    expect(screen.queryByTestId("composer-swarm-scale-down")).not.toBeInTheDocument();
    gatewayBtn = screen.getByTestId("composer-swarm-deliver-gateway");
    blackboardBtn = screen.getByTestId("composer-swarm-deliver-blackboard");
    expect(blackboardBtn).toHaveAttribute("aria-pressed", "true");
    expect(gatewayBtn).toHaveTextContent("只读问入口");
    expect(gatewayBtn).not.toHaveTextContent("问入口/补查");
    expect(blackboardBtn).toHaveTextContent("投递黑板");

    fireEvent.click(gatewayBtn);
    const liveBanner = screen.getByTestId("composer-lead-banner");
    expect(liveBanner).toHaveTextContent(/^蜂群$/);
    expect(screen.getByTestId("composer-footer-hint")).toHaveTextContent(
      "不打断工蜂 · Enter 发送",
    );
  });

  it("renders SWARM GATEWAY, readonly sandbox and T1 评估派发 in swarm topology and inspector while team stays TEAM LEAD", async () => {
    const now = new Date().toISOString();
    const base = makeOverviewFixture();
    const swarmRun = {
      id: "run_swarm_topo",
      project_id: "proj_1",
      depth: 0,
      mode: "swarm" as const,
      label: "蜂群拓扑入口",
      goal: "- Audit router",
      status: "running" as const,
      priority: 70,
      sandbox_mode: "worktree" as const,
      cost_usd: 0,
      input_tokens: 0,
      output_tokens: 0,
      duration_ms: 0,
      created_by: "human",
      created_at: now,
      updated_at: now,
      turns: [
        {
          seq: 1,
          prompt: "- Audit router",
          created_by: "human",
          created_at: now,
        },
      ],
    };
    const worker = {
      id: "run_swarm_worker1",
      project_id: "proj_1",
      parent_run_id: "run_swarm_topo",
      depth: 1,
      mode: "swarm" as const,
      label: "工蜂-alpha",
      goal: "Audit router",
      status: "running" as const,
      priority: 60,
      sandbox_mode: "worktree" as const,
      cost_usd: 0,
      input_tokens: 0,
      output_tokens: 0,
      duration_ms: 0,
      created_by: "run_swarm_topo",
      created_at: now,
      updated_at: now,
    };
    const ov = { ...base, runs: [...base.runs, swarmRun, worker] };
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      if (String(input) === "/api/overview") {
        return { ok: true, json: async () => ov };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);
    await waitFor(() =>
      expect(useEnsembleStore.getState().overview.runs).toHaveLength(ov.runs.length),
    );
    const findSidebarRunButton = (text: string) => {
      const sidebar = document.querySelector("aside")!;
      return [...sidebar.querySelectorAll("button")].find((b) =>
        b.textContent?.includes(text),
      )!;
    };
    fireEvent.click(findSidebarRunButton("蜂群拓扑入口"));
    await waitFor(() =>
      expect(useEnsembleStore.getState().selectedRunId).toBe("run_swarm_topo"),
    );
    fireEvent.click(screen.getByRole("button", { name: "拓扑图" }));
    const canvas = await screen.findByTestId("topology-canvas");

    expect(within(canvas).getByText("SWARM GATEWAY")).toBeInTheDocument();
    expect(within(canvas).getByText("readonly")).toBeInTheDocument();
    expect(within(canvas).getByText("T1 评估派发")).toBeInTheDocument();
    expect(within(canvas).queryByText("TEAM LEAD")).not.toBeInTheDocument();
    expect(within(canvas).queryByText("T1 拆解")).not.toBeInTheDocument();
    const zoneLabel = canvas.querySelector(".topo-sandbox-label");
    expect(zoneLabel?.textContent).toContain("只读入口");
    expect(zoneLabel?.textContent).not.toContain("团队共享隔离工作树");

    const leadCard = canvas.querySelector(
      '[data-topo-node="run_swarm_topo"]',
    ) as HTMLElement;
    expect(leadCard).toBeTruthy();
    fireEvent.pointerDown(leadCard, { button: 0, pointerId: 11, clientX: 200, clientY: 160 });
    fireEvent.pointerUp(canvas, { pointerId: 11, clientX: 200, clientY: 160 });
    fireEvent.click(leadCard);
    const drawer = await screen.findByTestId("topology-inspector-drawer");
    expect(within(drawer).getByText("SWARM GATEWAY")).toBeInTheDocument();
    expect(within(drawer).queryByText("TEAM LEAD")).not.toBeInTheDocument();
    expect(
      within(drawer).getByTestId("topology-inspector-sandbox"),
    ).toHaveTextContent("sandbox: readonly");

    fireEvent.click(screen.getByRole("button", { name: /时序泳道/ }));
    expect(within(canvas).getByText("SWARM GATEWAY")).toBeInTheDocument();
    expect(within(canvas).getByText("sandbox: readonly")).toBeInTheDocument();
    expect(within(canvas).queryByText("TEAM LEAD")).not.toBeInTheDocument();

    // Team sessions keep TEAM LEAD / shared-wt / T1 拆解 untouched.
    fireEvent.click(findSidebarRunButton("sqlite-pool-debate"));
    await waitFor(() =>
      expect(useEnsembleStore.getState().selectedRunId).toBe("run_root1"),
    );
    expect(within(canvas).getByText("TEAM LEAD")).toBeInTheDocument();
    expect(
      within(canvas).getAllByText("sandbox: shared-wt").length,
    ).toBeGreaterThan(0);
    expect(within(canvas).getByText("T1 拆解")).toBeInTheDocument();
  });

  it("collapses task-board, peer:* and schedule:* system wake turns by default with localized labels and expands on demand", async () => {
    const now = new Date().toISOString();
    const base = makeOverviewFixture();
    const multiWakeRun = {
      id: "run_sys_labels",
      project_id: "proj_1",
      depth: 0,
      mode: "team" as const,
      label: "多源系统唤醒",
      goal: "Multi wake mission",
      status: "done" as const,
      priority: 70,
      cost_usd: 0.1,
      input_tokens: 100,
      output_tokens: 50,
      duration_ms: 1000,
      created_by: "human",
      created_at: now,
      updated_at: now,
      turns: [
        { seq: 1, prompt: "Initial human prompt visible", output: "Turn 1 reply", created_by: "human", created_at: now },
        { seq: 2, prompt: "Task board wake raw context: claim T9", output: "Claimed T9", created_by: "task-board", created_at: now },
        { seq: 3, prompt: "Peer challenge raw context from peer-1", output: "Rebuttal ok", created_by: "peer:peer-1", created_at: now },
        { seq: 4, prompt: "Scheduled autopilot raw trigger payload", output: "Cron ok", created_by: "schedule:sch_9", created_at: now },
      ],
    };
    const ov = { ...base, runs: [...base.runs, multiWakeRun] };
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/overview") {
        return { ok: true, json: async () => ov };
      }
      if (url.startsWith("/api/runs/run_sys_labels")) {
        return {
          ok: true,
          json: async () =>
            url.includes("family=1")
              ? { run: multiWakeRun, family_runs: [multiWakeRun], tasks: [], posts: [] }
              : multiWakeRun,
        };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);
    useEnsembleStore.setState({ viewMode: "workspace" });

    render(<App />);
    await waitFor(() =>
      expect(useEnsembleStore.getState().overview.runs).toHaveLength(ov.runs.length),
    );
    const sidebar = document.querySelector("aside")!;
    const btn = [...sidebar.querySelectorAll("button")].find((b) =>
      b.textContent?.includes("多源系统唤醒"),
    )!;
    fireEvent.click(btn);
    await waitFor(() =>
      expect(useEnsembleStore.getState().selectedRunId).toBe("run_sys_labels"),
    );
    await screen.findByText("Initial human prompt visible");

    expect(screen.getByText("任务解锁唤醒 #2")).toBeInTheDocument();
    expect(screen.getByText("同伴质询 #3")).toBeInTheDocument();
    expect(screen.getByText("定时巡航 #4")).toBeInTheDocument();
    expect(screen.queryByTestId("turn-prompt-2")).not.toBeInTheDocument();
    expect(screen.queryByTestId("turn-prompt-3")).not.toBeInTheDocument();
    expect(screen.queryByTestId("turn-prompt-4")).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId("system-prompt-toggle-3"));
    expect(screen.getByTestId("turn-prompt-3")).toHaveTextContent(
      "Peer challenge raw context from peer-1",
    );
    expect(screen.queryByTestId("turn-prompt-2")).not.toBeInTheDocument();
  });

  it("unwraps busy-queued human follow-up prompts and aggregates team family cost in TopBar for root sessions", async () => {
    const now = new Date().toISOString();
    const base = makeOverviewFixture();
    const wrappedPrompt = [
      "### Swarm Gateway — Human Follow-up (Read-Only)",
      "Do NOT launch workers, message peers, or modify tasks/board.",
      "",
      "### Team Roster",
      "- peer-1 [peer, status=running, turns=1]",
      "",
      "### Incoming Human Message",
      "- [#1 message | direct -> you] human:",
      "  现在进展到哪了？简短汇报一下当前工蜂状态。",
      "",
      "Answer concisely for the human from verified state, then end this turn back to `idle`.",
    ].join("\n");
    const gwRoot = {
      id: "run_gw_cost",
      project_id: "proj_1",
      depth: 0,
      mode: "swarm" as const,
      label: "无组长蜂群 (2工蜂 · 自动)",
      goal: "Rust 动态调研",
      status: "done" as const,
      priority: 70,
      cost_usd: 1.26,
      input_tokens: 21000,
      output_tokens: 6000,
      duration_ms: 60000,
      created_by: "human",
      created_at: now,
      updated_at: now,
      turns: [
        { seq: 1, prompt: "Rust 动态调研", output: "已启动 2 名工蜂", created_by: "human", created_at: now },
        { seq: 2, prompt: wrappedPrompt, output: "两名工蜂运行中", created_by: "human", created_at: now },
      ],
    };
    const gwPeer1 = {
      id: "run_gw_p1",
      project_id: "proj_1",
      parent_run_id: "run_gw_cost",
      depth: 1,
      mode: "swarm" as const,
      label: "peer-1",
      goal: "worker 1",
      status: "done" as const,
      priority: 70,
      cost_usd: 7.99,
      input_tokens: 200000,
      output_tokens: 20000,
      duration_ms: 120000,
      created_by: "run_gw_cost",
      created_at: now,
      updated_at: now,
    };
    const gwPeer2 = {
      id: "run_gw_p2",
      project_id: "proj_1",
      parent_run_id: "run_gw_cost",
      depth: 1,
      mode: "swarm" as const,
      label: "peer-2",
      goal: "worker 2",
      status: "done" as const,
      priority: 70,
      cost_usd: 5.89,
      input_tokens: 180000,
      output_tokens: 16000,
      duration_ms: 100000,
      created_by: "run_gw_cost",
      created_at: now,
      updated_at: now,
    };
    const ov = { ...base, runs: [...base.runs, gwRoot, gwPeer1, gwPeer2] };
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/overview") {
        return { ok: true, json: async () => ov };
      }
      if (url.startsWith("/api/runs/run_gw_cost")) {
        return {
          ok: true,
          json: async () =>
            url.includes("family=1")
              ? { run: gwRoot, family_runs: [gwRoot, gwPeer1, gwPeer2], tasks: [], posts: [] }
              : gwRoot,
        };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);
    useEnsembleStore.setState({ viewMode: "workspace" });

    render(<App />);
    await waitFor(() =>
      expect(useEnsembleStore.getState().overview.runs).toHaveLength(ov.runs.length),
    );
    const sidebar = document.querySelector("aside")!;
    const btn = [...sidebar.querySelectorAll("button")].find((b) =>
      b.textContent?.includes("Rust 动态调研"),
    )!;
    fireEvent.click(btn);
    await waitFor(() =>
      expect(useEnsembleStore.getState().selectedRunId).toBe("run_gw_cost"),
    );

    // Wrapped busy-queued human turn shows ONLY the clean human message; English system wrapper stays collapsed.
    expect(await screen.findByTestId("turn-prompt-2")).toHaveTextContent(
      "现在进展到哪了？简短汇报一下当前工蜂状态。",
    );
    expect(screen.getByTestId("turn-prompt-2")).not.toHaveTextContent(
      "Do NOT launch workers",
    );
    expect(screen.queryByTestId("wrapped-context-body-2")).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId("wrapped-context-toggle-2"));
    expect(screen.getByTestId("wrapped-context-body-2")).toHaveTextContent(
      "Do NOT launch workers",
    );

    // TopBar shows team total spend ($15.14) with breakdown tooltip on the root session.
    const topCost = screen.getByTestId("topbar-cost");
    expect(topCost).toHaveTextContent("整队 $15.14");
    expect(topCost).toHaveAttribute(
      "title",
      "整队总计 $15.14（入口 $1.26 + 2 名成员 $13.88）",
    );

    // Selecting a child worker switches TopBar back to that individual worker's cost ($7.99).
    useEnsembleStore.getState().selectRun("run_gw_p1");
    await waitFor(() =>
      expect(screen.getByTestId("topbar-cost")).toHaveTextContent("$7.99"),
    );
    expect(screen.getByTestId("topbar-cost")).not.toHaveTextContent("整队");
  });

  it("TopBar isolates run action buttons in a shrink-0 group and shows active worker status when swarm root is idle", async () => {
    const gwRoot = {
      id: "run_swarm_wave",
      project_id: "proj_1",
      depth: 0,
      mode: "swarm" as const,
      label: "无组长蜂群（网关自动编队）",
      goal: "整理儿童康复 HTML 页面",
      status: "idle" as const,
      cost_usd: 1.5,
      input_tokens: 10000,
      output_tokens: 2000,
      duration_ms: 45000,
      turns: [
        { seq: 1, prompt: "t1", output: "o1", created_at: "2026-12-28T01:00:00Z" },
        { seq: 2, prompt: "t2", output: "o2", created_at: "2026-12-28T02:00:00Z" },
      ],
      created_at: "2026-12-28T01:00:00Z",
      updated_at: "2026-12-28T02:00:00Z",
    };
    const gwPeer1 = {
      id: "run_swarm_p1",
      project_id: "proj_1",
      parent_run_id: "run_swarm_wave",
      depth: 1,
      mode: "swarm" as const,
      label: "peer-1",
      goal: "p1",
      status: "running" as const,
      cost_usd: 3.2,
      input_tokens: 50000,
      output_tokens: 8000,
      duration_ms: 12000,
      created_at: "2026-12-28T02:00:01Z",
      updated_at: "2026-12-28T02:00:05Z",
    };
    const gwPeer2 = {
      id: "run_swarm_p2",
      project_id: "proj_1",
      parent_run_id: "run_swarm_wave",
      depth: 1,
      mode: "swarm" as const,
      label: "peer-2",
      goal: "p2",
      status: "running" as const,
      cost_usd: 2.1,
      input_tokens: 40000,
      output_tokens: 6000,
      duration_ms: 10000,
      created_at: "2026-12-28T02:00:01Z",
      updated_at: "2026-12-28T02:00:05Z",
    };
    const base = makeOverviewFixture();
    const ov = {
      ...base,
      runs: [gwRoot, gwPeer1, gwPeer2],
    };
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url === "/api/overview") return { ok: true, json: async () => ov };
        if (url.startsWith("/api/runs/run_swarm_wave")) {
          return {
            ok: true,
            json: async () =>
              url.includes("family=1")
                ? { run: gwRoot, family_runs: [gwRoot, gwPeer1, gwPeer2], tasks: [], posts: [] }
                : gwRoot,
          };
        }
        return { ok: true, json: async () => ({}) };
      }),
    );
    useEnsembleStore.setState({ viewMode: "topology", selectedRunId: "run_swarm_wave" });

    render(<App />);
    await waitFor(() =>
      expect(screen.getByTestId("topbar-status")).toHaveTextContent("运行中 (2)"),
    );
    const actionsGroup = screen.getByTestId("topbar-run-actions");
    expect(actionsGroup.className).toContain("shrink-0");
    // While workers are actively running, 收口团队 is hidden to prevent accidental mid-wave kill!
    expect(actionsGroup).not.toHaveTextContent("收口团队");
    expect(actionsGroup).toHaveTextContent("取消");
    // Actions must be a direct header child (not nested inside the shrinking flex-1 breadcrumb).
    expect(actionsGroup.parentElement?.tagName).toBe("HEADER");
  });

  it("CenterWorkspace projects human blackboard follow-ups & live active-wave progress at bottom, and RightInspector isolates current-session blackboard", async () => {
    const base = makeOverviewFixture();
    const gwRoot = {
      id: "run_wave_root",
      project_id: "proj_1",
      depth: 0,
      mode: "swarm" as const,
      label: "无组长蜂群（网关自动编队）",
      goal: "怎么理解儿童康复",
      status: "idle" as const,
      priority: 70,
      cost_usd: 1.32,
      input_tokens: 10000,
      output_tokens: 2000,
      duration_ms: 45000,
      turns: [
        {
          seq: 1,
          prompt: "怎么理解儿童康复",
          output: "昨天完成的旧终稿总结",
          created_by: "human",
          created_at: "2026-12-27T16:00:00Z",
          finished_at: "2026-12-27T16:33:00Z",
        },
      ],
      created_at: "2026-12-27T16:00:00Z",
      updated_at: "2026-12-28T14:16:36Z",
    };
    const peer1 = {
      id: "run_wave_p1",
      project_id: "proj_1",
      parent_run_id: "run_wave_root",
      depth: 1,
      mode: "swarm" as const,
      label: "peer-1",
      goal: "HTML 整合",
      status: "running" as const,
      priority: 70,
      cost_usd: 5.0,
      input_tokens: 50000,
      output_tokens: 8000,
      duration_ms: 12000,
      created_at: "2026-12-27T16:01:00Z",
      updated_at: "2026-12-28T14:16:37Z",
    };
    const otherPost = {
      seq: 202,
      project_id: "proj_1",
      root_run_id: "run_other_session",
      channel: "team:run_other_session",
      from_run: "run_other_session",
      kind: "decision" as const,
      body: "这是另一个不相关会话的帖子",
      created_at: "2026-12-28T10:00:00Z",
    };
    const followupPost = {
      seq: 203,
      project_id: "proj_1",
      root_run_id: "run_wave_root",
      channel: "team:run_wave_root",
      from_run: "human",
      to_run: "*",
      kind: "message" as const,
      tag: "followup",
      body: "整理成一个精美的 HTML 页面，严禁使用 AI 生图",
      created_at: "2026-12-28T14:16:36Z",
    };
    const workerPost = {
      seq: 204,
      project_id: "proj_1",
      root_run_id: "run_wave_root",
      channel: "team:run_wave_root",
      from_run: "run_wave_p1",
      to_run: "*",
      kind: "broadcast" as const,
      body: "peer-1 已落盘 268KB index.html",
      created_at: "2026-12-28T14:20:00Z",
    };
    const waveTask = {
      id: "task_wave_html",
      root_run_id: "run_wave_root",
      project_id: "proj_1",
      title: "产出精美 HTML 页面",
      status: "in_progress" as const,
      priority: 90,
      owner_run_id: "run_wave_p1",
      created_by: "human",
      updated_at: "2026-12-28T14:17:00Z",
    };
    const ov = {
      ...base,
      runs: [gwRoot, peer1],
      posts: [workerPost, followupPost, otherPost],
      tasks: [waveTask],
    };
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url === "/api/overview") return { ok: true, json: async () => ov };
        if (url.startsWith("/api/runs/run_wave_root")) {
          return {
            ok: true,
            json: async () =>
              url.includes("family=1")
                ? { run: gwRoot, family_runs: [gwRoot, peer1], tasks: [waveTask], posts: [followupPost, workerPost] }
                : gwRoot,
          };
        }
        if (url.includes("/state")) return { ok: true, json: async () => ({ path: "", content: "" }) };
        return { ok: true, json: async () => ({}) };
      }),
    );
    useEnsembleStore.setState({
      viewMode: "workspace",
      selectedRunId: "run_wave_root",
      rightTab: "board",
      inspectorOpen: true,
    });

    render(<App />);
    // Human follow-up post appears directly in main timeline bottom
    expect(await screen.findByTestId("timeline-followup-203")).toHaveTextContent(
      "整理成一个精美的 HTML 页面，严禁使用 AI 生图",
    );
    // Live active-wave card appears at bottom while root is idle and peer-1 is running
    const waveCard = screen.getByTestId("active-wave-card");
    expect(waveCard).toHaveTextContent("本波次实时进展（1/1 名工蜂运行中）");
    expect(waveCard).toHaveTextContent("产出精美 HTML 页面");
    expect(waveCard).toHaveTextContent("peer-1 已落盘 268KB index.html");

    // RightInspector Blackboard defaults to 当前会话 and hides otherPost!
    expect(screen.getByTestId("board-scope-switcher")).toBeInTheDocument();
    expect(screen.queryByText("这是另一个不相关会话的帖子")).not.toBeInTheDocument();
  });

  it("CenterWorkspace keeps settled #followup blackboard posts interleaved chronologically before later synthesis turns and infers legacy claude label", async () => {
    const base = makeOverviewFixture();
    const settledRoot = {
      id: "run_chron_root",
      project_id: "proj_1",
      depth: 0,
      mode: "swarm" as const,
      label: "无组长蜂群（网关自动编队）",
      goal: "儿童康复",
      agent_cli: "",
      model: "group/deepseek1214",
      status: "done" as const,
      priority: 70,
      cost_usd: 2.0,
      input_tokens: 10000,
      output_tokens: 2000,
      duration_ms: 45000,
      turns: [
        {
          seq: 1,
          prompt: "儿童康复",
          output: "T1 结论",
          created_by: "human",
          created_at: "2026-12-27T16:00:00Z",
          finished_at: "2026-12-27T16:33:00Z",
        },
        {
          seq: 2,
          prompt: "### Swarm Quiescence",
          output: "T2 网页收口汇总",
          created_by: "team-quiesced",
          created_at: "2026-12-28T15:24:58Z",
          finished_at: "2026-12-28T15:24:59Z",
        },
      ],
      created_at: "2026-12-27T16:00:00Z",
      updated_at: "2026-12-28T15:24:59Z",
    };
    const followupPost = {
      seq: 203,
      project_id: "proj_1",
      root_run_id: "run_chron_root",
      channel: "team:run_chron_root",
      from_run: "human",
      to_run: "*",
      kind: "message" as const,
      tag: "followup",
      body: "整理成精美 HTML 页面",
      created_at: "2026-12-28T14:16:36Z",
    };
    const ov = {
      ...base,
      runs: [settledRoot],
      posts: [followupPost],
      tasks: [],
    };
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url === "/api/overview") return { ok: true, json: async () => ov };
        if (url.startsWith("/api/runs/run_chron_root")) {
          return {
            ok: true,
            json: async () =>
              url.includes("family=1")
                ? { run: settledRoot, family_runs: [settledRoot], tasks: [], posts: [followupPost] }
                : settledRoot,
          };
        }
        if (url.includes("/state")) return { ok: true, json: async () => ({ path: "", content: "" }) };
        return { ok: true, json: async () => ({}) };
      }),
    );
    useEnsembleStore.setState({
      viewMode: "workspace",
      selectedRunId: "run_chron_root",
    });

    render(<App />);
    // #203 MUST remain visible even after T2 settled later at 15:24:59Z!
    const fpEl = await screen.findByTestId("timeline-followup-203");
    expect(fpEl).toHaveTextContent("整理成精美 HTML 页面");
    const t2Meta = screen.getByTestId("turn-meta-2");
    // Chronological order: #203 appears BEFORE T2 in the DOM!
    expect(
      fpEl.compareDocumentPosition(t2Meta) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    // Legacy depth-0 deepseek run displays claude / group/deepseek1214 (not agy)
    expect(t2Meta).toHaveTextContent("claude / group/deepseek1214");
  });

  it("TopologyInspectorDrawer renders full running turn prompt without nested max-h clipping, supports expand toggle, and shows turn error", () => {
    const longPrompt = `${"详细唤醒输入段落 ".repeat(85)}TAIL_SENTINEL_12345`;
    const run = {
      id: "run_peer5",
      project_id: "proj_1",
      depth: 1,
      mode: "swarm" as const,
      label: "peer-5",
      goal: "child rehab",
      status: "running" as const,
      priority: 50,
      sandbox_mode: "worktree" as const,
      cost_usd: 1,
      input_tokens: 100,
      output_tokens: 10,
      duration_ms: 1000,
      created_by: "human",
      created_at: "2026-12-28T16:00:00Z",
      updated_at: "2026-12-28T16:01:00Z",
      turns: [
        {
          seq: 1,
          prompt: longPrompt,
          created_by: "followup-wave",
          created_at: "2026-12-28T16:00:00Z",
        },
      ],
    };
    const runningNode = {
      id: "run_peer5:t1",
      kind: "turn" as const,
      clusterId: "run_root",
      projectName: "ai-home",
      x: 0,
      y: 0,
      width: 200,
      height: 80,
      depth: 1,
      run,
      turn: run.turns[0],
      claimedTasks: [],
      clusterTasks: [],
      clusterPosts: [],
      approvals: [],
      rollup: {
        projectName: "ai-home",
        totalAgents: 1,
        runningAgents: 1,
        idleAgents: 0,
        pendingAgents: 0,
        doneAgents: 0,
        failedAgents: 0,
        totalTurns: 1,
        totalTokens: 110,
        totalCostUsd: 1,
        postsCount: 0,
        peerMailCount: 0,
        noWakeCount: 0,
        hasDecision: false,
        approvalsCount: 0,
        deniedApprovalsCount: 0,
        tasksTotal: 0,
        tasksDone: 0,
        effectiveStatus: "running" as const,
      },
    };

    const { rerender } = render(
      <TopologyInspectorDrawer
        inspectedNode={runningNode}
        inspectedEdge={null}
        posts={[]}
        runLabelMap={new Map([["run_peer5", "peer-5"]])}
        quickMessage=""
        sendingQuick={false}
        onChangeQuickMessage={() => {}}
        onQuickSend={(e) => e.preventDefault()}
        onOpenInWorkspace={() => {}}
        onClose={() => {}}
        onRefresh={() => {}}
      />,
    );

    const drawer = screen.getByTestId("topology-inspector-drawer");
    expect(drawer).toHaveAttribute("data-drawer-expanded", "false");
    const promptBox = screen.getByTestId("topology-turn-prompt");
    // No output yet -> full prompt rendered without truncation or max-h-40 clipping
    expect(promptBox).toHaveTextContent("TAIL_SENTINEL_12345");
    expect(promptBox.className).not.toContain("max-h-40");
    expect(screen.getByTestId("topology-turn-running")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("topology-drawer-expand"));
    expect(drawer).toHaveAttribute("data-drawer-expanded", "true");

    // Failed turn with output shows error block and allows toggling long prompt
    const failedTurn = {
      seq: 1,
      prompt: longPrompt,
      output: "已完成部分核验",
      error: "upstream timeout",
      created_by: "followup-wave",
      created_at: "2026-12-28T16:00:00Z",
    };
    rerender(
      <TopologyInspectorDrawer
        inspectedNode={{ ...runningNode, turn: failedTurn, run: { ...run, status: "failed", turns: [failedTurn] } }}
        inspectedEdge={null}
        posts={[]}
        runLabelMap={new Map([["run_peer5", "peer-5"]])}
        quickMessage=""
        sendingQuick={false}
        onChangeQuickMessage={() => {}}
        onQuickSend={(e) => e.preventDefault()}
        onOpenInWorkspace={() => {}}
        onClose={() => {}}
        onRefresh={() => {}}
      />,
    );
    expect(screen.getByTestId("topology-turn-error")).toHaveTextContent("upstream timeout");
    expect(screen.getByTestId("topology-turn-output")).toHaveTextContent("已完成部分核验");
    expect(screen.getByTestId("topology-turn-prompt")).not.toHaveTextContent("TAIL_SENTINEL_12345");
    fireEvent.click(screen.getByTestId("topology-turn-prompt-toggle"));
    expect(screen.getByTestId("topology-turn-prompt")).toHaveTextContent("TAIL_SENTINEL_12345");
  });

  it("shows structured run metadata, live stream logs, and swimlane agent·model labels when inspecting peer and turn nodes", async () => {
    const nowIso = new Date().toISOString();
    const tenSecAgo = new Date(Date.now() - 10_000).toISOString();
    const base = makeOverviewFixture();
    const swarmRoot = {
      id: "run_swarm_meta_root",
      project_id: "proj_1",
      depth: 0,
      mode: "swarm" as const,
      label: "蜂群详情验证",
      goal: "Verify topology run meta and live log",
      status: "running" as const,
      priority: 80,
      agent_cli: "agy",
      model: "gemini-4-neon-high",
      sandbox_mode: "readonly" as const,
      cost_usd: 0.12,
      input_tokens: 4000,
      output_tokens: 800,
      duration_ms: 12000,
      created_by: "human",
      created_at: tenSecAgo,
      updated_at: nowIso,
      turns: [
        {
          seq: 1,
          prompt: "Dispatch swarm workers",
          created_by: "human",
          output: "Dispatched worker 1",
          duration_ms: 12000,
          cost_usd: 0.12,
          created_at: tenSecAgo,
          finished_at: nowIso,
        },
      ],
    };
    const swarmPeer = {
      id: "run_swarm_meta_peer",
      project_id: "proj_1",
      parent_run_id: "run_swarm_meta_root",
      depth: 1,
      mode: "swarm" as const,
      label: "swarm-w1",
      goal: "Inspect and patch topology drawer",
      status: "running" as const,
      priority: 70,
      agent_cli: "agy",
      model: "gemini-4-neon-high",
      sandbox_mode: "worktree" as const,
      branch_name: "ensemble/swarm-meta-w1",
      worktree_path: "/tmp/wt/swarm-meta-w1",
      cost_usd: 0.42,
      input_tokens: 12000,
      output_tokens: 3400,
      duration_ms: 45000,
      created_by: "swarm-gateway",
      created_at: tenSecAgo,
      updated_at: nowIso,
      turns: [
        {
          seq: 1,
          prompt: "Inspect and patch topology drawer",
          created_by: "swarm-gateway",
          created_at: tenSecAgo,
        },
      ],
    };
    const fixture = {
      ...base,
      runs: [swarmRoot, swarmPeer, ...base.runs],
      live_headlines: {
        run_swarm_meta_peer: "ReadFile — TopologyInspectorDrawer.tsx",
      },
    };

    const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/api/overview")) {
        return { ok: true, json: async () => fixture } as Response;
      }
      if (url.includes("/api/runs/run_swarm_meta_peer/live")) {
        return {
          ok: true,
          json: async () => ({
            id: "run_swarm_meta_peer",
            status: "running",
            log: "=== Turn 1 ===\n[tool: ReadFile — TopologyInspectorDrawer.tsx]\nstreaming delta line 42",
            updated_at: nowIso,
          }),
        } as Response;
      }
      if (url.includes("/api/runs/run_swarm_meta_root/live")) {
        return {
          ok: true,
          json: async () => ({
            id: "run_swarm_meta_root",
            status: "running",
            log: "[tool: Monitor — waiting workers]",
            updated_at: nowIso,
          }),
        } as Response;
      }
      return { ok: true, json: async () => ({}) } as Response;
    });

    try {
      render(<App />);
      await waitFor(() =>
        expect(useEnsembleStore.getState().overview.runs).toHaveLength(fixture.runs.length),
      );

      const sidebar = document.querySelector("aside")!;
      const rootBtn = [...sidebar.querySelectorAll("button")].find((b) =>
        b.textContent?.includes("蜂群详情验证"),
      )!;
      fireEvent.click(rootBtn);
      await waitFor(() =>
        expect(useEnsembleStore.getState().selectedRunId).toBe("run_swarm_meta_root"),
      );

      fireEvent.click(screen.getByRole("button", { name: "拓扑图" }));
      const canvas = await screen.findByTestId("topology-canvas");

      // 1. Spatial DAG peer node shows agent · model and opens full metadata + live log drawer
      const peerCard = canvas.querySelector(
        '[data-topo-node="run_swarm_meta_peer"]',
      ) as HTMLElement;
      expect(peerCard).toBeTruthy();
      expect(peerCard).toHaveTextContent("agy · gemini-4-neon-high");

      fireEvent.click(peerCard);
      const drawer = await screen.findByTestId("topology-inspector-drawer");
      const meta = within(drawer).getByTestId("topology-run-meta");
      expect(meta).toHaveTextContent("agy");
      expect(meta).toHaveTextContent("gemini-4-neon-high");
      expect(within(meta).getByTestId("topology-inspector-sandbox")).toHaveTextContent(
        "sandbox: worktree",
      );
      expect(meta).toHaveTextContent("无组长蜂群 · 工蜂 d1");
      expect(meta).toHaveTextContent("ensemble/swarm-meta-w1");
      expect(meta).toHaveTextContent("/tmp/wt/swarm-meta-w1");
      expect(meta).toHaveTextContent("15.4k tok");
      expect(meta).toHaveTextContent("$0.42");
      expect(meta).toHaveTextContent("45s");

      const peerLiveLog = await within(drawer).findByTestId("topology-live-log");
      await waitFor(() =>
        expect(peerLiveLog).toHaveTextContent("streaming delta line 42"),
      );
      expect(drawer).toHaveTextContent("ReadFile — TopologyInspectorDrawer.tsx");

      // Collapse and re-expand live log section
      fireEvent.click(within(drawer).getByTestId("topology-live-log-toggle"));
      expect(within(drawer).queryByTestId("topology-live-log")).not.toBeInTheDocument();
      fireEvent.click(within(drawer).getByTestId("topology-live-log-toggle"));
      expect(within(drawer).getByTestId("topology-live-log")).toBeInTheDocument();

      // 2. Swimlane head shows agent · model and clicking running turn block renders full metadata + live log
      fireEvent.click(screen.getByRole("button", { name: /时序泳道/ }));
      expect(
        within(canvas).getByTestId("swimlane-agent-model-run_swarm_meta_peer"),
      ).toHaveTextContent("agy · gemini-4-neon-high");

      const turnNode = canvas.querySelector(
        '[data-topo-node="turn:run_swarm_meta_peer:1"]',
      ) as HTMLElement;
      expect(turnNode).toBeTruthy();
      fireEvent.click(turnNode);

      const turnDrawer = await screen.findByTestId("topology-inspector-drawer");
      const turnMeta = within(turnDrawer).getByTestId("topology-run-meta");
      expect(turnMeta).toHaveTextContent("agy");
      expect(turnMeta).toHaveTextContent("gemini-4-neon-high");
      expect(turnMeta).toHaveTextContent("第 1/1 轮");
      expect(within(turnMeta).getByTestId("topology-turn-meta")).toHaveTextContent(
        "Turn #1",
      );
      expect(within(turnDrawer).getByTestId("topology-turn-running")).toBeInTheDocument();
      const turnLiveLog = await within(turnDrawer).findByTestId("topology-live-log");
      await waitFor(() =>
        expect(turnLiveLog).toHaveTextContent("streaming delta line 42"),
      );
    } finally {
      fetchMock.mockRestore();
    }
  });

  it("wraps long hashes inside GFM table cells without overflowing the card", () => {
    const hash = "a".repeat(64);
    const { container } = render(
      <MarkdownView
        content={`| file | sha256 |\n| --- | --- |\n| lock.bin | \`${hash}\` |`}
      />,
    );
    const table = container.querySelector("table");
    expect(table).not.toBeNull();
    const scroller = table!.parentElement as HTMLElement;
    expect(scroller).toHaveClass("overflow-x-auto");
    const cellCode = container.querySelector("td code");
    expect(cellCode).not.toBeNull();
    expect(cellCode).toHaveClass("break-all");
    expect(cellCode).toHaveTextContent(hash);
  });

  it("isolates composer drafts per session, survives Cmd+I and workspace/topology toggles, and clears only submitted draft", async () => {
    render(<App />);
    await screen.findByText("Team 自治决策结论");

    // Draft for session A (run_root1)
    let area = screen.getByPlaceholderText(/继续追问或追加任务/) as HTMLTextAreaElement;
    fireEvent.change(area, { target: { value: "Draft for session A" } });
    expect(area.value).toBe("Draft for session A");

    // Switch to session B (run_pend1): no bleed from session A
    const sidebar = document.querySelector("aside")!;
    const sessionBBtn = [...sidebar.querySelectorAll("button")].find((b) =>
      b.textContent?.includes("queued-audit"),
    )!;
    fireEvent.click(sessionBBtn);
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_pend1");
    area = screen.getByPlaceholderText(/继续追问或追加任务/) as HTMLTextAreaElement;
    expect(area.value).toBe("");
    fireEvent.change(area, { target: { value: "Draft for session B" } });

    // Switch back to session A: restores A's draft
    const sessionABtn = [...sidebar.querySelectorAll("button")].find((b) =>
      b.textContent?.includes("sqlite-pool-debate"),
    )!;
    fireEvent.click(sessionABtn);
    area = screen.getByPlaceholderText(/继续追问或追加任务/) as HTMLTextAreaElement;
    expect(area.value).toBe("Draft for session A");

    // Toggle inspector (Cmd+I remounts PanelGroup) -> draft survives
    fireEvent.keyDown(window, { key: "i", metaKey: true });
    area = screen.getByPlaceholderText(/继续追问或追加任务/) as HTMLTextAreaElement;
    expect(area.value).toBe("Draft for session A");
    fireEvent.keyDown(window, { key: "i", metaKey: true });

    // Toggle Workspace -> Topology -> Workspace -> draft survives
    fireEvent.click(screen.getByRole("button", { name: "拓扑图" }));
    await screen.findByTestId("topology-canvas");
    fireEvent.click(screen.getByRole("button", { name: "工作台" }));
    area = (await screen.findByPlaceholderText(
      /继续追问或追加任务/,
    )) as HTMLTextAreaElement;
    expect(area.value).toBe("Draft for session A");

    // Submit session A -> clears A's draft while preserving B's draft
    fireEvent.keyDown(area, { key: "Enter" });
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/runs/run_root1/steer",
        expect.objectContaining({ method: "POST" }),
      );
    });
    expect(area.value).toBe("");
    expect(useEnsembleStore.getState().composerDrafts["lead:run_pend1"]).toBe(
      "Draft for session B",
    );
  });

  it("strips generic swarm labels and Leaderless Peer Swarm Mission boilerplate across sidebar, topology, kanban, and composer banner", async () => {
    const now = new Date().toISOString();
    const base = makeOverviewFixture();
    const swarmRoot = {
      id: "run_clean_root",
      project_id: "proj_1",
      depth: 0,
      mode: "swarm" as const,
      label: "无组长蜂群 (3工蜂)",
      goal: "修复数据库连接泄漏",
      status: "running" as const,
      priority: 80,
      cost_usd: 0.1,
      input_tokens: 1000,
      output_tokens: 200,
      duration_ms: 5000,
      created_by: "human",
      created_at: now,
      updated_at: now,
    };
    const swarmPeer = {
      id: "run_clean_peer1",
      project_id: "proj_1",
      parent_run_id: "run_clean_root",
      depth: 1,
      mode: "swarm" as const,
      label: "peer-1",
      goal: "Leaderless Peer Swarm Mission (3 equal peers, NO Lead):\n核查 SQLite 连接池释放路径\n\nCheck `ensemble task list`, atomically claim an open task (or create & claim a lock task so peers don't collide), verify thoroughly, and mark done.",
      status: "running" as const,
      priority: 70,
      cost_usd: 0.05,
      input_tokens: 800,
      output_tokens: 150,
      duration_ms: 3000,
      created_by: "swarm-gateway",
      created_at: now,
      updated_at: now,
    };
    const unlabeledRun = {
      id: "run_unlabeled_99",
      project_id: "proj_2",
      depth: 0,
      mode: "team" as const,
      label: "",
      goal: "巡检构建脚本",
      status: "pending" as const,
      priority: 40,
      cost_usd: 0,
      input_tokens: 0,
      output_tokens: 0,
      duration_ms: 0,
      created_by: "human",
      created_at: now,
      updated_at: now,
    };
    const ov = {
      ...base,
      runs: [swarmRoot, swarmPeer, unlabeledRun],
    };
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/overview") return { ok: true, json: async () => ov };
      return { ok: true, json: async () => ({}) };
    });

    render(<App />);
    await screen.findByTestId("swarm-badge");

    // 1. Sidebar shows cleaned real goal instead of placeholder & boilerplate (subagent list expands on explicit toggle)
    const sidebar = document.querySelector("aside")!;
    expect(sidebar).toHaveTextContent("修复数据库连接泄漏");
    expect(sidebar).not.toHaveTextContent("无组长蜂群 (3工蜂)");
    fireEvent.click(screen.getByTestId("toggle-team-run_clean_root"));
    await waitFor(() => {
      expect(sidebar).toHaveTextContent("peer-1 · 核查 SQLite 连接池释放路径");
    });
    expect(sidebar).not.toHaveTextContent("Leaderless Peer Swarm Mission");

    // 2. Composer banner stays compact without repeating generic placeholder or long title
    expect(screen.getByTestId("composer-lead-banner")).toHaveTextContent(/^蜂群$/);
    expect(screen.getByTestId("composer-lead-banner")).not.toHaveTextContent(
      "无组长蜂群 (3工蜂)",
    );
    expect(screen.getByTestId("composer-lead-banner")).not.toHaveTextContent(
      "修复数据库连接泄漏",
    );

    // 3. Topology node cards strip boilerplate and placeholder labels
    fireEvent.click(screen.getByRole("button", { name: "拓扑图" }));
    const canvas = await screen.findByTestId("topology-canvas");
    const rootCard = canvas.querySelector(
      '[data-topo-node="run_clean_root"]',
    ) as HTMLElement;
    const peerCard = canvas.querySelector(
      '[data-topo-node="run_clean_peer1"]',
    ) as HTMLElement;
    expect(rootCard).toHaveTextContent("修复数据库连接泄漏");
    expect(rootCard).not.toHaveTextContent("无组长蜂群 (3工蜂)");
    expect(peerCard).toHaveTextContent("peer-1 · 核查 SQLite 连接池释放路径");
    expect(peerCard).not.toHaveTextContent("Leaderless Peer Swarm Mission");

    // 4. Kanban card never renders bare run_xxx for unlabeled run and avoids duplicate title/body
    fireEvent.click(screen.getByRole("button", { name: "看板" }));
    await screen.findByText("排队中 (可拖拽调序)");
    const kanbanRoot = screen.getByText("排队中 (可拖拽调序)").closest("section")!;
    expect(kanbanRoot).toHaveTextContent("巡检构建脚本");
    expect(kanbanRoot).not.toHaveTextContent("run_unlabeled_99");
  });

  it("persists boardScope and topologyPrefs across unmount/remount and auto-expands archived drawer when an archived run is selected", async () => {
    const now = new Date().toISOString();
    const base = makeOverviewFixture();
    const archivedRoot = {
      id: "run_arch_auto",
      project_id: "proj_1",
      depth: 0,
      mode: "team" as const,
      label: "archived-auto-open",
      goal: "Historical archive entry",
      status: "done" as const,
      priority: 50,
      cost_usd: 0.2,
      input_tokens: 1000,
      output_tokens: 200,
      duration_ms: 4000,
      created_by: "human",
      created_at: now,
      updated_at: now,
      archived_at: now,
    };
    const ov = {
      ...base,
      archived_runs: [archivedRoot],
      stats: { ...base.stats, archived_runs: 1 },
    };
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/overview") return { ok: true, json: async () => ov };
      if (url.includes("/api/runs/run_arch_auto")) {
        return {
          ok: true,
          json: async () => ({
            run: archivedRoot,
            family_runs: [archivedRoot],
            tasks: [],
            posts: [],
          }),
        };
      }
      return { ok: true, json: async () => ({}) };
    });

    // Pre-select the archived run with archivedOpen=false -> LeftSidebar auto-expands it
    useEnsembleStore.setState({
      selectedRunId: "run_arch_auto",
      archivedOpen: false,
      rightTab: "board",
    });

    render(<App />);
    expect(
      await screen.findByTestId("archived-run-run_arch_auto"),
    ).toBeInTheDocument();
    expect(useEnsembleStore.getState().archivedOpen).toBe(true);

    // Switch boardScope to "全部", toggle inspector off/on -> choice stays persisted
    const switcher = screen.getByTestId("board-scope-switcher");
    fireEvent.click(within(switcher).getByRole("button", { name: "全部" }));
    expect(useEnsembleStore.getState().boardScope).toBe("all");
    fireEvent.keyDown(window, { key: "i", metaKey: true });
    fireEvent.keyDown(window, { key: "i", metaKey: true });
    expect(useEnsembleStore.getState().boardScope).toBe("all");

    // Switch topology to swimlane -> jump to workspace and back -> stays in swimlane
    fireEvent.click(screen.getByRole("button", { name: "拓扑图" }));
    const canvas = await screen.findByTestId("topology-canvas");
    fireEvent.click(screen.getByRole("button", { name: /时序泳道/ }));
    expect(canvas.getAttribute("data-visual-mode")).toBe("swimlane");
    fireEvent.click(screen.getByRole("button", { name: "工作台" }));
    fireEvent.click(screen.getByRole("button", { name: "拓扑图" }));
    expect(
      (await screen.findByTestId("topology-canvas")).getAttribute(
        "data-visual-mode",
      ),
    ).toBe("swimlane");
  });

  it("anchors jump-to-bottom button inside workspace-scroll-viewport above ComposerBar and scrolls smoothly to bottom on click", async () => {
    render(<App />);
    await screen.findByText("Team 自治决策结论");

    const viewport = screen.getByTestId("workspace-scroll-viewport");
    const composer = screen.getByTestId("composer-card");
    const scroller = viewport.firstElementChild as HTMLElement;
    expect(scroller).toBeTruthy();

    Object.defineProperty(scroller, "scrollHeight", {
      value: 1600,
      configurable: true,
    });
    Object.defineProperty(scroller, "clientHeight", {
      value: 500,
      configurable: true,
    });
    Object.defineProperty(scroller, "scrollTop", {
      value: 100,
      writable: true,
      configurable: true,
    });
    const scrollToSpy = vi.fn();
    scroller.scrollTo = scrollToSpy;

    expect(screen.queryByTestId("jump-to-bottom-btn")).not.toBeInTheDocument();

    fireEvent.scroll(scroller);
    const jumpBtn = await screen.findByTestId("jump-to-bottom-btn");
    const wrapper = jumpBtn.parentElement as HTMLElement;

    expect(viewport.contains(jumpBtn)).toBe(true);
    expect(composer.contains(jumpBtn)).toBe(false);
    expect(
      viewport.compareDocumentPosition(composer) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(wrapper).toHaveClass("bottom-3", "justify-center");
    expect(wrapper.className).not.toContain("bottom-[118px]");
    expect(jumpBtn.className).not.toContain("bottom-[118px]");

    fireEvent.click(jumpBtn);
    expect(scrollToSpy).toHaveBeenCalledWith({ top: 1600, behavior: "smooth" });
    await waitFor(() =>
      expect(screen.queryByTestId("jump-to-bottom-btn")).not.toBeInTheDocument(),
    );
  });

  it("keeps cross-repo child runs nested under their root workspace with cross-repo badges and zero ghost roots in target workspace", async () => {
    const now = new Date().toISOString();
    const aiHomeProj = {
      id: "proj_ai_home",
      name: "ai-home",
      path: "/tmp/ai-home",
      default_agent: "agy",
      default_model: "gemini-4-neon-high",
      sandbox_mode: "worktree" as const,
      max_parallel: 4,
      max_depth: 3,
      max_budget_usd: 10,
      budget_used_usd: 0,
    };
    const cfPageProj = {
      id: "proj_cf_page",
      name: "cloudflare-page",
      path: "/tmp/cloudflare-page",
      default_agent: "agy",
      default_model: "gemini-4-neon-high",
      sandbox_mode: "worktree" as const,
      max_parallel: 4,
      max_depth: 3,
      max_budget_usd: 10,
      budget_used_usd: 0,
    };
    const crossOverview = {
      ...makeOverviewFixture(),
      projects: [cfPageProj, aiHomeProj],
      runs: [
        {
          id: "run_ai_root",
          project_id: "proj_ai_home",
          depth: 0,
          mode: "team" as const,
          label: "lead-ai-home",
          goal: "跨仓协作审校与页面更新",
          status: "idle" as const,
          priority: 50,
          cost_usd: 0.1,
          input_tokens: 100,
          output_tokens: 100,
          duration_ms: 1000,
          created_by: "human",
          created_at: now,
          updated_at: now,
        },
        {
          id: "run_cf_child_1",
          project_id: "proj_cf_page",
          parent_run_id: "run_ai_root",
          depth: 1,
          mode: "solo" as const,
          label: "no-black-editor",
          goal: "审校文章",
          status: "running" as const,
          priority: 50,
          cost_usd: 0.05,
          input_tokens: 50,
          output_tokens: 50,
          duration_ms: 500,
          created_by: "run_ai_root",
          created_at: now,
          updated_at: now,
        },
        {
          id: "run_cf_child_2",
          project_id: "proj_cf_page",
          parent_run_id: "run_ai_root",
          depth: 1,
          mode: "solo" as const,
          label: "page-updater",
          goal: "更新站点",
          status: "done" as const,
          priority: 50,
          cost_usd: 0.05,
          input_tokens: 50,
          output_tokens: 50,
          duration_ms: 500,
          created_by: "run_ai_root",
          created_at: now,
          updated_at: now,
        },
      ],
      posts: [],
      tasks: [],
      approvals: [],
    };
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        if (String(input) === "/api/overview") {
          return { ok: true, json: async () => crossOverview };
        }
        return { ok: true, json: async () => ({}) };
      }),
    );

    render(<App />);
    const toggleBtn = await screen.findByTestId("toggle-team-run_ai_root");
    expect(toggleBtn.textContent).toContain("2");
    const sidebar = toggleBtn.closest("aside") as HTMLElement;
    expect(sidebar).toBeTruthy();

    // Default collapsed: neither cross-repo child should appear as a ghost top-level run in sidebar
    expect(within(sidebar).queryByText("no-black-editor")).not.toBeInTheDocument();
    expect(within(sidebar).queryByText("page-updater")).not.toBeInTheDocument();

    // Manually expand ai-home root team -> both cross-repo children render inside sidebar with cross-repo badges
    fireEvent.click(toggleBtn);
    const editorBtn = await within(sidebar).findByRole("button", {
      name: /no-black-editor/,
    });
    expect(
      within(sidebar).getByTestId("cross-repo-badge-run_cf_child_1"),
    ).toHaveTextContent("cloudflare-page");
    expect(
      within(sidebar).getByTestId("cross-repo-badge-run_cf_child_2"),
    ).toHaveTextContent("cloudflare-page");

    // Searching target repo name keeps the initiating root family visible under ai-home
    const searchInput = within(sidebar).getByPlaceholderText("搜索任务或工作区...");
    fireEvent.change(searchInput, { target: { value: "cloudflare-page" } });
    expect(within(sidebar).getByTestId("toggle-team-run_ai_root")).toBeInTheDocument();
    fireEvent.change(searchInput, { target: { value: "" } });

    // Selecting the cross-repo child keeps selectedProjId anchored on the root workspace (ai-home)
    fireEvent.click(editorBtn);
    expect(useEnsembleStore.getState().selectedRunId).toBe("run_cf_child_1");
    expect(useEnsembleStore.getState().selectedProjId).toBe("proj_ai_home");

    // Switching to Topology with projectOnly keeps the cross-repo family visible instead of hiding it
    useEnsembleStore.getState().setTopologyPrefs({ projectOnly: true });
    fireEvent.click(screen.getByRole("button", { name: "拓扑图" }));
    const canvas = await screen.findByTestId("topology-canvas");
    expect(
      canvas.querySelector('[data-topo-node="run_ai_root"]'),
    ).toBeTruthy();
    expect(
      canvas.querySelector('[data-topo-node="run_cf_child_1"]'),
    ).toBeTruthy();
  });

  it("renders a single scoped topbar-status slot for session, workspace directory (with cross-repo root attribution), and global views without duplicate capsules", async () => {
    const now = new Date().toISOString();
    const base = makeOverviewFixture();
    const aiHome = {
      id: "proj_ai",
      name: "ai-home",
      path: "/tmp/ai-home",
      default_agent: "agy",
      default_model: "gemini-4-neon-high",
      sandbox_mode: "worktree" as const,
      max_parallel: 4,
      max_depth: 3,
      max_budget_usd: 10,
      budget_used_usd: 0,
    };
    const cfPage = {
      id: "proj_cf",
      name: "cloudflare-page",
      path: "/tmp/cloudflare-page",
      default_agent: "agy",
      default_model: "gemini-4-neon-high",
      sandbox_mode: "worktree" as const,
      max_parallel: 4,
      max_depth: 3,
      max_budget_usd: 10,
      budget_used_usd: 0,
    };
    const otherProj = {
      id: "proj_other",
      name: "other-repo",
      path: "/tmp/other-repo",
      default_agent: "agy",
      default_model: "gemini-4-neon-high",
      sandbox_mode: "worktree" as const,
      max_parallel: 4,
      max_depth: 3,
      max_budget_usd: 10,
      budget_used_usd: 0,
    };
    const ov = {
      ...base,
      stats: { ...base.stats, running_runs: 3, pending_runs: 1 },
      projects: [aiHome, cfPage, otherProj],
      runs: [
        {
          id: "run_ai_root",
          project_id: aiHome.id,
          depth: 0,
          mode: "team" as const,
          label: "lead-ai",
          goal: "主控会话",
          status: "idle" as const,
          priority: 50,
          cost_usd: 0,
          input_tokens: 0,
          output_tokens: 0,
          duration_ms: 0,
          created_by: "human",
          created_at: now,
          updated_at: now,
        },
        {
          id: "run_ai_local",
          project_id: aiHome.id,
          parent_run_id: "run_ai_root",
          depth: 1,
          mode: "solo" as const,
          label: "local-worker",
          goal: "本地工蜂",
          status: "running" as const,
          priority: 50,
          cost_usd: 0,
          input_tokens: 0,
          output_tokens: 0,
          duration_ms: 0,
          created_by: "run_ai_root",
          created_at: now,
          updated_at: now,
        },
        {
          id: "run_ai_cross",
          project_id: cfPage.id,
          parent_run_id: "run_ai_root",
          depth: 1,
          mode: "solo" as const,
          label: "cross-worker",
          goal: "跨仓工蜂",
          status: "running" as const,
          priority: 50,
          cost_usd: 0,
          input_tokens: 0,
          output_tokens: 0,
          duration_ms: 0,
          created_by: "run_ai_root",
          created_at: now,
          updated_at: now,
        },
        {
          id: "run_ai_queued",
          project_id: aiHome.id,
          parent_run_id: "run_ai_root",
          depth: 1,
          mode: "solo" as const,
          label: "queued-worker",
          goal: "排队工蜂",
          status: "pending" as const,
          priority: 50,
          cost_usd: 0,
          input_tokens: 0,
          output_tokens: 0,
          duration_ms: 0,
          created_by: "run_ai_root",
          created_at: now,
          updated_at: now,
        },
        {
          id: "run_other_active",
          project_id: otherProj.id,
          depth: 0,
          mode: "solo" as const,
          label: "other-worker",
          goal: "其他仓库任务",
          status: "running" as const,
          priority: 50,
          cost_usd: 0,
          input_tokens: 0,
          output_tokens: 0,
          duration_ms: 0,
          created_by: "human",
          created_at: now,
          updated_at: now,
        },
      ],
      posts: [],
      tasks: [],
      approvals: [],
    };
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        if (String(input) === "/api/overview") {
          return { ok: true, json: async () => ov };
        }
        return { ok: true, json: async () => ({}) };
      }),
    );

    useEnsembleStore.setState({ selectedRunId: "run_ai_root" });
    render(<App />);
    await waitFor(() => {
      expect(screen.getByTestId("topbar-status")).toHaveTextContent("运行中 (2)");
    });
    expect(screen.getAllByTestId("topbar-status")).toHaveLength(1);
    // Zero duplicate live-agents capsule
    expect(screen.queryByTestId("topbar-live-agents")).not.toBeInTheDocument();

    // Select ai-home workspace directory directly (clears selectedRunId): shows project name + dir-scoped running count (2: local + cross-repo child, excluding other-repo)
    const sidebar = document.querySelector("aside") as HTMLElement;
    fireEvent.click(within(sidebar).getByText("ai-home"));
    expect(screen.getByTestId("topbar-project-name")).toHaveTextContent("ai-home");
    const aiStatus = screen.getByTestId("topbar-status");
    expect(aiStatus).toHaveTextContent("运行中 (2)");
    expect(aiStatus.querySelector(".nova-radar-ring")).toBeTruthy();
    expect(aiStatus.firstElementChild?.getAttribute("title")).toContain("1 个排队中");

    // Select cloudflare-page (only has cross-repo child owned by ai-home -> 0 running, shows 空闲)
    fireEvent.click(within(sidebar).getByText("cloudflare-page"));
    expect(screen.getByTestId("topbar-project-name")).toHaveTextContent("cloudflare-page");
    expect(screen.getByTestId("topbar-status")).toHaveTextContent("空闲");

    // Global scope (neither run nor project selected): shows global stats.running_runs
    act(() => {
      useEnsembleStore.setState({ selectedRunId: null, selectedProjId: null });
    });
    expect(screen.queryByTestId("topbar-project-name")).not.toBeInTheDocument();
    expect(screen.getByTestId("topbar-status")).toHaveTextContent("运行中 (3)");
  });

  it("supports right-click context menu and inline rename for sidebar sessions with Enter save and Escape cancel", async () => {
    const base = makeOverviewFixture();
    let currentLabel = base.runs[0].label;
    const renameCalls: Array<{ url: string; label: string }> = [];

    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url === "/api/overview") {
          return {
            ok: true,
            json: async () => ({
              ...base,
              runs: base.runs.map((r, i) =>
                i === 0 ? { ...r, label: currentLabel } : r,
              ),
            }),
          };
        }
        if (url === "/api/runs/run_root1/rename" && init?.method === "POST") {
          const parsed = JSON.parse(String(init.body || "{}")) as {
            label: string;
          };
          renameCalls.push({ url, label: parsed.label });
          currentLabel = parsed.label;
          return {
            ok: true,
            json: async () => ({ ...base.runs[0], label: currentLabel }),
          };
        }
        return { ok: true, json: async () => ({}) };
      }),
    );

    render(<App />);
    const sidebar = document.querySelector("aside") as HTMLElement;
    const rootBtn = await within(sidebar).findByRole("button", {
      name: /sqlite-pool-debate/,
    });

    // 1. Right-click opens custom context menu (replaces WKWebView reload menu)
    fireEvent.contextMenu(rootBtn, { clientX: 80, clientY: 120 });
    const menu = await screen.findByTestId("sidebar-run-context-menu");
    expect(within(menu).getByTestId("context-menu-rename")).toBeInTheDocument();

    // 2. Click "重命名" -> opens inline input; pressing Escape cancels without calling API
    fireEvent.click(within(menu).getByTestId("context-menu-rename"));
    const input1 = await within(sidebar).findByTestId("rename-input-run_root1");
    fireEvent.change(input1, { target: { value: "临时取消标题" } });
    fireEvent.keyDown(input1, { key: "Escape" });
    await waitFor(() => {
      expect(
        within(sidebar).queryByTestId("rename-input-run_root1"),
      ).not.toBeInTheDocument();
    });
    expect(renameCalls).toHaveLength(0);

    // 3. Open via context menu again, type new title and press Enter -> saves via POST /api/runs/{id}/rename and refreshes display title
    const rootBtnAgain = await within(sidebar).findByRole("button", {
      name: /sqlite-pool-debate/,
    });
    fireEvent.contextMenu(rootBtnAgain, { clientX: 90, clientY: 140 });
    fireEvent.click(await screen.findByTestId("context-menu-rename"));
    const input2 = await within(sidebar).findByTestId("rename-input-run_root1");
    fireEvent.change(input2, { target: { value: "核心架构重命名" } });
    fireEvent.keyDown(input2, { key: "Enter" });

    await waitFor(() => {
      expect(renameCalls).toEqual([
        { url: "/api/runs/run_root1/rename", label: "核心架构重命名" },
      ]);
    });
    expect(
      await within(sidebar).findByRole("button", { name: /核心架构重命名/ }),
    ).toBeInTheDocument();
  });
});
