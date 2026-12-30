import { describe, expect, it } from "vitest";

import type { Approval, Post, Run, RunTurn, TeamTask } from "../types";
import { deriveTurnOrchestration } from "./turn-orchestration";

const T0 = "2026-12-30T10:00:00.000Z";
const at = (secOffset: number) =>
  new Date(Date.parse(T0) + secOffset * 1000).toISOString();

function makeRun(overrides: Partial<Run> & { id: string }): Run {
  return {
    project_id: "proj_1",
    depth: 0,
    mode: "swarm",
    goal: "mission",
    status: "done",
    priority: 50,
    cost_usd: 0,
    input_tokens: 0,
    output_tokens: 0,
    duration_ms: 0,
    created_by: "human",
    created_at: T0,
    updated_at: T0,
    ...overrides,
  };
}

function makeTurn(overrides: Partial<RunTurn> & { seq: number }): RunTurn {
  return {
    prompt: "prompt",
    created_by: "human",
    created_at: T0,
    ...overrides,
  };
}

function makeTask(overrides: Partial<TeamTask> & { id: string }): TeamTask {
  return {
    root_run_id: "run_root",
    project_id: "proj_1",
    title: "task",
    status: "done",
    priority: 50,
    created_by: "run_root",
    created_at: T0,
    updated_at: T0,
    ...overrides,
  };
}

function makePost(overrides: Partial<Post> & { seq: number }): Post {
  return {
    root_run_id: "run_root",
    channel: "team:run_root",
    from_run: "peer_1",
    kind: "finding",
    body: "finding",
    created_at: T0,
    ...overrides,
  };
}

function makeApproval(overrides: Partial<Approval> & { id: string }): Approval {
  return {
    project_id: "proj_1",
    run_id: "run_root",
    category: "host_exec",
    title: "deploy",
    context: "deploy to cloudflare",
    exec_cmd: "npx wrangler deploy",
    status: "approved",
    created_at: T0,
    ...overrides,
  };
}

