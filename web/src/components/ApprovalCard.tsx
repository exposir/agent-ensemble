// [INPUT]: 依赖 react、lucide-react、../lib/api、../lib/utils、../types、../store/use-toast-store 与 ./ui/primitives
// [OUTPUT]: 导出 ApprovalCard 审批决策卡片与 ApprovalAuditList 分级审批审计列表组件（pending 置顶展开、已决态按 summary/compact 收口与长命令/输出按需展开）
// [POS]: web/src/components 的安全审批与审计交互单元，供 CenterWorkspace、RightInspector 与 TopologyInspectorDrawer 复用
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useMemo, useState } from "react";
import {
  Check,
  ChevronDown,
  ChevronRight,
  ShieldAlert,
  ShieldCheck,
  Terminal,
  X,
} from "lucide-react";

import { api, ApiError } from "../lib/api";
import { relTime } from "../lib/utils";
import type { Approval } from "../types";
import { useToastStore } from "../store/use-toast-store";
import { Badge, Button, Input, type BadgeTone } from "./ui/primitives";

const LONG_CMD_CHAR_LIMIT = 140;
const LONG_CMD_LINE_LIMIT = 2;

function approvalTone(status: Approval["status"]): BadgeTone {
  if (status === "approved") return "green";
  if (status === "rejected") return "red";
  return "amber";
}

function approvalBadgeLabel(approval: Approval, short = false): string {
  if (approval.status === "pending") return "待审批";
  if (approval.decision === "auto-approved") {
    return short ? "Auto 放行" : "Auto 自动放行";
  }
  if (approval.decision === "auto-denied") {
    return short ? "Auto 拦截" : "Auto 红线拦截";
  }
  return approval.status === "approved" ? "已批准" : "已拒绝";
}

function isLongExecCmd(cmd?: string): boolean {
  if (!cmd) return false;
  return (
    cmd.length > LONG_CMD_CHAR_LIMIT ||
    cmd.split("\n").length > LONG_CMD_LINE_LIMIT
  );
}

function countOutputLines(output: string): number {
  const trimmed = output.replace(/\n$/, "");
  if (!trimmed) return 1;
  return trimmed.split("\n").length;
}

