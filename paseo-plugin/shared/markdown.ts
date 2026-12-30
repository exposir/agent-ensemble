export type TableAlign = "left" | "center" | "right";

export type MarkdownBlock =
  | { kind: "heading"; level: 1 | 2 | 3 | 4 | 5 | 6; text: string }
  | { kind: "code"; lang: string; text: string }
  | { kind: "rule" }
  | { kind: "table"; headers: string[]; aligns: TableAlign[]; rows: string[][] }
  | { kind: "listItem"; marker: string; indent: number; checked?: boolean; text: string }
  | { kind: "quote"; lines: string[] }
  | { kind: "paragraph"; text: string };

export type InlineToken =
  | { kind: "text"; text: string }
  | { kind: "boldItalic"; text: string }
  | { kind: "bold"; text: string }
  | { kind: "italic"; text: string }
  | { kind: "strike"; text: string }
  | { kind: "code"; text: string }
  | { kind: "link"; text: string; url: string };

/**
 * Splits a GFM table row into cells while preserving escaped pipes (\|)
 * and pipes inside inline code spans (`a|b`).
 */
export function splitTableRow(rawLine: string): string[] {
  let line = rawLine.trim();
  if (line.startsWith("|")) line = line.slice(1);
  if (line.endsWith("|") && !line.endsWith("\\|")) line = line.slice(0, -1);

  const cells: string[] = [];
  let cur = "";
  let inCode = false;
  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (ch === "\\" && i + 1 < line.length && line[i + 1] === "|" && !inCode) {
      cur += "|";
      i++;
      continue;
    }
    if (ch === "`") {
      inCode = !inCode;
      cur += ch;
      continue;
    }
    if (ch === "|" && !inCode) {
      cells.push(cur.trim());
      cur = "";
      continue;
    }
    cur += ch;
  }
  cells.push(cur.trim());
  return cells;
}

/**
 * Checks whether a line is a valid GFM table delimiter row (e.g. `|---|:---:|---:|`).
 * Returns column alignments if valid, or null otherwise.
 */
export function parseTableSeparator(rawLine: string): TableAlign[] | null {
  const trimmed = rawLine.trim();
  if (!trimmed.includes("|") || !trimmed.includes("-")) return null;
  const cells = splitTableRow(trimmed);
  if (cells.length === 0) return null;
  const aligns: TableAlign[] = [];
  for (const cell of cells) {
    const c = cell.trim();
    if (!/^:?-{1,}:?$/.test(c)) return null;
    if (c.startsWith(":") && c.endsWith(":")) aligns.push("center");
    else if (c.endsWith(":")) aligns.push("right");
    else aligns.push("left");
  }
  return aligns;
}

function isPotentialTableRow(line: string): boolean {
  const trimmed = line.trim();
  if (!trimmed) return false;
  return trimmed.includes("|");
}

function padRowCells(cells: string[], count: number): string[] {
  if (cells.length === count) return cells;
  if (cells.length > count) return cells.slice(0, count);
  return [...cells, ...Array.from({ length: count - cells.length }, () => "")];
}

function matchCodeFenceOpen(
  trimmed: string,
): { char: "`" | "~"; len: number; lang: string } | null {
  const bt = /^(`{3,})([^`]*)$/.exec(trimmed);
  if (bt) {
    const info = bt[2].trim();
    return {
      char: "`",
      len: bt[1].length,
      lang: info ? info.split(/\s+/)[0] : "",
    };
  }
  const td = /^(~{3,})(.*)$/.exec(trimmed);
  if (td) {
    const info = td[2].trim();
    return {
      char: "~",
      len: td[1].length,
      lang: info ? info.split(/\s+/)[0] : "",
    };
  }
  return null;
}

