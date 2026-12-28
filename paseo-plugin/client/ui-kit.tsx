import type { PluginFontSizes, PluginTheme } from "@getpaseo/plugin";
import { Icon } from "@getpaseo/plugin/client/ui";
import React from "react";
import { ActivityIndicator, Platform, Pressable, Text, View } from "react-native";

export type FontSizeKey = keyof PluginFontSizes;

const FALLBACK_FONT_SIZES: PluginFontSizes = {
  sm: 12,
  base: 14,
  lg: 16,
  xl: 18,
  "2xl": 22,
  "3xl": 26,
  "4xl": 32,
  content: 14,
  code: 12,
};

export function textSize(theme: PluginTheme, key: FontSizeKey): number {
  return theme.fontSize?.[key] ?? FALLBACK_FONT_SIZES[key];
}

export function monoFontFamily(): string | undefined {
  return Platform.select({ ios: "Menlo", android: "monospace", default: "monospace" });
}

export function statusLabel(status: string): string {
  switch (status) {
    case "pending":
      return "排队中";
    case "claimed":
      return "已领取";
    case "running":
      return "运行中";
    case "verifying":
      return "验证中";
    case "waiting_approval":
      return "待审批";
    case "idle":
      return "空闲";
    case "done":
      return "已完成";
    case "failed":
      return "失败";
    case "cancelled":
      return "已取消";
    default:
      return status || "未知";
  }
}

export function statusColor(theme: PluginTheme, status: string): string {
  switch (status) {
    case "pending":
    case "claimed":
    case "running":
    case "verifying":
      return theme.colors.accent;
    case "waiting_approval":
      return theme.colors.statusWarning;
    case "done":
      return theme.colors.statusSuccess;
    case "failed":
      return theme.colors.statusDanger;
    default:
      return theme.colors.foregroundMuted;
  }
}

export function modeLabel(mode: string | undefined): string {
  switch (mode) {
    case "swarm":
      return "无组长蜂群";
    case "team":
      return "组长协作";
    case "chief":
      return "常驻总管";
    case "solo":
      return "单兵会话";
    default:
      return mode || "会话";
  }
}

export type ButtonTone = "accent" | "neutral" | "danger" | "success" | "warning";

interface ButtonPalette {
  background: string;
  border: string;
  foreground: string;
}

function buttonPalette(theme: PluginTheme, tone: ButtonTone): ButtonPalette {
  const c = theme.colors;
  switch (tone) {
    case "accent":
      return { background: c.accent, border: c.accent, foreground: c.accentForeground };
    case "danger":
      return { background: c.surface1, border: c.statusDanger, foreground: c.statusDanger };
    case "success":
      return { background: c.surface1, border: c.statusSuccess, foreground: c.statusSuccess };
    case "warning":
      return { background: c.surface1, border: c.statusWarning, foreground: c.statusWarning };
    default:
      return { background: c.surface1, border: c.border, foreground: c.foreground };
  }
}

export interface ConsoleButtonProps {
  theme: PluginTheme;
  label: string;
  icon?: string;
  tone?: ButtonTone;
  onPress: () => void;
  disabled?: boolean;
  busy?: boolean;
  compact?: boolean;
  fill?: boolean;
  accessibilityLabel?: string;
}

export function ConsoleButton({
  theme,
  label,
  icon,
  tone = "neutral",
  onPress,
  disabled = false,
  busy = false,
  compact = false,
  fill = false,
  accessibilityLabel,
}: ConsoleButtonProps) {
  const palette = buttonPalette(theme, tone);
  const inactive = disabled || busy;
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={accessibilityLabel ?? label}
      accessibilityState={{ disabled: inactive }}
      disabled={inactive}
      onPress={onPress}
      style={{
        minHeight: compact ? 40 : 34,
        paddingHorizontal: 12,
        paddingVertical: compact ? 8 : 6,
        borderRadius: 8,
        borderWidth: 1,
        borderColor: palette.border,
        backgroundColor: palette.background,
        flexDirection: "row",
        alignItems: "center",
        justifyContent: "center",
        gap: 6,
        opacity: inactive ? 0.55 : 1,
        flex: fill ? 1 : undefined,
      }}
    >
      {busy ? (
        <ActivityIndicator size="small" color={palette.foreground} />
      ) : icon ? (
        <Icon name={icon} size={compact ? 15 : 13} color={palette.foreground} />
      ) : null}
      <Text
        numberOfLines={1}
        style={{
          color: palette.foreground,
          fontSize: textSize(theme, compact ? "base" : "sm"),
          fontWeight: "600",
        }}
      >
        {label}
      </Text>
    </Pressable>
  );
}

