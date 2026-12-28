import type { PluginTheme } from "@getpaseo/plugin";
import { Markdown as PaseoMarkdown, ScrollView } from "@getpaseo/plugin/client/ui";
import React, { useMemo } from "react";
import { Linking, Text, View } from "react-native";
import {
  parseInlineTokens,
  parseMarkdownBlocks,
  type MarkdownBlock,
  type TableAlign,
} from "../shared/markdown";
import { monoFontFamily, textSize } from "./ui-kit";

class MarkdownErrorBoundary extends React.Component<
  { contentKey: string; fallback: React.ReactNode; children: React.ReactNode },
  { failedKey: string | null }
> {
  state: { failedKey: string | null } = { failedKey: null };

  static getDerivedStateFromError(): { failedKey: string | null } {
    return { failedKey: "__error__" };
  }

  componentDidUpdate(prevProps: { contentKey: string }) {
    if (prevProps.contentKey !== this.props.contentKey && this.state.failedKey !== null) {
      this.setState({ failedKey: null });
    }
  }

  render() {
    if (this.state.failedKey !== null) {
      return this.props.fallback;
    }
    return this.props.children;
  }
}

function openExternalUrl(url: string) {
  if (!/^https?:\/\/|^mailto:/i.test(url)) return;
  void Linking.openURL(url).catch(() => {});
}

function renderInline(text: string, theme: PluginTheme, baseSize: number, baseColor: string) {
  const tokens = parseInlineTokens(text);
  return tokens.map((tok, idx) => {
    if (tok.kind === "boldItalic") {
      return (
        <Text
          key={idx}
          style={{ color: baseColor, fontSize: baseSize, fontWeight: "700", fontStyle: "italic" }}
        >
          {tok.text}
        </Text>
      );
    }
    if (tok.kind === "bold") {
      return (
        <Text key={idx} style={{ color: baseColor, fontSize: baseSize, fontWeight: "700" }}>
          {tok.text}
        </Text>
      );
    }
    if (tok.kind === "italic") {
      return (
        <Text key={idx} style={{ color: baseColor, fontSize: baseSize, fontStyle: "italic" }}>
          {tok.text}
        </Text>
      );
    }
    if (tok.kind === "strike") {
      return (
        <Text
          key={idx}
          style={{
            color: theme.colors.foregroundMuted,
            fontSize: baseSize,
            textDecorationLine: "line-through",
          }}
        >
          {tok.text}
        </Text>
      );
    }
    if (tok.kind === "code") {
      return (
        <Text
          key={idx}
          style={{
            color: theme.colors.accent,
            fontSize: Math.max(11, baseSize - 1),
            fontFamily: monoFontFamily(),
            backgroundColor: theme.colors.surface0,
          }}
        >
          {` ${tok.text} `}
        </Text>
      );
    }
    if (tok.kind === "link") {
      const clickable = /^https?:\/\/|^mailto:/i.test(tok.url);
      const handlePress = clickable ? openExternalUrl.bind(null, tok.url) : undefined;
      return (
        <Text
          key={idx}
          onPress={handlePress}
          style={{
            color: theme.colors.accent,
            fontSize: baseSize,
            fontWeight: "600",
            textDecorationLine: clickable ? "underline" : "none",
          }}
        >
          {tok.text}
        </Text>
      );
    }
    return (
      <Text key={idx} style={{ color: baseColor, fontSize: baseSize }}>
        {tok.text}
      </Text>
    );
  });
}

function estimateColumnWidths(headers: string[], rows: string[][]): number[] {
  const colCount = headers.length;
  return Array.from({ length: colCount }, (_, colIdx) => {
    let maxLen = headers[colIdx]?.length ?? 4;
    for (const row of rows) {
      const cellLen = (row[colIdx] ?? "").length;
      if (cellLen > maxLen) maxLen = cellLen;
    }
    if (colCount <= 2) return Math.max(120, Math.min(240, maxLen * 9 + 24));
    if (colIdx === 0 && maxLen <= 12) return Math.max(84, maxLen * 11 + 20);
    return Math.max(116, Math.min(230, maxLen * 7 + 28));
  });
}

function alignToTextAlign(align: TableAlign | undefined): "left" | "center" | "right" {
  return align ?? "left";
}

