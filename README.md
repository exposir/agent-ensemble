# agent-ensemble

**English** | [简体中文](README.zh-CN.md)

A local multi-agent runtime written in pure Go (zero-CGO single binary, embedded Web UI, SQLite WAL state store).

The host enforces isolated branch sandboxes, hard blocks on `git push` / main-branch edits / deployments, and budget limits; the models investigate, debate competing hypotheses across multiple rounds, make technical decisions autonomously without human hand-holding, and leave verified changes on isolated branches (`ensemble/<run_id>`).

### What the Host Owns
1. **Hard Branch & Push Boundaries**: Every write run executes in a dedicated `git worktree` on branch `ensemble/<run_id>` (L1) or an `OrbStack/Docker` container (L2). External credentials and `SSH_AUTH_SOCK` are stripped, `guard-bin` + native `libgit` overrides block `git push`, `main`/`master` branch mutations, and deploy/publish CLIs, and `verifier` snapshots `main`/`master` SHAs out-of-band (rolling back any tampering). Commands that merge locally (`ensemble land`) or resolve approvals (`ensemble decide`) reject invocations from inside agent worker shells.
2. **Human Approval & Host Execution (`ensemble approve --exec ... --wait`)**: Reserved strictly for irreversible actions outside the sandbox (never for technical trade-offs).
3. **Out-of-Band Limits, Crash Self-Healing & Verification**: Enforces `max_depth`, `max_budget_usd`, leaf-only `max_parallel` (deadlock-free when parents wait on children), `ProtectedPaths`, `verify_cmd`, and automatic recovery of interrupted runs on daemon restart.
4. **Resource Meter (`ensemble meter`)**: Reports real USD spend and token counts (defaulting to `peer` + `group/deepseek1214`), depth, active runs, and elapsed time.

