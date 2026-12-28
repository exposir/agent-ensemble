// [INPUT]: 依赖同包 Daemon、internal/store 事务级信箱/任务池方法、pkg/peercore/orchestrator 唤醒策略与标准库 context、fmt、strings、time
// [OUTPUT]: 提供常驻队友空闲态转换、未读信箱热唤醒、共享任务解锁派发、全队静默合成、蜂群静默唤醒与 CloseTeam 方法
// [POS]: internal/daemon 的平级团队状态机协调层，驱动多智能体异步交锋与自然静默收敛；Swarm Gateway 收口细节在同包 swarm_gateway.go
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
	"github.com/exposir/agent-peer/pkg/peercore/orchestrator"
)

const (
	defaultMaxTeamTurns  = 32
	defaultMaxChiefTurns = 200
)

func (d *Daemon) maxTeamTurns() int {
	if d.cfg.MaxTeamTurns > 0 {
		return d.cfg.MaxTeamTurns
	}
	return defaultMaxTeamTurns
}

func (d *Daemon) maxTurnsForRun(r store.Run) int {
	if r.Mode == store.RunModeChief {
		return max(defaultMaxChiefTurns, d.maxTeamTurns()*20)
	}
	if r.Depth == 0 && (r.Mode == store.RunModeTeam || r.Mode == store.RunModeSwarm) {
		// Wave-scoped ceiling: each human/schedule follow-up gets a fresh autonomous wave
		// without capping long-lived multi-turn Session Leads or Swarm Gateways.
		priorWaves := len(r.Turns) - turnsSinceLastHuman(r)
		if priorWaves > 0 {
			return priorWaves + d.maxTeamTurns()
		}
	}
	if r.Depth > 0 && r.Mode == store.RunModeSwarm {
		// Wave-scoped ceiling for warm swarm workers: each post-convergence `followup-wave`
		// gets a fresh turn budget so follow-up waves never stall on Wave-1 turn counts.
		priorWaves := len(r.Turns) - turnsSinceLastFollowupWave(r)
		if priorWaves > 0 {
			return priorWaves + d.maxTeamTurns()
		}
	}
	return d.maxTeamTurns()
}

func turnsSinceLastFollowupWave(r store.Run) int {
	for i := len(r.Turns) - 1; i >= 0; i-- {
		if r.Turns[i].CreatedBy == "followup-wave" {
			return len(r.Turns) - i
		}
	}
	return len(r.Turns)
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "..."
}

func peerDisplayName(r store.Run) string {
	if r.Depth == 0 {
		if r.Label != "" {
			return fmt.Sprintf("%s(lead:%s)", r.Label, r.ID)
		}
		return fmt.Sprintf("lead(%s)", r.ID)
	}
	if r.Label != "" {
		return fmt.Sprintf("%s(%s)", r.Label, r.ID)
	}
	return r.ID
}

func lastTurnActor(r store.Run) string {
	if n := len(r.Turns); n > 0 {
		return r.Turns[n-1].CreatedBy
	}
	return ""
}

// turnsSinceLastHuman counts turns in the current autonomous wave starting at the most recent
// human turn (inclusive), capping runaway agent-to-agent loops without blocking unlimited human
// follow-up turns in a long-lived Session Lead.
func turnsSinceLastHuman(r store.Run) int {
	for i := len(r.Turns) - 1; i >= 0; i-- {
		if r.Turns[i].CreatedBy == "human" || strings.HasPrefix(r.Turns[i].CreatedBy, "schedule:") {
			return len(r.Turns) - i
		}
	}
	return len(r.Turns)
}

func lastTurnStart(r store.Run) time.Time {
	if n := len(r.Turns); n > 0 {
		return r.Turns[n-1].CreatedAt
	}
	return time.Time{}
}

func hasTeammateActivityAfterLeadTurn(peers []store.Run, lead store.Run) bool {
	leadStart := lastTurnStart(lead)
	if leadStart.IsZero() {
		return false
	}
	for _, p := range peers {
		if p.ID == lead.ID {
			continue
		}
		if n := len(p.Turns); n > 0 {
			last := p.Turns[n-1]
			if last.CreatedAt.After(leadStart) {
				return true
			}
			if last.FinishedAt != nil && last.FinishedAt.After(leadStart) {
				return true
			}
		}
	}
	return false
}

