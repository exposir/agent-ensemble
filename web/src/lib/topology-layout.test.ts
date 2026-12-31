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

describe("Topology visibility filter (hide completed)", () => {
  const mkRun = (
    id: string,
    status: Run["status"],
    parent?: string,
    depth = 1,
  ): Run => ({
    id,
    project_id: "p1",
    parent_run_id: parent,
    depth,
    label: id,
    goal: id,
    status,
    priority: 50,
    cost_usd: 0,
    input_tokens: 0,
    output_tokens: 0,
    duration_ms: 0,
    created_by: "human",
    created_at: "2026-12-24T12:00:00Z",
    updated_at: "2026-12-24T12:00:00Z",
  });

  const mkTask = (
    id: string,
    status: TeamTask["status"],
    owner_run_id?: string,
    assignee?: string,
  ): TeamTask => ({
    id,
    root_run_id: "m_root",
    project_id: "p1",
    title: id,
    status,
    priority: 50,
    owner_run_id,
    assignee,
    created_by: "m_root",
    created_at: "2026-12-24T12:00:01Z",
    updated_at: "2026-12-24T12:00:01Z",
  });

  const mixedRuns: Run[] = [
    mkRun("m_root", "done", undefined, 0),
    mkRun("m_running", "running", "m_root"),
    mkRun("m_idle", "idle", "m_root"),
    mkRun("m_failed", "failed", "m_root"),
    mkRun("m_done", "done", "m_root"),
    mkRun("m_cancel", "cancelled", "m_root"),
    mkRun("m_ancestor_done", "done", "m_root"),
    mkRun("m_grandchild", "running", "m_ancestor_done", 2),
    mkRun("m_owner_done", "done", "m_root"),
    mkRun("m_selected_done", "done", "m_root"),
  ];

  const mixedTasks: TeamTask[] = [
    mkTask("task_done", "done", "m_running"),
    mkTask("task_failed", "failed", "m_running"),
    mkTask("task_open", "open", "m_owner_done"),
    mkTask("task_inprog", "in_progress", "m_idle"),
  ];

  it("hides terminal members/tasks in mixed active clusters while keeping lead, active, idle, failed, ancestors, task owners, selected runs, rollup and convergence gate", () => {
    const g = buildTopologyGraph(
      mixedRuns,
      [baseProj],
      mixedTasks,
      [],
      {
        visualMode: "dag",
        scope: "focused",
        focusedRootId: "m_root",
        hideCompleted: true,
        keepRunIds: ["m_selected_done"],
      },
    );
    const nodeIds = new Set(g.nodes.map((n) => n.id));
    // Hidden terminal members and terminal tasks
    expect(nodeIds.has("m_done")).toBe(false);
    expect(nodeIds.has("m_cancel")).toBe(false);
    expect(nodeIds.has("task:task_done")).toBe(false);
    expect(nodeIds.has("task:task_failed")).toBe(false);
    // Kept: lead, active, idle, failed, detached done ancestor closure, task owner, selected run
    for (const id of [
      "m_root",
      "m_running",
      "m_idle",
      "m_failed",
      "m_ancestor_done",
      "m_grandchild",
      "m_owner_done",
      "m_selected_done",
      "task:task_open",
      "task:task_inprog",
      "conv:m_root",
    ]) {
      expect(nodeIds.has(id), `expected node ${id}`).toBe(true);
    }
    // Full rollup and convergence gate semantics stay intact
    expect(g.clusters[0].hiddenMemberCount).toBe(2);
    expect(g.clusters[0].rollup.totalAgents).toBe(mixedRuns.length);
    expect(g.clusters[0].rollup.tasksTotal).toBe(mixedTasks.length);
    expect(g.clusters[0].rollup.tasksDone).toBe(1);
    expect(g.counts.hiddenMembers).toBe(2);
    expect(g.counts.hideableMembers).toBe(2);
    // Zero orphan edges
    for (const e of g.edges) {
      expect(nodeIds.has(e.fromId), `orphan edge from ${e.fromId}`).toBe(true);
      expect(nodeIds.has(e.toId), `orphan edge to ${e.toId}`).toBe(true);
    }
  });

  it("counts hideable members when toggle is off and adds selected run to kept set only while active", () => {
    const off = buildTopologyGraph(
      mixedRuns,
      [baseProj],
      mixedTasks,
      [],
      {
        visualMode: "dag",
        scope: "focused",
        focusedRootId: "m_root",
        hideCompleted: false,
        keepRunIds: ["m_selected_done"],
      },
    );
    const offIds = new Set(off.nodes.map((n) => n.id));
    expect(offIds.has("m_done")).toBe(true);
    expect(offIds.has("task:task_done")).toBe(true);
    expect(off.counts.hiddenMembers).toBe(0);
    expect(off.counts.hideableMembers).toBe(2);

    const noKeep = buildTopologyGraph(
      mixedRuns,
      [baseProj],
      mixedTasks,
      [],
      {
        visualMode: "dag",
        scope: "focused",
        focusedRootId: "m_root",
        hideCompleted: true,
      },
    );
    const noKeepIds = new Set(noKeep.nodes.map((n) => n.id));
    expect(noKeepIds.has("m_selected_done")).toBe(false);
    expect(noKeep.counts.hiddenMembers).toBe(3);
    expect(noKeep.counts.hideableMembers).toBe(3);
  });

  it("keeps pure historical completed clusters fully visible and treats pending approvals as active attention", () => {
    const historyRuns: Run[] = [
      mkRun("h_root", "done", undefined, 0),
      mkRun("h_child", "done", "h_root"),
    ];
    const historyTasks: TeamTask[] = [
      { ...mkTask("h_task", "done", "h_child"), root_run_id: "h_root" },
    ];
    const history = buildTopologyGraph(
      historyRuns,
      [baseProj],
      historyTasks,
      [],
      {
        visualMode: "dag",
        scope: "focused",
        focusedRootId: "h_root",
        hideCompleted: true,
      },
    );
    const historyIds = new Set(history.nodes.map((n) => n.id));
    expect(historyIds.has("h_root")).toBe(true);
    expect(historyIds.has("h_child")).toBe(true);
    expect(historyIds.has("task:h_task")).toBe(true);
    expect(historyIds.has("conv:h_root")).toBe(true);
    expect(history.clusters[0].hiddenMemberCount).toBe(0);
    expect(history.counts.hideableMembers).toBe(0);

    const approvalRuns: Run[] = [
      mkRun("a_root", "done", undefined, 0),
      mkRun("a_child", "done", "a_root"),
    ];
    const approvals: Approval[] = [
      {
        id: "apr_pending",
        project_id: "p1",
        run_id: "a_child",
        category: "external_write",
        title: "Pending approval",
        context: "manual",
        status: "pending",
        decision: "",
        created_at: "2026-12-24T12:01:00Z",
      },
    ];
    const withApproval = buildTopologyGraph(
      approvalRuns,
      [baseProj],
      [],
      [],
      {
        visualMode: "dag",
        scope: "focused",
        focusedRootId: "a_root",
        approvals,
        hideCompleted: true,
      },
    );
    const approvalIds = new Set(withApproval.nodes.map((n) => n.id));
    expect(approvalIds.has("a_child")).toBe(true);
    expect(withApproval.counts.hiddenMembers).toBe(0);
  });

  it("preserves the convergence gate when all terminal tasks are hidden and syncs swimlane lanes/turns with zero orphan edges", () => {
    const onlyHiddenRuns: Run[] = [
      mkRun("z_root", "failed", undefined, 0),
      mkRun("z_done", "done", "z_root"),
    ];
    const onlyHiddenTasks: TeamTask[] = [
      { ...mkTask("z_task", "done", "z_done"), root_run_id: "z_root" },
    ];
    const dag = buildTopologyGraph(
      onlyHiddenRuns,
      [baseProj],
      onlyHiddenTasks,
      [],
      {
        visualMode: "dag",
        scope: "focused",
        focusedRootId: "z_root",
        hideCompleted: true,
      },
    );
    const dagIds = new Set(dag.nodes.map((n) => n.id));
    expect(dagIds.has("z_done")).toBe(false);
    expect(dagIds.has("task:z_task")).toBe(false);
    expect(dagIds.has("z_root")).toBe(true);
    expect(dagIds.has("conv:z_root")).toBe(true);
    expect(dag.clusters[0].rollup.tasksTotal).toBe(1);
    for (const e of dag.edges) {
      expect(dagIds.has(e.fromId)).toBe(true);
      expect(dagIds.has(e.toId)).toBe(true);
    }

    const sw = buildTopologyGraph(
      mixedRuns,
      [baseProj],
      mixedTasks,
      [],
      {
        visualMode: "swimlane",
        scope: "focused",
        focusedRootId: "m_root",
        hideCompleted: true,
        keepRunIds: ["m_selected_done"],
      },
    );
    const swNodeIds = new Set(sw.nodes.map((n) => n.id));
    expect(sw.clusters[0].hiddenMemberCount).toBe(2);
    expect(sw.counts.hiddenMembers).toBe(2);
    const laneRuns = new Set(sw.swimlanes.map((l) => l.run?.id));
    expect(laneRuns.has("m_done")).toBe(false);
    expect(laneRuns.has("m_cancel")).toBe(false);
    for (const id of [
      "m_root",
      "m_running",
      "m_idle",
      "m_failed",
      "m_ancestor_done",
      "m_grandchild",
      "m_owner_done",
      "m_selected_done",
    ]) {
      expect(laneRuns.has(id), `expected lane ${id}`).toBe(true);
    }
    expect(swNodeIds.has("turn:m_done:1")).toBe(false);
    expect(swNodeIds.has("turn:m_cancel:1")).toBe(false);
    expect(swNodeIds.has("turn:m_running:1")).toBe(true);
    expect(swNodeIds.has("turn:m_selected_done:1")).toBe(true);
    for (const e of sw.edges) {
      expect(swNodeIds.has(e.fromId), `swimlane orphan from ${e.fromId}`).toBe(
        true,
      );
      expect(swNodeIds.has(e.toId), `swimlane orphan to ${e.toId}`).toBe(true);
    }
  });
});