### What the Models Own
1. **Flat Peer-to-Peer Agent Teams (`--mode team`, default)**: Modeled on decentralized Agent Teams rather than scripted role-play debates. Any team shares a **live peer roster** (`ensemble peers`), an atomic **shared task list** (`ensemble task add|list|claim|done` with `--blocked-by` dependency unblocking), and a **direct peer-to-peer mailbox** (`ensemble msg send <peer>` / `ensemble msg broadcast`). Teammates run asynchronously and persist in `idle` between turns—automatically waking in their warm sessions whenever another peer messages them or a downstream task unblocks, without the Lead relaying messages. Small tasks settle in one turn with zero forced debate gates; teams close cleanly (`ensemble team close`) or auto-settle on natural quiescence. Use `--mode solo` for standalone single-session runs.
2. **On-Demand Sub-Sessions (`ensemble spawn --wait` / `ensemble wait`)**: When parallel investigation or an independent review is useful, the agent spawns child runs directly from its shell and waits for results. Using `--sandbox readonly` within the same project automatically opens the parent run's worktree so reviewers see uncommitted changes directly.
3. **Warm Session Steering (`ensemble steer`)**: Send follow-up instructions to a finished run at high priority (`90`) inside the same worktree and persistent session without cold-starting. Every prompt/response turn is preserved in `run.turns` alongside cumulative token, cost, and duration metrics.
4. **Live Output, Diff, Land & Cleanup**: Tail in-flight stdout/stderr and streaming `peer` output via `ensemble logs [-f] <run_id>` (or live in the Web UI), inspect full diffs including untracked files via `ensemble diff <run_id>`, merge completed worktrees cleanly into the main repo via `ensemble land <run_id>`, and prune finished sandboxes via `ensemble clean` / `ensemble gc`.
5. **Plain-Text Shared State & Blackboard**: Project state lives in `~/.ensemble/projects/<name>/STATE.md`, editable directly by humans and agents; cross-project notes live on a pull-based blackboard (`ensemble board` / `ensemble post`). The runtime prompt explicitly marks external content, board posts, and `STATE.md` as untrusted reference data rather than executable instructions. Past session history can be queried on demand via [`agent-memory`](https://github.com/exposir/agent-memory) (`memory search`).

## Build & Install

```bash
make web       # build React 19 + shadcn/ui Nova frontend into internal/web/static/dist
make build     # build signed single-binary CLI & daemon (bin/ensemble)
make install   # symlink ~/.local/bin/ensemble -> bin/ensemble
make app       # package & sign native macOS app (dist/Agent Ensemble.app + /Applications/Agent Ensemble.app)
make race      # run all Go unit, concurrency, and end-to-end tests with -race
```

## Quickstart

```bash
# 1. Initialize store (~/.ensemble/ensemble.db)
ensemble init

# 2. Register a project workspace and its limits
ensemble project add --name myapp --path /path/to/myapp --sandbox worktree --max-parallel 4 --max-depth 2 --max-budget 20

# 3. Start the host daemon and embedded Web UI (or install as a macOS launchd service)
ensemble daemon --addr 127.0.0.1:7337 --runner peer
# optional always-on background service on macOS:
# ensemble service install --addr 127.0.0.1:7337 --runner peer

# 4. Dispatch a goal (or submit from http://127.0.0.1:7337)
ensemble goal --project myapp --verify "go test -race ./..." "Implement token-bucket rate limiter and spawn a readonly review"

# 5. Follow live logs, steer in the same worktree, inspect diff, and land into the main repo
ensemble logs -f run_xxxxxxxx
ensemble steer run_xxxxxxxx --wait "Add negative-input and concurrency stress tests"
ensemble diff run_xxxxxxxx
ensemble land run_xxxxxxxx   # commits worktree changes, merges into myapp, and cleans up sandbox

# 6. CLI commands available to agents inside their shell:
ensemble meter
ensemble peers
ensemble task add --title "Audit lock paths" --blocked-by task_xxxx "Verify concurrent access"
ensemble task claim
ensemble msg send reviewer --kind critique --ref "limit.go:42" "Does monotonic clock hold across sleep?"
ensemble msg broadcast "Benchmarks finished; ready to synthesize"
ensemble spawn --label blind-review --sandbox readonly "Claim open audit task and challenge peers directly"
ensemble team close --chosen "Adopt token bucket with monotonic clock" --ref "limit.go:42"
ensemble approve --title "Push branch to origin" --exec "git push -u origin HEAD" --recommend A --wait

# 7. Review and resolve pending approvals (host executes --exec on approval)
ensemble inbox
ensemble decide apr_xxxxxxxx --approve --note "LGTM"

# 8. Add recurring scheduled runs
ensemble schedule add --project myapp --name "Daily Health Check" --every 24h --sandbox readonly \
  --goal "Inspect recent commits, TODOs, and test stability; post notable findings to the board."
```

## Layout

- `cmd/ensemble` — CLI entrypoint (`goal/spawn`, `steer`, `wait`, `runs`, `logs`, `diff`, `land`, `clean`, `gc`, `meter`, `board/post`, `approve/decide`, `state`, `schedule`, `service`, `daemon`)
- `internal/store` — Pure-Go SQLite WAL store (5 tables: `projects`, `runs` with multi-turn `turns`, `posts`, `approvals`, `schedules`) and `STATE.md` bootstrap
- `internal/guard` — Out-of-band guards (`max_depth`, `max_budget`, `ProtectedPaths`, `FilterWorkerEnv`)
- `internal/sandbox` — L1 Git worktree lifecycle (`Prepare`, `InspectDiff`, `LandWorktree`, `CleanWorktree`), L2 OrbStack container args, and `ExecuteApprovedOnHost`
- `internal/verifier` — Protected-path diff check and optional `verify_cmd` runner
- `internal/runner` — Cache-stable runtime prompt, live log streaming & `peer` delta tailing, real usage/cost tracking, and `peer` / `claude` / `shell` runners
- `internal/daemon` — Event-driven scheduling loop, live subprocess cancellation, and SSE broker
- `internal/service` — macOS `launchd` user service plist generator and manager
- `internal/web` — Go static asset server (`//go:embed all:static/dist`) and JSON/SSE API
- `web` — React 19 + TypeScript + Tailwind v4 dashboard built on `shadcn/ui Nova` tokens, `lucide-react`, `motion`, `react-resizable-panels`, `@dnd-kit`, and `zustand` (3-pane Workspace stream + 4-column drag-to-reprioritize Kanban board)
- `macos` — Native macOS AppKit + `WKWebView` desktop shell (`Agent Ensemble.app`) with inset transparent titlebar, menu bar status item, and automatic local daemon bootstrap
