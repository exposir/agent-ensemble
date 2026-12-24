import { describe, expect, it } from "vitest";

import {
  buildTopologyGraph,
  buildTurnChips,
  computeFitViewport,
} from "./topology-layout";
import { collectTeamRuns, liveElapsedMs, resolveRootRun } from "./utils";
import type { Approval, Post, Project, Run, TeamTask } from "../types";

const baseProj: Project = {
  id: "p1",
  name: "agent-ensemble",
  path: "/repo",
  default_agent: "claude",
  default_model: "group/deepseek1214",
  sandbox_mode: "worktree",
  max_parallel: 4,
  max_depth: 3,
  max_budget_usd: 50,
  budget_used_usd: 1.5,
  created_at: "2026-12-24T08:00:00Z",
  updated_at: "2026-12-24T08:00:00Z",
};

describe("Topology & Causality Layout Engine (P0-P3)", () => {
  it("P0/P1: lays out 5-layer spatial orchestration DAG with ranked tasks, claims, sandbox zone, P2P arcs, and convergence gate", () => {
    const runs: Run[] = [
      {
        id: "run_lead",
        project_id: "p1",
        depth: 0,
        mode: "team",
        label: "news-lead",
        goal: "Collect & cross-verify news",
        status: "done",
        priority: 80,
        branch_name: "ensemble/run_lead",
        worktree_path: "/wt/run_lead",
        turns: [
          {
            seq: 1,
            prompt: "Collect & cross-verify news",
            created_by: "human",
            output: "spawned teammates",
            created_at: "2026-12-24T08:00:00Z",
          },
          {
            seq: 2,
            prompt: "All teammates idle",
            created_by: "team-quiesced",
            output: "final synthesis",
            created_at: "2026-12-24T08:05:00Z",
          },
        ],
        cost_usd: 0.4,
        input_tokens: 10000,
        output_tokens: 2000,
        duration_ms: 30000,
        created_by: "human",
        created_at: "2026-12-24T08:00:00Z",
        updated_at: "2026-12-24T08:05:00Z",
      },
      {
        id: "run_world",
        project_id: "p1",
        parent_run_id: "run_lead",
        depth: 1,
        label: "news-world",
        goal: "collect world news",
        status: "done",
        priority: 70,
        turns: [
          {
            seq: 1,
            prompt: "collect world news",
            created_by: "run_lead",
            created_at: "2026-12-24T08:00:05Z",
          },
          {
            seq: 2,
            prompt: "verify death count discrepancy",
            created_by: "mailbox",
            created_at: "2026-12-24T08:02:00Z",
          },
        ],
        cost_usd: 0.3,
        input_tokens: 8000,
        output_tokens: 1500,
        duration_ms: 20000,
        created_by: "run_lead",
        created_at: "2026-12-24T08:00:05Z",
        updated_at: "2026-12-24T08:03:00Z",
      },
      {
        id: "run_verify",
        project_id: "p1",
        parent_run_id: "run_lead",
        depth: 1,
        label: "news-verify",
        sandbox_mode: "readonly",
        goal: "cross-verify primary sources",
        status: "done",
        priority: 70,
        cost_usd: 0.25,
        input_tokens: 7000,
        output_tokens: 1200,
        duration_ms: 18000,
        created_by: "run_lead",
        created_at: "2026-12-24T08:00:06Z",
        updated_at: "2026-12-24T08:04:00Z",
      },
    ];

    const tasks: TeamTask[] = [
      {
        id: "task_collect",
        root_run_id: "run_lead",
        project_id: "p1",
        title: "Collect world headlines",
        status: "done",
        priority: 80,
        owner_run_id: "run_world",
        created_by: "run_lead",
        created_at: "2026-12-24T08:00:01Z",
        updated_at: "2026-12-24T08:01:30Z",
      },
      {
        id: "task_audit",
        root_run_id: "run_lead",
        project_id: "p1",
        title: "Adversarial verification",
        status: "done",
        priority: 75,
        assignee: "news-verify",
        blocked_by: ["task_collect"],
        created_by: "run_lead",
        created_at: "2026-12-24T08:00:02Z",
        updated_at: "2026-12-24T08:03:30Z",
      },
    ];

    const posts: Post[] = [
      {
        seq: 1,
        project_id: "p1",
        root_run_id: "run_lead",
        channel: "team:run_lead",
        from_run: "run_verify",
        to_run: "run_world",
        kind: "critique",
        body: "AP reports 17 vs Reuters 19",
        created_at: "2026-12-24T08:01:45Z",
      },
      {
        seq: 2,
        project_id: "p1",
        root_run_id: "run_lead",
        channel: "team:run_lead",
        from_run: "run_world",
        to_run: "run_verify",
        kind: "rebuttal",
        body: "Cited both wire figures explicitly",
        created_at: "2026-12-24T08:02:30Z",
      },
      {
        seq: 3,
        project_id: "p1",
        root_run_id: "run_lead",
        channel: "team:run_lead",
        from_run: "run_verify",
        to_run: "run_world",
        kind: "ack",
        no_wake: true,
        body: "Confirmed, withdrawing critique",
        created_at: "2026-12-24T08:02:50Z",
      },
      {
        seq: 4,
        project_id: "p1",
        root_run_id: "run_lead",
        channel: "team:run_lead",
        from_run: "run_lead",
        kind: "decision",
        body: "Verified final news brief",
        created_at: "2026-12-24T08:05:10Z",
      },
    ];

    const approvals: Approval[] = [
      {
        id: "apr_1",
        project_id: "p1",
        run_id: "run_world",
        category: "protected_path",
        title: "Blocked git push",
        context: "auto-denied",
        status: "rejected",
        decision: "auto-denied",
        created_at: "2026-12-24T08:01:00Z",
      },
    ];

    const g = buildTopologyGraph(runs, [baseProj], tasks, posts, {
      visualMode: "dag",
      scope: "focused",
      focusedRootId: "run_lead",
      approvals,
    });

    expect(g.clusters).toHaveLength(1);
    expect(g.sandboxZones).toHaveLength(1);
    expect(g.sandboxZones[0].label).toContain("只读核验节点");

    const leadNode = g.nodes.find((n) => n.id === "run_lead")!;
    const worldNode = g.nodes.find((n) => n.id === "run_world")!;
    const tCollectNode = g.nodes.find((n) => n.id === "task:task_collect")!;
    const tAuditNode = g.nodes.find((n) => n.id === "task:task_audit")!;
    const convNode = g.nodes.find((n) => n.id === "conv:run_lead")!;

    // Strict left-to-right topological ordering: Lead -> Peers -> Task Rank 0 -> Task Rank 1 -> Convergence Gate
    expect(leadNode.x).toBeLessThan(worldNode.x);
    expect(worldNode.x).toBeLessThan(tCollectNode.x);
    expect(tCollectNode.x).toBeLessThan(tAuditNode.x);
    expect(tAuditNode.x).toBeLessThan(convNode.x);

    // Inline turn lifecycle chips
    const leadChips = buildTurnChips(runs[0]);
    expect(leadChips.map((c) => c.trigger)).toEqual(["init", "quiesced"]);
    const worldChips = buildTurnChips(runs[1]);
    expect(worldChips.map((c) => c.trigger)).toEqual(["init", "mailbox"]);

    // Edges: dispatch, bidirectional peer_mail, task_claim (both owner & assignee), task_dep, and converge
    expect(g.edges.filter((e) => e.kind === "dispatch")).toHaveLength(2);
    const p2p = g.edges.find((e) => e.kind === "peer_mail")!;
    expect(p2p.bidirectional).toBe(true);
    expect(p2p.label).toContain("质询⇄反证");
    expect(g.edges.filter((e) => e.kind === "task_claim")).toHaveLength(2);
    expect(
      g.edges.some(
        (e) =>
          e.kind === "task_dep" &&
          e.fromId === "task:task_collect" &&
          e.toId === "task:task_audit",
      ),
    ).toBe(true);
    // Only sink task (`task_audit`) connects into convergence gate, not upstream `task_collect`
    expect(
      g.edges.some(
        (e) =>
          e.kind === "converge" &&
          e.fromId === "task:task_audit" &&
          e.toId === "conv:run_lead",
      ),
    ).toBe(true);
    expect(g.clusters[0].rollup.deniedApprovalsCount).toBe(1);
    expect(g.clusters[0].rollup.noWakeCount).toBe(1);
  });

  it("P1: lays out temporal multi-turn causality swimlanes with lifelines, mailbox wake arrows, and quiescence convergence", () => {
    const runs: Run[] = [
      {
        id: "run_root",
        project_id: "p1",
        depth: 0,
        mode: "team",
        goal: "Audit architecture",
        status: "done",
        priority: 80,
        turns: [
          {
            seq: 1,
            prompt: "Audit architecture",
            created_by: "human",
            created_at: "2026-12-24T09:00:00Z",
          },
          {
            seq: 2,
            prompt: "Synthesize findings",
            created_by: "team-quiesced",
            created_at: "2026-12-24T09:04:00Z",
          },
        ],
        cost_usd: 0.2,
        input_tokens: 1000,
        output_tokens: 400,
        duration_ms: 9000,
        created_by: "human",
        created_at: "2026-12-24T09:00:00Z",
        updated_at: "2026-12-24T09:04:10Z",
      },
      {
        id: "run_p1",
        project_id: "p1",
        parent_run_id: "run_root",
        depth: 1,
        label: "auditor-a",
        goal: "check locks",
        status: "done",
        priority: 70,
        turns: [
          {
            seq: 1,
            prompt: "check locks",
            created_by: "run_root",
            created_at: "2026-12-24T09:00:10Z",
          },
          {
            seq: 2,
            prompt: "re-check lock ordering",
            created_by: "mailbox",
            created_at: "2026-12-24T09:02:00Z",
          },
        ],
        cost_usd: 0.1,
        input_tokens: 500,
        output_tokens: 200,
        duration_ms: 5000,
        created_by: "run_root",
        created_at: "2026-12-24T09:00:10Z",
        updated_at: "2026-12-24T09:02:30Z",
      },
      {
        id: "run_p2",
        project_id: "p1",
        parent_run_id: "run_root",
        depth: 1,
        label: "auditor-b",
        goal: "challenge locks",
        status: "done",
        priority: 70,
        turns: [
          {
            seq: 1,
            prompt: "challenge locks",
            created_by: "run_root",
            created_at: "2026-12-24T09:00:11Z",
          },
        ],
        cost_usd: 0.1,
        input_tokens: 500,
        output_tokens: 200,
        duration_ms: 4000,
        created_by: "run_root",
        created_at: "2026-12-24T09:00:11Z",
        updated_at: "2026-12-24T09:01:20Z",
      },
    ];
    const posts: Post[] = [
      {
        seq: 10,
        project_id: "p1",
        root_run_id: "run_root",
        channel: "team:run_root",
        from_run: "run_p2",
        to_run: "run_p1",
        kind: "critique",
        body: "Deadlock in lock order",
        created_at: "2026-12-24T09:01:15Z",
      },
    ];

    const sw = buildTopologyGraph(runs, [baseProj], [], posts, {
      visualMode: "swimlane",
      scope: "focused",
      focusedRootId: "run_root",
    });

    expect(sw.swimlanes).toHaveLength(3);
    expect(sw.nodes.filter((n) => n.kind === "turn")).toHaveLength(5);
    expect(sw.edges.some((e) => e.kind === "lifeline")).toBe(true);
    expect(
      sw.edges.some(
        (e) =>
          e.kind === "causal_wake" &&
          e.fromId === "turn:run_p2:1" &&
          e.toId === "turn:run_p1:2",
      ),
    ).toBe(true);
    expect(
      sw.edges.some(
        (e) => e.kind === "converge" && e.toId === "turn:run_root:2",
      ),
    ).toBe(true);
  });

  it("P3: survives cyclic task dependencies, orphan parent_run_id, empty datasets, and SSE updated_at ticks without coordinate jitter", () => {
    // Empty graph fallback
    const empty = buildTopologyGraph([], [], [], [], { scope: "all" });
    expect(empty.clusters).toHaveLength(0);
    expect(computeFitViewport(empty.bounds, 1000, 700)).toEqual({
      x: 48,
      y: 68,
      scale: 1,
    });

    // Cyclic blocked_by tasks + orphan parent_run_id
    const runs: Run[] = [
      {
        id: "run_orphan",
        project_id: "p1",
        parent_run_id: "non_existent_parent",
        depth: 1,
        goal: "Orphaned run",
        status: "running",
        priority: 50,
        cost_usd: 0,
        input_tokens: 0,
        output_tokens: 0,
        duration_ms: 0,
        created_by: "human",
        created_at: "2026-12-24T10:00:00Z",
        updated_at: "2026-12-24T10:00:00Z",
      },
    ];
    const cyclicTasks: TeamTask[] = [
      {
        id: "t_a",
        root_run_id: "run_orphan",
        project_id: "p1",
        title: "Cycle A",
        status: "open",
        priority: 50,
        blocked_by: ["t_b"],
        created_by: "run_orphan",
        created_at: "2026-12-24T10:00:01Z",
        updated_at: "2026-12-24T10:00:01Z",
      },
      {
        id: "t_b",
        root_run_id: "run_orphan",
        project_id: "p1",
        title: "Cycle B",
        status: "open",
        priority: 50,
        blocked_by: ["t_a"],
        created_by: "run_orphan",
        created_at: "2026-12-24T10:00:02Z",
        updated_at: "2026-12-24T10:00:02Z",
      },
    ];

    const g1 = buildTopologyGraph(runs, [baseProj], cyclicTasks, [], {
      scope: "all",
    });
    expect(g1.clusters).toHaveLength(1);
    for (const n of g1.nodes) {
      expect(Number.isFinite(n.x)).toBe(true);
      expect(Number.isFinite(n.y)).toBe(true);
    }

    // Mutating updated_at on live SSE tick must NOT shift node (x, y) coordinates
    const bumpedRuns = [{ ...runs[0], updated_at: "2026-12-24T10:09:59Z" }];
    const g2 = buildTopologyGraph(bumpedRuns, [baseProj], cyclicTasks, [], {
      scope: "all",
    });
    expect(g2.nodes.map((n) => [n.id, n.x, n.y])).toEqual(
      g1.nodes.map((n) => [n.id, n.x, n.y]),
    );
  });

  it("P2/P3: applies searchQuery/projectId filters, isolated sub-worktrees, node/cluster offsets, and extreme computeFitViewport clamping", () => {
    const p2Proj: Project = { ...baseProj, id: "p2", name: "other-repo" };
    const runs: Run[] = [
      {
        id: "r_a",
        project_id: "p1",
        depth: 0,
        mode: "team",
        label: "alpha-cluster",
        goal: "Refactor SQLite WAL",
        status: "running",
        priority: 80,
        branch_name: "ensemble/r_a",
        worktree_path: "/wt/r_a",
        cost_usd: 0,
        input_tokens: 0,
        output_tokens: 0,
        duration_ms: 0,
        created_by: "human",
        created_at: "2026-12-24T11:00:00Z",
        updated_at: "2026-12-24T11:00:00Z",
      },
      {
        id: "r_a_iso",
        project_id: "p1",
        parent_run_id: "r_a",
        depth: 1,
        label: "iso-bench",
        sandbox_mode: "isolated",
        branch_name: "ensemble/r_a_iso",
        worktree_path: "/wt/r_a_iso",
        goal: "Run isolated benchmark",
        status: "idle",
        priority: 50,
        cost_usd: 0,
        input_tokens: 0,
        output_tokens: 0,
        duration_ms: 0,
        created_by: "r_a",
        created_at: "2026-12-24T11:00:05Z",
        updated_at: "2026-12-24T11:00:10Z",
      },
      {
        id: "r_b",
        project_id: "p2",
        depth: 0,
        mode: "team",
        label: "beta-cluster",
        goal: "Audit network proxy",
        status: "done",
        priority: 60,
        cost_usd: 0,
        input_tokens: 0,
        output_tokens: 0,
        duration_ms: 0,
        created_by: "human",
        created_at: "2026-12-24T11:01:00Z",
        updated_at: "2026-12-24T11:02:00Z",
      },
    ];

    // 1. projectId filter restricts strictly to p1
    const byProj = buildTopologyGraph(runs, [baseProj, p2Proj], [], [], {
      scope: "all",
      projectId: "p1",
    });
    expect(byProj.clusters.map((c) => c.id)).toEqual(["r_a"]);

    // 2. searchQuery matches teammate label inside cluster (`iso-bench`)
    const bySearch = buildTopologyGraph(runs, [baseProj, p2Proj], [], [], {
      scope: "all",
      searchQuery: "iso-bench",
    });
    expect(bySearch.clusters.map((c) => c.id)).toEqual(["r_a"]);

    // 3. nodeOffsets & clusterOffsets shift coordinates deterministically
    const baseLead = byProj.nodes.find((n) => n.id === "r_a")!;
    const shifted = buildTopologyGraph(runs, [baseProj, p2Proj], [], [], {
      scope: "all",
      projectId: "p1",
      clusterOffsets: { r_a: { dx: 100, dy: 50 } },
      nodeOffsets: { r_a: { dx: 25, dy: -15 } },
    });
    const shiftedLead = shifted.nodes.find((n) => n.id === "r_a")!;
    expect(shiftedLead.x).toBe(baseLead.x + 125);
    expect(shiftedLead.y).toBe(baseLead.y + 35);

    // 4. Extreme computeFitViewport clamping (huge world -> >=0.22, tiny world -> <=1.15, zero NaN)
    const hugeFit = computeFitViewport(
      { minX: 0, minY: 0, maxX: 60000, maxY: 40000, width: 60000, height: 40000 },
      1200,
      800,
    );
    expect(hugeFit.scale).toBeGreaterThanOrEqual(0.22);
    expect(Number.isFinite(hugeFit.x) && Number.isFinite(hugeFit.y)).toBe(true);

    const tinyFit = computeFitViewport(
      { minX: 10, minY: 10, maxX: 60, maxY: 50, width: 50, height: 40 },
      1200,
      800,
    );
    expect(tinyFit.scale).toBeLessThanOrEqual(1.15);
  });

  it("P3: verifies liveElapsedMs, depth-3 recursive collectTeamRuns, and cyclic parent_run_id safety", () => {
    const now = 1_798_100_000_000;
    const fiveSecAgoIso = new Date(now - 5000).toISOString();

    const doneRun: Run = {
      id: "r_done",
      project_id: "p1",
      depth: 0,
      goal: "done",
      status: "done",
      priority: 50,
      cost_usd: 0,
      input_tokens: 0,
      output_tokens: 0,
      duration_ms: 12000,
      created_by: "human",
      created_at: fiveSecAgoIso,
      updated_at: fiveSecAgoIso,
    };
    expect(liveElapsedMs(doneRun, now)).toBe(12000);

    const activeRun: Run = {
      ...doneRun,
      id: "r_active",
      status: "running",
      turns: [{ seq: 2, prompt: "wake", created_by: "mailbox", created_at: fiveSecAgoIso }],
    };
    expect(liveElapsedMs(activeRun, now)).toBe(17000);

    const badIsoRun: Run = {
      ...activeRun,
      updated_at: "not-a-timestamp",
      turns: [{ seq: 1, prompt: "x", created_by: "human", created_at: "bad" }],
    };
    expect(liveElapsedMs(badIsoRun, now)).toBe(12000);

    // Depth-3 recursive tree + pathological cyclic pair must never infinite-loop
    const treeRuns: Run[] = [
      { ...doneRun, id: "root", depth: 0 },
      { ...doneRun, id: "d1", parent_run_id: "root", depth: 1 },
      { ...doneRun, id: "d2", parent_run_id: "d1", depth: 2 },
      { ...doneRun, id: "d3", parent_run_id: "d2", depth: 3 },
      { ...doneRun, id: "cyc_a", parent_run_id: "cyc_b", depth: 1 },
      { ...doneRun, id: "cyc_b", parent_run_id: "cyc_a", depth: 1 },
    ];
    expect(resolveRootRun(treeRuns, treeRuns[3])?.id).toBe("root");
    expect(collectTeamRuns(treeRuns, treeRuns[3]).map((r) => r.id)).toEqual([
      "root",
      "d1",
      "d2",
      "d3",
    ]);
    // Cyclic pair terminates cleanly in bounded steps
    expect(resolveRootRun(treeRuns, treeRuns[4])).toBeTruthy();
    expect(collectTeamRuns(treeRuns, treeRuns[4]).length).toBeLessThanOrEqual(2);
  });
});
