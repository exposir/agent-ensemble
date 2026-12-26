// [INPUT]: 依赖 ./ui/dialogs 的 DialogFrame 模态框容器
// [OUTPUT]: 导出 ShortcutsDialog 全局键盘快捷键速查弹窗组件（含 ⌘= / ⌘- / ⌘0 视图缩放条目）
// [POS]: web/src/components 的辅助说明浮层，由 App.tsx 在触发 `?` 或命令面板动作时唤起
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { DialogFrame } from "./ui/dialogs";

const SHORTCUTS = [
  { keys: "⌘ K", desc: "打开全局命令面板（跳转工作区 / 任务 / 动作）" },
  { keys: "⌘ N", desc: "在当前工作区新建自治任务" },
  { keys: "⌘ 1", desc: "切换到三栏对话工作台视图" },
  { keys: "⌘ 2", desc: "切换到多智能体无限拓扑图画布" },
  { keys: "⌘ 3", desc: "切换到四列拖拽队列看板视图" },
  { keys: "⌘ I", desc: "展开 / 折叠右侧检查器面板" },
  { keys: "⌘ ⇧ L", desc: "切换深色 / 浅色 Nova 主题" },
  { keys: "⌘ S", desc: "保存当前工作区 STATE.md" },
  { keys: "⌘ /", desc: "打开或关闭本快捷键速查表" },
  { keys: "⌘ =", desc: "放大界面（⌘ ⇧ + 等效）" },
  { keys: "⌘ -", desc: "缩小界面" },
  { keys: "⌘ 0", desc: "恢复界面实际大小" },
  { keys: "Enter", desc: "发送 Goal / Steer（Shift+Enter 换行）" },
];

export function ShortcutsDialog({
  open,
  onClose,
}: {
  open: boolean;
  onClose: () => void;
}) {
  return (
    <DialogFrame
      open={open}
      title="键盘快捷键"
      eyebrow="keyboard navigation"
      onClose={onClose}
      className="max-w-[440px]"
    >
      <div className="divide-y divide-[var(--border)]">
        {SHORTCUTS.map((s) => (
          <div
            key={s.keys}
            className="flex items-center justify-between gap-3 py-2 text-[12px]"
          >
            <span className="text-[var(--muted-foreground)]">{s.desc}</span>
            <kbd className="shrink-0 rounded-[4px] border border-[var(--border-strong)] bg-[var(--surface)] px-2 py-0.5 font-mono text-[10.5px] text-[var(--foreground)]">
              {s.keys}
            </kbd>
          </div>
        ))}
      </div>
    </DialogFrame>
  );
}
