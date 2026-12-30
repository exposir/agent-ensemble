module: internal/daemon/
level: L2
parent: ../../AGENTS.md
members:
  approvals.go: Auto 审批裁决与待人工审批的 pending 卡片 approval.created 去重推送及已决条目清理
  broker.go: 256 帧订阅缓冲 + 512 帧环形回放的 SSE Broker，提供单调事件 ID、Last-Event-ID 补发与溢出 resync 帧
  broker_pid_test.go: Broker 环形回放、溢出 resync、Session ID 持久化与 daemon.pid 原子写入单测套件
  daemon.go: 零轮询事件驱动守护进程主循环、并发槽位调度、沙盒验收编排与活跃运行排除
  daemon_test.go: 守护进程调度、崩溃恢复、Auto 审批与 approval.created 去重、唤醒防风暴与团队静默收敛测试套件
  detached.go: 脱管 worker 重启 Re-attach 续接（reattachDetachedRuns/reattachRun）、AttemptLease 转换与共享收尾状态机 finalizeRunResult
  detached_test.go: 脱管 worker 跨重启存活 Re-attach、离线完结收割、显式 Cancel 进程组击杀与孤儿自愈真实进程集成测试套件
  live_tail.go: 活跃流日志偏移游标增量读取器 LiveTailTracker 与本地 Unix 唤醒套接字收发器
  live_tail_test.go: LiveTailTracker 隔离 peer 目录优先命中、旧 ~/.peer 回落与显式 PEER_HOME 单测套件
  peercore_integration_test.go: peercore 共享 AIMD 限流防抖与组长紧急唤醒策略同构回归单测
  perf_bench_test.go: 亚毫秒套接字唤醒实测与增量流日志解析对全量解析的内存分配基准测试
  pidfile.go: 守护进程 daemon.pid 原子落盘与按 PID 认领的退出清理器
  rate_limit.go: 委托 pkg/peercore/ratelimit 的 AIMD 自适应并发流控器、突发派生错峰点火器与 429 指数退避冷却适配层
  rate_limit_test.go: 突发错峰点火、429 热会话退避续跑、容量自适应恢复与局部失败分片重聚单测套件
  settle_guard.go: 终态工蜂/队友判定、Team Lead 首轮编排硬门禁（delegate-guard）与团队/蜂群追问收口防重入守卫
  settle_guard_test.go: 终态工蜂追问直接收口、Pass 3 兜底、团队手工 close 追问、0 工蜂直答兼容与外部终态取消回归单测套件
  swarm_gateway.go: Swarm Gateway 轮次收口、0 工蜂越权直答物理强启 3 工蜂兜底、中段失败隔离、宿主汇总兜底与静默合成提示词构造器
  swarm_gateway_test.go: Swarm Gateway 自动与显式编排、越权直答物理强启、宿主外发豁免、只读追问、失败隔离与轮次上限回归单测套件
  team.go: 常驻 Actor 空闲态转换、未读信箱热唤醒、共享任务解锁派发与全队静默合成器
protocol: 变更时更新此头部，然后检查 AGENTS.md
