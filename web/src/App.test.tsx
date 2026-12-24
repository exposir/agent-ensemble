import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { App } from "./App";
import { useEnsembleStore } from "./store/use-ensemble-store";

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
      theme: "dark",
      viewMode: "workspace",
      inspectorOpen: true,
      rightTab: "progress",
      selectedRunId: null,
      selectedProjId: null,
      composerMode: "goal",
      pinnedProjectIds: [],
      projectOrder: [],
      collapsedProjects: {},
      searchQuery: "",
      boardFilter: "",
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
    expect(screen.getByText("queued-audit")).toBeInTheDocument();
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

    const textarea = screen.getByPlaceholderText(/追加纠偏或补充要求/);
    fireEvent.change(textarea, { target: { value: "Add concurrent reader benchmark" } });
    fireEvent.click(screen.getByTitle("发送纠偏指令"));

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/runs/run_root1/steer",
        expect.objectContaining({ method: "POST" }),
      );
    });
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
});
