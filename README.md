# agent-ensemble (v2 — Freehand / High-Agency Architecture)

Local personal **Agent Ensemble** runtime in pure Go (zero-CGO single binary + embedded Web Control Plane + SQLite WAL).

Built around the **2026 Bitter Lesson for Agent Harnesses** ([Freehand, arXiv:2612.02442](https://arxiv.org/html/2612.02442v1)) and **Anthropic's late-2026 multi-agent findings**:

> **Hard outer walls. Minimal inner scaffolding. Live levers + objective meter in the model's hands.**

Instead of projecting corporate org charts (`Coordinator -> Researcher -> Engineer -> Reviewer`) onto frontier models or reducing the LLM to a stateless JSON form-filler controlled by a heavy daemon, `agent-ensemble` cleanly separates **what belongs to the host** from **what belongs to the model**:

### What the Host Owns (Hard Outer Boundaries)
1. **Capability Isolation & Credential Stripping**: Every run executes in an L1 `git worktree` or L2 `OrbStack/Docker` (`--network=none --cap-drop=ALL`) sandbox with external-write tokens (`GITHUB_TOKEN`, `GH_TOKEN`, `AWS_*`, etc.) stripped from the worker environment.
2. **Host-Side Approval Gateway (`ensemble approve --exec ... --wait`)**: External/irreversible actions (`git push`, deploys, prod writes) pause the live run in one Human Approval Inbox. When you click **Approve**, the **host** executes `--exec` out-of-band with real credentials and returns the output directly to the waiting agent.
3. **Out-of-Band Circuit Breakers**: Hard `max_depth`, `max_budget_usd`, `max_parallel`, `ProtectedPaths` git-diff tamper checks, and optional deterministic `verify_cmd`.
4. **Objective Meter (`ensemble meter`)**: Reports live spend, depth, active siblings, elapsed time, and pending approvals — **never prescribes what the model should do about them**.

### What the Model Owns (Full Inner Agency)
1. **Single Primary Agent by Default**: One coherent agent owns a goal end-to-end with a **~200-word descriptive Runtime Card** (zero prescribed workflows, zero forced roles, zero output-JSON tax).
2. **On-Demand Parallelism & Fresh Eyes (`ensemble spawn --wait` / `ensemble wait`)**: The live agent calls `ensemble` directly from its own shell to fan out parallel explorations or spawn a clean blind reviewer only when parallelism or cognitive isolation genuinely pays off.
3. **Native Filesystem Shared Memory (`STATE.md`) & Pull-Based Blackboard (`ensemble board/post`)**: No pre-stuffed context dumps and no redundant memory DB. `STATE.md` lives as a plain Markdown file on disk (`~/.ensemble/projects/<name>/STATE.md`) that agents read and edit natively; cold history is queried on demand via [`agent-memory`](https://github.com/exposir/agent-memory) (`memory search`).

## Build & Install

```bash
make build
make install   # symlinks ~/.local/bin/ensemble -> bin/ensemble
make race      # run all unit + integration + concurrency tests with -race
```

## Quickstart

```bash
# 1. Initialize store (~/.ensemble/ensemble.db)
ensemble init

# 2. Register workspaces with hard outer boundaries
ensemble project add --name myapp --path /path/to/myapp --sandbox worktree --max-parallel 4 --max-depth 2 --max-budget 20

# 3. Start the thin host loop + embedded Web Control Plane & Approval Gateway
ensemble daemon --addr 127.0.0.1:7337 --runner peer

# 4. Dispatch a goal (or open http://127.0.0.1:7337)
ensemble goal --project myapp --verify "go test -race ./..." "Implement token-bucket rate limiter"

# 5. Live levers the agent itself can pull from inside its shell:
ensemble meter
ensemble spawn --label blind-review --sandbox readonly --wait "Independently audit internal/limit for race conditions"
ensemble post --tag finding --ref "limit.go:42" "Verified monotonic clock behavior"
ensemble board --grep "monotonic" --tail 10
ensemble approve --title "Push verified branch to origin" --exec "git push -u origin HEAD" --recommend A --wait

# 6. Human 1-command approval (executes --exec on host if approved)
ensemble inbox
ensemble decide apr_xxxxxxxx --approve --note "LGTM"
```

## Layout

- `cmd/ensemble` — CLI entrypoint + live runtime levers (`goal/spawn`, `wait`, `meter`, `board/post`, `approve/decide`, `state`, `schedule`, `daemon`)
- `internal/store` — Pure-Go SQLite WAL store (5 clean tables: `projects`, `runs`, `posts`, `approvals`, `schedules`) + native `STATE.md`
- `internal/guard` — Hard outer walls (`max_depth`, `max_budget`, `ProtectedPaths`, `FilterWorkerEnv` credential stripping)
- `internal/sandbox` — L1 Git worktree, L2 OrbStack hardened container args, and `ExecuteApprovedOnHost`
- `internal/verifier` — Out-of-band protected-path tamper check + optional deterministic `verify_cmd`
- `internal/runner` — ~200-word Freehand Runtime Card, objective Meter formatter, and pluggable `peer` / `claude` / `shell` runners
- `internal/daemon` — Thin event-driven host loop & SSE broker
- `internal/web` — Embedded zero-dependency Web UI & JSON/SSE API