describe("deriveTurnOrchestration", () => {
  it("reports gateway direct answer with 0 workers when no workers or host exec occurred in window", () => {
    const root = makeRun({ id: "run_root", mode: "swarm" });
    const workers = [1, 2, 3].map((i) =>
      makeRun({
        id: `w${i}`,
        parent_run_id: "run_root",
        depth: 1,
        label: `peer-${i}`,
        created_at: at(0),
        turns: [
          makeTurn({ seq: 1, created_at: at(1), finished_at: at(60) }),
        ],
      }),
    );
    const turns: RunTurn[] = [
      makeTurn({ seq: 1, created_at: at(0), finished_at: at(5) }),
      makeTurn({
        seq: 2,
        created_by: "team-quiesced",
        created_at: at(65),
        finished_at: at(75),
      }),
      makeTurn({
        seq: 3,
        created_by: "human",
        prompt: "总结一下第二点",
        created_at: at(300),
        finished_at: at(310),
        output: "第二点核心结论如下...",
      }),
    ];

    const summary = deriveTurnOrchestration({
      curRun: root,
      turn: turns[2],
      turnIndex: 2,
      turns,
      childRuns: workers,
      teamTasks: [],
      teamPosts: [],
      approvals: [],
    });

    expect(summary.headline).toBe("入口直答 · 0 工蜂");
    expect(summary.badge).toBe("入口直答");
    expect(summary.workerCount).toBe(0);
    expect(summary.totalWorkers).toBe(3);
    expect(summary.hostExecCount).toBe(0);
    expect(summary.peers).toEqual([]);
    expect(summary.relation).toBe("gateway-direct");
  });

  it("attributes /cf-page steer turn to 0 workers + host exec without leaking wave-1 workers", () => {
    const root = makeRun({ id: "run_root", mode: "swarm" });
    const workers = [1, 2, 3, 4, 5].map((i) =>
      makeRun({
        id: `w${i}`,
        parent_run_id: "run_root",
        depth: 1,
        label: `peer-${i}`,
        created_at: at(2),
        turns: [makeTurn({ seq: 1, created_at: at(2), finished_at: at(120) })],
      }),
    );
    const turns: RunTurn[] = [
      makeTurn({ seq: 1, created_at: at(0), finished_at: at(10) }),
      makeTurn({
        seq: 2,
        created_by: "team-quiesced",
        created_at: at(125),
        finished_at: at(140),
      }),
      makeTurn({
        seq: 5,
        created_by: "human",
        prompt: "/cf-page",
        created_at: at(600),
        finished_at: at(645),
        output: "已发布至 Cloudflare Workers",
      }),
    ];
    const approvals: Approval[] = [
      makeApproval({
        id: "apr_old",
        created_at: at(30),
        exec_cmd: "ls",
      }),
      makeApproval({
        id: "apr_deploy",
        created_at: at(610),
        exec_cmd: "npx wrangler deploy",
        status: "approved",
      }),
    ];

    const summary = deriveTurnOrchestration({
      curRun: root,
      turn: turns[2],
      turnIndex: 2,
      turns,
      childRuns: workers,
      teamTasks: [],
      teamPosts: [],
      approvals,
    });

    expect(summary.headline).toBe(
      "入口直办 · 0 工蜂 · 宿主执行 1 次（Gateway → Host Exec）",
    );
    expect(summary.workerCount).toBe(0);
    expect(summary.totalWorkers).toBe(5);
    expect(summary.hostExecCount).toBe(1);
    expect(summary.peers).toEqual([]);
    expect(summary.relation).toBe("gateway-host-exec");

    // Also distinguishes approved vs rejected host execs
    const withRejected = deriveTurnOrchestration({
      curRun: root,
      turn: turns[2],
      turnIndex: 2,
      turns,
      childRuns: workers,
      teamTasks: [],
      teamPosts: [],
      approvals: [
        ...approvals,
        makeApproval({
          id: "apr_rej",
          created_at: at(620),
          exec_cmd: "git push",
          status: "rejected",
        }),
      ],
    });
    expect(withRejected.hostExecCount).toBe(2);
    expect(withRejected.headline).toContain("1 放行 / 1 拦截");
  });

  it("attributes initial swarm dispatch to 5 spawned workers with DAG dependencies", () => {
    const root = makeRun({ id: "run_root", mode: "swarm" });
    const workers = [1, 2, 3, 4, 5].map((i) =>
      makeRun({
        id: `w${i}`,
        parent_run_id: "run_root",
        depth: 1,
        label: `peer-${i}`,
        created_at: at(3),
      }),
    );
    const turns = [makeTurn({ seq: 1, created_at: at(0), finished_at: at(8) })];
    const tasks = [
      makeTask({ id: "t1", created_at: at(3), updated_at: at(3) }),
      makeTask({
        id: "t2",
        blocked_by: ["t1"],
        created_at: at(4),
        updated_at: at(4),
      }),
      makeTask({
        id: "t3",
        blocked_by: ["t1", "t2"],
        created_at: at(5),
        updated_at: at(5),
      }),
    ];

    const summary = deriveTurnOrchestration({
      curRun: root,
      turn: turns[0],
      turnIndex: 0,
      turns,
      childRuns: workers,
      teamTasks: tasks,
      teamPosts: [],
      approvals: [],
    });

    expect(summary.headline).toBe(
      "无组长蜂群 · 本轮派发 5 工蜂（平级并行 · 3 任务 / 3 依赖）",
    );
    expect(summary.workerCount).toBe(5);
    expect(summary.totalWorkers).toBe(5);
    expect(summary.peers.map((p) => p.label)).toEqual([
      "peer-1",
      "peer-2",
      "peer-3",
      "peer-4",
      "peer-5",
    ]);
    expect(summary.relation).toBe("swarm-dispatch");
  });

  it("detects post-quiesce targeted wake of 2/5 hot workers", () => {
    const root = makeRun({ id: "run_root", mode: "swarm" });
    const workers = [1, 2, 3, 4, 5].map((i) =>
      makeRun({
        id: `w${i}`,
        parent_run_id: "run_root",
        depth: 1,
        label: `peer-${i}`,
        created_at: at(2),
        turns:
          i === 2 || i === 4
            ? [
                makeTurn({ seq: 1, created_at: at(2), finished_at: at(90) }),
                makeTurn({
                  seq: 2,
                  created_by: "followup-wave",
                  created_at: at(405),
                  finished_at: at(460),
                }),
              ]
            : [makeTurn({ seq: 1, created_at: at(2), finished_at: at(90) })],
      }),
    );
    const turns = [
      makeTurn({ seq: 1, created_at: at(0), finished_at: at(8) }),
      makeTurn({
        seq: 2,
        created_by: "team-quiesced",
        created_at: at(100),
        finished_at: at(115),
      }),
      makeTurn({
        seq: 3,
        created_by: "human",
        prompt: "复核边界条件",
        created_at: at(400),
        finished_at: at(410),
      }),
    ];

    const summary = deriveTurnOrchestration({
      curRun: root,
      turn: turns[2],
      turnIndex: 2,
      turns,
      childRuns: workers,
      teamTasks: [],
      teamPosts: [],
      approvals: [],
    });

    expect(summary.headline).toBe("无组长蜂群 · 定向唤醒 2/5 热工蜂");
    expect(summary.workerCount).toBe(2);
    expect(summary.totalWorkers).toBe(5);
    expect(summary.peers.map((p) => p.label)).toEqual(["peer-2", "peer-4"]);
    expect(summary.relation).toBe("swarm-wake");
  });

  it("attributes team-quiesced summary with 5/5 workers, DAG dependencies, and critique/rebuttal count", () => {
    const root = makeRun({ id: "run_root", mode: "swarm" });
    const workers = [1, 2, 3, 4, 5].map((i) =>
      makeRun({
        id: `w${i}`,
        parent_run_id: "run_root",
        depth: 1,
        label: `peer-${i}`,
        created_at: at(2),
        turns: [
          makeTurn({ seq: 1, created_at: at(2), finished_at: at(100 + i) }),
        ],
      }),
    );
    const turns = [
      makeTurn({ seq: 1, created_at: at(0), finished_at: at(6) }),
      makeTurn({
        seq: 2,
        created_by: "team-quiesced",
        created_at: at(110),
        finished_at: at(125),
      }),
    ];
    const tasks = [
      makeTask({ id: "t1", created_at: at(3), updated_at: at(50) }),
      makeTask({
        id: "t2",
        blocked_by: ["t1"],
        created_at: at(3),
        updated_at: at(95),
      }),
    ];
    const posts = [
      makePost({ seq: 1, from_run: "w1", kind: "finding", created_at: at(40) }),
      makePost({ seq: 2, from_run: "w2", kind: "critique", created_at: at(60) }),
      makePost({ seq: 3, from_run: "w1", kind: "rebuttal", created_at: at(70) }),
    ];

    const summary = deriveTurnOrchestration({
      curRun: root,
      turn: turns[1],
      turnIndex: 1,
      turns,
      childRuns: workers,
      teamTasks: tasks,
      teamPosts: posts,
      approvals: [],
    });

    expect(summary.headline).toBe(
      "无组长蜂群 · 5/5 工蜂参与（平级并行 · 2 任务 / 1 依赖 · 2 次交叉质询）→ Gateway 静默收口",
    );
    expect(summary.workerCount).toBe(5);
    expect(summary.totalWorkers).toBe(5);
    expect(summary.peers).toHaveLength(5);
    expect(summary.relation).toBe("swarm-quiesced");
  });

  it("isolates second team-quiesced wave after blackboard followup to only active wave-2 workers", () => {
    const root = makeRun({ id: "run_root", mode: "swarm" });
    const workers = [1, 2, 3, 4, 5].map((i) =>
      makeRun({
        id: `w${i}`,
        parent_run_id: "run_root",
        depth: 1,
        label: `peer-${i}`,
        created_at: at(2),
        turns:
          i === 1 || i === 3
            ? [
                makeTurn({ seq: 1, created_at: at(2), finished_at: at(90) }),
                makeTurn({
                  seq: 2,
                  created_by: "followup-wave",
                  created_at: at(305),
                  finished_at: at(360),
                }),
              ]
            : [makeTurn({ seq: 1, created_at: at(2), finished_at: at(90) })],
      }),
    );
    const turns = [
      makeTurn({ seq: 1, created_at: at(0), finished_at: at(6) }),
      makeTurn({
        seq: 2,
        created_by: "team-quiesced",
        created_at: at(100),
        finished_at: at(115),
      }),
      makeTurn({
        seq: 3,
        created_by: "team-quiesced",
        created_at: at(370),
        finished_at: at(385),
      }),
    ];

    const wave2 = deriveTurnOrchestration({
      curRun: root,
      turn: turns[2],
      turnIndex: 2,
      turns,
      childRuns: workers,
      teamTasks: [],
      teamPosts: [],
      approvals: [],
    });

    expect(wave2.workerCount).toBe(2);
    expect(wave2.totalWorkers).toBe(5);
    expect(wave2.peers.map((p) => p.label)).toEqual(["peer-1", "peer-3"]);
    expect(wave2.headline).toBe(
      "无组长蜂群 · 2/5 工蜂参与（平级并行）→ Gateway 静默收口",
    );
  });

  it("formats team mode orchestration for dispatch, quiesced, and lead direct turns", () => {
    const lead = makeRun({ id: "run_lead", mode: "team" });
    const teammates = [1, 2, 3].map((i) =>
      makeRun({
        id: `m${i}`,
        parent_run_id: "run_lead",
        depth: 1,
        mode: "solo",
        label: `dev-${i}`,
        created_at: at(4),
        turns: [makeTurn({ seq: 1, created_at: at(4), finished_at: at(80) })],
      }),
    );
    const turns = [
      makeTurn({ seq: 1, created_at: at(0), finished_at: at(10) }),
      makeTurn({
        seq: 2,
        created_by: "team-quiesced",
        created_at: at(90),
        finished_at: at(100),
      }),
      makeTurn({
        seq: 3,
        created_by: "human",
        created_at: at(300),
        finished_at: at(305),
      }),
    ];

    const dispatch = deriveTurnOrchestration({
      curRun: lead,
      turn: turns[0],
      turnIndex: 0,
      turns,
      childRuns: teammates,
      teamTasks: [],
      teamPosts: [],
      approvals: [],
    });
    expect(dispatch.headline).toBe("组长编排 · 本轮派发 3 队友（Lead → 队友）");
    expect(dispatch.relation).toBe("team-dispatch");

    const quiesced = deriveTurnOrchestration({
      curRun: lead,
      turn: turns[1],
      turnIndex: 1,
      turns,
      childRuns: teammates,
      teamTasks: [],
      teamPosts: [],
      approvals: [],
    });
    expect(quiesced.headline).toBe(
      "组长编排 · 3/3 队友参与（Lead → 队友 → Lead 收口）",
    );
    expect(quiesced.relation).toBe("team-quiesced");

    const direct = deriveTurnOrchestration({
      curRun: lead,
      turn: turns[2],
      turnIndex: 2,
      turns,
      childRuns: teammates,
      teamTasks: [],
      teamPosts: [],
      approvals: [],
    });
    expect(direct.headline).toBe("组长直答 · 0 队友");
    expect(direct.relation).toBe("lead-direct");
  });

  it("formats child worker and team member perspective with sibling count and claimed tasks", () => {
    const swarmRoot = makeRun({ id: "run_root", mode: "swarm" });
    const peers = [1, 2, 3, 4, 5].map((i) =>
      makeRun({
        id: `w${i}`,
        parent_run_id: "run_root",
        depth: 1,
        mode: "solo",
        label: `peer-${i}`,
      }),
    );
    const swarmTasks = [
      makeTask({ id: "t1", owner_run_id: "w2" }),
      makeTask({ id: "t2", owner_run_id: "w2" }),
      makeTask({ id: "t3", owner_run_id: "w3" }),
    ];

    const workerSummary = deriveTurnOrchestration({
      curRun: peers[1],
      turn: makeTurn({ seq: 1 }),
      turnIndex: 0,
      turns: [makeTurn({ seq: 1 })],
      childRuns: [],
      teamTasks: swarmTasks,
      teamPosts: [],
      approvals: [],
      allFamilyRuns: [swarmRoot, ...peers],
    });

    expect(workerSummary.headline).toBe(
      "平级工蜂 · peer-2（与 4 名同伴共享黑板 · 认领 2 任务）",
    );
    expect(workerSummary.workerCount).toBe(1);
    expect(workerSummary.totalWorkers).toBe(5);
    expect(workerSummary.peers).toHaveLength(4);
    expect(workerSummary.relation).toBe("swarm-peer");

    const teamRoot = makeRun({ id: "run_team", mode: "team" });
    const memberA = makeRun({
      id: "m1",
      parent_run_id: "run_team",
      depth: 1,
      mode: "solo",
      label: "reviewer",
    });
    const memberB = makeRun({
      id: "m2",
      parent_run_id: "run_team",
      depth: 1,
      mode: "solo",
      label: "builder",
    });

    const memberSummary = deriveTurnOrchestration({
      curRun: memberA,
      turn: makeTurn({ seq: 1 }),
      turnIndex: 0,
      turns: [makeTurn({ seq: 1 })],
      childRuns: [],
      teamTasks: [makeTask({ id: "mt1", owner_run_id: "m1" })],
      teamPosts: [],
      approvals: [],
      allFamilyRuns: [teamRoot, memberA, memberB],
    });

    expect(memberSummary.headline).toBe(
      "团队成员 · reviewer（直属组长 · 同队 1 名同伴 · 认领 1 任务）",
    );
    expect(memberSummary.relation).toBe("team-member");
  });
});
