// [INPUT]: 依赖同包 Daemon、internal/store 领域模型、internal/runner Response 与 internal/sandbox Lease，以及标准库 context、errors、fmt、sort、strings
// [OUTPUT]: 提供 Swarm Gateway 轮次收口、0 工蜂越权直答物理强启兜底、中段失败隔离、宿主汇总兜底、ScaleSwarm 弹性扩缩容与静默合成提示词构造器
// [POS]: internal/daemon 的 Swarm Gateway 状态机与弹性扩缩容扩展，保证纯入口代理物理强启、只读观察、弹性增减工蜂与单次结构化收口
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package daemon

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
)

func hasCompletedTurnByActor(r store.Run, actor string) bool {
	for _, t := range r.Turns {
		if t.CreatedBy == actor {
			return true
		}
	}
	return false
}

func buildSwarmFallbackTasks(latest store.Run) []string {
	goal := strings.TrimSpace(latest.Goal)
	mission := goal
	if len(latest.Turns) > 1 {
		last := strings.TrimSpace(latest.Turns[len(latest.Turns)-1].Prompt)
		if idx := strings.Index(last, "### Incoming Human Message\n"); idx >= 0 {
			last = strings.TrimSpace(last[idx+len("### Incoming Human Message\n"):])
			if tail := strings.Index(last, "\n\nAnswer concisely for the human"); tail >= 0 {
				last = strings.TrimSpace(last[:tail])
			}
		}
		if last != "" && last != goal {
			if goal != "" {
				mission = fmt.Sprintf("%s\n\n原始背景：%s", last, truncateRunes(goal, 600))
			} else {
				mission = last
			}
		}
	}
	if mission == "" {
		mission = "完成当前会话目标的独立核验与系统性评估"
	}
	return []string{
		"核心事实与机理核查：" + mission,
		"实证证据与方案评估：" + mission,
		"反证校验与边界风险复核：" + mission,
	}
}

// finishSwarmGatewayTurn settles a completed Swarm Gateway turn:
//   - No workers: allow direct done ONLY when an approved host-exec already ran (e.g. /cf-page);
//     otherwise auto-dispatch 3 equal peers so Gateway cannot bypass the swarm with a direct answer.
//   - Workers still active / wakeable: yield to idle and let processTeamEvents wake on demand.
//   - Quiescent swarm after the single `team-quiesced` synthesis: atomically close the whole family.
//   - Finished (all-terminal) workers after a post-done follow-up: close root again without reviving workers.
func (d *Daemon) finishSwarmGatewayTurn(ctx context.Context, proj store.Project, run store.Run, latest store.Run, lease *sandbox.Lease, resp runner.Response) {
	peers, _ := d.store.ListTeamPeers(ctx, run.ID)
	openCnt, inProgCnt, _, _ := d.store.CountTeamTasksByStatus(ctx, run.ID)
	hasHumanMail := d.store.HasUnreadHumanOrScheduleMail(ctx, run.ID)
	activeTeammates := d.hasActiveTeammates(ctx, run.ID)

	workerCount, _ := swarmWorkerStats(peers)
	if workerCount == 0 {
		if openCnt == 0 && inProgCnt == 0 && !hasHumanMail {
			if d.store.HasApprovedHostExecForRun(ctx, run.ID) {
				d.finalizeRootAtomic(ctx, proj.ID, run.ID, lease, resp, false, true)
				return
			}
			fallbackTasks := buildSwarmFallbackTasks(latest)
			workers, _, lerr := d.store.LaunchSwarmWorkers(ctx, run.ID, 3, fallbackTasks)
			if lerr == nil && len(workers) > 0 {
				_ = d.store.UpdateRunMetrics(ctx, run.ID, store.RunIdle, lease.WorkDir, lease.BranchName, resp.Output, "", 0, 0, 0, resp.Duration.Milliseconds())
				d.publishRunEvent(ctx, "run.updated", proj.ID, run.ID, fmt.Sprintf("Swarm gateway skipped launch; host auto-dispatched %d equal peers", len(workers)))
				return
			}
			if errors.Is(lerr, store.ErrSwarmAlreadyLaunched) {
				d.markIdle(ctx, proj.ID, run.ID, lease, resp)
				return
			}
			d.finalizeRootAtomic(ctx, proj.ID, run.ID, lease, resp, false, true)
			return
		}
		d.markIdle(ctx, proj.ID, run.ID, lease, resp)
		return
	}

	hasWakeableWorkerMail := d.store.HasUndeliveredWakeableMailWithCaps(ctx, run.ID, 0, d.maxTeamTurns(), true)
	settled := !activeTeammates && openCnt == 0 && inProgCnt == 0 && !hasHumanMail && !hasWakeableWorkerMail
	if settled {
		if lastTurnActor(latest) == "team-quiesced" && !hasTeammateActivityAfterLeadTurn(peers, latest) {
			d.finalizeRootAtomic(ctx, proj.ID, run.ID, lease, resp, true, true)
			return
		}
		if isSwarmFollowupCloseCandidate(latest, peers) {
			// Follow-up answered after all workers already reached terminal state (including
			// manual close / host fallback paths that never ran team-quiesced): close directly
			// instead of returning to idle and triggering a late duplicate synthesis turn.
			d.finalizeRootAtomic(ctx, proj.ID, run.ID, lease, resp, true, true)
			return
		}
		if len(latest.Turns) >= d.maxTurnsForRun(latest) {
			d.finalizeSwarmFallback(ctx, proj.ID, run.ID, "gateway turn cap reached")
			return
		}
	}
	d.markIdle(ctx, proj.ID, run.ID, lease, resp)
}

