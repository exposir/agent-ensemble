// [INPUT]: 依赖 react、../../lib/utils、../ErrorBoundary 与 ./CopyButton
// [OUTPUT]: 导出 parseMarkdownBlocks 单调线性块解析器、Block 类型与内置容错边界的 MarkdownView GFM 渲染组件
// [POS]: web/src/components/ui 的结构化富文本渲染器，解析 H1-H6、嵌套围栏代码块、宽约束表格、引用与列表，防范 XSS 与解析死循环
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import React, { useMemo } from "react";

import { cn } from "../../lib/utils";
import { ErrorBoundary } from "../ErrorBoundary";
import { CopyButton } from "./CopyButton";

export type Block =
  | { type: "code"; lang: string; content: string }
  | { type: "heading"; level: number; text: string }
  | { type: "hr" }
  | { type: "quote"; lines: string[] }
  | { type: "ul"; items: string[] }
  | { type: "ol"; items: string[] }
  | { type: "table"; headers: string[]; rows: string[][] }
  | { type: "para"; text: string };

const TABLE_SEP_RE =
  /^\s*\|?(\s*:?-{3,}:?\s*\|)+\s*:?-{3,}:?\s*\|?\s*$/;
const HR_RE = /^\s*([-*_])\1{2,}\s*$/;
const HEADING_RE = /^(#{1,6})(?:\s+(.*))?$/;
const QUOTE_RE = /^\s*>\s?/;
const UL_RE = /^\s*[-*•]\s+/;
const OL_RE = /^\s*\d+\.\s+/;

function isTableSep(line: string): boolean {
  return TABLE_SEP_RE.test(line);
}

function splitRow(rawLine: string): string[] {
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

function matchFenceOpen(
  trimmed: string,
): { char: "`" | "~"; len: number; lang: string } | null {
  // Backtick fence info strings cannot contain backticks (avoids mistaking inline ```code``` for an opening fence).
  const bt = /^(`{3,})([^`]*)$/.exec(trimmed);
  if (bt) {
    const info = bt[2].trim();
    const lang = info ? info.split(/\s+/)[0] : "text";
    return { char: "`", len: bt[1].length, lang };
  }
  const td = /^(~{3,})(.*)$/.exec(trimmed);
  if (td) {
    const info = td[2].trim();
    const lang = info ? info.split(/\s+/)[0] : "text";
    return { char: "~", len: td[1].length, lang };
  }
  return null;
}

function isFenceClose(
  trimmed: string,
  fenceChar: "`" | "~",
  fenceLen: number,
): boolean {
  if (trimmed.length < fenceLen) return false;
  for (let k = 0; k < trimmed.length; k++) {
    if (trimmed[k] !== fenceChar) return false;
  }
  return true;
}

export function parseMarkdownBlocks(raw: string): Block[] {
  const lines = raw.replace(/\r\n/g, "\n").split("\n");
  const blocks: Block[] = [];

  let fenceChar: "`" | "~" | null = null;
  let fenceLen = 0;
  let codeLang = "text";
  let codeLines: string[] = [];

  let paraLines: string[] = [];
  let quoteLines: string[] = [];
  let ulItems: string[] = [];
  let olItems: string[] = [];

  const flushPara = () => {
    if (paraLines.length > 0) {
      blocks.push({ type: "para", text: paraLines.join("\n") });
      paraLines = [];
    }
  };
  const flushQuote = () => {
    if (quoteLines.length > 0) {
      blocks.push({ type: "quote", lines: quoteLines });
      quoteLines = [];
    }
  };
  const flushUl = () => {
    if (ulItems.length > 0) {
      blocks.push({ type: "ul", items: ulItems });
      ulItems = [];
    }
  };
  const flushOl = () => {
    if (olItems.length > 0) {
      blocks.push({ type: "ol", items: olItems });
      olItems = [];
    }
  };
  const flushOpenBlocks = () => {
    flushPara();
    flushQuote();
    flushUl();
    flushOl();
  };

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const trimmed = line.trim();

    if (fenceChar) {
      if (isFenceClose(trimmed, fenceChar, fenceLen)) {
        blocks.push({
          type: "code",
          lang: codeLang,
          content: codeLines.join("\n"),
        });
        fenceChar = null;
        fenceLen = 0;
        codeLang = "text";
        codeLines = [];
      } else {
        codeLines.push(line);
      }
      continue;
    }

    if (trimmed === "") {
      flushOpenBlocks();
      continue;
    }

    const fence = matchFenceOpen(trimmed);
    if (fence) {
      flushOpenBlocks();
      fenceChar = fence.char;
      fenceLen = fence.len;
      codeLang = fence.lang;
      codeLines = [];
      continue;
    }

    const heading = HEADING_RE.exec(trimmed);
    if (heading) {
      flushOpenBlocks();
      const text = (heading[2] ?? "").replace(/\s+#+$/, "").trim();
      if (text) {
        blocks.push({
          type: "heading",
          level: heading[1].length,
          text,
        });
      }
      continue;
    }

    if (HR_RE.test(line)) {
      flushOpenBlocks();
      blocks.push({ type: "hr" });
      continue;
    }

    if (
      line.includes("|") &&
      i + 1 < lines.length &&
      isTableSep(lines[i + 1])
    ) {
      flushOpenBlocks();
      const headers = splitRow(line);
      const rows: string[][] = [];
      i += 1; // advance to separator row
      while (i + 1 < lines.length) {
        const nextLine = lines[i + 1];
        const nextTrim = nextLine.trim();
        if (
          nextTrim === "" ||
          !nextLine.includes("|") ||
          matchFenceOpen(nextTrim) !== null ||
          HEADING_RE.test(nextTrim) ||
          QUOTE_RE.test(nextLine) ||
          HR_RE.test(nextLine)
        ) {
          break;
        }
        rows.push(splitRow(nextLine));
        i += 1;
      }
      blocks.push({ type: "table", headers, rows });
      continue;
    }

    if (QUOTE_RE.test(line)) {
      flushPara();
      flushUl();
      flushOl();
      quoteLines.push(line.replace(QUOTE_RE, ""));
      continue;
    }

    if (UL_RE.test(line)) {
      flushPara();
      flushQuote();
      flushOl();
      ulItems.push(line.replace(UL_RE, ""));
      continue;
    }

    if (OL_RE.test(line)) {
      flushPara();
      flushQuote();
      flushUl();
      olItems.push(line.replace(OL_RE, ""));
      continue;
    }

    flushQuote();
    flushUl();
    flushOl();
    paraLines.push(line);
  }

  if (fenceChar) {
    blocks.push({
      type: "code",
      lang: codeLang,
      content: codeLines.join("\n"),
    });
  }
  flushOpenBlocks();

  return blocks;
}

const INLINE_SOURCE =
  "(`[^`\\n]+`|\\*\\*[^*\\n]+\\*\\*|~~[^~\\n]+~~|\\[[^\\]\\n]+\\]\\(https?:\\/\\/[^)\\s]+\\)|\\*[^*\\n]+\\*)";

function renderInline(
  text: string,
  opts?: { breakCode?: boolean },
): React.ReactNode[] {
  const regex = new RegExp(INLINE_SOURCE, "g");
  const parts: React.ReactNode[] = [];
  let last = 0;
  let match: RegExpExecArray | null;

  while ((match = regex.exec(text)) !== null) {
    if (match[0].length === 0) {
      regex.lastIndex++;
      continue;
    }
    if (match.index > last) {
      parts.push(text.slice(last, match.index));
    }
    const token = match[0];
    const key = `${match.index}-${token.length}`;
    if (token.startsWith("`")) {
      parts.push(
        <code
          key={key}
          className={cn(
            "rounded-[4px] border border-[var(--border)] bg-[var(--code-bg)] px-1.5 py-[1px] font-mono text-[11.5px] text-[var(--foreground)]",
            opts?.breakCode && "break-all",
          )}
        >
          {token.slice(1, -1)}
        </code>,
      );
    } else if (token.startsWith("**")) {
      parts.push(
        <strong key={key} className="font-semibold text-[var(--foreground)]">
          {renderInline(token.slice(2, -2), opts)}
        </strong>,
      );
    } else if (token.startsWith("~~")) {
      parts.push(
        <del key={key} className="text-[var(--subtle-foreground)]">
          {token.slice(2, -2)}
        </del>,
      );
    } else if (token.startsWith("[")) {
      const m = token.match(/^\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)$/);
      if (m) {
        parts.push(
          <a
            key={key}
            href={m[2]}
            target="_blank"
            rel="noreferrer"
            className="text-[var(--blue)] underline decoration-[var(--blue-border)] underline-offset-2 hover:decoration-[var(--blue)]"
          >
            {m[1]}
          </a>,
        );
      } else {
        parts.push(token);
      }
    } else if (token.startsWith("*")) {
      parts.push(
        <em key={key} className="italic">
          {token.slice(1, -1)}
        </em>,
      );
    }
    last = match.index + token.length;
  }

  if (last < text.length) {
    parts.push(text.slice(last));
  }
  return parts;
}

