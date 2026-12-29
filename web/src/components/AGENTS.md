module: web/src/components/
level: L2
parent: ../AGENTS.md
members:
  ActiveWaveSection.tsx: 蜂群/团队黑板追投指令与本波次实时进展卡片（在入口代理 idle + 子工蜂 running 时于主时间线末尾呈现活跃工蜂、任务与本会话最新黑板动态）
  ApprovalCard.tsx: Auto / 手动安全审批门禁决策与审计展示卡片（展示宿主命令与工作目录，409 冲突优雅提示并刷新概览）
  AutopilotPanel.tsx: 工作区零 Token Git 传感与定时巡航配置面板（含一键预设模板、日预算熔断与启停删）
  CenterWorkspace.tsx: 工作台中央主视图，承载选中会话按需 Gzip 懒加载、归档家族成员与历史任务黑板注入、多轮对话流、内联附件缩略图与直接发信弹窗，主滚动区收口横向溢流
  CommandPalette.tsx: 全局 ⌘K 命令面板浮层，支持工作区、会话、视图模式与系统动作秒级跳转，结果列表收口横向溢流
  ComposerBar.tsx: 底部会话组长对话、新建独立会话、子成员定向插话与多模态附件上传输入栏（默认分层 agy / gemini-4-neon-high 选型、显式 claude 保留、沙盒选择、验收配置、粘贴拖拽、IME 守卫与主输入框横向溢流收口）
  KanbanBoardView.tsx: 按运行状态分列并支持 @dnd-kit 拖拽流转的状态看板视图（看板与列滚动区收口横向溢流）
  LeftSidebar.tsx: 左侧工作区列表（置顶与拖拽排序）、可折叠/可一键隐藏子智能体的团队会话树、支持搜索过滤与匹配计数的已归档折叠区及预算计量栏（纵向滚动区收口横向溢流）
  WorkspaceSidebarItem.tsx: 工作区可拖拽会话树项渲染单元，以目录-根会话-子成员三级缩进导轨与字号/语义色权重区分层级，支持子智能体折叠与终态根会话悬停软归档
  LiveStreamCard.tsx: 活跃会话实时工具流与标准输出折叠观察卡片
  RightInspector.tsx: 右侧多页签检视栏（团队成员拓扑树含归档家族只读视图、审批审计、共享黑板与 STATE.md 在线编辑器，页签纵向滚动区收口横向溢流）
  ShortcutsDialog.tsx: 全局键盘快捷键速查模态弹窗（含 ⌘= / ⌘- / ⌘0 视图缩放条目）
  TeamTaskBoardCard.tsx: 共享任务池（team_tasks）折叠清单与在线追加任务卡片
  ToastViewport.tsx: 右下角非阻塞瞬态轻提示队列渲染器
  TopBar.tsx: 顶部 macOS 原生风格标题栏（三视图切换、队友速切、失败分片一键补跑、Auto 审批开关与主题切换）
  TopologyCanvasView.tsx: 双模态无限拓扑画布主协调器，串联「隐藏已完成」裁剪、图计算、视口裁剪、抽屉懒加载与子层装配
  WorkspaceSubcards.tsx: 工作台欢迎引导区、可折叠轮次回答卡片及队友/黑板/自治决策子视图组件
  WorktreeDiffCard.tsx: 隔离工作树代码差异预览、本地合并落地（Land）与沙盒回收卡片
protocol: 变更时更新此头部，然后检查 AGENTS.md
