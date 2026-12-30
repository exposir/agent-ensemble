module: cmd/ensemble/
level: L2
parent: ../../AGENTS.md
members:
  agy_hook_cli_test.go: agy hook CLI 参数分发、SessionStart 注入、PreToolUse 三态边界与严格 protojson 回归单测套件
  cli_collab.go: 黑板通信（含 --run/--limit 只读流）、分级审批网关（depth-0 根组长/入口可提交 --exec/--dir，决定后黑板留痕）、STATE.md、定时与信号巡航调度及守护进程启动子命令实现
  cli_daemon.go: 后置 flag 重排器 parseFlagsAnywhere 与经本地 daemon HTTP API 执行 archive/steer 的优先通路客户端
  cli_remote.go: 远程运维聚合视图（ps 含 --archived、show）、会话软归档命令（archive/unarchive）、预算上限调整、附件归档与工作目录项目匹配实现
  cli_remote_test.go: 远程运维子命令（ps、show、--attach、set-budget、目录匹配与团队等待）单测套件
  cli_runs.go: 会话追问、终态感知等待、日志追踪、归档候选 GC 与 launchd 服务子命令实现
  delegate_hook.go: Delegate Mode 与 Swarm Gateway 的 Claude/agy PreToolUse 及 agy SessionStart hook 极速入口，按 --format/--event 输出裁决或提示注入
  e2e_test.go: CLI 端到端全链路集成与多智能体协作回归测试套件
  main.go: CLI 二进制主入口、全局参数分发器及工作区注册与任务派生子命令（含 --each 同构扇出）
  operator_guard.go: 人类操作者身份校验层，结合环境变量、托管 worktree、daemon.pid、祖先进程链与 SQLite Run 根身份识别代理沙盒与 --exec/--dir 提交资格
  sandbox_guard.go: 沙盒内工蜂 CLI 越权硬拦截器（跨团队作用域、team close/retry-failed、runs cancel 严格后代与 steer 反伪造 human）
  sandbox_guard_cli_test.go: 沙盒 CLI 越权硬拦截矩阵、合法自治路径与 daemon HTTP close/cancel 优先通路回归单测套件
  security_cli_test.go: 人类操作者边界、祖先链拦截、后置 flag、团队等待、归档 GC 与 daemon HTTP 优先通路单测套件
  spawn_shards.go: 同构分片模板 {{item}} 展开器、标签规范化与重复提示词阻断校验器
  swarm_gateway_cli_test.go: Swarm 自动模式、swarm-launch 权限校验、board 只读流与 hook 分阶段裁决单测套件
  team_cli.go: 平级团队与无组长蜂群运行时杠杆子命令（swarm 自动模式、swarm-launch 一次性派发、peers、task 依赖池自认领、msg 点对点信箱、team retry-failed 与 close）
  team_notify.go: 轮内未读信箱随路提示与共享任务板活跃任务去重提示旁路输出器
  turn_orchestration.go: 按轮次与波次时间窗口归因工蜂/队友参与、DAG 依赖、交叉质询与宿主执行的纯函数摘要与格式化器
  turn_orchestration_test.go: 轮次编排事实推导全场景（直答、宿主执行、首波派发、定向唤醒、静默收口、组长编排、子成员视角）与 show 输出回归单测套件
protocol: 变更时更新此头部，然后检查 AGENTS.md
