import type { OverviewData, Post, Project, Run, RunTurn, TeamTask } from "./contracts";

export function isExecutingStatus(status: string): boolean {
  return status === "claimed" || status === "running" || status === "verifying";
}

export function isQueuedStatus(status: string): boolean {
  return status === "pending";
}

export function isActiveStatus(status: string): boolean {
  return (
    status === "pending" ||
    status === "claimed" ||
    status === "running" ||
    status === "verifying" ||
    status === "waiting_approval"
  );
}

export function isTerminalStatus(status: string): boolean {
  return status === "done" || status === "failed" || status === "cancelled";
}

/**
 * Resolves the effective display status of a run family.
 * In Swarm mode, the gateway root stays `idle` while workers execute a blackboard wave;
 * surfacing `running` whenever any family member is active prevents the UI from looking idle.
 */
export function resolveFamilyStatus(
  root: Run | null | undefined,
  allRuns: Run[],
): { effectiveStatus: string; activeMembers: Run[]; familyActive: boolean } {
  const activeMembers = allRuns.filter((r) => isActiveStatus(r.status));
  const familyActive = activeMembers.length > 0;
  if (!root) {
    return { effectiveStatus: familyActive ? "running" : "idle", activeMembers, familyActive };
  }
  if (isActiveStatus(root.status)) {
    return { effectiveStatus: root.status, activeMembers, familyActive: true };
  }
  if (familyActive) {
    return { effectiveStatus: "running", activeMembers, familyActive: true };
  }
  return { effectiveStatus: root.status, activeMembers, familyActive: false };
}

/**
 * Orders tasks so active wave work (`in_progress`, `open`/`pending`, `failed`)
 * always floats above historical `done` tasks, preserving higher priority first.
 */
export function sortTasksForProgress(tasks: TeamTask[]): TeamTask[] {
  const rank = (status: string): number => {
    switch (status) {
      case "in_progress":
        return 0;
      case "open":
      case "pending":
      case "claimed":
        return 1;
      case "failed":
        return 2;
      default:
        return 3;
    }
  };
  return [...tasks].sort((a, b) => {
    const ra = rank(a.status);
    const rb = rank(b.status);
    if (ra !== rb) return ra - rb;
    const pa = a.priority ?? 50;
    const pb = b.priority ?? 50;
    if (pa !== pb) return pb - pa;
    return (b.updated_at || "").localeCompare(a.updated_at || "");
  });
}

/** Returns the newest N non-empty blackboard posts (newest first) for live progress previews. */
export function extractLatestWavePosts(posts: Post[], limit = 3): Post[] {
  if (limit <= 0 || posts.length === 0) return [];
  const out: Post[] = [];
  for (let i = posts.length - 1; i >= 0 && out.length < limit; i--) {
    const p = posts[i];
    if ((p.body || "").trim()) out.push(p);
  }
  return out;
}

export function normalizePath(p: string | undefined | null): string {
  if (!p) return "";
  return p.replace(/\\/g, "/").replace(/\/+$/, "");
}

/**
 * Matches a Paseo workspace directory against Agent Ensemble's registered projects.
 * Handles exact matches and nested worktrees/subfolders cleanly.
 */
export function matchProjectByDirectory(
  projects: Project[],
  workspaceDirectory: string | undefined | null,
): Project | null {
  const dir = normalizePath(workspaceDirectory);
  if (!dir || projects.length === 0) return null;
  let best: Project | null = null;
  let bestLen = -1;
  for (const p of projects) {
    const pp = normalizePath(p.path);
    if (!pp) continue;
    if (dir === pp || dir.startsWith(pp + "/")) {
      if (pp.length > bestLen) {
        best = p;
        bestLen = pp.length;
      }
    }
  }
  return best;
}

export interface RunFamilyGroup {
  root: Run;
  children: Run[];
  activeCount: number;
  runningCount: number;
  queuedCount: number;
  totalCostUsd: number;
  totalTokens: number;
  settled: boolean;
}

/**
 * Formats the console header activity pill so session count aligns explicitly with the
 * `运行中 (N)` filter tab while distinguishing actively executing agents from queued ones.
 */
export function formatConsoleActivitySummary(groups: RunFamilyGroup[]): string {
  let activeSessions = 0;
  let runningAgents = 0;
  let queuedAgents = 0;
  for (const g of groups) {
    if (g.activeCount > 0) activeSessions++;
    runningAgents += g.runningCount;
    queuedAgents += g.queuedCount;
  }
  if (activeSessions === 0) return "0 运行中";
  if (runningAgents > 0 && queuedAgents > 0) {
    return `${activeSessions} 会话 · ${runningAgents} 运行 / ${queuedAgents} 排队`;
  }
  if (runningAgents > 0) {
    return `${activeSessions} 会话 · ${runningAgents} 运行`;
  }
  if (queuedAgents > 0) {
    return `${activeSessions} 会话 · ${queuedAgents} 排队`;
  }
  return `${activeSessions} 会话待处理`;
}

export type SidebarBadgeTone = "muted" | "danger" | "warning" | "accent";

export interface SidebarTrailingBadge {
  label: string;
  tone: SidebarBadgeTone;
}

/**
 * Resolves a compact (<= 6 char) trailing pill for the narrow Paseo left sidebar row so
 * the Hexagon icon and "Agent Ensemble" title never get crushed or wrap to two lines.
 * Returns null when idle so the sidebar stays clean.
 */