func formatTeamRoster(peers []store.Run) string {
	var b strings.Builder
	for _, p := range peers {
		role := "peer"
		if p.Depth == 0 {
			role = "lead"
		}
		fmt.Fprintf(&b, "- %s [%s, status=%s, turns=%d]\n", peerDisplayName(p), role, p.Status, len(p.Turns))
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatTaskBrief(tasks []store.TeamTask, peerNames map[string]string) string {
	if len(tasks) == 0 {
		return "(none)"
	}
	var b strings.Builder
	for _, t := range tasks {
		assignee := ""
		if t.Assignee != "" {
			assignee = " assignee=" + t.Assignee
		}
		owner := ""
		if t.OwnerRunID != "" {
			if name, ok := peerNames[t.OwnerRunID]; ok {
				owner = " owner=" + name
			} else {
				owner = " owner=" + t.OwnerRunID
			}
		}
		deps := ""
		if len(t.BlockedBy) > 0 {
			deps = fmt.Sprintf(" blocked_by=%v", t.BlockedBy)
		}
		res := ""
		if t.Result != "" {
			r := strings.ReplaceAll(strings.TrimSpace(t.Result), "\n", " ")
			res = " -> " + truncateRunes(r, 160)
		}
		fmt.Fprintf(&b, "- %s [%s, prio=%d%s%s%s] %s%s\n", t.ID, t.Status, t.Priority, assignee, owner, deps, t.Title, res)
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatIncomingMailSection(mail []store.Post, peerNames map[string]string) string {
	var b strings.Builder
	for _, m := range mail {
		from := peerNames[m.FromRun]
		if from == "" {
			from = m.FromRun
		}
		scope := "direct -> you"
		if m.ToRun == "*" {
			scope = "broadcast -> team"
		}
		refStr := ""
		if m.Ref != "" {
			refStr = fmt.Sprintf(" (ref: %s)", m.Ref)
		}
		fmt.Fprintf(&b, "- [#%d %s | %s]%s %s:\n  %s\n", m.Seq, m.Kind, scope, refStr, from, strings.TrimSpace(m.Body))
	}
	return strings.TrimRight(b.String(), "\n")
}

func isUrgentLeadMail(unread []store.Post) bool {
	items := make([]orchestrator.MailItem, len(unread))
	for i, m := range unread {
		items[i] = orchestrator.MailItem{
			Seq:    int(m.Seq),
			From:   m.FromRun,
			To:     m.ToRun,
			Kind:   m.Kind,
			Body:   m.Body,
			NoWake: m.NoWake,
		}
	}
	return orchestrator.IsUrgentLeadMail(items)
}

// finishRunTurn transitions a run after a verified turn completes:
//   - Releases any stranded in_progress tasks held by this run so unfinished claims never livelock.
//   - Respects explicit closure (e.g. Lead ran `ensemble team close` mid-turn) or cancellation.
//   - Solo runs and single-turn Lead fast paths settle immediately to RunDone.
//   - Active team peers enter RunIdle so mailbox messages or newly unblocked tasks auto-wake them.
func (d *Daemon) finishRunTurn(ctx context.Context, proj store.Project, run store.Run, lease *sandbox.Lease, resp runner.Response) {
	// Release any task still stuck in_progress under this run now that its turn ended.
	_, _ = d.store.ReleaseOwnerTasks(ctx, run.ID)

	latest, err := d.store.GetRun(ctx, run.ID)
	if err != nil {
		latest = run
	}
	if latest.Status.IsTerminal() {
		_ = d.store.UpdateRunMetrics(ctx, run.ID, latest.Status, lease.WorkDir, lease.BranchName, resp.Output, latest.LastError, 0, 0, 0, resp.Duration.Milliseconds())
		if latest.Status == store.RunDone {
			if run.Depth == 0 {
				_, _ = d.store.CloseTeam(ctx, run.ID, false)
			}
			d.cleanupEmptyWorktreeIfUnused(ctx, run.ID, lease)
			d.publishRunEvent(ctx, "run.done", proj.ID, run.ID, fmt.Sprintf("Completed %s in %s", run.ID, resp.Duration.Round(time.Millisecond)))
		}
		return
	}

	// Case 1: Root run (Depth == 0)
	if run.Depth == 0 {
		if run.Mode == store.RunModeSwarm {
			d.finishSwarmGatewayTurn(ctx, proj, run, latest, lease, resp)
			return
		}
		if run.Mode != store.RunModeTeam && run.Mode != store.RunModeChief {
			d.markDone(ctx, proj.ID, run.ID, lease, resp)
			return
		}
		peers, _ := d.store.ListTeamPeers(ctx, run.ID)
		openCnt, inProgCnt, doneCnt, failedCnt := d.store.CountTeamTasksByStatus(ctx, run.ID)
		rootCap := d.maxTurnsForRun(latest)
		hasWaveReset := d.store.HasUnreadHumanOrScheduleMail(ctx, run.ID)
		hasMail := hasWaveReset || d.store.HasUndeliveredWakeableMailWithCaps(ctx, run.ID, rootCap, d.maxTeamTurns(), false)

		// Standing Workspace Chief Coordinator: always returns to idle ready for the next human request,
		// archiving finished idle teammates once a post-quiescence synthesis turn completes.
		if run.Mode == store.RunModeChief {
			if lastTurnActor(latest) == "team-quiesced" && !hasTeammateActivityAfterLeadTurn(peers, latest) && openCnt == 0 && inProgCnt == 0 && !hasMail && !d.hasActiveTeammates(ctx, run.ID) {
				if closed, cerr := d.store.CloseTeamTeammates(ctx, run.ID); cerr == nil && closed > 0 {
					for _, p := range peers {
						if p.ID != run.ID && p.Status == store.RunIdle {
							d.publishRunEvent(ctx, "run.done", proj.ID, p.ID, "Sub-mission completed under Chief")
						}
					}
				}
			}
			d.markIdle(ctx, proj.ID, run.ID, lease, resp)
			return
		}

		// High-agency fast path: Lead decided no teammates/tasks were needed and solved directly.
		if len(peers) <= 1 && openCnt == 0 && inProgCnt == 0 && doneCnt == 0 && failedCnt == 0 && !hasMail {
			d.finalizeRootAtomic(ctx, proj.ID, run.ID, lease, resp, false, false)
			return
		}

		// Post-close human follow-up on a team whose teammates are already terminal: close directly
		// instead of waiting for another team-quiesced synthesis turn.
		if d.finalizeTeamFollowupIfSettled(ctx, proj.ID, run, latest, lease, resp, peers, openCnt, inProgCnt, hasMail) {
			return
		}

		// Turn cap safety ceiling (per autonomous wave since last human/schedule input);
		// never drop an unread human/schedule follow-up that opens a fresh wave.
		if turnsSinceLastHuman(latest) >= d.maxTeamTurns() && !hasWaveReset {
			d.finalizeRootAtomic(ctx, proj.ID, run.ID, lease, resp, true, true)
			return
		}

		// If Lead just completed its post-quiescence synthesis turn without queuing new work, close cleanly.
		if lastTurnActor(latest) == "team-quiesced" && !hasTeammateActivityAfterLeadTurn(peers, latest) && openCnt == 0 && inProgCnt == 0 && !hasMail && !d.hasActiveTeammates(ctx, run.ID) {
			d.finalizeRootAtomic(ctx, proj.ID, run.ID, lease, resp, true, false)
			return
		}

		d.markIdle(ctx, proj.ID, run.ID, lease, resp)
		return
	}

	// Case 2: Teammate / Swarm peer worker (Depth > 0)
	rootID := d.store.ResolveRootRunID(ctx, run.ID)
	root, rerr := d.store.GetRun(ctx, rootID)
	if rerr != nil || (root.Mode != store.RunModeTeam && root.Mode != store.RunModeChief && root.Mode != store.RunModeSwarm) || root.Status.IsTerminal() || len(latest.Turns) >= d.maxTurnsForRun(latest) {
		d.markDone(ctx, proj.ID, run.ID, lease, resp)
		return
	}

	d.markIdle(ctx, proj.ID, run.ID, lease, resp)
}

// cleanupFailedRun releases stranded tasks held by a failed/cancelled run and, if the run
// was a team root, closes any idle sibling peers so they do not become permanent zombies.
// Swarm roots are deliberately excluded: a Gateway failure must NEVER kill running workers.
func (d *Daemon) cleanupFailedRun(ctx context.Context, run store.Run) {
	_, _ = d.store.ReleaseOwnerTasks(ctx, run.ID)
	if run.Depth == 0 && run.Mode == store.RunModeTeam {
		_, _ = d.store.CloseTeam(ctx, run.ID, false)
	}
}

func (d *Daemon) markDone(ctx context.Context, projectID, runID string, lease *sandbox.Lease, resp runner.Response) {
	_ = d.store.UpdateRunMetrics(ctx, runID, store.RunDone, lease.WorkDir, lease.BranchName, resp.Output, "", 0, 0, 0, resp.Duration.Milliseconds())
	d.cleanupEmptyWorktreeIfUnused(ctx, runID, lease)
	d.publishRunEvent(ctx, "run.done", projectID, runID, fmt.Sprintf("Completed %s in %s", runID, resp.Duration.Round(time.Millisecond)))
}

func (d *Daemon) finalizeRootAtomic(ctx context.Context, projectID, rootID string, lease *sandbox.Lease, resp runner.Response, closeIdlePeers, onlyWaveReset bool) {
	closed, err := d.store.FinalizeRootIfNoUnreadMail(ctx, rootID, lease.WorkDir, lease.BranchName, resp.Output, resp.Duration.Milliseconds(), closeIdlePeers, onlyWaveReset)
	if err != nil {
		d.markIdle(ctx, projectID, rootID, lease, resp)
		return
	}
	if !closed {
		d.publishRunEvent(ctx, "run.updated", projectID, rootID, fmt.Sprintf("Peer %s kept idle for concurrent unread mail", rootID))
		return
	}
	d.cleanupEmptyWorktreeIfUnused(ctx, rootID, lease)
	d.publishRunEvent(ctx, "run.done", projectID, rootID, fmt.Sprintf("Completed %s in %s", rootID, resp.Duration.Round(time.Millisecond)))
}

// cleanupEmptyWorktreeIfUnused automatically removes a managed worktree & temporary branch
// when all peers referencing it are terminal and zero commits/file changes were made.
func (d *Daemon) cleanupEmptyWorktreeIfUnused(ctx context.Context, runID string, lease *sandbox.Lease) {
	if lease == nil || !lease.ManagedWT || lease.WorkDir == "" || lease.RepoRoot == "" {
		return
	}
	d.cleanupManagedWorktreeIfNoOp(ctx, d.store.ResolveRootRunID(ctx, runID), lease.RepoRoot, lease.WorkDir, lease.BranchName)
}

func (d *Daemon) cleanupTeamEmptyWorktree(ctx context.Context, root store.Run) {
	if root.WorktreePath == "" || !sandbox.IsManagedWorktreePath(d.store.HomeDir(), root.WorktreePath) {
		return
	}
	proj, err := d.store.GetProject(ctx, root.ProjectID)
	if err != nil || proj.Path == "" {
		return
	}
	d.cleanupManagedWorktreeIfNoOp(ctx, root.ID, proj.Path, root.WorktreePath, root.BranchName)
}

func (d *Daemon) cleanupManagedWorktreeIfNoOp(ctx context.Context, rootID, repoRoot, workDir, branchName string) {
	peers, err := d.store.ListTeamPeers(ctx, rootID)
	if err == nil {
		for _, p := range peers {
			if !p.Status.IsTerminal() && (p.ID == rootID || p.WorktreePath == workDir) {
				return
			}
		}
	}
	rep, err := sandbox.InspectDiff(ctx, repoRoot, workDir, branchName, true)
	if err != nil || !rep.Exists || rep.HasChanges {
		return
	}
	if err := sandbox.CleanWorktree(ctx, d.store.HomeDir(), repoRoot, workDir, branchName, false); err == nil {
		_ = d.store.ClearWorktreeByPath(ctx, workDir)
	}
}

func (d *Daemon) markIdle(ctx context.Context, projectID, runID string, lease *sandbox.Lease, resp runner.Response) {
	_ = d.store.UpdateRunMetrics(ctx, runID, store.RunIdle, lease.WorkDir, lease.BranchName, resp.Output, "", 0, 0, 0, resp.Duration.Milliseconds())
	d.publishRunEvent(ctx, "run.updated", projectID, runID, fmt.Sprintf("Peer %s is now idle (listening for mail/tasks)", runID))
}

func (d *Daemon) hasActiveTeammates(ctx context.Context, rootRunID string) bool {
	peers, err := d.store.ListTeamPeers(ctx, rootRunID)
	if err != nil {
		return false
	}
	for _, p := range peers {
		if p.Depth == 0 {
			continue
		}
		if p.Status == store.RunPending || p.Status == store.RunClaimed || p.Status == store.RunRunning || p.Status == store.RunWaitingApproval || p.Status == store.RunVerifying {
			return true
		}
	}
	return false
}

// processTeamEvents drives decentralized peer-to-peer collaboration on every daemon tick:
//  1. Fail unsatisfiable open tasks whose dependencies failed/disappeared.
//  2. Atomically deliver unread mailbox messages to teammates (and urgent questions/blockers to Lead)
//     while buffering non-urgent Lead findings until teammates finish—eliminating O(N^2) wake storms.
//  3. Wake eligible idle teammates (matching task Assignee affinity) whenever unblocked tasks open.
//  4. Detect natural quiescence and wake Lead ONCE (`WakeLeadQuiesced`) with all buffered findings
//     and task outcomes, then close cleanly without double synthesis.
func (d *Daemon) processTeamEvents(ctx context.Context) {
	roots, err := d.store.ListActiveTeamRoots(ctx)
	if err != nil || len(roots) == 0 {
		return
	}

	maxTurns := d.maxTeamTurns()

	for _, root := range roots {
		_, _ = d.store.FailUnsatisfiableTasks(ctx, root.ID)

		peers, err := d.store.ListTeamPeers(ctx, root.ID)
		if err != nil {
			continue
		}
		tasks, _ := d.store.ListTeamTasks(ctx, root.ID)
		rootCap := d.maxTurnsForRun(root)
		hasWaveReset := d.store.HasUnreadHumanOrScheduleMail(ctx, root.ID)
		if len(peers) <= 1 && len(tasks) == 0 && !hasWaveReset && !d.store.HasUndeliveredWakeableMailWithCaps(ctx, root.ID, rootCap, maxTurns, false) {
			continue
		}

		peerNames := make(map[string]string, len(peers))
		for _, p := range peers {
			peerNames[p.ID] = peerDisplayName(p)
		}
		rosterText := formatTeamRoster(peers)

		activeTeammates := d.hasActiveTeammates(ctx, root.ID)
		openCnt, inProgCnt, _, _ := d.store.CountTeamTasksByStatus(ctx, root.ID)

		woken := make(map[string]bool)

		// Pass 1: Atomic mailbox pop + idle->pending wake.
		//   - Teammates wake immediately on any wake-worthy (!NoWake) direct or broadcast message.
		//   - Lead ONLY wakes early on urgent messages (human, schedule:, question, blocker, escalation)
		//     while teammates/tasks are still active (or when a fresh human/schedule follow-up opens
		//     a new wave); non-urgent findings buffer into ONE post-quiescence synthesis turn (Pass 3).
		for _, p := range peers {
			peerCap := d.maxTurnsForRun(p)
			if p.Status != store.RunIdle {
				continue
			}
			if p.Depth == 0 && p.Mode == store.RunModeSwarm {
				// Swarm Gateway consumes ONLY human/schedule-origin mail; worker broadcasts,
				// questions and blockers must never wake the Boundary Proxy.
				if !hasWaveReset {
					continue
				}
				delivered, werr := d.store.WakeSwarmGatewayWithHumanMail(ctx, root.ID, peerCap, 95, func(mail []store.Post) string {
					return formatSwarmGatewayHumanPrompt(root.ID, mail, rosterText, peerNames, tasks, peers)
				})
				if werr == nil && delivered > 0 {
					woken[p.ID] = true
					d.publishRunEvent(ctx, "run.updated", root.ProjectID, p.ID, fmt.Sprintf("Human mail woke Swarm Gateway %s (%d unread)", peerDisplayName(p), delivered))
				}
				continue
			}
			if len(p.Turns) >= peerCap && !(p.Depth == 0 && hasWaveReset) {
				continue
			}
			var filter func([]store.Post) bool
			if p.Depth == 0 {
				if !hasWaveReset && !activeTeammates && openCnt == 0 && inProgCnt == 0 && (p.Mode != store.RunModeChief || hasTeammateActivityAfterLeadTurn(peers, p)) {
					// All teammates/tasks settled: let Pass 3 deliver unread mail inside the single
					// `team-quiesced` synthesis turn instead of waking twice (mailbox + team-quiesced).
					continue
				}
				filter = isUrgentLeadMail
			}
			delivered, werr := d.store.WakeIdleRunWithMailFilter(ctx, root.ID, p.ID, peerCap, 95, filter, func(mail []store.Post) string {
				var msgBuf strings.Builder
				msgBuf.WriteString("### Team Roster\n")
				msgBuf.WriteString(rosterText)
				msgBuf.WriteString("\n\n### Incoming Peer Messages\n")
				msgBuf.WriteString(formatIncomingMailSection(mail, peerNames))
				msgBuf.WriteString("\n")
				if len(tasks) > 0 {
					msgBuf.WriteString("\n### Shared Team Tasks\n")
					msgBuf.WriteString(formatTaskBrief(tasks, peerNames))
					msgBuf.WriteString("\n")
				}
				msgBuf.WriteString("\nRespond directly to peers via `ensemble msg send <peer> \"...\"` if you have new evidence or pushback (use `--kind ack` or `--no-wake` for final concessions/acknowledgments so you don't spawn an empty courtesy turn), and claim/complete tasks via `ensemble task`. If nothing further is needed, return to idle.")
				return msgBuf.String()
			})
			if werr == nil && delivered > 0 {
				woken[p.ID] = true
				d.publishRunEvent(ctx, "run.updated", root.ProjectID, p.ID, fmt.Sprintf("Mailbox woke %s (%d unread)", peerDisplayName(p), delivered))
			}
		}

		// Pass 2: Shared self-claim task board auto-wakeup for eligible idle teammates (respecting Assignee).
		// Deficit accounting: if an eligible teammate is ALREADY queued/running/woken, do not redundantly
		// wake another idle teammate to jump ahead of a pending sibling. And if an idle teammate's last turn
		// was already a `task-board` wake with zero task changes since then, do not spin-loop it.
		openTasks, _ := d.store.ListUnblockedOpenTasks(ctx, root.ID)
		if len(openTasks) > 0 {
			var latestTaskEvent time.Time
			for _, t := range tasks {
				if (t.Status == store.TaskOpen || t.Status == store.TaskDone) && t.UpdatedAt.After(latestTaskEvent) {
					latestTaskEvent = t.UpdatedAt
				}
			}

			var inFlightTeammates []store.Run
			var idleTeammates []store.Run
			for _, p := range peers {
				if p.Depth == 0 {
					continue
				}
				if woken[p.ID] || p.Status == store.RunPending || p.Status == store.RunClaimed || p.Status == store.RunRunning || p.Status == store.RunVerifying {
					inFlightTeammates = append(inFlightTeammates, p)
				} else if p.Status == store.RunIdle && len(p.Turns) < d.maxTurnsForRun(p) {
					idleTeammates = append(idleTeammates, p)
				}
			}

			usedFlight := make(map[string]bool)
			usedPeers := make(map[string]bool)
			for _, ot := range openTasks {
				assigneeDead := store.IsAssigneeDead(ot.Assignee, peers)
				coveredByFlight := false
				for _, fp := range inFlightTeammates {
					if !usedFlight[fp.ID] && (store.MatchTaskAssignee(ot.Assignee, fp) || assigneeDead) {
						usedFlight[fp.ID] = true
						coveredByFlight = true
						break
					}
				}
				if coveredByFlight {
					continue
				}

				for _, p := range idleTeammates {
					if usedPeers[p.ID] || (!store.MatchTaskAssignee(ot.Assignee, p) && !assigneeDead) {
						continue
					}
					if lastTurnActor(p) == "task-board" && !latestTaskEvent.After(lastTurnStart(p)) {
						continue
					}
					var eligible []store.TeamTask
					for _, cand := range openTasks {
						if store.MatchTaskAssignee(cand.Assignee, p) || store.IsAssigneeDead(cand.Assignee, peers) {
							eligible = append(eligible, cand)
						}
					}
					var taskBuf strings.Builder
					taskBuf.WriteString("### Team Roster\n")
					taskBuf.WriteString(rosterText)
					taskBuf.WriteString("\n\n### Newly Available Unblocked Tasks\n")
					taskBuf.WriteString(formatTaskBrief(eligible, peerNames))
					taskBuf.WriteString("\n\nClaim a task atomically with `ensemble task claim [task_id]`, execute & verify it, message peers directly if you discover conflicts or unblock others, and mark it done via `ensemble task done <task_id> --result \"...\"`.")
					wakePrio := p.Priority
					if wakePrio <= 0 {
						wakePrio = 50
					}
					if _, werr := d.store.WakeIdleRun(ctx, p.ID, "task-board", taskBuf.String(), wakePrio); werr == nil {
						woken[p.ID] = true
						usedPeers[p.ID] = true
						d.publishRunEvent(ctx, "run.updated", root.ProjectID, p.ID, fmt.Sprintf("Task board woke idle peer %s (%d eligible tasks)", peerDisplayName(p), len(eligible)))
					}
					break
				}
			}
		}

		if len(woken) > 0 {
			continue
		}

		// Pass 3: Re-read root fresh to avoid stale snapshot races with human steers.
		freshRoot, ferr := d.store.GetRun(ctx, root.ID)
		if ferr != nil || freshRoot.Status != store.RunIdle {
			continue
		}
		if d.hasActiveTeammates(ctx, root.ID) {
			continue
		}

		// Leaderless Peer Swarm: equal workers self-organize; the depth-0 Swarm Gateway is
		// woken ONCE on natural quiescence for a structured synthesis (or host summary fallback).
		if freshRoot.Mode == store.RunModeSwarm {
			if d.store.HasUndeliveredWakeableMailWithCaps(ctx, root.ID, 0, maxTurns, true) {
				continue
			}
			openNow, inProgNow, _, _ := d.store.CountTeamTasksByStatus(ctx, root.ID)
			if inProgNow > 0 || d.hasActiveTeammates(ctx, root.ID) {
				continue
			}
			freshPeers, _ := d.store.ListTeamPeers(ctx, root.ID)
			workerCount, _ := swarmWorkerStats(freshPeers)
			hasEligibleWorker := false
			for _, p := range freshPeers {
				if p.Depth > 0 && p.Status == store.RunIdle && len(p.Turns) < d.maxTurnsForRun(p) {
					hasEligibleWorker = true
					break
				}
			}
			if openNow > 0 && hasEligibleWorker {
				continue
			}
			if openNow > 0 && workerCount == 0 {
				// Workerless auto swarm (direct gateway answer): never misjudge as failure in Pass 3.
				continue
			}
			if openNow > 0 {
				revived := false
				for _, p := range freshPeers {
					if p.Depth == 0 || len(p.Turns) >= d.maxTurnsForRun(p) || (p.Status != store.RunFailed && p.Status != store.RunCancelled) {
						continue
					}
					prompt := fmt.Sprintf("Leaderless swarm still has %d open task(s). Claim the remaining tasks via `ensemble task list` / `ensemble task claim`, finish them, and mark them done.", openNow)
					if _, werr := d.store.SteerRunByActor(ctx, p.ID, "task-board", prompt); werr == nil {
						revived = true
						d.publishRunEvent(ctx, "run.updated", root.ProjectID, p.ID, fmt.Sprintf("Revived failed swarm worker %s for %d open task(s)", peerDisplayName(p), openNow))
						break
					}
				}
				if revived {
					continue
				}
				errMsg := fmt.Sprintf("leaderless swarm left %d open task(s) with no eligible worker", openNow)
				_ = d.store.UpdateRunStatus(ctx, root.ID, store.RunFailed, freshRoot.WorktreePath, freshRoot.BranchName, "", errMsg, 0, 0)
				_, _ = d.store.CloseTeam(ctx, root.ID, false)
				d.cleanupTeamEmptyWorktree(ctx, freshRoot)
				d.publishRunEvent(ctx, "run.failed", root.ProjectID, root.ID, errMsg)
				continue
			}
			// A fresh human/schedule follow-up arrived concurrently; let Pass 1 wake the Gateway with it.
			if d.store.HasUnreadHumanOrScheduleMail(ctx, root.ID) {
				continue
			}
			// The Gateway already completed its single synthesis turn (race-safe close path).
			if lastTurnActor(freshRoot) == "team-quiesced" && !hasTeammateActivityAfterLeadTurn(freshPeers, freshRoot) {
				if closed, didClose, cerr := d.store.CloseTeamIfNoUnreadMail(ctx, root.ID, true); cerr == nil && didClose && closed > 0 {
					d.cleanupTeamEmptyWorktree(ctx, freshRoot)
					for _, p := range freshPeers {
						d.publishRunEvent(ctx, "run.done", root.ProjectID, p.ID, fmt.Sprintf("Leaderless swarm %s converged", root.ID))
					}
				}
				continue
			}
			// Post-close human follow-up with all workers already terminal: close directly
			// instead of waking the Gateway for a late duplicate team-quiesced synthesis or overwriting with cap fallback.
			if d.closeSettledSwarmFollowupIfNeeded(ctx, freshRoot, freshPeers) {
				continue
			}
			// Turn-cap safety net: never deadlock if the Gateway consumed all its turns.
			rootCap := d.maxTurnsForRun(freshRoot)
			if len(freshRoot.Turns) >= rootCap {
				d.finalizeSwarmFallback(ctx, root.ProjectID, root.ID, "gateway turn cap reached")
				continue
			}
			// Single quiescence synthesis wake with full roster, task outcomes, board log & worker outputs.
			freshTasks, _ := d.store.ListTeamTasks(ctx, root.ID)
			recentPosts, _ := d.store.ListTeamPosts(ctx, root.ID)
			_, werr := d.store.WakeLeadQuiesced(ctx, root.ID, maxTurns, 90, func(unread []store.Post) string {
				return buildSwarmQuiescencePrompt(freshRoot, freshPeers, freshTasks, recentPosts, unread)
			})
			if werr != nil {
				if errors.Is(werr, store.ErrTeamNotQuiescent) {
					// Transient race (worker woke, task added, or fresh human mail arrived): retry next tick.
					continue
				}
				if cur, gerr := d.store.GetRun(ctx, root.ID); gerr == nil && cur.Status == store.RunIdle {
					d.finalizeSwarmFallback(ctx, root.ProjectID, root.ID, "gateway wake failed: "+werr.Error())
				}
				continue
			}
			d.publishRunEvent(ctx, "run.updated", root.ProjectID, root.ID, "Swarm quiesced; woke gateway "+root.ID+" for single-pass synthesis")
			continue
		}

		// Evaluate turn-cap safety ceiling BEFORE remaining-task continue so capped teams never livelock,
		// while preserving any fresh unread human/schedule follow-up atomically in the close transaction.
		rootMaxTurns := d.maxTurnsForRun(freshRoot)
		if len(freshRoot.Turns) >= rootMaxTurns {
			if closed, didClose, cerr := d.store.CloseTeamIfNoUnreadMail(ctx, root.ID, true); cerr == nil && didClose && closed > 0 {
				d.cleanupTeamEmptyWorktree(ctx, freshRoot)
				for _, p := range peers {
					d.publishRunEvent(ctx, "run.done", root.ProjectID, p.ID, fmt.Sprintf("Team %s reached turn cap and closed", root.ID))
				}
			}
			continue
		}

		openCnt, inProgCnt, _, _ = d.store.CountTeamTasksByStatus(ctx, root.ID)
		if openCnt > 0 || inProgCnt > 0 {
			if len(openTasks) > 0 {
				var latestTaskEvent time.Time
				for _, t := range tasks {
					if (t.Status == store.TaskOpen || t.Status == store.TaskDone) && t.UpdatedAt.After(latestTaskEvent) {
						latestTaskEvent = t.UpdatedAt
					}
				}
				if lastTurnActor(freshRoot) != "task-board" || latestTaskEvent.After(lastTurnStart(freshRoot)) {
					var buf strings.Builder
					buf.WriteString("### Team Roster\n")
					buf.WriteString(rosterText)
					buf.WriteString("\n\n### Remaining Unclaimed Tasks (no eligible idle teammates available)\n")
					buf.WriteString(formatTaskBrief(openTasks, peerNames))
					buf.WriteString("\n\nEither claim/finish these yourself, spawn the assigned teammate, or close the team with `ensemble team close`.")
					if _, werr := d.store.WakeIdleRun(ctx, root.ID, "task-board", buf.String(), 88); werr == nil {
						d.publishRunEvent(ctx, "run.updated", root.ProjectID, root.ID, "Woke lead for remaining tasks")
					}
				}
			}
			continue
		}

		// Wait if any teammate still has wakeable unread mail (teammates obey maxTurns, never rootMaxTurns).
		if d.store.HasUndeliveredWakeableMailWithCaps(ctx, root.ID, rootMaxTurns, maxTurns, true) {
			continue
		}

		// Standing Chief Coordinator: if no teammate ran after Chief's latest turn and Chief has no unread mail,
		// archive any finished idle child teammates and keep Chief quietly standing in idle for the next human request.
		hasFreshWaveMail := d.store.HasUnreadHumanOrScheduleMail(ctx, root.ID)
		if freshRoot.Mode == store.RunModeChief && !hasFreshWaveMail && !hasTeammateActivityAfterLeadTurn(peers, freshRoot) && !d.store.HasUndeliveredWakeableMailWithCaps(ctx, root.ID, rootMaxTurns, maxTurns, false) {
			if closed, cerr := d.store.CloseTeamTeammates(ctx, root.ID); cerr == nil && closed > 0 {
				for _, p := range peers {
					if p.ID != root.ID && p.Status == store.RunIdle {
						d.publishRunEvent(ctx, "run.done", root.ProjectID, p.ID, "Sub-mission completed under Chief")
					}
				}
			}
			continue
		}

		// Entire team is quiescent! If Lead already completed its synthesis turn and has no new wakeable mail,
		// close atomically inside a write transaction so concurrent SteerOrQueueRun mail can never be lost.
		if freshRoot.Mode != store.RunModeChief && !hasFreshWaveMail && lastTurnActor(freshRoot) == "team-quiesced" && !hasTeammateActivityAfterLeadTurn(peers, freshRoot) && !d.store.HasUndeliveredWakeableMailWithCaps(ctx, root.ID, rootMaxTurns, maxTurns, false) {
			if closed, didClose, cerr := d.store.CloseTeamIfNoUnreadMail(ctx, root.ID, false); cerr == nil && didClose && closed > 0 {
				d.cleanupTeamEmptyWorktree(ctx, freshRoot)
				for _, p := range peers {
					d.publishRunEvent(ctx, "run.done", root.ProjectID, p.ID, fmt.Sprintf("Team %s naturally converged and closed", root.ID))
				}
			}
			continue
		}

		// If a fresh human/schedule follow-up arrived between Pass 1 and Pass 3, defer to Pass 1
		// (and WakeLeadQuiesced also preserves waveResetSender inside its write tx as belt-and-suspenders).
		if hasFreshWaveMail {
			continue
		}

		// Wake Lead ONCE (`WakeLeadQuiesced`) consuming all buffered teammate mail + task board summary.
		// Pass `maxTurns` (teammate cap, NOT rootMaxTurns) so capped idle teammates never livelock quiescence.
		recentPosts, _ := d.store.ListTeamPosts(ctx, root.ID)
		if _, werr := d.store.WakeLeadQuiesced(ctx, root.ID, maxTurns, 90, func(unread []store.Post) string {
			var qBuf strings.Builder
			qBuf.WriteString("### Team Roster (all peers quiescent)\n")
			qBuf.WriteString(rosterText)
			if len(tasks) > 0 {
				qBuf.WriteString("\n\n### Shared Task Board Summary\n")
				qBuf.WriteString(formatTaskBrief(tasks, peerNames))
			}
			if len(unread) > 0 {
				qBuf.WriteString("\n\n### Unread Teammate Reports & Mail\n")
				qBuf.WriteString(formatIncomingMailSection(unread, peerNames))
			}
			if len(recentPosts) > 0 {
				qBuf.WriteString("\n\n### Recent Team Debate Log\n")
				start := 0
				if len(recentPosts) > 12 {
					start = len(recentPosts) - 12
				}
				for _, m := range recentPosts[start:] {
					from := peerNames[m.FromRun]
					if from == "" {
						from = m.FromRun
					}
					to := ""
					if m.ToRun == "*" {
						to = " -> ALL"
					} else if m.ToRun != "" {
						if tn, ok := peerNames[m.ToRun]; ok {
							to = " -> " + tn
						} else {
							to = " -> " + m.ToRun
						}
					}
					fmt.Fprintf(&qBuf, "- [#%d %s] %s%s: %s\n", m.Seq, m.Kind, from, to, truncateRunes(m.Body, 360))
				}
			}
			qBuf.WriteString("\n\nAll teammates are now idle and all shared tasks have finished. Synthesize the final verified answer for the user, record any durable decision via `ensemble decide-team` (delegate any remaining file edits or STATE.md updates to a teammate), and close the team (`ensemble team close`).")
			return qBuf.String()
		}); werr == nil {
			d.publishRunEvent(ctx, "run.updated", root.ProjectID, root.ID, "Team quiesced; woke lead "+root.ID+" for single-pass synthesis")
		}
	}
}
