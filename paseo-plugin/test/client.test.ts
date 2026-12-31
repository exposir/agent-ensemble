import assert from "node:assert/strict";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join, relative, resolve, sep } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import ts from "typescript";
import type { Approval, OverviewData, Project, Run } from "../shared/contracts";

const helpersUrl = new URL("../shared/helpers.ts", import.meta.url).href;
const helpers = (await import(helpersUrl)) as typeof import("../shared/helpers");
const markdownUrl = new URL("../shared/markdown.ts", import.meta.url).href;
const markdown = (await import(markdownUrl)) as typeof import("../shared/markdown");
const contractsUrl = new URL("../shared/contracts.ts", import.meta.url).href;
const contracts = (await import(contractsUrl)) as typeof import("../shared/contracts");

const {
  buildSwarmWakeOptions,
  clearRememberedNewRunGoalDraft,
  clearRememberedSteerDraft,
  extractCleanTurnPrompt,
  extractConclusionMeta,
  extractLatestWavePosts,
  extractRunConclusion,
  formatConsoleActivitySummary,
  formatDurationShort,
  formatMemberDisplayName,
  formatRelativeTime,
  formatRunDisplayTitle,
  formatTokensCompact,
  formatTurnTitle,
  formatUsd,
  getRememberedConsolePrefs,
  getRememberedDetailSection,
  getRememberedNewRunFormPrefs,
  getRememberedSteerDraft,
  getRememberedSteerDraftCount,
  getRememberedSwarmDeliverPrefs,
  getRememberedWorkspaceShowGlobal,
  getSwarmDeliverLabel,
  groupRunFamilies,
  isActiveStatus,
  isExecutingStatus,
  isGenericSwarmLabel,
  isQueuedStatus,
  isSwarmDeliverSettled,
  isTerminalStatus,
  matchProjectByDirectory,
  normalizeDetailSection,
  normalizeNewRunAgent,
  normalizeNewRunMode,
  normalizeNewRunModel,
  normalizeNewRunSandbox,
  normalizeNewRunWorkers,
  normalizePath,
  normalizeProjectFilter,
  normalizeRunListScope,
  normalizeSwarmDeliver,
  normalizeSwarmWakeWorkers,
  rememberConsoleListScope,
  rememberConsoleProjectFilter,
  rememberConsoleSelectedRunId,
  rememberDetailSection,
  rememberNewRunFormPrefs,
  rememberSteerDraft,
  rememberSwarmDeliver,
  rememberSwarmWakeWorkers,
  rememberWorkspaceShowGlobal,
  resetAllRememberedUiPrefs,
  resetIncompatibleModel,
  resetRememberedSwarmDeliverPrefs,
  resolveComposerPillDisplay,
  resolveEffectiveSwarmDeliver,
  resolveFamilyStatus,
  resolveSidebarTrailingBadge,
  runDisplayAgent,
  runDisplayModel,
  sortProjectsByActivity,
  sortTasksForProgress,
  stripSwarmGoalBoilerplate,
  summarizeMemberProgress,
  summarizeProjectActivity,
  summarizeTaskProgress,
} = helpers;

function makeRun(input: Partial<Run> & { id: string }): Run {
  const base: Run = {
    id: input.id,
    project_id: "proj-1",
    depth: 0,
    goal: "",
    status: "running",
    priority: 50,
    cost_usd: 0,
    input_tokens: 0,
    output_tokens: 0,
    duration_ms: 0,
    created_by: "human",
    created_at: "2026-12-28T00:00:00.000Z",
    updated_at: "2026-12-28T00:00:00.000Z",
  };
  return { ...base, ...input };
}

function makeProject(input: Partial<Project> & { id: string; name: string; path: string }): Project {
  const base: Project = {
    id: input.id,
    name: input.name,
    path: input.path,
    default_agent: "claude",
    default_model: "group/deepseek1214",
    sandbox_mode: "worktree",
    max_parallel: 4,
    max_depth: 3,
    max_budget_usd: 0,
    budget_used_usd: 0,
  };
  return { ...base, ...input };
}

function makeApproval(input: Partial<Approval> & { id: string; title: string; status: string }): Approval {
  const base: Approval = {
    id: input.id,
    title: input.title,
    status: input.status,
    category: "",
    context: "",
    created_at: "2026-12-28T00:00:00.000Z",
  };
  return { ...base, ...input };
}

function makeOverview(input: Partial<OverviewData> = {}): OverviewData {
  return {
    approval_mode: "auto",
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
      archived_runs: 0,
      total_spend_usd: 0,
    },
    projects: [],
    runs: [],
    archived_runs: [],
    approvals: [],
    posts: [],
    tasks: [],
    live_headlines: {},
    ...input,
  };
}

test("matchProjectByDirectory matches exact and nested workspace paths with longest prefix", () => {
  const repo = makeProject({ id: "p-repo", name: "repo", path: "/Users/dev/repo" });
  const worktrees = makeProject({ id: "p-wt", name: "worktrees", path: "/Users/dev/repo/worktrees" });
  const other = makeProject({ id: "p-other", name: "other", path: "/Users/dev/other" });
  const projects = [repo, worktrees, other];

  assert.equal(matchProjectByDirectory(projects, "/Users/dev/repo")?.id, "p-repo");
  assert.equal(matchProjectByDirectory(projects, "/Users/dev/repo/")?.id, "p-repo");
  assert.equal(matchProjectByDirectory(projects, "/Users/dev/repo/sub/dir")?.id, "p-repo");
  assert.equal(matchProjectByDirectory(projects, "/Users/dev/repo/worktrees/feature-x")?.id, "p-wt");
  assert.equal(matchProjectByDirectory(projects, "/Users/dev/repository"), null);
  assert.equal(matchProjectByDirectory(projects, "/Users/dev/unknown"), null);
  assert.equal(matchProjectByDirectory(projects, undefined), null);
  assert.equal(matchProjectByDirectory(projects, ""), null);
  assert.equal(matchProjectByDirectory([], "/Users/dev/repo"), null);
});

test("matchProjectByDirectory normalizes backslashes and trailing slashes", () => {
  const win = makeProject({ id: "p-win", name: "win", path: "C:\\dev\\repo\\" });
  assert.equal(matchProjectByDirectory([win], "C:\\dev\\repo\\sub")?.id, "p-win");
  assert.equal(matchProjectByDirectory([win], "C:/dev/repo/sub")?.id, "p-win");
  assert.equal(matchProjectByDirectory([win], "C:/dev/other"), null);
});

test("groupRunFamilies groups root and children with totals and settled state", () => {
  const root = makeRun({
    id: "root-1",
    mode: "swarm",
    label: "蜂群A",
    status: "running",
    cost_usd: 1,
    input_tokens: 1000,
    output_tokens: 500,
    updated_at: "2026-12-28T02:00:00.000Z",
  });
  const childB = makeRun({
    id: "child-b",
    parent_run_id: "root-1",
    depth: 1,
    label: "B",
    status: "pending",
    cost_usd: 2,
    input_tokens: 200,
    output_tokens: 100,
  });
  const childA = makeRun({
    id: "child-a",
    parent_run_id: "root-1",
    depth: 1,
    label: "A",
    status: "done",
    cost_usd: 0.5,
    input_tokens: 50,
    output_tokens: 50,
  });

  const groups = groupRunFamilies([root, childB, childA]);
  assert.equal(groups.length, 1);
  const group = groups[0];
  assert.equal(group.root.id, "root-1");
  assert.deepEqual(
    group.children.map((c) => c.id),
    ["child-a", "child-b"],
  );
  assert.equal(group.activeCount, 2);
  assert.equal(group.totalCostUsd, 3.5);
  assert.equal(group.totalTokens, 1900);
  assert.equal(group.settled, false);
});

test("groupRunFamilies marks family settled only when every member is terminal", () => {
  const root = makeRun({ id: "root-1", status: "done", updated_at: "2026-12-28T01:00:00.000Z" });
  const doneChild = makeRun({ id: "child-1", parent_run_id: "root-1", depth: 1, status: "done" });
  assert.equal(groupRunFamilies([root, doneChild])[0].settled, true);

  const runningChild = makeRun({ id: "child-2", parent_run_id: "root-1", depth: 1, status: "running" });
  assert.equal(groupRunFamilies([root, runningChild])[0].settled, false);
});

