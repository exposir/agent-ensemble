# agent-ensemble

[English](README.md) | **简体中文**

纯 Go 零 CGO 单二进制构建的本地个人 **Agent Ensemble** 多智能体运行底座（内置 Web 控制台 + SQLite WAL 状态库）。

> **外硬、内空、给杠杆、给仪表。**

不把人类公司的官僚角色流水线（`Coordinator → Researcher → Engineer → Reviewer`）强加给前沿大模型，也不把模型退化成听命于调度器的无状态 JSON 填表机；`agent-ensemble` 清晰切分**宿主边界**与**模型能动性**：

### 宿主负责什么（不可逾越的硬外墙）
1. **能力隔离与凭据剥离**：每次运行都在 L1 `git worktree` 或 L2 `OrbStack/Docker`（`--network=none --cap-drop=ALL`）沙盒中执行；工作区环境自动剥离 `GITHUB_TOKEN`、`GH_TOKEN`、`AWS_*` 等外写凭据，绝不污染主工作目录。
2. **宿主侧审批代执行网关（`ensemble approve --exec ... --wait`）**：涉及不可逆或外部写操作（`git push`、发布、生产变更等）时，运行挂起并落入唯一的人类审批收件箱；你批准后，**由宿主机在沙盒外代执行 `--exec`** 并将输出直接回传给等待中的智能体。
3. **外置熔断与确定性门禁**：硬控 `max_depth`（防无限递归派生）、`max_budget_usd`（项目总预算天花板）、`max_parallel`（并发槽位）、`ProtectedPaths`（`git status` 外置防篡改检查）以及可选的确定性 `verify_cmd`。
4. **客观仪表盘（`ensemble meter`）**：实时采集并回报真实费用与 Token 消耗（接入 `peer` / `claude` 真实用量）、当前深度、活跃并发数、耗时与待审批数——只给事实，不替模型做决定。

### 模型负责什么（充分释放自主能力）
1. **默认单强主 Agent 端到端闭环**：仅提供约 200 字的**缓存友好型运行说明卡**（静态说明置顶保持逐字节不变以最大化 Prompt Cache 命中，动态 `[meter]` 与目标置底），零预设工作流、零强制角色、零 JSON 格式税。
2. **按需并发与独立盲审（`ensemble spawn --wait` / `ensemble wait`）**：模型在自己的 shell 中按需实时拉起并行探索或独立盲审子会话（同项目下 `--sandbox readonly` 默认继承父会话的 live worktree，直接审查未提交改动）。
3. **热会话原位纠偏（`ensemble steer`）**：随时对已有运行追加补充指令，以最高优先级（`90`）在同一个 worktree 与同一个 `peer` 持久会话中续跑，完整保住热缓存。
4. **原生文件系统热记忆（`STATE.md`）与按需拉取黑板（`ensemble board/post`）**：项目热记忆就是磁盘上的普通 Markdown 文件（`~/.ensemble/projects/<项目名>/STATE.md`），人和模型都可直接用原生工具读写；外部抓取文本、黑板帖子与 `STATE.md` 均明示为不可信参考数据而非可执行指令。历史冷记忆可按需通过 [`agent-memory`](https://github.com/exposir/agent-memory)（`memory search`）检索。

## 构建与安装

```bash
make build
make install   # 软链安装至 ~/.local/bin/ensemble -> bin/ensemble
make race      # 运行全部单元、并发竞态与端到端测试（-race）
```

## 快速开始

```bash
# 1. 初始化全局数据库（~/.ensemble/ensemble.db）
ensemble init

# 2. 注册需要协作的工作区并配置硬边界
ensemble project add --name myapp --path /path/to/myapp --sandbox worktree --max-parallel 4 --max-depth 2 --max-budget 20

# 3. 启动常驻宿主与内置 Web 控制台（队列空时零 LLM 调用）
ensemble daemon --addr 127.0.0.1:7337 --runner peer

# 4. 派发高层目标（也可直接在 http://127.0.0.1:7337 操作）
ensemble goal --project myapp --verify "go test -race ./..." "实现令牌桶限流中间件，并自行拉起盲审子会话复核边界条件"

# 5. 对已有运行在原 worktree 和热会话中原位纠偏
ensemble steer run_xxxxxxxx --wait "补充负值和并发压测用例"

# 6. 智能体在运行中可通过 shell 直接调用的实时杠杆：
ensemble meter
ensemble spawn --label blind-review --sandbox readonly --wait "独立审查 internal/limit 是否存在并发竞态"
ensemble post --tag finding --ref "limit.go:42" "已验证单调时钟行为"
ensemble board --grep "monotonic" --tail 10
ensemble approve --title "推送已验证分支至远端" --exec "git push -u origin HEAD" --recommend A --wait

# 7. 人类一键审批（批准后由宿主机代执行 --exec）
ensemble inbox
ensemble decide apr_xxxxxxxx --approve --note "LGTM"

# 8. 配置后台周期自治巡检
ensemble schedule add --project myapp --name "每日仓库体检" --every 24h --sandbox readonly \
  --goal "扫描近 24 小时提交、TODO 与测试稳定性；发现值得关注的问题时向黑板发布 finding。"
```

## 目录结构

- `cmd/ensemble` — CLI 入口与实时运行时杠杆（`goal/spawn`、`steer`、`wait`、`meter`、`board/post`、`approve/decide`、`state`、`schedule`、`daemon`）
- `internal/store` — 纯 Go SQLite WAL 持久化（5 张核心表：`projects`、`runs`、`posts`、`approvals`、`schedules`）与原生 `STATE.md`
- `internal/guard` — 外置硬边界（`max_depth`、`max_budget`、`ProtectedPaths`、`FilterWorkerEnv` 凭据剥离）
- `internal/sandbox` — L1 Git worktree 隔离、L2 OrbStack 无网无权容器参数与 `ExecuteApprovedOnHost` 宿主代执行
- `internal/verifier` — 外置受保护路径篡改检测与可选确定性 `verify_cmd` 门禁
- `internal/runner` — 缓存稳定运行卡、客观 Meter 格式化、真实用量/费用统计，以及可插拔 `peer` / `claude` / `shell` 执行器
- `internal/daemon` — 轻量事件驱动宿主循环与 SSE 广播器
- `internal/web` — 内嵌零依赖 Web 控制台与 JSON/SSE 接口
