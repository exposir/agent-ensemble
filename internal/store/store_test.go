package store

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestAtomicClaimRespectsDepsAndMaxParallel(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{
		Name:        "demo",
		Path:        t.TempDir(),
		MaxParallel: 2,
		MaxDepth:    2,
	})
	if err != nil {
		t.Fatalf("upsert project: %v", err)
	}

	r1, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Goal: "base-1", Priority: 80})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Goal: "base-2", Priority: 60})
	if err != nil {
		t.Fatal(err)
	}
	r3, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Goal: "base-3", Priority: 40})
	if err != nil {
		t.Fatal(err)
	}
	rDep, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Goal: "after-1", Priority: 99, DependsOn: []string{r1.ID}})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	claimed := make(chan string, 10)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := st.ClaimNextRun(ctx, NewID("slot"))
			if err != nil {
				t.Errorf("claim err: %v", err)
				return
			}
			if got != nil {
				claimed <- got.ID
			}
		}()
	}
	wg.Wait()
	close(claimed)

	seen := map[string]bool{}
	for id := range claimed {
		if seen[id] {
			t.Fatalf("double claimed run %s", id)
		}
		if id == rDep.ID {
			t.Fatalf("claimed dependent run %s before dependency finished", rDep.ID)
		}
		seen[id] = true
	}
	if len(seen) != 2 || !seen[r1.ID] || !seen[r2.ID] {
		t.Fatalf("expected top-2 ready runs %s & %s, got %v", r1.ID, r2.ID, seen)
	}

	if err := st.UpdateRunStatus(ctx, r1.ID, RunDone, "", "", "ok", "", 0, 10); err != nil {
		t.Fatal(err)
	}
	next, err := st.ClaimNextRun(ctx, "slot-next")
	if err != nil || next == nil || next.ID != rDep.ID {
		t.Fatalf("expected dependent run %s next (not %s), got %v err=%v", rDep.ID, r3.ID, next, err)
	}
}

func TestNativeStateFileAndLiveMeter(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{Name: "alpha", Path: t.TempDir(), MaxParallel: 3, MaxDepth: 2, MaxBudgetUSD: 15})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(st.StateFilePath(proj.Name))
	if err != nil || !strings.Contains(string(b), "# alpha") {
		t.Fatalf("expected native STATE.md created automatically, err=%v", err)
	}

	r, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 1, Goal: "audit"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimNextRun(ctx, "slot1"); err != nil {
		t.Fatal(err)
	}
	_ = st.AddProjectSpend(ctx, proj.ID, 1.25)

	m, err := st.GetMeter(ctx, proj.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Depth != 1 || m.MaxDepth != 2 || m.ActiveRuns != 1 || m.BudgetUsedUSD != 1.25 {
		t.Fatalf("unexpected meter: %+v", m)
	}
}

