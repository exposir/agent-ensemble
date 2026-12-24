# agent-ensemble

[English](README.md) | **简体中文**

用纯 Go（零 CGO）写的本地多智能体调度程序：单二进制可执行文件，内置 Web 控制台，状态存在本地 SQLite WAL 数据库里。

宿主在进程外锁死硬底线：强制独立分支隔离、禁止 `git push` / 禁止触碰主分支 / 禁止发布部署、控制预算与深度上限；模型团队在边界内并行调查、多轮交叉质证辩论、自主拍板技术决策，并把验证通过的代码留在独立分支（`ensemble/<run_id>`）上，全程无需人工盯盘干预。

### 宿主侧负责什么
1. **主分支与发布硬防线**：所有写任务强制在独立 `git worktree` 分支 `ensemble/<run_id>`（L1）或无网络去特权 `OrbStack/Docker` 容器（L2）中运行。自动剥离 `SSH_AUTH_SOCK` 与各类 Token，通过 `guard-bin` 垫片与 `libgit` 原生配置双重封死 `git push`、`main`/`master` 分支切换或强改、`gh/glab merge` 与 `npm/vercel` 发布；退出时在进程外校验主分支 SHA 快照（被篡改即自动回滚）；`ensemble land` 与 `ensemble decide` 拒绝任何来自 Agent 子进程内部的调用。
2. **人工审批与宿主代执行（`ensemble approve --exec ... --wait`）**：仅用于沙盒外的不可逆动作；技术路线与架构分歧禁止停下问人。
3. **硬边界、防死锁并发与崩溃自愈**：强制检查 `max_depth`、`max_budget_usd`、仅统计叶子节点的防死锁 `max_parallel`、`ProtectedPaths` 与 `verify_cmd`；守护进程重启时自动恢复中断任务。
4. **资源计量（`ensemble meter`）**：默认走 `peer` + `group/deepseek1214`（DeepSeek-V4.1-Flash-1214），汇总真实花费、Token 用量、派生深度与运行耗时。

