import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import React from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  clearPersistedSelectedRunId,
  ErrorBoundary,
} from "../ErrorBoundary";
import { applyTopologyVisibility } from "../../lib/topology-visibility";
import type { TeamFamily } from "../../lib/topology-types";
import {
  MAX_BOUNDED_RECORDS,
  upsertBoundedRecord,
} from "../../store/prefs-normalize";
import { useEnsembleStore } from "../../store/use-ensemble-store";
import type { Run } from "../../types";
import { MarkdownView, parseMarkdownBlocks } from "./MarkdownView";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function makeRun(id: string, status: Run["status"] = "done"): Run {
  const now = "2026-12-30T00:00:00.000Z";
  return {
    id,
    project_id: "proj_1",
    depth: 0,
    goal: `Goal ${id}`,
    status,
    priority: 50,
    cost_usd: 0,
    input_tokens: 0,
    output_tokens: 0,
    duration_ms: 0,
    created_by: "human",
    created_at: now,
    updated_at: now,
  };
}

describe("MarkdownView parseMarkdownBlocks & renderer", () => {
  it("parses nested 4-backtick fences without closing on inner 3-backtick fences", () => {
    const md = [
      "````markdown",
      "# Inner Title",
      "```ts",
      "const x = 1;",
      "```",
      "````",
    ].join("\n");

    const blocks = parseMarkdownBlocks(md);
    expect(blocks).toEqual([
      {
        type: "code",
        lang: "markdown",
        content: "# Inner Title\n```ts\nconst x = 1;\n```",
      },
    ]);
  });

  it("parses fences with space/parameter/Chinese info strings and tilde fences", () => {
    const md = [
      '```ts title="a.ts" linenums',
      "export const a = 1;",
      "```",
      "",
      "``` go",
      "package main",
      "```",
      "",
      "~~~yaml",
      "key: value",
      "~~~",
      "",
      "```中文 说明",
      "你好",
      "```",
    ].join("\n");

    const blocks = parseMarkdownBlocks(md);
    expect(blocks).toEqual([
      { type: "code", lang: "ts", content: "export const a = 1;" },
      { type: "code", lang: "go", content: "package main" },
      { type: "code", lang: "yaml", content: "key: value" },
      { type: "code", lang: "中文", content: "你好" },
    ]);
  });

  it("treats inline triple-backtick lines as paragraphs and consumes empty headings safely", () => {
    const md = [
      "```foo```",
      "",
      "## ",
      "###   ",
      "# ",
      "##### 五级标题",
      "###### 六级标题",
      "收尾段落",
    ].join("\n");

    const blocks = parseMarkdownBlocks(md);
    expect(blocks).toEqual([
      { type: "para", text: "```foo```" },
      { type: "heading", level: 5, text: "五级标题" },
      { type: "heading", level: 6, text: "六级标题" },
      { type: "para", text: "收尾段落" },
    ]);
  });

  it("flushes unclosed fenced code blocks cleanly at EOF", () => {
    const md = "前文\n\n````markdown\nline1\n```js\nline2";
    const blocks = parseMarkdownBlocks(md);
    expect(blocks).toEqual([
      { type: "para", text: "前文" },
      { type: "code", lang: "markdown", content: "line1\n```js\nline2" },
    ]);
  });

  it("handles 5000-line adversarial poison input in under 200ms", () => {
    const pattern = [
      "````markdown",
      "```ts title=\"nested.ts\"",
      "const v = 1;",
      "````",
      "```foo```",
      "## ",
      "###   ",
      '```ts title="a.ts"',
      "return 42;",
      "```",
      "~~~yaml",
      "a: b",
      "~~~",
      "| 包名 | 版本 | 说明 |",
      "| --- | --- | --- |",
      "| sqlite | v1.64.0 | 纯 Go 实现 |",
      "> 引用行",
      "- 无序项",
      "1. 有序项",
      "普通段落",
    ];
    const lines: string[] = [];
    while (lines.length < 5000) {
      lines.push(...pattern);
    }
    const bigInput = lines.slice(0, 5000).join("\n");

    const start = performance.now();
    const blocks = parseMarkdownBlocks(bigInput);
    const elapsed = performance.now() - start;

    expect(elapsed).toBeLessThan(200);
    expect(blocks.length).toBeGreaterThan(0);
    expect(blocks.length).toBeLessThan(5000);
  });

  it("renders tables with nowrap headers, bounded cell widths, and horizontal scroll wrapper", () => {
    const md = [
      "| 依赖包 | 版本号 | 核心职责说明 |",
      "| --- | --- | --- |",
      "| modernc.org/sqlite | v1.64.0 | 纯 Go SQLite 驱动，WAL 双连接池隔离读写锁竞争 |",
    ].join("\n");

    const { container } = render(<MarkdownView content={md} />);
    const table = container.querySelector("table");
    expect(table).not.toBeNull();
    expect(table).toHaveClass("min-w-max");
    expect(table!.parentElement).toHaveClass("overflow-x-auto");

    const headers = [...container.querySelectorAll("th")];
    expect(headers).toHaveLength(3);
    for (const th of headers) {
      expect(th).toHaveClass("whitespace-nowrap");
    }

    const cells = [...container.querySelectorAll("td")];
    expect(cells).toHaveLength(3);
    for (const td of cells) {
      expect(td).toHaveClass("min-w-[5.5rem]", "max-w-[26rem]", "break-words");
    }
    expect(screen.getByText("v1.64.0")).toBeInTheDocument();
  });
});

