module: internal/guard/
level: L2
parent: ../../AGENTS.md
members:
  agy_hook.go: Antigravity CLI PreToolUse/SessionStart hook protojson 协议转换与严格裁决输出
  agy_hook_test.go: agy hook 协议转换、三态边界同源裁决与严格 protojson 单测套件
  automode.go: Auto 审批安全分类器，自动放行无宿主命令的常规动作并拦截推送、发布与高危系统指令
  automode_test.go: Auto 审批分类规则正反例单测套件
  delegate.go: 物理级 Delegate Mode 与 Swarm Gateway 系统提示词、PreToolUse 判定器、Claude hook 设置落盘与 guard-bin/claude 透传包装脚本
  delegate_bash.go: Delegate Mode 纯 Go shell 词法与命令白名单校验器，拒绝 approve --exec/--dir 并支持命令替换、heredoc、链式与安全 stdout 提取管道
  delegate_test.go: Delegate Mode 命令白名单、附件读取边界、hook 配置与 claude 包装脚本单测套件
  guard.go: 四层硬外墙策略引擎（递归深度上限、项目预算上限、受保护路径与主分支引用快照回滚）
  guard_test.go: 硬外墙深度、预算、受保护路径与分支防篡改回滚单测套件
  swarm_bash.go: Swarm Gateway 两阶段 Bash 白名单校验器，支持 launch 一次性 swarm-launch 与只读 ensemble 查询管道
protocol: 变更时更新此头部，然后检查 AGENTS.md
