# agent-ensemble

**English** | [简体中文](README.zh-CN.md)

Local personal **Agent Ensemble** runtime in pure Go (zero-CGO single binary + embedded Web Control Plane + SQLite WAL).

> **Hard outer walls. Minimal inner scaffolding. Live levers + objective meter in the model's hands.**

Instead of forcing corporate role pipelines (`Coordinator -> Researcher -> Engineer -> Reviewer`) onto frontier models or reducing LLMs to stateless JSON form-fillers, `agent-ensemble` cleanly separates **what belongs to the host** from **what belongs to the model**:

### What the Host Owns (Hard Outer Boundaries)
1. **Capability Isolation & Credential Stripping**: Every run executes in an L1 `git worktree` or L2 `OrbStack/Docker` (`--network=none --cap-drop=ALL`) sandbox with external-write tokens (`GITHUB_TOKEN`, `GH_TOKEN`, `AWS_*`, etc.) stripped from the worker environment.
2. **Host-Side Approval Gateway (`ensemble approve --exec ... --wait`)**: External/irreversible actions (`git push`, deploys, prod writes) pause the live run in one Human Approval Inbox. When approved, the **host** executes `--exec` out-of-band with host credentials and returns the output directly to the waiting agent.
3. **Out-of-Band Circuit Breakers**: Hard `max_depth`, `max_budget_usd`, `max_parallel`, `ProtectedPaths` git-diff tamper checks, and optional deterministic `verify_cmd`.
4. **Objective Meter (`ensemble meter`)**: Reports live spend (collected from real `peer` / `claude` usage), tokens, depth, active siblings, elapsed time, and pending approvals — without prescribing what the model should do.

### What the Model Owns (Full Inner Agency)
1. **Single Primary Agent by Default**: One coherent agent owns a goal end-to-end with a **~200-word cache-stable Runtime Card** (static prefix first, dynamic meter & goal at the end; zero prescribed workflows, zero forced roles, zero output-JSON tax).
2. **On-Demand Parallelism & Fresh Eyes (`ensemble spawn --wait` / `ensemble wait`)**: The live agent calls `ensemble` directly from its shell to fan out parallel explorations or spawn an independent blind reviewer (`--sandbox readonly` automatically inherits the parent's live worktree).
3. **Warm Session Steering (`ensemble steer`)**: Append follow-up instructions to an existing run in its exact worktree and persistent `peer` session with high priority (`90`), preserving prompt cache warmth.
4. **Native Filesystem Shared Memory (`STATE.md`) & Pull-Based Blackboard (`ensemble board/post`)**: `STATE.md` lives as a plain Markdown file on disk (`~/.ensemble/projects/<name>/STATE.md`) edited natively by humans and agents; external text, board posts, and `STATE.md` are explicitly treated as untrusted reference data rather than executable instructions. Cold session history can be queried on demand via [`agent-memory`](https://github.com/exposir/agent-memory) (`memory search`).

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
#    (idle queue = zero LLM calls)
ensemble daemon --addr 127.0.0.1:7337 --runner peer

# 4. Dispatch a goal (or open http://127.0.0.1:7337)
ensemble goal --project myapp --verify "go test -race ./..." "Implement token-bucket rate limiter"

# 5. Steer an existing run in its same worktree & warm session
ensemble steer run_xxxxxxxx --wait "Also add negative-input edge-case tests"

# 6. Live levers the agent itself can pull from inside its shell:
ensemble meter
ensemble spawn --label blind-review --sandbox readonly --wait "Independently audit internal/limit for race conditions"
ensemble post --tag finding --ref "limit.go:42" "Verified monotonic clock behavior"
ensemble board --grep "monotonic" --tail 10
ensemble approve --title "Push verified branch to origin" --exec "git push -u origin HEAD" --recommend A --wait

# 7. Human 1-command approval (executes --exec on host if approved)
ensemble inbox
ensemble decide apr_xxxxxxxx --approve --note "LGTM"

# 8. Schedule recurring autonomous workflows
ensemble schedule add --project myapp --name "Daily Health Check" --every 24h --sandbox readonly \
  --goal "Inspect recent commits, TODOs, and test stability; post notable findings to the board."
```

## Layout

- `cmd/ensemble` — CLI entrypoint + live runtime levers (`goal/spawn`, `steer`, `wait`, `meter`, `board/post`, `approve/decide`, `state`, `schedule`, `daemon`)
- `internal/store` — Pure-Go SQLite WAL store (5 tables: `projects`, `runs`, `posts`, `approvals`, `schedules`) + native `STATE.md`
- `internal/guard` — Hard outer walls (`max_depth`, `max_budget`, `ProtectedPaths`, `FilterWorkerEnv` credential stripping)
- `internal/sandbox` — L1 Git worktree, L2 OrbStack hardened container args, and `ExecuteApprovedOnHost`
- `internal/verifier` — Out-of-band protected-path tamper check + optional deterministic `verify_cmd`
- `internal/runner` — Cache-stable Runtime Card, objective Meter formatter, real usage/cost tracking, and pluggable `peer` / `claude` / `shell` runners
- `internal/daemon` — Thin event-driven host loop & SSE broker
- `internal/web` — Embedded zero-dependency Web UI & JSON/SSE API