function TableBlock({
  theme,
  block,
  bodySize,
}: {
  theme: PluginTheme;
  block: Extract<MarkdownBlock, { kind: "table" }>;
  bodySize: number;
}) {
  const cellSize = Math.max(12, bodySize - 1);
  const colWidths = useMemo(() => estimateColumnWidths(block.headers, block.rows), [block.headers, block.rows]);
  const totalWidth = useMemo(() => colWidths.reduce((sum, w) => sum + w, 0), [colWidths]);

  return (
    <ScrollView
      horizontal
      showsHorizontalScrollIndicator
      style={{
        borderRadius: 8,
        borderWidth: 1,
        borderColor: theme.colors.border,
        backgroundColor: theme.colors.surface0,
      }}
    >
      <View style={{ minWidth: totalWidth }}>
        <View
          style={{
            flexDirection: "row",
            backgroundColor: theme.colors.surface2,
            borderBottomWidth: 1,
            borderBottomColor: theme.colors.border,
          }}
        >
          {block.headers.map((header, cIdx) => (
            <View
              key={cIdx}
              style={{
                width: colWidths[cIdx],
                paddingHorizontal: 10,
                paddingVertical: 8,
                borderRightWidth: cIdx < block.headers.length - 1 ? 1 : 0,
                borderRightColor: theme.colors.border,
              }}
            >
              <Text
                selectable
                style={{
                  color: theme.colors.foreground,
                  fontSize: cellSize,
                  fontWeight: "700",
                  lineHeight: cellSize + 5,
                  textAlign: alignToTextAlign(block.aligns[cIdx]),
                }}
              >
                {renderInline(header, theme, cellSize, theme.colors.foreground)}
              </Text>
            </View>
          ))}
        </View>
        {block.rows.map((row, rIdx) => (
          <View
            key={rIdx}
            style={{
              flexDirection: "row",
              backgroundColor: rIdx % 2 === 1 ? theme.colors.surface1 : theme.colors.surface0,
              borderBottomWidth: rIdx < block.rows.length - 1 ? 1 : 0,
              borderBottomColor: theme.colors.border,
            }}
          >
            {row.map((cell, cIdx) => (
              <View
                key={cIdx}
                style={{
                  width: colWidths[cIdx],
                  paddingHorizontal: 10,
                  paddingVertical: 7,
                  borderRightWidth: cIdx < row.length - 1 ? 1 : 0,
                  borderRightColor: theme.colors.border,
                }}
              >
                <Text
                  selectable
                  style={{
                    color: theme.colors.foreground,
                    fontSize: cellSize,
                    lineHeight: cellSize + 6,
                    textAlign: alignToTextAlign(block.aligns[cIdx]),
                  }}
                >
                  {renderInline(cell, theme, cellSize, theme.colors.foreground)}
                </Text>
              </View>
            ))}
          </View>
        ))}
      </View>
    </ScrollView>
  );
}

