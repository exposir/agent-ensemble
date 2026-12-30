// [INPUT]: 依赖同包 Daemon、internal/store 领域模型、internal/runner Response 与 internal/sandbox Lease，以及标准库 context、fmt、strings
// [OUTPUT]: 提供终态工蜂/队友判定、追问收口候选判定器、Team Lead 首轮编排硬门禁与团队/蜂群静默追问兜底收口器
// [POS]: internal/daemon 的收口防重入与编排硬守卫，防止 Team Lead 首轮越权直答并确保终态追问直接回到 done 而不重复汇总
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
)

func swarmWorkerStats(peers []store.Run) (workerCount int, allTerminal bool) {
	allTerminal = true
	for _, p := range peers {
		if p.Depth == 0 {
			continue
		}
		workerCount++
		if !p.Status.IsTerminal() {
			allTerminal = false
		}
	}
	if workerCount == 0 {
		allTerminal = false
	}
	return workerCount, allTerminal
}

func allTeammatesTerminal(peers []store.Run, rootID string) bool {
	found := false
	for _, p := range peers {
		if p.ID == rootID || p.Depth == 0 {
			continue
		}
		found = true
		if !p.Status.IsTerminal() {
			return false
		}
	}
	return found
}

func isSwarmFollowupActor(actor string) bool {
	return actor == "human" || actor == "team-quiesced" || strings.HasPrefix(actor, "schedule:")
}

func isSwarmFollowupCloseCandidate(root store.Run, peers []store.Run) bool {
	_, allTerminal := swarmWorkerStats(peers)
	return allTerminal &&
		len(root.Turns) >= 2 &&
		isSwarmFollowupActor(lastTurnActor(root)) &&
		!hasTeammateActivityAfterLeadTurn(peers, root)
}

func (d *Daemon) markLeadClosePending(rootID string) {
	d.mu.Lock()
	if d.leadClosePending == nil {
		d.leadClosePending = make(map[string]bool)
	}
	d.leadClosePending[rootID] = true
	d.mu.Unlock()
}

func (d *Daemon) consumeLeadClose(rootID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.leadClosePending != nil && d.leadClosePending[rootID] {
		delete(d.leadClosePending, rootID)
		return true
	}
	return false
}

// CloseTeamForLead closes all non-terminal child teammates when the running depth-0 Team Lead
// itself invokes `ensemble team close` mid-turn, keeping the Lead's own process alive to finish
// emitting its final synthesis before finishRunTurn transitions the root atomically to done.
func (d *Daemon) CloseTeamForLead(ctx context.Context, runID string) (int, error) {
	rootID := d.store.ResolveRootRunID(ctx, runID)
	d.mu.Lock()
	leadActive := d.active[rootID] != nil
	d.mu.Unlock()
	if !leadActive {
		return d.CloseTeam(ctx, rootID)
	}
	root, err := d.store.GetRun(ctx, rootID)
	if err != nil {
		return 0, err
	}
	peers, _ := d.store.ListTeamPeers(ctx, rootID)
	closed, err := d.store.CloseTeamDescendants(ctx, rootID, true)
	if err != nil {
		return 0, err
	}
	for _, p := range peers {
		if p.ID == rootID {
			continue
		}
		_, _ = d.store.ReleaseOwnerTasks(ctx, p.ID)
		d.mu.Lock()
		cf := d.active[p.ID]
		d.mu.Unlock()
		if cf != nil {
			cf()
		}
		d.publishRunEvent(ctx, "run.done", root.ProjectID, p.ID, "Team closed by Lead")
	}
	d.markLeadClosePending(rootID)
	d.Notify()
	return closed + 1, nil
}

// enforceTeamLeadDelegation blocks a depth-0 Team Lead from finishing directly with 0 teammates
// on its first turn unless an approved host-external exec already ran or one `delegate-guard`
// correction turn already fired (capped at 1 to guarantee termination).
func (d *Daemon) enforceTeamLeadDelegation(
	ctx context.Context,
	projectID string,
	run, latest store.Run,
	lease *sandbox.Lease,
	resp runner.Response,
) bool {
	if run.Mode != store.RunModeTeam {
		return false
	}
	if d.store.HasApprovedHostExecForRun(ctx, run.ID) || hasCompletedTurnByActor(latest, "delegate-guard") {
		return false
	}
	_ = d.store.UpdateRunMetrics(ctx, run.ID, store.RunIdle, lease.WorkDir, lease.BranchName, resp.Output, "", 0, 0, 0, resp.Duration.Milliseconds())
	guardPrompt := "Delegate Mode 入口只做任务编排与静默汇总。请立刻用 `ensemble task add -q` 拆分子任务并用 `ensemble spawn` 派发队友，然后结束本轮进入 `idle` 等待全员静默后统筹收口。"
	if _, serr := d.store.SteerRunByActor(ctx, run.ID, "delegate-guard", guardPrompt); serr != nil {
		return false
	}
	d.publishRunEvent(ctx, "run.updated", projectID, run.ID, "Team lead skipped delegation; host queued delegate-guard correction turn")
	return true
}

func (d *Daemon) finalizeTeamFollowupIfSettled(
	ctx context.Context,
	projectID string,
	root, latest store.Run,
	lease *sandbox.Lease,
	resp runner.Response,
	peers []store.Run,
	openCnt, inProgCnt int,
	hasMail bool,
) bool {
	if d.consumeLeadClose(root.ID) {
		d.finalizeRootAtomic(ctx, projectID, root.ID, lease, resp, true, false)
		return true
	}
	if root.Mode != store.RunModeTeam || len(peers) <= 1 || !allTeammatesTerminal(peers, root.ID) {
		return false
	}
	if openCnt != 0 || inProgCnt != 0 || hasMail || len(latest.Turns) < 2 || hasTeammateActivityAfterLeadTurn(peers, latest) {
		return false
	}
	d.finalizeRootAtomic(ctx, projectID, root.ID, lease, resp, true, false)
	return true
}

func (d *Daemon) closeSettledSwarmFollowupIfNeeded(ctx context.Context, root store.Run, peers []store.Run) bool {
	if root.Mode != store.RunModeSwarm || !isSwarmFollowupCloseCandidate(root, peers) {
		return false
	}
	if closed, didClose, cerr := d.store.CloseTeamIfNoUnreadMail(ctx, root.ID, true); cerr == nil && didClose && closed > 0 {
		d.cleanupTeamEmptyWorktree(ctx, root)
		for _, p := range peers {
			d.publishRunEvent(ctx, "run.done", root.ProjectID, p.ID, fmt.Sprintf("Leaderless swarm %s converged", root.ID))
		}
	}
	return true
}
