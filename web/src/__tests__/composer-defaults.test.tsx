import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ComposerBar } from "../components/ComposerBar";
import { runAgentLabel, runModelLabel } from "../lib/utils";
import { useEnsembleStore } from "../store/use-ensemble-store";
import type { Project } from "../types";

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
      sandboxMode: "",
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

    const area = screen.getByPlaceholderText(/开启新会话/);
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
      .find((opt) => opt.textContent?.includes("高阶推理主控/入口"));
    expect(neonOption).toBeTruthy();
    fireEvent.click(neonOption!);
    expect(useEnsembleStore.getState().model).toBe("gemini-4-neon-high");

    const area = screen.getByPlaceholderText(/开启新会话/);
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

  it("displays layered agent and model fallbacks by run depth", () => {
    expect(runAgentLabel({ depth: 0 })).toBe("agy");
    expect(runAgentLabel({ depth: 1 })).toBe("claude");
    expect(runAgentLabel({ depth: 0, agent_cli: "claude" })).toBe("claude");
    expect(runModelLabel({ depth: 0 })).toBe("gemini-4-neon-high");
    expect(runModelLabel({ depth: 1 })).toBe("group/deepseek1214");
    expect(runModelLabel({ depth: 0, model: "gpt-5.4" })).toBe("gpt-5.4");
  });
});