export function FallbackMarkdown({
  theme,
  content,
  size = "base",
}: {
  theme: PluginTheme;
  content: string;
  size?: "sm" | "base";
}) {
  const blocks = useMemo(() => parseMarkdownBlocks(content), [content]);
  const bodySize = textSize(theme, size);
  const bodyLine = size === "sm" ? 19 : 22;

  return (
    <View style={{ gap: 8 }}>
      {blocks.map((block, idx) => {
        if (block.kind === "rule") {
          return <View key={idx} style={{ height: 1, backgroundColor: theme.colors.border, marginVertical: 2 }} />;
        }
        if (block.kind === "table") {
          return <TableBlock key={idx} theme={theme} block={block} bodySize={bodySize} />;
        }
        if (block.kind === "heading") {
          const hSize =
            block.level === 1
              ? textSize(theme, "lg")
              : block.level === 2
                ? bodySize + 2
                : block.level === 3
                  ? bodySize + 1
                  : bodySize;
          return (
            <Text
              key={idx}
              selectable
              style={{
                color: theme.colors.foreground,
                fontSize: hSize,
                fontWeight: "700",
                lineHeight: hSize + 6,
                marginTop: idx > 0 ? 4 : 0,
              }}
            >
              {renderInline(block.text, theme, hSize, theme.colors.foreground)}
            </Text>
          );
        }
        if (block.kind === "code") {
          return (
            <View
              key={idx}
              style={{
                borderRadius: 8,
                borderWidth: 1,
                borderColor: theme.colors.border,
                backgroundColor: theme.colors.surface0,
                overflow: "hidden",
              }}
            >
              {block.lang ? (
                <View
                  style={{
                    paddingHorizontal: 8,
                    paddingVertical: 4,
                    borderBottomWidth: 1,
                    borderBottomColor: theme.colors.border,
                    backgroundColor: theme.colors.surface2,
                  }}
                >
                  <Text
                    style={{
                      color: theme.colors.foregroundMuted,
                      fontSize: Math.max(11, textSize(theme, "code") - 1),
                      fontFamily: monoFontFamily(),
                      fontWeight: "600",
                    }}
                  >
                    {block.lang}
                  </Text>
                </View>
              ) : null}
              <ScrollView horizontal showsHorizontalScrollIndicator contentContainerStyle={{ padding: 8 }}>
                <Text
                  selectable
                  style={{
                    color: theme.colors.foreground,
                    fontSize: textSize(theme, "code"),
                    fontFamily: monoFontFamily(),
                    lineHeight: 17,
                  }}
                >
                  {block.text}
                </Text>
              </ScrollView>
            </View>
          );
        }
        if (block.kind === "quote") {
          return (
            <View
              key={idx}
              style={{
                paddingLeft: 10,
                paddingVertical: 2,
                borderLeftWidth: 3,
                borderLeftColor: theme.colors.accent,
                gap: 4,
              }}
            >
              {block.lines.map((line, qIdx) => (
                <Text
                  key={qIdx}
                  selectable
                  style={{ color: theme.colors.foregroundMuted, fontSize: bodySize, lineHeight: bodyLine }}
                >
                  {renderInline(line, theme, bodySize, theme.colors.foregroundMuted)}
                </Text>
              ))}
            </View>
          );
        }
        if (block.kind === "listItem") {
          const checkedColor =
            block.checked === true
              ? theme.colors.statusSuccess
              : block.checked === false
                ? theme.colors.foregroundMuted
                : theme.colors.accent;
          return (
            <View
              key={idx}
              style={{
                flexDirection: "row",
                alignItems: "flex-start",
                gap: 6,
                paddingLeft: block.indent * 14,
              }}
            >
              <Text
                style={{
                  color: checkedColor,
                  fontSize: bodySize,
                  fontWeight: "700",
                  lineHeight: bodyLine,
                  minWidth: 16,
                }}
              >
                {block.marker}
              </Text>
              <Text
                selectable
                style={{
                  color: block.checked === true ? theme.colors.foregroundMuted : theme.colors.foreground,
                  fontSize: bodySize,
                  lineHeight: bodyLine,
                  textDecorationLine: block.checked === true ? "line-through" : "none",
                  flex: 1,
                }}
              >
                {renderInline(
                  block.text,
                  theme,
                  bodySize,
                  block.checked === true ? theme.colors.foregroundMuted : theme.colors.foreground,
                )}
              </Text>
            </View>
          );
        }
        return (
          <Text
            key={idx}
            selectable
            style={{
              color: theme.colors.foreground,
              fontSize: bodySize,
              lineHeight: bodyLine,
            }}
          >
            {renderInline(block.text, theme, bodySize, theme.colors.foreground)}
          </Text>
        );
      })}
    </View>
  );
}

/**
 * Renders full rich-text Markdown (GFM tables, headings, bold/italic/strikethrough,
 * task lists, nested lists, code blocks, quotes, clickable links).
 * Prefers Paseo's native <Markdown> engine and falls back cleanly to our pure-RN
 * GFM renderer on older hosts or render errors.
 */
export function MarkdownText({
  theme,
  content,
  size = "base",
}: {
  theme: PluginTheme;
  content: string;
  size?: "sm" | "base";
}) {
  if (!content || !content.trim()) return null;

  const fallback = <FallbackMarkdown theme={theme} content={content} size={size} />;

  if (typeof PaseoMarkdown === "function") {
    return (
      <MarkdownErrorBoundary contentKey={content} fallback={fallback}>
        <PaseoMarkdown>{content}</PaseoMarkdown>
      </MarkdownErrorBoundary>
    );
  }

  return fallback;
}
