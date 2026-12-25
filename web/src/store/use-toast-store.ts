// [INPUT]: 依赖 zustand 状态容器库
// [OUTPUT]: 导出 ToastItem 类型与 useToastStore 轻提示队列状态容器 Hook
// [POS]: web/src/store 的瞬态通知状态源，由业务操作调用 pushToast 并由 ToastViewport 订阅渲染
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { create } from "zustand";

export interface ToastItem {
  id: string;
  title: string;
  tone?: "neutral" | "green" | "red" | "amber";
}

interface ToastState {
  toasts: ToastItem[];
  pushToast: (title: string, tone?: ToastItem["tone"]) => void;
  dismissToast: (id: string) => void;
}

export const useToastStore = create<ToastState>((set) => ({
  toasts: [],
  pushToast: (title, tone = "neutral") => {
    const id = `${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
    set((s) => ({ toasts: [...s.toasts.slice(-4), { id, title, tone }] }));
    setTimeout(() => {
      set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) }));
    }, 2800);
  },
  dismissToast: (id) =>
    set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) })),
}));