export function ApprovalCard({
  approval,
  compact = false,
  onDecided,
}: {
  approval: Approval;
  compact?: boolean;
  onDecided: () => void;
}) {
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [cmdExpanded, setCmdExpanded] = useState(false);
  const [outputExpanded, setOutputExpanded] = useState(false);
  const pushToast = useToastStore((s) => s.pushToast);

  const isPending = approval.status === "pending";
  const collapsibleCmd = !isPending && isLongExecCmd(approval.exec_cmd);

  const decide = async (status: "approved" | "rejected") => {
    setBusy(true);
    try {
      await api.decideApproval(approval.id, {
        status,
        decision:
          status === "approved"
            ? approval.recommended || "approved"
            : "rejected",
        note: note.trim(),
      });
      pushToast(
        status === "approved" ? "已批准并在宿主机执行" : "已拒绝该请求",
        status === "approved" ? "green" : "amber",
      );
      onDecided();
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        pushToast("该审批已处理，已刷新最新状态", "amber");
        onDecided();
      } else {
        pushToast(`操作失败: ${(err as Error).message}`, "red");
      }
    } finally {
      setBusy(false);
    }
  };

  const borderCls =
    approval.status === "approved"
      ? "border-[var(--green-border)]"
      : approval.status === "rejected"
        ? "border-[var(--red-border)]"
        : "border-[var(--amber-border)]";

  const tone = approvalTone(approval.status);
  const outputLines = approval.exec_output
    ? countOutputLines(approval.exec_output)
    : 0;

  return (
    <div
      className={`rounded-[var(--radius-lg)] border bg-[var(--surface-elevated)] ${
        compact ? "p-3" : "p-3.5"
      } ${borderCls}`}
    >
      <div className="mb-1.5 flex flex-wrap items-center gap-1.5 text-[11px] text-[var(--subtle-foreground)]">
        <Badge tone={tone}>
          <ShieldAlert className="h-3 w-3" />
          {approvalBadgeLabel(approval)}
        </Badge>
        <span className="font-mono">{approval.category}</span>
        <span>·</span>
        <span className="font-mono">{approval.id}</span>
      </div>

      <div className="mb-1 text-[13px] font-semibold break-words text-[var(--foreground)]">
        {approval.title}
      </div>

      {approval.context && (
        <div className="mb-2.5 whitespace-pre-wrap break-words text-[12px] text-[var(--muted-foreground)]">
          {approval.context}
        </div>
      )}

      {approval.exec_cmd && (
        <div className="mb-2.5 flex items-start gap-2 rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--code-bg)] px-2.5 py-2 font-mono text-[11.5px] text-[var(--amber)]">
          <Terminal className="mt-0.5 h-3.5 w-3.5 shrink-0" />
          <div className="min-w-0 flex-1 space-y-1">
            <div
              data-testid="approval-exec-cmd"
              className={
                collapsibleCmd && !cmdExpanded
                  ? "line-clamp-2 break-all"
                  : "break-all"
              }
            >
              HOST EXEC: {approval.exec_cmd}
            </div>
            {collapsibleCmd && (
              <button
                type="button"
                data-testid="approval-cmd-toggle"
                onClick={() => setCmdExpanded((v) => !v)}
                className="inline-flex cursor-pointer items-center gap-1 font-sans text-[11px] font-medium text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
              >
                {cmdExpanded ? "收起" : "展开命令"}
              </button>
            )}
            {approval.exec_dir && (
              <div className="break-all text-[11px] text-[var(--muted-foreground)]">
                HOST DIR: {approval.exec_dir}
              </div>
            )}
          </div>
        </div>
      )}

      {isPending ? (
        <div className="flex flex-wrap items-center gap-2">
          <Input
            value={note}
            onChange={(e) => setNote(e.target.value)}
            placeholder="可选审批备注..."
            className={compact ? "w-full flex-auto" : "min-w-[160px] flex-1"}
          />
          <Button
            variant="emerald"
            size="sm"
            disabled={busy}
            onClick={() => decide("approved")}
          >
            <Check className="h-3.5 w-3.5" />
            {approval.exec_cmd ? "批准并在宿主执行" : "批准"}
          </Button>
          <Button
            variant="danger"
            size="sm"
            disabled={busy}
            onClick={() => decide("rejected")}
          >
            <X className="h-3.5 w-3.5" />
            拒绝
          </Button>
        </div>
      ) : (
        <div className="text-[11.5px] text-[var(--subtle-foreground)]">
          <div>
            决定: <span className="font-mono">{approval.decision}</span>{" "}
            {approval.decision_note}
          </div>
          {approval.exec_output && (
            <div className="mt-2">
              <button
                type="button"
                data-testid="approval-output-toggle"
                onClick={() => setOutputExpanded((v) => !v)}
                className="inline-flex cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] border border-[var(--border)] bg-[var(--surface)] px-2 py-0.5 text-[11px] font-medium text-[var(--muted-foreground)] transition-colors hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
              >
                {outputExpanded ? (
                  <ChevronDown className="h-3 w-3" />
                ) : (
                  <ChevronRight className="h-3 w-3" />
                )}
                {outputExpanded
                  ? `收起输出 (${outputLines} 行)`
                  : `查看输出 (${outputLines} 行)`}
              </button>
              {outputExpanded && (
                <pre
                  data-testid="approval-exec-output"
                  className="mt-1.5 max-h-40 overflow-auto whitespace-pre-wrap break-all rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--code-bg)] p-2 font-mono text-[11px] text-[var(--green)]"
                >
                  {approval.exec_output}
                </pre>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

function SettledApprovalRow({
  approval,
  compactCard,
  expanded,
  onToggle,
  onDecided,
}: {
  approval: Approval;
  compactCard: boolean;
  expanded: boolean;
  onToggle: () => void;
  onDecided: () => void;
}) {
  const tone = approvalTone(approval.status);
  const ts = approval.decided_at || approval.created_at;

  return (
    <div data-testid="settled-approval-row" className="space-y-1.5">
      <button
        type="button"
        onClick={onToggle}
        aria-expanded={expanded}
        className="flex w-full cursor-pointer items-center gap-2 rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface-elevated)] px-2.5 py-1.5 text-left transition-colors hover:bg-[var(--surface-hover)]"
      >
        {expanded ? (
          <ChevronDown className="h-3.5 w-3.5 shrink-0 text-[var(--subtle-foreground)]" />
        ) : (
          <ChevronRight className="h-3.5 w-3.5 shrink-0 text-[var(--subtle-foreground)]" />
        )}
        <Badge tone={tone} className="h-[18px] px-1.5 text-[10px]">
          {approvalBadgeLabel(approval, true)}
        </Badge>
        <span className="min-w-0 flex-1 truncate text-[12px] text-[var(--foreground)]">
          {approval.title}
        </span>
        {ts && (
          <span className="shrink-0 font-mono text-[10.5px] text-[var(--subtle-foreground)]">
            {relTime(ts)}
          </span>
        )}
      </button>
      {expanded && (
        <ApprovalCard
          approval={approval}
          compact={compactCard}
          onDecided={onDecided}
        />
      )}
    </div>
  );
}

export interface ApprovalAuditListProps {
  approvals: Approval[];
  onDecided: () => void;
  mode: "summary" | "compact";
  maxInitial?: number;
  compactCard?: boolean;
}

export function ApprovalAuditList({
  approvals,
  onDecided,
  mode,
  maxInitial,
  compactCard = false,
}: ApprovalAuditListProps) {
  const [summaryExpanded, setSummaryExpanded] = useState(false);
  const [showAllSettled, setShowAllSettled] = useState(false);
  const [expandedIds, setExpandedIds] = useState<Record<string, boolean>>({});

  const { pending, settled, approvedCount, rejectedCount, hasAuto } =
    useMemo(() => {
      const nextPending: Approval[] = [];
      const nextSettled: Approval[] = [];
      let approved = 0;
      let rejected = 0;
      let auto = false;
      for (const apr of approvals) {
        if (apr.status === "pending") {
          nextPending.push(apr);
          continue;
        }
        nextSettled.push(apr);
        if (apr.status === "approved") approved++;
        else if (apr.status === "rejected") rejected++;
        if (
          apr.decision === "auto-approved" ||
          apr.decision === "auto-denied"
        ) {
          auto = true;
        }
      }
      return {
        pending: nextPending,
        settled: nextSettled,
        approvedCount: approved,
        rejectedCount: rejected,
        hasAuto: auto,
      };
    }, [approvals]);

  if (approvals.length === 0) return null;

  const limit = maxInitial ?? (mode === "summary" ? 8 : 5);
  const visibleSettled = showAllSettled ? settled : settled.slice(0, limit);
  const hiddenCount = Math.max(0, settled.length - visibleSettled.length);

  const toggleRow = (id: string) => {
    setExpandedIds((prev) => ({ ...prev, [id]: !prev[id] }));
  };

  const renderSettledRows = () => (
    <div className="space-y-1.5">
      {visibleSettled.map((apr) => (
        <SettledApprovalRow
          key={apr.id}
          approval={apr}
          compactCard={compactCard}
          expanded={Boolean(expandedIds[apr.id])}
          onToggle={() => toggleRow(apr.id)}
          onDecided={onDecided}
        />
      ))}
      {settled.length > limit && (
        <button
          type="button"
          data-testid="settled-approvals-expand-all"
          onClick={() => setShowAllSettled((v) => !v)}
          className="flex w-full cursor-pointer items-center justify-center rounded-[var(--radius-md)] border border-dashed border-[var(--border)] py-1.5 text-[11.5px] font-medium text-[var(--muted-foreground)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]"
        >
          {showAllSettled
            ? `收起至前 ${limit} 条`
            : `展开全部 ${settled.length} 条（还有 ${hiddenCount} 条）`}
        </button>
      )}
    </div>
  );

  return (
    <div className="space-y-2">
      {pending.map((apr) => (
        <ApprovalCard
          key={apr.id}
          approval={apr}
          compact={compactCard}
          onDecided={onDecided}
        />
      ))}

      {settled.length > 0 && mode === "summary" && (
        <div className="space-y-2">
          <button
            type="button"
            data-testid="settled-approvals-summary"
            aria-expanded={summaryExpanded}
            onClick={() => setSummaryExpanded((v) => !v)}
            className="flex w-full cursor-pointer items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface-elevated)] px-3 py-2 text-left text-[12px] transition-colors hover:bg-[var(--surface-hover)]"
          >
            <ShieldCheck
              className={`h-3.5 w-3.5 shrink-0 ${
                rejectedCount > 0 ? "text-[var(--amber)]" : "text-[var(--green)]"
              }`}
            />
            <span className="min-w-0 flex-1 truncate text-[var(--muted-foreground)]">
              <span className="font-medium text-[var(--foreground)]">
                {hasAuto ? "Auto 审计" : "历史审批"}
              </span>
              {"："}
              {approvedCount > 0 && (
                <span className="text-[var(--green)]">
                  {approvedCount} 放行
                </span>
              )}
              {approvedCount > 0 && rejectedCount > 0 && " · "}
              {rejectedCount > 0 && (
                <span className="text-[var(--red)]">{rejectedCount} 拦截</span>
              )}
            </span>
            <span className="inline-flex shrink-0 items-center gap-1 text-[11px] text-[var(--subtle-foreground)]">
              {summaryExpanded ? "收起" : "展开查看"}
              {summaryExpanded ? (
                <ChevronDown className="h-3.5 w-3.5" />
              ) : (
                <ChevronRight className="h-3.5 w-3.5" />
              )}
            </span>
          </button>
          {summaryExpanded && renderSettledRows()}
        </div>
      )}

      {settled.length > 0 && mode === "compact" && (
        <div data-testid="settled-approvals-compact" className="space-y-1.5">
          {renderSettledRows()}
        </div>
      )}
    </div>
  );
}
