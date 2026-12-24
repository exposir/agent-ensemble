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
