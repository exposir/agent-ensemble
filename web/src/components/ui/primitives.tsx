// [INPUT]: 依赖 react 与 ../../lib/utils 的 cn 样式合并函数
// [OUTPUT]: 导出 Button、Badge、Input、Textarea、MicroLabel、Kbd、StatusDot、LivePingDot、LiveWaveBars 原子 UI 原语
// [POS]: web/src/components/ui 的 Nova 设计系统原子层，统一全站按钮尺寸、状态色标、运行波纹动效与 textarea 横向溢流收口
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import React from "react";

import { cn } from "../../lib/utils";

export type BadgeTone =
  | "neutral"
  | "green"
  | "red"
  | "amber"
  | "blue"
  | "purple";

const badgeToneClasses: Record<BadgeTone, string> = {
  neutral:
    "border-[var(--border)] bg-[var(--surface)] text-[var(--muted-foreground)]",
  green:
    "border-[var(--green-border)] bg-[var(--green-bg)] text-[var(--green)]",
  red: "border-[var(--red-border)] bg-[var(--red-bg)] text-[var(--red)]",
  amber:
    "border-[var(--amber-border)] bg-[var(--amber-bg)] text-[var(--amber)]",
  blue: "border-[var(--blue-border)] bg-[var(--blue-bg)] text-[var(--blue)]",
  purple:
    "border-[var(--purple-border)] bg-[var(--purple-bg)] text-[var(--purple)]",
};

export function Badge({
  tone = "neutral",
  mono = false,
  className,
  children,
  title,
}: {
  tone?: BadgeTone;
  mono?: boolean;
  className?: string;
  children: React.ReactNode;
  title?: string;
}) {
  return (
    <span
      title={title}
      className={cn(
        "inline-flex h-[20px] max-w-full shrink-0 items-center gap-1 rounded-[var(--radius-sm)] border px-1.5 text-[10.5px] font-medium leading-none whitespace-nowrap",
        mono && "font-mono tabular",
        badgeToneClasses[tone],
        className,
      )}
    >
      {children}
    </span>
  );
}

export type ButtonVariant =
  | "primary"
  | "emerald"
  | "secondary"
  | "ghost"
  | "danger"
  | "amber";
export type ButtonSize = "xs" | "sm" | "md";

const variantClasses: Record<ButtonVariant, string> = {
  primary:
    "border-[var(--primary)] bg-[var(--primary)] text-[var(--primary-foreground)] hover:opacity-88",
  emerald:
    "border-[var(--green-border)] bg-[var(--green-bg)] text-[var(--green)] hover:opacity-90",
  secondary:
    "border-[var(--border-strong)] bg-[var(--surface)] text-[var(--foreground)] hover:bg-[var(--surface-hover)]",
  ghost:
    "border-transparent bg-transparent text-[var(--muted-foreground)] hover:border-[var(--border)] hover:bg-[var(--surface)] hover:text-[var(--foreground)]",
  danger:
    "border-[var(--red-border)] bg-[var(--red-bg)] text-[var(--red)] hover:opacity-85",
  amber:
    "border-[var(--amber-border)] bg-[var(--amber-bg)] text-[var(--amber)] hover:opacity-85",
};

const sizeClasses: Record<ButtonSize, string> = {
  xs: "h-6 gap-1 px-2 text-[10.5px]",
  sm: "h-7 gap-1.5 px-2.5 text-[11.5px]",
  md: "h-8 gap-1.5 px-3 text-[12px]",
};

export interface ButtonProps
  extends React.ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: ButtonSize;
}

export const Button = React.forwardRef<HTMLButtonElement, ButtonProps>(
  function Button(
    {
      variant = "secondary",
      size = "sm",
      type = "button",
      className,
      ...props
    },
    ref,
  ) {
    return (
      <button
        ref={ref}
        type={type}
        className={cn(
          "inline-flex shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-md)] border font-medium whitespace-nowrap transition-all active:scale-[0.98] disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-40",
          variantClasses[variant],
          sizeClasses[size],
          className,
        )}
        {...props}
      />
    );
  },
);
Button.displayName = "Button";

const iconSizeClasses: Record<ButtonSize, string> = {
  xs: "h-6 w-6 p-0",
  sm: "h-7 w-7 p-0",
  md: "h-8 w-8 p-0",
};

