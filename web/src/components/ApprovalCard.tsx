// [INPUT]: 依赖 react、lucide-react、../lib/api、../types、../store/use-toast-store 与 ./ui/primitives
// [OUTPUT]: 导出 ApprovalCard 审批门禁决策卡片组件（展示宿主命令与工作目录，支持完整态与抽屉紧凑态，并优雅应对 409 冲突）
// [POS]: web/src/components 的安全审批交互单元，供 CenterWorkspace、RightInspector 与 TopologyInspectorDrawer 复用
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useState } from "react";
import { Check, ShieldAlert, Terminal, X } from "lucide-react";

import { api, ApiError } from "../lib/api";
import type { Approval } from "../types";
import { useToastStore } from "../store/use-toast-store";
import { Badge, Button, Input } from "./ui/primitives";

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
  const pushToast = useToastStore((s) => s.pushToast);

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

  const tone =
    approval.status === "approved"
      ? "green"
      : approval.status === "rejected"
        ? "red"
        : "amber";

  return (
    <div
      className={`rounded-[var(--radius-lg)] border bg-[var(--surface-elevated)] ${
        compact ? "p-3" : "p-3.5"
      } ${borderCls}`}
    >
      <div className="mb-1.5 flex flex-wrap items-center gap-1.5 text-[11px] text-[var(--subtle-foreground)]">
        <Badge tone={tone}>
          <ShieldAlert className="h-3 w-3" />
          {approval.status === "pending"
            ? "待审批"
            : approval.decision === "auto-approved"
              ? "Auto 自动放行"
              : approval.decision === "auto-denied"
                ? "Auto 红线拦截"
                : approval.status === "approved"
                  ? "已批准"
                  : "已拒绝"}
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
            <div className="break-all">HOST EXEC: {approval.exec_cmd}</div>
            {approval.exec_dir && (
              <div className="break-all text-[11px] text-[var(--muted-foreground)]">
                HOST DIR: {approval.exec_dir}
              </div>
            )}
          </div>
        </div>
      )}

      {approval.status === "pending" ? (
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
          决定: <span className="font-mono">{approval.decision}</span>{" "}
          {approval.decision_note}
          {approval.exec_output && (
            <pre className="mt-2 max-h-40 overflow-auto whitespace-pre-wrap break-all rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--code-bg)] p-2 font-mono text-[11px] text-[var(--green)]">
              {approval.exec_output}
            </pre>
          )}
        </div>
      )}
    </div>
  );
}
