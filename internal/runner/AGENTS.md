module: internal/runner/
level: L2
parent: ../../AGENTS.md
members:
  claude_stream.go: Claude CLI stream-json JSONL 解析器与 --resume/--continue 续轮参数构造器
  claude_stream_test.go: stream-json 解析、Session ID 续传与 --continue 保守回落单测套件
  detached.go: 脱管执行器 DetachedRunner 与 attempts/<runID>/ 磁盘契约（spec/meta/result）、重启脱管信号 ErrDaemonDetaching 及 ExitCodeError
  detached_shim.go: 独立 setsid 极薄宿主机 shim（RunWorkerShim）、进程启动指纹校验与进程组安全回收
  model_tier.go: 默认 Agent/Model 解析（全员统一 agy/gemini-4-neon-high，兼容历史 claude/codex 热话题）与 agy stream-json 实时尾解析器
  model_tier_test.go: 异构分层默认、agy 模型透传与 agy 流式尾解析单测套件
  peer_home.go: peer 数据目录隔离解析器，新话题落盘 <ensembleHome>/peer、旧话题回落 ~/.peer 并继承 config
  peer_home_test.go: 新话题隔离、config 继承、旧话题绑定回落与显式 PEER_HOME 优先级单测套件
  prompt.go: 运行时提示词、Swarm Gateway depth-0 宿主执行与显式 /<skill> 路径透传构造器（FormatMeter、BuildRuntimeCard、BuildSteerPrompt）
  runner.go: 智能体运行器适配层（PeerRunner/ClaudeRunner/ShellRunner）、429 分类器、角色分层推理器与实时日志读取器
  runner_test.go: 运行器契约注入、429 真值表、流式日志提取与角色分层推理单测套件
protocol: 变更时更新此头部，然后检查 AGENTS.md
