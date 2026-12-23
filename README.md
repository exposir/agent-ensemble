# agent-ensemble

Local personal **Agent Ensemble** orchestration system in pure Go (zero-CGO single binary + embedded Web Control Plane + SQLite WAL).

Designed from first principles for a single engineer running many autonomous AI agents concurrently across all local repositories and workflows — **borrowing what works from multi-agent ensemble architectures while deliberately stripping out the failure modes**:

- **Global Structured Blackboard (`posts`)**: Cross-project SQLite WAL message bus with strict kinds (`finding | handoff | question | blocker | decision | digest`), `@role` / `@project:role` routing, and mandatory evidence references — eliminates free-form agent chatter and memetic drift.
- **Event-Driven Coordinator Daemon**: Runs continuously outside any agent's writable boundary. Triggers recurring schedules, dispatches dependency-aware atomic tasks across projects, auto-spawns bounded follow-up tasks from `@handoff` posts, and resumes blocked tasks when you resolve escalations.
- **Out-of-Band Circuit Breakers & Deterministic Verification**:
  - `max_depth` prevents runaway recursive spawning;
  - `max_budget_usd` caps spend per project;
  - `ProtectedPaths` + git diff check catches tampering with hooks, secrets, or scheduler files;
  - Deterministic `verify_cmd` replaces wasteful 1:1 realtime checker subagents.
- **Human Escalation Inbox**: High-risk actions (`git push`, `rm -rf`, `reset --hard`, prod deploys), budget limits, and agent ambiguities automatically pause and land in one inbox with a single recommended option and 1-click approval.
- **Provenance-Tracked Hot Memory (`STATE.md`) + Cold Recall**: Active facts, goals, decisions, and pitfalls require a concrete `source_ref` (file:line, commit, or `#seq`) and materialize to `~/.ensemble/projects/<name>/STATE.md`. Optionally recalls cold history via local [`agent-memory`](https://github.com/exposir/agent-memory) (`memory search`).
- **Two-Tier Sandbox + Pluggable Runners**:
  - **L1 (`worktree`)**: Dedicated `git worktree` per task;
  - **L2 (`orbstack`)**: Hardened container invocation (`--network=none --cap-drop=ALL --security-opt=no-new-privileges`) mounting only the worktree with zero host credentials;
  - **Runners**: Reuses local [`agent-peer`](https://github.com/exposir/agent-peer) (`peer`, supporting `claude`/`codex`/`qoder`/`dst`/`opencode`/`pi`), direct `claude -p`, or deterministic `shell`.

## Build & Install

```bash
make build
make install   # installs ~/.local/bin/ensemble
make race      # run all tests with -race
```

## Quickstart

```bash
# 1. Initialize store (~/.ensemble/ensemble.db)
ensemble init

# 2. Register one or more local workspaces
ensemble project add --name myapp --path /path/to/myapp --sandbox worktree --max-parallel 4 --max-depth 2 --max-budget 20

# 3. Record provenance-tracked project hot memory
ensemble memory add --project myapp --category pitfall --source "docs/arch.md:42" "Never bypass SQLite WAL writer lock"

# 4. Start the coordinator daemon + live web control plane & Escalation Inbox
ensemble daemon --addr 127.0.0.1:7337 --runner peer

# 5. Dispatch a goal (or use http://127.0.0.1:7337)
ensemble goal --project myapp --role engineer --verify "go test ./..." "Add rate limiter middleware"

# 6. Schedule recurring autonomous workflows (daily digest, multi-repo audit, etc.)
ensemble schedule add --project myapp --name "Daily Health Check" --every 24h --role researcher --sandbox readonly \
  --prompt "Inspect recent commits, open TODOs, and test flakiness; post a digest to the board."

# 7. Check & approve the single Human Escalation Inbox
ensemble inbox
ensemble decide esc_xxxxxxxx --approve --choice A --note "Proceed"
```

## Worker Action Protocol

Workers emit a single fenced JSON block at the end of their output to trigger structured side effects processed out-of-band by the daemon:

````markdown
```ensemble-actions
{
  "summary": "Implemented token bucket limiter and verified unit tests",
  "evidence_ref": "internal/limit/bucket.go:1-88",
  "posts": [
    {"channel": "myapp", "kind": "handoff", "mentions": ["reviewer"], "evidence_ref": "internal/limit/bucket.go", "body": "Ready for independent edge-case review"}
  ],
  "memories": [
    {"category": "decision", "content": "Token bucket uses monotonic clock to avoid wall-clock jumps", "source_ref": "internal/limit/bucket.go:34"}
  ]
}
```
````

## Layout

- `cmd/ensemble` — CLI entrypoint
- `internal/store` — Pure-Go SQLite WAL persistence, atomic task claiming, structured board, escalations, hot memory (`STATE.md`), schedules
- `internal/guard` — Out-of-band circuit breakers (depth, budget, protected paths, high-risk intent detection)
- `internal/sandbox` — L1 Git worktree lifecycle & L2 OrbStack/Docker hardened container args
- `internal/verifier` — Deterministic verification gate & protected-path diff check
- `internal/runner` — Pluggable `peer` / `claude` / `shell` runners, context assembler, cold memory recall, directive parser
- `internal/daemon` — Event-driven coordinator loop & SSE event broker
- `internal/web` — Embedded zero-dependency Web UI & JSON/SSE API
