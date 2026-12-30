// [INPUT]: 依赖 react、motion/react、lucide-react、../lib/api、../store/use-toast-store、../types 与 ./ui/*
// [OUTPUT]: 导出 WorktreeDiffCard 隔离工作树代码差异预览、本地合并落地（Land）与清理卡片
// [POS]: web/src/components 的代码交付审查门禁卡，在会话持有受管 worktree 时挂载于工作台底部
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useEffect, useMemo, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import {
  ChevronDown,
  ChevronRight,
  FileCode2,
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
import { CopyButton } from "./ui/CopyButton";
import { ConfirmDialog } from "./ui/dialogs";
import { Badge, Button } from "./ui/primitives";

interface ParsedDiffFile {
  path: string;
  added: number;
  removed: number;
  lines: string[];
}

function parsePatchByFile(patch: string): ParsedDiffFile[] {
  if (!patch.trim()) return [];
  const rawLines = patch.split("\n");
  const files: ParsedDiffFile[] = [];
  let cur: ParsedDiffFile | null = null;

  for (const ln of rawLines) {
    if (ln.startsWith("diff --git ")) {
      const m = ln.match(/^diff --git a\/.+ b\/(.+)$/);
      cur = {
        path: m ? m[1] : ln.replace("diff --git ", ""),
        added: 0,
        removed: 0,
        lines: [ln],
      };
      files.push(cur);
      continue;
    }
    if (!cur) {
      cur = { path: "patch", added: 0, removed: 0, lines: [] };
      files.push(cur);
    }
    cur.lines.push(ln);
    if (ln.startsWith("+") && !ln.startsWith("+++")) cur.added++;
    if (ln.startsWith("-") && !ln.startsWith("---")) cur.removed++;
  }
  return files;
}

function FileDiffAccordion({
  file,
  defaultOpen,
}: {
  file: ParsedDiffFile;
  defaultOpen: boolean;
}) {
  const [open, setOpen] = useState(defaultOpen);

  return (
    <div className="overflow-hidden rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--code-bg)]">
      <div className="flex h-8 items-center justify-between gap-2 bg-[var(--surface-elevated)] px-2.5">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className="flex min-w-0 flex-1 cursor-pointer items-center gap-1.5 text-left"
        >
          {open ? (
            <ChevronDown className="h-3.5 w-3.5 shrink-0 text-[var(--subtle-foreground)]" />
          ) : (
            <ChevronRight className="h-3.5 w-3.5 shrink-0 text-[var(--subtle-foreground)]" />
          )}
          <FileCode2 className="h-3.5 w-3.5 shrink-0 text-[var(--muted-foreground)]" />
          <span className="truncate font-mono text-[11.5px] font-medium text-[var(--foreground)]">
            {file.path}
          </span>
        </button>

        <div className="flex shrink-0 items-center gap-1.5 font-mono text-[10.5px] tabular">
          {file.added > 0 && (
            <span className="text-[var(--green)]">+{file.added}</span>
          )}
          {file.removed > 0 && (
            <span className="text-[var(--red)]">-{file.removed}</span>
          )}
          <CopyButton text={file.path} label="复制路径" />
        </div>
      </div>

      <AnimatePresence initial={false}>
        {open && (
          <motion.div
            initial={{ height: 0, opacity: 0 }}
            animate={{ height: "auto", opacity: 1 }}
            exit={{ height: 0, opacity: 0 }}
            transition={{ duration: 0.14 }}
            className="border-t border-[var(--border)]"
          >
            <pre className="max-h-[340px] overflow-auto py-1.5 font-mono text-[11px] leading-[1.58]">
              {file.lines.map((ln, idx) => {
                const isAdd = ln.startsWith("+") && !ln.startsWith("+++");
                const isDel = ln.startsWith("-") && !ln.startsWith("---");
                const isHunk = ln.startsWith("@@");
                return (
                  <div
                    key={idx}
                    className={cn(
                      "flex whitespace-pre px-2.5",
                      isAdd && "bg-[var(--green-bg)] text-[var(--green)]",
                      isDel && "bg-[var(--red-bg)] text-[var(--red)]",
                      isHunk && "bg-[var(--blue-bg)] text-[var(--blue)]",
                      !isAdd && !isDel && !isHunk && "text-[var(--code-fg)]",
                    )}
                  >
                    <span className="mr-3 inline-block w-7 shrink-0 select-none text-right text-[10px] opacity-40 tabular">
                      {idx + 1}
                    </span>
                    <span>{ln || " "}</span>
                  </div>
                );
              })}
            </pre>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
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

  const parsedFiles = useMemo(
    () => parsePatchByFile(diffReport?.patch || ""),
    [diffReport?.patch],
  );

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
            <Badge
              tone="blue"
              mono
              title={run.branch_name || "ensemble/worktree"}
              className="max-w-full"
            >
              <GitBranch className="h-3 w-3 shrink-0" />
              <span className="truncate">
                {run.branch_name || "ensemble/worktree"}
              </span>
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

        <div className="mt-1.5 flex items-center gap-1.5">
          <span className="min-w-0 truncate font-mono text-[11px] text-[var(--subtle-foreground)]">
            {run.worktree_path}
          </span>
          {run.worktree_path && (
            <CopyButton text={run.worktree_path} label="复制沙盒路径" />
          )}
        </div>

        {diffReport?.stat && !diffExpanded && (
          <pre className="mt-2 overflow-auto rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--code-bg)] px-2.5 py-2 font-mono text-[11px] text-[var(--muted-foreground)]">
            {diffReport.stat}
          </pre>
        )}

        <AnimatePresence initial={false}>
          {diffExpanded && parsedFiles.length > 0 && (
            <motion.div
              initial={{ height: 0, opacity: 0 }}
              animate={{ height: "auto", opacity: 1 }}
              exit={{ height: 0, opacity: 0 }}
              transition={{ duration: 0.16 }}
              className="mt-2.5 space-y-2 overflow-hidden"
            >
              {parsedFiles.map((f, i) => (
                <FileDiffAccordion
                  key={`${f.path}-${i}`}
                  file={f}
                  defaultOpen={parsedFiles.length <= 3}
                />
              ))}
            </motion.div>
          )}
        </AnimatePresence>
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