// handleSwarmGatewayFailure keeps the swarm alive when a Gateway turn fails:
//   - Mid-run progress query failure (or synthesis failure when new work arrived concurrently):
//     root returns to idle with the error noted; running workers are untouched.
//   - Truly quiescent `team-quiesced` synthesis failure: fall back to the zero-token host summary and close the family.
//   - Settled human follow-up turn failure: NEVER overwrite the user's prompt with the old host summary;
//     return false so the caller records the real error cleanly on the failed turn.
func (d *Daemon) handleSwarmGatewayFailure(ctx context.Context, proj store.Project, run store.Run, resp runner.Response, runErr error) bool {
	peers, _ := d.store.ListTeamPeers(ctx, run.ID)
	workerCount := 0
	for _, p := range peers {
		if p.Depth > 0 {
			workerCount++
		}
	}
	if workerCount == 0 {
		return false
	}
	latest, gerr := d.store.GetRun(ctx, run.ID)
	if gerr != nil {
		latest = run
	}
	active := d.hasActiveTeammates(ctx, run.ID)
	openCnt, inProgCnt, _, _ := d.store.CountTeamTasksByStatus(ctx, run.ID)
	hasWakeableWorkerMail := d.store.HasUndeliveredWakeableMailWithCaps(ctx, run.ID, 0, d.maxTeamTurns(), true)
	hasHumanMail := d.store.HasUnreadHumanOrScheduleMail(ctx, run.ID)
	quiescent := !active && openCnt == 0 && inProgCnt == 0 && !hasWakeableWorkerMail && !hasHumanMail
	if quiescent {
		if lastTurnActor(latest) != "team-quiesced" {
			// Human follow-up / direct steer failed after workers were already settled:
			// surface the real failure error instead of replacing the answer with the host summary.
			return false
		}
		closed, ferr := d.finalizeSwarmFallback(ctx, proj.ID, run.ID, "gateway turn failed: "+runErr.Error())
		if ferr == nil {
			if closed {
				d.publishRunEvent(ctx, "run.updated", proj.ID, run.ID, "Swarm gateway synth failed; host fallback summary closed swarm")
			}
			return true
		}
		return false
	}
	// Mid-run failure isolation: never kill running workers, never mark root failed.
	_ = d.store.UpdateRunMetrics(ctx, run.ID, store.RunIdle, run.WorktreePath, run.BranchName, resp.Output, runErr.Error(), resp.CostUSD, resp.InputTokens, resp.OutputTokens, resp.Duration.Milliseconds())
	d.publishRunEvent(ctx, "run.updated", proj.ID, run.ID, "Swarm gateway query failed; workers continue unaffected: "+truncateRunes(runErr.Error(), 160))
	return true
}

