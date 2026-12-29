// [INPUT]: 依赖 react、../../lib/utils 与 ./CopyButton
// [OUTPUT]: 导出 MarkdownView 零重型第三方依赖的确定性 GFM Markdown 渲染组件
// [POS]: web/src/components/ui 的结构化富文本渲染器，解析标题、代码块、表格、引用与列表，表格长 inline code 以 break-all 收口并防范 XSS
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import React, { useMemo } from "react";

import { cn } from "../../lib/utils";
import { CopyButton } from "./CopyButton";

type Block =
  | { type: "code"; lang: string; content: string }
  | { type: "heading"; level: number; text: string }
  | { type: "hr" }
  | { type: "quote"; lines: string[] }
  | { type: "ul"; items: string[] }
  | { type: "ol"; items: string[] }
  | { type: "table"; headers: string[]; rows: string[][] }
  | { type: "para"; text: string };

function parseMarkdownBlocks(raw: string): Block[] {
  const lines = raw.replace(/\r\n/g, "\n").split("\n");
  const blocks: Block[] = [];
  let i = 0;

  const isTableSep = (s: string) =>
    /^\s*\|?(\s*:?-{3,}:?\s*\|)+\s*:?-{3,}:?\s*\|?\s*$/.test(s);
  const splitRow = (s: string) =>
    s
      .trim()
      .replace(/^\|/, "")
      .replace(/\|$/, "")
      .split("|")
      .map((c) => c.trim());

  while (i < lines.length) {
    const line = lines[i];

    // Blank line
    if (line.trim() === "") {
      i++;
      continue;
    }

    // Fenced code block
    const fence = line.match(/^```([\w.+-]*)\s*$/);
    if (fence) {
      const lang = fence[1] || "text";
      i++;
      const codeLines: string[] = [];
      while (i < lines.length && !lines[i].match(/^```\s*$/)) {
        codeLines.push(lines[i]);
        i++;
      }
      if (i < lines.length) i++;
      blocks.push({ type: "code", lang, content: codeLines.join("\n") });
      continue;
    }

    // Heading
    const heading = line.match(/^(#{1,4})\s+(.+)$/);
    if (heading) {
      blocks.push({
        type: "heading",
        level: heading[1].length,
        text: heading[2].trim(),
      });
      i++;
      continue;
    }

    // Horizontal rule
    if (/^\s*([-*_])\1{2,}\s*$/.test(line)) {
      blocks.push({ type: "hr" });
      i++;
      continue;
    }

    // GFM Table
    if (
      line.includes("|") &&
      i + 1 < lines.length &&
      isTableSep(lines[i + 1])
    ) {
      const headers = splitRow(line);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && lines[i].includes("|") && lines[i].trim() !== "") {
        rows.push(splitRow(lines[i]));
        i++;
      }
      blocks.push({ type: "table", headers, rows });
      continue;
    }

    // Blockquote
    if (/^\s*>\s?/.test(line)) {
      const qLines: string[] = [];
      while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
        qLines.push(lines[i].replace(/^\s*>\s?/, ""));
        i++;
      }
      blocks.push({ type: "quote", lines: qLines });
      continue;
    }

    // Unordered list
    if (/^\s*[-*•]\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*[-*•]\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*[-*•]\s+/, ""));
        i++;
      }
      blocks.push({ type: "ul", items });
      continue;
    }

    // Ordered list
    if (/^\s*\d+\.\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*\d+\.\s+/, ""));
        i++;
      }
      blocks.push({ type: "ol", items });
      continue;
    }

    // Paragraph (coalesce contiguous plain lines)
    const pLines: string[] = [];
    while (
      i < lines.length &&
      lines[i].trim() !== "" &&
      !lines[i].match(/^```/) &&
      !lines[i].match(/^#{1,4}\s+/) &&
      !/^\s*[-*•]\s+/.test(lines[i]) &&
      !/^\s*\d+\.\s+/.test(lines[i]) &&
      !/^\s*>\s?/.test(lines[i]) &&
      !/^\s*([-*_])\1{2,}\s*$/.test(lines[i])
    ) {
      if (
        lines[i].includes("|") &&
        i + 1 < lines.length &&
        isTableSep(lines[i + 1])
      ) {
        break;
      }
      pLines.push(lines[i]);
      i++;
    }
    blocks.push({ type: "para", text: pLines.join("\n") });
  }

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

export function MarkdownView({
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
                  : "mt-2 text-[13px] font-semibold text-[var(--foreground)]";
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
                <table className="w-full border-collapse text-left text-[12px]">
                  <thead className="bg-[var(--surface-elevated)] text-[11px] font-semibold text-[var(--muted-foreground)]">
                    <tr>
                      {b.headers.map((h, hi) => (
                        <th
                          key={hi}
                          className="break-words border-b border-[var(--border)] px-2.5 py-1.5"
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
                            className="break-words px-2.5 py-1.5 align-top"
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