test("groupRunFamilies filters by project and sorts active families first then by recency", () => {
  const activeOld = makeRun({ id: "r-active-old", status: "running", updated_at: "2026-12-28T01:00:00.000Z" });
  const idleNew = makeRun({ id: "r-idle-new", status: "done", updated_at: "2026-12-28T05:00:00.000Z" });
  const idleOlder = makeRun({ id: "r-idle-old", status: "failed", updated_at: "2026-12-28T02:00:00.000Z" });
  const otherProject = makeRun({ id: "r-other", project_id: "proj-2", status: "running" });

  const all = groupRunFamilies([activeOld, idleNew, idleOlder, otherProject]);
  assert.deepEqual(
    all.map((g) => g.root.id),
    ["r-active-old", "r-other", "r-idle-new", "r-idle-old"],
  );

  const filtered = groupRunFamilies([activeOld, idleNew, idleOlder, otherProject], "proj-1");
  assert.deepEqual(
    filtered.map((g) => g.root.id),
    ["r-active-old", "r-idle-new", "r-idle-old"],
  );
});

test("groupRunFamilies promotes a child whose parent is absent to its own family", () => {
  const orphan = makeRun({ id: "orphan", parent_run_id: "missing-root", depth: 1, status: "done" });
  const groups = groupRunFamilies([orphan]);
  assert.equal(groups.length, 1);
  assert.equal(groups[0].root.id, "orphan");
  assert.equal(groups[0].children.length, 0);
});

test("summarizeProjectActivity reports active runs and pending approvals for matched workspace", () => {
  const project = makeProject({ id: "p1", name: "repo", path: "/dev/repo" });
  const overview = makeOverview({
    projects: [project],
    runs: [
      makeRun({ id: "r1", project_id: "p1", status: "running" }),
      makeRun({ id: "r2", project_id: "p1", status: "done" }),
      makeRun({ id: "r3", project_id: "p1", status: "waiting_approval" }),
      makeRun({ id: "r4", project_id: "p2", status: "running" }),
    ],
    approvals: [
      makeApproval({ id: "a1", project_id: "p1", title: "push", status: "pending" }),
      makeApproval({ id: "a2", project_id: "p1", title: "push", status: "approved" }),
      makeApproval({ id: "a3", project_id: "p2", title: "push", status: "pending" }),
    ],
  });

  const hit = summarizeProjectActivity(overview, "/dev/repo/worktree-1");
  assert.equal(hit.project?.id, "p1");
  assert.equal(hit.activeRuns, 2);
  assert.equal(hit.pendingApprovals, 1);

  const miss = summarizeProjectActivity(overview, "/dev/elsewhere");
  assert.equal(miss.project, null);
  assert.equal(miss.activeRuns, 0);
  assert.equal(miss.pendingApprovals, 0);

  const none = summarizeProjectActivity(undefined, "/dev/repo");
  assert.equal(none.project, null);
  assert.equal(none.activeRuns, 0);
  assert.equal(none.pendingApprovals, 0);
});

test("isSwarmDeliverSettled requires swarm mode and every family member terminal", () => {
  const swarmRoot = makeRun({ id: "root", mode: "swarm", status: "done" });
  const doneChild = makeRun({ id: "c1", parent_run_id: "root", depth: 1, status: "done" });
  const runningChild = makeRun({ id: "c2", parent_run_id: "root", depth: 1, status: "running" });

  assert.equal(isSwarmDeliverSettled(swarmRoot, [doneChild]), true);
  assert.equal(isSwarmDeliverSettled(swarmRoot, [doneChild, runningChild]), false);
  assert.equal(isSwarmDeliverSettled(makeRun({ id: "root", mode: "swarm", status: "running" }), [doneChild]), false);
  assert.equal(isSwarmDeliverSettled(makeRun({ id: "root", mode: "team", status: "done" }), [doneChild]), false);
  assert.equal(isSwarmDeliverSettled(makeRun({ id: "root", status: "done" }), []), false);
});

test("getSwarmDeliverLabel reflects deliver mode and settled state", () => {
  assert.equal(getSwarmDeliverLabel("gateway", false), "只读问入口");
  assert.equal(getSwarmDeliverLabel("gateway", true), "问入口/补查");
  assert.equal(getSwarmDeliverLabel("blackboard", false), "投递黑板");
  assert.equal(getSwarmDeliverLabel("blackboard", true), "投递黑板");
});

test("swarm deliver memory normalizes values (0..16 and -1), builds dynamic scale tiers, persists across sessions, and falls back to gateway when 0 workers", () => {
  resetRememberedSwarmDeliverPrefs();
  assert.deepEqual(getRememberedSwarmDeliverPrefs(), { deliver: "gateway", wakeWorkers: 0 });

  assert.equal(normalizeSwarmDeliver("blackboard"), "blackboard");
  assert.equal(normalizeSwarmDeliver("unknown"), "gateway");
  assert.equal(normalizeSwarmWakeWorkers(0), 0);
  assert.equal(normalizeSwarmWakeWorkers(1), 1);
  assert.equal(normalizeSwarmWakeWorkers(2), 2);
  assert.equal(normalizeSwarmWakeWorkers(8), 8);
  assert.equal(normalizeSwarmWakeWorkers(16), 16);
  assert.equal(normalizeSwarmWakeWorkers(-1), -1);
  assert.equal(normalizeSwarmWakeWorkers(17), 0);
  assert.equal(normalizeSwarmWakeWorkers(99), 0);
  assert.equal(normalizeSwarmWakeWorkers(Number.NaN), 0);

  const opts3 = buildSwarmWakeOptions(3);
  assert.deepEqual(
    opts3.map((o) => o.value),
    [0, 1, 2, -1, 4, 5, 6],
  );
  assert.equal(opts3.find((o) => o.value === -1)?.label, "全队 (3人)");
  assert.equal(opts3.find((o) => o.value === 5)?.label, "扩至 5人");

  assert.equal(rememberSwarmDeliver("blackboard"), "blackboard");
  assert.equal(rememberSwarmWakeWorkers(6), 6);
  assert.deepEqual(getRememberedSwarmDeliverPrefs(), { deliver: "blackboard", wakeWorkers: 6 });

  // When a swarm session has >= 1 workers, remembered blackboard applies; with 0 workers it safely falls back to gateway.
  assert.equal(resolveEffectiveSwarmDeliver("blackboard", true), "blackboard");
  assert.equal(resolveEffectiveSwarmDeliver("blackboard", false), "gateway");
  assert.equal(resolveEffectiveSwarmDeliver("gateway", false), "gateway");

  // Invalid inputs are normalized before storing.
  assert.equal(rememberSwarmDeliver("bad" as unknown as "gateway"), "gateway");
  assert.equal(rememberSwarmWakeWorkers(42), 0);
  assert.deepEqual(getRememberedSwarmDeliverPrefs(), { deliver: "gateway", wakeWorkers: 0 });
  resetRememberedSwarmDeliverPrefs();
});

test("resetIncompatibleModel clears models that cannot run on the next agent", () => {
  assert.equal(resetIncompatibleModel("", "group/deepseek1214"), "");
  assert.equal(resetIncompatibleModel("", "claude-sonnet-4-6"), "");
  assert.equal(resetIncompatibleModel("", "gpt-5.4"), "");
  assert.equal(resetIncompatibleModel("agy", "group/deepseek1214"), "");
  assert.equal(resetIncompatibleModel("", "gemini-4-neon-high"), "gemini-4-neon-high");
  assert.equal(resetIncompatibleModel("agy", "gemini-4-neon-high"), "gemini-4-neon-high");

  assert.equal(resetIncompatibleModel("claude", "gemini-4-neon-high"), "");
  assert.equal(resetIncompatibleModel("claude", "gpt-5.4"), "");
  assert.equal(resetIncompatibleModel("claude", "group/deepseek1214"), "group/deepseek1214");
  assert.equal(resetIncompatibleModel("claude", "claude-sonnet-4-6"), "claude-sonnet-4-6");

  assert.equal(resetIncompatibleModel("codex", "gemini-4-neon-high"), "");
  assert.equal(resetIncompatibleModel("codex", "claude-sonnet-4-6"), "");
  assert.equal(resetIncompatibleModel("codex", "gpt-5.4"), "gpt-5.4");

  assert.equal(resetIncompatibleModel("claude", "GEMINI-4-NEON-HIGH"), "");
  assert.equal(resetIncompatibleModel("", "Group/DeepSeek1214"), "");
  assert.equal(resetIncompatibleModel("pi", "gemini-4-neon-high"), "gemini-4-neon-high");
});

test("formatTokensCompact abbreviates token counts", () => {
  assert.equal(formatTokensCompact(0), "0");
  assert.equal(formatTokensCompact(-10), "0");
  assert.equal(formatTokensCompact(Number.NaN), "0");
  assert.equal(formatTokensCompact(999), "999");
  assert.equal(formatTokensCompact(1000), "1.0k");
  assert.equal(formatTokensCompact(1500), "1.5k");
  assert.equal(formatTokensCompact(12_345), "12.3k");
  assert.equal(formatTokensCompact(1_000_000), "1.0M");
  assert.equal(formatTokensCompact(2_345_678), "2.3M");
});

