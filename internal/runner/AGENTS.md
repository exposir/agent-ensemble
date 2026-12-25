module: internal/runner/
level: L2
parent: ../../AGENTS.md
members:
  prompt.go: 运行时提示词与常驻总管三态调度契约构造器（FormatMeter、BuildRuntimeCard、BuildSteerPrompt）
  runner.go: 智能体运行器适配层（PeerRunner/ClaudeRunner/ShellRunner）、429 分类器、角色分层推理器与实时日志读取器
  runner_test.go: 运行器契约注入、429 真值表、流式日志提取与角色分层推理单测套件
protocol: 变更时更新此头部，然后检查 AGENTS.md
