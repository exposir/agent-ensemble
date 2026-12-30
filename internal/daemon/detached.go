// [INPUT]: 依赖 internal/runner 的 DetachedCapable/AttemptLease、internal/guard、internal/sandbox、internal/store 与 internal/verifier
// [OUTPUT]: 为 Daemon 提供重启零中断的脱管任务续接（reattachDetachedRuns、reattachRun）、AttemptLease 双向转换与共享收尾状态机 finalizeRunResult
// [POS]: internal/daemon 的控制面与脱管执行面衔接层，使守护进程热重启时保活在途工蜂并在启动后无缝恢复日志尾随、验收与收敛
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package daemon

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/exposir/agent-ensemble/internal/guard"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
	"github.com/exposir/agent-ensemble/internal/verifier"
)

func buildAttemptLease(lease, recLease *sandbox.Lease, swarmGateway bool) runner.AttemptLease {
	al := runner.AttemptLease{
		SwarmGateway: swarmGateway,
	}
	if lease != nil {
		al.Mode = lease.Mode
		al.WorkDir = lease.WorkDir
		al.BranchName = lease.BranchName
		al.RepoRoot = lease.RepoRoot
		if len(lease.ProtectedRefs) > 0 {
			al.ProtectedRefs = make(map[string]string, len(lease.ProtectedRefs))
			for k, v := range lease.ProtectedRefs {
				al.ProtectedRefs[k] = v
			}
		}
	}
	if recLease != nil {
		al.RecWorkDir = recLease.WorkDir
		al.RecBranchName = recLease.BranchName
	}
	return al
}

func restoreAttemptLease(al runner.AttemptLease, proj store.Project, run store.Run) (*sandbox.Lease, *sandbox.Lease, bool) {
	workDir := al.WorkDir
	if workDir == "" {
		workDir = run.WorktreePath
	}
	if workDir == "" {
		workDir = proj.Path
	}
	branch := al.BranchName
	if branch == "" {
		branch = run.BranchName
	}
	mode := al.Mode
	if mode == "" {
		mode = run.SandboxMode
	}
	if mode == "" {
		mode = proj.SandboxMode
	}
	repoRoot := al.RepoRoot
	if repoRoot == "" {
		repoRoot = proj.Path
	}
	lease := &sandbox.Lease{
		Mode:          mode,
		WorkDir:       workDir,
		BranchName:    branch,
		RepoRoot:      repoRoot,
		ProtectedRefs: al.ProtectedRefs,
	}
	recLease := lease
	if al.SwarmGateway {
		recLease = &sandbox.Lease{
			Mode:          lease.Mode,
			WorkDir:       al.RecWorkDir,
			BranchName:    al.RecBranchName,
			RepoRoot:      lease.RepoRoot,
			ProtectedRefs: lease.ProtectedRefs,
		}
	}
	return lease, recLease, al.SwarmGateway
}

// reattachDetachedRuns inspects all runs left in `running` state before recovery so any
// detached worker shim that survived a daemon restart (or already wrote result.json while
// the daemon was offline) is seamlessly re-attached instead of being killed or re-queued.
func (d *Daemon) reattachDetachedRuns(ctx context.Context) []string {
	dr, ok := d.runner.(runner.DetachedCapable)
	if !ok {
		return nil
	}
	running, err := d.store.ListRunsByStatus(ctx, store.RunRunning)
	if err != nil || len(running) == 0 {
		return nil
	}

	var reattached []string
	for _, r := range running {
		state, spec, _, _ := dr.InspectAttempt(d.store.HomeDir(), r.ID)
		switch state {
		case runner.AttemptRunning, runner.AttemptCompleted:
			reattached = append(reattached, r.ID)
			runCtx, cancelRun := context.WithCancel(context.Background())
			d.registerActive(r.ID, cancelRun)
			acquired := false
			select {
			case d.sem <- struct{}{}:
				acquired = true
			default:
			}
			d.wg.Add(1)
			d.logger.Printf("[ensemble-daemon] re-attached detached worker for %s (state=%d)", r.ID, state)
			go func(run store.Run, attSpec *runner.AttemptSpec, rctx context.Context, cancel context.CancelFunc, hasSlot bool) {
				defer d.wg.Done()
				if !hasSlot {
					d.sem <- struct{}{}
				}
				defer func() { <-d.sem }()
				defer func() {
					d.unregisterActive(run.ID)
					cancel()
				}()
				d.reattachRun(ctx, rctx, run, attSpec, dr)
				d.Notify()
			}(r, spec, runCtx, cancelRun, acquired)
		case runner.AttemptDead:
			dr.CleanupAttempt(d.store.HomeDir(), r.ID)
		}
	}
	return reattached
}

func (d *Daemon) reattachRun(daemonCtx, runCtx context.Context, run store.Run, spec *runner.AttemptSpec, dr runner.DetachedCapable) {
	proj, err := d.store.GetProject(daemonCtx, run.ProjectID)
	if err != nil {
		dr.CleanupAttempt(d.store.HomeDir(), run.ID)
		_ = d.store.UpdateRunStatus(daemonCtx, run.ID, store.RunFailed, "", "", "", "project not found on reattach: "+err.Error(), 0, 0)
		return
	}
	policy := guard.Policy{
		HomeDir:        d.store.HomeDir(),
		ProtectedPaths: proj.ProtectedPaths,
		MaxDepth:       proj.MaxDepth,
		MaxBudgetUSD:   proj.MaxBudgetUSD,
	}
	var al runner.AttemptLease
	if spec != nil {
		al = spec.Lease
	} else {
		al.SwarmGateway = guard.IsSwarmGateway(run)
	}
	lease, recLease, swarmGateway := restoreAttemptLease(al, proj, run)

	resp, runErr := dr.WaitDetached(daemonCtx, runCtx, d.store.HomeDir(), run.ID)
	if errors.Is(runErr, runner.ErrDaemonDetaching) {
		d.logger.Printf("[ensemble-daemon] detaching from live worker %s on shutdown (shim kept alive)", run.ID)
		return
	}
	dr.CleanupAttempt(d.store.HomeDir(), run.ID)
	d.finalizeRunResult(daemonCtx, runCtx, proj, run, policy, lease, recLease, swarmGateway, resp, runErr)
}

