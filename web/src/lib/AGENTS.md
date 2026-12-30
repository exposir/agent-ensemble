module: web/src/lib/
level: L2
parent: ../AGENTS.md
members:
  api.ts: 前端唯一 HTTP 通信网关，封装 Slim 概览请求头、写请求 CSRF 头、归档家族查询、JSON 解析与带状态码 ApiError
  api.test.ts: HTTP 网关契约回归单测，锁定全写请求 CSRF 头、Slim 概览头、归档家族接口与审批 409 错误语义
  attachments.ts: 附件提示词 Markdown 块编解码与文件大小格式化纯函数库
  attachments.test.ts: 附件大小刻度、提示词拼装与多附件解析往返单测套件
  composer-options.ts: ComposerBar 静态选型常量（协作模式、工蜂数量、Agent 引擎、推理模型、沙盒隔离）与蜂群投递文案真源
  run-display.ts: 蜂群占位标签识别、工蜂任务模板前后缀清洗与会话展示标题统一格式化纯函数库
  topology-dag.ts: 空间编排 DAG 簇布局算法（计算角色深度列、沙盒域框、质询唤醒弧、任务依赖列与静默收敛门）
  topology-layout.test.ts: 双模态拓扑布局引擎、依赖分秩、质询弧与泳道因果边单元测试套件
  topology-layout.ts: 拓扑引擎门面与时序泳道布局器，导出图构建、视口拟合、贝塞尔路径几何与「隐藏已完成」接入
  topology-types.ts: 拓扑引擎数据结构、尺寸常量、轮次标签构造器与团队家族树聚合函数
  topology-visibility.ts: 空间拓扑与时序泳道共用的「隐藏已完成」纯函数可见性裁剪与隐藏计数聚合
  turn-orchestration.test.ts: 单轮编排归因纯函数单测套件（覆盖直答、宿主直办、首波派发、热唤醒、静默收口、组长编排与子工蜂视角）
  turn-orchestration.ts: 按时间窗口确定性归因单轮编排事实（成员参与、DAG 依赖、质询与宿主执行）纯计算库
  turn-prompts.ts: 多轮 Prompt 系统唤醒判定、字节摘要与忙时入箱人类消息拆壳纯函数库
  utils.ts: 样式合并、状态色标映射、耗时/Token 格式化、按运行深度回落的分层 Agent/模型展示标签、递归团队成员收集与归档家族范围合并纯函数库
protocol: 变更时更新此头部，然后检查 AGENTS.md
