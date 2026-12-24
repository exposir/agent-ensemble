package store

import (
	"context"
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
	if gotResumed.Status != RunRunning {
		t.Fatalf("expected run resumed to running, got %s", gotResumed.Status)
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

	// 5. ClearWorktreeByPath clears all siblings sharing `/tmp/wt/shared_team` while leaving `/tmp/wt/isolated_other` intact.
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
