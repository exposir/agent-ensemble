module: web/src/components/ui/
level: L2
parent: ../AGENTS.md
members:
  CopyButton.tsx: 剪贴板一键复制与勾选状态反馈原子按钮
  MarkdownView.test.tsx: MarkdownView 单调状态机解析、毒样本性能、表格列宽、ErrorBoundary 降级恢复、拓扑环保护与 Store 缓存封顶回归单测
  MarkdownView.tsx: 确定性零外部重依赖 GFM Markdown 渲染器（单调线性块解析器支持嵌套围栏与带参 info string、宽约束表格、内联 ErrorBoundary 容错与 XSS 防护）
  NovaSelect.tsx: 定制化弹出式单选下拉选择器控件（列表纵向滚动收口横向溢流）
  dialogs.tsx: Portal 通用模态框骨架 DialogFrame 与二次确认弹窗 ConfirmDialog（内容区纵向滚动收口横向溢流）
  primitives.tsx: Nova 设计系统原子原语（Button、Badge、Input、Textarea、StatusDot、LivePingDot、LiveWaveBars，Textarea 收口横向溢流）
protocol: 变更时更新此头部，然后检查 AGENTS.md