function MarkdownContent({
  content,
  compact = false,
  className,
}: {
  content: string;
  compact?: boolean;
  className?: string;
}) {
  const blocks = useMemo(() => parseMarkdownBlocks(content || ""), [content]);

  return (
    <div
      className={cn(
        "space-y-2.5 break-words text-[var(--foreground)]",
        compact ? "text-[12.5px] leading-[1.6]" : "text-[13px] leading-[1.68]",
        className,
      )}
    >
      {blocks.map((b, idx) => {
        switch (b.type) {
          case "heading": {
            const cls =
              b.level === 1
                ? "mt-3 text-[15px] font-semibold tracking-[-0.015em]"
                : b.level === 2
                  ? "mt-3 text-[14px] font-semibold tracking-[-0.01em]"
                  : b.level === 3
                    ? "mt-2 text-[13px] font-semibold text-[var(--foreground)]"
                    : "mt-2 text-[12.5px] font-semibold text-[var(--muted-foreground)]";
            return (
              <div key={idx} className={cls}>
                {renderInline(b.text)}
              </div>
            );
          }
          case "hr":
            return <hr key={idx} className="my-2 border-[var(--border)]" />;
          case "quote":
            return (
              <blockquote
                key={idx}
                className="border-l-2 border-[var(--border-strong)] pl-3 text-[var(--muted-foreground)]"
              >
                {b.lines.map((l, li) => (
                  <div key={li}>{renderInline(l)}</div>
                ))}
              </blockquote>
            );
          case "ul":
            return (
              <ul
                key={idx}
                className="list-disc space-y-1 pl-5 text-[var(--foreground)] marker:text-[var(--subtle-foreground)]"
              >
                {b.items.map((it, ii) => (
                  <li key={ii}>{renderInline(it)}</li>
                ))}
              </ul>
            );
          case "ol":
            return (
              <ol
                key={idx}
                className="list-decimal space-y-1 pl-5 text-[var(--foreground)] marker:font-mono marker:text-[11.5px] marker:text-[var(--subtle-foreground)]"
              >
                {b.items.map((it, ii) => (
                  <li key={ii}>{renderInline(it)}</li>
                ))}
              </ol>
            );
          case "table":
            return (
              <div
                key={idx}
                className="max-w-full overflow-x-auto rounded-[var(--radius-md)] border border-[var(--border)]"
              >
                <table className="w-full min-w-max border-collapse text-left text-[12px]">
                  <thead className="bg-[var(--surface-elevated)] text-[11px] font-semibold text-[var(--muted-foreground)]">
                    <tr>
                      {b.headers.map((h, hi) => (
                        <th
                          key={hi}
                          className="whitespace-nowrap border-b border-[var(--border)] px-2.5 py-1.5"
                        >
                          {renderInline(h, { breakCode: true })}
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--border)]">
                    {b.rows.map((r, ri) => (
                      <tr
                        key={ri}
                        className="hover:bg-[var(--surface-hover)]"
                      >
                        {r.map((cell, ci) => (
                          <td
                            key={ci}
                            className="min-w-[5.5rem] max-w-[26rem] break-words px-2.5 py-1.5 align-top"
                          >
                            {renderInline(cell, { breakCode: true })}
                          </td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            );
          case "code":
            return (
              <div
                key={idx}
                className="overflow-hidden rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--code-bg)]"
              >
                <div className="flex h-7 items-center justify-between border-b border-[var(--border)] bg-[var(--surface)] px-2.5">
                  <span className="font-mono text-[10.5px] text-[var(--subtle-foreground)]">
                    {b.lang}
                  </span>
                  <CopyButton text={b.content} showLabel />
                </div>
                <pre className="max-h-[420px] overflow-auto p-3 font-mono text-[11.5px] leading-[1.58] text-[var(--code-fg)]">
                  <code>{b.content}</code>
                </pre>
              </div>
            );
          case "para":
            return (
              <p key={idx} className="whitespace-pre-wrap">
                {renderInline(b.text)}
              </p>
            );
        }
      })}
    </div>
  );
}

export function MarkdownView({
  content,
  compact = false,
  className,
}: {
  content: string;
  compact?: boolean;
  className?: string;
}) {
  return (
    <ErrorBoundary inline resetKey={content}>
      <MarkdownContent
        content={content}
        compact={compact}
        className={className}
      />
    </ErrorBoundary>
  );
}
