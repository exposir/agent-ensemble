module: internal/web/
level: L2
parent: ../../AGENTS.md
members:
  archive_test.go: 会话软归档 HTTP 路由、SSE 广播、校验错误码与 overview 过滤集成测试套件
  handlers_actions.go: 工作区常驻总管派发、单条会话与 family 聚合详情、实时日志、会话软归档、失败分片断点补跑、工作树差异合并及任务池/黑板/STATE.md/调度变更路由
  handlers_approvals.go: 审批列表、CAS 幂等裁决（POST /api/approvals/{id}/decide，冲突 409，宿主机代执行并回写团队黑板留痕）与审批模式切换路由
  handlers_attachments.go: 多模态图片与文件附件上传落盘（POST /api/attachments，25MB 限额）及带 CSP/nosniff 与位图白名单内联的防穿越读取（GET /api/attachments/{file}）
  handlers_swarm.go: 蜂群黑板弹性续波（POST /api/runs/{id}/steer）与运行中/收口后弹性扩缩容（POST /api/runs/{id}/scale）路由及逐工蜂 SSE 推送
  perf_bench_test.go: 80 会话 Slim+Gzip 首屏压缩比、SSE 增量帧降载倍数与 15 核 WAL 并发读吞吐基准测试
  security.go: 回环 Host/Origin 校验、CSRF 令牌校验与 JSON Content-Type 写请求安全中间件
  security_test.go: Host/Origin/CSRF/Content-Type 安全矩阵、附件 XSS 响应头、审批并发 409 与黑板留痕截断、family 详情与 SSE 续传 resync 集成测试套件
  server.go: 磁盘优先热覆盖+内嵌兜底静态资源托管、安全中间件包裹、带 X-Ensemble-Boot-ID 与 X-Ensemble-UI-Version 的 Slim+Gzip /api/overview 概览接口、工作区/会话列表与带 Last-Event-ID 续传的 /api/events SSE 流
  server_test.go: HTTP 控制平面路由、Auto 审批联动、团队收口与 SSE 推送单测套件
  swarm_steer_test.go: 默认 Gateway 只读追问与 deliver=blackboard 黑板续波 HTTP 接口单测套件
  ui_override_test.go: 静态 UI 磁盘优先热覆盖、X-Ensemble-UI-Version 变更头与内嵌资产兜底单测套件
protocol: 变更时更新此头部，然后检查 AGENTS.md
