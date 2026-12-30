package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestArchiveRunFamilyPreservesUpdatedAtAndDailySpend(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "archive-budget", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	oldRun, err := st.CreateRun(ctx, Run{
		ProjectID: proj.ID, Depth: 0, Mode: RunModeTeam, Goal: "old finished work",
		Status: RunDone, CostUSD: 1.25,
	})
	if err != nil {
		t.Fatal(err)
	}
	oldTime := formatTime(time.Now().UTC().Add(-48 * time.Hour))
	if _, err := st.db.ExecContext(ctx, `UPDATE runs SET created_at=?, updated_at=?, finished_at=? WHERE id=?`, oldTime, oldTime, oldTime, oldRun.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ArchiveRunFamily(ctx, oldRun.ID, true); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetRun(ctx, oldRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ArchivedAt == nil {
		t.Fatal("expected archived_at set")
	}
	if formatTime(got.UpdatedAt) != oldTime {
		t.Fatalf("archive must preserve updated_at: got %s want %s", formatTime(got.UpdatedAt), oldTime)
	}
	if spend, err := st.GetProjectSpendSince(ctx, proj.ID, time.Now().UTC().Add(-24*time.Hour)); err != nil || spend != 0 {
		t.Fatalf("old archived run polluted daily spend: spend=%v err=%v", spend, err)
	}
	if spend, err := st.GetProjectSpendSince(ctx, proj.ID, time.Now().UTC().Add(-72*time.Hour)); err != nil || spend != 1.25 {
		t.Fatalf("old archived run missing from historical spend: spend=%v err=%v", spend, err)
	}
	if _, err := st.ArchiveRunFamily(ctx, oldRun.ID, false); err != nil {
		t.Fatal(err)
	}
	restored, _ := st.GetRun(ctx, oldRun.ID)
	if formatTime(restored.UpdatedAt) != oldTime {
		t.Fatalf("restore must preserve updated_at: got %s want %s", formatTime(restored.UpdatedAt), oldTime)
	}

	todayRun, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeTeam, Goal: "today work", Status: RunDone, CostUSD: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ArchiveRunFamily(ctx, todayRun.ID, true); err != nil {
		t.Fatal(err)
	}
	if spend, err := st.GetProjectSpendSince(ctx, proj.ID, time.Now().UTC().Add(-24*time.Hour)); err != nil || spend != 0.5 {
		t.Fatalf("today archived run must remain in daily spend: spend=%v err=%v", spend, err)
	}
}

func TestListTerminalRunsForGCIncludesArchivedBeyond500(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "gc-archived", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var firstID string
	for i := 0; i < 505; i++ {
		r, ierr := insertRunExec(ctx, tx, Run{
			ProjectID: proj.ID, Depth: 0, Mode: RunModeTeam,
			Goal: "gc candidate", Status: RunDone,
			WorktreePath: "/tmp/wt/gc-" + NewID("x"),
		})
		if ierr != nil {
			_ = tx.Rollback()
			t.Fatal(ierr)
		}
		if i == 0 {
			firstID = r.ID
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ArchiveRunFamily(ctx, firstID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeTeam, Goal: "still active", Status: RunRunning}); err != nil {
		t.Fatal(err)
	}
	runs, err := st.ListTerminalRunsForGC(ctx, proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 505 {
		t.Fatalf("expected all 505 terminal runs without 500 cap, got %d", len(runs))
	}
	foundArchived := false
	for _, r := range runs {
		if r.ID == firstID {
			foundArchived = r.ArchivedAt != nil
		}
	}
	if !foundArchived {
		t.Fatalf("archived terminal run %s missing from GC candidates", firstID)
	}
}

func TestRetryFailedTeamRunsUnarchivesFamily(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "retry-archive", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeTeam, Goal: "team", Status: RunDone})
	if err != nil {
		t.Fatal(err)
	}
	normalChild, err := st.CreateRun(ctx, Run{
		ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: RunModeSolo,
		Goal: "failed shard", Status: RunFailed, LastError: "boom",
		Turns: []RunTurn{{Seq: 1, Prompt: "one", Output: "partial"}, {Seq: 2, Prompt: "two"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	blockedChild, err := st.CreateRun(ctx, Run{
		ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: RunModeSolo,
		Goal: "blocked shard", Status: RunFailed, LastError: "blocked by missing dependency",
	})
	if err != nil {
		t.Fatal(err)
	}
	doneChild, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: RunModeSolo, Goal: "done shard", Status: RunDone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ArchiveRunFamily(ctx, root.ID, true); err != nil {
		t.Fatal(err)
	}
	retried, err := st.RetryFailedTeamRuns(ctx, root.ID, "human", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(retried) != 2 {
		t.Fatalf("expected 2 retried shards, got %d", len(retried))
	}
	for _, id := range []string{root.ID, normalChild.ID, blockedChild.ID, doneChild.ID} {
		r, gerr := st.GetRun(ctx, id)
		if gerr != nil || r.ArchivedAt != nil {
			t.Fatalf("family member %s must be unarchived, archived_at=%v err=%v", id, r.ArchivedAt, gerr)
		}
	}
	for _, id := range []string{normalChild.ID, blockedChild.ID} {
		r, _ := st.GetRun(ctx, id)
		if r.Status != RunPending {
			t.Fatalf("retried shard %s = %s, want pending", id, r.Status)
		}
	}
	gotRoot, _ := st.GetRun(ctx, root.ID)
	if gotRoot.Status != RunIdle {
		t.Fatalf("root should return to idle awaiting retried shards, got %s", gotRoot.Status)
	}

	failedRoot, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeSolo, Goal: "failed root", Status: RunFailed})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ArchiveRunFamily(ctx, failedRoot.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RetryFailedTeamRuns(ctx, failedRoot.ID, "human", "retry root"); err != nil {
		t.Fatal(err)
	}
	gotFailedRoot, _ := st.GetRun(ctx, failedRoot.ID)
	if gotFailedRoot.Status != RunPending || gotFailedRoot.ArchivedAt != nil {
		t.Fatalf("archived failed root retry mismatch: status=%s archived=%v", gotFailedRoot.Status, gotFailedRoot.ArchivedAt)
	}
}

func TestApprovalClaimCASConcurrentAndRecoverWaiting(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "approval-cas", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeTeam, Goal: "needs approval", Status: RunRunning, WorktreePath: "/tmp/wt/apr"})
	if err != nil {
		t.Fatal(err)
	}
	apr, err := st.CreateApproval(ctx, Approval{ProjectID: proj.ID, RunID: run.ID, Title: "Need host", ExecCmd: "echo ok"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimApproval(ctx, apr.ID, ApprovalStatus("bogus"), "x", ""); !errors.Is(err, ErrInvalidApprovalStatus) {
		t.Fatalf("invalid status must be rejected, got %v", err)
	}
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		successes int
		conflicts int
	)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, cerr := st.ClaimApproval(ctx, apr.ID, ApprovalApproved, "A", "yes")
			mu.Lock()
			if cerr == nil {
				successes++
			} else if errors.Is(cerr, ErrApprovalAlreadyDecided) {
				conflicts++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if successes != 1 || conflicts != 1 {
		t.Fatalf("CAS concurrent claim = successes %d conflicts %d, want 1/1", successes, conflicts)
	}
	finalApr, err := st.FinalizeApproval(ctx, apr.ID, "host-output")
	if err != nil || finalApr.ExecOutput != "host-output" {
		t.Fatalf("finalize approval = %+v err=%v", finalApr, err)
	}
	gotRun, _ := st.GetRun(ctx, run.ID)
	if gotRun.Status != RunPending || gotRun.ClaimedBy != "" || gotRun.Priority < 90 {
		t.Fatalf("resumed run mismatch: status=%s claimed=%q prio=%d", gotRun.Status, gotRun.ClaimedBy, gotRun.Priority)
	}

	waitingPending, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeSolo, Goal: "wait pending", Status: RunWaitingApproval})
	if _, err := st.CreateApproval(ctx, Approval{ProjectID: proj.ID, RunID: waitingPending.ID, Title: "pending decision"}); err != nil {
		t.Fatal(err)
	}
	waitingDecided, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeSolo, Goal: "wait decided", Status: RunWaitingApproval})
	decidedApr, err := st.CreateApproval(ctx, Approval{ProjectID: proj.ID, Title: "already decided"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, `UPDATE approvals SET run_id=?, status='approved' WHERE id=?`, waitingDecided.ID, decidedApr.ID); err != nil {
		t.Fatal(err)
	}
	waitingOrphan, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeSolo, Goal: "wait orphan", Status: RunWaitingApproval})

	if _, err := st.RecoverInterruptedRuns(ctx); err != nil {
		t.Fatal(err)
	}
	gotPending, _ := st.GetRun(ctx, waitingPending.ID)
	if gotPending.Status != RunWaitingApproval {
		t.Fatalf("waiting run with pending approval must stay waiting_approval, got %s", gotPending.Status)
	}
	gotDecided, _ := st.GetRun(ctx, waitingDecided.ID)
	if gotDecided.Status != RunPending {
		t.Fatalf("waiting run with decided approval must recover to pending, got %s", gotDecided.Status)
	}
	gotOrphan, _ := st.GetRun(ctx, waitingOrphan.ID)
	if gotOrphan.Status != RunPending {
		t.Fatalf("waiting run without approval must recover to pending, got %s", gotOrphan.Status)
	}
}

func TestClaimApprovalRestoresRunningForLiveClaimedRun(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "live-host-exec", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an actively claimed live daemon run calling `ensemble approve --exec --wait`.
	liveRun, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeSwarm, Goal: "deploy", Status: RunPending})
	if err != nil {
		t.Fatal(err)
	}
	claimedRun, err := st.ClaimNextRun(ctx, "daemon-worker-1")
	if err != nil || claimedRun == nil || claimedRun.ID != liveRun.ID {
		t.Fatalf("ClaimNextRun = %+v err=%v", claimedRun, err)
	}
	if err := st.UpdateRunStatus(ctx, liveRun.ID, RunRunning, "", "", "", "", 0, 0); err != nil {
		t.Fatal(err)
	}

	apr1, err := st.CreateApproval(ctx, Approval{ProjectID: proj.ID, RunID: liveRun.ID, Title: "Deploy v7", ExecCmd: "echo deploying"})
	if err != nil {
		t.Fatal(err)
	}
	apr2, err := st.CreateApproval(ctx, Approval{ProjectID: proj.ID, RunID: liveRun.ID, Title: "Second pending", ExecCmd: "echo second"})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetRun(ctx, liveRun.ID); got.Status != RunWaitingApproval || got.ClaimedBy != "daemon-worker-1" {
		t.Fatalf("expected waiting_approval with claim preserved, got status=%s claimed=%q", got.Status, got.ClaimedBy)
	}

	// Claiming apr1 while apr2 is still pending must keep the run in waiting_approval.
	if _, err := st.ClaimApproval(ctx, apr1.ID, ApprovalApproved, "auto-approved", "ok"); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetRun(ctx, liveRun.ID); got.Status != RunWaitingApproval {
		t.Fatalf("run with another pending approval must stay waiting_approval, got %s", got.Status)
	}

	// Once the final pending approval (apr2) is claimed for host exec, run must immediately flip back to running (0 waiting_runs / 0 pending_approvals).
	if _, err := st.ClaimApproval(ctx, apr2.ID, ApprovalApproved, "auto-approved", "ok"); err != nil {
		t.Fatal(err)
	}
	gotExec, _ := st.GetRun(ctx, liveRun.ID)
	if gotExec.Status != RunRunning || gotExec.ClaimedBy != "daemon-worker-1" {
		t.Fatalf("expected live claimed run restored to running during host exec, got status=%s claimed=%q", gotExec.Status, gotExec.ClaimedBy)
	}
	stats, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.WaitingRuns != 0 || stats.PendingApprovals != 0 || stats.RunningRuns != 1 {
		t.Fatalf("expected waiting=0 pending_apr=0 running=1 during host exec, got %+v", stats)
	}

	// Finalizing the host exec must keep the live claimed run `running` with its claim intact (never resetting to `pending` while turn is alive).
	if _, err := st.FinalizeApproval(ctx, apr2.ID, "deploy ok"); err != nil {
		t.Fatal(err)
	}
	gotFinal, _ := st.GetRun(ctx, liveRun.ID)
	if gotFinal.Status != RunRunning || gotFinal.ClaimedBy != "daemon-worker-1" {
		t.Fatalf("expected live claimed run to stay running after FinalizeApproval, got status=%s claimed=%q", gotFinal.Status, gotFinal.ClaimedBy)
	}
}

