module: web/src/components/
level: L2
parent: ../AGENTS.md
members:
  ActiveWaveSection.tsx: 蜂群/团队黑板追投指令与本波次实时进展卡片（在入口代理 idle + 子工蜂 running 时于主时间线末尾呈现活跃工蜂、任务与本会话最新黑板动态）
  ApprovalCard.test.tsx: ApprovalCard 与 ApprovalAuditList 分级审批收口、摘要折叠、长命令截断与输出按需展开回归单测
  ApprovalCard.tsx: Auto / 手动安全审批门禁卡片 ApprovalCard 与分级收口列表 ApprovalAuditList（pending 置顶展开、已决态 summary/compact 折叠与长命令/输出按需展开）
  AutopilotPanel.tsx: 工作区零 Token Git 传感与定时巡航配置面板（含一键预设模板、日预算熔断与启停删）
  CenterWorkspace.tsx: 工作台中央主视图，承载选中会话按需 Gzip 懒加载、归档家族成员与历史任务黑板注入、多轮对话流、内联附件缩略图与直接发信弹窗，主滚动区收口横向溢流
  CommandPalette.tsx: 全局 ⌘K 命令面板浮层，支持工作区、会话、视图模式与系统动作秒级跳转，结果列表收口横向溢流
  ComposerBar.tsx: 底部会话组长对话、新建独立会话、子成员定向插话、按目标分桶草稿保活与多模态附件上传输入栏（持久化选型、沙盒与蜂群投递偏好，主输入框横向溢流收口）
  ErrorBoundary.tsx: 全局与局部 React 渲染异常边界组件（支持跳过当前选中会话并重载与紧凑内联重试模式）
  KanbanBoardView.tsx: 按运行状态分列并支持 @dnd-kit 拖拽流转的状态看板视图（复用 runDisplayTitle 清洗标题，看板与列滚动区收口横向溢流）
  LeftSidebar.tsx: 左侧工作区列表（置顶与拖拽排序）、按根会话归属跨仓成员的团队会话树、根会话右键菜单与行内重命名、持久化且选中自动展开的已归档折叠区及预算计量栏（纵向滚动区收口横向溢流）
  WorkspaceSidebarItem.tsx: 工作区可拖拽会话树项渲染单元，以目录-根会话-子成员三级缩进导轨与字号/语义色权重区分层级，默认折叠子智能体并纯手动持久控制，支持跨仓徽标、行内重命名、右键菜单入口与终态根会话悬停软归档
  LiveStreamCard.tsx: 活跃会话实时工具流与标准输出折叠观察卡片
  RightInspector.tsx: 右侧多页签检视栏（团队成员拓扑树含归档家族只读视图、审批审计、巡航面板、持久化范围的共享黑板与 STATE.md 在线编辑器，页签纵向滚动区收口横向溢流）
  ShortcutsDialog.tsx: 全局键盘快捷键速查模态弹窗（含 ⌘= / ⌘- / ⌘0 视图缩放条目）
  TeamTaskBoardCard.test.tsx: 共享任务池双行分层、多 blocked_by 独立折行胶囊与 ActiveWaveSection/TopologyInspectorDrawer 防 Flexbox 挤压回归单测
  TeamTaskBoardCard.tsx: 共享任务池（team_tasks）双行分层折叠清单与在线追加任务卡片
  ToastViewport.tsx: 右下角非阻塞瞬态轻提示队列渲染器
  TopBar.tsx: 顶部 macOS 原生风格标题栏（三视图切换、队友速切、失败分片一键补跑、Auto 审批开关与主题切换）
  TopologyCanvasView.tsx: 双模态无限拓扑画布主协调器，串联「隐藏已完成」裁剪、图计算、视口裁剪、抽屉懒加载与子层装配
  TurnOutputCard.test.tsx: TurnOutputCard 顶部单轮编排事实条渲染、6 枚上限 +K 折叠与点击工蜂芯片跳转单测
  useWorkspaceScroll.test.tsx: 工作台滚动状态机回归单测（发信追底、上滑中断、单/多轮首屏锚定、水合补锚、64 条 FIFO 记忆与防闪烁）
  useWorkspaceScroll.ts: 工作台滚动状态机 Hook，封装 64 条 FIFO 内存位置记忆、发信/活跃粘底、历史终稿锚定、ResizeObserver 追高与用户交互中断护栏
  WorkspaceSubcards.tsx: 工作台欢迎引导区、带单轮编排事实条的可折叠回答卡片及队友/黑板/自治决策子视图组件
  WorktreeDiffCard.tsx: 隔离工作树代码差异预览、本地合并落地（Land）与沙盒回收卡片
protocol: 变更时更新此头部，然后检查 AGENTS.md