func (d *Daemon) finalizeRunResult(
	daemonCtx, runCtx context.Context,
	proj store.Project,
	run store.Run,
	policy guard.Policy,
	lease, recLease *sandbox.Lease,
	swarmGateway bool,
	resp runner.Response,
	runErr error,
) {
	_ = d.store.AddProjectSpend(daemonCtx, proj.ID, resp.CostUSD)
	if resp.SessionID != "" {
		_ = d.store.SetRunClaudeSessionID(daemonCtx, run.ID, resp.SessionID)
	}

	if runCtx.Err() != nil {
		if latest, err := d.store.GetRun(daemonCtx, run.ID); err == nil && latest.Status.IsTerminal() {
			_ = d.store.UpdateRunMetrics(daemonCtx, run.ID, latest.Status, recLease.WorkDir, recLease.BranchName, resp.Output, latest.LastError, resp.CostUSD, resp.InputTokens, resp.OutputTokens, resp.Duration.Milliseconds())
			if latest.Status == store.RunCancelled {
				d.cleanupFailedRun(daemonCtx, run)
			} else {
				d.cleanupEmptyWorktreeIfUnused(daemonCtx, run.ID, recLease)
			}
			return
		}
	}

	if runErr != nil {
		if runCtx.Err() == nil && runner.IsRateLimitError(runErr, resp.Output) {
			now := time.Now()
			// AIMD shrinks the congestion window by one per 429 wave; feeding a transient
			// slot count below the current window would collapse it to 1 and starve retries
			// behind unrelated in-flight runs.
			observed := max(len(d.sem), d.limiter.EffectiveLimit(now))
			if retryOK, attempt, delay, capNow := d.limiter.OnRateLimit(now, run.ID, observed); retryOK {
				note := fmt.Sprintf("[429 rate-limited, warm retry #%d in %s, aimd_cap=%d] %s", attempt, delay.Round(10*time.Millisecond), capNow, runErr.Error())
				if requeued, rerr := d.store.RequeueRateLimitedRun(daemonCtx, run.ID, recLease.WorkDir, recLease.BranchName, note, resp.CostUSD, resp.InputTokens, resp.OutputTokens, resp.Duration.Milliseconds()); rerr == nil && requeued {
					d.logger.Printf("[aimd-429] suspended %s (attempt=%d, backoff=%s, cap=%d)", run.ID, attempt, delay, capNow)
					d.publishRunEvent(daemonCtx, "run.updated", proj.ID, run.ID, note)
					time.AfterFunc(delay, func() {
						if daemonCtx.Err() == nil {
							d.Notify()
						}
					})
					return
				}
			}
		}
		d.limiter.ClearRun(run.ID)
		if swarmGateway && d.handleSwarmGatewayFailure(daemonCtx, proj, run, resp, runErr) {
			return
		}
		_, _ = d.store.ReleaseOwnerTasks(daemonCtx, run.ID)
		_ = d.store.UpdateRunMetrics(daemonCtx, run.ID, store.RunFailed, recLease.WorkDir, recLease.BranchName, resp.Output, runErr.Error(), resp.CostUSD, resp.InputTokens, resp.OutputTokens, resp.Duration.Milliseconds())
		d.cleanupFailedRun(daemonCtx, run)
		d.publishRunEvent(daemonCtx, "run.failed", proj.ID, run.ID, runErr.Error())
		return
	}
	d.limiter.ClearRun(run.ID)

	// Hard outer wall 3: out-of-band protected-path check + optional deterministic verify_cmd.
	// The read-only Swarm Gateway never edits code; shard verify_cmd already gates every worker.
	_ = d.store.UpdateRunMetrics(daemonCtx, run.ID, store.RunVerifying, recLease.WorkDir, recLease.BranchName, resp.Output, "", resp.CostUSD, resp.InputTokens, resp.OutputTokens, resp.Duration.Milliseconds())
	verifyCmd := run.VerifyCmd
	if swarmGateway {
		verifyCmd = ""
	}
	vres := verifier.Run(runCtx, lease, policy, verifyCmd)
	if !vres.Passed {
		_ = d.store.UpdateRunStatus(daemonCtx, run.ID, store.RunFailed, recLease.WorkDir, recLease.BranchName, resp.Output, vres.Output, 0, resp.Duration.Milliseconds())
		d.cleanupFailedRun(daemonCtx, run)
		d.publishRunEvent(daemonCtx, "run.failed", proj.ID, run.ID, "verify failed: "+vres.Output)
		if len(vres.ProtectedViolation) > 0 {
			if apr, aerr := d.store.CreateApproval(daemonCtx, store.Approval{
				ProjectID:   proj.ID,
				RunID:       run.ID,
				Category:    "protected_path",
				Title:       fmt.Sprintf("Protected path modified in %s", run.ID),
				Context:     vres.Output,
				Options:     []string{"A (Recommended): Reject and discard worktree", "B: Inspect changes manually"},
				Recommended: "A",
			}); aerr == nil {
				d.notifyApprovalCreated(apr, vres.Output)
			}
		}
		return
	}

	d.finishRunTurn(daemonCtx, proj, run, recLease, resp)
}
