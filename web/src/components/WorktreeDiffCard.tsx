import { useEffect, useMemo, useState } from "react";
import {
  FileDiff,
  GitBranch,
  GitMerge,
  ShieldCheck,
  Trash2,
} from "lucide-react";

import { api } from "../lib/api";
import { cn, isTerminalStatus } from "../lib/utils";
import { useToastStore } from "../store/use-toast-store";
import type { DiffReport, Run } from "../types";
import { ConfirmDialog } from "./ui/dialogs";
import { Badge, Button } from "./ui/primitives";

function DiffLinesView({ patch }: { patch: string }) {
  const lines = useMemo(() => patch.split("\n"), [patch]);
  return (
    <pre className="mt-2.5 max-h-[340px] overflow-auto rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--code-bg)] p-3 font-mono text-[11px] leading-[1.55]">
      {lines.map((ln, idx) => {
        const cls =
          ln.startsWith("+") && !ln.startsWith("+++")
            ? "text-[var(--green)]"
            : ln.startsWith("-") && !ln.startsWith("---")
              ? "text-[var(--red)]"
              : ln.startsWith("@@")
                ? "text-[var(--blue)]"
                : "text-[var(--code-fg)]";
        return (
          <div key={idx} className={cn("whitespace-pre", cls)}>
            {ln || " "}
          </div>
        );
      })}
    </pre>
  );
}

export function WorktreeDiffCard({
  run,
  onRefresh,
}: {
  run: Run;
  onRefresh: () => void;
}) {
  const [diffReport, setDiffReport] = useState<DiffReport | null>(null);
  const [diffExpanded, setDiffExpanded] = useState(false);
  const [confirmAction, setConfirmAction] = useState<"land" | "clean" | null>(
    null,
  );
  const [actionBusy, setActionBusy] = useState(false);
  const pushToast = useToastStore((s) => s.pushToast);

  useEffect(() => {
    let cancelled = false;
    api
      .getRunDiff(run.id)
      .then((rep) => {
        if (!cancelled) setDiffReport(rep);
      })
      .catch(() => {
        if (!cancelled) setDiffReport(null);
      });
    return () => {
      cancelled = true;
    };
  }, [run.id, run.status, run.updated_at]);

  const handleConfirmWorktreeAction = async () => {
    if (!confirmAction) return;
    setActionBusy(true);
    try {
      if (confirmAction === "land") {
        const res = await api.landWorktree(run.id, true);
        pushToast(
          res.already_up_to_date
            ? "本地分支已是最新，已清理隔离沙盒"
            : `已合入本地分支 (${(res.commit_sha || "").slice(0, 8)})，未执行 push`,
          "green",
        );
      } else {
        await api.cleanWorktree(run.id, true);
        pushToast("已清理隔离 worktree 与临时分支", "green");
      }
      setConfirmAction(null);
      setDiffExpanded(false);
      onRefresh();
    } catch (err) {
      pushToast(`操作失败: ${(err as Error).message}`, "red");
    } finally {
      setActionBusy(false);
    }
  };

  return (
    <>
      <section className="rounded-[var(--radius-lg)] border border-[var(--border)] bg-[var(--surface)] p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <Badge tone="blue" mono>
              <GitBranch className="h-3 w-3" />
              {run.branch_name || "ensemble/worktree"}
            </Badge>
            <Badge tone="green">
              <ShieldCheck className="h-3 w-3" />
              主干零污染 · 禁止自动 push
            </Badge>
            {diffReport && (
              <span className="font-mono text-[11px] text-[var(--subtle-foreground)] tabular">
                {diffReport.has_changes
                  ? `${diffReport.commits_ahead} commit · ${diffReport.uncommitted} 未提交 · ${diffReport.changed_files?.length || 0} 文件`
                  : "无文件改动"}
              </span>
            )}
          </div>

          <div className="flex items-center gap-1.5">
            {diffReport?.patch && (
              <Button
                variant="secondary"
                size="xs"
                onClick={() => setDiffExpanded((v) => !v)}
              >
                <FileDiff className="h-3.5 w-3.5" />
                {diffExpanded ? "收起 Diff" : "查看 Diff"}
              </Button>
            )}
            {isTerminalStatus(run.status) && diffReport?.has_changes && (
              <Button
                variant="emerald"
                size="xs"
                onClick={() => setConfirmAction("land")}
              >
                <GitMerge className="h-3.5 w-3.5" />
                合入本地分支
              </Button>
            )}
            {isTerminalStatus(run.status) && (
              <Button
                variant="ghost"
                size="xs"
                onClick={() => setConfirmAction("clean")}
              >
                <Trash2 className="h-3.5 w-3.5" />
                清理沙盒
              </Button>
            )}
          </div>
        </div>

        <div className="mt-1.5 truncate font-mono text-[11px] text-[var(--subtle-foreground)]">
          {run.worktree_path}
        </div>

        {diffReport?.stat && (
          <pre className="mt-2 overflow-auto rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--code-bg)] px-2.5 py-2 font-mono text-[11px] text-[var(--muted-foreground)]">
            {diffReport.stat}
          </pre>
        )}

        {diffExpanded && diffReport?.patch && (
          <DiffLinesView patch={diffReport.patch} />
        )}
      </section>

      <ConfirmDialog
        open={confirmAction !== null}
        title={
          confirmAction === "land"
            ? "合入隔离分支改动到本地当前分支"
            : "清理隔离 Worktree 与临时分支"
        }
        eyebrow="worktree lifecycle"
        danger={confirmAction === "clean"}
        busy={actionBusy}
        confirmLabel={confirmAction === "land" ? "确认本地合入" : "确认清理"}
        description={
          confirmAction === "land"
            ? "将把隔离分支中的改动合并回该仓库当前本地分支，并清理临时 worktree。不会执行 git push。"
            : "将删除该任务对应的隔离 worktree 目录及 ensemble/* 临时分支，未合入的改动将被丢弃。"
        }
        detail={`Branch: ${run.branch_name || "-"}\nPath:   ${run.worktree_path || "-"}`}
        onCancel={() => setConfirmAction(null)}
        onConfirm={handleConfirmWorktreeAction}
      />
    </>
  );
}
