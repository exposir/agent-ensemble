module: web/src/store/
level: L2
parent: ../AGENTS.md
members:
  prefs-normalize.ts: 持久化偏好（沙盒、拓扑、黑板范围、归档开关、蜂群选型、选中 ID）纯归一化函数、32 条 FIFO 内存草稿与 64 条 LRU 缓存更新器
  use-ensemble-store.ts: Zustand v5 全局状态容器，维护概览快照、64 条封顶的懒加载会话与实时标题缓存、归档家族缓存、全量持久化 UI 偏好、按会话分桶的内存草稿、O(1) SSE 增量合并器与 useSelectedRunFamily 选择器
  use-toast-store.ts: Zustand 瞬态轻提示队列状态容器
protocol: 变更时更新此头部，然后检查 AGENTS.md