describe("ErrorBoundary fallback and recovery", () => {
  function createMemoryStorage(): Storage {
    const map = new Map<string, string>();
    return {
      get length() {
        return map.size;
      },
      clear: () => map.clear(),
      getItem: (k: string) => map.get(k) ?? null,
      key: (idx: number) => Array.from(map.keys())[idx] ?? null,
      removeItem: (k: string) => {
        map.delete(k);
      },
      setItem: (k: string, v: string) => {
        map.set(k, String(v));
      },
    };
  }

  function Boom({ shouldThrow }: { shouldThrow: boolean }) {
    if (shouldThrow) {
      throw new Error("Simulated render crash");
    }
    return <div data-testid="healthy-child">OK</div>;
  }

  it("catches render crashes, clears persisted selectedRunId on skip-reload, and supports plain reload", () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const storage = createMemoryStorage();
    const prevDescriptor = Object.getOwnPropertyDescriptor(
      window,
      "localStorage",
    );
    Object.defineProperty(window, "localStorage", {
      value: storage,
      configurable: true,
    });
    const onReload = vi.fn();

    try {
      storage.setItem(
        "agent-ensemble-ui-v1",
        JSON.stringify({
          state: { theme: "dark", selectedRunId: "run_poison" },
          version: 0,
        }),
      );
      storage.setItem(
        "agent-ensemble-ui",
        JSON.stringify({ state: { selectedRunId: "run_legacy" }, version: 0 }),
      );

      render(
        <ErrorBoundary onReload={onReload}>
          <Boom shouldThrow />
        </ErrorBoundary>,
      );

      expect(screen.getByTestId("error-boundary-fallback")).toBeInTheDocument();
      expect(screen.getByTestId("error-boundary-summary")).toHaveTextContent(
        "Simulated render crash",
      );

      fireEvent.click(screen.getByTestId("error-boundary-reload"));
      expect(onReload).toHaveBeenCalledTimes(1);
      expect(
        JSON.parse(storage.getItem("agent-ensemble-ui-v1")!).state
          .selectedRunId,
      ).toBe("run_poison");

      fireEvent.click(screen.getByTestId("error-boundary-skip-reload"));
      expect(onReload).toHaveBeenCalledTimes(2);
      const savedV1 = JSON.parse(storage.getItem("agent-ensemble-ui-v1")!);
      expect(savedV1.state.selectedRunId).toBeNull();
      expect(savedV1.state.theme).toBe("dark");
      const savedLegacy = JSON.parse(storage.getItem("agent-ensemble-ui")!);
      expect(savedLegacy.state.selectedRunId).toBeNull();
    } finally {
      if (prevDescriptor) {
        Object.defineProperty(window, "localStorage", prevDescriptor);
      }
    }
  });

  it("supports inline mode retry and resetKey recovery", () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    let shouldFail = true;
    function ToggleBoom() {
      if (shouldFail) throw new Error("Inline crash");
      return <div data-testid="inline-recovered">Recovered</div>;
    }

    const { rerender } = render(
      <ErrorBoundary inline resetKey="doc-1">
        <ToggleBoom />
      </ErrorBoundary>,
    );

    expect(screen.getByTestId("error-boundary-inline")).toBeInTheDocument();
    shouldFail = false;
    fireEvent.click(screen.getByTestId("error-boundary-inline-retry"));
    expect(screen.getByTestId("inline-recovered")).toBeInTheDocument();

    shouldFail = true;
    rerender(
      <ErrorBoundary inline resetKey="doc-2">
        <ToggleBoom />
      </ErrorBoundary>,
    );
    expect(screen.getByTestId("error-boundary-inline")).toBeInTheDocument();

    shouldFail = false;
    rerender(
      <ErrorBoundary inline resetKey="doc-3">
        <ToggleBoom />
      </ErrorBoundary>,
    );
    expect(screen.getByTestId("inline-recovered")).toBeInTheDocument();
  });

  it("removes malformed persisted JSON when clearing selectedRunId", () => {
    const storage = createMemoryStorage();
    storage.setItem("agent-ensemble-ui-v1", "{not-json");
    clearPersistedSelectedRunId(storage);
    expect(storage.getItem("agent-ensemble-ui-v1")).toBeNull();
  });
});