export interface ChoiceChipProps {
  theme: PluginTheme;
  label: string;
  selected: boolean;
  onPress: () => void;
  compact?: boolean;
  disabled?: boolean;
}

export function ChoiceChip({ theme, label, selected, onPress, compact = false, disabled = false }: ChoiceChipProps) {
  const foreground = selected ? theme.colors.foreground : theme.colors.foregroundMuted;
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={label}
      accessibilityState={{ selected, disabled }}
      disabled={disabled}
      onPress={onPress}
      style={{
        minHeight: compact ? 40 : 32,
        paddingHorizontal: 10,
        paddingVertical: 6,
        borderRadius: 8,
        borderWidth: 1,
        borderColor: selected ? theme.colors.accent : theme.colors.border,
        backgroundColor: selected ? theme.colors.surface2 : theme.colors.surface1,
        alignItems: "center",
        justifyContent: "center",
        opacity: disabled ? 0.55 : 1,
      }}
    >
      <Text
        numberOfLines={1}
        style={{
          color: foreground,
          fontSize: textSize(theme, compact ? "base" : "sm"),
          fontWeight: selected ? "600" : "400",
        }}
      >
        {label}
      </Text>
    </Pressable>
  );
}

export interface StatusBadgeProps {
  theme: PluginTheme;
  status: string;
}

export function StatusBadge({ theme, status }: StatusBadgeProps) {
  const color = statusColor(theme, status);
  return (
    <View
      style={{
        paddingHorizontal: 8,
        paddingVertical: 2,
        borderRadius: 999,
        borderWidth: 1,
        borderColor: color,
        backgroundColor: theme.colors.surface1,
      }}
    >
      <Text style={{ color: color, fontSize: textSize(theme, "sm"), fontWeight: "600" }}>{statusLabel(status)}</Text>
    </View>
  );
}

export interface MetaChipProps {
  theme: PluginTheme;
  label: string;
  icon?: string;
  color?: string;
}

export function MetaChip({ theme, label, icon, color }: MetaChipProps) {
  const foreground = color ?? theme.colors.foregroundMuted;
  return (
    <View
      style={{
        flexDirection: "row",
        alignItems: "center",
        gap: 4,
        paddingHorizontal: 6,
        paddingVertical: 2,
        borderRadius: 6,
        backgroundColor: theme.colors.surface2,
        maxWidth: "100%",
      }}
    >
      {icon ? <Icon name={icon} size={11} color={foreground} /> : null}
      <Text numberOfLines={1} style={{ color: foreground, fontSize: textSize(theme, "sm"), flexShrink: 1 }}>
        {label}
      </Text>
    </View>
  );
}

export interface PluginErrorBoundaryProps {
  theme: PluginTheme;
  resetKey?: string | null;
  title?: string;
  onBack?: () => void;
  children: React.ReactNode;
}

interface PluginErrorBoundaryState {
  error: Error | null;
}

export class PluginErrorBoundary extends React.Component<PluginErrorBoundaryProps, PluginErrorBoundaryState> {
  state: PluginErrorBoundaryState = { error: null };

  static getDerivedStateFromError(error: unknown): PluginErrorBoundaryState {
    return { error: error instanceof Error ? error : new Error(String(error)) };
  }

  componentDidUpdate(prevProps: PluginErrorBoundaryProps) {
    if (prevProps.resetKey !== this.props.resetKey && this.state.error !== null) {
      this.setState({ error: null });
    }
  }

  render() {
    if (!this.state.error) return this.props.children;
    const { theme, title = "视图渲染异常", onBack } = this.props;
    return (
      <View
        style={{
          flex: 1,
          backgroundColor: theme.colors.surface0,
          padding: 16,
          gap: 10,
          justifyContent: "center",
        }}
      >
        <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
          <Icon name="ShieldAlert" size={16} color={theme.colors.statusDanger} />
          <Text style={{ color: theme.colors.statusDanger, fontSize: textSize(theme, "base"), fontWeight: "700" }}>
            {title}
          </Text>
        </View>
        <Text selectable style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm"), lineHeight: 18 }}>
          {this.state.error.message || "发生未知渲染错误"}
        </Text>
        <View style={{ flexDirection: "row", gap: 8, flexWrap: "wrap" }}>
          <ConsoleButton
            theme={theme}
            label="重试渲染"
            icon="RefreshCw"
            tone="accent"
            onPress={() => this.setState({ error: null })}
          />
          {onBack ? (
            <ConsoleButton theme={theme} label="返回列表" icon="ChevronLeft" tone="neutral" onPress={onBack} />
          ) : null}
        </View>
      </View>
    );
  }
}