test("formatUsd formats zero, sub-cent, and regular costs", () => {
  assert.equal(formatUsd(0), "$0.00");
  assert.equal(formatUsd(-1), "$0.00");
  assert.equal(formatUsd(Number.NaN), "$0.00");
  assert.equal(formatUsd(0.0012), "$0.0012");
  assert.equal(formatUsd(0.01), "$0.01");
  assert.equal(formatUsd(1.5), "$1.50");
  assert.equal(formatUsd(12.5), "$12.50");
});

test("status helpers classify active, terminal, and idle states", () => {
  for (const status of ["pending", "claimed", "running", "verifying", "waiting_approval"]) {
    assert.equal(isActiveStatus(status), true, status);
  }
  for (const status of ["done", "failed", "cancelled", "idle"]) {
    assert.equal(isActiveStatus(status), false, status);
  }
  for (const status of ["done", "failed", "cancelled"]) {
    assert.equal(isTerminalStatus(status), true, status);
  }
  for (const status of ["pending", "running", "idle", "waiting_approval"]) {
    assert.equal(isTerminalStatus(status), false, status);
  }
});

test("runDisplayAgent and runDisplayModel default to agy/gemini-4-neon-high across depths and honor overrides", () => {
  assert.equal(runDisplayAgent(makeRun({ id: "r", depth: 0 })), "agy");
  assert.equal(runDisplayModel(makeRun({ id: "r", depth: 0 })), "gemini-4-neon-high");
  assert.equal(runDisplayAgent(makeRun({ id: "r", depth: 1 })), "agy");
  assert.equal(runDisplayModel(makeRun({ id: "r", depth: 1 })), "gemini-4-neon-high");
  assert.equal(runDisplayAgent(makeRun({ id: "r", depth: 1, model: "group/deepseek1214" })), "claude");
  assert.equal(runDisplayAgent(makeRun({ id: "r", depth: 0, agent_cli: " codex " })), "codex");
  assert.equal(runDisplayModel(makeRun({ id: "r", depth: 0, model: "  " })), "gemini-4-neon-high");
  assert.equal(runDisplayModel(makeRun({ id: "r", depth: 1, model: "claude-sonnet-4-6" })), "claude-sonnet-4-6");
});

test("normalizePath collapses backslashes and trailing slashes", () => {
  assert.equal(normalizePath(undefined), "");
  assert.equal(normalizePath(null), "");
  assert.equal(normalizePath(""), "");
  assert.equal(normalizePath("/a/b///"), "/a/b");
  assert.equal(normalizePath("C:\\a\\b\\"), "C:/a/b");
});

const TEST_DIR = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(TEST_DIR, "..");
const CLIENT_DIR = join(ROOT, "client");
const SHARED_DIR = join(ROOT, "shared");
const CLIENT_ENTRY = join(ROOT, "index.client.tsx");

function collectSourceFiles(dir: string): string[] {
  const files: string[] = [];
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry);
    if (statSync(full).isDirectory()) files.push(...collectSourceFiles(full));
    else if (/\.(ts|tsx)$/.test(entry)) files.push(full);
  }
  return files;
}

const clientFiles = [CLIENT_ENTRY, ...collectSourceFiles(CLIENT_DIR)];

const DOM_POLLUTION_PATTERN =
  /document\.|window\.|localStorage|navigator\.|<(div|span|p|a|button|input|textarea|select|option|form|label|img|svg|path|canvas|video|audio|ul|ol|li|h[1-6]|table|thead|tbody|tr|td|th|section|article|header|footer|main|nav|aside|pre|code|strong|em|br|hr)[ />]|<\/[a-z]+>|className=|onClick=/;

test("client bundle has zero DOM/HTML pollution", () => {
  assert.ok(clientFiles.length >= 9, "expected client source files to be present");
  const hits: string[] = [];
  for (const file of clientFiles) {
    const lines = readFileSync(file, "utf8").split("\n");
    lines.forEach((line, index) => {
      const match = DOM_POLLUTION_PATTERN.exec(line);
      if (match) hits.push(`${relative(ROOT, file)}:${index + 1}: ${match[0]}`);
    });
  }
  assert.deepEqual(hits, []);
});

const ALLOWED_BARE_IMPORTS = new Set([
  "react",
  "react-native",
  "@tanstack/react-query",
  "zod",
  "@getpaseo/plugin",
  "@getpaseo/plugin/client",
  "@getpaseo/plugin/client/ui",
]);

function extractImportSpecifiers(source: string): string[] {
  const specs: string[] = [];
  const pattern = /\bfrom\s+["']([^"']+)["']|\bimport\s*\(\s*["']([^"']+)["']\s*\)|\bimport\s+["']([^"']+)["']/g;
  let match: RegExpExecArray | null;
  while ((match = pattern.exec(source)) !== null) {
    const spec = match[1] ?? match[2] ?? match[3];
    if (spec) specs.push(spec);
  }
  return specs;
}

test("client bundle imports stay inside allowed RN/shared boundaries", () => {
  const violations: string[] = [];
  for (const file of clientFiles) {
    const source = readFileSync(file, "utf8");
    const rel = relative(ROOT, file);
    for (const spec of extractImportSpecifiers(source)) {
      if (spec.startsWith("node:")) {
        violations.push(`${rel}: node builtin import ${spec}`);
        continue;
      }
      if (spec.includes("server/") || spec.startsWith("../server") || spec.startsWith("./server")) {
        violations.push(`${rel}: server import ${spec}`);
        continue;
      }
      if (spec.startsWith("lucide-react-native") || spec.startsWith("react-native-svg")) {
        violations.push(`${rel}: forbidden UI package ${spec}`);
        continue;
      }
      if (spec.startsWith(".")) {
        const resolved = resolve(dirname(file), spec);
        const inClient = resolved === CLIENT_DIR || resolved.startsWith(CLIENT_DIR + sep);
        const inShared = resolved === SHARED_DIR || resolved.startsWith(SHARED_DIR + sep);
        if (!inClient && !inShared) {
          violations.push(`${rel}: relative import escapes client/shared: ${spec}`);
        }
        continue;
      }
      if (!ALLOWED_BARE_IMPORTS.has(spec)) {
        violations.push(`${rel}: forbidden package import ${spec}`);
      }
    }
  }
  assert.deepEqual(violations, []);
});

test("every Text element sets explicit color and fontSize", () => {
  const problems: string[] = [];
  const textTag = /<Text\b[\s\S]*?>/g;
  for (const file of clientFiles) {
    const source = readFileSync(file, "utf8");
    let match: RegExpExecArray | null;
    while ((match = textTag.exec(source)) !== null) {
      const tag = match[0];
      if (!/\bcolor\s*:/.test(tag) || !/\bfontSize\s*:/.test(tag)) {
        const line = source.slice(0, match.index).split("\n").length;
        problems.push(`${relative(ROOT, file)}:${line}`);
      }
    }
  }
  assert.deepEqual(problems, []);
});

const STANDARD_LUCIDE_ICONS = new Set([
  "Hexagon",
  "Bot",
  "Play",
  "Square",
  "RefreshCw",
  "Check",
  "X",
  "Send",
  "Layers",
  "ShieldAlert",
  "Settings",
  "Plus",
  "ChevronLeft",
  "ChevronRight",
  "ChevronDown",
  "Archive",
  "Pencil",
]);