export function parseMarkdownBlocks(input: string): MarkdownBlock[] {
  const lines = input.replace(/\r\n/g, "\n").split("\n");
  const blocks: MarkdownBlock[] = [];

  let fenceChar: "`" | "~" | null = null;
  let fenceLen = 0;
  let codeLang = "";
  let codeLines: string[] = [];
  let paraLines: string[] = [];
  let quoteLines: string[] = [];

  const flushPara = () => {
    if (paraLines.length > 0) {
      blocks.push({ kind: "paragraph", text: paraLines.join("\n") });
      paraLines = [];
    }
  };

  const flushQuote = () => {
    if (quoteLines.length > 0) {
      blocks.push({ kind: "quote", lines: quoteLines });
      quoteLines = [];
    }
  };

  for (let i = 0; i < lines.length; i++) {
    const rawLine = lines[i];
    const trimmed = rawLine.trim();

    if (fenceChar) {
      const closeRe = fenceChar === "`" ? new RegExp(`^\`{${fenceLen},}\\s*$`) : new RegExp(`^~{${fenceLen},}\\s*$`);
      if (closeRe.test(trimmed)) {
        blocks.push({ kind: "code", lang: codeLang, text: codeLines.join("\n") });
        fenceChar = null;
        fenceLen = 0;
        codeLang = "";
        codeLines = [];
      } else {
        codeLines.push(rawLine);
      }
      continue;
    }

    const fenceOpen = matchCodeFenceOpen(trimmed);
    if (fenceOpen) {
      flushPara();
      flushQuote();
      fenceChar = fenceOpen.char;
      fenceLen = fenceOpen.len;
      codeLang = fenceOpen.lang;
      codeLines = [];
      continue;
    }

    if (!trimmed) {
      flushPara();
      flushQuote();
      continue;
    }

    if (trimmed.startsWith(">")) {
      flushPara();
      quoteLines.push(trimmed.replace(/^>\s?/, ""));
      continue;
    }
    flushQuote();

    // GFM Table: header row followed immediately by separator row
    if (isPotentialTableRow(rawLine) && i + 1 < lines.length) {
      const aligns = parseTableSeparator(lines[i + 1]);
      if (aligns && aligns.length > 0) {
        const headers = splitTableRow(rawLine);
        if (headers.length > 0 && Math.abs(headers.length - aligns.length) <= 1) {
          flushPara();
          const colCount = headers.length;
          const normAligns: TableAlign[] = Array.from({ length: colCount }, (_, idx) => aligns[idx] ?? "left");
          const rows: string[][] = [];
          i += 1; // advance to separator
          while (i + 1 < lines.length) {
            const nextLine = lines[i + 1];
            const nextTrim = nextLine.trim();
            if (!nextTrim || !nextTrim.includes("|")) break;
            if (/^(`{3,}|~{3,})/.test(nextTrim) || /^#{1,6}\s+/.test(nextTrim) || nextTrim.startsWith(">")) break;
            rows.push(padRowCells(splitTableRow(nextLine), colCount));
            i += 1;
          }
          blocks.push({ kind: "table", headers, aligns: normAligns, rows });
          continue;
        }
      }
    }

    if (/^(-{3,}|\*{3,}|_{3,})$/.test(trimmed)) {
      flushPara();
      blocks.push({ kind: "rule" });
      continue;
    }

    const hMatch = /^(#{1,6})\s+(.*)$/.exec(trimmed);
    if (hMatch) {
      flushPara();
      const level = Math.min(6, hMatch[1].length) as 1 | 2 | 3 | 4 | 5 | 6;
      blocks.push({ kind: "heading", level, text: hMatch[2].replace(/\s+#+$/, "").trim() });
      continue;
    }

    const leadingSpaces = rawLine.length - rawLine.trimStart().length;
    const indent = Math.min(4, Math.floor(leadingSpaces / 2));

    const taskMatch = /^[-*+]\s+\[([ xX])\]\s+(.*)$/.exec(trimmed);
    if (taskMatch) {
      flushPara();
      blocks.push({
        kind: "listItem",
        marker: taskMatch[1].toLowerCase() === "x" ? "☑" : "☐",
        indent,
        checked: taskMatch[1].toLowerCase() === "x",
        text: taskMatch[2].trim(),
      });
      continue;
    }

    const bulletMatch = /^([-*+])\s+(.*)$/.exec(trimmed);
    if (bulletMatch) {
      flushPara();
      blocks.push({
        kind: "listItem",
        marker: indent > 0 ? "◦" : "•",
        indent,
        text: bulletMatch[2].trim(),
      });
      continue;
    }

    const numMatch = /^(\d{1,3}\.)\s+(.*)$/.exec(trimmed);
    if (numMatch) {
      flushPara();
      blocks.push({
        kind: "listItem",
        marker: numMatch[1],
        indent,
        text: numMatch[2].trim(),
      });
      continue;
    }

    paraLines.push(rawLine);
  }

  if (fenceChar && codeLines.length > 0) {
    blocks.push({ kind: "code", lang: codeLang, text: codeLines.join("\n") });
  }
  flushQuote();
  flushPara();
  return blocks;
}

export function parseInlineTokens(text: string): InlineToken[] {
  const tokens: InlineToken[] = [];
  const re =
    /(`[^`\n]+`|!\[[^\]\n]*\]\([^)\n]+\)|\[[^\]\n]+\]\([^)\n]+\)|\*\*\*[^*\n]+\*\*\*|\*\*[^*\n]+\*\*|__[^_\n]+__|~~[^~\n]+~~|\*[^*\s\n](?:[^*\n]*[^*\s\n])?\*|(?<![A-Za-z0-9_])_[^_\s\n](?:[^_\n]*[^_\s\n])?_(?![A-Za-z0-9_])|https?:\/\/[^\s<>()，。、；：！？）】》」』]+[^\s<>().,;:!?"'\]，。、；：！？）】》」』])/g;
  let last = 0;
  let m: RegExpExecArray | null;
  while ((m = re.exec(text)) !== null) {
    if (m.index > last) {
      tokens.push({ kind: "text", text: text.slice(last, m.index) });
    }
    const raw = m[0];
    if (raw.startsWith("`") && raw.endsWith("`")) {
      tokens.push({ kind: "code", text: raw.slice(1, -1) });
    } else if (raw.startsWith("![")) {
      const mid = raw.indexOf("](");
      const alt = mid > 2 ? raw.slice(2, mid).trim() : "";
      const url = mid > 1 ? raw.slice(mid + 2, -1).trim() : "";
      tokens.push({ kind: "link", text: alt ? `[图片: ${alt}]` : "[图片]", url });
    } else if (raw.startsWith("[")) {
      const mid = raw.indexOf("](");
      const label = mid > 1 ? raw.slice(1, mid) : raw;
      const url = mid > 1 ? raw.slice(mid + 2, -1).trim() : "";
      tokens.push({ kind: "link", text: label, url });
    } else if (raw.startsWith("***") && raw.endsWith("***") && raw.length > 6) {
      tokens.push({ kind: "boldItalic", text: raw.slice(3, -3) });
    } else if ((raw.startsWith("**") && raw.endsWith("**")) || (raw.startsWith("__") && raw.endsWith("__"))) {
      tokens.push({ kind: "bold", text: raw.slice(2, -2) });
    } else if (raw.startsWith("~~") && raw.endsWith("~~")) {
      tokens.push({ kind: "strike", text: raw.slice(2, -2) });
    } else if ((raw.startsWith("*") && raw.endsWith("*")) || (raw.startsWith("_") && raw.endsWith("_"))) {
      tokens.push({ kind: "italic", text: raw.slice(1, -1) });
    } else if (raw.startsWith("http://") || raw.startsWith("https://")) {
      tokens.push({ kind: "link", text: raw, url: raw });
    } else {
      tokens.push({ kind: "text", text: raw });
    }
    last = m.index + raw.length;
  }
  if (last < text.length) {
    tokens.push({ kind: "text", text: text.slice(last) });
  }
  return tokens;
}

/**
 * Truncates long Markdown cleanly at block boundaries so GFM tables,
 * fenced code blocks, and inline emphasis are never sliced in half.
 */
export function truncateMarkdownSafely(
  input: string,
  maxChars = 2400,
): { text: string; truncated: boolean } {
  if (input.length <= maxChars) return { text: input, truncated: false };

  const lines = input.replace(/\r\n/g, "\n").split("\n");
  const out: string[] = [];
  let charCount = 0;
  let fenceChar: "`" | "~" | null = null;
  let fenceLen = 0;
  let inTable = false;
  const softLimit = maxChars + 1200;

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const trimmed = line.trim();

    // Update fence state
    if (fenceChar) {
      out.push(line);
      charCount += line.length + 1;
      const closeRe = fenceChar === "`" ? new RegExp(`^\`{${fenceLen},}\\s*$`) : new RegExp(`^~{${fenceLen},}\\s*$`);
      if (closeRe.test(trimmed)) {
        fenceChar = null;
        fenceLen = 0;
        if (charCount >= maxChars) break;
      } else if (charCount >= softLimit) {
        out.push(fenceChar.repeat(fenceLen));
        fenceChar = null;
        fenceLen = 0;
        break;
      }
      continue;
    }

    const fenceOpen = matchCodeFenceOpen(trimmed);
    if (fenceOpen) {
      if (charCount >= maxChars && out.length > 0) break;
      fenceChar = fenceOpen.char;
      fenceLen = fenceOpen.len;
      inTable = false;
      out.push(line);
      charCount += line.length + 1;
      continue;
    }

    // Track table state
    const startingTable = !inTable && isPotentialTableRow(line) && i + 1 < lines.length && parseTableSeparator(lines[i + 1]) !== null;
    if (startingTable) {
      if (charCount >= maxChars && out.length > 0) break;
      inTable = true;
      out.push(line, lines[i + 1]);
      charCount += line.length + lines[i + 1].length + 2;
      i += 1;
      continue;
    }

    if (inTable) {
      if (!trimmed || !trimmed.includes("|") || /^#{1,6}\s+/.test(trimmed)) {
        inTable = false;
        if (charCount >= maxChars) break;
      } else {
        out.push(line);
        charCount += line.length + 1;
        if (charCount >= softLimit) break;
        continue;
      }
    }

    // Break cleanly before a new heading or at a blank line once past maxChars
    if (charCount >= maxChars && (!trimmed || /^#{1,6}\s+/.test(trimmed))) {
      break;
    }

    out.push(line);
    charCount += line.length + 1;

    if (charCount >= softLimit) break;
  }

  const joined = out.join("\n").trimEnd();
  if (joined.length >= input.trimEnd().length) {
    return { text: input, truncated: false };
  }
  return { text: joined, truncated: true };
}

/**
 * Produces a crisp plain-text snippet for 1-3 line list cards by stripping
 * Markdown syntax (headings, table pipes/separators, bold/italic/strike, links).
 */
export function stripMarkdownToPlain(input: string): string {
  if (!input) return "";
  const lines = input.replace(/\r\n/g, "\n").split("\n");
  const clean: string[] = [];
  for (const raw of lines) {
    const trimmed = raw.trim();
    if (!trimmed) continue;
    if (/^(`{3,}|~{3,})/.test(trimmed)) continue;
    if (/^(-{3,}|\*{3,}|_{3,})$/.test(trimmed)) continue;
    if (parseTableSeparator(trimmed)) continue;

    let text = trimmed;
    if (text.startsWith("|") || text.endsWith("|")) {
      text = splitTableRow(text).filter(Boolean).join(" · ");
    }
    text = text
      .replace(/^#{1,6}\s+/, "")
      .replace(/^>\s?/, "")
      .replace(/^[-*+]\s+\[[ xX]\]\s+/, "")
      .replace(/^[-*+]\s+/, "")
      .replace(/!\[([^\]]*)\]\([^)]+\)/g, "$1")
      .replace(/\[([^\]]+)\]\([^)]+\)/g, "$1")
      .replace(/(\*\*\*|\*\*|__|~~|`)/g, "")
      .trim();
    if (text) clean.push(text);
  }
  return clean.join(" ");
}