func TestApprovalPausesAndResumesRun(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{Name: "beta", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	r, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Goal: "ship", Status: RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	apr, err := st.CreateApproval(ctx, Approval{
		ProjectID:   proj.ID,
		RunID:       r.ID,
		Category:    "external_write",
		Title:       "Push branch to origin",
		ExecCmd:     "echo pushed",
		Recommended: "A",
	})
	if err != nil {
		t.Fatal(err)
	}

	gotWaiting, _ := st.GetRun(ctx, r.ID)
	if gotWaiting.Status != RunWaitingApproval {
		t.Fatalf("expected run waiting_approval, got %s", gotWaiting.Status)
	}

	if _, err := st.DecideApproval(ctx, apr.ID, ApprovalApproved, "A", "ok", "pushed"); err != nil {
		t.Fatal(err)
	}
	gotResumed, _ := st.GetRun(ctx, r.ID)
	if gotResumed.Status != RunPending || gotResumed.Priority < 90 || gotResumed.ClaimedBy != "" {
		t.Fatalf("expected run resumed onto schedulable pending path, got %s prio=%d claimed=%q", gotResumed.Status, gotResumed.Priority, gotResumed.ClaimedBy)
	}
	posts, _ := st.ListPosts(ctx, proj.ID, "approvals", "", "Push branch", 0, 10)
	if len(posts) != 1 {
		t.Fatalf("expected 1 audit post on board, got %d", len(posts))
	}
}

func TestBoardGrepAndSchedules(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{Name: "gamma", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.PostMessage(ctx, Post{ProjectID: proj.ID, Channel: "gamma", Tag: "finding", Ref: "a.go:10", Body: "Found cache race"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.PostMessage(ctx, Post{ProjectID: proj.ID, Channel: "gamma", Tag: "note", Body: "Unrelated note"})
	if err != nil {
		t.Fatal(err)
	}
	hits, err := st.ListPosts(ctx, proj.ID, "", "", "cache race", 0, 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("expected 1 grep hit, got %d err=%v", len(hits), err)
	}

	sc, err := st.CreateSchedule(ctx, Schedule{
		ProjectID:   proj.ID,
		Name:        "nightly",
		IntervalSec: 3600,
		Goal:        "scan health",
		NextRunAt:   time.Now().UTC().Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	due, err := st.PopDueSchedules(ctx, time.Now().UTC())
	if err != nil || len(due) != 1 || due[0].ID != sc.ID {
		t.Fatalf("expected 1 due schedule, got %v err=%v", due, err)
	}
}

func TestSteerRunPreservesWorktreeAndBumpsPriority(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{Name: "steerproj", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	r, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Goal: "initial goal", WorktreePath: "/tmp/wt/run_x", BranchName: "ensemble/run_x", Status: RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	// Steering a non-terminal run must fail cleanly so two workers never race on one worktree.
	if _, err := st.SteerRun(ctx, r.ID, "premature steer"); err == nil {
		t.Fatal("expected error steering an active non-terminal run")
	}

	// Finish turn 1 (simulate Verifying -> Done to confirm duration is not double-counted).
	if err := st.UpdateRunMetrics(ctx, r.ID, RunVerifying, "/tmp/wt/run_x", "ensemble/run_x", "turn1 output", "", 0.25, 1000, 200, 400); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateRunStatus(ctx, r.ID, RunDone, "/tmp/wt/run_x", "ensemble/run_x", "turn1 output", "", 0, 400); err != nil {
		t.Fatal(err)
	}

	steered, err := st.SteerRun(ctx, r.ID, "follow-up fix")
	if err != nil {
		t.Fatal(err)
	}
	if steered.Status != RunPending || steered.Priority != 90 || steered.Goal != "initial goal" || steered.WorktreePath != "/tmp/wt/run_x" {
		t.Fatalf("unexpected steered run (expected immutable goal): %+v", steered)
	}
	if len(steered.Turns) != 2 || steered.Turns[0].Prompt != "initial goal" || steered.Turns[0].Output != "turn1 output" || steered.Turns[1].Prompt != "follow-up fix" {
		t.Fatalf("expected 2 preserved turns, got %+v", steered.Turns)
	}

	// Complete turn 2 and verify cumulative metrics + turn history.
	if err := st.UpdateRunMetrics(ctx, r.ID, RunDone, "/tmp/wt/run_x", "ensemble/run_x", "turn2 output", "", 0.15, 500, 100, 300); err != nil {
		t.Fatal(err)
	}
	final, err := st.GetRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.DurationMS != 700 || final.InputTokens != 1500 || final.OutputTokens != 300 {
		t.Fatalf("expected accumulated duration=700ms tokens=1500/300, got dur=%d in=%d out=%d", final.DurationMS, final.InputTokens, final.OutputTokens)
	}
	if len(final.Turns) != 2 || final.Turns[0].Output != "turn1 output" || final.Turns[1].Output != "turn2 output" {
		t.Fatalf("expected both turn outputs intact, got %+v", final.Turns)
	}

	// Cancellation must not be overwritten by a late worker failure report.
	rCancel, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Goal: "long task", Status: RunCancelled, LastError: "cancelled by human"})
	_ = st.UpdateRunMetrics(ctx, rCancel.ID, RunFailed, "", "", "partial", "signal: killed", 0.05, 100, 20, 150)
	gotCancel, _ := st.GetRun(ctx, rCancel.ID)
	if gotCancel.Status != RunCancelled || gotCancel.LastError != "cancelled by human" {
		t.Fatalf("expected cancelled status preserved, got status=%s err=%q", gotCancel.Status, gotCancel.LastError)
	}
}

func TestLegacyDatabaseSeamlessMigration(t *testing.T) {
	dir := t.TempDir()
	dbPath := dir + "/ensemble.db"
	st1, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an older schema table without root_run_id/to_run/kind or mode/turns_json by dropping & recreating minimal tables.
	_, err = st1.db.Exec(`
		DROP TABLE posts;
		CREATE TABLE posts (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id TEXT NOT NULL DEFAULT '',
			channel TEXT NOT NULL DEFAULT 'global',
			from_run TEXT NOT NULL DEFAULT 'human',
			tag TEXT NOT NULL DEFAULT '',
			ref TEXT NOT NULL DEFAULT '',
			body TEXT NOT NULL,
			created_at TEXT NOT NULL
		);
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = st1.Close()

	// Re-opening existing DB must migrate columns cleanly before creating indexes on new columns.
	st2, err := Open(dir)
	if err != nil {
		t.Fatalf("upgrade migration failed on %s: %v", dbPath, err)
	}
	defer st2.Close()
	if _, err := st2.PostMessage(context.Background(), Post{RootRunID: "run_1", Kind: "decision", Body: "migrated ok"}); err != nil {
		t.Fatalf("post after migration failed: %v", err)
	}
}

func TestIdleDependencyFailedPropagationStarvationAndAssigneeAffinity(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{
		Name:        "sched",
		Path:        t.TempDir(),
		MaxParallel: 4,
		MaxDepth:    3,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 40 high-priority blocked runs must NOT starve a runnable priority-50 run (no LIMIT 32 starvation).
	blocker, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Goal: "long-running", Status: RunRunning})
	for i := 0; i < 40; i++ {
		_, _ = st.CreateRun(ctx, Run{
			ProjectID: proj.ID,
			Goal:      "blocked-high-prio",
			Priority:  99,
			DependsOn: []string{blocker.ID},
		})
	}
	runnable, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Goal: "runnable-50", Priority: 50})
	claimed, err := st.ClaimNextRun(ctx, "slot-starve-check")
	if err != nil || claimed == nil || claimed.ID != runnable.ID {
		t.Fatalf("expected runnable run %s not starved by 40 blocked runs, got %+v err=%v", runnable.ID, claimed, err)
	}
	_ = st.UpdateRunStatus(ctx, runnable.ID, RunDone, "", "", "ok", "", 0, 1)

	// 2. Persistent teammate entering 'idle' satisfies DependsOn (eliminating verifier deadlock).
	collector, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 1, Label: "cli-runtimes", Goal: "collect", Status: RunIdle})
	verifierRun, _ := st.CreateRun(ctx, Run{
		ProjectID: proj.ID,
		Depth:     1,
		Label:     "verifier",
		Goal:      "verify",
		Priority:  80,
		DependsOn: []string{collector.ID},
	})

	// 3. Failed dependency immediately fails downstream pending run instead of hanging in pending forever.
	failedUpstream, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Goal: "boom", Status: RunFailed, LastError: "upstream crash"})
	doomedDownstream, _ := st.CreateRun(ctx, Run{
		ProjectID: proj.ID,
		Goal:      "depends-on-failed",
		Priority:  95,
		DependsOn: []string{failedUpstream.ID},
	})

	gotVerifier, err := st.ClaimNextRun(ctx, "slot-verifier")
	if err != nil || gotVerifier == nil || gotVerifier.ID != verifierRun.ID {
		t.Fatalf("expected idle dependency to unblock verifier %s, got %+v err=%v", verifierRun.ID, gotVerifier, err)
	}
	gotDoomed, _ := st.GetRun(ctx, doomedDownstream.ID)
	if gotDoomed.Status != RunFailed || !strings.Contains(gotDoomed.LastError, "blocked by dependency") {
		t.Fatalf("expected doomed downstream run immediately marked failed, got status=%s err=%q", gotDoomed.Status, gotDoomed.LastError)
	}

	// 4. TeamTask Assignee affinity: collector cannot steal verifier's task.
	vTask, err := st.CreateTeamTask(ctx, TeamTask{
		RootRunID: "run_team1",
		ProjectID: proj.ID,
		Title:     "Adversarial cross-verification",
		Assignee:  "verifier",
		CreatedBy: "run_team1",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Wildcard claim by collector returns nil (skips verifier's task).
	if stolen, err := st.ClaimTeamTask(ctx, "run_team1", collector.ID, ""); err != nil || stolen != nil {
		t.Fatalf("collector must not steal verifier-assigned task via wildcard claim, got %+v err=%v", stolen, err)
	}
	// Explicit claim by collector returns clear assignment error.
	if _, err := st.ClaimTeamTask(ctx, "run_team1", collector.ID, vTask.ID); err == nil {
		t.Fatal("expected error when collector explicitly claims verifier-assigned task")
	}
	// Verifier claims its assigned task cleanly.
	if owned, err := st.ClaimTeamTask(ctx, "run_team1", verifierRun.ID, ""); err != nil || owned == nil || owned.ID != vTask.ID {
		t.Fatalf("expected verifier to claim assigned task %s, got %+v err=%v", vTask.ID, owned, err)
	}
}

func TestP2P3TransactionalQuiescenceBroadcastPopAndWorktreePathClear(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{
		Name:        "p3store",
		Path:        t.TempDir(),
		MaxParallel: 4,
		MaxDepth:    3,
	})
	if err != nil {
		t.Fatal(err)
	}

	root, _ := st.CreateRun(ctx, Run{
		ProjectID:    proj.ID,
		Mode:         RunModeTeam,
		Label:        "lead",
		Goal:         "audit invariants",
		WorktreePath: "/tmp/wt/shared_team",
		Status:       RunIdle,
	})
	peer1, _ := st.CreateRun(ctx, Run{
		ProjectID:    proj.ID,
		ParentRunID:  root.ID,
		Depth:        1,
		Label:        "Backend-Dev",
		Goal:         "b1",
		WorktreePath: "/tmp/wt/shared_team",
		Status:       RunPending,
	})
	peer2, _ := st.CreateRun(ctx, Run{
		ProjectID:    proj.ID,
		ParentRunID:  root.ID,
		Depth:        1,
		Label:        "Verifier",
		Goal:         "v1",
		WorktreePath: "/tmp/wt/isolated_other",
		Status:       RunIdle,
	})

	// 1. ResolveTeamPeer resolves "lead", "root", exact ID, and case-insensitive label; rejects unknown peer.
	if got, err := st.ResolveTeamPeer(ctx, root.ID, "LEAD"); err != nil || got.ID != root.ID {
		t.Fatalf("expected LEAD -> %s, got %+v err=%v", root.ID, got, err)
	}
	if got, err := st.ResolveTeamPeer(ctx, root.ID, "backend-dev"); err != nil || got.ID != peer1.ID {
		t.Fatalf("expected case-insensitive label match %s, got %+v err=%v", peer1.ID, got, err)
	}
	if _, err := st.ResolveTeamPeer(ctx, root.ID, "nonexistent-peer"); err == nil {
		t.Fatal("expected error resolving unknown peer")
	}

	// 2. WakeLeadQuiesced transactional guard 1: must reject while peer1 is still pending!
	if _, err := st.WakeLeadQuiesced(ctx, root.ID, 10, 90, func([]Post) string { return "synth" }); err == nil {
		t.Fatal("WakeLeadQuiesced must refuse while peer1 is pending")
	}

	// Transition peer1 -> idle, but add an open task -> transactional guard 2 must reject!
	_ = st.UpdateRunStatus(ctx, peer1.ID, RunIdle, "/tmp/wt/shared_team", "", "ok", "", 0, 10)
	tk, _ := st.CreateTeamTask(ctx, TeamTask{RootRunID: root.ID, ProjectID: proj.ID, Title: "open task", CreatedBy: root.ID})
	if _, err := st.WakeLeadQuiesced(ctx, root.ID, 10, 90, func([]Post) string { return "synth" }); err == nil {
		t.Fatal("WakeLeadQuiesced must refuse while open task exists")
	}
	_, _ = st.CompleteTeamTask(ctx, tk.ID, TaskDone, "done")

	// 3. Broadcast (`ToRun="*"`) wakes/delivers to peer2 & root (never back to sender peer1) -> guard 3 rejects until peer2 pops mail!
	_, _ = st.PostMessage(ctx, Post{
		ProjectID: proj.ID,
		RootRunID: root.ID,
		Channel:   "team:" + root.ID,
		FromRun:   peer1.ID,
		ToRun:     "*",
		Kind:      "finding",
		Body:      "Broadcast finding to team",
	})
	if _, err := st.WakeLeadQuiesced(ctx, root.ID, 10, 90, func([]Post) string { return "synth" }); err == nil {
		t.Fatal("WakeLeadQuiesced must refuse while peer2 still has undelivered wakeable broadcast mail")
	}
	if senderUnread, _ := st.PopUndeliveredMail(ctx, root.ID, peer1.ID); len(senderUnread) != 0 {
		t.Fatalf("sender must never receive own broadcast, got %d", len(senderUnread))
	}
	if p2Unread, err := st.PopUndeliveredMail(ctx, root.ID, peer2.ID); err != nil || len(p2Unread) != 1 {
		t.Fatalf("expected peer2 to pop 1 broadcast post, got %d err=%v", len(p2Unread), err)
	}

	// 4. Passive `ack` / `fyi` mail auto-sets NoWake=true and must NOT block WakeLeadQuiesced!
	ackPost, err := st.PostMessage(ctx, Post{
		ProjectID: proj.ID,
		RootRunID: root.ID,
		Channel:   "team:" + root.ID,
		FromRun:   peer2.ID,
		ToRun:     peer1.ID,
		Kind:      "ack",
		Body:      "LGTM courtesy ack",
	})
	if err != nil || !ackPost.NoWake {
		t.Fatalf("expected kind=ack to auto-set NoWake=true, got %+v err=%v", ackPost, err)
	}

	wokenLead, err := st.WakeLeadQuiesced(ctx, root.ID, 10, 90, func(unread []Post) string {
		return "SYNTH:" + unread[0].Body
	})
	if err != nil || wokenLead.Status != RunPending || len(wokenLead.Turns) != 2 || !strings.Contains(wokenLead.Turns[1].Prompt, "Broadcast finding to team") {
		t.Fatalf("expected WakeLeadQuiesced to succeed and consume Lead unread mail, got %+v err=%v", wokenLead, err)
	}

	// 5. ResolveRunWorktree resolves shared swarm worktree for a virtual 0-Lead root without its own worktree path.
	swarmRoot, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeSwarm, Label: "swarm", Goal: "fix bugs"})
	if err != nil {
		t.Fatal(err)
	}
	swarmIso, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, ParentRunID: swarmRoot.ID, Depth: 1, Mode: RunModeSwarm, Label: "iso", Goal: "side"})
	swarmPeer, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, ParentRunID: swarmRoot.ID, Depth: 1, Mode: RunModeSwarm, Label: "peer-1", Goal: "main"})
	_ = st.UpdateRunMetrics(ctx, swarmIso.ID, RunDone, "/tmp/wt/iso_branch", "ensemble/"+swarmIso.ID, "ok", "", 0, 0, 0, 5)
	_ = st.UpdateRunMetrics(ctx, swarmPeer.ID, RunDone, "/tmp/wt/"+swarmRoot.ID, "ensemble/"+swarmRoot.ID, "ok", "", 0, 0, 0, 5)
	if gotWD, gotBr := st.ResolveRunWorktree(ctx, swarmRoot); gotWD != "/tmp/wt/"+swarmRoot.ID || gotBr != "ensemble/"+swarmRoot.ID {
		t.Fatalf("ResolveRunWorktree(swarmRoot) = (%q, %q), want shared team worktree", gotWD, gotBr)
	}

	// 5b. ClearWorktreeByPath clears all siblings sharing `/tmp/wt/shared_team` while leaving `/tmp/wt/isolated_other` intact.
	if err := st.ClearWorktreeByPath(ctx, "/tmp/wt/shared_team"); err != nil {
		t.Fatal(err)
	}
	rRoot, _ := st.GetRun(ctx, root.ID)
	rP1, _ := st.GetRun(ctx, peer1.ID)
	rP2, _ := st.GetRun(ctx, peer2.ID)
	if rRoot.WorktreePath != "" || rP1.WorktreePath != "" || rP2.WorktreePath != "/tmp/wt/isolated_other" {
		t.Fatalf("unexpected worktree paths after ClearWorktreeByPath: root=%q p1=%q p2=%q", rRoot.WorktreePath, rP1.WorktreePath, rP2.WorktreePath)
	}

	// 6. Explicit CloseTeam (`RunDone`) is never overwritten by a killed worker's late `context canceled` report.
	_, _ = st.CloseTeam(ctx, root.ID, true)
	_ = st.UpdateRunMetrics(ctx, peer1.ID, RunFailed, "", "", "", "context canceled", 0.01, 10, 5, 25)
	gotP1After, _ := st.GetRun(ctx, peer1.ID)
	if gotP1After.Status != RunDone {
		t.Fatalf("expected closed peer1 status RunDone preserved against late cancel report, got %s", gotP1After.Status)
	}

	// 7. Disabled schedule must NOT pop in PopDueSchedules.
	sc, _ := st.CreateSchedule(ctx, Schedule{
		ProjectID:   proj.ID,
		Name:        "disabled-check",
		IntervalSec: 60,
		Goal:        "noop",
		NextRunAt:   time.Now().UTC().Add(-time.Minute),
	})
	_ = st.SetScheduleEnabled(ctx, sc.ID, false)
	if due, err := st.PopDueSchedules(ctx, time.Now().UTC()); err != nil || len(due) != 0 {
		t.Fatalf("disabled schedule must not pop, got %+v err=%v", due, err)
	}
}

func TestRateLimitCooldownExclusionTerminalRequeueGuardAndRetryFailedMatrix(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{
		Name:        "retry-matrix",
		Path:        t.TempDir(),
		MaxParallel: 4,
		MaxDepth:    3,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. ClaimNextRunExcluding skips cooling high-priority run without mutating it, claims lower-priority ready run,
	//    and claims the high-priority run as soon as its cooldown expires.
	coolingHi, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Label: "hi-cooling", Goal: "hi", Priority: 99})
	readyLo, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Label: "lo-ready", Goal: "lo", Priority: 40})

	claimed1, err := st.ClaimNextRunExcluding(ctx, "slot-1", []string{coolingHi.ID})
	if err != nil || claimed1 == nil || claimed1.ID != readyLo.ID {
		t.Fatalf("expected ClaimNextRunExcluding to skip cooling run %s and claim %s, got %+v err=%v", coolingHi.ID, readyLo.ID, claimed1, err)
	}
	// When only coolingHi remains pending and is still excluded, returns (nil, nil).
	if none, err := st.ClaimNextRunExcluding(ctx, "slot-2", []string{coolingHi.ID}); err != nil || none != nil {
		t.Fatalf("expected nil claim while sole pending run is cooling, got %+v err=%v", none, err)
	}
	// Once cooldown clears, coolingHi is claimed immediately.
	claimed2, err := st.ClaimNextRunExcluding(ctx, "slot-2", nil)
	if err != nil || claimed2 == nil || claimed2.ID != coolingHi.ID {
		t.Fatalf("expected coolingHi %s claimed after cooldown, got %+v err=%v", coolingHi.ID, claimed2, err)
	}

	// 2. RequeueRateLimitedRun preserves worktree/branch/Turn #1, accumulates token & cost metrics,
	//    and strictly refuses to resurrect a run that was concurrently cancelled or marked done!
	_ = st.UpdateRunStatus(ctx, coolingHi.ID, RunRunning, "/tmp/wt/hi", "ensemble/hi", "", "", 0, 0)
	requeued, err := st.RequeueRateLimitedRun(ctx, coolingHi.ID, "/tmp/wt/hi", "ensemble/hi", "[429 backoff 2s]", 0.05, 1200, 300, 450)
	if err != nil || !requeued {
		t.Fatalf("expected RequeueRateLimitedRun=true on running run, got %v err=%v", requeued, err)
	}
	afterReq, _ := st.GetRun(ctx, coolingHi.ID)
	if afterReq.Status != RunPending || afterReq.ClaimedBy != "" || afterReq.WorktreePath != "/tmp/wt/hi" || afterReq.BranchName != "ensemble/hi" {
		t.Fatalf("unexpected run state after RequeueRateLimitedRun: %+v", afterReq)
	}
	if len(afterReq.Turns) != 1 || afterReq.CostUSD != 0.05 || afterReq.InputTokens != 1200 || afterReq.OutputTokens != 300 || afterReq.DurationMS != 450 {
		t.Fatalf("expected Turn #1 preserved and metrics accumulated, got turns=%d cost=%v in=%d out=%d dur=%d",
			len(afterReq.Turns), afterReq.CostUSD, afterReq.InputTokens, afterReq.OutputTokens, afterReq.DurationMS)
	}

	// Concurrently cancel coolingHi -> RequeueRateLimitedRun MUST return false and keep RunCancelled!
	_ = st.UpdateRunStatus(ctx, coolingHi.ID, RunCancelled, "", "", "", "cancelled by human", 0, 0)
	if resurrected, err := st.RequeueRateLimitedRun(ctx, coolingHi.ID, "/tmp/wt/hi", "ensemble/hi", "[late 429]", 0.01, 10, 10, 20); err != nil || resurrected {
		t.Fatalf("RequeueRateLimitedRun must NEVER resurrect a cancelled run! got resurrected=%v err=%v", resurrected, err)
	}
	_ = st.UpdateRunStatus(ctx, readyLo.ID, RunDone, "", "", "ok", "", 0, 10)

	// 3. RetryFailedTeamRuns matrix:
	//    - Team with:
	//        * doneShard (RunDone) -> untouched
	//        * cancelledShard (RunCancelled) -> untouched (human cancellation is respected!)
	//        * crashedShard (RunFailed after running) -> steered to Turn #2
	//        * blockedDownstream (RunFailed via "blocked by dependency ...", never ran Turn #1) -> re-armed on Turn #1!
	//        * task1 (TaskFailed) + task2 (blocked_by=[task1], cascaded to TaskFailed) -> BOTH reopened to TaskOpen!
	//    - Invoked by passing a CHILD run ID (`crashedShard.ID`) to verify automatic root resolution.
	teamRoot, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Mode: RunModeTeam, Label: "lead", Goal: "audit all", Status: RunDone})
	doneShard, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, ParentRunID: teamRoot.ID, Depth: 1, Label: "done-shard", Goal: "g1", Status: RunDone})
	cancelledShard, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, ParentRunID: teamRoot.ID, Depth: 1, Label: "cancelled-shard", Goal: "g2", Status: RunCancelled, LastError: "cancelled by human"})
	crashedShard, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, ParentRunID: teamRoot.ID, Depth: 1, Label: "crashed-shard", Goal: "g3", Status: RunRunning})
	_ = st.UpdateRunStatus(ctx, crashedShard.ID, RunFailed, "/tmp/wt/crashed", "ensemble/crashed", "partial log", "exit status 1", 0.02, 50)

	blockedDownstream, _ := st.CreateRun(ctx, Run{
		ProjectID:   proj.ID,
		ParentRunID: teamRoot.ID,
		Depth:       1,
		Label:       "downstream-verifier",
		Goal:        "verify g3 output",
		DependsOn:   []string{crashedShard.ID},
	})
	// ClaimNextRun transitions blockedDownstream -> RunFailed ("blocked by dependency ...") without executing Turn #1.
	_, _ = st.ClaimNextRun(ctx, "slot-prop")
	gotBlockedBefore, _ := st.GetRun(ctx, blockedDownstream.ID)
	if gotBlockedBefore.Status != RunFailed || !strings.HasPrefix(gotBlockedBefore.LastError, "blocked by ") {
		t.Fatalf("expected blockedDownstream marked failed by dependency propagation, got %+v", gotBlockedBefore)
	}

	t1, _ := st.CreateTeamTask(ctx, TeamTask{RootRunID: teamRoot.ID, ProjectID: proj.ID, Title: "Produce g3", Status: TaskFailed, OwnerRunID: crashedShard.ID, Result: "crashed"})
	t2, _ := st.CreateTeamTask(ctx, TeamTask{RootRunID: teamRoot.ID, ProjectID: proj.ID, Title: "Verify g3", BlockedBy: []string{t1.ID}})
	if cascaded, _ := st.FailUnsatisfiableTasks(ctx, teamRoot.ID); cascaded != 1 {
		t.Fatalf("expected 1 cascaded failed task, got %d", cascaded)
	}

	// Trigger RetryFailedTeamRuns using CHILD ID (crashedShard.ID) and empty prompt (verifying DefaultRetryFailedPrompt).
	retried, err := st.RetryFailedTeamRuns(ctx, crashedShard.ID, "", "")
	if err != nil || len(retried) != 2 {
		t.Fatalf("expected 2 retried shards (crashed + blockedDownstream), got %d (%+v) err=%v", len(retried), retried, err)
	}

	rRoot, _ := st.GetRun(ctx, teamRoot.ID)
	rDone, _ := st.GetRun(ctx, doneShard.ID)
	rCanc, _ := st.GetRun(ctx, cancelledShard.ID)
	rCrash, _ := st.GetRun(ctx, crashedShard.ID)
	rBlock, _ := st.GetRun(ctx, blockedDownstream.ID)

	if rRoot.Status != RunIdle {
		t.Fatalf("expected finished teamRoot reopened to RunIdle, got %s", rRoot.Status)
	}
	if rDone.Status != RunDone || len(rDone.Turns) != 1 {
		t.Fatalf("expected doneShard untouched, got status=%s turns=%d", rDone.Status, len(rDone.Turns))
	}
	if rCanc.Status != RunCancelled || len(rCanc.Turns) != 1 {
		t.Fatalf("expected cancelledShard untouched, got status=%s turns=%d", rCanc.Status, len(rCanc.Turns))
	}
	if rCrash.Status != RunPending || len(rCrash.Turns) != 2 || rCrash.Turns[1].Prompt != DefaultRetryFailedPrompt || rCrash.WorktreePath != "/tmp/wt/crashed" {
		t.Fatalf("expected crashedShard steered to Turn #2 with default prompt & preserved worktree, got %+v", rCrash)
	}
	if rBlock.Status != RunPending || len(rBlock.Turns) != 1 || rBlock.LastError != "" {
		t.Fatalf("expected un-executed blockedDownstream re-armed cleanly on Turn #1, got status=%s turns=%d err=%q", rBlock.Status, len(rBlock.Turns), rBlock.LastError)
	}
	// Verify ClaimNextRun claims crashedShard FIRST and keeps blockedDownstream waiting on DependsOn!
	nextClaim, err := st.ClaimNextRun(ctx, "slot-retry")
	if err != nil || nextClaim == nil || nextClaim.ID != crashedShard.ID {
		t.Fatalf("expected crashedShard claimed while blockedDownstream waits on DependsOn, got %+v err=%v", nextClaim, err)
	}
	if stillWaiting, err := st.ClaimNextRun(ctx, "slot-retry-2"); err != nil || stillWaiting != nil {
		t.Fatalf("expected blockedDownstream to wait until crashedShard finishes, got %+v err=%v", stillWaiting, err)
	}
	_ = st.UpdateRunStatus(ctx, crashedShard.ID, RunIdle, "/tmp/wt/crashed", "ensemble/crashed", "recovered", "", 0, 10)
	unblockedClaim, err := st.ClaimNextRun(ctx, "slot-retry-2")
	if err != nil || unblockedClaim == nil || unblockedClaim.ID != blockedDownstream.ID {
		t.Fatalf("expected blockedDownstream unblocked once crashedShard reached idle, got %+v err=%v", unblockedClaim, err)
	}
	_ = st.UpdateRunStatus(ctx, blockedDownstream.ID, RunDone, "", "", "verified", "", 0, 10)

	// Both t1 and cascaded t2 must be reopened to TaskOpen!
	gotT1, _ := st.GetTeamTask(ctx, t1.ID)
	gotT2, _ := st.GetTeamTask(ctx, t2.ID)
	if gotT1.Status != TaskOpen || gotT1.OwnerRunID != "" || gotT2.Status != TaskOpen {
		t.Fatalf("expected both failed tasks reopened to open, got t1=%+v t2=%+v", gotT1, gotT2)
	}

	// 4. Now that no runs in teamRoot are failed (cancelledShard is cancelled, others idle/done),
	//    RetryFailedTeamRuns MUST reject with clear error and NOT resurrect cancelledShard!
	if _, err := st.RetryFailedTeamRuns(ctx, teamRoot.ID, "human", ""); err == nil {
		t.Fatal("expected error when team has zero failed runs (only idle/done/cancelled)")
	}

	// 5. Solo failed run & Team Lead failed with zero failed children & unknown ID error:
	soloFail, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Mode: RunModeSolo, Goal: "solo job", Status: RunFailed, LastError: "boom"})
	wokenSolo, err := st.RetryFailedTeamRuns(ctx, soloFail.ID, "human", "retry solo")
	if err != nil || len(wokenSolo) != 1 || wokenSolo[0].ID != soloFail.ID || wokenSolo[0].Status != RunPending || len(wokenSolo[0].Turns) != 2 {
		t.Fatalf("expected failed solo run steered to Turn #2, got %+v err=%v", wokenSolo, err)
	}

	leadFailOnly, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Mode: RunModeTeam, Goal: "lead crashed", Status: RunFailed, LastError: "lead oom"})
	_, _ = st.CreateRun(ctx, Run{ProjectID: proj.ID, ParentRunID: leadFailOnly.ID, Depth: 1, Goal: "ok child", Status: RunDone})
	wokenLeadOnly, err := st.RetryFailedTeamRuns(ctx, leadFailOnly.ID, "human", "retry lead")
	if err != nil || len(wokenLeadOnly) != 1 || wokenLeadOnly[0].ID != leadFailOnly.ID || wokenLeadOnly[0].Status != RunPending {
		t.Fatalf("expected failed team Lead (with done child) steered directly, got %+v err=%v", wokenLeadOnly, err)
	}

	if _, err := st.RetryFailedTeamRuns(ctx, "run_nonexistent_xyz", "human", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for nonexistent run, got %v", err)
	}
}

func TestAppendStateDecisionSectionPlacementConcurrencyAndSlidingWindowArchive(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{
		Name: "state-cap-proj",
		Path: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Concurrently write 12 decisions with sliding-window cap = 5.
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			dec := "Decision item #" + string(rune('A'+idx)) + "\nwith multiline normalized"
			if _, err := st.AppendStateDecisionCap(proj, "run_lead", dec, "store.go:1", 5); err != nil {
				t.Errorf("AppendStateDecisionCap(%d) failed: %v", idx, err)
			}
		}(i)
	}
	wg.Wait()

	activeBytes, err := os.ReadFile(st.StateFilePath(proj.Name))
	if err != nil {
		t.Fatal(err)
	}
	archiveBytes, err := os.ReadFile(st.StateArchiveFilePath(proj.Name))
	if err != nil {
		t.Fatalf("expected STATE.archive.md created after overflow: %v", err)
	}
	activeText := string(activeBytes)
	archiveText := string(archiveBytes)

	// Verify headings remain intact and active bullets sit strictly between Verified Facts & Pitfalls!
	decIdx := strings.Index(activeText, "## Verified Facts & Decisions")
	pitIdx := strings.Index(activeText, "## Pitfalls & Open Questions")
	if decIdx < 0 || pitIdx <= decIdx {
		t.Fatalf("expected standard STATE.md section order preserved, got:\n%s", activeText)
	}

	activeCount := 0
	for _, ln := range strings.Split(activeText, "\n") {
		if isDecisionBulletLine(ln) {
			activeCount++
		}
	}
	archiveCount := 0
	for _, ln := range strings.Split(archiveText, "\n") {
		if isDecisionBulletLine(ln) {
			archiveCount++
		}
	}
	if activeCount != 5 || archiveCount != 7 {
		t.Fatalf("expected 5 active + 7 archived = 12 total decisions, got active=%d archive=%d\nACTIVE:\n%s\nARCHIVE:\n%s",
			activeCount, archiveCount, activeText, archiveText)
	}
}

func TestDeadAssigneeAutoReleaseAndStandingChiefDispatch(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{
		Name: "chief-proj",
		Path: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Dead assignee auto-release:
	//    - While verifier1 is alive (running), verifier2 CANNOT steal task assigned to "verifier".
	//    - Once verifier1 transitions to RunFailed, replacement verifier2 CAN claim the task cleanly!
	root, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Mode: RunModeTeam, Label: "lead", Goal: "audit", Status: RunIdle})
	v1, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Label: "verifier", Goal: "v1", Status: RunRunning})
	v2, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Label: "verifier-2", Goal: "v2", Status: RunRunning})
	tk, _ := st.CreateTeamTask(ctx, TeamTask{RootRunID: root.ID, ProjectID: proj.ID, Title: "Cross verify", Assignee: "verifier", CreatedBy: root.ID})

	if _, err := st.ClaimTeamTask(ctx, root.ID, v2.ID, tk.ID); err == nil {
		t.Fatal("verifier-2 must NOT steal task while original verifier is still running")
	}
	_ = st.UpdateRunStatus(ctx, v1.ID, RunFailed, "", "", "", "timeout", 0, 100)
	claimed, err := st.ClaimTeamTask(ctx, root.ID, v2.ID, tk.ID)
	if err != nil || claimed == nil || claimed.OwnerRunID != v2.ID {
		t.Fatalf("expected replacement verifier-2 to claim task after original verifier failed, got %+v err=%v", claimed, err)
	}

	// 2. Standing Project Chief lifecycle: create -> busy mailbox queue -> idle warm steer.
	c1, created, queued, err := st.DispatchToProjectChief(ctx, proj.ID, "First mission", "claude", "group/deepseek1214", SandboxReadonly, "")
	if err != nil || !created || queued || c1.Mode != RunModeChief || c1.Depth != 0 || c1.Status != RunPending {
		t.Fatalf("unexpected initial chief create: run=%+v created=%v queued=%v err=%v", c1, created, queued, err)
	}

	// While Chief is active (pending/running), a second human message queues into its urgent mailbox instead of failing!
	_ = st.UpdateRunStatus(ctx, c1.ID, RunRunning, "", "", "", "", 0, 0)
	c2, created2, queued2, err := st.DispatchToProjectChief(ctx, proj.ID, "Second urgent note while busy", "", "", "", "")
	if err != nil || created2 || !queued2 || c2.ID != c1.ID {
		t.Fatalf("expected busy chief dispatch queued to mailbox, got id=%s created=%v queued=%v err=%v", c2.ID, created2, queued2, err)
	}
	unread, _ := st.PeekUndeliveredMail(ctx, c1.ID, c1.ID)
	if len(unread) != 1 || unread[0].FromRun != "human" || unread[0].NoWake {
		t.Fatalf("expected 1 wakeable human mailbox post queued for busy chief, got %+v", unread)
	}

	// Once Chief enters idle, DispatchToProjectChief warm-steers directly to Turn #2!
	_ = st.UpdateRunStatus(ctx, c1.ID, RunIdle, "", "", "done turn 1", "", 0, 20)
	c3, created3, queued3, err := st.DispatchToProjectChief(ctx, proj.ID, "Third direct follow-up", "", "", "", "go test ./...")
	if err != nil || created3 || queued3 || c3.ID != c1.ID || c3.Status != RunPending || len(c3.Turns) != 2 || c3.VerifyCmd != "go test ./..." {
		t.Fatalf("expected idle chief warm-steered to Turn #2, got run=%+v created=%v queued=%v err=%v", c3, created3, queued3, err)
	}
}
