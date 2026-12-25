module: internal/web/
level: L2
parent: ../../AGENTS.md
members:
  handlers_actions.go: 工作区常驻总管派发、单条会话 Gzip 详情、实时日志、失败分片断点补跑、工作树差异合并及任务池/黑板/审批/STATE.md/调度变更路由
  perf_bench_test.go: 80 会话 Slim+Gzip 首屏压缩比、SSE 增量帧降载倍数与 15 核 WAL 并发读吞吐基准测试
  server.go: 内嵌 Nova 静态资源托管、Slim+Gzip /api/overview 概览接口、工作区/会话列表与 /api/events SSE 增量流
  server_test.go: HTTP 控制平面路由、Auto 审批联动、团队收口与 SSE 推送单测套件
protocol: 变更时更新此头部，然后检查 AGENTS.md