// finalizeSwarmFallback closes a quiescent swarm with the zero-token host scoreboard summary.
// Returns closed=false, err=nil when active workers, unfinished tasks, wakeable worker mail,
// or concurrent human mail deferred the close.
func (d *Daemon) finalizeSwarmFallback(ctx context.Context, projectID, rootID, note string) (bool, error) {
	if d.hasActiveTeammates(ctx, rootID) {
		return false, nil
	}
	openCnt, inProgCnt, _, _ := d.store.CountTeamTasksByStatus(ctx, rootID)
	if openCnt > 0 || inProgCnt > 0 {
		return false, nil
	}
	if d.store.HasUndeliveredWakeableMailWithCaps(ctx, rootID, 0, d.maxTeamTurns(), true) {
		return false, nil
	}
	root, err := d.store.GetRun(ctx, rootID)
	if err != nil {
		return false, err
	}
	peers, _ := d.store.ListTeamPeers(ctx, rootID)
	tasks, _ := d.store.ListTeamTasks(ctx, rootID)
	summary := formatSwarmHostSummary(peers, tasks)
	if strings.TrimSpace(note) != "" {
		summary += "\n\n> 收口兜底说明：" + truncateRunes(note, 240)
	}
	closed, err := d.store.FinalizeRootIfNoUnreadMail(ctx, rootID, root.WorktreePath, root.BranchName, summary, 0, true, true)
	if err != nil {
		return false, err
	}
	if !closed {
		d.publishRunEvent(ctx, "run.updated", projectID, rootID, "Swarm fallback summary deferred for concurrent human mail")
		return false, nil
	}
	d.cleanupTeamEmptyWorktree(ctx, root)
	for _, p := range peers {
		d.publishRunEvent(ctx, "run.done", projectID, p.ID, fmt.Sprintf("Leaderless swarm %s converged (host fallback)", rootID))
	}
	return true, nil
}

func formatSwarmGatewayHumanPrompt(rootID string, mail []store.Post, rosterText string, peerNames map[string]string, tasks []store.TeamTask, peers []store.Run) string {
	var b strings.Builder
	workerCount, allTerminal := swarmWorkerStats(peers)
	if workerCount > 0 && allTerminal {
		b.WriteString("### Swarm Gateway — Post-Convergence Human Follow-up\n")
		b.WriteString("All workers are settled. Inspect via `ensemble peers`, `ensemble task list`, `ensemble board --run " + rootID + "`, `ensemble show <peer_id>`, `ensemble diff " + rootID + "`.\n")
		b.WriteString("Answer directly only to clarify/restate existing verified worker outputs, or run host-external actions via `ensemble approve --category external_write --title \"...\" --context \"...\" --exec \"<cmd>\" --dir \"<dir>\" --wait` (`--confirm` for sign-off); for any new evaluation, new question, deeper analysis, or change, call `ensemble swarm-post --workers <1..16|all> [--peers <peer,...>] [--task \"...\"] \"...\"` once (wakes N warm peers when N<=pool, auto-scales new equal peers up to 16 when N>pool, or scales by task count when omitted).\n")
	} else {
		b.WriteString("### Swarm Gateway — Human Follow-up (Observe & Scale)\n")
		b.WriteString("Observe live state via `ensemble peers`, `ensemble task list`, `ensemble board --run " + rootID + "`, `ensemble show <peer_id>`, `ensemble diff " + rootID + "`; scale active peers autonomously via `ensemble swarm-scale --add N | --target N` (1..16) if task backlog or redundancy warrants.\n")
	}
	if rosterText != "" {
		b.WriteString("\n### Team Roster\n")
		b.WriteString(rosterText)
	}
	if len(tasks) > 0 {
		b.WriteString("\n\n### Shared Task Board\n")
		b.WriteString(formatTaskBrief(tasks, peerNames))
	}
	b.WriteString("\n\n### Incoming Human Message\n")
	b.WriteString(formatIncomingMailSection(mail, peerNames))
	b.WriteString("\n\nAnswer concisely for the human from verified state, then yield to `idle`.")
	return b.String()
}

