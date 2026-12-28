// [INPUT]: 无外部运行时依赖，纯前端 Prompt 解析与系统唤醒摘要函数
// [OUTPUT]: 导出 isSystemWakeActor、formatPromptSize、summarizeSystemWakePrompt 与 extractWrappedHumanPrompt
// [POS]: web/src/lib 的多轮 Prompt 语义解析工具，供 CenterWorkspace 渲染人类追问与折叠系统唤醒上下文
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md

const SYSTEM_WAKE_ACTORS = new Set([
  "team-quiesced",
  "mailbox",
  "task-board",
  "followup-wave",
]);

export function isSystemWakeActor(
  createdBy: string | undefined,
  isFirst: boolean,
): boolean {
  const actor = (createdBy || "").trim().toLowerCase();
  const isSystem =
    SYSTEM_WAKE_ACTORS.has(actor) ||
    actor.startsWith("peer:") ||
    actor.startsWith("schedule:");
  if (!isSystem) return false;
  if (!isFirst) return true;
  return actor.startsWith("schedule:");
}

export function formatPromptSize(raw: string): string {
  const bytes = new Blob([raw]).size;
  return bytes >= 1024 ? `${(bytes / 1024).toFixed(1)} KB` : `${bytes} B`;
}

export function summarizeSystemWakePrompt(
  createdBy: string | undefined,
  raw: string,
): string {
  const actor = (createdBy || "").trim().toLowerCase();
  let kind = "唤醒上下文";
  if (actor === "team-quiesced") kind = "收敛汇总上下文";
  else if (actor === "mailbox") kind = "信箱唤醒上下文";
  else if (actor === "task-board") kind = "任务解锁唤醒上下文";
  else if (actor === "followup-wave") kind = "二次补查唤醒上下文";
  else if (actor.startsWith("peer:")) kind = "同伴质询上下文";
  else if (actor.startsWith("schedule:")) kind = "定时巡航上下文";
  return `系统自动注入${kind} · ${formatPromptSize(raw)}`;
}

// extractWrappedHumanPrompt unwraps busy-queued human follow-up messages that the daemon wrapped
// in a system roster/taskboard template (`### Swarm Gateway — Human Follow-up` or `### Team Roster`)
// so the user's bubble displays their actual message cleanly while tucking the system wrapper away.
export function extractWrappedHumanPrompt(
  raw: string,
): { humanText: string; systemContext: string } | null {
  const trimmed = (raw || "").trim();
  if (
    !trimmed.startsWith("### Swarm Gateway — Human Follow-up") &&
    !trimmed.startsWith("### Team Roster")
  ) {
    return null;
  }
  const headingRe =
    /^### (?:Incoming (?:Human|Peer) Messages?|Unread Teammate Reports & Mail)\s*$/m;
  const match = headingRe.exec(trimmed);
  if (!match) return null;
  let section = trimmed.slice(match.index + match[0].length);
  const nextSection = section.search(/\n### /);
  if (nextSection >= 0) section = section.slice(0, nextSection);
  const footerRe =
    /\n\n(?:Answer concisely|Answer the human directly|Respond directly|If the human|Do NOT )/m;
  const footerIdx = section.search(footerRe);
  if (footerIdx >= 0) section = section.slice(0, footerIdx);

  const lines = section.trim().split("\n");
  const bodies: string[] = [];
  let cur: string[] = [];
  let includeCur = true;
  let sawAnyHeader = false;
  for (const line of lines) {
    const hdr = /^- \[#\d+ [^\]]+\]\s*([^:]+):\s*$/.exec(line);
    if (hdr) {
      if (sawAnyHeader && includeCur && cur.length > 0) {
        bodies.push(cur.join("\n").trim());
      }
      sawAnyHeader = true;
      includeCur = hdr[1].trim().toLowerCase() === "human";
      cur = [];
      continue;
    }
    if (!sawAnyHeader || includeCur) {
      cur.push(line.startsWith("  ") ? line.slice(2) : line);
    }
  }
  if (includeCur && cur.length > 0) bodies.push(cur.join("\n").trim());
  const humanText = bodies.filter(Boolean).join("\n\n").trim();
  if (!humanText) return null;
  return { humanText, systemContext: trimmed };
}
