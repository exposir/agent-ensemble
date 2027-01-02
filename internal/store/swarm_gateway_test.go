package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCreateSwarmAutoModeVsExplicitDispatch(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "swarm-create", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	autoRoot, autoWorkers, autoTasks, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID,
		Workers:   0,
		Goal:      "- Fix parser\n- Fix lexer",
	})
	if err != nil {
		t.Fatal(err)
	}
	if autoRoot.Depth != 0 || autoRoot.Mode != RunModeSwarm || autoRoot.Status != RunPending {
		t.Fatalf("auto root = depth=%d mode=%s status=%s, want pending swarm root", autoRoot.Depth, autoRoot.Mode, autoRoot.Status)
	}
	if len(autoRoot.Turns) != 1 || autoRoot.Turns[0].Prompt != "- Fix parser\n- Fix lexer" {
		t.Fatalf("auto root turns = %+v, want single goal turn", autoRoot.Turns)
	}
	if len(autoWorkers) != 0 || len(autoTasks) != 0 {
		t.Fatalf("auto mode must defer workers/tasks: workers=%d tasks=%d", len(autoWorkers), len(autoTasks))
	}

	explicitRoot, explicitWorkers, explicitTasks, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID,
		Workers:   3,
		Goal:      "- Task A\n- Task B",
	})
	if err != nil {
		t.Fatal(err)
	}
	if explicitRoot.Status != RunIdle || len(explicitWorkers) != 3 || len(explicitTasks) != 2 {
		t.Fatalf("explicit mode = root:%s workers:%d tasks:%d, want idle + 3 + 2", explicitRoot.Status, len(explicitWorkers), len(explicitTasks))
	}
	for _, w := range explicitWorkers {
		if w.Status != RunPending || w.ParentRunID != explicitRoot.ID || w.Depth != 1 || w.Mode != RunModeSwarm {
			t.Fatalf("unexpected worker: %+v", w)
		}
	}

	_, wMin, _, err := st.CreateSwarm(ctx, SwarmRequest{ProjectID: proj.ID, Workers: 1, Goal: "min"})
	if err != nil || len(wMin) != 2 {
		t.Fatalf("Workers=1 clamp = %d err=%v, want 2", len(wMin), err)
	}
	_, wMax, _, err := st.CreateSwarm(ctx, SwarmRequest{ProjectID: proj.ID, Workers: 99, Goal: "max"})
	if err != nil || len(wMax) != 16 {
		t.Fatalf("Workers=99 clamp = %d err=%v, want 16", len(wMax), err)
	}

	// Auto mode with explicit --task seeds them immediately (even a single explicit task is preserved).
	autoTaskRoot, _, autoSeeded, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID,
		Workers:   0,
		Goal:      "Audit repo",
		Tasks:     []string{"Only single seed"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(autoSeeded) != 1 || autoSeeded[0].Title != "Only single seed" {
		t.Fatalf("auto explicit single task = %+v, want 1 seeded task", autoSeeded)
	}
	launched, launchedTasks, err := st.LaunchSwarmWorkers(ctx, autoTaskRoot.ID, 2, nil)
	if err != nil || len(launched) != 2 || len(launchedTasks) != 0 {
		t.Fatalf("auto deferred launch after pre-seeded task = workers=%d newTasks=%d err=%v", len(launched), len(launchedTasks), err)
	}
	allAutoTasks, _ := st.ListTeamTasks(ctx, autoTaskRoot.ID)
	if len(allAutoTasks) != 1 {
		t.Fatalf("expected single pre-seeded task without duplication, got %d", len(allAutoTasks))
	}
}