describe("topology-visibility cycle guard & bounded store caches", () => {
  it("terminates immediately when parentOf contains a cycle", () => {
    const root = makeRun("root", "running");
    const a = makeRun("child_a", "done");
    const b = makeRun("child_b", "running");
    const fam: TeamFamily = {
      root,
      members: [root, a, b],
      parentOf: new Map([
        ["child_a", "child_b"],
        ["child_b", "child_a"],
      ]),
      depthOf: new Map([
        ["root", 0],
        ["child_a", 1],
        ["child_b", 2],
      ]),
      tasks: [],
      posts: [],
      approvals: [],
      rollup: {
        projectName: "agent-ensemble",
        totalAgents: 3,
        runningAgents: 2,
        idleAgents: 0,
        pendingAgents: 0,
        doneAgents: 1,
        failedAgents: 0,
        totalTurns: 0,
        totalTokens: 0,
        totalCostUsd: 0,
        postsCount: 0,
        peerMailCount: 0,
        noWakeCount: 0,
        hasDecision: false,
        approvalsCount: 0,
        deniedApprovalsCount: 0,
        tasksTotal: 0,
        tasksDone: 0,
        effectiveStatus: "running",
      },
    };

    const result = applyTopologyVisibility([fam], { hideCompleted: true });
    expect(result.families).toHaveLength(1);
    expect(result.hiddenMembers).toBe(0);
    expect(result.families[0].family.members.map((m) => m.id)).toContain(
      "child_a",
    );
  });

  it("caps fullRunsById and liveHeadlines at 64 entries with LRU eviction", () => {
    useEnsembleStore.setState({ fullRunsById: {}, liveHeadlines: {} });

    for (let i = 0; i < 80; i++) {
      const id = `run_${i}`;
      useEnsembleStore.getState().cacheFullRun(makeRun(id));
      useEnsembleStore.getState().applySseEvent({
        type: "run.live",
        ref_id: id,
        headline: `step ${i}`,
      });
    }

    const { fullRunsById, liveHeadlines } = useEnsembleStore.getState();
    expect(Object.keys(fullRunsById)).toHaveLength(MAX_BOUNDED_RECORDS);
    expect(Object.keys(liveHeadlines)).toHaveLength(MAX_BOUNDED_RECORDS);
    expect(fullRunsById["run_0"]).toBeUndefined();
    expect(fullRunsById["run_15"]).toBeUndefined();
    expect(fullRunsById["run_16"]).toBeDefined();
    expect(fullRunsById["run_79"]).toBeDefined();
    expect(liveHeadlines["run_0"]).toBeUndefined();
    expect(liveHeadlines["run_79"]).toBe("step 79");

    // Touching an existing key promotes it so it survives the next eviction.
    const map1 = upsertBoundedRecord({ a: 1, b: 2 }, "a", 10, 2);
    const map2 = upsertBoundedRecord(map1, "c", 3, 2);
    expect(map2).toEqual({ a: 10, c: 3 });
  });
});
