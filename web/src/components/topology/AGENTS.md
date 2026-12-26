module: web/src/components/topology/
level: L2
parent: ../AGENTS.md
members:
  TopologyInspectorDrawer.tsx: 拓扑节点与通信边侧滑详情抽屉，展示唤醒输入产出、任务依赖、审批审计与快捷发信表单（纵向详情区收口横向溢流）
  TopologyNodeCard.tsx: 多态画布节点卡片渲染器（Lead、Peer、Task DAG、静默收敛门与时序泳道轮次块）
  TopologyToolbarAndHud.tsx: 顶部双模态/范围/图层/隐藏已完成悬浮控制栏、空状态卡片、底部图例、SVG 缩略导航图与缩放 HUD
  TopologyWorldPlane.tsx: GPU 合成世界坐标图层，渲染团队簇框与已藏计数、沙盒域、泳道行、SVG 矢量边与中点协议胶囊
  use-topology-viewport.ts: 视口平移缩放、延迟指针捕获拖拽、触控板滚轮手势与 ResizeObserver 状态 Hook
protocol: 变更时更新此头部，然后检查 AGENTS.md