export function resolveSidebarTrailingBadge(
  overview: OverviewData | null | undefined,
  online: boolean,
  isLoading: boolean,
): SidebarTrailingBadge | null {
  if (isLoading && !overview) return { label: "…", tone: "muted" };
  if (!online) return { label: "离线", tone: "danger" };
  if (!overview) return null;

  const pendingApprovals = overview.approvals.filter((a) => a.status === "pending").length;
  if (pendingApprovals > 0) return { label: `${pendingApprovals} 待审`, tone: "warning" };

  const groups = groupRunFamilies(overview.runs);
  let runningAgents = 0;
  let queuedAgents = 0;
  let activeSessions = 0;
  for (const g of groups) {
    if (g.activeCount > 0) activeSessions++;
    runningAgents += g.runningCount;
    queuedAgents += g.queuedCount;
  }
  if (runningAgents > 0) return { label: `${runningAgents} 运行`, tone: "accent" };
  if (queuedAgents > 0) return { label: `${queuedAgents} 排队`, tone: "accent" };
  if (activeSessions > 0) return { label: `${activeSessions} 进行`, tone: "accent" };
  return null;
}

function buildRootRunMap(runs: Run[]): Map<string, Run> {
  const byId = new Map<string, Run>();
  for (const r of runs) byId.set(r.id, r);

  const rootById = new Map<string, Run>();
  for (const r of runs) {
    let cur = r;
    const seen = new Set<string>();
    while (cur.parent_run_id && !seen.has(cur.id)) {
      seen.add(cur.id);
      const parent = byId.get(cur.parent_run_id);
      if (!parent) break;
      cur = parent;
    }
    rootById.set(r.id, cur);
  }
  return rootById;
}

export function groupRunFamilies(runs: Run[], projectId?: string | null): RunFamilyGroup[] {
  const rootById = buildRootRunMap(runs);

  const groups = new Map<string, { root: Run; children: Run[] }>();
  for (const r of runs) {
    const root = rootById.get(r.id) ?? r;
    let g = groups.get(root.id);
    if (!g) {
      g = { root, children: [] };
      groups.set(root.id, g);
    }
    if (r.id !== root.id) {
      g.children.push(r);
    }
  }

  const out: RunFamilyGroup[] = [];
  for (const { root, children } of groups.values()) {
    if (projectId && root.project_id !== projectId) continue;
    children.sort((a, b) => (a.label || a.id).localeCompare(b.label || b.id));
    const members = [root, ...children];
    let activeCount = 0;
    let runningCount = 0;
    let queuedCount = 0;
    let totalCostUsd = 0;
    let totalTokens = 0;
    let settled = isTerminalStatus(root.status);
    for (const m of members) {
      if (isActiveStatus(m.status)) activeCount++;
      if (isExecutingStatus(m.status)) runningCount++;
      if (isQueuedStatus(m.status)) queuedCount++;
      totalCostUsd += m.cost_usd || 0;
      totalTokens += (m.input_tokens || 0) + (m.output_tokens || 0);
      if (!isTerminalStatus(m.status)) settled = false;
    }
    out.push({ root, children, activeCount, runningCount, queuedCount, totalCostUsd, totalTokens, settled });
  }

  out.sort((a, b) => {
    const aLive = a.activeCount > 0 ? 1 : 0;
    const bLive = b.activeCount > 0 ? 1 : 0;
    if (aLive !== bLive) return bLive - aLive;
    return (b.root.updated_at || b.root.created_at).localeCompare(
      a.root.updated_at || a.root.created_at,
    );
  });
  return out;
}

export function runDisplayAgent(r: Run): string {
  if (r.agent_cli && r.agent_cli.trim()) return r.agent_cli.trim();
  const lm = (r.model ?? "").trim().toLowerCase();
  if (lm.startsWith("group/deepseek") || lm === "deepseek1214" || lm.startsWith("claude-")) {
    return "claude";
  }
  if (lm.startsWith("gpt-")) {
    return "codex";
  }
  return "agy";
}

export function extractRunConclusion(r: Run | null | undefined): string {
  if (!r) return "";
  const turns = r.turns ?? [];
  if (turns.length > 0) {
    const latest = turns[turns.length - 1];
    const latestOut = (latest?.output ?? "").trim();
    const latestErr = (latest?.error ?? "").trim();
    // Never silently recycle an older turn as the "final conclusion" when the latest turn failed with no output
    if (!latestOut && latestErr) return "";
    if (latestOut) return latestOut;
    for (let i = turns.length - 2; i >= 0; i--) {
      const out = (turns[i]?.output ?? "").trim();
      if (out) return out;
    }
  }
  return (r.output ?? "").trim();
}

export function extractConclusionMeta(r: Run | null | undefined): {
  text: string;
  error: string;
  isFallback: boolean;
} {
  if (!r) return { text: "", error: "", isFallback: false };
  const turns = r.turns ?? [];
  const latest = turns.length > 0 ? turns[turns.length - 1] : null;
  const latestErr = (latest?.error ?? "").trim() || (r.last_error ?? "").trim();
  const text = extractRunConclusion(r);
  const isFallback =
    text.includes("无组长蜂群自动汇总") || text.includes("收口兜底说明");
  return { text, error: latestErr, isFallback };
}