export function IconButton({
  label,
  active = false,
  size = "sm",
  variant = "ghost",
  className,
  children,
  ...props
}: Omit<ButtonProps, "children"> & {
  label: string;
  active?: boolean;
  children: React.ReactNode;
}) {
  return (
    <Button
      aria-label={label}
      title={label}
      variant={variant}
      size={size}
      className={cn(
        iconSizeClasses[size],
        active &&
          "border-[var(--border-strong)] bg-[var(--surface-elevated)] text-[var(--foreground)]",
        className,
      )}
      {...props}
    >
      {children}
    </Button>
  );
}

export const Input = React.forwardRef<
  HTMLInputElement,
  React.InputHTMLAttributes<HTMLInputElement>
>(function Input({ className, ...props }, ref) {
  return (
    <input
      ref={ref}
      className={cn(
        "h-7 min-w-0 rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] px-2.5 text-[12px] text-[var(--foreground)] outline-none placeholder:text-[var(--subtle-foreground)] focus:border-[var(--border-strong)]",
        className,
      )}
      {...props}
    />
  );
});
Input.displayName = "Input";

export const Textarea = React.forwardRef<
  HTMLTextAreaElement,
  React.TextareaHTMLAttributes<HTMLTextAreaElement>
>(function Textarea({ className, ...props }, ref) {
  return (
    <textarea
      ref={ref}
      className={cn(
        "min-w-0 overflow-x-hidden rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] px-2.5 py-2 text-[12px] text-[var(--foreground)] outline-none placeholder:text-[var(--subtle-foreground)] focus:border-[var(--border-strong)]",
        className,
      )}
      {...props}
    />
  );
});
Textarea.displayName = "Textarea";

export function Select({
  className,
  ...props
}: React.SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <select
      className={cn(
        "h-7 max-w-[144px] shrink-0 cursor-pointer rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] px-2 text-[11.5px] text-[var(--foreground)] outline-none hover:border-[var(--border-strong)]",
        className,
      )}
      {...props}
    />
  );
}

export function MicroLabel({
  children,
  className,
}: {
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <span
      className={cn(
        "text-[9.5px] font-semibold uppercase tracking-[0.11em] text-[var(--subtle-foreground)]",
        className,
      )}
    >
      {children}
    </span>
  );
}

export function LivePingDot({
  tone = "green",
  className,
}: {
  tone?: "green" | "blue" | "amber";
  className?: string;
}) {
  const fill =
    tone === "blue"
      ? "bg-[var(--blue)]"
      : tone === "amber"
        ? "bg-[var(--amber)]"
        : "bg-[var(--green)]";
  return (
    <span
      aria-hidden="true"
      className={cn(
        "relative inline-flex h-2 w-2 shrink-0 items-center justify-center",
        className,
      )}
    >
      <span
        className={cn(
          "nova-radar-ring absolute inset-0 rounded-full opacity-75",
          fill,
        )}
      />
      <span className={cn("relative inline-block h-1.5 w-1.5 rounded-full", fill)} />
    </span>
  );
}

export function LiveWaveBars({
  tone = "green",
  className,
}: {
  tone?: "green" | "blue";
  className?: string;
}) {
  const fill = tone === "blue" ? "bg-[var(--blue)]" : "bg-[var(--green)]";
  return (
    <span
      aria-hidden="true"
      className={cn(
        "inline-flex h-2.5 shrink-0 items-end gap-[1.5px]",
        className,
      )}
    >
      <span className={cn("nova-wave-bar h-full w-[1.5px] rounded-full", fill)} />
      <span
        style={{ animationDelay: "0.18s" }}
        className={cn("nova-wave-bar h-full w-[1.5px] rounded-full", fill)}
      />
      <span
        style={{ animationDelay: "0.36s" }}
        className={cn("nova-wave-bar h-full w-[1.5px] rounded-full", fill)}
      />
    </span>
  );
}

export function StatusDot({
  status,
  className,
}: {
  status: string;
  className?: string;
}) {
  if (status === "running" || status === "claimed" || status === "verifying") {
    return (
      <LivePingDot
        tone={status === "verifying" ? "amber" : "green"}
        className={className}
      />
    );
  }
  const color =
    status === "idle"
      ? "bg-[var(--purple)] shadow-[0_0_0_3px_var(--purple-bg)]"
      : status === "waiting_approval"
        ? "bg-[var(--amber)] shadow-[0_0_0_3px_var(--amber-bg)]"
        : status === "done"
          ? "bg-[var(--green)]"
          : status === "failed" || status === "cancelled"
            ? "bg-[var(--red)]"
            : "bg-[var(--subtle-foreground)]";
  return (
    <span
      className={cn("inline-block h-1.5 w-1.5 shrink-0 rounded-full", color, className)}
    />
  );
}
