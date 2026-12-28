module: web/src/store/
level: L2
parent: ../AGENTS.md
members:
  use-ensemble-store.ts: Zustand v5 全局状态容器，维护概览快照、按需懒加载与归档家族缓存、实时标题流、子智能体折叠与拓扑隐藏已完成持久化偏好、空值分层的 Agent/模型选型与 composerModelVersion v2 旧值迁移、O(1) SSE 增量合并器与 useSelectedRunFamily 选择器
  use-toast-store.ts: Zustand 瞬态轻提示队列状态容器
protocol: 变更时更新此头部，然后检查 AGENTS.md
