package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
)

const defaultMaxTeamTurns = 10

func (d *Daemon) maxTeamTurns() int {
	if d.cfg.MaxTeamTurns > 0 {
		return d.cfg.MaxTeamTurns
	}
	return defaultMaxTeamTurns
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

func lastTurnStart(r store.Run) time.Time {
	if n := len(r.Turns); n > 0 {
		return r.Turns[n-1].CreatedAt
	}
	return time.Time{}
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
	for _, m := range unread {
		if m.NoWake {
			continue
		}
		if m.FromRun == "human" {
			return true
		}
		switch strings.ToLower(strings.TrimSpace(m.Kind)) {
		case "question", "blocker", "escalation":
			return true
		}
	}
	return false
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
			d.broker.Publish(Event{
				Type:      "run.done",
				ProjectID: proj.ID,
				RefID:     run.ID,
				Message:   fmt.Sprintf("Completed %s in %s", run.ID, resp.Duration.Round(time.Millisecond)),
			})
		}
		return
	}

	// Case 1: Root run (Depth == 0)
	if run.Depth == 0 {
		if run.Mode != store.RunModeTeam {
			d.markDone(ctx, proj.ID, run.ID, lease, resp)
			return
		}
		peers, _ := d.store.ListTeamPeers(ctx, run.ID)
		openCnt, inProgCnt, doneCnt, failedCnt := d.store.CountTeamTasksByStatus(ctx, run.ID)
		hasMail := d.store.HasUndeliveredTeamMail(ctx, run.ID, d.maxTeamTurns())

		// High-agency fast path: Lead decided no teammates/tasks were needed and solved directly.
		if len(peers) <= 1 && openCnt == 0 && inProgCnt == 0 && doneCnt == 0 && failedCnt == 0 && !hasMail {
			d.markDone(ctx, proj.ID, run.ID, lease, resp)
			return
		}

		// Turn cap safety ceiling.
		if len(latest.Turns) >= d.maxTeamTurns() {
			_, _ = d.store.CloseTeam(ctx, run.ID, false)
			d.markDone(ctx, proj.ID, run.ID, lease, resp)
			return
		}

		// If Lead just completed its post-quiescence synthesis turn without queuing new work, close cleanly.
		if lastTurnActor(latest) == "team-quiesced" && openCnt == 0 && inProgCnt == 0 && !hasMail && !d.hasActiveTeammates(ctx, run.ID) {
			_, _ = d.store.CloseTeam(ctx, run.ID, false)
			d.markDone(ctx, proj.ID, run.ID, lease, resp)
			return
		}

		d.markIdle(ctx, proj.ID, run.ID, lease, resp)
		return
	}

	// Case 2: Teammate run (Depth > 0)
	rootID := d.store.ResolveRootRunID(ctx, run.ID)
	root, rerr := d.store.GetRun(ctx, rootID)
	if rerr != nil || root.Mode != store.RunModeTeam || root.Status.IsTerminal() || len(latest.Turns) >= d.maxTeamTurns() {
		d.markDone(ctx, proj.ID, run.ID, lease, resp)
		return
	}

	d.markIdle(ctx, proj.ID, run.ID, lease, resp)
}

// cleanupFailedRun releases stranded tasks held by a failed/cancelled run and, if the run
// was a team root, closes any idle sibling peers so they do not become permanent zombies.
func (d *Daemon) cleanupFailedRun(ctx context.Context, run store.Run) {
	_, _ = d.store.ReleaseOwnerTasks(ctx, run.ID)
	if run.Depth == 0 && run.Mode == store.RunModeTeam {
		_, _ = d.store.CloseTeam(ctx, run.ID, false)
	}
}

