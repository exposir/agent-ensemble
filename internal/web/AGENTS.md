module: internal/web/
level: L2
parent: ../../AGENTS.md
members:
  archive_test.go: 会话软归档 HTTP 路由、SSE 广播、校验错误码与 overview 过滤集成测试套件
  handlers_actions.go: 工作区常驻总管派发、单条会话 Gzip 详情、实时日志、会话软归档、失败分片断点补跑、工作树差异合并及任务池/黑板/审批/STATE.md/调度变更路由
  handlers_attachments.go: 多模态图片与文件附件上传落盘（POST /api/attachments，25MB 限额）及防路径穿越读取（GET /api/attachments/{file}）
  perf_bench_test.go: 80 会话 Slim+Gzip 首屏压缩比、SSE 增量帧降载倍数与 15 核 WAL 并发读吞吐基准测试
  server.go: 内嵌 Nova 静态资源托管、Slim+Gzip /api/overview 概览接口、工作区/会话列表与 /api/events SSE 增量流
  server_test.go: HTTP 控制平面路由、Auto 审批联动、团队收口与 SSE 推送单测套件
protocol: 变更时更新此头部，然后检查 AGENTS.md
