// [INPUT]: 依赖 react、motion/react、lucide-react、../lib/api、../lib/utils 与 ../types
// [OUTPUT]: 导出 LiveStreamCard 运行期实时工具流与标准输出终端折叠卡片
// [POS]: web/src/components 的实时执行流观察窗，挂载于活跃会话最新一轮底部并展示流式输出
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import {
  ChevronDown,
  ChevronRight,
  LoaderCircle,
  Terminal,
  Wrench,
} from "lucide-react";

import { api } from "../lib/api";
import { statusLabel } from "../lib/utils";
import type { Run } from "../types";
import { Badge, StatusDot } from "./ui/primitives";

interface ToolStep {
  tool: string;
  detail: string;
}

function parseToolSteps(log: string): ToolStep[] {
  const steps: ToolStep[] = [];
  for (const raw of log.split("\n")) {
    const m = raw.match(/^\[tool:\s*([^\]—]+?)(?:\s*—\s*(.+))?\]$/);
    if (m) {
      steps.push({ tool: m[1].trim(), detail: (m[2] || "").trim() });
    }
  }
  return steps;
}

function formatLiveClock(iso?: string): string {
  if (!iso) return "00:00";
  const sec = Math.max(
    0,
    Math.floor((Date.now() - new Date(iso).getTime()) / 1000),
  );
  const m = Math.floor(sec / 60);
  const s = sec % 60;
  return `${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
}

export function LiveStreamCard({ run }: { run: Run }) {
  const [liveLog, setLiveLog] = useState("");
  const [rawOpen, setRawOpen] = useState(false);
  const [clock, setClock] = useState("00:00");
  const preRef = useRef<HTMLPreElement | null>(null);

  const activeStartISO =
    (run.turns && run.turns.length > 0
      ? run.turns[run.turns.length - 1].created_at
      : undefined) ||
    run.started_at ||
    run.created_at;

  // Live 1s ticking elapsed timer
  useEffect(() => {
    setClock(formatLiveClock(activeStartISO));
    const t = window.setInterval(() => {
      setClock(formatLiveClock(activeStartISO));
    }, 1000);
    return () => window.clearInterval(t);
  }, [activeStartISO]);

  // Poll /api/runs/{id}/live every 1.5s
  useEffect(() => {
    let cancelled = false;
    const poll = async () => {
      try {
        const res = await api.getLiveLog(run.id);
        if (!cancelled) {
          setLiveLog(res.log || "");
          if (preRef.current) {
            preRef.current.scrollTop = preRef.current.scrollHeight;
          }
        }
      } catch {
        // ignore transient errors
      }
    };
    void poll();
    const timer = window.setInterval(poll, 1500);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [run.id, run.status]);

  const toolSteps = useMemo(() => parseToolSteps(liveLog), [liveLog]);
  const latestTool =
    toolSteps.length > 0 ? toolSteps[toolSteps.length - 1] : null;

  return (
    <motion.section
      initial={{ opacity: 0, y: 6 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.15 }}
      className="overflow-hidden rounded-[var(--radius-lg)] border border-[var(--blue-border)] bg-[var(--surface)]"
    >
      <div className="flex items-center justify-between gap-2 px-3.5 py-2.5">
        <div className="flex min-w-0 items-center gap-2.5">
          <StatusDot status={run.status} />
          <LoaderCircle className="h-3.5 w-3.5 shrink-0 animate-spin text-[var(--blue)]" />
          <span className="nova-shimmer-text truncate text-[12px] font-medium">
            {latestTool
              ? `正在执行 ${latestTool.tool}${latestTool.detail ? ` — ${latestTool.detail}` : ""}`
              : `${run.label || run.id} · ${statusLabel(run.status)}...`}
          </span>
        </div>

        <div className="flex shrink-0 items-center gap-2">
          {toolSteps.length > 0 && (
            <Badge tone="blue" mono>
              <Wrench className="h-3 w-3" />
              {toolSteps.length} 步工具调用
            </Badge>
          )}
          <span className="font-mono text-[11px] text-[var(--subtle-foreground)] tabular">
            {clock}
          </span>
          <button
            type="button"
            onClick={() => setRawOpen((v) => !v)}
            className="inline-flex cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] border border-[var(--border)] bg-[var(--surface-elevated)] px-2 py-0.5 text-[11px] text-[var(--muted-foreground)] transition-colors hover:text-[var(--foreground)]"
          >
            <Terminal className="h-3 w-3" />
            {rawOpen ? "收起终端流" : "查看终端流"}
            {rawOpen ? (
              <ChevronDown className="h-3 w-3" />
            ) : (
              <ChevronRight className="h-3 w-3" />
            )}
          </button>
        </div>
      </div>

      {/* Compact Tool Call Timeline */}
      {toolSteps.length > 0 && (
        <div className="border-t border-[var(--border)] bg-[var(--background)]/40 px-3.5 py-2">
          <div className="flex flex-wrap gap-1.5">
            {toolSteps.slice(-6).map((st, idx) => (
              <span
                key={`${st.tool}-${idx}`}
                title={st.detail || st.tool}
                className="inline-flex max-w-[260px] items-center gap-1.5 rounded-[var(--radius-sm)] border border-[var(--border)] bg-[var(--surface-elevated)] px-2 py-0.5 font-mono text-[10.5px] text-[var(--muted-foreground)]"
              >
                <Wrench className="h-2.5 w-2.5 shrink-0 text-[var(--blue)]" />
                <span className="shrink-0 font-medium text-[var(--foreground)]">
                  {st.tool}
                </span>
                {st.detail && (
                  <span className="truncate opacity-75">{st.detail}</span>
                )}
              </span>
            ))}
          </div>
        </div>
      )}

      {/* Expandable Raw Terminal Stream */}
      <AnimatePresence initial={false}>
        {rawOpen && (
          <motion.div
            initial={{ height: 0, opacity: 0 }}
            animate={{ height: "auto", opacity: 1 }}
            exit={{ height: 0, opacity: 0 }}
            transition={{ duration: 0.16 }}
            className="border-t border-[var(--border)]"
          >
            <pre
              ref={preRef}
              className="max-h-72 overflow-auto whitespace-pre-wrap break-words bg-[var(--code-bg)] p-3 font-mono text-[11px] leading-relaxed text-[var(--code-fg)]"
            >
              {liveLog || "智能体正在初始化隔离工作区与模型上下文..."}
            </pre>
          </motion.div>
        )}
      </AnimatePresence>
    </motion.section>
  );
}
