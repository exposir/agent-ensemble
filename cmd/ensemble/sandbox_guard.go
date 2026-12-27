// [INPUT]: 依赖 internal/store 的 Run/TeamTask 查询与父链解析，以及标准库 context、fmt、os、strings
// [OUTPUT]: 提供沙盒调用者身份解析、跨团队作用域校验、team close/retry-failed/runs cancel/steer 越权拦截器
// [POS]: cmd/ensemble 的代码级 CLI 越权硬拦截层，确保工蜂只能在自身严格子树内执行协作写操作
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/exposir/agent-ensemble/internal/store"
)

func sandboxCallerID() string {
	return strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
}

// validateSandboxRootScope blocks an agent sandbox from writing to another team's root scope.
// Human operators (no ENSEMBLE_RUN_ID) and empty/global targets are unaffected.
func validateSandboxRootScope(ctx context.Context, st *store.Store, action, targetRootID string) error {
	callerID := sandboxCallerID()
	if callerID == "" {
		return nil
	}
	targetRootID = strings.TrimSpace(targetRootID)
	if targetRootID == "" {
		return nil
	}
	callerRoot := st.ResolveRootRunID(ctx, callerID)
	targetRoot := st.ResolveRootRunID(ctx, targetRootID)
	if callerRoot == "" || targetRoot != callerRoot {
		return fmt.Errorf("[ensemble-guard] BLOCKED: %s cannot target root %s from caller %s (own root %s)", action, targetRoot, callerID, callerRoot)
	}
	return nil
}

// validateSandboxTaskScope prevents cross-team task completion/claim from an agent sandbox.
func validateSandboxTaskScope(ctx context.Context, st *store.Store, taskID string) error {
	callerID := sandboxCallerID()
	if callerID == "" {
		return nil
	}
	task, err := st.GetTeamTask(ctx, taskID)
	if err != nil {
		return err
	}
	callerRoot := st.ResolveRootRunID(ctx, callerID)
	taskRoot := st.ResolveRootRunID(ctx, task.RootRunID)
	if callerRoot == "" || taskRoot != callerRoot {
		return fmt.Errorf("[ensemble-guard] BLOCKED: task %s belongs to team root %s, caller %s is in team root %s", taskID, taskRoot, callerID, callerRoot)
	}
	return nil
}

// validateSandboxTeamClose enforces that only a human operator or the owning Team root can
// close a team; workers (depth>0) and any leaderless swarm close are hard-rejected.
func validateSandboxTeamClose(ctx context.Context, st *store.Store, rootID string) error {
	callerID := sandboxCallerID()
	if callerID == "" {
		return nil
	}
	caller, err := st.GetRun(ctx, callerID)
	if err != nil {
		return fmt.Errorf("[ensemble-guard] BLOCKED: team close caller %s cannot be loaded: %w", callerID, err)
	}
	if caller.Depth > 0 {
		return fmt.Errorf("[ensemble-guard] BLOCKED: team close is restricted to human operators or a Team root; worker %s (depth=%d) cannot close a team", caller.ID, caller.Depth)
	}
	if caller.Mode == store.RunModeSwarm {
		return fmt.Errorf("[ensemble-guard] BLOCKED: team close is forbidden for leaderless swarm %s; only the host auto-settle or a human operator may close it", caller.ID)
	}
	targetRoot := st.ResolveRootRunID(ctx, rootID)
	target, err := st.GetRun(ctx, targetRoot)
	if err != nil {
		return fmt.Errorf("team close: load target root %s: %w", targetRoot, err)
	}
	if target.Mode == store.RunModeSwarm {
		return fmt.Errorf("[ensemble-guard] BLOCKED: team close is forbidden for leaderless swarm %s; only the host auto-settle or a human operator may close it", target.ID)
	}
	if target.ID != caller.ID {
		return fmt.Errorf("[ensemble-guard] BLOCKED: team close by root %s cannot target another team root %s", caller.ID, target.ID)
	}
	return nil
}

// validateSandboxTeamRetry allows retry-failed only from a depth-0 non-swarm root of the target team.
func validateSandboxTeamRetry(ctx context.Context, st *store.Store, rootID string) error {
	callerID := sandboxCallerID()
	if callerID == "" {
		return nil
	}
	caller, err := st.GetRun(ctx, callerID)
	if err != nil {
		return fmt.Errorf("[ensemble-guard] BLOCKED: team retry-failed caller %s cannot be loaded: %w", callerID, err)
	}
	if caller.Depth != 0 || caller.Mode == store.RunModeSwarm {
		return fmt.Errorf("[ensemble-guard] BLOCKED: team retry-failed is restricted to a depth-0 team root; caller %s (depth=%d mode=%s) is not allowed", caller.ID, caller.Depth, caller.Mode)
	}
	targetRoot := st.ResolveRootRunID(ctx, rootID)
	if targetRoot != caller.ID {
		return fmt.Errorf("[ensemble-guard] BLOCKED: team retry-failed by root %s cannot target another team root %s", caller.ID, targetRoot)
	}
	return nil
}

// validateSandboxRunsCancel allows an agent to cancel only runs strictly below itself in the
// parent chain: never itself, its own root/ancestors, siblings, or another team.
func validateSandboxRunsCancel(ctx context.Context, st *store.Store, targetID string) error {
	callerID := sandboxCallerID()
	if callerID == "" {
		return nil
	}
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return fmt.Errorf("run ID is required")
	}
	if targetID == callerID {
		return fmt.Errorf("[ensemble-guard] BLOCKED: caller %s cannot cancel itself", callerID)
	}
	cur := targetID
	for hop := 0; hop < 16; hop++ {
		r, err := st.GetRun(ctx, cur)
		if err != nil {
			return fmt.Errorf("[ensemble-guard] BLOCKED: runs cancel target %s is not resolvable: %w", targetID, err)
		}
		if r.ParentRunID == "" {
			break
		}
		if r.ParentRunID == callerID {
			return nil
		}
		cur = r.ParentRunID
	}
	return fmt.Errorf("[ensemble-guard] BLOCKED: runs cancel by %s may only cancel its own strict descendants (target %s)", callerID, targetID)
}

// validateSandboxSteer rejects steering any depth-0 root or cross-team run from an agent sandbox.
func validateSandboxSteer(ctx context.Context, st *store.Store, targetID string) error {
	callerID := sandboxCallerID()
	if callerID == "" {
		return nil
	}
	target, err := st.GetRun(ctx, targetID)
	if err != nil {
		return fmt.Errorf("steer: load target run %s: %w", targetID, err)
	}
	if target.Depth == 0 {
		return fmt.Errorf("[ensemble-guard] BLOCKED: agent %s cannot steer depth-0 root run %s", callerID, target.ID)
	}
	callerRoot := st.ResolveRootRunID(ctx, callerID)
	targetRoot := st.ResolveRootRunID(ctx, target.ID)
	if callerRoot == "" || targetRoot != callerRoot {
		return fmt.Errorf("[ensemble-guard] BLOCKED: steer cannot cross team boundaries (caller %s root %s, target %s root %s)", callerID, callerRoot, target.ID, targetRoot)
	}
	return nil
}
