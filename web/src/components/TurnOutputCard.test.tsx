import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { TurnOrchestrationSummary } from "../lib/turn-orchestration";
import { TurnOutputCard } from "./WorkspaceSubcards";

afterEach(() => {
  cleanup();
});

describe("TurnOutputCard orchestration bar", () => {
  it("renders orchestration headline, caps clickable peer chips at 6 with +K overflow, and triggers onSelectRun", () => {
    const onSelectRun = vi.fn();
    const peers = Array.from({ length: 8 }, (_, idx) => ({
      id: `peer_id_${idx + 1}`,
      label: `peer-${idx + 1}`,
    }));
    const orchestration: TurnOrchestrationSummary = {
      headline: "无组长蜂群 · 8/8 工蜂参与（平级并行 · 10 任务 / 3 依赖）→ Gateway 静默收口",
      badge: "蜂群静默收口",
      workerCount: 8,
      totalWorkers: 8,
      hostExecCount: 0,
      peers,
      relation: "swarm-quiesced",
    };

    render(
      <TurnOutputCard
        output="纯正文结论内容"
        tokens={1200}
        durationMs={3400}
        orchestration={orchestration}
        onSelectRun={onSelectRun}
      />,
    );

    const bar = screen.getByTestId("turn-orchestration-bar");
    expect(bar).toHaveTextContent(orchestration.headline);
    expect(screen.getByTestId("turn-orchestration-peer-peer_id_1")).toBeInTheDocument();
    expect(screen.getByTestId("turn-orchestration-peer-peer_id_6")).toBeInTheDocument();
    expect(screen.queryByTestId("turn-orchestration-peer-peer_id_7")).toBeNull();
    expect(screen.getByTestId("turn-orchestration-peer-overflow")).toHaveTextContent("+2");

    fireEvent.click(screen.getByTestId("turn-orchestration-peer-peer_id_3"));
    expect(onSelectRun).toHaveBeenCalledTimes(1);
    expect(onSelectRun).toHaveBeenCalledWith("peer_id_3");
  });

  it("renders 0-worker host exec headline without peer chips", () => {
    const orchestration: TurnOrchestrationSummary = {
      headline: "入口直办 · 0 工蜂 · 宿主执行 1 次（Gateway → Host Exec）",
      badge: "入口直办",
      workerCount: 0,
      totalWorkers: 5,
      hostExecCount: 1,
      peers: [],
      relation: "gateway-host-exec",
    };

    render(
      <TurnOutputCard
        output="部署完成"
        tokens={500}
        orchestration={orchestration}
      />,
    );

    const bar = screen.getByTestId("turn-orchestration-bar");
    expect(bar).toHaveTextContent(orchestration.headline);
    expect(bar.querySelectorAll("button")).toHaveLength(0);
  });
});