func (d *Daemon) markDone(ctx context.Context, projectID, runID string, lease *sandbox.Lease, resp runner.Response) {
	_ = d.store.UpdateRunMetrics(ctx, runID, store.RunDone, lease.WorkDir, lease.BranchName, resp.Output, "", 0, 0, 0, resp.Duration.Milliseconds())
	d.cleanupEmptyWorktreeIfUnused(ctx, runID, lease)
	d.broker.Publish(Event{
		Type:      "run.done",
		ProjectID: projectID,
		RefID:     runID,
		Message:   fmt.Sprintf("Completed %s in %s", runID, resp.Duration.Round(time.Millisecond)),
	})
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
	d.broker.Publish(Event{
		Type:      "run.updated",
		ProjectID: projectID,
		RefID:     runID,
		Message:   fmt.Sprintf("Peer %s is now idle (listening for mail/tasks)", runID),
	})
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
		if len(peers) <= 1 && len(tasks) == 0 && !d.store.HasUndeliveredTeamMail(ctx, root.ID, maxTurns) {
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
		//   - Lead ONLY wakes early on urgent messages (human, question, blocker, escalation) while
		//     teammates/tasks are still active; non-urgent findings stay buffered in Lead's inbox and
		//     are delivered together in ONE single post-quiescence synthesis turn (Pass 3).
		for _, p := range peers {
			if p.Status != store.RunIdle || len(p.Turns) >= maxTurns {
				continue
			}
			var filter func([]store.Post) bool
			if p.Depth == 0 {
				if !activeTeammates && openCnt == 0 && inProgCnt == 0 {
					// All teammates/tasks settled: let Pass 3 deliver unread mail inside the single
					// `team-quiesced` synthesis turn instead of waking twice (mailbox + team-quiesced).
					continue
				}
				filter = isUrgentLeadMail
			}
			delivered, werr := d.store.WakeIdleRunWithMailFilter(ctx, root.ID, p.ID, maxTurns, 95, filter, func(mail []store.Post) string {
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
				d.broker.Publish(Event{
					Type:      "run.updated",
					ProjectID: root.ProjectID,
					RefID:     p.ID,
					Message:   fmt.Sprintf("Mailbox woke %s (%d unread)", peerDisplayName(p), delivered),
				})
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
				} else if p.Status == store.RunIdle && len(p.Turns) < maxTurns {
					idleTeammates = append(idleTeammates, p)
				}
			}

			usedFlight := make(map[string]bool)
			usedPeers := make(map[string]bool)
			for _, ot := range openTasks {
				coveredByFlight := false
				for _, fp := range inFlightTeammates {
					if !usedFlight[fp.ID] && store.MatchTaskAssignee(ot.Assignee, fp) {
						usedFlight[fp.ID] = true
						coveredByFlight = true
						break
					}
				}
				if coveredByFlight {
					continue
				}

				for _, p := range idleTeammates {
					if usedPeers[p.ID] || !store.MatchTaskAssignee(ot.Assignee, p) {
						continue
					}
					if lastTurnActor(p) == "task-board" && !latestTaskEvent.After(lastTurnStart(p)) {
						continue
					}
					var eligible []store.TeamTask
					for _, cand := range openTasks {
						if store.MatchTaskAssignee(cand.Assignee, p) {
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
						d.broker.Publish(Event{
							Type:      "run.updated",
							ProjectID: root.ProjectID,
							RefID:     p.ID,
							Message:   fmt.Sprintf("Task board woke idle peer %s (%d eligible tasks)", peerDisplayName(p), len(eligible)),
						})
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

		// Evaluate turn-cap safety ceiling BEFORE remaining-task continue so capped teams never livelock.
		if len(freshRoot.Turns) >= maxTurns {
			if closed, cerr := d.store.CloseTeam(ctx, root.ID, false); cerr == nil && closed > 0 {
				d.cleanupTeamEmptyWorktree(ctx, freshRoot)
				d.broker.Publish(Event{
					Type:      "run.done",
					ProjectID: root.ProjectID,
					RefID:     root.ID,
					Message:   fmt.Sprintf("Team %s reached turn cap and closed (%d peers)", root.ID, closed),
				})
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
						d.broker.Publish(Event{Type: "run.updated", ProjectID: root.ProjectID, RefID: root.ID, Message: "Woke lead for remaining tasks"})
					}
				}
			}
			continue
		}

		// Wait if any teammate still has wakeable unread mail.
		if d.store.HasUndeliveredWakeableMail(ctx, root.ID, maxTurns, true) {
			continue
		}

		// Entire team is quiescent! If Lead already completed its synthesis turn and has no new wakeable mail, close cleanly.
		if lastTurnActor(freshRoot) == "team-quiesced" && !d.store.HasUndeliveredWakeableMail(ctx, root.ID, maxTurns, false) {
			if closed, cerr := d.store.CloseTeam(ctx, root.ID, false); cerr == nil && closed > 0 {
				d.cleanupTeamEmptyWorktree(ctx, freshRoot)
				d.broker.Publish(Event{
					Type:      "run.done",
					ProjectID: root.ProjectID,
					RefID:     root.ID,
					Message:   fmt.Sprintf("Team %s naturally converged and closed (%d peers)", root.ID, closed),
				})
			}
			continue
		}

		// Wake Lead ONCE (`WakeLeadQuiesced`) consuming all buffered teammate mail + task board summary.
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
			qBuf.WriteString("\n\nAll teammates are now idle and all shared tasks have finished. Synthesize the final verified answer for the user, record any durable decision (`ensemble decide-team` or `STATE.md`), run final verification if code changed, and close the team (`ensemble team close`).")
			return qBuf.String()
		}); werr == nil {
			d.broker.Publish(Event{
				Type:      "run.updated",
				ProjectID: root.ProjectID,
				RefID:     root.ID,
				Message:   "Team quiesced; woke lead " + root.ID + " for single-pass synthesis",
			})
		}
	}
}