export function summarizeTaskProgress(tasks: TeamTask[]): {
  total: number;
  done: number;
  inProgress: number;
  open: number;
  failed: number;
} {
  let done = 0;
  let inProgress = 0;
  let open = 0;
  let failed = 0;
  for (const t of tasks) {
    if (t.status === "done") done++;
    else if (t.status === "in_progress") inProgress++;
    else if (t.status === "failed") failed++;
    else open++;
  }
  return { total: tasks.length, done, inProgress, open, failed };
}

export function summarizeMemberProgress(runs: Run[]): {
  total: number;
  done: number;
  active: number;
  running: number;
  queued: number;
  idle: number;
  failed: number;
} {
  let done = 0;
  let active = 0;
  let running = 0;
  let queued = 0;
  let idle = 0;
  let failed = 0;
  for (const r of runs) {
    if (r.status === "done") done++;
    else if (r.status === "failed" || r.status === "cancelled") failed++;
    else if (isActiveStatus(r.status)) {
      active++;
      if (isExecutingStatus(r.status)) running++;
      if (isQueuedStatus(r.status)) queued++;
    } else idle++;
  }
  return { total: runs.length, done, active, running, queued, idle, failed };
}

export function formatTurnTitle(turn: RunTurn): string {
  const actor = (turn.created_by || "human").trim();
  if (actor === "team-quiesced") return "全队收敛汇总";
  if (actor === "followup-wave") return "收口后补查波次";
  if (actor === "mailbox") return "信箱唤醒";
  if (actor === "task-board") return "任务板唤醒";
  if (actor.startsWith("schedule:")) return `定时巡航 (${actor.slice(9)})`;
  if (actor.startsWith("peer:")) return `队友消息 (${actor.slice(5)})`;
  const prompt = (turn.prompt || "").trim();
  if (!prompt) return "人工指令";
  const cleaned = extractCleanTurnPrompt(turn) || stripSwarmGoalBoilerplate(prompt);
  const firstLine = (cleaned || prompt)
    .split("\n")
    .map((l) => l.trim())
    .find((l) => l.length > 0);
  if (!firstLine) return "人工追问";
  if (/^###\s*Swarm Quiescence/i.test(firstLine)) return "全队收敛汇总";
  if (firstLine.startsWith("### Swarm Gateway") || firstLine.startsWith("### Team Roster")) {
    return "人工追问";
  }
  return firstLine.length > 48 ? `${firstLine.slice(0, 48)}…` : firstLine;
}

const GENERIC_SWARM_LABEL_RE =
  /^无组长蜂群(?:\s*[（(](?:网关自动编队|\d+\s*工蜂(?:[^）)]*)?)[）)])?$/;
const WORKER_AUTO_LABEL_RE = /^peer-\d+$/i;

export function isGenericSwarmLabel(label: string | undefined | null): boolean {
  const trimmed = (label ?? "").trim();
  if (!trimmed) return false;
  return GENERIC_SWARM_LABEL_RE.test(trimmed);
}

/**
 * Strips daemon-injected prompt wrappers (`Leaderless Peer Swarm Mission (...)`,
 * `### Team Roster`, `### Swarm Gateway`, and `无组长蜂群自动汇总（0 Lead Token）` fallback headers)
 * so list titles, notifications, turn prompts, and summary snippets surface the real human task.
 */
