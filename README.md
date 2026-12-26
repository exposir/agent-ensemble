# agent-ensemble

[![License: MITNC-1.1](https://img.shields.io/badge/License-MITNC--1.1-red.svg)](https://github.com/the-shop/mitnc/blob/v1.1/LICENSE)

**English** | [简体中文](README.zh-CN.md)

A local multi-agent runtime written in pure Go (zero-CGO single binary, embedded Nova Web Console, native macOS `Agent Ensemble.app`, SQLite WAL dual-pool state store).

The host enforces isolated branch sandboxes, hard blocks on `git push` / protected-branch mutations / deployments, out-of-band verification, and budget limits; a standing workspace Chief and flat peer-to-peer Agent Teams investigate, cross-examine hypotheses across multiple rounds, make technical decisions autonomously without human hand-holding, and leave verified changes on isolated branches (`ensemble/<run_id>`).

### What the Host Owns
1. **Hard Branch & Push Boundaries**: Every write run executes in an isolated `git worktree` on branch `ensemble/<root_id>` (shared across the team by default, or a dedicated sub-branch `ensemble/<run_id>` via `--isolated`) (L1) or a network-disabled unprivileged `OrbStack/Docker` container (L2). External credentials and `SSH_AUTH_SOCK` are stripped (`FilterWorkerEnv`), `guard-bin` shims + `guard-hooks` (`pre-push`) + native `libgit` config overrides block `git push`, `main`/`master` branch mutations, PR merges, and deploy/publish CLIs, and `verifier` snapshots protected-branch SHAs out-of-band via a zero-subprocess pure-Go `.git` ref reader (rolling back worker tampering without clobbering concurrent human commits). Host-only commands (`ensemble land`, `ensemble decide`, `ensemble service`, `ensemble clean`, `ensemble gc`) reject invocations from inside worker shells (`exit 126`).
2. **Auto Mode Approval Classifier & Host Execution (`ensemble approve --exec ... --wait`)**: Reserved strictly for irreversible or external actions outside the sandbox (never for technical trade-offs). Defaults to `auto` (`ensemble config approval-mode auto|manual`): `EvaluateAutoApproval` deterministically rejects `protected_path` / `budget_limit` violations and 38 hard redlines (`git push`, `main` mutations, `rm -rf /`, `| sh`, secret reads) while auto-approving and executing safe host requests out-of-band.
3. **Adaptive Concurrency, Zero-Config Verification & Crash Self-Healing**: Enforces `max_depth`, `max_budget_usd`, `ProtectedPaths`, and `verify_cmd` (when `--verify` is omitted on a code-modifying run, `DetectDefaultVerifyCmd` auto-detects `scripts/gate.sh → make gate → make test → go test → cargo/npm/pytest`; `--verify skip` or docs-only edits bypass). Persistent `idle` actors release concurrency slots immediately (deadlock-free when parents or peers wait); AIMD congestion control (`aimdLimiter`) shrinks concurrency on upstream `429` rate limits, requeues warm sessions with exponential backoff, and paces burst launches; interrupted runs recover automatically on daemon restart.
4. **Dual-Plane Performance & Live Meter (`ensemble meter`)**: SQLite WAL isolates writes onto a single immediate-lock connection (`s.db`) and serves concurrent reads from a lock-free read-only pool (`s.rdb`). CLI writes wake the daemon in sub-milliseconds over `~/.ensemble/daemon.sock`, `LiveTailTracker` parses streaming logs incrementally via byte cursors, and `/api/overview` serves `Slim+Gzip` projections paired with structured delta SSE frames. `ensemble meter` reports real USD spend, token usage (defaulting to `peer` + `group/deepseek1214` with role-aware `#medium` / `#high` effort tiering), depth, active runs, and elapsed time.

### What the Models Own
1. **Standing Workspace Chief & Flat Peer-to-Peer Agent Teams (`ensemble chief`, `--mode team`)**: `ensemble chief` (alias `ask`) routes messages to each workspace's single perennial Chief Coordinator (`idle` between requests, busy-mailbox queueing while active, automatic rolling topic compaction at 24 turns or 450k input tokens, and cross-repo Chief delegation). Leads self-judge: answer or edit directly in one turn for focused work (zero forced debate gates, zero polling loops), or assemble a flat Agent Team sharing a live roster (`ensemble peers`), an atomic task DAG (`ensemble task add|list|claim|done|fail` with `--blocked-by` and `--assignee`), and a direct peer-to-peer mailbox (`ensemble msg send|broadcast|inbox` with `--kind critique|ack` and `--no-wake`). Idle peers wake automatically in warm sessions on mail or task unblocking, and teams settle via `ensemble team close` or natural quiescence (`--mode solo` for standalone runs).
2. **Homogeneous Shard Fan-Out & Selective Recovery (`spawn --each`, `team retry-failed`)**: `ensemble spawn --each "a,b,c" "...{{item}}..."` fans out 2..128 parallel runs (`{{item}}`, `{{index}}`, `{{total}}`); `--sandbox readonly` within the same project opens the parent run's worktree so reviewers see uncommitted changes directly. If a subset of shards fails, `ensemble team retry-failed` wakes only the failed shards in their warm sessions while leaving completed peers intact.
3. **Zero-Token Signal Autopilot (`ensemble schedule`)**: Supports both `timer` intervals and `git_change` commit sensors. `git_change` polls repository HEAD SHAs in pure Go at zero token cost when idle, wakes a schedule Lead or the workspace `chief` only when new commits land, and trips a circuit breaker when daily project spend reaches `daily_budget_usd`.
4. **Warm Steering, Live Logs, Diff, Land & Shared Memory**: `ensemble steer` continues a finished run at priority `90` in the same worktree and persistent session (`run.turns` preserves every turn's prompt, output, tokens, cost, and duration). Tail live output via `ensemble logs [-f]`, inspect full diffs via `ensemble diff`, merge locally via `ensemble land`, and prune sandboxes via `ensemble clean` / `ensemble gc`. Plain-text project state lives in `~/.ensemble/projects/<name>/STATE.md` (with automatic 50-decision sliding archival to `STATE.archive.md`) alongside a pull-based blackboard (`ensemble board` / `ensemble post`); external content, board posts, and `STATE.md` are marked as untrusted reference data. Past session history integrates on demand via [`agent-memory`](https://github.com/exposir/agent-memory) (`memory search`).

## Build, Gate & Install

```bash
make web       # build React 19 + Nova Web Console into internal/web/static/dist
make build     # build & sign zero-CGO single binary (bin/ensemble)
make install   # symlink ~/.local/bin/ensemble -> bin/ensemble
make app       # package & sign native macOS app (dist/Agent Ensemble.app + /Applications/Agent Ensemble.app)
make web-test  # run frontend Vitest suite
make race      # run all 10 Go packages with -race
make gate      # unified hard gate: go vet + internal/shackles + Go -race + TypeScript + Vitest
```

## Quickstart

```bash
# 1. Initialize store (~/.ensemble/ensemble.db)
ensemble init

# 2. Register a project workspace (or auto-discover git repos under a directory via `ensemble project sync`)
ensemble project add --name myapp --path /path/to/myapp \
  --sandbox worktree --max-parallel 4 --max-depth 2 --max-budget 20

# 3. Start the host daemon and embedded Web Console (or install as a macOS launchd service)
ensemble daemon --addr 127.0.0.1:7337 --runner peer
# ensemble service install --addr 127.0.0.1:7337 --runner peer

# 4. Talk to the workspace's standing Chief (self-judges direct answer vs. flat team) or add a zero-token git_change Autopilot rule
ensemble chief --project myapp "Implement token-bucket rate limiter and coordinate a concurrency review"
ensemble schedule add --project myapp --name commit-audit --trigger git_change \
  --target chief --every 15m --daily-budget 15 --sandbox worktree \
  "Audit newly landed commits for race conditions and missing unit tests"

# 5. Follow live logs, steer in the same worktree, inspect diff, and land into the main repo
ensemble logs -f run_xxxxxxxx
ensemble steer run_xxxxxxxx --wait "Add negative-input and concurrency stress tests"
ensemble diff run_xxxxxxxx
ensemble land run_xxxxxxxx   # commits worktree changes, merges into myapp, and cleans up sandbox

# 6. CLI levers available to agents inside their worker shell:
ensemble meter
ensemble peers
ensemble task add --title "Audit lock paths" --blocked-by task_xxxx --assignee blind-review "Verify concurrent access"
ensemble task claim
ensemble msg send blind-review --kind critique --ref "limit.go:42" "Does monotonic clock hold across sleep?"
ensemble msg send implementer --kind ack "Verified; ready to converge"
ensemble msg broadcast --no-wake "Benchmarks finished; ready to synthesize"
ensemble spawn --each "store,daemon,web" --label audit --sandbox readonly "Audit internal/{{item}} error and lock boundaries"
ensemble team retry-failed
ensemble team close --chosen "Adopt token bucket with monotonic clock" --ref "limit.go:42"
ensemble approve --title "Push branch to origin" --exec "git push -u origin HEAD" --recommend A --wait

# 7. Review approvals and configure Auto Mode
ensemble inbox
ensemble decide apr_xxxxxxxx --approve --note "LGTM"
ensemble config approval-mode auto   # auto | manual
```

## Layout

- `cmd/ensemble` — CLI entrypoint (`init`, `project`, `chief/ask`, `team/goal/spawn --each`, `peers`, `task`, `msg`, `team retry-failed|close`, `steer`, `wait`, `runs`, `logs`, `diff`, `land`, `clean`, `gc`, `meter`, `board/post`, `approve/inbox/decide`, `config`, `state`, `schedule`, `service`, `daemon`, `status`)
- `internal/store` — Pure-Go SQLite WAL dual-pool store (`s.db` single writer + `s.rdb` lock-free concurrent reader pool; 7 tables: `projects`, `runs` with multi-turn `turns`, `team_tasks`, `posts`, `approvals`, `schedules`, `settings`), atomic Chief/Lead/mail dispatch, and `STATE.md` 50-entry sliding-window archival
- `internal/guard` — Out-of-band boundary checks (`max_depth`, `max_budget`, `ProtectedPaths`), Auto Mode classifier (`EvaluateAutoApproval`), `FilterWorkerEnv`, and `guard-bin` / `guard-hooks` / `libgit` push & main-branch intercepts
- `internal/sandbox` — Pure-Go `.git` ref reader & protected-branch SHA snapshot/restore, L1 team/isolated `git worktree` lifecycle (`PrepareWithBase`, `InspectDiff`, `LandWorktree`, `CleanWorktree`), L2 OrbStack container args, and `ExecuteApprovedOnHost`
- `internal/verifier` — Protected-branch & protected-path diff check, zero-config `DetectDefaultVerifyCmd` test-gate auto-detection, and `verify_cmd` runner
- `internal/runner` — Cache-stable runtime prompt, role-aware `#medium` / `#high` effort tiering, Chief 24-turn / 450k-token rolling compaction, `LiveTailTracker` incremental log cursor, real usage/cost tracking, and `peer` / `claude` / `shell` backends
- `internal/daemon` — `daemon.sock` sub-millisecond event wakeups, orthogonal `idle` actor slots, AIMD `429` congestion control & warm exponential-backoff retry, `git_change` autopilot sensor, live subprocess cancellation, and structured delta SSE broker
- `internal/service` — macOS `launchd` user service plist generator and manager
- `internal/web` — Embedded static asset server (`//go:embed all:static/dist`), `Slim+Gzip` `/api/overview`, lossless Gzip run detail, and JSON/SSE control plane
- `internal/shackles` — Self-enforcing architecture & GEB L1/L2/L3 isomorphism gates (≤800-line business file cap, SQLite dual-pool AST isolation, zero-subprocess `.git` fast path, single frontend API gateway)
- `web` — React 19 + TypeScript + Tailwind v4 + Zustand 5 + Motion 12 + `@dnd-kit` Nova control plane (3-pane Workspace stream with anchored Chief composer, 4-column drag-to-reprioritize Kanban board, Dual-Modal Infinite Topology Canvas with 5-layer spatial DAG & temporal causality swimlanes, and Autopilot panel)
- `macos` — Native macOS AppKit + `WKWebView` desktop shell (`Agent Ensemble.app`) with inset transparent titlebar, menu bar status item, and automatic local daemon bootstrap
- `scripts` — Unified binary builder (`build.sh`) and full-stack verification gate (`gate.sh`)
