import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import type { Approval, Post, Run, RunTurn, TeamTask } from "../shared/contracts";

const orchestrationUrl = new URL("../shared/turn-orchestration.ts", import.meta.url).href;
const { deriveTurnOrchestration } = (await import(
  orchestrationUrl
)) as typeof import("../shared/turn-orchestration");

const ROOT = join(dirname(fileURLToPath(import.meta.url)), "..");
const T0 = "2026-12-30T10:00:00.000Z";
const at = (secOffset: number) => new Date(Date.parse(T0) + secOffset * 1000).toISOString();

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
    from_run: "w1",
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
    context: "deploy",
    exec_cmd: "npx wrangler deploy",
    status: "approved",
    created_at: T0,
    ...overrides,
  };
}

test("paseo turn-orchestration attributes direct answer, /cf-page host exec, dispatch, wake, quiesced, team, and child views identically to web", () => {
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
              makeTurn({ seq: 2, created_by: "followup-wave", created_at: at(305), finished_at: at(340) }),
            ]
          : [makeTurn({ seq: 1, created_at: at(2), finished_at: at(90) })],
    }),
  );

  const turns: RunTurn[] = [
    makeTurn({ seq: 1, created_at: at(0), finished_at: at(8) }),
    makeTurn({ seq: 2, created_by: "team-quiesced", created_at: at(100), finished_at: at(115) }),
    makeTurn({ seq: 3, created_by: "human", created_at: at(300), finished_at: at(310) }),
    makeTurn({ seq: 4, created_by: "human", prompt: "/cf-page", created_at: at(600), finished_at: at(630) }),
    makeTurn({ seq: 5, created_by: "human", prompt: "解释一下", created_at: at(900), finished_at: at(905) }),
  ];

  const tasks = [
    makeTask({ id: "t1", owner_run_id: "w2", created_at: at(3), updated_at: at(60) }),
    makeTask({ id: "t2", owner_run_id: "w2", blocked_by: ["t1"], created_at: at(3), updated_at: at(85) }),
  ];
  const posts = [
    makePost({ seq: 1, from_run: "w1", kind: "critique", created_at: at(50) }),
    makePost({ seq: 2, from_run: "w2", kind: "rebuttal", created_at: at(55) }),
  ];
  const approvals = [
    makeApproval({ id: "apr_1", created_at: at(610), exec_cmd: "npx wrangler deploy", status: "approved" }),
  ];

  const t1 = deriveTurnOrchestration({
    curRun: root,
    turn: turns[0],
    turnIndex: 0,
    turns,
    childRuns: workers,
    teamTasks: tasks,
    teamPosts: posts,
    approvals,
  });
  assert.equal(t1.headline, "无组长蜂群 · 本轮派发 5 工蜂（平级并行 · 2 任务 / 1 依赖）");
  assert.equal(t1.workerCount, 5);

  const t2 = deriveTurnOrchestration({
    curRun: root,
    turn: turns[1],
    turnIndex: 1,
    turns,
    childRuns: workers,
    teamTasks: tasks,
    teamPosts: posts,
    approvals,
  });
  assert.equal(
    t2.headline,
    "无组长蜂群 · 5/5 工蜂参与（平级并行 · 2 任务 / 1 依赖 · 2 次交叉质询）→ Gateway 静默收口",
  );
  assert.equal(t2.workerCount, 5);

  const t3 = deriveTurnOrchestration({
    curRun: root,
    turn: turns[2],
    turnIndex: 2,
    turns,
    childRuns: workers,
    teamTasks: tasks,
    teamPosts: posts,
    approvals,
  });
  assert.equal(t3.headline, "无组长蜂群 · 定向唤醒 2/5 热工蜂");
  assert.deepEqual(
    t3.peers.map((p) => p.label),
    ["peer-2", "peer-4"],
  );

  const t4 = deriveTurnOrchestration({
    curRun: root,
    turn: turns[3],
    turnIndex: 3,
    turns,
    childRuns: workers,
    teamTasks: tasks,
    teamPosts: posts,
    approvals,
  });
  assert.equal(t4.headline, "入口直办 · 0 工蜂 · 宿主执行 1 次（Gateway → Host Exec）");
  assert.equal(t4.workerCount, 0);
  assert.equal(t4.hostExecCount, 1);

  const t5 = deriveTurnOrchestration({
    curRun: root,
    turn: turns[4],
    turnIndex: 4,
    turns,
    childRuns: workers,
    teamTasks: tasks,
    teamPosts: posts,
    approvals,
  });
  assert.equal(t5.headline, "入口直答 · 0 工蜂");
  assert.equal(t5.workerCount, 0);
  assert.equal(t5.hostExecCount, 0);

  // Team mode
  const teamRoot = makeRun({ id: "run_team", mode: "team" });
  const teamMembers = [1, 2, 3].map((i) =>
    makeRun({ id: `tm${i}`, parent_run_id: "run_team", depth: 1, mode: "solo", label: `dev-${i}`, created_at: at(3) }),
  );
  const teamTurn = makeTurn({ seq: 1, created_at: at(0), finished_at: at(10) });
  const teamSummary = deriveTurnOrchestration({
    curRun: teamRoot,
    turn: teamTurn,
    turnIndex: 0,
    turns: [teamTurn],
    childRuns: teamMembers,
    teamTasks: [],
    teamPosts: [],
    approvals: [],
  });
  assert.equal(teamSummary.headline, "组长编排 · 本轮派发 3 队友（Lead → 队友）");

  // Child worker perspective
  const childSummary = deriveTurnOrchestration({
    curRun: workers[1],
    turn: makeTurn({ seq: 1 }),
    turnIndex: 0,
    turns: [makeTurn({ seq: 1 })],
    childRuns: [],
    teamTasks: tasks,
    teamPosts: posts,
    approvals: [],
    allFamilyRuns: [root, ...workers],
  });
  assert.equal(childSummary.headline, "平级工蜂 · peer-2（与 4 名同伴共享黑板 · 认领 2 任务）");

  // Static check: run-detail surfaces 本轮编排 on both conclusion card and turn cards
  const runDetailSrc = readFileSync(join(ROOT, "client", "run-detail.tsx"), "utf8");
  assert.match(runDetailSrc, /本轮编排/);
  assert.match(runDetailSrc, /OrchestrationFactRow/);
});
