module: internal/daemon/
level: L2
parent: ../../AGENTS.md
members:
  daemon.go: 零轮询事件驱动守护进程主循环、并发槽位调度、沙盒验收编排与 SSE 事件代理 Broker
  daemon_test.go: 守护进程调度、崩溃恢复、Auto 审批、唤醒防风暴与团队静默收敛测试套件
  live_tail.go: 活跃流日志偏移游标增量读取器 LiveTailTracker 与本地 Unix 唤醒套接字收发器
  perf_bench_test.go: 亚毫秒套接字唤醒实测与增量流日志解析对全量解析的内存分配基准测试
  rate_limit.go: AIMD 自适应并发流控器、突发派生错峰点火器与 429 指数退避冷却表
  rate_limit_test.go: 突发错峰点火、429 热会话退避续跑、容量自适应恢复与局部失败分片重聚单测套件
  team.go: 常驻 Actor 空闲态转换、未读信箱热唤醒、共享任务解锁派发与全队静默合成器
protocol: 变更时更新此头部，然后检查 AGENTS.md