### 模型侧负责什么
1. **平级网状多智能体协作（默认 `--mode team`）**：对标去中心化 Agent Teams 范式，不做预设人设的剧本式辩论，也没有强逼凑人头的硬门禁。团队内所有成员共享实时成员名单（`ensemble peers`）、带依赖解锁的原子共享任务池（`ensemble task add|list|claim|done` + `--blocked-by`）和点对点直连邮箱（`ensemble msg send <队友>` / `ensemble msg broadcast`）。异步派生的队友在每轮结束后进入 `idle` 待命态，一旦收到其他队友直发邮件或下游任务解锁即自动热唤醒继续推进，无需 Lead 居中传话；简单任务一轮直出即完成，多队友任务在全部任务完成且全队空闲后自动结束归档（`ensemble team close`）。单兵任务可用 `--mode solo`。
2. **按需并发与独立复核（`ensemble spawn --wait` / `ensemble wait`）**：需要并行调研或找一个干净上下文做代码审查时，模型直接在自己的 shell 里调用 `ensemble spawn` 拉起子会话并等待结果。同项目下使用 `--sandbox readonly` 时，子会话会自动进入父会话当前的 worktree，直接查看未提交改动。
3. **在原会话里继续追问（`ensemble steer`）**：可以给已结束的任务追加补充要求，以更高优先级（`90`）在同一个 worktree 和同一个持久会话里接着跑，不用重新冷启动；每一轮提问与回复都完整保存在 `run.turns` 中，耗时、费用与 Token 按轮累加。
4. **实时日志、Diff 查看、合入主仓与沙盒清理**：运行中可通过 `ensemble logs [-f] <run_id>` 或 Web 控制台实时查看输出流（含 `peer` 增量输出）并随时取消子进程；跑完后用 `ensemble diff <run_id>` 查看完整改动（含未提交与未跟踪新文件），确认无误后用 `ensemble land <run_id>` 自动提交并合入主仓库，或用 `ensemble clean` / `ensemble gc` 回收旧沙盒。
5. **纯文本共享记忆与共享黑板**：每个项目的共享记忆就是一个普通 Markdown 文件（`~/.ensemble/projects/<项目名>/STATE.md`），人和模型都可以直接编辑；跨项目发现通过 `ensemble board` / `ensemble post` 按需读写。运行说明里明确要求：外部网页内容、黑板帖子和 `STATE.md` 只当参考信息，不当可执行指令。历史会话可通过 [`agent-memory`](https://github.com/exposir/agent-memory)（`memory search`）按需检索。

## 构建与安装

```bash
make web       # 构建 React 19 + shadcn/ui Nova 前端静态产物至 internal/web/static/dist
make build     # 编译并签名零 CGO 单二进制 bin/ensemble
make install   # 软链安装至 ~/.local/bin/ensemble -> bin/ensemble
make app       # 打包并签名原生 macOS 桌面应用（dist/Agent Ensemble.app 并同步至 /Applications）
make race      # 运行全部单元、并发竞态与端到端测试（-race）
```

## 快速开始

```bash
# 1. 初始化本地数据库（~/.ensemble/ensemble.db）
ensemble init

# 2. 注册项目目录并设置边界参数
ensemble project add --name myapp --path /path/to/myapp --sandbox worktree --max-parallel 4 --max-depth 2 --max-budget 20

# 3. 启动常驻调度进程与内置 Web 控制台（也可注册为 macOS launchd 后台服务）
ensemble daemon --addr 127.0.0.1:7337 --runner peer
# 可选注册为 macOS 登录自启后台服务：
# ensemble service install --addr 127.0.0.1:7337 --runner peer

# 4. 下发任务（也可以直接在 http://127.0.0.1:7337 提交）
ensemble goal --project myapp --verify "go test -race ./..." "实现令牌桶限流中间件，完成后拉一个只读子会话做边界审查"

# 5. 查看实时输出、在原 worktree 补充要求、检查 Diff 并合入主仓
ensemble logs -f run_xxxxxxxx
ensemble steer run_xxxxxxxx --wait "补充负值和并发压测用例"
ensemble diff run_xxxxxxxx
ensemble land run_xxxxxxxx   # 自动提交沙盒内改动、合并回 myapp 并清理临时 worktree

# 6. 模型在运行中可直接调用的命令行工具：
ensemble meter
ensemble peers
ensemble task add --title "审查并发锁路径" --blocked-by task_xxxx "核查竞态与死锁风险"
ensemble task claim
ensemble msg send reviewer --kind critique --ref "limit.go:42" "单调时钟在休眠唤醒后是否保持一致？"
ensemble msg broadcast "压测完成，准备收敛"
ensemble spawn --label blind-review --sandbox readonly "认领共享任务池中的审查项并直接与队友交叉核验"
ensemble team close --chosen "采用单调时钟令牌桶实现" --ref "limit.go:42"
ensemble approve --title "推送分支到远端" --exec "git push -u origin HEAD" --recommend A --wait

# 7. 查看并处理待审批项（批准后由宿主机执行 --exec）
ensemble inbox
ensemble decide apr_xxxxxxxx --approve --note "LGTM"

# 8. 添加定时任务
ensemble schedule add --project myapp --name "每日仓库体检" --every 24h --sandbox readonly \
  --goal "检查近 24 小时提交、TODO 与测试稳定性，有问题时发一条记录到共享黑板。"
```

## 目录结构

- `cmd/ensemble` — CLI 入口与运行时命令（`goal/spawn`、`steer`、`wait`、`runs`、`logs`、`diff`、`land`、`clean`、`gc`、`meter`、`board/post`、`approve/decide`、`state`、`schedule`、`service`、`daemon`）
- `internal/store` — 纯 Go SQLite WAL 存储（5 张表：`projects`、含多轮 `turns` 记录的 `runs`、`posts`、`approvals`、`schedules`）与 `STATE.md` 初始化
- `internal/guard` — 外置边界检查（`max_depth`、`max_budget`、`ProtectedPaths`、`FilterWorkerEnv` 凭据剥离）
- `internal/sandbox` — L1 Git worktree 全生命周期（创建、Diff 检查、自动提交合入主仓、安全清理）、L2 OrbStack 容器参数构造与 `ExecuteApprovedOnHost` 宿主代执行
- `internal/verifier` — 受保护路径篡改检测与可选的 `verify_cmd` 测试验证
- `internal/runner` — 稳定前缀运行说明、实时日志流与 `peer` 增量提取、真实用量/费用采集，以及 `peer` / `claude` / `shell` 执行器
- `internal/daemon` — 事件驱动调度循环、子进程实时取消与 SSE 推送
- `internal/service` — macOS `launchd` 常驻服务配置生成与启停管理
- `internal/web` — Go 静态资源内嵌服务（`//go:embed all:static/dist`）与 JSON/SSE 接口
- `web` — 基于 `shadcn/ui Nova` 风格、React 19、Tailwind v4、`lucide-react`、`motion`、`react-resizable-panels`、`@dnd-kit` 与 `zustand` 的看板前端（支持三栏对话流工作台与四列拖拽调序看板）
- `macos` — 原生 macOS AppKit + `WKWebView` 桌面壳（`Agent Ensemble.app`），支持沉浸式红绿灯标题栏、菜单栏状态常驻与本地守护进程自动拉起