describe("Swarm Gateway topology labeling", () => {
  const mkRun = (id: string, overrides: Partial<Run> = {}): Run => ({
    id,
    project_id: "p1",
    depth: 1,
    label: id,
    goal: id,
    status: "running",
    priority: 50,
    cost_usd: 0,
    input_tokens: 0,
    output_tokens: 0,
    duration_ms: 0,
    created_by: "human",
    created_at: "2026-12-24T13:00:00Z",
    updated_at: "2026-12-24T13:00:00Z",
    ...overrides,
  });

  it("uses SWARM GATEWAY / readonly / T1 评估派发 for swarm depth-0 roots without marking them shared worktree", () => {
    const swarmRoot = mkRun("s_root", {
      depth: 0,
      mode: "swarm",
      sandbox_mode: "worktree",
      turns: [
        {
          seq: 1,
          prompt: "- Audit router",
          created_by: "human",
          created_at: "2026-12-24T13:00:00Z",
        },
      ],
    });
    const swarmWorker = mkRun("s_worker", {
      parent_run_id: "s_root",
      depth: 1,
      mode: "swarm",
      sandbox_mode: "worktree",
    });
    const readonlyWorker = {
      ...swarmWorker,
      id: "s_worker_ro",
      sandbox_mode: "readonly" as const,
    };

    const dag = buildTopologyGraph([swarmRoot, swarmWorker], [baseProj], [], [], {
      visualMode: "dag",
      scope: "focused",
      focusedRootId: "s_root",
    });
    expect(dag.nodes.find((n) => n.id === "s_root")?.turnChips?.[0]?.label).toBe(
      "T1 评估派发",
    );
    expect(dag.sandboxZones).toHaveLength(1);
    expect(dag.sandboxZones[0].label).toContain("只读入口");
    expect(dag.sandboxZones[0].label).not.toContain("团队共享隔离工作树");
    expect(dag.sandboxZones[0].label).not.toContain("共享主干");

    const sw = buildTopologyGraph([swarmRoot, swarmWorker], [baseProj], [], [], {
      visualMode: "swimlane",
      scope: "focused",
      focusedRootId: "s_root",
    });
    const gatewayLane = sw.swimlanes.find((l) => l.run?.id === "s_root")!;
    expect(gatewayLane.roleLabel).toBe("SWARM GATEWAY");
    expect(gatewayLane.sandboxLabel).toBe("readonly");
    expect(
      sw.swimlanes.find((l) => l.run?.id === "s_worker")?.sandboxLabel,
    ).toBe("worktree");
    expect(sw.nodes.find((n) => n.id === "turn:s_root:1")?.turnChips?.[0]?.label).toBe(
      "T1 评估派发",
    );

    const readonlyDag = buildTopologyGraph(
      [swarmRoot, readonlyWorker],
      [baseProj],
      [],
      [],
      { visualMode: "dag", scope: "focused", focusedRootId: "s_root" },
    );
    expect(readonlyDag.sandboxZones[0].kind).toBe("readonly");
    expect(readonlyDag.sandboxZones[0].label).toContain("只读入口");
  });

  it("keeps TEAM LEAD / shared-wt / T1 拆解 intact for team roots", () => {
    const teamRoot = mkRun("t_root", {
      depth: 0,
      mode: "team",
      turns: [
        {
          seq: 1,
          prompt: "Cross-verify news",
          created_by: "human",
          created_at: "2026-12-24T13:00:00Z",
        },
      ],
    });
    const teamPeer = mkRun("t_peer", {
      parent_run_id: "t_root",
      depth: 1,
      mode: "team",
    });

    expect(buildTurnChips(teamRoot)[0].label).toBe("T1 拆解");
    const dag = buildTopologyGraph([teamRoot, teamPeer], [baseProj], [], [], {
      visualMode: "dag",
      scope: "focused",
      focusedRootId: "t_root",
    });
    expect(dag.sandboxZones[0].label).toContain("团队共享隔离工作树");

    const sw = buildTopologyGraph([teamRoot, teamPeer], [baseProj], [], [], {
      visualMode: "swimlane",
      scope: "focused",
      focusedRootId: "t_root",
    });
    const leadLane = sw.swimlanes.find((l) => l.run?.id === "t_root")!;
    expect(leadLane.roleLabel).toBe("TEAM LEAD");
    expect(leadLane.sandboxLabel).toBe("shared-wt");
    expect(sw.nodes.find((n) => n.id === "turn:t_root:1")?.turnChips?.[0]?.label).toBe(
      "T1 拆解",
    );

    // Legacy chief roots remain on the same TEAM LEAD contract.
    const chiefRoot = { ...teamRoot, id: "c_root", mode: "chief" as const };
    const chiefSw = buildTopologyGraph([chiefRoot, teamPeer], [baseProj], [], [], {
      visualMode: "swimlane",
      scope: "focused",
      focusedRootId: "c_root",
    });
    const chiefLane = chiefSw.swimlanes.find((l) => l.run?.id === "c_root")!;
    expect(chiefLane.roleLabel).toBe("TEAM LEAD");
    expect(chiefLane.sandboxLabel).toBe("shared-wt");
    expect(buildTurnChips(chiefRoot)[0].label).toBe("T1 拆解");
  });

  it("separates running (animated blue) from done (static green) edges across DAG and swimlane modes", () => {
    const root = mkRun("run_lead", {
      depth: 0,
      status: "running",
      turns: [
        {
          seq: 1,
          prompt: "Lead goal",
          created_by: "human",
          created_at: "2026-12-30T10:00:00Z",
        },
      ],
    });
    const activeWorker = mkRun("run_active", {
      parent_run_id: "run_lead",
      depth: 1,
      status: "running",
      turns: [
        {
          seq: 1,
          prompt: "Active worker",
          created_by: "run_lead",
          created_at: "2026-12-30T10:01:00Z",
        },
      ],
    });
    const doneWorker = mkRun("run_done", {
      parent_run_id: "run_lead",
      depth: 1,
      status: "done",
      turns: [
        {
          seq: 1,
          prompt: "Completed worker",
          created_by: "run_lead",
          created_at: "2026-12-30T10:01:00Z",
          finished_at: "2026-12-30T10:05:00Z",
        },
      ],
    });

    const dag = buildTopologyGraph(
      [root, activeWorker, doneWorker],
      [baseProj],
      [],
      [],
      { visualMode: "dag", scope: "focused", focusedRootId: "run_lead" },
    );
    const activeDagEdge = dag.edges.find(
      (e) => e.fromId === "run_lead" && e.toId === "run_active",
    )!;
    const doneDagEdge = dag.edges.find(
      (e) => e.fromId === "run_lead" && e.toId === "run_done",
    )!;
    expect(activeDagEdge.tone).toBe("blue");
    expect(activeDagEdge.animated).toBe(true);
    expect(doneDagEdge.tone).toBe("green");
    expect(doneDagEdge.animated).toBe(false);

    const sw = buildTopologyGraph(
      [root, activeWorker, doneWorker],
      [baseProj],
      [],
      [],
      { visualMode: "swimlane", scope: "focused", focusedRootId: "run_lead" },
    );
    const activeSwEdge = sw.edges.find(
      (e) => e.toId === "turn:run_active:1",
    )!;
    const doneSwEdge = sw.edges.find((e) => e.toId === "turn:run_done:1")!;
    expect(activeSwEdge.tone).toBe("blue");
    expect(activeSwEdge.animated).toBe(true);
    expect(doneSwEdge.tone).toBe("green");
    expect(doneSwEdge.animated).toBe(false);
  });

  it("keeps cross-repo children in root project cluster, tags child nodes with target repo, and supports searching target repo name", () => {
    const cfProj: Project = {
      ...baseProj,
      id: "p_cf",
      name: "cloudflare-page",
      path: "/tmp/cloudflare-page",
    };
    const root = mkRun("run_root_x", {
      project_id: baseProj.id,
      depth: 0,
      status: "idle",
      goal: "Coordinate site update",
    });
    const crossChild = mkRun("run_child_cf", {
      project_id: cfProj.id,
      parent_run_id: root.id,
      depth: 1,
      label: "page-updater",
      status: "running",
    });

    // Filtering by root project keeps the entire family including cross-repo child
    const rootScoped = buildTopologyGraph(
      [root, crossChild],
      [baseProj, cfProj],
      [],
      [],
      { visualMode: "dag", scope: "all", projectId: baseProj.id },
    );
    expect(rootScoped.clusters.map((c) => c.id)).toEqual([root.id]);
    const peerNode = rootScoped.nodes.find((n) => n.id === crossChild.id)!;
    expect(peerNode).toBeTruthy();
    expect(peerNode.projectName).toBe("cloudflare-page");

    // Filtering by target project produces zero ghost clusters
    const targetScoped = buildTopologyGraph(
      [root, crossChild],
      [baseProj, cfProj],
      [],
      [],
      { visualMode: "dag", scope: "all", projectId: cfProj.id },
    );
    expect(targetScoped.clusters).toHaveLength(0);

    // Searching target project name surfaces the initiating root family
    const searched = buildTopologyGraph(
      [root, crossChild],
      [baseProj, cfProj],
      [],
      [],
      { visualMode: "dag", scope: "all", searchQuery: "cloudflare-page" },
    );
    expect(searched.clusters.map((c) => c.id)).toEqual([root.id]);
  });
});