export function stripSwarmGoalBoilerplate(text: string | undefined | null): string {
  const raw = (text ?? "").replace(/\r\n?/g, "\n").trim();
  if (!raw) return "";

  let body = raw;

  // Unwrap daemon Swarm Gateway / Team Lead mail wrapper if present
  const gatewayMatch =
    /###\s+(?:Incoming Human Message|Incoming Peer Messages?|Unread Teammate Reports & Mail)[^\n]*\n([\s\S]*)/i.exec(
      body,
    );
  if (gatewayMatch) {
    const extracted: string[] = [];
    for (const line of gatewayMatch[1].split("\n")) {
      const trimmed = line.trim();
      if (/^###\s+/.test(trimmed)) break;
      if (
        /^Answer concisely for the human/i.test(trimmed) ||
        /^Answer the human directly/i.test(trimmed) ||
        /^Reply concisely/i.test(trimmed) ||
        /^Do NOT launch workers/i.test(trimmed)
      ) {
        break;
      }
      if (/^-\s+\[#\d+\s+/.test(trimmed)) continue;
      extracted.push(line.replace(/^ {2}/, ""));
    }
    const clean = extracted.join("\n").trim();
    if (clean) body = clean;
  } else if (/^###\s*Swarm Gateway\b/i.test(body)) {
    const marker = body.indexOf("Human follow-up:");
    if (marker >= 0) {
      body = body.slice(marker + "Human follow-up:".length).trim();
    } else {
      return "";
    }
  } else if (/^###\s*Swarm Quiescence\b/i.test(body)) {
    return "";
  }

  // Strip "Leaderless Peer Swarm Mission (...):" prefix and trailing worker protocol scaffolding
  if (/^Leaderless Peer Swarm Mission\b/i.test(body)) {
    body = body.replace(/^Leaderless Peer Swarm Mission(?:\s*\([^)]*\))?\s*[:：]?\s*/i, "");
    body = body.replace(
      /\n+\s*(?:Check\s+`?ensemble task list`?|Use\s+`?ensemble\b|Coordinate via\b|You are peer-\d+|###\s+(?:Team Roster|Swarm|Board|Rules|Protocol))[\s\S]*$/i,
      "",
    );
  }

  // Strip leading "### Team Roster" block (heading + roster bullets)
  if (/^###\s*Team Roster\b/i.test(body)) {
    const lines = body.split("\n");
    let i = 1;
    while (i < lines.length) {
      const trimmed = lines[i].trim();
      if (trimmed === "" || /^[-*]\s+/.test(trimmed)) {
        i += 1;
        continue;
      }
      break;
    }
    body = lines.slice(i).join("\n").trim();
    if (!body) return "";
  }

  // Strip host fallback auto-summary headings & inline banner prefixes
  const cleanedLines: string[] = [];
  for (const rawLine of body.split("\n")) {
    let line = rawLine.trim();
    if (!line) {
      if (cleanedLines.length > 0) cleanedLines.push("");
      continue;
    }
    if (/^(?:#+\s*)?无组长蜂群自动汇总(?:\s*[（(][^）)]*[）)])?\s*$/.test(line)) {
      continue;
    }
    if (/^>?\s*收口兜底说明[：:]?.*$/.test(line)) {
      continue;
    }
    line = line
      .replace(/^(?:#+\s*)?无组长蜂群自动汇总(?:\s*[（(][^）)]*[）)])?\s*/g, "")
      .replace(/^>?\s*收口兜底说明[：:]\s*\S+\s*/g, "")
      .trim();
    if (line) cleanedLines.push(line);
  }

  return cleanedLines
    .join("\n")
    .replace(/\n{3,}/g, "\n\n")
    .trim();
}

function firstDisplayLine(text: string): string {
  for (const rawLine of text.split("\n")) {
    const cleaned = rawLine
      .trim()
      .replace(/^#+\s+/, "")
      .replace(/^>\s+/, "")
      .replace(/^[-*]\s+/, "")
      .trim();
    if (!cleaned) continue;
    if (/^###\s*(?:Team Roster|Swarm Gateway|Swarm Quiescence)/i.test(cleaned)) continue;
    return cleaned;
  }
  return "";
}

export interface RunTitleInput {
  id?: string;
  label?: string;
  goal?: string;
  turns?: RunTurn[];
}

/**
 * Resolves a human-meaningful single-line display title for a run, skipping generic daemon swarm
 * labels (`无组长蜂群（网关自动编队）` / `无组长蜂群 (3工蜂)`) and prompt boilerplate.
 */
export function formatRunDisplayTitle(run: RunTitleInput | null | undefined): string {
  if (!run) return "";
  const rawLabel = (run.label ?? "").trim();
  const cleanGoal = firstDisplayLine(stripSwarmGoalBoilerplate(run.goal));

  if (rawLabel && !isGenericSwarmLabel(rawLabel)) {
    if (WORKER_AUTO_LABEL_RE.test(rawLabel) && cleanGoal) {
      return `${rawLabel} · ${cleanGoal}`;
    }
    const cleanLabel = firstDisplayLine(stripSwarmGoalBoilerplate(rawLabel));
    if (cleanLabel && !isGenericSwarmLabel(cleanLabel)) {
      return cleanLabel;
    }
  }

  if (cleanGoal) return cleanGoal;

  const firstTurn = run.turns?.[0];
  if (firstTurn) {
    const cleanTurn = firstDisplayLine(
      extractCleanTurnPrompt(firstTurn) || stripSwarmGoalBoilerplate(firstTurn.prompt),
    );
    if (cleanTurn) return cleanTurn;
  }

  if (rawLabel) return rawLabel;
  return (run.id ?? "").trim();
}

/**
 * Maps a raw run ID (or special actor like `human`/`system`) to a readable display name using
 * the family runs list, avoiding bare `run_xxx` IDs and generic swarm gateway placeholder labels.
 */
export function formatMemberDisplayName(
  id: string | undefined | null,
  runs: Run[] = [],
): string {
  const raw = (id ?? "").trim();
  if (!raw || raw === "system") return "系统";
  if (raw === "human") return "人工";

  const hit = runs.find((r) => r.id === raw);
  if (hit) {
    const label = (hit.label ?? "").trim();
    if (hit.depth === 0) {
      if (label && !isGenericSwarmLabel(label)) return label;
      return hit.mode === "swarm" ? "主控入口" : "主控";
    }
    if (label && !isGenericSwarmLabel(label)) return label;
    return hit.id;
  }

  if (raw === "swarm-gateway") return "主控入口";
  return raw;
}

export function extractCleanTurnPrompt(turn: RunTurn): string {
  const actor = (turn.created_by || "human").trim();
  if (actor !== "human") return "";
  const raw = (turn.prompt || "").trim();
  if (!raw) return "";

  // Match real daemon wrapped-prompt templates (Swarm Gateway / Team Lead busy-queued human mail)
  const headingMatch =
    /###\s+(?:Incoming Human Message|Incoming Peer Messages?|Unread Teammate Reports & Mail)[^\n]*\n([\s\S]*)/i.exec(
      raw,
    );
  if (headingMatch) {
    const section = headingMatch[1];
    const lines = section.split("\n");
    const extracted: string[] = [];
    for (const line of lines) {
      const trimmed = line.trim();
      if (/^###\s+/.test(trimmed)) break;
      if (
        /^Answer concisely for the human/i.test(trimmed) ||
        /^Answer the human directly/i.test(trimmed) ||
        /^Reply concisely/i.test(trimmed) ||
        /^Do NOT launch workers/i.test(trimmed)
      ) {
        break;
      }
      if (/^-\s+\[#\d+\s+/.test(trimmed)) continue;
      extracted.push(line.replace(/^ {2}/, ""));
    }
    const clean = extracted.join("\n").trim();
    if (clean) return stripSwarmGoalBoilerplate(clean);
  }

  const marker = raw.indexOf("Human follow-up:");
  if (marker >= 0) {
    return stripSwarmGoalBoilerplate(raw.slice(marker + "Human follow-up:".length).trim());
  }
  const msgMarker = raw.indexOf("### Unread Messages");
  if (msgMarker >= 0) {
    const tail = raw.slice(msgMarker).split("\n").slice(1).join("\n").trim();
    if (tail) return stripSwarmGoalBoilerplate(tail);
  }
  return stripSwarmGoalBoilerplate(raw);
}

export function formatRelativeTime(iso: string | undefined | null, nowMs = Date.now()): string {
  if (!iso) return "";
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return "";
  const diffSec = Math.max(0, Math.floor((nowMs - ts) / 1000));
  if (diffSec < 45) return "刚刚";
  if (diffSec < 3600) return `${Math.floor(diffSec / 60)}分钟前`;
  if (diffSec < 86400) return `${Math.floor(diffSec / 3600)}小时前`;
  if (diffSec < 86400 * 7) return `${Math.floor(diffSec / 86400)}天前`;
  const d = new Date(ts);
  const mm = String(d.getMonth() + 1).padStart(2, "0");
  const dd = String(d.getDate()).padStart(2, "0");
  return `${mm}-${dd}`;
}

export function formatDurationShort(ms: number | undefined | null): string {
  if (!ms || !Number.isFinite(ms) || ms <= 0) return "";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const sec = ms / 1000;
  if (sec < 60) return `${sec.toFixed(sec < 10 ? 1 : 0)}s`;
  const min = Math.floor(sec / 60);
  const rem = Math.round(sec % 60);
  return rem > 0 ? `${min}m${rem}s` : `${min}m`;
}

export function sortProjectsByActivity(projects: Project[], runs: Run[]): Array<{ project: Project; runCount: number; activeCount: number }> {
  const rootById = buildRootRunMap(runs);
  const counts = new Map<string, { runCount: number; activeCount: number; latest: string }>();
  for (const r of runs) {
    const root = rootById.get(r.id) ?? r;
    const ownerProjectId = root.project_id;
    const prev = counts.get(ownerProjectId) ?? { runCount: 0, activeCount: 0, latest: "" };
    if (isActiveStatus(r.status)) prev.activeCount += 1;
    if (root.id === r.id) {
      prev.runCount += 1;
      const ts = r.updated_at || r.created_at || "";
      if (ts > prev.latest) prev.latest = ts;
    }
    counts.set(ownerProjectId, prev);
  }
  return projects
    .map((project) => {
      const stat = counts.get(project.id);
      return {
        project,
        runCount: stat?.runCount ?? 0,
        activeCount: stat?.activeCount ?? 0,
        latest: stat?.latest ?? "",
      };
    })
    .sort((a, b) => {
      if (a.activeCount !== b.activeCount) return b.activeCount - a.activeCount;
      if (a.runCount !== b.runCount) return b.runCount - a.runCount;
      if (a.latest !== b.latest) return b.latest.localeCompare(a.latest);
      return a.project.name.localeCompare(b.project.name);
    })
    .map(({ project, runCount, activeCount }) => ({ project, runCount, activeCount }));
}

export function runDisplayModel(r: Run): string {
  if (r.model && r.model.trim()) return r.model.trim();
  const agent = runDisplayAgent(r);
  if (agent === "agy") return "gemini-4-neon-high";
  return "group/deepseek1214";
}

export function formatTokensCompact(tokens: number): string {
  if (!Number.isFinite(tokens) || tokens <= 0) return "0";
  if (tokens >= 1_000_000) return `${(tokens / 1_000_000).toFixed(1)}M`;
  if (tokens >= 1_000) return `${(tokens / 1_000).toFixed(1)}k`;
  return String(Math.round(tokens));
}

export function formatUsd(cost: number): string {
  if (!Number.isFinite(cost) || cost <= 0) return "$0.00";
  if (cost < 0.01) return `$${cost.toFixed(4)}`;
  return `$${cost.toFixed(2)}`;
}

export function summarizeProjectActivity(
  overview: OverviewData | undefined,
  workspaceDirectory: string | undefined | null,
): { project: Project | null; activeRuns: number; pendingApprovals: number } {
  if (!overview) return { project: null, activeRuns: 0, pendingApprovals: 0 };
  const project = matchProjectByDirectory(overview.projects, workspaceDirectory);
  if (!project) return { project: null, activeRuns: 0, pendingApprovals: 0 };
  const rootById = buildRootRunMap(overview.runs);
  let activeRuns = 0;
  for (const r of overview.runs) {
    const ownerProjectId = (rootById.get(r.id) ?? r).project_id;
    if (ownerProjectId === project.id && isActiveStatus(r.status)) activeRuns++;
  }
  let pendingApprovals = 0;
  for (const a of overview.approvals) {
    if (a.status !== "pending") continue;
    const ownerProjectId =
      (a.run_id ? rootById.get(a.run_id)?.project_id : undefined) ?? a.project_id;
    if (ownerProjectId === project.id) pendingApprovals++;
  }
  return { project, activeRuns, pendingApprovals };
}

export interface ComposerPillDisplay {
  label: string;
  icon: "Hexagon" | "ShieldAlert";
  projectId: string | null;
}

/**
 * Resolves the workspace composer pill state. When the workspace matches a registered project,
 * counts strictly reflect that project (never falling back to global active runs). When unmatched,
 * the pill stays clean without duplicating global sidebar counts.
 */
export function resolveComposerPillDisplay(
  overview: OverviewData | null | undefined,
  online: boolean,
  workspaceDirectory: string | undefined | null,
): ComposerPillDisplay {
  if (!online && !overview) {
    return { label: "Ensemble", icon: "Hexagon", projectId: null };
  }
  const { project, activeRuns, pendingApprovals } = summarizeProjectActivity(
    overview ?? undefined,
    workspaceDirectory,
  );
  if (!project) {
    return { label: "Ensemble", icon: "Hexagon", projectId: null };
  }
  if (pendingApprovals > 0) {
    return { label: `Ensemble · ${pendingApprovals} 待审`, icon: "ShieldAlert", projectId: project.id };
  }
  if (activeRuns > 0) {
    return { label: `Ensemble · ${activeRuns} 运行中`, icon: "Hexagon", projectId: project.id };
  }
  return { label: "Ensemble", icon: "Hexagon", projectId: project.id };
}

export function isSwarmDeliverSettled(root: Run, children: Run[]): boolean {
  if (root.mode !== "swarm") return false;
  return isTerminalStatus(root.status) && children.every((c) => isTerminalStatus(c.status));
}

export type SwarmDeliverMode = "gateway" | "blackboard";

export const MAX_SWARM_WORKERS = 16;

export interface SwarmWakeOption {
  value: number;
  label: string;
}

export function normalizeSwarmDeliver(value: unknown): SwarmDeliverMode {
  return value === "blackboard" ? "blackboard" : "gateway";
}

export function normalizeSwarmWakeWorkers(value: unknown): number {
  const n = typeof value === "number" ? value : Number(value);
  if (!Number.isInteger(n)) return 0;
  if (n === -1 || (n >= 0 && n <= MAX_SWARM_WORKERS)) return n;
  return 0;
}

/**
 * Builds dynamic wake/scale options from the swarm's depth-1 pool size:
 * auto (scale by tasks), shrink-wake (1/2), full pool (-1), and scale-up tiers up to 16.
 */
export function buildSwarmWakeOptions(poolSize: number, selectedValue?: number): SwarmWakeOption[] {
  const pool = Math.max(0, Math.min(MAX_SWARM_WORKERS, Math.floor(poolSize)));
  const opts: SwarmWakeOption[] = [{ value: 0, label: "自动" }];
  const seen = new Set<number>([0]);
  const pushOpt = (value: number, label: string) => {
    if (seen.has(value)) return;
    seen.add(value);
    opts.push({ value, label });
  };

  if (pool >= 1) pushOpt(1, "1人");
  if (pool >= 2) pushOpt(2, "2人");
  if (pool > 0) pushOpt(-1, `全队 (${pool}人)`);

  const expandCandidates: number[] = [];
  if (pool > 0 && pool + 2 <= MAX_SWARM_WORKERS) expandCandidates.push(pool + 2);
  for (const tier of [4, 6, 8, 12, 16]) {
    if (tier > pool && tier <= MAX_SWARM_WORKERS) expandCandidates.push(tier);
  }
  const uniqueExpand = Array.from(new Set(expandCandidates))
    .sort((a, b) => a - b)
    .slice(0, 3);
  for (const target of uniqueExpand) {
    pushOpt(target, `扩至 ${target}人`);
  }

  if (
    typeof selectedValue === "number" &&
    selectedValue >= 1 &&
    selectedValue <= MAX_SWARM_WORKERS &&
    !seen.has(selectedValue)
  ) {
    pushOpt(selectedValue, selectedValue > pool ? `扩至 ${selectedValue}人` : `${selectedValue}人`);
  }
  return opts;
}

export function resolveEffectiveSwarmDeliver(
  deliver: SwarmDeliverMode,
  canDeliverBlackboard: boolean,
): SwarmDeliverMode {
  if (!canDeliverBlackboard) return "gateway";
  return normalizeSwarmDeliver(deliver);
}

let rememberedSwarmDeliver: SwarmDeliverMode = "gateway";
let rememberedSwarmWakeWorkers = 0;

export function getRememberedSwarmDeliverPrefs(): {
  deliver: SwarmDeliverMode;
  wakeWorkers: number;
} {
  return {
    deliver: rememberedSwarmDeliver,
    wakeWorkers: rememberedSwarmWakeWorkers,
  };
}

export function rememberSwarmDeliver(deliver: SwarmDeliverMode): SwarmDeliverMode {
  rememberedSwarmDeliver = normalizeSwarmDeliver(deliver);
  return rememberedSwarmDeliver;
}

export function rememberSwarmWakeWorkers(wakeWorkers: number): number {
  rememberedSwarmWakeWorkers = normalizeSwarmWakeWorkers(wakeWorkers);
  return rememberedSwarmWakeWorkers;
}

export function resetRememberedSwarmDeliverPrefs(): void {
  rememberedSwarmDeliver = "gateway";
  rememberedSwarmWakeWorkers = 0;
}

export function getSwarmDeliverLabel(deliver: SwarmDeliverMode, settled: boolean): string {
  if (deliver === "blackboard") return "投递黑板";
  return settled ? "问入口/补查" : "只读问入口";
}

export function resetIncompatibleModel(nextAgent: string, currentModel: string): string {
  const lm = currentModel.toLowerCase();
  if ((nextAgent === "" || nextAgent === "agy") && (lm.startsWith("group/deepseek") || lm.startsWith("claude-") || lm.startsWith("gpt-"))) {
    return "";
  }
  if (nextAgent === "claude" && (lm.startsWith("gemini-") || lm.startsWith("gpt-"))) {
    return "";
  }
  if (nextAgent === "codex" && (lm.startsWith("gemini-") || lm.startsWith("claude-"))) {
    return "";
  }
  return currentModel;
}

export type NewRunMode = "swarm" | "team";
export type NewRunAgent = "" | "claude" | "codex";
export type NewRunSandbox = "" | "readonly";

export interface NewRunFormPrefs {
  mode: NewRunMode;
  workers: number;
  agent: NewRunAgent;
  model: string;
  sandbox: NewRunSandbox;
  showAdvanced: boolean;
  goalDraft: string;
}

const VALID_NEW_RUN_WORKERS = new Set([0, 2, 3, 4, 6]);
const VALID_NEW_RUN_MODELS = new Set([
  "",
  "gemini-4-neon-xhigh",
  "gemini-4-neon-medium",
  "group/deepseek1214",
]);

export function normalizeNewRunMode(value: unknown): NewRunMode {
  return value === "team" ? "team" : "swarm";
}

export function normalizeNewRunWorkers(value: unknown): number {
  const n = typeof value === "number" ? value : Number(value);
  return VALID_NEW_RUN_WORKERS.has(n) ? n : 0;
}

export function normalizeNewRunAgent(value: unknown): NewRunAgent {
  if (value === "claude" || value === "codex") return value;
  return "";
}

export function normalizeNewRunModel(value: unknown): string {
  return typeof value === "string" && VALID_NEW_RUN_MODELS.has(value) ? value : "";
}

export function normalizeNewRunSandbox(value: unknown): NewRunSandbox {
  return value === "readonly" ? "readonly" : "";
}

function inferCompatibleAgentForModel(currentAgent: NewRunAgent, model: string): NewRunAgent {
  if (!model || resetIncompatibleModel(currentAgent, model) !== "") return currentAgent;
  const lm = model.toLowerCase();
  if (lm.startsWith("gemini-")) return "";
  if (lm.startsWith("group/deepseek") || lm.startsWith("claude-")) return "claude";
  if (lm.startsWith("gpt-")) return "codex";
  return currentAgent;
}

function defaultNewRunFormPrefs(): NewRunFormPrefs {
  return {
    mode: "swarm",
    workers: 0,
    agent: "",
    model: "",
    sandbox: "",
    showAdvanced: false,
    goalDraft: "",
  };
}

let rememberedNewRunFormPrefs: NewRunFormPrefs = defaultNewRunFormPrefs();

export function getRememberedNewRunFormPrefs(): NewRunFormPrefs {
  return { ...rememberedNewRunFormPrefs };
}

export function rememberNewRunFormPrefs(patch: Partial<NewRunFormPrefs>): NewRunFormPrefs {
  const next: NewRunFormPrefs = { ...rememberedNewRunFormPrefs };
  if (patch.mode !== undefined) next.mode = normalizeNewRunMode(patch.mode);
  if (patch.workers !== undefined) next.workers = normalizeNewRunWorkers(patch.workers);
  if (patch.sandbox !== undefined) next.sandbox = normalizeNewRunSandbox(patch.sandbox);
  if (patch.showAdvanced !== undefined) next.showAdvanced = Boolean(patch.showAdvanced);
  if (patch.goalDraft !== undefined) {
    next.goalDraft = typeof patch.goalDraft === "string" ? patch.goalDraft : "";
  }

  const hasAgentPatch = patch.agent !== undefined;
  const hasModelPatch = patch.model !== undefined;
  if (hasAgentPatch && hasModelPatch) {
    next.agent = normalizeNewRunAgent(patch.agent);
    next.model = resetIncompatibleModel(next.agent, normalizeNewRunModel(patch.model));
  } else if (hasAgentPatch) {
    next.agent = normalizeNewRunAgent(patch.agent);
    next.model = resetIncompatibleModel(next.agent, next.model);
  } else if (hasModelPatch) {
    next.model = normalizeNewRunModel(patch.model);
    next.agent = inferCompatibleAgentForModel(next.agent, next.model);
  }

  rememberedNewRunFormPrefs = next;
  return { ...rememberedNewRunFormPrefs };
}

export function clearRememberedNewRunGoalDraft(): void {
  rememberedNewRunFormPrefs = { ...rememberedNewRunFormPrefs, goalDraft: "" };
}

export function resetRememberedNewRunFormPrefs(): void {
  rememberedNewRunFormPrefs = defaultNewRunFormPrefs();
}

export type RunListScope = "all" | "active" | "archived";

export interface ConsolePrefs {
  listScope: RunListScope;
  projectFilter: string;
  selectedRunId: string | null;
}

export function normalizeRunListScope(value: unknown): RunListScope {
  if (value === "active" || value === "archived") return value;
  return "all";
}

export function normalizeProjectFilter(value: unknown, projects?: Project[]): string {
  const trimmed = typeof value === "string" ? value.trim() : "";
  if (!trimmed || trimmed === "all") return "all";
  if (projects && projects.length > 0 && !projects.some((p) => p.id === trimmed)) {
    return "all";
  }
  return trimmed;
}

let rememberedConsolePrefs: ConsolePrefs = {
  listScope: "all",
  projectFilter: "all",
  selectedRunId: null,
};

export function getRememberedConsolePrefs(): ConsolePrefs {
  return { ...rememberedConsolePrefs };
}

export function rememberConsoleListScope(scope: RunListScope): RunListScope {
  const normalized = normalizeRunListScope(scope);
  rememberedConsolePrefs = { ...rememberedConsolePrefs, listScope: normalized };
  return normalized;
}

export function rememberConsoleProjectFilter(projectFilter: string): string {
  const normalized = normalizeProjectFilter(projectFilter);
  rememberedConsolePrefs = { ...rememberedConsolePrefs, projectFilter: normalized };
  return normalized;
}

export function rememberConsoleSelectedRunId(runId: string | null): string | null {
  const normalized = typeof runId === "string" && runId.trim() ? runId.trim() : null;
  rememberedConsolePrefs = { ...rememberedConsolePrefs, selectedRunId: normalized };
  return normalized;
}

export function resetRememberedConsolePrefs(): void {
  rememberedConsolePrefs = {
    listScope: "all",
    projectFilter: "all",
    selectedRunId: null,
  };
}

export type DetailSection = "summary" | "turns" | "members" | "board";

export function normalizeDetailSection(value: unknown): DetailSection {
  if (value === "turns" || value === "members" || value === "board") return value;
  return "summary";
}

const MAX_REMEMBERED_STEER_DRAFTS = 32;
let rememberedDetailSection: DetailSection = "summary";
const rememberedSteerDrafts = new Map<string, string>();

export function getRememberedDetailSection(): DetailSection {
  return rememberedDetailSection;
}

export function rememberDetailSection(section: DetailSection): DetailSection {
  rememberedDetailSection = normalizeDetailSection(section);
  return rememberedDetailSection;
}

export function getRememberedSteerDraft(runId: string): string {
  const key = (runId ?? "").trim();
  if (!key) return "";
  return rememberedSteerDrafts.get(key) ?? "";
}

export function rememberSteerDraft(runId: string, text: string): void {
  const key = (runId ?? "").trim();
  if (!key) return;
  if (!text) {
    rememberedSteerDrafts.delete(key);
    return;
  }
  rememberedSteerDrafts.delete(key);
  rememberedSteerDrafts.set(key, text);
  while (rememberedSteerDrafts.size > MAX_REMEMBERED_STEER_DRAFTS) {
    const oldest = rememberedSteerDrafts.keys().next().value;
    if (oldest === undefined) break;
    rememberedSteerDrafts.delete(oldest);
  }
}

export function clearRememberedSteerDraft(runId: string): void {
  const key = (runId ?? "").trim();
  if (!key) return;
  rememberedSteerDrafts.delete(key);
}

export function getRememberedSteerDraftCount(): number {
  return rememberedSteerDrafts.size;
}

export function resetRememberedRunDetailPrefs(): void {
  rememberedDetailSection = "summary";
  rememberedSteerDrafts.clear();
}

const MAX_REMEMBERED_WORKSPACE_PREFS = 64;
const rememberedWorkspaceShowGlobal = new Map<string, boolean>();

export function getRememberedWorkspaceShowGlobal(workspaceId: string): boolean {
  const key = (workspaceId ?? "").trim();
  if (!key) return false;
  return rememberedWorkspaceShowGlobal.get(key) === true;
}

export function rememberWorkspaceShowGlobal(workspaceId: string, showGlobal: boolean): boolean {
  const key = (workspaceId ?? "").trim();
  const normalized = Boolean(showGlobal);
  if (!key) return normalized;
  rememberedWorkspaceShowGlobal.delete(key);
  rememberedWorkspaceShowGlobal.set(key, normalized);
  while (rememberedWorkspaceShowGlobal.size > MAX_REMEMBERED_WORKSPACE_PREFS) {
    const oldest = rememberedWorkspaceShowGlobal.keys().next().value;
    if (oldest === undefined) break;
    rememberedWorkspaceShowGlobal.delete(oldest);
  }
  return normalized;
}

export function resetRememberedWorkspacePrefs(): void {
  rememberedWorkspaceShowGlobal.clear();
}

export function resetAllRememberedUiPrefs(): void {
  resetRememberedSwarmDeliverPrefs();
  resetRememberedNewRunFormPrefs();
  resetRememberedConsolePrefs();
  resetRememberedRunDetailPrefs();
  resetRememberedWorkspacePrefs();
}