test("all Lucide icon names are standard icons", () => {
  const problems: string[] = [];
  const iconPatterns = [
    /\bicon\s*[=:]\s*["']([A-Za-z0-9]+)["']/g,
    /<Icon\b[^>]*\bname\s*=\s*["']([A-Za-z0-9]+)["']/g,
  ];
  for (const file of clientFiles) {
    const source = readFileSync(file, "utf8");
    for (const pattern of iconPatterns) {
      let match: RegExpExecArray | null;
      while ((match = pattern.exec(source)) !== null) {
        const icon = match[1];
        if (!STANDARD_LUCIDE_ICONS.has(icon)) {
          problems.push(`${relative(ROOT, file)}: ${icon}`);
        }
      }
    }
  }
  assert.deepEqual(problems, []);
});

test("runDisplayAgent infers claude for legacy depth-0 deepseek runs and extracts conclusion/progress", () => {
  const legacyRoot = makeRun({
    id: "legacy-1",
    depth: 0,
    agent_cli: "",
    model: "group/deepseek1214",
    output: "根级最终结论",
    turns: [
      { seq: 1, prompt: "派发", created_by: "human", output: "已派发 2 工蜂", created_at: "" },
      { seq: 2, prompt: "### Swarm Quiescence", created_by: "team-quiesced", output: "最终去重汇总结论", created_at: "" },
    ],
  });
  assert.equal(runDisplayAgent(legacyRoot), "claude");
  assert.equal(extractRunConclusion(legacyRoot), "最终去重汇总结论");
  assert.equal(formatTurnTitle(legacyRoot.turns![1]), "全队收敛汇总");
  assert.deepEqual(
    summarizeTaskProgress([
      { id: "t1", root_run_id: "r", project_id: "p", title: "A", status: "done", priority: 50, created_by: "", updated_at: "" },
      { id: "t2", root_run_id: "r", project_id: "p", title: "B", status: "in_progress", priority: 50, created_by: "", updated_at: "" },
    ]),
    { total: 2, done: 1, inProgress: 1, open: 0, failed: 0 },
  );
  assert.deepEqual(
    summarizeMemberProgress([
      makeRun({ id: "r1", status: "done" }),
      makeRun({ id: "r2", status: "running" }),
      makeRun({ id: "r3", status: "pending" }),
    ]),
    { total: 3, done: 1, active: 2, running: 1, queued: 1, idle: 0, failed: 0 },
  );
  assert.equal(
    extractCleanTurnPrompt({
      seq: 2,
      prompt: "### Swarm Gateway — Human Follow-up\nHuman follow-up:\n帮我补查一下模块 C",
      created_by: "human",
      created_at: "",
    }),
    "帮我补查一下模块 C",
  );
  assert.equal(extractCleanTurnPrompt({ seq: 2, prompt: "sys", created_by: "team-quiesced", created_at: "" }), "");
  const now = Date.parse("2026-12-28T12:00:00Z");
  assert.equal(formatRelativeTime("2026-12-28T11:59:30Z", now), "刚刚");
  assert.equal(formatRelativeTime("2026-12-28T11:45:00Z", now), "15分钟前");
  assert.equal(formatRelativeTime("2026-12-28T09:00:00Z", now), "3小时前");
  assert.equal(formatRelativeTime("2026-12-25T12:00:00Z", now), "3天前");
  assert.equal(formatDurationShort(850), "850ms");
  assert.equal(formatDurationShort(4500), "4.5s");
  assert.equal(formatDurationShort(75_000), "1m15s");
  const sorted = sortProjectsByActivity(
    [
      makeProject({ id: "p-empty", name: "aaa-empty", path: "/a" }),
      makeProject({ id: "p-done", name: "zzz-done", path: "/z" }),
      makeProject({ id: "p-active", name: "mmm-active", path: "/m" }),
    ],
    [
      makeRun({ id: "r1", project_id: "p-done", status: "done", updated_at: "2026-12-28T10:00:00Z" }),
      makeRun({ id: "r2", project_id: "p-active", status: "running", updated_at: "2026-12-28T09:00:00Z" }),
    ],
  );
  assert.deepEqual(
    sorted.map((x) => x.project.id),
    ["p-active", "p-done", "p-empty"],
  );
});

test("markdown parser supports GFM tables, alignment, escaped pipes, and pipes inside inline code", () => {
  const sample = [
    "## 三、国际制度与服务系统",
    "",
    "| 国家/地区 | 框架与年龄 | 关键机制 | 最新数据 |",
    "|---|:---:|---:|---|",
    "| 美国 | IDEA **Part C** | `IFSP|IEP`、45\\|60 天 | 460,321 人 |",
    "| 英国 | EHCP/SEND | 法定评估 | 718,838 |",
    "",
    "后续段落说明。",
  ].join("\n");

  const blocks = markdown.parseMarkdownBlocks(sample);
  assert.equal(blocks.length, 3);
  assert.equal(blocks[0].kind, "heading");
  assert.equal(blocks[1].kind, "table");
  if (blocks[1].kind === "table") {
    assert.deepEqual(blocks[1].headers, ["国家/地区", "框架与年龄", "关键机制", "最新数据"]);
    assert.deepEqual(blocks[1].aligns, ["left", "center", "right", "left"]);
    assert.equal(blocks[1].rows.length, 2);
    assert.deepEqual(blocks[1].rows[0], ["美国", "IDEA **Part C**", "`IFSP|IEP`、45|60 天", "460,321 人"]);
    assert.deepEqual(blocks[1].rows[1], ["英国", "EHCP/SEND", "法定评估", "718,838"]);
  }
  assert.equal(blocks[2].kind, "paragraph");
});

test("markdown parser supports headings H1-H6, fenced code, quotes, task lists, nested lists, and inline rich text", () => {
  const doc = [
    "#### 四级标题",
    "> 引用第一行",
    "> 引用第二行",
    "- [x] 已完成任务",
    "- [ ] 待办任务",
    "  - 嵌套子项",
    "1. 有序项",
    "```ts",
    "const x = 1;",
    "```",
    "---",
  ].join("\n");

  const blocks = markdown.parseMarkdownBlocks(doc);
  assert.deepEqual(
    blocks.map((b) => b.kind),
    ["heading", "quote", "listItem", "listItem", "listItem", "listItem", "code", "rule"],
  );
  assert.equal(blocks[0].kind === "heading" && blocks[0].level, 4);
  assert.deepEqual(blocks[1].kind === "quote" && blocks[1].lines, ["引用第一行", "引用第二行"]);
  assert.equal(blocks[2].kind === "listItem" && blocks[2].checked, true);
  assert.equal(blocks[3].kind === "listItem" && blocks[3].checked, false);
  assert.equal(blocks[4].kind === "listItem" && blocks[4].indent, 1);
  assert.equal(blocks[6].kind === "code" && blocks[6].lang, "ts");

  const inline = markdown.parseInlineTokens(
    "含 ***粗斜***、**加粗**、*斜体*、~~删除~~、`run_d042_code`、run_d042_plain、[文档](https://example.com) 和 https://paseo.sh。",
  );
  assert.deepEqual(
    inline.filter((t) => t.kind !== "text").map((t) => [t.kind, t.text]),
    [
      ["boldItalic", "粗斜"],
      ["bold", "加粗"],
      ["italic", "斜体"],
      ["strike", "删除"],
      ["code", "run_d042_code"],
      ["link", "文档"],
      ["link", "https://paseo.sh"],
    ],
  );
  assert.ok(inline.some((t) => t.kind === "text" && t.text.includes("run_d042_plain")));
});

test("truncateMarkdownSafely never cuts mid-table or leaves unclosed code fences, and stripMarkdownToPlain cleans cards", () => {
  const prefix = "## 一、概览\n\n" + "说明文字。".repeat(30) + "\n\n";
  const table = [
    "| 国家 | 数据 |",
    "|---|---|",
    "| 美国 | 460,321 |",
    "| 英国 | 718,838 |",
    "| 日本 | 22,859 |",
  ].join("\n");
  const tail = "\n\n## 二、后续章节\n\n" + "补充说明。".repeat(40);
  const full = prefix + table + tail;

  const cut = markdown.truncateMarkdownSafely(full, prefix.length + 30);
  assert.equal(cut.truncated, true);
  const blocks = markdown.parseMarkdownBlocks(cut.text);
  const tbl = blocks.find((b) => b.kind === "table");
  assert.ok(tbl && tbl.kind === "table");
  assert.equal(tbl.rows.length, 3);

  const codeDoc = "前文\n\n```js\n" + "console.log(1);\n".repeat(40) + "```\n\n后文";
  const codeCut = markdown.truncateMarkdownSafely(codeDoc, 40);
  assert.equal((codeCut.text.match(/```/g) ?? []).length % 2, 0);

  const plain = markdown.stripMarkdownToPlain("## 标题\n| 列1 | 列2 |\n|---|---|\n| **值1** | [链接](https://a.co) |");
  assert.equal(plain, "标题 列1 · 列2 值1 · 链接");
});

test("markdown parser and truncator handle parameterized info strings, 4-backtick fences, and inline triple backticks", () => {
  const doc = [
    '```ts title="x.ts" meta=1',
    "const answer = 42;",
    "```",
    "",
    '````markdown title="nested"',
    "```js",
    "console.log(1);",
    "```",
    "````",
    "",
    "```inline```",
  ].join("\n");

  const blocks = markdown.parseMarkdownBlocks(doc);
  assert.deepEqual(
    blocks.map((b) => b.kind),
    ["code", "code", "paragraph"],
  );
  assert.equal(blocks[0].kind === "code" && blocks[0].lang, "ts");
  assert.equal(blocks[0].kind === "code" && blocks[0].text, "const answer = 42;");
  assert.equal(blocks[1].kind === "code" && blocks[1].lang, "markdown");
  assert.equal(blocks[1].kind === "code" && blocks[1].text, "```js\nconsole.log(1);\n```");
  assert.equal(blocks[2].kind === "paragraph" && blocks[2].text, "```inline```");

  const longParameterized =
    '前文\n\n```ts title="big.ts"\n' + "const n = 1;\n".repeat(120) + "```\n\n后文";
  const cut = markdown.truncateMarkdownSafely(longParameterized, 50);
  assert.equal(cut.truncated, true);
  assert.equal((cut.text.match(/^```/gm) ?? []).length % 2, 0);
});

test("no React component or hook in client/ calls a hook after an early return or inside conditionals/loops", () => {
  const violations: string[] = [];

  function isHookName(name: string): boolean {
    return /^use[A-Z]/.test(name);
  }

  function getCallName(node: ts.CallExpression): string | null {
    if (ts.isIdentifier(node.expression)) return node.expression.text;
    if (ts.isPropertyAccessExpression(node.expression)) return node.expression.name.text;
    return null;
  }

  function checkBlock(
    body: ts.Block,
    fileRel: string,
    sourceFile: ts.SourceFile,
    fnName: string,
    inBranch = false,
  ) {
    let sawReturn = false;

    function visitNested(node: ts.Node, branched: boolean) {
      // Do not descend into nested function declarations/arrows/methods (separate scope)
      if (
        ts.isFunctionDeclaration(node) ||
        ts.isFunctionExpression(node) ||
        ts.isArrowFunction(node) ||
        ts.isMethodDeclaration(node)
      ) {
        return;
      }
      if (ts.isCallExpression(node)) {
        const name = getCallName(node);
        if (name && isHookName(name)) {
          if (sawReturn || branched) {
            const { line } = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
            violations.push(
              `${fileRel}:${line + 1} (${fnName}): ${name}() called ${sawReturn ? "after early return" : "inside branch/loop"}`,
            );
          }
        }
      }
      const isShortCircuitBranch =
        ts.isBinaryExpression(node) &&
        (node.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken ||
          node.operatorToken.kind === ts.SyntaxKind.BarBarToken ||
          node.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken);

      if (isShortCircuitBranch) {
        visitNested(node.left, branched);
        visitNested(node.right, true);
        return;
      }

      const nextBranched =
        branched ||
        ts.isIfStatement(node) ||
        ts.isConditionalExpression(node) ||
        ts.isForStatement(node) ||
        ts.isForInStatement(node) ||
        ts.isForOfStatement(node) ||
        ts.isWhileStatement(node) ||
        ts.isDoStatement(node) ||
        ts.isSwitchStatement(node);
      ts.forEachChild(node, (child) => visitNested(child, nextBranched));
    }

    for (const stmt of body.statements) {
      visitNested(stmt, inBranch);
      if (
        ts.isReturnStatement(stmt) ||
        (ts.isIfStatement(stmt) && containsDirectReturn(stmt))
      ) {
        sawReturn = true;
      }
    }
  }

  function containsDirectReturn(node: ts.Node): boolean {
    if (ts.isReturnStatement(node)) return true;
    if (
      ts.isFunctionDeclaration(node) ||
      ts.isFunctionExpression(node) ||
      ts.isArrowFunction(node) ||
      ts.isMethodDeclaration(node)
    ) {
      return false;
    }
    let found = false;
    ts.forEachChild(node, (child) => {
      if (!found && containsDirectReturn(child)) found = true;
    });
    return found;
  }

  for (const file of clientFiles) {
    const source = readFileSync(file, "utf8");
    const rel = relative(ROOT, file);
    const sf = ts.createSourceFile(
      file,
      source,
      ts.ScriptTarget.Latest,
      true,
      file.endsWith(".tsx") ? ts.ScriptKind.TSX : ts.ScriptKind.TS,
    );
    const visit = (node: ts.Node) => {
      if (ts.isFunctionDeclaration(node) && node.body && node.name) {
        const name = node.name.text;
        if (/^[A-Z]/.test(name) || isHookName(name)) {
          checkBlock(node.body, rel, sf, name);
        }
      } else if (
        ts.isVariableDeclaration(node) &&
        ts.isIdentifier(node.name) &&
        node.initializer &&
        (ts.isArrowFunction(node.initializer) || ts.isFunctionExpression(node.initializer)) &&
        ts.isBlock(node.initializer.body)
      ) {
        const name = node.name.text;
        if (/^[A-Z]/.test(name) || isHookName(name)) {
          checkBlock(node.initializer.body, rel, sf, name);
        }
      } else if (
        ts.isPropertyAssignment(node) &&
        ts.isIdentifier(node.name) &&
        node.name.text === "Component" &&
        (ts.isArrowFunction(node.initializer) || ts.isFunctionExpression(node.initializer))
      ) {
        const { line } = sf.getLineAndCharacterOfPosition(node.getStart(sf));
        violations.push(`${rel}:${line + 1}: inline anonymous Component prop should be a named component`);
        if (ts.isBlock(node.initializer.body)) {
          checkBlock(node.initializer.body, rel, sf, "Component");
        }
      }
      ts.forEachChild(node, visit);
    };
    visit(sf);
  }

  assert.deepEqual(violations, []);
});

test("shared Zod contracts tolerate Go nil JSON null arrays, maps, and nullable strings", () => {
  const overview = contracts.OverviewDataSchema.parse({
    approval_mode: "auto",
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
    projects: null,
    runs: null,
    archived_runs: null,
    approvals: null,
    posts: null,
    tasks: null,
    live_headlines: null,
  });
  assert.deepEqual(overview.projects, []);
  assert.deepEqual(overview.runs, []);
  assert.deepEqual(overview.archived_runs, []);
  assert.deepEqual(overview.tasks, []);
  assert.deepEqual(overview.posts, []);
  assert.deepEqual(overview.live_headlines, {});

  const run = contracts.RunSchema.parse({
    id: "run_nulls",
    project_id: "proj_1",
    status: "pending",
    parent_run_id: null,
    mode: null,
    label: null,
    goal: null,
    turns: null,
    output: null,
    last_error: null,
    archived_at: null,
  });
  assert.equal(run.goal, "");
  assert.equal(run.turns, undefined);
  assert.equal(run.parent_run_id, undefined);
  assert.equal(run.archived_at, undefined);

  const diff = contracts.DiffReportSchema.parse({
    work_dir: null,
    branch_name: null,
    changed_files: null,
    stat: null,
    patch: null,
  });
  assert.deepEqual(diff.changed_files, []);
  assert.equal(diff.stat, "");
});

test("shared validateLoopbackBaseUrl keeps client Settings and server SSRF guard in sync", () => {
  assert.deepEqual(contracts.validateLoopbackBaseUrl("http://127.0.0.1:7337/"), {
    ok: true,
    normalized: "http://127.0.0.1:7337",
  });
  assert.deepEqual(contracts.validateLoopbackBaseUrl("http://localhost:7337"), {
    ok: true,
    normalized: "http://localhost:7337",
  });
  assert.equal(contracts.validateLoopbackBaseUrl("http://192.168.1.5:7337").ok, false);
  assert.equal(contracts.validateLoopbackBaseUrl("http://127.0.0.1:7337/api").ok, false);
  assert.equal(contracts.validateLoopbackBaseUrl("http://user:pass@127.0.0.1:7337").ok, false);
  assert.equal(contracts.validateLoopbackBaseUrl("ftp://127.0.0.1:7337").ok, false);
});

test("resolveFamilyStatus, sortTasksForProgress, and extractLatestWavePosts surface active blackboard wave", () => {
  const idleGateway = makeRun({ id: "root", mode: "swarm", depth: 0, status: "idle" });
  const peer1 = makeRun({ id: "p1", parent_run_id: "root", depth: 1, status: "running", label: "peer-1" });
  const peer2 = makeRun({ id: "p2", parent_run_id: "root", depth: 1, status: "done", label: "peer-2" });

  const wave = resolveFamilyStatus(idleGateway, [idleGateway, peer1, peer2]);
  assert.equal(wave.effectiveStatus, "running");
  assert.equal(wave.familyActive, true);
  assert.deepEqual(
    wave.activeMembers.map((r) => r.id),
    ["p1"],
  );

  const settled = resolveFamilyStatus(makeRun({ id: "root", status: "done" }), [
    makeRun({ id: "root", status: "done" }),
    peer2,
  ]);
  assert.equal(settled.effectiveStatus, "done");
  assert.equal(settled.familyActive, false);

  const sorted = sortTasksForProgress([
    { id: "t-done", root_run_id: "r", project_id: "p", title: "old done", status: "done", priority: 90, created_by: "", updated_at: "2026-12-28T01:00:00Z" },
    { id: "t-open", root_run_id: "r", project_id: "p", title: "open", status: "open", priority: 50, created_by: "", updated_at: "2026-12-28T02:00:00Z" },
    { id: "t-prog-lo", root_run_id: "r", project_id: "p", title: "prog lo", status: "in_progress", priority: 60, created_by: "", updated_at: "2026-12-28T02:00:00Z" },
    { id: "t-prog-hi", root_run_id: "r", project_id: "p", title: "prog hi", status: "in_progress", priority: 90, created_by: "", updated_at: "2026-12-28T02:00:00Z" },
    { id: "t-fail", root_run_id: "r", project_id: "p", title: "fail", status: "failed", priority: 50, created_by: "", updated_at: "2026-12-28T02:00:00Z" },
  ]);
  assert.deepEqual(
    sorted.map((t) => t.id),
    ["t-prog-hi", "t-prog-lo", "t-open", "t-fail", "t-done"],
  );

  const recent = extractLatestWavePosts(
    [
      { seq: 1, channel: "", from_run: "p1", body: "old", created_at: "" },
      { seq: 2, channel: "", from_run: "p2", body: "  ", created_at: "" },
      { seq: 3, channel: "", from_run: "p3", body: "mid", created_at: "" },
      { seq: 4, channel: "", from_run: "p4", body: "newest", created_at: "" },
    ],
    2,
  );
  assert.deepEqual(
    recent.map((p) => p.seq),
    [4, 3],
  );

  // Real daemon wrapped human follow-up prompt extraction
  const wrappedDaemonPrompt = [
    "### Swarm Gateway — Human Follow-up (Read-Only)",
    "Do NOT launch workers, message peers, or modify tasks/board.",
    "",
    "### Incoming Human Message",
    "- [#203 message | direct -> you] human:",
    "  现在进展到哪了？简短汇报一下。",
    "",
    "Answer concisely for the human from verified state.",
  ].join("\n");
  assert.equal(
    extractCleanTurnPrompt({
      seq: 4,
      prompt: wrappedDaemonPrompt,
      created_by: "human",
      created_at: "",
    }),
    "现在进展到哪了？简短汇报一下。",
  );

  // sortProjectsByActivity counts depth>0 active workers so idle-gateway swarms rank first
  const projSorted = sortProjectsByActivity(
    [
      makeProject({ id: "p-idle", name: "aaa-idle", path: "/a" }),
      makeProject({ id: "p-swarm", name: "zzz-swarm", path: "/z" }),
    ],
    [
      makeRun({ id: "r-done", project_id: "p-idle", depth: 0, status: "done", updated_at: "2026-12-28T12:00:00Z" }),
      makeRun({ id: "r-sw", project_id: "p-swarm", depth: 0, status: "idle", updated_at: "2026-12-28T10:00:00Z" }),
      makeRun({ id: "r-sw-p1", project_id: "p-swarm", parent_run_id: "r-sw", depth: 1, status: "running", updated_at: "2026-12-28T12:01:00Z" }),
    ],
  );
  assert.equal(projSorted[0].project.id, "p-swarm");
  assert.equal(projSorted[0].activeCount, 1);

  // Latest failed turn with empty output must NOT recycle older turn as conclusion
  const failedLatest = makeRun({
    id: "r-fail-latest",
    depth: 0,
    status: "failed",
    last_error: "peer: 已绑定 claude",
    turns: [
      { seq: 1, prompt: "旧轮", created_by: "human", output: "旧总结", created_at: "" },
      { seq: 2, prompt: "/cf-page", created_by: "human", output: "", error: "peer: 已绑定 claude", created_at: "" },
    ],
  });
  assert.equal(extractRunConclusion(failedLatest), "");
  const failMeta = extractConclusionMeta(failedLatest);
  assert.equal(failMeta.text, "");
  assert.equal(failMeta.error, "peer: 已绑定 claude");

  // Host fallback summary is explicitly flagged isFallback=true
  const fallbackRun = makeRun({
    id: "r-fallback",
    depth: 0,
    status: "done",
    turns: [
      { seq: 1, prompt: "sys", created_by: "team-quiesced", output: "## 无组长蜂群自动汇总（0 Lead Token）\n> 收口兜底说明：failed", created_at: "" },
    ],
  });
  assert.equal(extractConclusionMeta(fallbackRun).isFallback, true);

  // Explicit agent_cli="claude" with empty model shows DeepSeek default (not agy Neon High)
  assert.equal(runDisplayModel(makeRun({ id: "r-cl", depth: 0, agent_cli: "claude", model: "" })), "group/deepseek1214");
});

test("approval contract keeps exec_dir and Paseo card surfaces host dir plus execute label", () => {
  const parsed = contracts.ApprovalSchema.parse({
    id: "apr_exec_1",
    title: "Push release",
    status: "pending",
    exec_cmd: "git push origin HEAD",
    exec_dir: "/tmp/release-workdir",
  });
  assert.equal(parsed.exec_cmd, "git push origin HEAD");
  assert.equal(parsed.exec_dir, "/tmp/release-workdir");

  const source = readFileSync(join(CLIENT_DIR, "console-screen.tsx"), "utf8");
  assert.match(source, /approval\.exec_dir/);
  assert.match(source, /DIR: \$\{approval\.exec_dir\}/);
  assert.match(source, /批准并在宿主执行/);
});

test("new run form prefs remember config and draft, normalize invalid values, and keep config on submit clear", () => {
  resetAllRememberedUiPrefs();
  assert.deepEqual(getRememberedNewRunFormPrefs(), {
    mode: "swarm",
    workers: 0,
    agent: "",
    model: "",
    sandbox: "",
    showAdvanced: false,
    goalDraft: "",
  });

  // Normalization whitelist
  assert.equal(normalizeNewRunMode("team"), "team");
  assert.equal(normalizeNewRunMode("solo"), "swarm");
  assert.equal(normalizeNewRunWorkers(4), 4);
  assert.equal(normalizeNewRunWorkers(5), 0);
  assert.equal(normalizeNewRunAgent("claude"), "claude");
  assert.equal(normalizeNewRunAgent("unknown"), "");
  assert.equal(normalizeNewRunModel("group/deepseek1214"), "group/deepseek1214");
  assert.equal(normalizeNewRunModel("evil-model"), "");
  assert.equal(normalizeNewRunSandbox("readonly"), "readonly");
  assert.equal(normalizeNewRunSandbox("docker"), "");

  // Selecting DeepSeek model auto-aligns agent to claude, and switching back to agy clears incompatible model
  rememberNewRunFormPrefs({
    mode: "team",
    workers: 3,
    sandbox: "readonly",
    showAdvanced: true,
    goalDraft: "核查登录鉴权链路",
    model: "group/deepseek1214",
  });
  assert.deepEqual(getRememberedNewRunFormPrefs(), {
    mode: "team",
    workers: 3,
    agent: "claude",
    model: "group/deepseek1214",
    sandbox: "readonly",
    showAdvanced: true,
    goalDraft: "核查登录鉴权链路",
  });

  rememberNewRunFormPrefs({ agent: "" });
  assert.equal(getRememberedNewRunFormPrefs().agent, "");
  assert.equal(getRememberedNewRunFormPrefs().model, "");

  // Successful submit clears only goalDraft while keeping user preferences
  rememberNewRunFormPrefs({ model: "gemini-4-neon-xhigh", goalDraft: "待提交草稿" });
  clearRememberedNewRunGoalDraft();
  assert.deepEqual(getRememberedNewRunFormPrefs(), {
    mode: "team",
    workers: 3,
    agent: "",
    model: "gemini-4-neon-xhigh",
    sandbox: "readonly",
    showAdvanced: true,
    goalDraft: "",
  });
  resetAllRememberedUiPrefs();
});

test("console prefs remember listScope, projectFilter with missing-project fallback, and selectedRunId", () => {
  resetAllRememberedUiPrefs();
  assert.deepEqual(getRememberedConsolePrefs(), {
    listScope: "all",
    projectFilter: "all",
    selectedRunId: null,
  });

  assert.equal(normalizeRunListScope("active"), "active");
  assert.equal(normalizeRunListScope("archived"), "archived");
  assert.equal(normalizeRunListScope("bogus"), "all");

  rememberConsoleListScope("archived");
  rememberConsoleProjectFilter("proj-a");
  rememberConsoleSelectedRunId("run-42");
  assert.deepEqual(getRememberedConsolePrefs(), {
    listScope: "archived",
    projectFilter: "proj-a",
    selectedRunId: "run-42",
  });

  const existingProjects = [makeProject({ id: "proj-b", name: "Beta", path: "/dev/beta" })];
  assert.equal(normalizeProjectFilter("proj-a", existingProjects), "all");
  assert.equal(normalizeProjectFilter("proj-b", existingProjects), "proj-b");
  assert.equal(normalizeProjectFilter("all", existingProjects), "all");

  rememberConsoleSelectedRunId("   ");
  assert.equal(getRememberedConsolePrefs().selectedRunId, null);
  resetAllRememberedUiPrefs();
});

test("run detail remembers section across runs and keeps per-run bounded steer drafts (max 32)", () => {
  resetAllRememberedUiPrefs();
  assert.equal(getRememberedDetailSection(), "summary");
  assert.equal(normalizeDetailSection("board"), "board");
  assert.equal(normalizeDetailSection("invalid"), "summary");

  rememberDetailSection("turns");
  assert.equal(getRememberedDetailSection(), "turns");

  // Per-run isolated steer drafts
  rememberSteerDraft("run-1", "请检查支付回调");
  rememberSteerDraft("run-2", "补充单测覆盖率");
  assert.equal(getRememberedSteerDraft("run-1"), "请检查支付回调");
  assert.equal(getRememberedSteerDraft("run-2"), "补充单测覆盖率");

  // Sending clears only that run's draft
  clearRememberedSteerDraft("run-1");
  assert.equal(getRememberedSteerDraft("run-1"), "");
  assert.equal(getRememberedSteerDraft("run-2"), "补充单测覆盖率");

  // Empty string removes the entry instead of occupying a bucket
  rememberSteerDraft("run-2", "");
  assert.equal(getRememberedSteerDraftCount(), 0);

  // Bounded Map evicts oldest entries beyond 32
  for (let i = 1; i <= 35; i += 1) {
    rememberSteerDraft(`r-${i}`, `draft-${i}`);
  }
  assert.equal(getRememberedSteerDraftCount(), 32);
  assert.equal(getRememberedSteerDraft("r-1"), "");
  assert.equal(getRememberedSteerDraft("r-3"), "");
  assert.equal(getRememberedSteerDraft("r-4"), "draft-4");
  assert.equal(getRememberedSteerDraft("r-35"), "draft-35");

  // Workspace panel showGlobal is isolated per workspaceId
  assert.equal(getRememberedWorkspaceShowGlobal("ws-1"), false);
  rememberWorkspaceShowGlobal("ws-1", true);
  assert.equal(getRememberedWorkspaceShowGlobal("ws-1"), true);
  assert.equal(getRememberedWorkspaceShowGlobal("ws-2"), false);

  resetAllRememberedUiPrefs();
  assert.equal(getRememberedDetailSection(), "summary");
  assert.equal(getRememberedSteerDraftCount(), 0);
  assert.equal(getRememberedWorkspaceShowGlobal("ws-1"), false);
});

test("title boilerplate stripping, display titles, turn titles, and member names remove daemon noise", () => {
  assert.equal(isGenericSwarmLabel("无组长蜂群（网关自动编队）"), true);
  assert.equal(isGenericSwarmLabel("无组长蜂群 (3工蜂)"), true);
  assert.equal(isGenericSwarmLabel("无组长蜂群 (2工蜂 · 自动)"), true);
  assert.equal(isGenericSwarmLabel("Swarm A"), false);

  // Swarm worker goal boilerplate
  assert.equal(
    stripSwarmGoalBoilerplate(
      "Leaderless Peer Swarm Mission (3 equal peers, NO Lead):\n排查 Paseo 插件状态记忆问题\n\nCheck `ensemble task list` and claim open tasks.",
    ),
    "排查 Paseo 插件状态记忆问题",
  );

  // Team Roster wrapper & host fallback summary banner
  assert.equal(
    stripSwarmGoalBoilerplate("### Team Roster\n- lead (you)\n- peer-1\n\n实现暗色模式切换"),
    "实现暗色模式切换",
  );
  assert.equal(
    stripSwarmGoalBoilerplate(
      "## 无组长蜂群自动汇总（0 Lead Token）\n> 收口兜底说明：gateway timeout\n\n已完成 3 处状态记忆修复。",
    ),
    "已完成 3 处状态记忆修复。",
  );
  assert.equal(stripSwarmGoalBoilerplate("### Team Roster\n- lead\n- peer-1"), "");
  assert.equal(stripSwarmGoalBoilerplate("### Swarm Quiescence — Final"), "");

  // formatRunDisplayTitle skips generic swarm labels and surfaces the real goal
  assert.equal(
    formatRunDisplayTitle(
      makeRun({
        id: "run_sw_1",
        mode: "swarm",
        label: "无组长蜂群（网关自动编队）",
        goal: "排查并修复 Paseo 偏好重置问题",
      }),
    ),
    "排查并修复 Paseo 偏好重置问题",
  );
  assert.equal(
    formatRunDisplayTitle(
      makeRun({
        id: "run_sw_2",
        mode: "swarm",
        label: "无组长蜂群 (3工蜂 · 自动)",
        goal: "### Team Roster\n- peer-1\n\n优化拓扑抽屉信息密度",
      }),
    ),
    "优化拓扑抽屉信息密度",
  );
  assert.equal(
    formatRunDisplayTitle(
      makeRun({
        id: "run_custom",
        mode: "swarm",
        label: "Swarm A",
        goal: "find bugs",
      }),
    ),
    "Swarm A",
  );
  assert.equal(
    formatRunDisplayTitle(
      makeRun({
        id: "run_worker",
        depth: 1,
        label: "peer-2",
        goal: "Leaderless Peer Swarm Mission (3 equal peers, NO Lead):\n审查认证中间件\n\nCheck `ensemble task list`",
      }),
    ),
    "peer-2 · 审查认证中间件",
  );

  // formatTurnTitle and extractCleanTurnPrompt surface user question from wrapped prompts
  assert.equal(
    formatTurnTitle({
      seq: 3,
      created_by: "human",
      created_at: "",
      prompt: [
        "### Swarm Gateway — Human Follow-up (Read-Only)",
        "### Incoming Human Message",
        "- [#12 message | direct -> you] human:",
        "  请汇报目前阻塞点",
        "Answer concisely for the human.",
      ].join("\n"),
    }),
    "请汇报目前阻塞点",
  );
  assert.equal(
    extractCleanTurnPrompt({
      seq: 1,
      created_by: "human",
      created_at: "",
      prompt:
        "Leaderless Peer Swarm Mission (2 equal peers, NO Lead):\n核查黑板发帖人映射\n\nCheck `ensemble task list`",
    }),
    "核查黑板发帖人映射",
  );

  // formatMemberDisplayName maps run IDs and special actors cleanly
  const familyRuns = [
    makeRun({ id: "run_root", depth: 0, mode: "swarm", label: "无组长蜂群（网关自动编队）" }),
    makeRun({ id: "run_team_root", depth: 0, mode: "team", label: "" }),
    makeRun({ id: "run_w1", depth: 1, parent_run_id: "run_root", label: "peer-1" }),
  ];
  assert.equal(formatMemberDisplayName("human", familyRuns), "人工");
  assert.equal(formatMemberDisplayName("", familyRuns), "系统");
  assert.equal(formatMemberDisplayName("system", familyRuns), "系统");
  assert.equal(formatMemberDisplayName("run_root", familyRuns), "主控入口");
  assert.equal(formatMemberDisplayName("run_team_root", familyRuns), "主控");
  assert.equal(formatMemberDisplayName("run_w1", familyRuns), "peer-1");
  assert.equal(formatMemberDisplayName("run_unknown", familyRuns), "run_unknown");
});

test("EnsembleComposerPill strictly reflects matched project counts without leaking global active counts", () => {
  const projA = makeProject({ id: "p-a", name: "alpha", path: "/dev/alpha" });
  const projB = makeProject({ id: "p-b", name: "beta", path: "/dev/beta" });
  const overview = makeOverview({
    projects: [projA, projB],
    runs: [
      makeRun({ id: "r-b1", project_id: "p-b", status: "running" }),
      makeRun({ id: "r-b2", project_id: "p-b", status: "running" }),
      makeRun({ id: "r-b3", project_id: "p-b", status: "pending" }),
    ],
    approvals: [
      makeApproval({ id: "a-b1", project_id: "p-b", title: "push", status: "pending" }),
    ],
  });

  // Matched project with 0 active runs must NOT fall back to project B's global 3 active / 1 pending
  assert.deepEqual(resolveComposerPillDisplay(overview, true, "/dev/alpha"), {
    label: "Ensemble",
    icon: "Hexagon",
    projectId: "p-a",
  });

  // Matched project with pending approval surfaces approval count first
  assert.deepEqual(resolveComposerPillDisplay(overview, true, "/dev/beta/sub"), {
    label: "Ensemble · 1 待审",
    icon: "ShieldAlert",
    projectId: "p-b",
  });

  // Matched project with active runs and 0 pending approvals surfaces its own active count
  const noApprovalOverview = makeOverview({
    projects: [projA, projB],
    runs: overview.runs,
    approvals: [],
  });
  assert.deepEqual(resolveComposerPillDisplay(noApprovalOverview, true, "/dev/beta"), {
    label: "Ensemble · 3 运行中",
    icon: "Hexagon",
    projectId: "p-b",
  });

  // Unmatched directory stays clean instead of repeating global active runs
  assert.deepEqual(resolveComposerPillDisplay(noApprovalOverview, true, "/dev/unregistered"), {
    label: "Ensemble",
    icon: "Hexagon",
    projectId: null,
  });

  // Static checks: dead branch removed in sidebar, mode hints aligned with agy/Neon High, approval maps project name
  const sidebarSrc = readFileSync(join(CLIENT_DIR, "sidebar.tsx"), "utf8");
  assert.equal(sidebarSrc.includes("activeProjects"), false);
  const newRunSrc = readFileSync(join(CLIENT_DIR, "new-run-form.tsx"), "utf8");
  assert.equal(newRunSrc.includes("工蜂 claude"), false);
  assert.equal(newRunSrc.includes("队友 claude"), false);
  const consoleSrc = readFileSync(join(CLIENT_DIR, "console-screen.tsx"), "utf8");
  assert.match(consoleSrc, /projectNameById\.get\(approval\.project_id\)/);
  assert.equal(consoleSrc.includes(" 活跃`"), false);
});

test("formatConsoleActivitySummary and groupRunFamilies separate sessions, executing agents, and queued agents", () => {
  assert.equal(isExecutingStatus("running"), true);
  assert.equal(isExecutingStatus("claimed"), true);
  assert.equal(isExecutingStatus("verifying"), true);
  assert.equal(isExecutingStatus("pending"), false);
  assert.equal(isQueuedStatus("pending"), true);
  assert.equal(isQueuedStatus("running"), false);

  // 3 active sessions with 5 + 1 + 1 running workers (exact screenshot scenario)
  const s1Root = makeRun({ id: "s1", status: "idle" });
  const s1Workers = [1, 2, 3, 4, 5].map((i) =>
    makeRun({ id: `s1-w${i}`, parent_run_id: "s1", depth: 1, status: "running" }),
  );
  const s2Root = makeRun({ id: "s2", status: "idle" });
  const s2Worker = makeRun({ id: "s2-w1", parent_run_id: "s2", depth: 1, status: "running" });
  const s3Root = makeRun({ id: "s3", status: "idle" });
  const s3Worker = makeRun({ id: "s3-w1", parent_run_id: "s3", depth: 1, status: "running" });
  const s3Queued = makeRun({ id: "s3-q1", parent_run_id: "s3", depth: 1, status: "pending" });
  const doneRoot = makeRun({ id: "s4", status: "done" });

  const groupsOnlyRunning = groupRunFamilies([s1Root, ...s1Workers, s2Root, s2Worker, s3Root, s3Worker, doneRoot]);
  assert.equal(formatConsoleActivitySummary(groupsOnlyRunning), "3 会话 · 7 运行");

  const groupsWithQueued = groupRunFamilies([s1Root, ...s1Workers, s2Root, s2Worker, s3Root, s3Worker, s3Queued, doneRoot]);
  const s3Group = groupsWithQueued.find((g) => g.root.id === "s3")!;
  assert.equal(s3Group.runningCount, 1);
  assert.equal(s3Group.queuedCount, 1);
  assert.equal(s3Group.activeCount, 2);
  assert.equal(formatConsoleActivitySummary(groupsWithQueued), "3 会话 · 7 运行 / 1 排队");

  assert.equal(formatConsoleActivitySummary(groupRunFamilies([doneRoot])), "0 运行中");
});

test("cross-repo child runs stay attributed to root project across groupRunFamilies, sortProjectsByActivity, summarizeProjectActivity, and composer pill", () => {
  const aiHome = makeProject({ id: "p-ai-home", name: "ai-home", path: "/dev/ai-home" });
  const cfPage = makeProject({ id: "p-cf-page", name: "cloudflare-page", path: "/dev/cloudflare-page" });

  const root = makeRun({
    id: "run-ai-root",
    project_id: aiHome.id,
    depth: 0,
    status: "idle",
    label: "lead-ai",
    updated_at: "2026-12-28T10:00:00Z",
  });
  const cfWorker1 = makeRun({
    id: "run-cf-1",
    project_id: cfPage.id,
    parent_run_id: root.id,
    depth: 1,
    status: "running",
    label: "no-black-editor",
    cost_usd: 0.4,
    updated_at: "2026-12-28T10:05:00Z",
  });
  const cfWorker2 = makeRun({
    id: "run-cf-2",
    project_id: cfPage.id,
    parent_run_id: root.id,
    depth: 1,
    status: "done",
    label: "page-updater",
    cost_usd: 0.2,
    updated_at: "2026-12-28T10:04:00Z",
  });

  const allRuns = [root, cfWorker1, cfWorker2];

  // groupRunFamilies: ai-home keeps full family with both cross-repo children; cloudflare-page has 0 ghost families
  const aiGroups = groupRunFamilies(allRuns, aiHome.id);
  assert.equal(aiGroups.length, 1);
  assert.equal(aiGroups[0].root.id, root.id);
  assert.deepEqual(
    aiGroups[0].children.map((c) => c.id),
    [cfWorker1.id, cfWorker2.id],
  );
  assert.equal(aiGroups[0].runningCount, 1);
  assert.equal(groupRunFamilies(allRuns, cfPage.id).length, 0);

  // sortProjectsByActivity: activeCount & runCount belong to ai-home, zero on cloudflare-page
  const sorted = sortProjectsByActivity([cfPage, aiHome], allRuns);
  assert.equal(sorted[0].project.id, aiHome.id);
  assert.equal(sorted[0].runCount, 1);
  assert.equal(sorted[0].activeCount, 1);
  assert.equal(sorted[1].project.id, cfPage.id);
  assert.equal(sorted[1].runCount, 0);
  assert.equal(sorted[1].activeCount, 0);

  // summarizeProjectActivity & resolveComposerPillDisplay: cloudflare-page has zero ghost active/approval counts
  const ov = makeOverview({
    projects: [aiHome, cfPage],
    runs: allRuns,
    approvals: [
      makeApproval({
        id: "apr-cross",
        run_id: cfWorker1.id,
        project_id: cfPage.id,
        title: "deploy preview",
        status: "pending",
      }),
    ],
  });
  const aiSummary = summarizeProjectActivity(ov, "/dev/ai-home");
  assert.equal(aiSummary.activeRuns, 1);
  assert.equal(aiSummary.pendingApprovals, 1);
  const cfSummary = summarizeProjectActivity(ov, "/dev/cloudflare-page");
  assert.equal(cfSummary.activeRuns, 0);
  assert.equal(cfSummary.pendingApprovals, 0);
  assert.deepEqual(resolveComposerPillDisplay(ov, true, "/dev/cloudflare-page"), {
    label: "Ensemble",
    icon: "Hexagon",
    projectId: cfPage.id,
  });
});

test("resolveSidebarTrailingBadge keeps narrow sidebar pill ultra-compact and hides idle spend clutter", () => {
  assert.deepEqual(resolveSidebarTrailingBadge(null, false, true), { label: "…", tone: "muted" });
  assert.deepEqual(resolveSidebarTrailingBadge(null, false, false), { label: "离线", tone: "danger" });

  // Idle with many projects & large spend must return null so Agent Ensemble stays single-line
  const idleOv = makeOverview({
    stats: { ...makeOverview().stats, projects: 39, total_spend_usd: 1993.02 },
    projects: [makeProject({ id: "p1", name: "ai-home", path: "/dev/ai-home" })],
    runs: [makeRun({ id: "r-done", project_id: "p1", status: "done" })],
  });
  assert.equal(resolveSidebarTrailingBadge(idleOv, true, false), null);

  // Active multi-session + running + queued must stay <= 5 chars ("6 运行"), never "4 会话 · 6 运行 / 1 排队"
  const busyOv = makeOverview({
    runs: [
      makeRun({ id: "s1", status: "idle" }),
      ...[1, 2, 3, 4, 5, 6].map((i) =>
        makeRun({ id: `w${i}`, parent_run_id: "s1", depth: 1, status: "running" }),
      ),
      makeRun({ id: "q1", parent_run_id: "s1", depth: 1, status: "pending" }),
    ],
  });
  assert.deepEqual(resolveSidebarTrailingBadge(busyOv, true, false), { label: "6 运行", tone: "accent" });

  // Queued-only shows compact "2 排队"
  const queuedOv = makeOverview({
    runs: [
      makeRun({ id: "q1", status: "pending" }),
      makeRun({ id: "q2", status: "pending" }),
    ],
  });
  assert.deepEqual(resolveSidebarTrailingBadge(queuedOv, true, false), { label: "2 排队", tone: "accent" });

  // Pending approvals take precedence over running count
  const approvalOv = makeOverview({
    runs: busyOv.runs,
    approvals: [makeApproval({ id: "a1", title: "deploy", status: "pending" })],
  });
  assert.deepEqual(resolveSidebarTrailingBadge(approvalOv, true, false), { label: "1 待审", tone: "warning" });

  // Static check: narrow sidebar.tsx never pulls long multi-segment console header or spend text
  const sidebarSrc = readFileSync(join(CLIENT_DIR, "sidebar.tsx"), "utf8");
  assert.equal(sidebarSrc.includes("formatConsoleActivitySummary"), false);
  assert.equal(sidebarSrc.includes("formatUsd"), false);
  assert.equal(sidebarSrc.includes("flexShrink: 0"), true);
});