func TestSwarmSteerGatewayVsBlackboardSemantics(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "swarm-revive", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, workers, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID, Workers: 3, Tasks: []string{"T1", "T2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateRunStatus(ctx, root.ID, RunDone, "", "", "done", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	_ = st.UpdateRunStatus(ctx, workers[0].ID, RunFailed, "", "", "", "worker failed", 0, 0)
	_ = st.UpdateRunStatus(ctx, workers[1].ID, RunCancelled, "", "", "", "worker cancelled", 0, 0)
	_ = st.UpdateRunStatus(ctx, workers[2].ID, RunDone, "", "", "done", "", 0, 0)
	if _, err := st.ArchiveRunFamily(ctx, root.ID, true); err != nil {
		t.Fatal(err)
	}

	// Default steer wakes ONLY the Gateway root: no task, no broadcast, workers untouched.
	out, queued, err := st.SteerOrQueueRun(ctx, root.ID, "human", "follow up wave")
	if err != nil || queued || out.Status != RunPending || out.Priority != 95 || len(out.Turns) != 2 {
		t.Fatalf("swarm default steer = out=%+v queued=%v err=%v", out, queued, err)
	}
	for _, id := range []string{root.ID, workers[0].ID, workers[1].ID, workers[2].ID} {
		got, _ := st.GetRun(ctx, id)
		if got.ArchivedAt != nil {
			t.Fatalf("member %s still archived after swarm steer", id)
		}
	}
	if got0, _ := st.GetRun(ctx, workers[0].ID); got0.Status != RunFailed {
		t.Fatalf("default steer must not revive failed worker, got %s", got0.Status)
	}
	if got1, _ := st.GetRun(ctx, workers[1].ID); got1.Status != RunCancelled {
		t.Fatalf("default steer must not revive cancelled worker, got %s", got1.Status)
	}
	if got2, _ := st.GetRun(ctx, workers[2].ID); got2.Status != RunDone {
		t.Fatalf("default steer must not reopen done worker, got %s", got2.Status)
	}
	if tasks, _ := st.ListTeamTasks(ctx, root.ID); len(tasks) != 2 {
		t.Fatalf("default steer must not write team_tasks, got %d", len(tasks))
	}
	if posts, _ := st.ListTeamPosts(ctx, root.ID); len(posts) != 0 {
		t.Fatalf("default steer must not broadcast posts, got %d", len(posts))
	}

	// Explicit blackboard delivery with 1 task selectively reopens the hottest cleanly done worker
	// (workers[2]) and suppresses sleeping failed/cancelled workers in delivered_to_json.
	if err := st.UpdateRunStatus(ctx, root.ID, RunDone, "", "", "done", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	reopened, err := st.PostSwarmBlackboard(ctx, root.ID, "human", "follow up wave")
	if err != nil || reopened.Status != RunIdle {
		t.Fatalf("PostSwarmBlackboard = out=%+v err=%v", reopened, err)
	}
	tasks, _ := st.ListTeamTasks(ctx, root.ID)
	posts, _ := st.ListTeamPosts(ctx, root.ID)
	if len(tasks) != 3 || tasks[0].Priority != 90 || len(posts) != 1 || posts[0].ToRun != "*" || posts[0].Ref != tasks[0].ID {
		t.Fatalf("blackboard follow-up mismatch: tasks=%+v posts=%+v", tasks, posts)
	}
	if got2, _ := st.GetRun(ctx, workers[2].ID); got2.Status != RunIdle || got2.LastError != "" || got2.ClaimedBy != "" {
		t.Fatalf("done worker %s should be selectively reopened: status=%s err=%q", workers[2].ID, got2.Status, got2.LastError)
	}
	if got0, _ := st.GetRun(ctx, workers[0].ID); got0.Status != RunFailed {
		t.Fatalf("failed worker %s must stay asleep on 1-task selective wake, got %s", workers[0].ID, got0.Status)
	}
	if got1, _ := st.GetRun(ctx, workers[1].ID); got1.Status != RunCancelled {
		t.Fatalf("cancelled worker %s must stay asleep on 1-task selective wake, got %s", workers[1].ID, got1.Status)
	}
	// Explicit wake_workers=-1 revives ALL remaining terminal workers cleanly.
	if _, _, wokenAll, err := st.PostSwarmFollowupWaveWithOptions(ctx, root.ID, "human", "wake everyone", SwarmFollowupOptions{WakeWorkers: -1}); err != nil || len(wokenAll) != 2 {
		t.Fatalf("explicit wake-all expected 2 remaining terminal workers reopened, got %d err=%v", len(wokenAll), err)
	}
	for _, w := range workers {
		got, _ := st.GetRun(ctx, w.ID)
		if got.Status != RunIdle || got.LastError != "" || got.ClaimedBy != "" {
			t.Fatalf("worker %s not revived to clean idle: status=%s err=%q claimed=%q", w.ID, got.Status, got.LastError, got.ClaimedBy)
		}
	}
}

func TestGetRunFamilyDetail(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "family-detail", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeTeam, Goal: "root", Status: RunDone})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: RunModeSolo, Goal: "child", Status: RunDone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTeamTask(ctx, TeamTask{RootRunID: root.ID, ProjectID: proj.ID, Title: "task"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PostMessage(ctx, Post{ProjectID: proj.ID, RootRunID: root.ID, Channel: "team:" + root.ID, FromRun: root.ID, Body: "post"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ArchiveRunFamily(ctx, root.ID, true); err != nil {
		t.Fatal(err)
	}
	detail, err := st.GetRunFamilyDetail(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Run.ID != child.ID || len(detail.FamilyRuns) != 2 || len(detail.Tasks) != 1 || len(detail.Posts) != 1 {
		t.Fatalf("unexpected family detail: run=%s family=%d tasks=%d posts=%d", detail.Run.ID, len(detail.FamilyRuns), len(detail.Tasks), len(detail.Posts))
	}
	if detail.FamilyRuns[0].ArchivedAt == nil || detail.FamilyRuns[1].ArchivedAt == nil {
		t.Fatalf("archived family detail must still expose runs: %+v", detail.FamilyRuns)
	}
}

func TestListTeamPostsReturnsLatest200InAscendingOrder(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "long-board", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeTeam, Goal: "root", Status: RunDone})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 215; i++ {
		if _, err := st.PostMessage(ctx, Post{
			ProjectID: proj.ID,
			RootRunID: root.ID,
			Channel:   "team:" + root.ID,
			FromRun:   root.ID,
			Body:      fmt.Sprintf("msg-%03d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	posts, err := st.ListTeamPosts(ctx, root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 200 {
		t.Fatalf("len(posts) = %d, want 200", len(posts))
	}
	if posts[0].Body != "msg-016" || posts[len(posts)-1].Body != "msg-215" {
		t.Fatalf("expected latest 200 window msg-016..msg-215, got %s..%s", posts[0].Body, posts[len(posts)-1].Body)
	}
	for i := 1; i < len(posts); i++ {
		if posts[i].Seq <= posts[i-1].Seq {
			t.Fatalf("posts not sorted ascending at %d: %d <= %d", i, posts[i].Seq, posts[i-1].Seq)
		}
	}
}
