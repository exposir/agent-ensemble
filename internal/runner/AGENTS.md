module: internal/runner/
level: L2
parent: ../../AGENTS.md
members:
  claude_stream.go: Claude CLI stream-json JSONL 解析器与 --resume/--continue 续轮参数构造器
  claude_stream_test.go: stream-json 解析、Session ID 续传与 --continue 保守回落单测套件
  model_tier.go: 异构分层解析（根主控 agy/gemini-4-neon-high、工蜂 claude/group/deepseek1214）与 agy stream-json 实时尾解析器
  model_tier_test.go: 异构分层默认、agy 模型透传与 agy 流式尾解析单测套件
  prompt.go: 运行时提示词与常驻总管三态调度契约构造器（FormatMeter、BuildRuntimeCard、BuildSteerPrompt）
  runner.go: 智能体运行器适配层（PeerRunner/ClaudeRunner/ShellRunner）、429 分类器、角色分层推理器与实时日志读取器
  runner_test.go: 运行器契约注入、429 真值表、流式日志提取与角色分层推理单测套件
protocol: 变更时更新此头部，然后检查 AGENTS.md
