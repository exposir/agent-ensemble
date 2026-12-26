# agent-ensemble

[![License: MITNC-1.1](https://img.shields.io/badge/License-MITNC--1.1-red.svg)](https://github.com/the-shop/mitnc/blob/v1.1/LICENSE)

[English](README.md) | **简体中文**

用纯 Go（零 CGO）写的本地常驻多智能体协作运行时：单二进制可执行文件，内置 Nova Web 控制台与原生 macOS 桌面端 `Agent Ensemble.app`，状态存在本地 SQLite WAL 读写双连接池里。

宿主在进程外锁死硬底线：强制独立分支隔离、禁止 `git push` / 禁止触碰主分支 / 禁止发布部署、执行外置门禁校验并控制预算与深度上限；每个工作区的常驻组长（Chief）与平级网状模型团队在边界内并行调研、多轮交叉质证、自主拍板技术决策，并把验证通过的代码留在独立分支（`ensemble/<run_id>`）上，全程无需人工盯盘。

### 宿主侧负责什么
1. **主分支与发布硬防线**：所有写任务强制在独立 `git worktree` 分支 `ensemble/<root_id>`（默认全队共享同一团队工作树，传 `--isolated` 则分配独立子分支 `ensemble/<run_id>`）（L1）或无网络去特权 `OrbStack/Docker` 容器（L2）中运行。自动剥离 `SSH_AUTH_SOCK` 与各类凭据（`FilterWorkerEnv`），通过 `guard-bin` 垫片、`guard-hooks`（`pre-push`）与 `libgit` 原生配置三重封死 `git push`、`main`/`master` 分支切换或强改、`gh/glab merge` 与 `npm/wrangler/vercel/kubectl` 发布；退出时由纯 Go 零子进程 `.git` 读取器核验受保护分支 SHA 快照（仅回滚 Worker 越界移动，不误伤人类并发提交）；`ensemble land`、`ensemble decide`、`ensemble service`、`ensemble clean` 与 `ensemble gc` 拒绝任何来自 Agent 子进程内部的调用（退出码 `126`）。
2. **Auto Mode 自动审批分类器与宿主代执行（`ensemble approve --exec ... --wait`）**：审批仅用于沙盒外的外部或不可逆动作，技术路线与架构分歧禁止停下问人。默认开启 `auto` 模式（`ensemble config approval-mode auto|manual`）：`EvaluateAutoApproval` 对 `protected_path` / `budget_limit` 及 38 类硬红线（`git push`、改主分支、`rm -rf /`、`| sh`、读私钥等）直接自动拒绝留痕，其余常规宿主请求自动放行并在沙盒外代执行。
3. **自适应并发、零配置门禁探测与崩溃自愈**：强制检查 `max_depth`、`max_budget_usd`、`ProtectedPaths` 与 `verify_cmd`（改了代码但未显式传 `--verify` 时，`DetectDefaultVerifyCmd` 按 `scripts/gate.sh → make gate → make test → go test → cargo/npm/pytest` 自动探测并执行验收；`--verify skip` 或纯文档改动免跑）。常驻 `idle` 成员立即释放并发槽位（父等子或队友互等零死锁）；遇到上游 `429` 限流时 AIMD 流控（`aimdLimiter`）自动收缩并发上限、挂起原热会话指数退避续跑并错峰点火；守护进程重启时自动恢复中断任务。
4. **双平面性能架构与资源计量（`ensemble meter`）**：SQLite WAL 拆分为单连接写池（`s.db`，`_txlock=immediate`）与并发无锁只读池（`s.rdb`）；CLI 写操作通过 `~/.ensemble/daemon.sock` 亚毫秒唤醒守护进程，`LiveTailTracker` 按文件字节游标增量解析实时日志，`/api/overview` 提供 `Slim+Gzip` 摘要投影并配合携带实体快照的结构化增量 SSE。`ensemble meter` 默认走 `peer` + `group/deepseek1214`（按角色自动分层 `#medium` / `#high` 推理强度），汇总真实花费、Token 用量、派生深度与运行耗时。

### 模型侧负责什么
1. **工作区常驻组长与平级网状团队（`ensemble chief`、默认 `--mode team`）**：`ensemble chief`（别名 `ask`）将消息路由至该工作区唯一的常驻总管（空闲时常驻 `idle`，执行中收到新消息自动入急件信箱排队，满 24 轮或 450k 输入 Token 自动滚动压缩续接，并支持跨仓组长委派）。组长自裁直答或拉队：聚焦问题一轮直出（零强制辩论门禁、零轮询等待），复杂问题拉起平级 Agent Team，共享实时成员名单（`ensemble peers`）、带依赖与职责亲和的原子任务池（`ensemble task add|list|claim|done|fail` + `--blocked-by` / `--assignee`）和点对点直连邮箱（`ensemble msg send|broadcast|inbox` + `--kind critique|ack` / `--no-wake`）。`idle` 队友在收到直发邮件或下游任务解锁时自动热唤醒，全部任务完成且全队空闲后经 `ensemble team close` 或静默检测自动收敛（单兵任务可用 `--mode solo`）。
2. **同构分片扇出与失败分片定点补跑（`spawn --each`、`team retry-failed`）**：`ensemble spawn --each "a,b,c" "...{{item}}..."` 一条命令扇出 2..128 个并行同构分片（支持 `{{item}}`、`{{index}}`、`{{total}}`）；同项目下使用 `--sandbox readonly` 时自动进入父会话当前 worktree 直接审查未提交改动。若部分分片失败，`ensemble team retry-failed` 仅在原热会话中唤醒失败分片补跑，已完成队友不重跑。
3. **零 Token 信号传感巡航（`ensemble schedule`）**：同时支持 `timer` 定时触发与 `git_change` 提交信号传感。`git_change` 在空闲期用纯 Go 读取仓库 HEAD SHA，无新提交时 0 Token 零唤醒，检测到新提交才唤醒专属巡航组长或工作区 `chief`，并在当日项目累计花费触及 `daily_budget_usd` 时自动熔断跳过。
4. **原会话追问、Diff 合入与滑动共享记忆**：`ensemble steer` 以高优先级（`90`）在原 worktree 与原持久会话上继续追问（每轮提问、输出、耗时、费用与 Token 完整保存在 `run.turns`）；`ensemble logs [-f]`、`ensemble diff`、`ensemble land` 与 `ensemble clean` / `ensemble gc` 覆盖实时流追踪、差异审查、本地合入与沙盒回收。项目长期记忆存于纯文本 `~/.ensemble/projects/<项目名>/STATE.md`（决策满 50 条自动滑动归档至 `STATE.archive.md`），跨项目发现通过 `ensemble board` / `ensemble post` 按需读写；运行提示词明确将外部内容、黑板帖子与 `STATE.md` 标为非受信参考数据。历史会话可通过 [`agent-memory`](https://github.com/exposir/agent-memory)（`memory search`）按需检索。

## 构建、门禁与安装

```bash
make web       # 构建 React 19 + Nova 前端静态产物至 internal/web/static/dist
make build     # 编译并签名零 CGO 单二进制 bin/ensemble
make install   # 软链安装至 ~/.local/bin/ensemble -> bin/ensemble
make app       # 打包并签名原生 macOS 桌面应用（dist/Agent Ensemble.app 并同步至 /Applications）
make web-test  # 运行前端 Vitest 单测套件
make race      # 运行 Go 全 10 包并发竞态回归测试（-race）
make gate      # 全仓统一硬门禁：go vet + internal/shackles + Go -race + TypeScript + Vitest
```

## 快速开始

```bash
# 1. 初始化本地数据库（~/.ensemble/ensemble.db）
ensemble init

# 2. 注册项目目录并设置硬边界（也可用 `ensemble project sync --root <目录>` 批量发现 Git 仓库）
ensemble project add --name myapp --path /path/to/myapp \
  --sandbox worktree --max-parallel 4 --max-depth 2 --max-budget 20

# 3. 启动常驻调度进程与内置 Web 控制台（也可注册为 macOS launchd 后台服务）
ensemble daemon --addr 127.0.0.1:7337 --runner peer
# ensemble service install --addr 127.0.0.1:7337 --runner peer

# 4. 向工作区常驻组长发话（自动自裁直答或拉队），或配置 git_change 零 Token 变更传感巡航
ensemble chief --project myapp "实现令牌桶限流中间件，并组织团队完成并发审查"
ensemble schedule add --project myapp --name commit-audit --trigger git_change \
  --target chief --every 15m --daily-budget 15 --sandbox worktree \
  "审查最新合入提交的竞态风险并补齐缺失单测"

# 5. 查看实时输出、在原 worktree 补充要求、检查 Diff 并合入主仓
ensemble logs -f run_xxxxxxxx
ensemble steer run_xxxxxxxx --wait "补充负值和并发压测用例"
ensemble diff run_xxxxxxxx
ensemble land run_xxxxxxxx   # 自动提交沙盒内改动、合并回 myapp 并清理临时 worktree

# 6. 模型在沙盒 shell 内可直接调用的运行时杠杆：
ensemble meter
ensemble peers
ensemble task add --title "审查并发锁路径" --blocked-by task_xxxx --assignee blind-review "核查竞态与死锁风险"
ensemble task claim
ensemble msg send blind-review --kind critique --ref "limit.go:42" "单调时钟在休眠唤醒后是否保持一致？"
ensemble msg send implementer --kind ack "复核通过，同意结论"
ensemble msg broadcast --no-wake "压测完成，准备收敛"
ensemble spawn --each "store,daemon,web" --label audit --sandbox readonly "核查 internal/{{item}} 的并发与错误处理边界"
ensemble team retry-failed
ensemble team close --chosen "采用单调时钟令牌桶实现" --ref "limit.go:42"
ensemble approve --title "推送分支到远端" --exec "git push -u origin HEAD" --recommend A --wait

# 7. 审批收件箱与 Auto Mode 配置
ensemble inbox
ensemble decide apr_xxxxxxxx --approve --note "LGTM"
ensemble config approval-mode auto   # auto | manual
```

## 目录结构

- `cmd/ensemble` — CLI 入口与运行时命令（`init`、`project`、`chief/ask`、`team/goal/spawn --each`、`peers`、`task`、`msg`、`team retry-failed|close`、`steer`、`wait`、`runs`、`logs`、`diff`、`land`、`clean`、`gc`、`meter`、`board/post`、`approve/inbox/decide`、`config`、`state`、`schedule`、`service`、`daemon`、`status`）
- `internal/store` — 纯 Go SQLite WAL 读写双连接池存储（`s.db` 单写 + `s.rdb` 并发无锁只读；7 张表：`projects`、含多轮 `turns` 的 `runs`、`team_tasks`、`posts`、`approvals`、`schedules`、`settings`）、Chief/Lead/信箱单事务派发与 `STATE.md` 50 条滑动窗口归档
- `internal/guard` — 外置边界守卫（`max_depth`、`max_budget`、`ProtectedPaths`）、Auto Mode 自动审批分类器（`EvaluateAutoApproval`）、`FilterWorkerEnv` 凭据剥离，以及 `guard-bin` / `guard-hooks` / `libgit` 推送与主分支拦截层
- `internal/sandbox` — 纯 Go 零子进程 `.git` 引用读取与受保护分支 SHA 快照回滚、L1 团队共享/独立 `git worktree` 全生命周期（`PrepareWithBase`、`InspectDiff`、`LandWorktree`、`CleanWorktree`）、L2 OrbStack 容器参数构造与 `ExecuteApprovedOnHost` 宿主代执行
- `internal/verifier` — 受保护分支与受保护路径外置核验、`DetectDefaultVerifyCmd` 零配置测试门禁自动探测及 `verify_cmd` 执行器
- `internal/runner` — 稳定前缀运行提示词、角色分层推理强度（`#medium` / `#high`）、常驻组长满 24 轮 / 450k Token 滚动压缩、`LiveTailTracker` 字节游标增量尾部解析、真实用量/费用采集，以及 `peer` / `claude` / `shell` 执行后端
- `internal/daemon` — `daemon.sock` 亚毫秒事件唤醒、正交常驻 `idle` 槽位、AIMD `429` 自适应并发退避与热会话续跑、`git_change` 巡航传感器、子进程组实时取消与结构化增量 SSE 广播器
- `internal/service` — macOS `launchd` 用户级常驻服务配置生成与启停脚本
- `internal/web` — 静态资源内嵌托管（`//go:embed all:static/dist`）、`Slim+Gzip` `/api/overview` 概览接口、无损 Gzip 单会话详情与 JSON/SSE 控制平面接口
- `internal/shackles` — 平静镣铐架构与 GEB L1/L2/L3 三层同构自举门禁（单业务文件 ≤800 行、SQLite 读写双池 AST 隔离、纯 Go `.git` 零子进程快路径、前端单网关校验）
- `web` — 基于 React 19、TypeScript、Tailwind v4、Zustand 5、Motion 12 与 `@dnd-kit` 的 Nova 控制台（三栏对话流工作台与底部常驻组长提问栏、四列拖拽调序看板、五层空间 DAG 与多轮时间因果泳道双模态无限拓扑画布，以及零 Token 信号巡航面板）
- `macos` — 原生 macOS AppKit + `WKWebView` 桌面壳（`Agent Ensemble.app`），含沉浸式透明标题栏、菜单栏状态常驻与本地守护进程自动拉起
- `scripts` — 单二进制编译签名脚本（`build.sh`）与全仓统一门禁脚本（`gate.sh`）
