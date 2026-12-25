// [INPUT]: 依赖 react、lucide-react、../../lib/utils 与浏览器 navigator.clipboard API
// [OUTPUT]: 导出 CopyButton 一键复制与勾选反馈原子按钮组件
// [POS]: web/src/components/ui 的通用剪贴板交互原语，供 Markdown 代码块、回答卡片与路径栏复用
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { useEffect, useRef, useState } from "react";
import { Check, Copy } from "lucide-react";

import { cn } from "../../lib/utils";

export function CopyButton({
  text,
  label = "复制",
  copiedLabel = "已复制",
  showLabel = false,
  className,
}: {
  text: string;
  label?: string;
  copiedLabel?: string;
  showLabel?: boolean;
  className?: string;
}) {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number | null>(null);

  useEffect(
    () => () => {
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    },
    [],
  );

  const handleCopy = async (e: React.MouseEvent) => {
    e.stopPropagation();
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(text);
      } else {
        const el = document.createElement("textarea");
        el.value = text;
        el.style.position = "fixed";
        el.style.opacity = "0";
        document.body.appendChild(el);
        el.select();
        document.execCommand("copy");
        document.body.removeChild(el);
      }
      setCopied(true);
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
      timerRef.current = window.setTimeout(() => setCopied(false), 1500);
    } catch {
      // ignore clipboard denial
    }
  };

  return (
    <button
      type="button"
      onClick={handleCopy}
      title={copied ? copiedLabel : label}
      className={cn(
        "inline-flex h-6 cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] border border-transparent px-1.5 text-[11px] text-[var(--subtle-foreground)] transition-all hover:border-[var(--border)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)] active:scale-[0.96]",
        copied && "text-[var(--green)] hover:text-[var(--green)]",
        className,
      )}
    >
      {copied ? (
        <Check className="h-3 w-3 shrink-0" />
      ) : (
        <Copy className="h-3 w-3 shrink-0" />
      )}
      {showLabel && <span>{copied ? copiedLabel : label}</span>}
    </button>
  );
}