func buildSwarmQuiescencePrompt(root store.Run, peers []store.Run, tasks []store.TeamTask, recentPosts []store.Post, unread []store.Post) string {
	peerNames := make(map[string]string, len(peers))
	for _, p := range peers {
		peerNames[p.ID] = peerDisplayName(p)
	}
	var b strings.Builder
	b.WriteString("### Swarm Quiescence — All Workers Settled (Single-Pass Gateway Synthesis)\n")
	b.WriteString("Synthesize ONE de-duplicated, priority-ordered structured final answer for the user from the evidence below.\n")
	b.WriteString("\n### Roster (all peers quiescent)\n")
	b.WriteString(formatTeamRoster(peers))
	if len(tasks) > 0 {
		b.WriteString("\n\n### Shared Task Outcomes\n")
		for _, t := range tasks {
			owner := peerNames[t.OwnerRunID]
			if owner == "" {
				owner = t.OwnerRunID
			}
			ownerStr := ""
			if owner != "" {
				ownerStr = " · owner=" + owner
			}
			res := strings.TrimSpace(t.Result)
			if res != "" {
				res = " — " + truncateRunes(res, 700)
			}
			fmt.Fprintf(&b, "- [%s, prio=%d] %s%s%s\n", t.Status, t.Priority, t.Title, ownerStr, res)
		}
	} else {
		b.WriteString("\n\n### Shared Task Outcomes\n(none)\n")
	}
	if len(recentPosts) > 0 {
		b.WriteString("\n### Blackboard Discussion (latest)\n")
		start := 0
		if len(recentPosts) > 16 {
			start = len(recentPosts) - 16
		}
		for _, m := range recentPosts[start:] {
			from := peerNames[m.FromRun]
			if from == "" {
				from = m.FromRun
			}
			to := "team"
			if m.ToRun != "" && m.ToRun != "*" {
				if tn, ok := peerNames[m.ToRun]; ok {
					to = tn
				} else {
					to = m.ToRun
				}
			}
			fmt.Fprintf(&b, "- [#%d %s] %s -> %s: %s\n", m.Seq, m.Kind, from, to, truncateRunes(m.Body, 600))
		}
	}
	b.WriteString("\n### Worker Outputs\n")
	workerCount := 0
	for _, p := range peers {
		if p.Depth == 0 {
			continue
		}
		workerCount++
		out := truncateRunes(strings.ReplaceAll(strings.TrimSpace(p.Output), "\n", " "), 600)
		if out == "" && p.LastError != "" {
			out = "error: " + truncateRunes(p.LastError, 600)
		}
		fmt.Fprintf(&b, "- `%s` [%s, %d turns, $%.4f]: %s\n", peerDisplayName(p), p.Status, len(p.Turns), p.CostUSD, out)
	}
	if workerCount == 0 {
		b.WriteString("(no workers)\n")
	}
	if len(unread) > 0 {
		b.WriteString("\n### Unread Reports & Mail\n")
		b.WriteString(formatIncomingMailSection(unread, peerNames))
		b.WriteString("\n")
	}
	b.WriteString("\n### Read-Only Inspection\n")
	fmt.Fprintf(&b, "Full originals & code changes are available via `ensemble show <peer_id>`, `ensemble diff %s`, `ensemble board --run %s`, `ensemble task list`, `ensemble peers`, `ensemble meter`.\n", root.ID, root.ID)
	b.WriteString("\nReturn the final verified answer (conclusions, evidence/artifacts, tests, open risks); end this turn and the host closes the swarm atomically.")
	return b.String()
}

func formatSwarmHostSummary(peers []store.Run, tasks []store.TeamTask) string {
	var (
		b            strings.Builder
		doneTasks    int
		failedTasks  int
		openTasks    int
		totalCostUSD float64
		workerCount  int
	)
	peerNames := make(map[string]string, len(peers))
	for _, p := range peers {
		peerNames[p.ID] = peerDisplayName(p)
		if p.Depth > 0 {
			workerCount++
			totalCostUSD += p.CostUSD
		}
	}
	for _, t := range tasks {
		switch t.Status {
		case store.TaskDone:
			doneTasks++
		case store.TaskFailed:
			failedTasks++
		default:
			openTasks++
		}
	}
	fmt.Fprintf(&b, "## 无组长蜂群自动汇总（0 Lead Token）\n\n")
	fmt.Fprintf(&b, "- **平级工蜂**：%d 名（合计开销 `$%.4f`）\n", workerCount, totalCostUSD)
	fmt.Fprintf(&b, "- **共享任务板**：完成 `%d` · 失败 `%d` · 剩余 `%d`\n", doneTasks, failedTasks, openTasks)
	if len(tasks) > 0 {
		b.WriteString("\n### 任务产出清单\n")
		for _, t := range tasks {
			owner := peerNames[t.OwnerRunID]
			if owner == "" {
				owner = t.OwnerRunID
			}
			if owner != "" {
				owner = " · " + owner
			}
			res := strings.TrimSpace(t.Result)
			if res != "" {
				res = " — " + truncateRunes(strings.ReplaceAll(res, "\n", " "), 220)
			}
			fmt.Fprintf(&b, "- [%s] **%s**%s%s\n", t.Status, t.Title, owner, res)
		}
	}
	b.WriteString("\n### 工蜂摘要\n")
	for _, p := range peers {
		if p.Depth == 0 {
			continue
		}
		outHead := truncateRunes(strings.ReplaceAll(strings.TrimSpace(p.Output), "\n", " "), 180)
		if outHead == "" && p.LastError != "" {
			outHead = "error: " + truncateRunes(p.LastError, 140)
		}
		fmt.Fprintf(&b, "- `%s` [%s, %d轮, $%.4f]: %s\n", peerDisplayName(p), p.Status, len(p.Turns), p.CostUSD, outHead)
	}
	return strings.TrimSpace(b.String())
}

