# agent-ensemble

**English** | [简体中文](README.zh-CN.md)

A local multi-agent runtime written in pure Go (zero-CGO single binary, embedded Web UI, SQLite WAL state store).

The host enforces sandbox isolation, budget limits, protected-path checks, and human approvals; the model decides how to explore, decompose work, edit files, and spawn sub-sessions. There are no preset corporate role pipelines (`Coordinator -> Researcher -> Engineer -> Reviewer`) and no required JSON action schemas in model outputs.

### What the Host Owns
1. **Isolation & Credential Stripping**: Each run executes in a dedicated `git worktree` (L1) or an `OrbStack/Docker` container with `--network=none --cap-drop=ALL` (L2), leaving the main working tree untouched. External-write tokens (`GITHUB_TOKEN`, `GH_TOKEN`, `AWS_*`, etc.) are stripped from worker environments.
2. **Human Approval & Host Execution (`ensemble approve --exec ... --wait`)**: External or hard-to-reverse actions (`git push`, deploys, production writes) pause the run and appear in the approval queue. Once approved, the host runs `--exec` outside the sandbox with host credentials and returns the output to the waiting session.
3. **Out-of-Band Limits & Verification**: Enforces `max_depth`, `max_budget_usd`, `max_parallel`, `ProtectedPaths` (`git status` check), and an optional `verify_cmd` outside the worker process.
4. **Resource Meter (`ensemble meter`)**: Reports real USD spend and token counts (collected from `peer` / `claude` usage), depth, active runs, elapsed time, and pending approvals without prescribing behavior.

### What the Model Owns
1. **Single Primary Session by Default**: Starts with a ~200-word runtime description (static instructions first to preserve prompt caching; dynamic meter and goal appended at the end), with no fixed workflow or output format requirements.
2. **On-Demand Sub-Sessions (`ensemble spawn --wait` / `ensemble wait`)**: When parallel investigation or an independent review is useful, the agent spawns child runs directly from its shell and waits for results. Using `--sandbox readonly` within the same project automatically opens the parent run's worktree so reviewers see uncommitted changes directly.
3. **Warm Session Steering (`ensemble steer`)**: Send follow-up instructions to a finished run at high priority (`90`) inside the same worktree and persistent session without cold-starting. Every prompt/response turn is preserved in `run.turns` alongside cumulative token, cost, and duration metrics.
4. **Live Output, Diff, Land & Cleanup**: Tail in-flight stdout/stderr and streaming `peer` output via `ensemble logs [-f] <run_id>` (or live in the Web UI), inspect full diffs including untracked files via `ensemble diff <run_id>`, merge completed worktrees cleanly into the main repo via `ensemble land <run_id>`, and prune finished sandboxes via `ensemble clean` / `ensemble gc`.
5. **Plain-Text Shared State & Blackboard**: Project state lives in `~/.ensemble/projects/<name>/STATE.md`, editable directly by humans and agents; cross-project notes live on a pull-based blackboard (`ensemble board` / `ensemble post`). The runtime prompt explicitly marks external content, board posts, and `STATE.md` as untrusted reference data rather than executable instructions. Past session history can be queried on demand via [`agent-memory`](https://github.com/exposir/agent-memory) (`memory search`).

## Build & Install

```bash
make build
make install   # symlinks ~/.local/bin/ensemble -> bin/ensemble
make race      # run all unit, concurrency, and end-to-end tests with -race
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
ensemble spawn --label blind-review --sandbox readonly --wait "Audit internal/limit for race conditions"
ensemble post --tag finding --ref "limit.go:42" "Verified monotonic clock behavior"
ensemble board --grep "monotonic" --tail 10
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
- `internal/web` — Embedded 3-pane Web workspace (live output stream, inline diff & land, multi-turn chat, approval gateway, `STATE.md` editor) and JSON/SSE API
