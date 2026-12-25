// [INPUT]: 依赖 motion/react、lucide-react 与 ../store/use-toast-store
// [OUTPUT]: 导出 ToastViewport 右下角全局轻提示队列渲染器
// [POS]: web/src/components 的非阻塞瞬态反馈层，挂载于 App 根容器末尾
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { AnimatePresence, motion } from "motion/react";
import { AlertCircle, CheckCircle2, Info, X } from "lucide-react";

import { useToastStore } from "../store/use-toast-store";

export function ToastViewport() {
  const toasts = useToastStore((s) => s.toasts);
  const dismiss = useToastStore((s) => s.dismissToast);

  return (
    <div className="pointer-events-none fixed right-4 bottom-4 z-[95] flex flex-col gap-2">
      <AnimatePresence>
        {toasts.map((t) => {
          const Icon =
            t.tone === "green"
              ? CheckCircle2
              : t.tone === "red" || t.tone === "amber"
                ? AlertCircle
                : Info;
          const toneCls =
            t.tone === "green"
              ? "border-[var(--green-border)] text-[var(--green)]"
              : t.tone === "red"
                ? "border-[var(--red-border)] text-[var(--red)]"
                : t.tone === "amber"
                  ? "border-[var(--amber-border)] text-[var(--amber)]"
                  : "border-[var(--border-strong)] text-[var(--foreground)]";
          return (
            <motion.div
              key={t.id}
              initial={{ opacity: 0, y: 8, scale: 0.97 }}
              animate={{ opacity: 1, y: 0, scale: 1 }}
              exit={{ opacity: 0, y: 4, scale: 0.97 }}
              transition={{ duration: 0.15 }}
              className={`pointer-events-auto flex max-w-[380px] items-center gap-2 rounded-[var(--radius-md)] border bg-[var(--surface-elevated)] px-3 py-2 text-[12px] shadow-[0_12px_36px_rgba(0,0,0,0.42)] ${toneCls}`}
            >
              <Icon className="h-3.5 w-3.5 shrink-0" />
              <span className="min-w-0 flex-1 break-words text-[var(--foreground)]">
                {t.title}
              </span>
              <button
                type="button"
                onClick={() => dismiss(t.id)}
                className="shrink-0 cursor-pointer text-[var(--subtle-foreground)] hover:text-[var(--foreground)]"
              >
                <X className="h-3 w-3" />
              </button>
            </motion.div>
          );
        })}
      </AnimatePresence>
    </div>
  );
}