func swarmScaleDownPriority(st store.RunStatus) int {
	switch st {
	case store.RunPending:
		return 0
	case store.RunIdle:
		return 1
	default:
		return 2
	}
}

// ScaleSwarm dynamically scales a leaderless swarm up (reopening warm peers or spawning new
// depth-1 peers up to 16) or down (cancelling the newest/least-progressed active workers and
// releasing their in-progress tasks back to open for remaining peers to claim).
func (d *Daemon) ScaleSwarm(ctx context.Context, rootID string, addCount, targetTotal int) (store.SwarmScaleResult, error) {
	if addCount <= 0 && targetTotal <= 0 {
		return store.SwarmScaleResult{}, errors.New("add or target must be positive")
	}
	resolvedRootID := d.store.ResolveRootRunID(ctx, rootID)
	root, err := d.store.GetRun(ctx, resolvedRootID)
	if err != nil {
		return store.SwarmScaleResult{}, err
	}
	if root.Depth != 0 || root.Mode != store.RunModeSwarm {
		return store.SwarmScaleResult{}, fmt.Errorf("run %s is not a swarm root", resolvedRootID)
	}

	peers, err := d.store.ListTeamPeers(ctx, resolvedRootID)
	if err != nil {
		return store.SwarmScaleResult{}, err
	}
	var allWorkers, activeWorkers []store.Run
	for _, p := range peers {
		if p.Depth == 0 {
			continue
		}
		allWorkers = append(allWorkers, p)
		if !p.Status.IsTerminal() {
			activeWorkers = append(activeWorkers, p)
		}
	}

	if addCount <= 0 && targetTotal > 0 && targetTotal < len(activeWorkers) {
		sort.SliceStable(activeWorkers, func(i, j int) bool {
			pi := swarmScaleDownPriority(activeWorkers[i].Status)
			pj := swarmScaleDownPriority(activeWorkers[j].Status)
			if pi != pj {
				return pi < pj
			}
			if len(activeWorkers[i].Turns) != len(activeWorkers[j].Turns) {
				return len(activeWorkers[i].Turns) < len(activeWorkers[j].Turns)
			}
			if !activeWorkers[i].CreatedAt.Equal(activeWorkers[j].CreatedAt) {
				return activeWorkers[i].CreatedAt.After(activeWorkers[j].CreatedAt)
			}
			return activeWorkers[i].ID > activeWorkers[j].ID
		})
		dropCount := len(activeWorkers) - targetTotal
		cancelled := make([]store.Run, 0, dropCount)
		for _, victim := range activeWorkers[:dropCount] {
			if cerr := d.CancelRun(ctx, victim.ID); cerr != nil {
				return store.SwarmScaleResult{}, cerr
			}
			_, _ = d.store.ReleaseOwnerTasks(ctx, victim.ID)
			if latest, gerr := d.store.GetRun(ctx, victim.ID); gerr == nil {
				cancelled = append(cancelled, latest)
			} else {
				victim.Status = store.RunCancelled
				cancelled = append(cancelled, victim)
			}
		}
		updatedRoot, gerr := d.store.GetRun(ctx, resolvedRootID)
		if gerr != nil {
			updatedRoot = root
		}
		d.publishRunEvent(ctx, "run.updated", updatedRoot.ProjectID, updatedRoot.ID, fmt.Sprintf("Scaled down swarm %s by %d worker(s)", updatedRoot.ID, len(cancelled)))
		d.Notify()
		return store.SwarmScaleResult{
			Root:       updatedRoot,
			Woken:      []store.Run{},
			Spawned:    []store.Run{},
			Cancelled:  cancelled,
			PoolSize:   len(allWorkers),
			ActiveSize: max(0, len(activeWorkers)-len(cancelled)),
		}, nil
	}

	res, err := d.store.ScaleSwarmWorkers(ctx, resolvedRootID, addCount, targetTotal)
	if err != nil {
		return store.SwarmScaleResult{}, err
	}
	for _, w := range res.Spawned {
		d.publishRunEvent(ctx, "run.created", w.ProjectID, w.ID, "Scaled up swarm peer "+w.Label)
	}
	for _, w := range res.Woken {
		d.publishRunEvent(ctx, "run.updated", w.ProjectID, w.ID, "Reopened warm swarm peer "+w.Label)
	}
	d.publishRunEvent(ctx, "run.updated", res.Root.ProjectID, res.Root.ID, fmt.Sprintf("Scaled swarm %s (pool=%d, active=%d)", res.Root.ID, res.PoolSize, res.ActiveSize))
	d.Notify()
	return res, nil
}
