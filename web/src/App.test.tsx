import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { App } from "./App";
import { useEnsembleStore } from "./store/use-ensemble-store";

describe("Agent Ensemble Nova UI", () => {
  beforeEach(() => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue({
        ok: true,
        json: async () => ({
          stats: {
            projects: 1,
            pending_runs: 1,
            running_runs: 0,
            waiting_runs: 0,
            done_runs: 1,
            failed_runs: 0,
            pending_approvals: 0,
            total_posts: 2,
            enabled_schedules: 0,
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
              created_at: new Date().toISOString(),
              updated_at: new Date().toISOString(),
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
              cost_usd: 0.42,
              input_tokens: 12000,
              output_tokens: 3400,
              duration_ms: 48000,
              created_by: "human",
              created_at: new Date().toISOString(),
              updated_at: new Date().toISOString(),
            },
          ],
          approvals: null,
          posts: [
            {
              seq: 1,
              project_id: "proj_1",
              root_run_id: "run_root1",
              channel: "team:run_root1",
              from_run: "run_root1",
              kind: "decision",
              tag: "decision",
              body: "Adopt _txlock=immediate with single writer lock.",
              created_at: new Date().toISOString(),
            },
          ],
          schedules: null,
        }),
      }),
    );
  });

  it("renders workspace stream, autonomous decision card, and switches to Kanban board", async () => {
    render(<App />);
    expect(await screen.findByText("Agent Ensemble")).toBeInTheDocument();
    expect(
      await screen.findByText("Team 自治决策结论"),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/Adopt _txlock=immediate with single writer lock/),
    ).toBeInTheDocument();

    const boardBtn = screen.getByRole("button", { name: "看板" });
    fireEvent.click(boardBtn);
    expect(useEnsembleStore.getState().viewMode).toBe("board");
    expect(
      await screen.findByText("排队中 (可拖拽调序)"),
    ).toBeInTheDocument();
  });
});
