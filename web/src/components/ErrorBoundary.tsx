// [INPUT]: 依赖 react（Component/ErrorInfo/ReactNode）、lucide-react 图标与 ../lib/utils 的 cn
// [OUTPUT]: 导出 ErrorBoundary 渲染容错边界组件与 clearPersistedSelectedRunId 存储清理纯函数
// [POS]: web/src/components 的全局与局部 React 渲染崩溃兜底容器，由 main.tsx 与 MarkdownView 调用
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import React, { Component, type ErrorInfo, type ReactNode } from "react";
import { AlertTriangle, RotateCcw, SkipForward } from "lucide-react";

import { cn } from "../lib/utils";

const PERSIST_KEYS = ["agent-ensemble-ui-v1", "agent-ensemble-ui"] as const;

export function clearPersistedSelectedRunId(
  storage?: Pick<Storage, "getItem" | "setItem" | "removeItem">,
): void {
  let target = storage;
  if (!target && typeof window !== "undefined") {
    try {
      target = window.localStorage;
    } catch {
      target = undefined;
    }
  }
  if (
    !target ||
    typeof target.getItem !== "function" ||
    typeof target.setItem !== "function" ||
    typeof target.removeItem !== "function"
  ) {
    return;
  }

  for (const key of PERSIST_KEYS) {
    try {
      const raw = target.getItem(key);
      if (!raw) continue;
      const parsed = JSON.parse(raw) as Record<string, unknown>;
      let mutated = false;
      if (
        parsed &&
        typeof parsed === "object" &&
        parsed.state &&
        typeof parsed.state === "object"
      ) {
        const stateObj = parsed.state as Record<string, unknown>;
        if ("selectedRunId" in stateObj && stateObj.selectedRunId !== null) {
          stateObj.selectedRunId = null;
          mutated = true;
        }
      }
      if (
        parsed &&
        typeof parsed === "object" &&
        "selectedRunId" in parsed &&
        parsed.selectedRunId !== null
      ) {
        parsed.selectedRunId = null;
        mutated = true;
      }
      if (mutated) {
        target.setItem(key, JSON.stringify(parsed));
      }
    } catch {
      try {
        target.removeItem(key);
      } catch {
        // ignore storage removal failure
      }
    }
  }
}

export interface ErrorBoundaryProps {
  children: ReactNode;
  inline?: boolean;
  resetKey?: string | number | null;
  onReload?: () => void;
  className?: string;
}

interface ErrorBoundaryState {
  error: Error | null;
}

export class ErrorBoundary extends Component<
  ErrorBoundaryProps,
  ErrorBoundaryState
> {
  state: ErrorBoundaryState = { error: null };

  static getDerivedStateFromError(error: Error): ErrorBoundaryState {
    return { error };
  }

  componentDidCatch(_error: Error, _info: ErrorInfo): void {
    // Error is captured into state and surfaced through the fallback card.
  }

  componentDidUpdate(prevProps: ErrorBoundaryProps): void {
    if (
      this.state.error &&
      prevProps.resetKey !== this.props.resetKey
    ) {
      this.setState({ error: null });
    }
  }

  private handleReload = () => {
    if (this.props.onReload) {
      this.props.onReload();
      return;
    }
    if (typeof window !== "undefined") {
      window.location.reload();
    }
  };

  private handleSkipSessionAndReload = () => {
    clearPersistedSelectedRunId();
    this.handleReload();
  };

  private handleInlineRetry = () => {
    this.setState({ error: null });
  };

  render(): ReactNode {
    const { error } = this.state;
    if (!error) {
      return this.props.children;
    }

    const summary = error.message?.trim() || "未知渲染异常";

    if (this.props.inline) {
      return (
        <div
          role="alert"
          data-testid="error-boundary-inline"
          className={cn(
            "flex items-center justify-between gap-2.5 rounded-[var(--radius-md)] border border-[var(--red-border)] bg-[var(--red-bg)] px-3 py-2 text-[12px] text-[var(--foreground)]",
            this.props.className,
          )}
        >
          <div className="flex min-w-0 items-center gap-2">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-[var(--red)]" />
            <span className="truncate text-[var(--muted-foreground)]">
              内容渲染失败：{summary}
            </span>
          </div>
          <button
            type="button"
            data-testid="error-boundary-inline-retry"
            onClick={this.handleInlineRetry}
            className="inline-flex shrink-0 items-center gap-1 rounded-[var(--radius-sm)] border border-[var(--border-strong)] bg-[var(--surface-elevated)] px-2 py-0.5 text-[11px] font-medium text-[var(--foreground)] transition-colors hover:bg-[var(--surface-hover)]"
          >
            <RotateCcw className="h-3 w-3" />
            重试
          </button>
        </div>
      );
    }

    return (
      <div
        role="alert"
        data-testid="error-boundary-fallback"
        className={cn(
          "flex h-full w-full items-center justify-center bg-[var(--background)] p-6 text-[var(--foreground)]",
          this.props.className,
        )}
      >
        <div className="w-full max-w-md rounded-[var(--radius-xl)] border border-[var(--border-strong)] bg-[var(--surface-elevated)] p-5 shadow-lg">
          <div className="flex items-start gap-3">
            <div className="mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-[var(--radius-md)] border border-[var(--red-border)] bg-[var(--red-bg)] text-[var(--red)]">
              <AlertTriangle className="h-4 w-4" />
            </div>
            <div className="min-w-0 flex-1 space-y-1.5">
              <h2 className="text-[14px] font-semibold tracking-[-0.01em] text-[var(--foreground)]">
                界面渲染遇到异常
              </h2>
              <p className="text-[12px] leading-[1.55] text-[var(--muted-foreground)]">
                当前视图已安全隔离。若某条会话内容触发了渲染错误，可跳过当前会话后重新加载。
              </p>
              <div
                data-testid="error-boundary-summary"
                className="max-h-24 overflow-auto rounded-[var(--radius-sm)] border border-[var(--border)] bg-[var(--code-bg)] px-2.5 py-1.5 font-mono text-[11px] break-words text-[var(--code-fg)]"
              >
                {summary}
              </div>
            </div>
          </div>

          <div className="mt-4 flex flex-wrap items-center justify-end gap-2">
            <button
              type="button"
              data-testid="error-boundary-reload"
              onClick={this.handleReload}
              className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-md)] border border-[var(--border-strong)] bg-[var(--surface)] px-3 text-[12px] font-medium text-[var(--foreground)] transition-colors hover:bg-[var(--surface-hover)]"
            >
              <RotateCcw className="h-3.5 w-3.5" />
              重新加载
            </button>
            <button
              type="button"
              data-testid="error-boundary-skip-reload"
              onClick={this.handleSkipSessionAndReload}
              className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-md)] bg-[var(--primary)] px-3 text-[12px] font-medium text-[var(--primary-foreground)] transition-opacity hover:opacity-90"
            >
              <SkipForward className="h-3.5 w-3.5" />
              跳过当前会话并重载
            </button>
          </div>
        </div>
      </div>
    );
  }
}