func TestLaunchSwarmWorkersOneShotIdempotentAndValidated(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "swarm-launch", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	autoRoot, _, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID,
		Workers:   0,
		Goal:      "- T1\n- T2",
	})
	if err != nil {
		t.Fatal(err)
	}
	workers, tasks, err := st.LaunchSwarmWorkers(ctx, autoRoot.ID, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(workers) != 2 || len(tasks) != 2 {
		t.Fatalf("LaunchSwarmWorkers clamp(0)=2 / seeded tasks = workers:%d tasks:%d", len(workers), len(tasks))
	}
	updatedAutoRoot, _ := st.GetRun(ctx, autoRoot.ID)
	if updatedAutoRoot.Label != "无组长蜂群 (2工蜂 · 自动)" {
		t.Fatalf("auto root label after launch = %q, want %q", updatedAutoRoot.Label, "无组长蜂群 (2工蜂 · 自动)")
	}
	for i, w := range workers {
		if w.Label != fmt.Sprintf("peer-%d", i+1) {
			t.Fatalf("unexpected worker label: %q", w.Label)
		}
		if w.Status != RunPending || w.ParentRunID != autoRoot.ID || w.Mode != RunModeSwarm || w.Depth != 1 {
			t.Fatalf("unexpected worker: %+v", w)
		}
	}

	// Replay is rejected atomically: no extra workers/tasks appear.
	if _, _, err := st.LaunchSwarmWorkers(ctx, autoRoot.ID, 4, []string{"Extra"}); !errors.Is(err, ErrSwarmAlreadyLaunched) {
		t.Fatalf("second LaunchSwarmWorkers err = %v, want ErrSwarmAlreadyLaunched", err)
	}
	peers, _ := st.ListTeamPeers(ctx, autoRoot.ID)
	allTasks, _ := st.ListTeamTasks(ctx, autoRoot.ID)
	if len(peers) != 3 || len(allTasks) != 2 {
		t.Fatalf("replay mutated swarm: peers=%d tasks=%d", len(peers), len(allTasks))
	}

	// Max clamp 16 with explicit --task seeds.
	rootMax, _, _, err := st.CreateSwarm(ctx, SwarmRequest{ProjectID: proj.ID, Workers: 0, Goal: "Big mission"})
	if err != nil {
		t.Fatal(err)
	}
	wMax, tMax, err := st.LaunchSwarmWorkers(ctx, rootMax.ID, 99, []string{"Only task"})
	if err != nil || len(wMax) != 16 || len(tMax) != 1 {
		t.Fatalf("LaunchSwarmWorkers clamp(99) = workers:%d tasks:%d err=%v", len(wMax), len(tMax), err)
	}

	// Non-swarm or non-root callers are rejected.
	solo, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeSolo, Goal: "solo"})
	if _, _, err := st.LaunchSwarmWorkers(ctx, solo.ID, 2, nil); err == nil {
		t.Fatal("expected LaunchSwarmWorkers to reject non-swarm root")
	}
	explicitRoot, _, _, err := st.CreateSwarm(ctx, SwarmRequest{ProjectID: proj.ID, Workers: 2, Goal: "already has workers"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.LaunchSwarmWorkers(ctx, explicitRoot.ID, 2, nil); !errors.Is(err, ErrSwarmAlreadyLaunched) {
		t.Fatalf("explicit swarm relaunch err = %v, want ErrSwarmAlreadyLaunched", err)
	}
	if workers, _, err := st.LaunchSwarmWorkers(ctx, "", 2, nil); err == nil || len(workers) != 0 {
		t.Fatalf("empty root must error, got workers=%d err=%v", len(workers), err)
	}
}

func TestSwarmSteerDefaultNeverTouchesBoardOrWorkersAndBusyQueuesRootMail(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "swarm-steer", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, workers, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID,
		Workers:   2,
		Tasks:     []string{"T1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Make root busy and keep one worker idle/running mix.
	if err := st.UpdateRunStatus(ctx, root.ID, RunRunning, "", "", "", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	_ = st.UpdateRunStatus(ctx, workers[0].ID, RunIdle, "", "", "worker idle", "", 0, 0)
	_ = st.UpdateRunStatus(ctx, workers[1].ID, RunRunning, "", "", "", "", 0, 0)

	out, queued, err := st.SteerOrQueueRun(ctx, root.ID, "human", "What is happening?")
	if err != nil || !queued || out.Status != RunRunning {
		t.Fatalf("busy swarm steer = out:%s queued=%v err=%v, want queued to root mailbox", out.Status, queued, err)
	}
	tasks, _ := st.ListTeamTasks(ctx, root.ID)
	if len(tasks) != 1 {
		t.Fatalf("busy gateway steer must not add tasks, got %d", len(tasks))
	}
	posts, _ := st.ListTeamPosts(ctx, root.ID)
	if len(posts) != 1 || posts[0].ToRun != root.ID || posts[0].FromRun != "human" || posts[0].Kind != "message" || posts[0].Tag != "human" {
		t.Fatalf("expected single urgent mailbox post targeted at root, got %+v", posts)
	}
	if posts[0].ToRun == "*" {
		t.Fatal("busy gateway steer must never broadcast to workers")
	}
	for _, w := range workers {
		got, _ := st.GetRun(ctx, w.ID)
		if w.ID == workers[0].ID && got.Status != RunIdle {
			t.Fatalf("worker0 disturbed: %s", got.Status)
		}
		if w.ID == workers[1].ID && got.Status != RunRunning {
			t.Fatalf("worker1 disturbed: %s", got.Status)
		}
	}

	// When the Gateway becomes idle, Pass-1 style human-mail wake consumes ONLY human mail at priority 95.
	_ = st.UpdateRunStatus(ctx, root.ID, RunIdle, "", "", "idle", "", 0, 0)
	// Worker chatter must never wake the Gateway.
	workerPeer := workers[0]
	_, _ = st.PostMessage(ctx, Post{
		ProjectID: proj.ID, RootRunID: root.ID, Channel: "team:" + root.ID,
		FromRun: workerPeer.ID, ToRun: "*", Kind: "question", Body: "worker broadcast question",
	})
	_, _ = st.PostMessage(ctx, Post{
		ProjectID: proj.ID, RootRunID: root.ID, Channel: "team:" + root.ID,
		FromRun: workerPeer.ID, ToRun: root.ID, Kind: "blocker", Body: "worker direct blocker",
	})
	delivered, err := st.WakeSwarmGatewayWithHumanMail(ctx, root.ID, 10, 95, func(mail []Post) string {
		return "HUMAN:" + mail[0].Body
	})
	if err != nil || delivered != 1 {
		t.Fatalf("WakeSwarmGatewayWithHumanMail delivered=%d err=%v, want 1", delivered, err)
	}
	woken, _ := st.GetRun(ctx, root.ID)
	if woken.Status != RunPending || woken.Priority != 95 || len(woken.Turns) != 2 || woken.Turns[1].Prompt != "HUMAN:What is happening?" || woken.Turns[1].CreatedBy != "human" {
		t.Fatalf("unexpected woken gateway: status=%s prio=%d turns=%+v", woken.Status, woken.Priority, woken.Turns)
	}
	remaining, _ := st.PeekUndeliveredMail(ctx, root.ID, root.ID)
	if len(remaining) != 2 {
		t.Fatalf("worker mail must remain undelivered to gateway, got %+v", remaining)
	}
	for _, m := range remaining {
		if m.FromRun != workerPeer.ID {
			t.Fatalf("human mail should have been consumed, leftover=%+v", m)
		}
	}

	// Worker-only mail never wakes an idle Gateway.
	soloRoot, soloWorkers, _, err := st.CreateSwarm(ctx, SwarmRequest{ProjectID: proj.ID, Workers: 2, Goal: "quiet"})
	if err != nil {
		t.Fatal(err)
	}
	peers, _ := st.ListTeamPeers(ctx, soloRoot.ID)
	var aWorker Run
	for _, p := range peers {
		if p.Depth > 0 {
			aWorker = p
			break
		}
	}
	_, _ = st.PostMessage(ctx, Post{
		ProjectID: proj.ID, RootRunID: soloRoot.ID, Channel: "team:" + soloRoot.ID,
		FromRun: aWorker.ID, ToRun: soloRoot.ID, Kind: "blocker", Body: "worker needs help",
	})
	delivered, err = st.WakeSwarmGatewayWithHumanMail(ctx, soloRoot.ID, 10, 95, func([]Post) string { return "nope" })
	if err != nil || delivered != 0 {
		t.Fatalf("worker-only mail must not wake gateway: delivered=%d err=%v", delivered, err)
	}
	if cur, _ := st.GetRun(ctx, soloRoot.ID); cur.Status != RunIdle {
		t.Fatalf("gateway woken by worker mail: %s", cur.Status)
	}

	// Root-addressed default steer wakes ONLY the Gateway and leaves workers untouched.
	beforeWorkers := make(map[string]RunStatus, len(soloWorkers))
	for _, w := range soloWorkers {
		cur, _ := st.GetRun(ctx, w.ID)
		beforeWorkers[w.ID] = cur.Status
	}
	if out, queued, serr := st.SteerOrQueueRun(ctx, soloRoot.ID, "human", "check progress"); serr != nil || queued || out.ID != soloRoot.ID || out.Status != RunPending {
		t.Fatalf("root-addressed swarm steer = out=%s status=%s queued=%v err=%v", out.ID, out.Status, queued, serr)
	}
	for _, w := range soloWorkers {
		cur, _ := st.GetRun(ctx, w.ID)
		if cur.Status != beforeWorkers[w.ID] || len(cur.Turns) != 1 {
			t.Fatalf("worker %s must stay untouched by root gateway steer, status=%s turns=%d", w.Label, cur.Status, len(cur.Turns))
		}
	}
	if tasks, _ := st.ListTeamTasks(ctx, soloRoot.ID); len(tasks) != 0 {
		t.Fatalf("root gateway steer must not write tasks, got %d", len(tasks))
	}

	// Explicit human peer intervention (`插话干预此成员`, depth > 0) still steers that specific idle peer.
	_ = st.UpdateRunStatus(ctx, soloWorkers[0].ID, RunIdle, "", "", "idle", "", 0, 0)
	if out, queued, serr := st.SteerOrQueueRun(ctx, soloWorkers[0].ID, "human", "focus on auth.go"); serr != nil || queued || out.ID != soloWorkers[0].ID || out.Status != RunPending || len(out.Turns) != 2 {
		t.Fatalf("explicit peer intervention = out=%s status=%s turns=%d queued=%v err=%v", out.ID, out.Status, len(out.Turns), queued, serr)
	}

	// Workerless swarm blackboard delivery routes to Gateway launch instead of stranding an open task.
	wlRoot, _, _, err := st.CreateSwarm(ctx, SwarmRequest{ProjectID: proj.ID, Workers: 0, Goal: "direct q"})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdateRunStatus(ctx, wlRoot.ID, RunDone, "", "", "direct answer", "", 0, 0)
	wlUpdated, err := st.PostSwarmBlackboard(ctx, wlRoot.ID, "human", "Now actually audit the repo")
	if err != nil || wlUpdated.Status != RunPending {
		t.Fatalf("workerless PostSwarmBlackboard = status=%s err=%v, want pending gateway", wlUpdated.Status, err)
	}
	if wlTasks, _ := st.ListTeamTasks(ctx, wlRoot.ID); len(wlTasks) != 0 {
		t.Fatalf("workerless blackboard must not strand open tasks, got %d", len(wlTasks))
	}
}

func TestPostSwarmBlackboardRequiresSwarmAndReopensWorkers(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "swarm-blackboard", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, workers, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID,
		Workers:   2,
		Tasks:     []string{"Initial"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateRunStatus(ctx, root.ID, RunDone, "", "", "final", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	_ = st.UpdateRunStatus(ctx, workers[0].ID, RunFailed, "", "", "", "boom", 0, 0)
	_ = st.UpdateRunStatus(ctx, workers[1].ID, RunDone, "", "", "done", "", 0, 0)

	reopened, err := st.PostSwarmBlackboard(ctx, workers[0].ID, "human", "New wave\nDetails here")
	if err != nil {
		t.Fatal(err)
	}
	if reopened.ID != root.ID || reopened.Status != RunIdle || reopened.FinishedAt != nil {
		t.Fatalf("unexpected reopened root: %+v", reopened)
	}
	tasks, _ := st.ListTeamTasks(ctx, root.ID)
	if len(tasks) != 2 || tasks[0].Title != "New wave" || tasks[0].Priority != 90 || tasks[0].Status != TaskOpen {
		t.Fatalf("expected high-priority open follow-up task at head, got %+v", tasks)
	}
	posts, _ := st.ListTeamPosts(ctx, root.ID)
	if len(posts) != 1 || posts[0].ToRun != "*" || posts[0].Ref != tasks[0].ID || posts[0].Body != "New wave\nDetails here" {
		t.Fatalf("unexpected blackboard broadcast: %+v", posts)
	}
	// 1-task blackboard drop prioritizes cleanly done worker[1] over failed worker[0] and
	// pre-marks sleeping worker[0] in delivered_to_json so it is never spuriously woken later.
	gotDone, _ := st.GetRun(ctx, workers[1].ID)
	if gotDone.Status != RunIdle || gotDone.LastError != "" || gotDone.ClaimedBy != "" {
		t.Fatalf("done worker %s not reopened cleanly: status=%s err=%q claimed=%q", workers[1].ID, gotDone.Status, gotDone.LastError, gotDone.ClaimedBy)
	}
	gotFailed, _ := st.GetRun(ctx, workers[0].ID)
	if gotFailed.Status != RunFailed {
		t.Fatalf("failed worker %s should remain asleep on 1-task selective wake, got %s", workers[0].ID, gotFailed.Status)
	}
	if !strings.Contains(strings.Join(posts[0].DeliveredTo, ","), workers[0].ID) {
		t.Fatalf("sleeping worker %s must be pre-marked in delivered_to_json, got %+v", workers[0].ID, posts[0].DeliveredTo)
	}
	if _, err := st.PostSwarmBlackboard(ctx, root.ID, "human", "   "); err == nil {
		t.Fatal("empty blackboard message must fail")
	}
	teamRoot, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeTeam, Goal: "team"})
	if _, err := st.PostSwarmBlackboard(ctx, teamRoot.ID, "human", "nope"); err == nil {
		t.Fatal("PostSwarmBlackboard must reject non-swarm root")
	}
}

func TestRetryFailedTeamRunsReopensSwarmRootForRetriedWorkers(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "swarm-retry", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, workers, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID,
		Workers:   2,
		Tasks:     []string{"Task"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdateRunStatus(ctx, root.ID, RunDone, "", "", "final", "", 0, 0)
	_ = st.UpdateRunStatus(ctx, workers[0].ID, RunFailed, "", "", "", "boom", 0, 0)
	_ = st.UpdateRunStatus(ctx, workers[1].ID, RunDone, "", "", "done", "", 0, 0)
	retried, err := st.RetryFailedTeamRuns(ctx, root.ID, "human", "")
	if err != nil || len(retried) != 1 || retried[0].ID != workers[0].ID {
		t.Fatalf("RetryFailedTeamRuns = %+v err=%v", retried, err)
	}
	gotRoot, _ := st.GetRun(ctx, root.ID)
	if gotRoot.Status != RunIdle {
		t.Fatalf("swarm root should re-open to idle for retried worker convergence, got %s", gotRoot.Status)
	}
	gotOther, _ := st.GetRun(ctx, workers[1].ID)
	if gotOther.Status != RunDone {
		t.Fatalf("completed worker must stay untouched, got %s", gotOther.Status)
	}
}

func TestPostSwarmFollowupWaveEnforcesSettledOneShotAndPreservesWarmSession(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "swarm-wave2", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, workers, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID,
		Workers:   2,
		Tasks:     []string{"Wave 1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, w := range workers {
		_ = st.SetRunClaudeSessionID(ctx, w.ID, fmt.Sprintf("warm-sess-%d", i+1))
	}

	// Active workers + open task -> requireSettled must reject!
	if _, _, _, err := st.PostSwarmFollowupWave(ctx, root.ID, root.ID, "补查 Docker", nil, true); !errors.Is(err, ErrSwarmWorkersActive) {
		t.Fatalf("active swarm must reject settled-only swarm-post, got %v", err)
	}

	// Settle all tasks and workers to done.
	wave1Tasks, _ := st.ListTeamTasks(ctx, root.ID)
	_, _ = st.CompleteTeamTask(ctx, wave1Tasks[0].ID, TaskDone, "done")
	for _, w := range workers {
		_ = st.UpdateRunStatus(ctx, w.ID, RunDone, "", "", "wave1 ok", "", 0, 0)
	}
	_ = st.UpdateRunStatus(ctx, root.ID, RunRunning, "", "", "wave1 report", "", 0, 0)

	// Settled -> succeeds once with high-priority (90) task + followup broadcast + reopened warm workers!
	_, createdTasks, reopened, err := st.PostSwarmFollowupWave(ctx, root.ID, root.ID, "漏查了 Docker 和 Homebrew Cask，再补查一下", []string{"补查 Docker", "补查 Homebrew Cask"}, true)
	if err != nil {
		t.Fatalf("PostSwarmFollowupWave failed: %v", err)
	}
	if len(createdTasks) != 2 || createdTasks[0].Priority != 90 || reopened != 2 {
		t.Fatalf("unexpected followup wave result: tasks=%+v reopened=%d", createdTasks, reopened)
	}
	// Second call in the same turn is atomically rejected because workers are now idle (non-terminal)!
	if _, _, _, err := st.PostSwarmFollowupWave(ctx, root.ID, root.ID, "duplicate", nil, true); !errors.Is(err, ErrSwarmWorkersActive) {
		t.Fatalf("second swarm-post in same turn must be rejected, got %v", err)
	}
	// Warm ClaudeSessionID is preserved on reopened workers!
	for i, w := range workers {
		got, _ := st.GetRun(ctx, w.ID)
		if got.Status != RunIdle || got.ClaudeSessionID != fmt.Sprintf("warm-sess-%d", i+1) {
			t.Fatalf("worker %s not cleanly reopened with warm session: status=%s sess=%q", w.Label, got.Status, got.ClaudeSessionID)
		}
	}
	// Followup broadcast excludes root (so Gateway never wakes on its own post) and carries tag=followup.
	posts, _ := st.ListTeamPosts(ctx, root.ID)
	if len(posts) != 1 || posts[0].ToRun != "*" || posts[0].Tag != "followup" {
		t.Fatalf("unexpected followup broadcast: %+v", posts)
	}
	if st.HasUnreadHumanOrScheduleMail(ctx, root.ID) {
		t.Fatal("Gateway must not see its own swarm-post as unread human mail")
	}
}

func TestPostSwarmFollowupWaveSelectiveWorkersAndPeerTargeting(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "swarm-selective", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, workers, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID,
		Workers:   3,
		Tasks:     []string{"Wave 1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	wave1Tasks, _ := st.ListTeamTasks(ctx, root.ID)
	_, _ = st.CompleteTeamTask(ctx, wave1Tasks[0].ID, TaskDone, "done")
	// Make workers[2] (peer-3) the freshest done worker, workers[1] (peer-2) second, workers[0] (peer-1) oldest.
	for i, w := range workers {
		_ = st.UpdateRunStatus(ctx, w.ID, RunDone, "", "", fmt.Sprintf("w%d", i+1), "", 0, 0)
		time.Sleep(5 * time.Millisecond)
	}
	_ = st.UpdateRunStatus(ctx, root.ID, RunRunning, "", "", "wave1", "", 0, 0)

	// 1. Unknown peer fails fast without mutating tasks/workers.
	if _, _, _, err := st.PostSwarmFollowupWaveWithOptions(ctx, root.ID, root.ID, "check", SwarmFollowupOptions{
		RequireSettled: true,
		TargetPeers:    []string{"peer-99"},
	}); err == nil {
		t.Fatal("unknown peer must fail")
	}

	// 2. Explicit --peers peer-2 wakes ONLY peer-2 and suppresses peer-1 & peer-3.
	_, tasks, woken, err := st.PostSwarmFollowupWaveWithOptions(ctx, root.ID, root.ID, "focused fix", SwarmFollowupOptions{
		RequireSettled: true,
		TargetPeers:    []string{"peer-2"},
	})
	if err != nil || len(tasks) != 1 || len(woken) != 1 || woken[0].ID != workers[1].ID {
		t.Fatalf("targeted wake mismatch: tasks=%d woken=%+v err=%v", len(tasks), woken, err)
	}
	if w0, _ := st.GetRun(ctx, workers[0].ID); w0.Status != RunDone {
		t.Fatalf("peer-1 must stay done, got %s", w0.Status)
	}
	if w2, _ := st.GetRun(ctx, workers[2].ID); w2.Status != RunDone {
		t.Fatalf("peer-3 must stay done, got %s", w2.Status)
	}
	posts, _ := st.ListTeamPosts(ctx, root.ID)
	if len(posts) != 1 {
		t.Fatalf("expected 1 followup post, got %d", len(posts))
	}
	deliv := strings.Join(posts[0].DeliveredTo, ",")
	if !strings.Contains(deliv, workers[0].ID) || !strings.Contains(deliv, workers[2].ID) || strings.Contains(deliv, workers[1].ID) {
		t.Fatalf("unexpected delivered_to suppression: %+v (want peer-1 & peer-3 suppressed, peer-2 unread)", posts[0].DeliveredTo)
	}

	// 3. Mid-wave human blackboard drop while peer-2 is idle with 1 already-open task + 1 new task
	// creates a 2-task backlog vs 1 free worker, so auto mode wakes exactly 1 sleeping warm peer
	// (leaving the 3rd sleeping peer untouched at 0 tokens).
	_, _, wokenMid, err := st.PostSwarmFollowupWaveWithOptions(ctx, root.ID, "human", "mid-wave extra", SwarmFollowupOptions{
		RequireSettled: false,
		WakeWorkers:    0,
	})
	if err != nil || len(wokenMid) != 1 {
		t.Fatalf("mid-wave auto blackboard drop with 2-task backlog vs 1 free worker must wake 1 sleeping worker, got %d err=%v", len(wokenMid), err)
	}
	stillDone := 0
	for _, w := range workers {
		cur, _ := st.GetRun(ctx, w.ID)
		if cur.Status == RunDone {
			stillDone++
		}
	}
	if stillDone != 1 {
		t.Fatalf("expected 1 remaining peer to stay done at 0 tokens, got %d", stillDone)
	}
}

func TestSwarmFollowupElasticScaleUpDownAndAuto(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	proj, err := st.UpsertProject(ctx, Project{Name: "elastic", Path: t.TempDir(), SandboxMode: SandboxNone})
	if err != nil {
		t.Fatal(err)
	}

	// Case 1: Shrink-wake on 4-worker pool (WakeWorkers=1 wakes 1, suppresses 3 in delivered_to_json)
	root4, workers4, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID, Goal: "initial 4-peer mission", Workers: 4, SandboxMode: SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdateRunStatus(ctx, root4.ID, RunDone, "", "", "v1", "", 0, 0)
	for _, w := range workers4 {
		_ = st.UpdateRunStatus(ctx, w.ID, RunDone, "", "", "ok", "", 0, 0)
	}
	_, _, woken1, err := st.PostSwarmFollowupWaveWithOptions(ctx, root4.ID, "human", "small check", SwarmFollowupOptions{
		RequireSettled: true,
		WakeWorkers:    1,
	})
	if err != nil || len(woken1) != 1 {
		t.Fatalf("shrink-wake expected 1 woken worker, got %d err=%v", len(woken1), err)
	}
	posts4, _ := st.ListTeamPosts(ctx, root4.ID)
	lastPost4 := posts4[len(posts4)-1]
	suppressedCnt := 0
	for _, w := range workers4 {
		if w.ID == woken1[0].ID {
			continue
		}
		for _, d := range lastPost4.DeliveredTo {
			if d == w.ID {
				suppressedCnt++
			}
		}
	}
	if suppressedCnt != 3 {
		t.Fatalf("expected 3 sleeping peers suppressed in delivered_to_json, got %d (%v)", suppressedCnt, lastPost4.DeliveredTo)
	}

	// Case 2: Scale-up wave on 3-worker pool with renamed peer + cap at 16 + pre-suppressed followup broadcast
	root3, workers3, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID, Goal: "initial 3-peer mission", Workers: 3, SandboxMode: SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Rename peer-2 to a custom title and verify new peer labels still increment past max peer-3 -> peer-4, peer-5.
	if _, err := st.RenameRun(ctx, workers3[1].ID, "custom-analyst"); err != nil {
		t.Fatal(err)
	}
	_ = st.UpdateRunStatus(ctx, root3.ID, RunDone, "", "", "v1", "", 0, 0)
	for _, w := range workers3 {
		_ = st.UpdateRunStatus(ctx, w.ID, RunDone, "", "", "ok", "", 0, 0)
	}

	updatedRoot3, _, activated5, err := st.PostSwarmFollowupWaveWithOptions(ctx, root3.ID, "human", "expand to 5", SwarmFollowupOptions{
		RequireSettled: true,
		WakeWorkers:    5,
	})
	if err != nil {
		t.Fatalf("scale-up wave failed: %v", err)
	}
	if len(activated5) != 5 {
		t.Fatalf("expected 5 activated workers (3 warm + 2 spawned), got %d", len(activated5))
	}
	if updatedRoot3.Label != "无组长蜂群 (5工蜂)" {
		t.Fatalf("expected generic root label synced to 5 workers, got %q", updatedRoot3.Label)
	}
	var spawnedLabels []string
	var spawnedIDs []string
	for _, r := range activated5 {
		if r.Status == RunPending {
			spawnedLabels = append(spawnedLabels, r.Label)
			spawnedIDs = append(spawnedIDs, r.ID)
		}
	}
	if len(spawnedLabels) != 2 || spawnedLabels[0] != "peer-4" || spawnedLabels[1] != "peer-5" {
		t.Fatalf("unexpected spawned peer labels: %v", spawnedLabels)
	}
	// Newly spawned peers must be pre-marked in the followup post's delivered_to_json so they are not double-woken.
	posts3, _ := st.ListTeamPosts(ctx, root3.ID)
	lastPost3 := posts3[len(posts3)-1]
	for _, sid := range spawnedIDs {
		found := false
		for _, d := range lastPost3.DeliveredTo {
			if d == sid {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("spawned peer %s missing from followup delivered_to_json %v", sid, lastPost3.DeliveredTo)
		}
	}

	// Custom user-renamed root label must NOT be overwritten on subsequent scale-up, and total pool caps at 16.
	if _, err := st.RenameRun(ctx, root3.ID, "用户自定义蜂群名"); err != nil {
		t.Fatal(err)
	}
	scaleCap, err := st.ScaleSwarmWorkers(ctx, root3.ID, 30, 0)
	if err != nil {
		t.Fatalf("ScaleSwarmWorkers cap test failed: %v", err)
	}
	if scaleCap.PoolSize != MaxSwarmWorkers || len(scaleCap.Spawned) != 11 {
		t.Fatalf("expected pool capped at %d (+11 spawned), got pool=%d spawned=%d", MaxSwarmWorkers, scaleCap.PoolSize, len(scaleCap.Spawned))
	}
	if scaleCap.Root.Label != "用户自定义蜂群名" {
		t.Fatalf("custom root label must be preserved on scale-up, got %q", scaleCap.Root.Label)
	}

	// Case 3: Auto elastic (WakeWorkers=0): 3-worker pool -> 1 task wakes 1; 5 tasks wakes 3 + spawns 2 = 5.
	rootAuto, workersAuto, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID, Goal: "auto elastic", Workers: 3, SandboxMode: SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdateRunStatus(ctx, rootAuto.ID, RunDone, "", "", "v1", "", 0, 0)
	for _, w := range workersAuto {
		_ = st.UpdateRunStatus(ctx, w.ID, RunDone, "", "", "ok", "", 0, 0)
	}
	_, auto1Tasks, auto1, err := st.PostSwarmFollowupWaveWithOptions(ctx, rootAuto.ID, "human", "single narrow check", SwarmFollowupOptions{
		RequireSettled: true,
		WakeWorkers:    0,
	})
	if err != nil || len(auto1) != 1 {
		t.Fatalf("auto 1-task wave expected 1 woken worker, got %d err=%v", len(auto1), err)
	}
	for _, tk := range auto1Tasks {
		_, _ = st.CompleteTeamTask(ctx, tk.ID, TaskDone, "done")
	}
	_ = st.UpdateRunStatus(ctx, rootAuto.ID, RunDone, "", "", "v2", "", 0, 0)
	_ = st.UpdateRunStatus(ctx, auto1[0].ID, RunDone, "", "", "ok2", "", 0, 0)
	_, _, auto5, err := st.PostSwarmFollowupWaveWithOptions(ctx, rootAuto.ID, "human", "broad 5-slice audit", SwarmFollowupOptions{
		ExtraTasks:     []string{"slice 1", "slice 2", "slice 3", "slice 4", "slice 5"},
		RequireSettled: true,
		WakeWorkers:    0,
	})
	if err != nil || len(auto5) != 5 {
		t.Fatalf("auto 5-task wave on 3-peer pool expected 5 activated workers (3 warm + 2 spawned), got %d err=%v", len(auto5), err)
	}

	// Case 4: Mid-wave busy auto-scale (WakeWorkers=0): when all 3 existing peers are running
	// (0 idle/pending) and human drops 2 new tasks, store automatically spawns 2 extra peers to absorb backlog.
	rootMid, workersMid, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID, Goal: "mid-wave busy auto scale", Workers: 3, SandboxMode: SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range workersMid {
		_ = st.UpdateRunStatus(ctx, w.ID, RunRunning, "", "", "", "", 0, 0)
	}
	_, _, midSpawned, err := st.PostSwarmFollowupWaveWithOptions(ctx, rootMid.ID, "human", "- extra audit A\n- extra audit B", SwarmFollowupOptions{
		RequireSettled: false,
		WakeWorkers:    0,
	})
	if err != nil || len(midSpawned) != 2 {
		t.Fatalf("mid-wave busy 2-task backlog expected 2 auto-spawned workers, got %d err=%v", len(midSpawned), err)
	}
}
