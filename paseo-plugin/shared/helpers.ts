import type { OverviewData, Post, Project, Run, RunTurn, TeamTask } from "./contracts";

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
  totalCostUsd: number;
  totalTokens: number;
  settled: boolean;
}

export function groupRunFamilies(runs: Run[], projectId?: string | null): RunFamilyGroup[] {
  const filtered = projectId ? runs.filter((r) => r.project_id === projectId) : runs;
  const byId = new Map<string, Run>();
  for (const r of filtered) byId.set(r.id, r);

  const rootOf = (r: Run): string => {
    let cur = r;
    const seen = new Set<string>();
    while (cur.parent_run_id && !seen.has(cur.id)) {
      seen.add(cur.id);
      const parent = byId.get(cur.parent_run_id);
      if (!parent) break;
      cur = parent;
    }
    return cur.id;
  };

  const groups = new Map<string, { root: Run; children: Run[] }>();
  for (const r of filtered) {
    if (r.depth === 0 || !r.parent_run_id || !byId.has(r.parent_run_id)) {
      if (!groups.has(r.id)) groups.set(r.id, { root: r, children: [] });
    }
  }
  for (const r of filtered) {
    const rid = rootOf(r);
    if (rid === r.id) continue;
    const g = groups.get(rid);
    if (g) g.children.push(r);
  }

  const out: RunFamilyGroup[] = [];
  for (const { root, children } of groups.values()) {
    children.sort((a, b) => (a.label || a.id).localeCompare(b.label || b.id));
    const members = [root, ...children];
    let activeCount = 0;
    let totalCostUsd = 0;
    let totalTokens = 0;
    let settled = isTerminalStatus(root.status);
    for (const m of members) {
      if (isActiveStatus(m.status)) activeCount++;
      totalCostUsd += m.cost_usd || 0;
      totalTokens += (m.input_tokens || 0) + (m.output_tokens || 0);
      if (!isTerminalStatus(m.status)) settled = false;
    }
    out.push({ root, children, activeCount, totalCostUsd, totalTokens, settled });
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
  return r.depth === 0 ? "agy" : "claude";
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
  idle: number;
  failed: number;
} {
  let done = 0;
  let active = 0;
  let idle = 0;
  let failed = 0;
  for (const r of runs) {
    if (r.status === "done") done++;
    else if (r.status === "failed" || r.status === "cancelled") failed++;
    else if (isActiveStatus(r.status)) active++;
    else idle++;
  }
  return { total: runs.length, done, active, idle, failed };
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
  const firstLine = prompt.split("\n").find((l) => l.trim().length > 0)?.trim() ?? prompt;
  if (firstLine.startsWith("### Swarm Gateway") || firstLine.startsWith("### Team Roster")) {
    return "人工追问";
  }
  return firstLine.length > 48 ? `${firstLine.slice(0, 48)}…` : firstLine;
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
    if (clean) return clean;
  }

  const marker = raw.indexOf("Human follow-up:");
  if (marker >= 0) {
    return raw.slice(marker + "Human follow-up:".length).trim();
  }
  const msgMarker = raw.indexOf("### Unread Messages");
  if (msgMarker >= 0) {
    const tail = raw.slice(msgMarker).split("\n").slice(1).join("\n").trim();
    if (tail) return tail;
  }
  return raw;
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
  const counts = new Map<string, { runCount: number; activeCount: number; latest: string }>();
  for (const r of runs) {
    const prev = counts.get(r.project_id) ?? { runCount: 0, activeCount: 0, latest: "" };
    if (isActiveStatus(r.status)) prev.activeCount += 1;
    if (r.depth === 0) {
      prev.runCount += 1;
      const ts = r.updated_at || r.created_at || "";
      if (ts > prev.latest) prev.latest = ts;
    }
    counts.set(r.project_id, prev);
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
  let activeRuns = 0;
  for (const r of overview.runs) {
    if (r.project_id === project.id && isActiveStatus(r.status)) activeRuns++;
  }
  let pendingApprovals = 0;
  for (const a of overview.approvals) {
    if (a.project_id === project.id && a.status === "pending") pendingApprovals++;
  }
  return { project, activeRuns, pendingApprovals };
}

export function isSwarmDeliverSettled(root: Run, children: Run[]): boolean {
  if (root.mode !== "swarm") return false;
  return isTerminalStatus(root.status) && children.every((c) => isTerminalStatus(c.status));
}

export function getSwarmDeliverLabel(deliver: "gateway" | "blackboard", settled: boolean): string {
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
