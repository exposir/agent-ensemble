// [INPUT]: 依赖 ../types 的 AttachmentMeta 契约类型
// [OUTPUT]: 导出 formatAttachmentsBlock、appendAttachmentsToPrompt、extractAttachmentsFromPrompt 与 fmtFileSize 纯函数
// [POS]: web/src/lib 的附件提示词编解码层，把本地附件元数据双向映射为可读 Markdown 尾部块
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import type { AttachmentMeta } from "../types";

export const ATTACHMENTS_HEADER =
  "## Attached Files (Inspect directly with Read/image tools)";

export interface ExtractedAttachment {
  kind: "image" | "file";
  name: string;
  meta: string;
  url: string;
  path: string;
}

const ATTACHMENT_LINE_RE =
  /^- \[(image|file)\] (.+?) \(`([^`]+)`, ([^)]+)\) \| url:(\S+) \| path:`(.*)`$/;

export function fmtFileSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  if (bytes < 1024) return `${Math.round(bytes)} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let value = bytes / 1024;
  let unitIdx = 0;
  while (value >= 1024 && unitIdx < units.length - 1) {
    value /= 1024;
    unitIdx += 1;
  }
  const rounded = value >= 10 ? Math.round(value) : Math.round(value * 10) / 10;
  return `${rounded} ${units[unitIdx]}`;
}

export function formatAttachmentsBlock(attachments: AttachmentMeta[]): string {
  if (!attachments.length) return "";
  const lines = attachments.map((att) => {
    const kind = att.is_image ? "image" : "file";
    const mime = att.mime_type || "application/octet-stream";
    return `- [${kind}] ${att.name} (\`${mime}\`, ${fmtFileSize(att.size)}) | url:${att.url} | path:\`${att.path}\``;
  });
  return `${ATTACHMENTS_HEADER}\n${lines.join("\n")}`;
}

export function appendAttachmentsToPrompt(
  text: string,
  attachments: AttachmentMeta[],
): string {
  const base = text.trim();
  if (!attachments.length) return base;
  const block = formatAttachmentsBlock(attachments);
  return base ? `${base}\n\n${block}` : block;
}

function parseAttachmentLine(line: string): ExtractedAttachment | null {
  const m = ATTACHMENT_LINE_RE.exec(line.trim());
  if (!m) return null;
  return {
    kind: m[1] as "image" | "file",
    name: m[2].trim(),
    meta: `${m[3].trim()}, ${m[4].trim()}`,
    url: m[5],
    path: m[6],
  };
}

export function extractAttachmentsFromPrompt(prompt: string): {
  cleanText: string;
  attachments: ExtractedAttachment[];
} {
  const raw = prompt || "";
  const lines = raw.split("\n");
  let headerIdx = -1;
  for (let i = lines.length - 1; i >= 0; i -= 1) {
    if (lines[i].trim() === ATTACHMENTS_HEADER) {
      headerIdx = i;
      break;
    }
  }
  if (headerIdx < 0) return { cleanText: raw, attachments: [] };

  const attachments: ExtractedAttachment[] = [];
  for (let i = headerIdx + 1; i < lines.length; i += 1) {
    const trimmed = lines[i].trim();
    if (!trimmed) continue;
    const parsed = parseAttachmentLine(trimmed);
    if (!parsed) break;
    attachments.push(parsed);
  }
  if (!attachments.length) return { cleanText: raw, attachments: [] };

  const cleanText = lines
    .slice(0, headerIdx)
    .join("\n")
    .replace(/\s+$/, "");
  return { cleanText, attachments };
}
