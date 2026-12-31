module: internal/store/
level: L2
parent: ../../AGENTS.md
members:
  archive.go: 对话无损软归档存储层，单事务归档或恢复整族根会话并支持已归档根会话与家族详情聚合查询
  archive_test.go: 软归档整族往返、活跃成员拒绝与 steer 自动解档单测套件
  board_approvals.go: 共享黑板消息、审批 CAS 网关（ClaimApproval/FinalizeApproval/HasApprovedHostExecForRun/PostApprovalBoardTrace）、定时调度存储及单 SQL 标量聚合（GetMeter / Stats）
  model_tier_test.go: 根主控与工蜂异构默认、工蜂不继承 agy/gemini 与 chief 落库回归单测套件
  runs.go: 会话与多轮状态机 CRUD、根主控/工蜂异构分层默认落库、概览摘要裁剪 CompactRunForOverview、Session ID 落库、Terminal GC 查询与并发抢占 ClaimNextRun
  security_archive_test.go: 归档时间戳与每日预算隔离、GC 归档候选、重试整族解档、审批并发 CAS 与家族详情单测套件
  session_dispatch.go: 会话组长、无组长蜂群网关（CreateSwarm/LaunchSwarmWorkers/PostSwarmBlackboard）、Chief 与巡航规则单事务原子派发层
  store.go: SQLite WAL 单写连接池与并发无锁只读连接池初始化、Schema 迁移、Project 存储及 STATE.md 滑动窗口归档
  store_test.go: 存储层并发抢占、任务依赖解锁、信箱原子唤醒、静默收敛与 UTF-8 裁剪单测套件
  swarm_gateway.go: Swarm Gateway 人源邮件唤醒器、按需波次定向唤醒与自动扩容、workerInheritedAgentModel 继承规则（全员默认 agy/gemini-4-neon-high）与蜂群种子任务解析
  swarm_gateway_test.go: Swarm 自动与显式建群、一次性 launch 防重入、只读追问与黑板续波弹性扩缩容回归单测套件
  swarm_scale.go: 蜂群热池弹性扩缩容存储层（MaxSwarmWorkers、ScaleSwarmWorkers、工蜂编号递增、默认标签同步与旧广播防误醒屏蔽）
  team.go: 共享任务池（team_tasks）依赖 DAG 增删查、失效依赖传播与无饥饿原子认领
  team_mail.go: 递归团队成员树查询、未读信箱投递、双上限邮件判定、空闲队友热唤醒、失败分片补跑与静默收口
  types.go: 全仓共享领域数据结构、默认模型常量与状态机枚举定义
protocol: 变更时更新此头部，然后检查 AGENTS.md
