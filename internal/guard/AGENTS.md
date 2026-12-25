module: internal/guard/
level: L2
parent: ../../AGENTS.md
members:
  automode.go: Auto 审批安全分类器，自动放行沙盒内常规动作并拦截推送、发布与高危系统指令
  automode_test.go: Auto 审批分类规则正反例单测套件
  guard.go: 四层硬外墙策略引擎（递归深度上限、项目预算上限、受保护路径与主分支引用快照回滚）
  guard_test.go: 硬外墙深度、预算、受保护路径与分支防篡改回滚单测套件
protocol: 变更时更新此头部，然后检查 AGENTS.md
