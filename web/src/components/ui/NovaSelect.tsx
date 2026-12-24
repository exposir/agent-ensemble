import React, { useEffect, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import { Check, ChevronDown } from "lucide-react";

import { cn } from "../../lib/utils";

export interface NovaSelectOption {
  value: string;
  label: string;
  sub?: string;
}

export function NovaSelect({
  value,
  options,
  onChange,
  icon,
  title,
  placement = "top",
  className,
  menuClassName,
}: {
  value: string;
  options: NovaSelectOption[];
  onChange: (value: string) => void;
  icon?: React.ReactNode;
  title?: string;
  placement?: "top" | "bottom";
  className?: string;
  menuClassName?: string;
}) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement | null>(null);

  const selected = options.find((o) => o.value === value) || options[0];

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    window.addEventListener("mousedown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("mousedown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  return (
    <div ref={rootRef} className={cn("relative inline-block", className)}>
      <button
        type="button"
        title={title}
        aria-haspopup="listbox"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
        className={cn(
          "inline-flex h-7 max-w-[168px] cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] px-2 text-[11.5px] font-medium text-[var(--foreground)] transition-all hover:border-[var(--border-strong)] hover:bg-[var(--surface-hover)] active:scale-[0.98]",
          open && "border-[var(--border-strong)] bg-[var(--surface-hover)]",
        )}
      >
        {icon && (
          <span className="shrink-0 text-[var(--subtle-foreground)]">
            {icon}
          </span>
        )}
        <span className="min-w-0 flex-1 truncate">
          {selected?.label || value}
        </span>
        <ChevronDown
          className={cn(
            "h-3 w-3 shrink-0 text-[var(--subtle-foreground)] transition-transform duration-150",
            open && "rotate-180",
          )}
        />
      </button>

      <AnimatePresence>
        {open && (
          <motion.div
            role="listbox"
            initial={{
              opacity: 0,
              y: placement === "top" ? 4 : -4,
              scale: 0.98,
            }}
            animate={{ opacity: 1, y: 0, scale: 1 }}
            exit={{
              opacity: 0,
              y: placement === "top" ? 3 : -3,
              scale: 0.985,
            }}
            transition={{ duration: 0.12 }}
            className={cn(
              "absolute left-0 z-50 max-h-64 min-w-[196px] overflow-y-auto rounded-[var(--radius-lg)] border border-[var(--border-strong)] bg-[var(--surface-elevated)] p-1 shadow-[0_16px_48px_rgba(0,0,0,0.48)]",
              placement === "top" ? "bottom-full mb-1.5" : "top-full mt-1.5",
              menuClassName,
            )}
          >
            {options.map((opt) => {
              const active = opt.value === value;
              return (
                <button
                  key={opt.value}
                  type="button"
                  role="option"
                  aria-selected={active}
                  onClick={() => {
                    onChange(opt.value);
                    setOpen(false);
                  }}
                  className={cn(
                    "flex w-full cursor-pointer items-center gap-2 rounded-[var(--radius-sm)] px-2 py-1.5 text-left transition-colors",
                    active
                      ? "bg-[var(--surface-active)] text-[var(--foreground)]"
                      : "text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)]",
                  )}
                >
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-[11.5px] font-medium">
                      {opt.label}
                    </div>
                    {opt.sub && (
                      <div className="truncate font-mono text-[10px] text-[var(--subtle-foreground)]">
                        {opt.sub}
                      </div>
                    )}
                  </div>
                  {active && (
                    <Check className="h-3.5 w-3.5 shrink-0 text-[var(--green)]" />
                  )}
                </button>
              );
            })}
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  );
}
