module: web/src/
level: L2
parent: ../../AGENTS.md
members:
  App.test.tsx: 控制平面全模态交互、拓扑点击抽屉、看板拖拽、O(1) SSE 增量合并、断线重连/溢出重同步/休眠唤醒、归档家族注入、归档搜索过滤与横向溢流回归单测套件
  App.tsx: 根级应用外壳，承载 EventSource 增量事件流与断线重连/溢出重同步、休眠唤醒补拉、归档家族按需加载、三栏可调面板与全局快捷键编排
  index.css: Tailwind v4 全局样式表、Nova 暗亮双主题语义色标、textarea 纵向滚动横向收口基线与拓扑画布视觉样式
  main.tsx: React 19 StrictMode 与顶层 ErrorBoundary 浏览器 DOM 挂载引导入口
  types.ts: 与后端 JSON/SSE 协议一一对齐的前端全量领域模型定义（含 RunFamilyDetail 归档家族契约）
protocol: 变更时更新此头部，然后检查 AGENTS.md
