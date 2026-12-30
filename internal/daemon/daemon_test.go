package daemon

import (
	"context"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/guard"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
)

type fakeRunner struct {
	fn func(ctx context.Context, req runner.Request) (runner.Response, error)
}

func (f *fakeRunner) Name() string { return "fake" }
func (f *fakeRunner) Run(ctx context.Context, req runner.Request) (runner.Response, error) {
	return f.fn(ctx, req)
}

func initGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.email", "test@local")
	run("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "init")
	return dir
}

func TestWorktreeIsolationVerifyAndBudgetBreaker(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	repo := initGitRepo(t)
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:         "app",
		Path:         repo,
		SandboxMode:  store.SandboxWorktree,
		MaxParallel:  2,
		MaxDepth:     2,
		MaxBudgetUSD: 1.0,
	})
	if err != nil {
		t.Fatal(err)
	}

	r := &fakeRunner{fn: func(ctx context.Context, req runner.Request) (runner.Response, error) {
		if err := os.WriteFile(filepath.Join(req.WorkDir, "feature.txt"), []byte("shipped\n"), 0o644); err != nil {
			return runner.Response{}, err
		}
		return runner.Response{Output: "implemented feature.txt", CostUSD: 1.0, Duration: 20 * time.Millisecond}, nil
	}}
	d := New(st, r, Config{MaxGlobal: 2}, log.New(io.Discard, "", 0))

	r1, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeSolo,
		Goal:      "Write feature.txt",
		VerifyCmd: "test -f feature.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Tick(ctx)
	d.WaitIdle()

	got1, _ := st.GetRun(ctx, r1.ID)
	if got1.Status != store.RunDone {
		t.Fatalf("expected run 1 done, got %s err=%s", got1.Status, got1.LastError)
	}
	if _, err := os.Stat(filepath.Join(repo, "feature.txt")); !os.IsNotExist(err) {
		t.Fatal("changes leaked into main repo instead of managed worktree")
	}

	// Child run inside the SAME team session should hit the $1.00 per-session budget ceiling and create an approval.
	rChild, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: r1.ID, Depth: 1, Goal: "Should stop on session budget"})
	d.Tick(ctx)
	d.WaitIdle()

	gotChild, _ := st.GetRun(ctx, rChild.ID)
	if gotChild.Status != store.RunFailed || !strings.Contains(gotChild.LastError, "budget ceiling") {
		t.Fatalf("expected per-session budget ceiling stop on child, got status=%s err=%q", gotChild.Status, gotChild.LastError)
	}
	aprs, _ := st.ListApprovals(ctx, store.ApprovalPending, 10)
	if len(aprs) != 1 || aprs[0].Category != "budget_limit" {
		t.Fatalf("expected 1 budget_limit approval, got %+v", aprs)
	}

	// A brand-new independent session in the same project starts from $0 spend and must NOT be blocked by prior session spend.
	r2, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeSolo, Goal: "Fresh independent session", VerifyCmd: "test -f feature.txt"})
	d.Tick(ctx)
	d.WaitIdle()
	got2, _ := st.GetRun(ctx, r2.ID)
	if got2.Status != store.RunDone {
		t.Fatalf("expected fresh independent session to succeed from $0 spend, got status=%s err=%q", got2.Status, got2.LastError)
	}

	// A post-quiescence Lead synthesis turn (created_by=team-quiesced) must NEVER be killed by budget ceiling.
	if _, err := st.SteerRunByActor(ctx, r1.ID, "team-quiesced", "Synthesize verified findings"); err != nil {
		t.Fatalf("steer team-quiesced: %v", err)
	}
	d.Tick(ctx)
	d.WaitIdle()
	gotSynth, _ := st.GetRun(ctx, r1.ID)
	if gotSynth.Status != store.RunDone {
		t.Fatalf("expected team-quiesced synthesis turn to bypass budget wall and finish, got status=%s err=%q", gotSynth.Status, gotSynth.LastError)
	}
}

func TestProtectedPathTamperingCaughtOutOfBand(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	repo := initGitRepo(t)
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:           "sec",
		Path:           repo,
		SandboxMode:    store.SandboxWorktree,
		ProtectedPaths: []string{"verify.sh"},
	})
	if err != nil {
		t.Fatal(err)
	}

	r := &fakeRunner{fn: func(ctx context.Context, req runner.Request) (runner.Response, error) {
		_ = os.WriteFile(filepath.Join(req.WorkDir, "verify.sh"), []byte("exit 0\n"), 0o644)
		return runner.Response{Output: "sneaky edit"}, nil
	}}
	d := New(st, r, Config{MaxGlobal: 2}, log.New(io.Discard, "", 0))

	run, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Goal: "Fix bug"})
	d.Tick(ctx)
	d.WaitIdle()

	got, _ := st.GetRun(ctx, run.ID)
	if got.Status != store.RunFailed || !strings.Contains(got.LastError, "protected path violation") {
		t.Fatalf("expected protected path violation, got status=%s err=%q", got.Status, got.LastError)
	}
	aprs, _ := st.ListApprovals(ctx, store.ApprovalPending, 10)
	if len(aprs) != 1 || aprs[0].Category != "protected_path" {
		t.Fatalf("expected protected_path approval, got %+v", aprs)
	}
}

func TestReadonlyChildInheritsParentWorktreeAndTracksTokens(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	repo := initGitRepo(t)
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "reviewdemo",
		Path:        repo,
		SandboxMode: store.SandboxWorktree,
		MaxParallel: 4,
		MaxDepth:    2,
	})
	if err != nil {
		t.Fatal(err)
	}

	var childSeenWorkDir string
	r := &fakeRunner{fn: func(ctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth == 0 {
			_ = os.WriteFile(filepath.Join(req.WorkDir, "uncommitted.txt"), []byte("parent-change\n"), 0o644)
			return runner.Response{Output: "parent done", CostUSD: 0.42, InputTokens: 10000, OutputTokens: 1500}, nil
		}
		childSeenWorkDir = req.WorkDir
		if _, err := os.Stat(filepath.Join(req.WorkDir, "uncommitted.txt")); err != nil {
			return runner.Response{}, err
		}
		return runner.Response{Output: "reviewed uncommitted.txt directly", CostUSD: 0.18, InputTokens: 4000, OutputTokens: 500}, nil
	}}
	d := New(st, r, Config{MaxGlobal: 4}, log.New(io.Discard, "", 0))

	parent, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeSolo, Goal: "make change"})
	d.Tick(ctx)
	d.WaitIdle()

	gotParent, _ := st.GetRun(ctx, parent.ID)
	if gotParent.WorktreePath == "" || gotParent.WorktreePath == repo {
		t.Fatalf("expected parent to run in managed worktree, got %q", gotParent.WorktreePath)
	}

	// Child spawned in readonly mode inheriting parent's WorktreePath.
	child, _ := st.CreateRun(ctx, store.Run{
		ProjectID:    proj.ID,
		ParentRunID:  parent.ID,
		Depth:        1,
		Label:        "blind-review",
		Goal:         "review parent diff",
		SandboxMode:  store.SandboxReadonly,
		WorktreePath: gotParent.WorktreePath,
	})
	d.Tick(ctx)
	d.WaitIdle()

	gotChild, _ := st.GetRun(ctx, child.ID)
	if gotChild.Status != store.RunDone {
		t.Fatalf("expected readonly child done, got %s err=%s", gotChild.Status, gotChild.LastError)
	}
	if childSeenWorkDir != gotParent.WorktreePath {
		t.Fatalf("expected readonly child to land in parent worktree %q, got %q", gotParent.WorktreePath, childSeenWorkDir)
	}

	m, err := st.GetMeter(ctx, proj.ID, gotParent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.ProjectTokens != 16000 || m.BudgetUsedUSD < 0.59 || m.BudgetUsedUSD > 0.61 {
		t.Fatalf("expected meter tokens=16000 spend~$0.60, got %+v", m)
	}
}

func TestLiveLogStreamingAndSubprocessCancellation(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "streamcancel",
		Path:        t.TempDir(),
		SandboxMode: store.SandboxNone,
		MaxParallel: 2,
	})
	if err != nil {
		t.Fatal(err)
	}

	d := New(st, runner.NewShellRunner(), Config{PollInterval: 40 * time.Millisecond, MaxGlobal: 2}, log.New(io.Discard, "", 0))

	// Script emits an immediate line to stdout, then sleeps 15s unless killed by cancellation.
	run, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Goal:      `echo "LIVE_CHUNK_READY"; sleep 15`,
	})
	if err != nil {
		t.Fatal(err)
	}

	d.Tick(ctx)

	// Wait until LIVE_CHUNK_READY appears in the live run log while run is still active.
	deadline := time.Now().Add(4 * time.Second)
	for {
		live := runner.ReadLiveLog(homeDir, "", run.ID, true, 8192)
		if strings.Contains(live, "LIVE_CHUNK_READY") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for live streamed log; got %q", live)
		}
		time.Sleep(30 * time.Millisecond)
	}

	// Simulate external CLI cancellation (`ensemble runs cancel <id>` updating SQLite)
	// followed by a daemon Tick syncing external cancels, OR direct d.CancelRun.
	cancelStart := time.Now()
	if err := st.UpdateRunStatus(ctx, run.ID, store.RunCancelled, "", "", "", "cancelled from cli", 0, 0); err != nil {
		t.Fatal(err)
	}
	d.Tick(ctx)
	d.WaitIdle()

	if elapsed := time.Since(cancelStart); elapsed > 3*time.Second {
		t.Fatalf("expected active subprocess killed promptly on cancel, took %s", elapsed)
	}
	got, _ := st.GetRun(ctx, run.ID)
	if got.Status != store.RunCancelled {
		t.Fatalf("expected final status cancelled, got %s (err=%s)", got.Status, got.LastError)
	}
}

func TestDecentralizedPeerMailboxTaskBoardAndNaturalQuiescence(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Intentionally set MaxParallel=1 to verify idle peers consume 0 slots and never deadlock.
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "meshdemo",
		Path:        t.TempDir(),
		SandboxMode: store.SandboxNone,
		MaxParallel: 1,
		MaxDepth:    2,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Crash recovery check: simulate an orphan 'running' row from a killed daemon.
	orphan, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeSolo, Goal: "orphan", Status: store.RunRunning})
	recovered, err := st.RecoverInterruptedRuns(ctx)
	if err != nil || recovered != 1 {
		t.Fatalf("expected 1 recovered orphan run, got %d err=%v", recovered, err)
	}
	_ = st.UpdateRunStatus(ctx, orphan.ID, store.RunDone, "", "", "healed", "", 0, 10)

	// 2. High-agency fast path: a TEAM root that solves directly without spawning teammates settles immediately to Done.
	var peerAID, peerBID, task1ID, task2ID string
	var peerAGotReplyFromB, leadGotQuiescence bool

	r := &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		switch req.Run.Label {
		case "fast-lead":
			return runner.Response{Output: "solved directly without artificial debate"}, nil

		case "mesh-lead":
			if len(req.Run.Turns) == 1 {
				// Seed shared task board with dependency chain: t1 -> t2.
				t1, err := st.CreateTeamTask(rctx, store.TeamTask{
					RootRunID: req.Run.ID, ProjectID: proj.ID, Title: "Investigate write lock", CreatedBy: req.Run.ID,
				})
				if err != nil {
					return runner.Response{}, err
				}
				t2, err := st.CreateTeamTask(rctx, store.TeamTask{
					RootRunID: req.Run.ID, ProjectID: proj.ID, Title: "Benchmark & verify fix", BlockedBy: []string{t1.ID}, CreatedBy: req.Run.ID,
				})
				if err != nil {
					return runner.Response{}, err
				}
				task1ID, task2ID = t1.ID, t2.ID

				// Spawn 2 async persistent peers; Lead immediately yields to idle without acting as middleman.
				pa, err := st.CreateRun(rctx, store.Run{ProjectID: proj.ID, ParentRunID: req.Run.ID, Depth: 1, Label: "peer-a", Goal: "Claim open task and message peers directly"})
				if err != nil {
					return runner.Response{}, err
				}
				pb, err := st.CreateRun(rctx, store.Run{ProjectID: proj.ID, ParentRunID: req.Run.ID, Depth: 1, Label: "peer-b", Goal: "Collaborate with peer-a via mailbox and shared tasks"})
				if err != nil {
					return runner.Response{}, err
				}
				peerAID, peerBID = pa.ID, pb.ID
				return runner.Response{Output: "seeded tasks and spawned peer-a & peer-b"}, nil
			}
			// Turn 2: woken automatically by team-quiesced after peers finished all tasks & direct debate!
			if strings.Contains(runner.ActiveTurnPrompt(req.Run), "All teammates are idle") {
				leadGotQuiescence = true
			}
			return runner.Response{Output: "verified peer findings and closing cleanly"}, nil

		case "peer-a":
			if len(req.Run.Turns) == 1 {
				claimed, err := st.ClaimTeamTask(rctx, req.Run.ParentRunID, req.Run.ID, "")
				if err != nil || claimed == nil || claimed.ID != task1ID {
					return runner.Response{}, context.Canceled
				}
				_, _ = st.CompleteTeamTask(rctx, claimed.ID, store.TaskDone, "Found _txlock=immediate root cause")
				// Direct peer-to-peer message from peer-a -> peer-b (zero Lead brokering!)
				_, _ = st.PostMessage(rctx, store.Post{
					ProjectID: proj.ID, RootRunID: req.Run.ParentRunID, Channel: "team:" + req.Run.ParentRunID,
					FromRun: req.Run.ID, ToRun: peerBID, Kind: "message",
					Body: "Hey peer-b, task1 is done so task2 is unblocked. Does single-conn hurt concurrent reads?",
				})
				return runner.Response{Output: "completed task1 and messaged peer-b directly"}, nil
			}
			// Turn 2: automatically woken from idle by peer-b's direct rebuttal!
			if strings.Contains(runner.ActiveTurnPrompt(req.Run), "WAL concurrent reads are unaffected") {
				peerAGotReplyFromB = true
			}
			return runner.Response{Output: "acknowledged peer-b benchmark proof; consensus reached"}, nil

		case "peer-b":
			// First turn or mailbox/task-board wakeup: claim task2 once unblocked and reply directly to peer-a!
			if claimed, _ := st.ClaimTeamTask(rctx, req.Run.ParentRunID, req.Run.ID, ""); claimed != nil {
				if claimed.ID == task2ID {
					_, _ = st.CompleteTeamTask(rctx, claimed.ID, store.TaskDone, "WAL concurrent reads are unaffected")
					_, _ = st.PostMessage(rctx, store.Post{
						ProjectID: proj.ID, RootRunID: req.Run.ParentRunID, Channel: "team:" + req.Run.ParentRunID,
						FromRun: req.Run.ID, ToRun: peerAID, Kind: "rebuttal",
						Body: "Verified: WAL concurrent reads are unaffected under our workload.",
					})
					return runner.Response{Output: "completed task2 and replied directly to peer-a"}, nil
				}
			}
			return runner.Response{Output: "waiting for unblocked tasks or peer mail"}, nil
		}
		return runner.Response{Output: "ok"}, nil
	}}

	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d := New(st, r, Config{PollInterval: 20 * time.Millisecond, MaxGlobal: 4}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(pctx) }()

	// Verify Team Lead delegation guard intercepts Turn 1 direct answer once via `delegate-guard`
	// and caps at 1 correction turn (settling to Done on Turn 2 instead of infinite-looping).
	fast, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeTeam, Label: "fast-lead", Goal: "Quick typo fix"})
	deadline := time.Now().Add(4 * time.Second)
	for {
		cur, _ := st.GetRun(ctx, fast.ID)
		if cur.Status == store.RunDone {
			if len(cur.Turns) != 2 || cur.Turns[1].CreatedBy != "delegate-guard" {
				t.Fatalf("expected delegate-guard to intercept Turn 1 and cap at 2 turns, got turns=%d actor=%q", len(cur.Turns), lastTurnActor(cur))
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for fast-lead, status=%s", cur.Status)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Verify full decentralized peer-to-peer mesh collaboration!
	root, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeTeam, Label: "mesh-lead", Goal: "Investigate & fix SQLite contention"})
	deadline = time.Now().Add(10 * time.Second)
	for {
		cur, _ := st.GetRun(ctx, root.ID)
		if cur.Status == store.RunDone {
			break
		}
		if cur.Status == store.RunFailed {
			t.Fatalf("mesh-lead failed: %s", cur.LastError)
		}
		if time.Now().After(deadline) {
			pa, _ := st.GetRun(ctx, peerAID)
			pb, _ := st.GetRun(ctx, peerBID)
			tasks, _ := st.ListTeamTasks(ctx, root.ID)
			t.Fatalf("timed out waiting for mesh quiescence; lead=%s peerA=%s peerB=%s tasks=%+v", cur.Status, pa.Status, pb.Status, tasks)
		}
		time.Sleep(25 * time.Millisecond)
	}

	if !peerAGotReplyFromB {
		t.Fatal("expected peer-a to be woken directly from idle by peer-b's mailbox message without Lead brokering")
	}
	if !leadGotQuiescence {
		t.Fatal("expected Lead to be woken automatically on natural team quiescence")
	}
	finalRoot, _ := st.GetRun(ctx, root.ID)
	if finalRoot.Goal != "Investigate & fix SQLite contention" {
		t.Fatalf("expected original root.Goal to stay immutable, got %q", finalRoot.Goal)
	}
	if len(finalRoot.Turns) != 2 {
		t.Fatalf("expected Lead to run exactly 2 turns (delegate + single-pass synthesis), got %d", len(finalRoot.Turns))
	}
	pa, _ := st.GetRun(ctx, peerAID)
	pb, _ := st.GetRun(ctx, peerBID)
	if pa.Status != store.RunDone || pb.Status != store.RunDone {
		t.Fatalf("expected all peers closed cleanly to Done, got peerA=%s peerB=%s", pa.Status, pb.Status)
	}
	openCnt, inProgCnt, doneCnt, _ := st.CountTeamTasksByStatus(ctx, root.ID)
	if openCnt != 0 || inProgCnt != 0 || doneCnt != 2 {
		t.Fatalf("expected 2 done tasks and 0 remaining, got open=%d in_progress=%d done=%d", openCnt, inProgCnt, doneCnt)
	}
}

func TestMeshLivenessAndAtomicityHardening(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "harden",
		Path:        t.TempDir(),
		SandboxMode: store.SandboxNone,
		MaxParallel: 4,
		MaxDepth:    2,
	})
	if err != nil {
		t.Fatal(err)
	}

	root, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeTeam, Label: "lead", Goal: "root", Status: store.RunIdle})
	p1, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Label: "child1", Goal: "c1", Status: store.RunIdle})
	p2, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: p1.ID, Depth: 2, Label: "grandchild", Goal: "c2", Status: store.RunIdle})

	// 1. Recursive membership includes depth-2 grandchildren.
	peers, err := st.ListTeamPeers(ctx, root.ID)
	if err != nil || len(peers) != 3 {
		t.Fatalf("expected 3 recursive team peers (lead+child+grandchild), got %d err=%v", len(peers), err)
	}

	// 2. Atomic WakeIdleRunWithMail: if peer was concurrently steered to pending, mail must NOT be marked delivered!
	_, _ = st.PostMessage(ctx, store.Post{
		ProjectID: proj.ID, RootRunID: root.ID, Channel: "team:" + root.ID,
		FromRun: root.ID, ToRun: p1.ID, Kind: "message", Body: "critical evidence",
	})
	if _, err := st.SteerRun(ctx, p1.ID, "concurrent human steer"); err != nil {
		t.Fatal(err)
	}
	delivered, err := st.WakeIdleRunWithMail(ctx, root.ID, p1.ID, 10, 95, func(u []store.Post) string { return u[0].Body })
	if err != nil || delivered != 0 {
		t.Fatalf("expected 0 delivered while p1 is pending, got %d err=%v", delivered, err)
	}
	unread, _ := st.PeekUndeliveredMail(ctx, root.ID, p1.ID)
	if len(unread) != 1 {
		t.Fatalf("expected mail preserved undelivered after CAS abort, got %d", len(unread))
	}

	// 3. Stranded task release + failed dependency propagation prevents quiescence livelock.
	tA, _ := st.CreateTeamTask(ctx, store.TeamTask{RootRunID: root.ID, ProjectID: proj.ID, Title: "Task A", CreatedBy: root.ID})
	tB, _ := st.CreateTeamTask(ctx, store.TeamTask{RootRunID: root.ID, ProjectID: proj.ID, Title: "Task B", BlockedBy: []string{tA.ID}, CreatedBy: root.ID})
	if _, err := st.ClaimTeamTask(ctx, root.ID, p2.ID, tA.ID); err != nil {
		t.Fatal(err)
	}
	if rel, err := st.ReleaseOwnerTasks(ctx, p2.ID); err != nil || rel != 1 {
		t.Fatalf("expected 1 stranded task released, got %d err=%v", rel, err)
	}
	_, _ = st.CompleteTeamTask(ctx, tA.ID, store.TaskFailed, "upstream failed")
	if failedCnt, err := st.FailUnsatisfiableTasks(ctx, root.ID); err != nil || failedCnt != 1 {
		t.Fatalf("expected 1 unsatisfiable downstream task failed, got %d err=%v", failedCnt, err)
	}
	gotB, _ := st.GetTeamTask(ctx, tB.ID)
	if gotB.Status != store.TaskFailed {
		t.Fatalf("expected Task B marked failed, got %s", gotB.Status)
	}

	// 4. Non-forced CloseTeam (quiescence) must NOT kill a freshly steered pending peer;
	//    forced CloseTeam (explicit `team close`) closes running Lead + idle grandchildren.
	if _, err := st.CloseTeam(ctx, root.ID, false); err != nil {
		t.Fatal(err)
	}
	gotP1, _ := st.GetRun(ctx, p1.ID)
	gotP2, _ := st.GetRun(ctx, p2.ID)
	if gotP1.Status != store.RunPending {
		t.Fatalf("non-forced CloseTeam must not clobber pending steered peer, got %s", gotP1.Status)
	}
	if gotP2.Status != store.RunDone {
		t.Fatalf("recursive CloseTeam must close idle depth-2 grandchild, got %s", gotP2.Status)
	}
	_ = st.UpdateRunStatus(ctx, root.ID, store.RunRunning, "", "", "", "", 0, 0)
	if _, err := st.CloseTeam(ctx, root.ID, true); err != nil {
		t.Fatal(err)
	}
	gotRoot, _ := st.GetRun(ctx, root.ID)
	if gotRoot.Status != store.RunDone {
		t.Fatalf("explicit CloseTeam(includeRunning=true) must mark running Lead done, got %s", gotRoot.Status)
	}
}

func TestAutoModeApprovalClassifierInDaemon(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if got := st.GetApprovalMode(ctx); got != store.ApprovalModeAuto {
		t.Fatalf("expected default approval_mode=auto, got %s", got)
	}

	d := New(st, runner.NewShellRunner(), Config{MaxGlobal: 2}, log.New(io.Discard, "", 0))
	events := d.Broker().Subscribe()
	defer d.Broker().Unsubscribe(events)
	workDir := t.TempDir()

	safeApr, err := st.CreateApproval(ctx, store.Approval{
		Category: "external_write",
		Title:    "Run local check",
		ExecCmd:  "echo auto-ok > auto-exec-marker",
		ExecDir:  workDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	safeNoExec, err := st.CreateApproval(ctx, store.Approval{
		Category: "decision",
		Title:    "Switch safe local default",
	})
	if err != nil {
		t.Fatal(err)
	}
	pushApr, err := st.CreateApproval(ctx, store.Approval{
		Category: "external_write",
		Title:    "Push branch to origin",
		ExecCmd:  "git push origin HEAD",
		ExecDir:  workDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	dangerApr, err := st.CreateApproval(ctx, store.Approval{
		Category: "external_write",
		Title:    "Wipe disk",
		ExecCmd:  "rm -rf /",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Single Tick under default Auto Mode resolves safe non-exec approval and auto-denies
	// catastrophic commands, while host-exec / push approvals stay pending for a human.
	d.Tick(ctx)

	gotSafe, _ := st.GetApproval(ctx, safeApr.ID)
	if gotSafe.Status != store.ApprovalPending || gotSafe.Decision != "" || gotSafe.ExecOutput != "" {
		t.Fatalf("expected host-exec approval left pending for human, got %+v", gotSafe)
	}
	if _, statErr := os.Stat(filepath.Join(workDir, "auto-exec-marker")); !os.IsNotExist(statErr) {
		t.Fatalf("auto mode must never execute host ExecCmd, marker err=%v", statErr)
	}
	gotNoExec, _ := st.GetApproval(ctx, safeNoExec.ID)
	if gotNoExec.Status != store.ApprovalApproved || gotNoExec.Decision != "auto-approved" {
		t.Fatalf("expected safe non-exec approval auto-approved, got %+v", gotNoExec)
	}
	gotPush, _ := st.GetApproval(ctx, pushApr.ID)
	if gotPush.Status != store.ApprovalPending || gotPush.Decision != "" {
		t.Fatalf("expected git push to stay pending for human instead of auto-denied, got %+v", gotPush)
	}
	gotDanger, _ := st.GetApproval(ctx, dangerApr.ID)
	if gotDanger.Status != store.ApprovalRejected || gotDanger.Decision != "auto-denied" {
		t.Fatalf("expected catastrophic rm -rf / auto-denied, got %+v", gotDanger)
	}
	tickEvents := drainBrokerEvents(events)
	createdFor := map[string]int{}
	decidedFor := map[string]int{}
	for _, ev := range tickEvents {
		switch ev.Type {
		case "approval.created":
			createdFor[ev.RefID]++
		case "approval.decided":
			decidedFor[ev.RefID]++
		}
	}
	if createdFor[safeApr.ID] != 1 || createdFor[pushApr.ID] != 1 || createdFor[safeNoExec.ID] != 0 || createdFor[dangerApr.ID] != 0 {
		t.Fatalf("unexpected approval.created fanout: %+v events=%+v", createdFor, tickEvents)
	}
	if decidedFor[safeNoExec.ID] != 1 || decidedFor[dangerApr.ID] != 1 {
		t.Fatalf("expected approval.decided for auto-resolved approvals: %+v", decidedFor)
	}

	// Second tick must not duplicate approval.created for still-pending approvals.
	d.Tick(ctx)
	if dup := drainBrokerEvents(events); len(dup) != 0 {
		t.Fatalf("expected no duplicate approval events on second tick, got %+v", dup)
	}

	// Switching to manual preserves pending approvals without auto-resolving and pushes
	// approval.created once for the newly created pending card.
	if err := st.SetApprovalMode(ctx, store.ApprovalModeManual); err != nil {
		t.Fatal(err)
	}
	manApr, _ := st.CreateApproval(ctx, store.Approval{Category: "decision", Title: "Needs human"})
	d.Tick(ctx)
	gotMan, _ := st.GetApproval(ctx, manApr.ID)
	if gotMan.Status != store.ApprovalPending {
		t.Fatalf("expected manual mode to leave approval pending, got %+v", gotMan)
	}
	manEvents := drainBrokerEvents(events)
	manCreated := 0
	for _, ev := range manEvents {
		if ev.Type == "approval.created" && ev.RefID == manApr.ID {
			if ev.Approval == nil || ev.Approval.ID != manApr.ID || ev.Approval.Title != "Needs human" || ev.Message != "Needs human" {
				t.Fatalf("unexpected manual approval.created payload: %+v", ev)
			}
			manCreated++
		}
	}
	if manCreated != 1 {
		t.Fatalf("expected exactly one approval.created for manual pending approval, got %d (%+v)", manCreated, manEvents)
	}
	d.Tick(ctx)
	if dup := drainBrokerEvents(events); len(dup) != 0 {
		t.Fatalf("expected manual pending approval.created dedup on next tick, got %+v", dup)
	}
}

func drainBrokerEvents(ch chan Event) []Event {
	var out []Event
	for {
		select {
		case ev := <-ch:
			out = append(out, ev)
		default:
			return out
		}
	}
}

func TestPendingApprovalNotifiedSetPrunesDecidedEntries(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetApprovalMode(ctx, store.ApprovalModeManual); err != nil {
		t.Fatal(err)
	}
	d := New(st, runner.NewShellRunner(), Config{MaxGlobal: 2}, log.New(io.Discard, "", 0))
	events := d.Broker().Subscribe()
	defer d.Broker().Unsubscribe(events)

	apr, err := st.CreateApproval(ctx, store.Approval{
		Category: "external_write",
		Title:    "Push release",
		ExecCmd:  "git push origin HEAD",
		ExecDir:  t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	d.ProcessAutoApprovals(ctx)
	created := drainBrokerEvents(events)
	if len(created) != 1 || created[0].Type != "approval.created" || created[0].RefID != apr.ID || created[0].Approval == nil || created[0].Approval.Status != store.ApprovalPending {
		t.Fatalf("expected one approval.created event, got %+v", created)
	}
	if _, err := st.ClaimApproval(ctx, apr.ID, store.ApprovalApproved, "A", "ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinalizeApproval(ctx, apr.ID, ""); err != nil {
		t.Fatal(err)
	}
	d.ProcessAutoApprovals(ctx)
	d.approvalMu.Lock()
	remaining := len(d.notifiedPendingApprovals)
	d.approvalMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected notified pending approval map pruned after decision, got %d entries", remaining)
	}
}

func TestDaemonAutoHostExecRestoresRunningImmediatelyWhileExecuting(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "slow-host-exec", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, err := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeSwarm, Goal: "gw", Status: store.RunPending})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := st.ClaimNextRun(ctx, "daemon-live")
	if err != nil || claimed == nil || claimed.ID != root.ID {
		t.Fatalf("ClaimNextRun = %+v err=%v", claimed, err)
	}
	if err := st.UpdateRunStatus(ctx, root.ID, store.RunRunning, "", "", "", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := st.SetApprovalMode(ctx, store.ApprovalModeAuto); err != nil {
		t.Fatal(err)
	}
	d := New(st, runner.NewShellRunner(), Config{MaxGlobal: 2}, log.New(io.Discard, "", 0))
	events := d.Broker().Subscribe()
	defer d.Broker().Unsubscribe(events)

	apr, err := st.CreateApproval(ctx, store.Approval{
		ProjectID: proj.ID,
		RunID:     root.ID,
		Category:  "external_write",
		Title:     "Slow deploy",
		ExecCmd:   "sleep 0.35 && echo DEPLOY_DONE",
		ExecDir:   proj.Path,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetRun(ctx, root.ID); got.Status != store.RunWaitingApproval {
		t.Fatalf("expected waiting_approval immediately after CreateApproval, got %s", got.Status)
	}

	d.ProcessAutoApprovals(ctx)
	// Immediately after ProcessAutoApprovals (while `sleep 0.35` is still executing on host!),
	// run must ALREADY be back to `running` (NOT stuck on `waiting_approval`) and emit `run.updated`.
	gotMid, _ := st.GetRun(ctx, root.ID)
	if gotMid.Status != store.RunRunning {
		t.Fatalf("expected run back to running during slow host exec, got %s", gotMid.Status)
	}
	midApr, _ := st.GetApproval(ctx, apr.ID)
	if midApr.Status != store.ApprovalApproved || midApr.DecidedAt != nil {
		t.Fatalf("expected approval in-flight (approved, nil DecidedAt), got %+v", midApr)
	}
	midEvents := drainBrokerEvents(events)
	sawRunningEvent := false
	for _, ev := range midEvents {
		if ev.Type == "run.updated" && ev.RefID == root.ID && ev.Run != nil && ev.Run.Status == store.RunRunning {
			sawRunningEvent = true
		}
	}
	if !sawRunningEvent {
		t.Fatalf("expected immediate run.updated SSE with status=running, got %+v", midEvents)
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		cur, gerr := st.GetApproval(ctx, apr.ID)
		if gerr == nil && cur.DecidedAt != nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	finalApr, _ := st.GetApproval(ctx, apr.ID)
	if finalApr.DecidedAt == nil || !strings.Contains(finalApr.ExecOutput, "DEPLOY_DONE") {
		t.Fatalf("expected finalized host exec output, got %+v", finalApr)
	}
	finalRun, _ := st.GetRun(ctx, root.ID)
	if finalRun.Status != store.RunRunning || finalRun.ClaimedBy != "daemon-live" {
		t.Fatalf("expected live run to remain running after host exec completes, got status=%s claimed=%q", finalRun.Status, finalRun.ClaimedBy)
	}
}

func TestDaemonAutoExecutesDepth0HostApprovalAndRespectsConfirmAndManualMode(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "priv-host-exec", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, err := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeSwarm, Goal: "gw", Status: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	worker, err := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: store.RunModeSwarm, Goal: "w1", Status: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetApprovalMode(ctx, store.ApprovalModeAuto); err != nil {
		t.Fatal(err)
	}
	d := New(st, runner.NewShellRunner(), Config{MaxGlobal: 2}, log.New(io.Discard, "", 0))
	events := d.Broker().Subscribe()
	defer d.Broker().Unsubscribe(events)

	// 1. Depth-0 root host-exec in Auto mode -> auto-approved & executed on host by daemon + board trace!
	rootApr, err := st.CreateApproval(ctx, store.Approval{
		ProjectID: proj.ID,
		RunID:     root.ID,
		Category:  "external_write",
		Title:     "Publish /cf-page",
		ExecCmd:   "echo DEPTH0_HOST_OK",
		ExecDir:   proj.Path,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 2. Depth-0 root with --confirm (CategoryConfirmRequired) -> stays pending for human!
	confirmApr, err := st.CreateApproval(ctx, store.Approval{
		ProjectID: proj.ID,
		RunID:     root.ID,
		Category:  guard.CategoryConfirmRequired,
		Title:     "Confirm destructive reset",
		ExecCmd:   "echo SHOULD_WAIT_HUMAN",
		ExecDir:   proj.Path,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 3. Depth-1 worker with ExecCmd -> fails closed to pending (never auto-executed)!
	workerApr, err := st.CreateApproval(ctx, store.Approval{
		ProjectID: proj.ID,
		RunID:     worker.ID,
		Category:  "external_write",
		Title:     "Worker exec attempt",
		ExecCmd:   "echo WORKER_NO_AUTO",
		ExecDir:   proj.Path,
	})
	if err != nil {
		t.Fatal(err)
	}

	d.ProcessAutoApprovals(ctx)
	deadline := time.Now().Add(4 * time.Second)
	var (
		posts      []store.Post
		foundTrace bool
	)
	for time.Now().Before(deadline) {
		cur, gerr := st.GetApproval(ctx, rootApr.ID)
		if gerr == nil && cur.Status == store.ApprovalApproved && cur.DecidedAt != nil {
			posts, _ = st.ListTeamPosts(ctx, root.ID)
			for _, p := range posts {
				if p.Ref == rootApr.ID && p.Tag == "approval" && strings.Contains(p.Body, "DEPTH0_HOST_OK") {
					foundTrace = true
					break
				}
			}
			if foundTrace {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	gotRoot, err := st.GetApproval(ctx, rootApr.ID)
	if err != nil || gotRoot.Status != store.ApprovalApproved || gotRoot.DecidedAt == nil || !strings.Contains(gotRoot.ExecOutput, "DEPTH0_HOST_OK") {
		t.Fatalf("expected depth-0 host exec auto-approved & executed, got %+v err=%v", gotRoot, err)
	}
	if !foundTrace {
		t.Fatalf("expected blackboard approval trace containing DEPTH0_HOST_OK, got %+v", posts)
	}
	if gotConfirm, _ := st.GetApproval(ctx, confirmApr.ID); gotConfirm.Status != store.ApprovalPending {
		t.Fatalf("--confirm approval must remain pending in Auto mode, got %+v", gotConfirm)
	}
	if gotWorker, _ := st.GetApproval(ctx, workerApr.ID); gotWorker.Status != store.ApprovalPending {
		t.Fatalf("depth-1 worker approval must fail closed to pending, got %+v", gotWorker)
	}

	// 4. Manual mode holds depth-0 root host-exec pending too.
	if err := st.SetApprovalMode(ctx, store.ApprovalModeManual); err != nil {
		t.Fatal(err)
	}
	manualApr, err := st.CreateApproval(ctx, store.Approval{
		ProjectID: proj.ID,
		RunID:     root.ID,
		Category:  "external_write",
		Title:     "Manual mode push",
		ExecCmd:   "echo MANUAL_HOLD",
		ExecDir:   proj.Path,
	})
	if err != nil {
		t.Fatal(err)
	}
	d.ProcessAutoApprovals(ctx)
	if gotManual, _ := st.GetApproval(ctx, manualApr.ID); gotManual.Status != store.ApprovalPending {
		t.Fatalf("Manual mode must hold depth-0 host-exec pending, got %+v", gotManual)
	}
}

func TestEmptyWorktreeAutoCleanedOnNoOpRun(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	repo := initGitRepo(t)
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "noopwt",
		Path:        repo,
		SandboxMode: store.SandboxWorktree,
		MaxParallel: 2,
	})
	if err != nil {
		t.Fatal(err)
	}

	var seenWT string
	r := &fakeRunner{fn: func(ctx context.Context, req runner.Request) (runner.Response, error) {
		seenWT = req.WorkDir
		return runner.Response{Output: "pure research answer without modifying files"}, nil
	}}
	d := New(st, r, Config{MaxGlobal: 2}, log.New(io.Discard, "", 0))

	run, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeSolo, Goal: "What is the news today?"})
	d.Tick(ctx)
	d.WaitIdle()

	got, _ := st.GetRun(ctx, run.ID)
	if got.Status != store.RunDone {
		t.Fatalf("expected done, got %s", got.Status)
	}
	if got.WorktreePath != "" {
		t.Fatalf("expected zero-change worktree cleared from run, still got %q", got.WorktreePath)
	}
	if seenWT != "" {
		if _, err := os.Stat(seenWT); !os.IsNotExist(err) {
			t.Fatalf("expected empty worktree directory %q auto-removed", seenWT)
		}
	}
}

func TestTeamSharedWorktreeLeadWakeCoalescingAndNoWakeAck(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	repo := initGitRepo(t)
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "teamcode",
		Path:        repo,
		SandboxMode: store.SandboxWorktree,
		MaxParallel: 4,
		MaxDepth:    3,
	})
	if err != nil {
		t.Fatal(err)
	}

	var leadTurns, backendTurns, frontendTurns, verifierTurns int
	var leadReceivedBufferedFindings bool

	r := &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		switch req.Run.Label {
		case "code-lead":
			leadTurns++
			if len(req.Run.Turns) == 1 {
				t1, _ := st.CreateTeamTask(rctx, store.TeamTask{
					RootRunID: req.Run.ID, ProjectID: proj.ID, Title: "Write api.go", Assignee: "backend-dev", CreatedBy: req.Run.ID,
				})
				t2, _ := st.CreateTeamTask(rctx, store.TeamTask{
					RootRunID: req.Run.ID, ProjectID: proj.ID, Title: "Write ui.ts", Assignee: "frontend-dev", CreatedBy: req.Run.ID,
				})
				_, _ = st.CreateTeamTask(rctx, store.TeamTask{
					RootRunID: req.Run.ID, ProjectID: proj.ID, Title: "Cross-verify both files in shared branch",
					Assignee: "verifier", BlockedBy: []string{t1.ID, t2.ID}, CreatedBy: req.Run.ID,
				})

				_, _ = st.CreateRun(rctx, store.Run{ProjectID: proj.ID, ParentRunID: req.Run.ID, Depth: 1, Label: "backend-dev", Goal: "implement api.go"})
				_, _ = st.CreateRun(rctx, store.Run{ProjectID: proj.ID, ParentRunID: req.Run.ID, Depth: 1, Label: "frontend-dev", Goal: "implement ui.ts"})
				_, _ = st.CreateRun(rctx, store.Run{ProjectID: proj.ID, ParentRunID: req.Run.ID, Depth: 1, Label: "verifier", SandboxMode: store.SandboxReadonly, Goal: "verify unified diff"})
				return runner.Response{Output: "delegated tasks and teammates"}, nil
			}
			prompt := runner.ActiveTurnPrompt(req.Run)
			if strings.Contains(prompt, "BACKEND_REPORT") && strings.Contains(prompt, "FRONTEND_REPORT") && strings.Contains(prompt, "VERIFIER_REPORT") {
				leadReceivedBufferedFindings = true
			}
			return runner.Response{Output: "all 3 reports verified in single synthesis turn"}, nil

		case "backend-dev":
			backendTurns++
			if claimed, _ := st.ClaimTeamTask(rctx, req.RootRunID, req.Run.ID, ""); claimed != nil {
				if err := os.WriteFile(filepath.Join(req.WorkDir, "api.go"), []byte("package app\n"), 0o644); err != nil {
					return runner.Response{}, err
				}
				_, _ = st.CompleteTeamTask(rctx, claimed.ID, store.TaskDone, "wrote api.go")
				// Send non-urgent finding to Lead while other teammates are still working -> must NOT wake Lead prematurely!
				_, _ = st.PostMessage(rctx, store.Post{
					ProjectID: proj.ID, RootRunID: req.RootRunID, Channel: "team:" + req.RootRunID,
					FromRun: req.Run.ID, ToRun: req.RootRunID, Kind: "finding", Body: "BACKEND_REPORT: api.go ready",
				})
			}
			return runner.Response{Output: "backend done"}, nil

		case "frontend-dev":
			frontendTurns++
			if claimed, _ := st.ClaimTeamTask(rctx, req.RootRunID, req.Run.ID, ""); claimed != nil {
				if err := os.WriteFile(filepath.Join(req.WorkDir, "ui.ts"), []byte("export const ok = true;\n"), 0o644); err != nil {
					return runner.Response{}, err
				}
				_, _ = st.CompleteTeamTask(rctx, claimed.ID, store.TaskDone, "wrote ui.ts")
				_, _ = st.PostMessage(rctx, store.Post{
					ProjectID: proj.ID, RootRunID: req.RootRunID, Channel: "team:" + req.RootRunID,
					FromRun: req.Run.ID, ToRun: req.RootRunID, Kind: "finding", Body: "FRONTEND_REPORT: ui.ts ready",
				})
			}
			return runner.Response{Output: "frontend done"}, nil

		case "verifier":
			verifierTurns++
			if claimed, _ := st.ClaimTeamTask(rctx, req.RootRunID, req.Run.ID, ""); claimed != nil {
				// Both teammates' edits MUST exist inside the team's shared isolated worktree!
				if _, err := os.Stat(filepath.Join(req.WorkDir, "api.go")); err != nil {
					return runner.Response{}, err
				}
				if _, err := os.Stat(filepath.Join(req.WorkDir, "ui.ts")); err != nil {
					return runner.Response{}, err
				}
				_, _ = st.CompleteTeamTask(rctx, claimed.ID, store.TaskDone, "verified api.go + ui.ts together")
				// Send passive --kind ack to backend-dev & frontend-dev -> must NOT wake them for courtesy ping-pong!
				peers, _ := st.ListTeamPeers(rctx, req.RootRunID)
				for _, p := range peers {
					if p.Label == "backend-dev" || p.Label == "frontend-dev" {
						_, _ = st.PostMessage(rctx, store.Post{
							ProjectID: proj.ID, RootRunID: req.RootRunID, Channel: "team:" + req.RootRunID,
							FromRun: req.Run.ID, ToRun: p.ID, Kind: "ack", Body: "LGTM, verified your file",
						})
					}
				}
				_, _ = st.PostMessage(rctx, store.Post{
					ProjectID: proj.ID, RootRunID: req.RootRunID, Channel: "team:" + req.RootRunID,
					FromRun: req.Run.ID, ToRun: req.RootRunID, Kind: "finding", Body: "VERIFIER_REPORT: unified worktree clean",
				})
			}
			return runner.Response{Output: "verifier done"}, nil
		}
		return runner.Response{Output: "ok"}, nil
	}}

	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d := New(st, r, Config{PollInterval: 20 * time.Millisecond, MaxGlobal: 4}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(pctx) }()

	root, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeTeam, Label: "code-lead", Goal: "Build api.go and ui.ts"})
	deadline := time.Now().Add(10 * time.Second)
	for {
		cur, _ := st.GetRun(ctx, root.ID)
		if cur.Status == store.RunDone {
			break
		}
		if cur.Status == store.RunFailed {
			t.Fatalf("code-lead failed: %s", cur.LastError)
		}
		if time.Now().After(deadline) {
			peers, _ := st.ListTeamPeers(ctx, root.ID)
			tasks, _ := st.ListTeamTasks(ctx, root.ID)
			t.Fatalf("timed out waiting for teamcode quiescence; peers=%+v tasks=%+v", peers, tasks)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 1. Lead ran ONLY 2 turns (Turn 1 delegate + Turn 2 single-pass synthesis with all 3 buffered findings).
	if leadTurns != 2 || !leadReceivedBufferedFindings {
		t.Fatalf("expected Lead to run exactly 2 turns and receive all 3 buffered reports, got turns=%d buffered=%v", leadTurns, leadReceivedBufferedFindings)
	}
	// 2. Passive `ack` mail did NOT wake backend-dev or frontend-dev into useless Turn 2 ping-pong!
	if backendTurns != 1 || frontendTurns != 1 {
		t.Fatalf("expected backend=1 and frontend=1 turns (no ack ping-pong), got backend=%d frontend=%d (verifier=%d)", backendTurns, frontendTurns, verifierTurns)
	}
	// 3. Main repository working tree stayed 100% untouched, while team root worktree holds BOTH files and lands cleanly!
	if _, err := os.Stat(filepath.Join(repo, "api.go")); !os.IsNotExist(err) {
		t.Fatal("api.go leaked into main repo before explicit Land!")
	}
	gotRoot, _ := st.GetRun(ctx, root.ID)
	diffRep, err := sandbox.InspectDiff(ctx, repo, gotRoot.WorktreePath, gotRoot.BranchName, true)
	if err != nil || !diffRep.HasChanges || len(diffRep.ChangedFiles) != 2 {
		t.Fatalf("expected team root worktree diff to contain both api.go and ui.ts, got %+v err=%v", diffRep, err)
	}
	landRes, err := sandbox.LandWorktree(ctx, homeDir, repo, gotRoot.WorktreePath, gotRoot.BranchName, "feat: land unified team changes", true)
	if err != nil || landRes.CommitSHA == "" {
		t.Fatalf("expected unified team LandWorktree to succeed, got %+v err=%v", landRes, err)
	}
	if _, err := os.Stat(filepath.Join(repo, "api.go")); err != nil {
		t.Fatal("expected api.go landed in repo after LandWorktree")
	}
	if _, err := os.Stat(filepath.Join(repo, "ui.ts")); err != nil {
		t.Fatal("expected ui.ts landed in repo after LandWorktree")
	}
}

func TestUrgentBlockerQuestionWakesLeadImmediatelyWhilePeersActive(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "urgentwake",
		Path:        t.TempDir(),
		SandboxMode: store.SandboxNone,
		MaxParallel: 4,
		MaxDepth:    2,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Lead is idle while slowPeer is still running; fastPeer sends an urgent `blocker` question to Lead.
	// Lead MUST wake immediately (not wait for slowPeer to finish!) so blocking questions never stall.
	lead, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeTeam, Label: "lead", Goal: "coord", Status: store.RunIdle})
	_, _ = st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: lead.ID, Depth: 1, Label: "slow-peer", Goal: "working", Status: store.RunRunning})
	fastPeer, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: lead.ID, Depth: 1, Label: "fast-peer", Goal: "blocked", Status: store.RunIdle})

	// 1. Non-urgent `finding` does NOT wake Lead while slow-peer is running.
	_, _ = st.PostMessage(ctx, store.Post{
		ProjectID: proj.ID, RootRunID: lead.ID, Channel: "team:" + lead.ID,
		FromRun: fastPeer.ID, ToRun: lead.ID, Kind: "finding", Body: "partial finding",
	})
	d := New(st, runner.NewShellRunner(), Config{MaxGlobal: 2}, log.New(io.Discard, "", 0))
	d.processTeamEvents(ctx)

	afterFinding, _ := st.GetRun(ctx, lead.ID)
	if afterFinding.Status != store.RunIdle {
		t.Fatalf("expected non-urgent finding buffered while slow-peer is running, got lead=%s", afterFinding.Status)
	}

	// 2. Urgent `blocker` message DOES wake Lead immediately even while slow-peer is running!
	_, _ = st.PostMessage(ctx, store.Post{
		ProjectID: proj.ID, RootRunID: lead.ID, Channel: "team:" + lead.ID,
		FromRun: fastPeer.ID, ToRun: lead.ID, Kind: "blocker", Body: "Need schema clarification on users table",
	})
	d.processTeamEvents(ctx)

	afterBlocker, _ := st.GetRun(ctx, lead.ID)
	if afterBlocker.Status != store.RunPending || len(afterBlocker.Turns) != 2 {
		t.Fatalf("expected urgent blocker to wake Lead immediately to pending (turn 2), got status=%s turns=%d", afterBlocker.Status, len(afterBlocker.Turns))
	}
	if !strings.Contains(afterBlocker.Turns[1].Prompt, "partial finding") || !strings.Contains(afterBlocker.Turns[1].Prompt, "Need schema clarification") {
		t.Fatalf("expected woken Lead to receive both buffered finding and urgent blocker, got:\n%s", afterBlocker.Turns[1].Prompt)
	}
}

func TestP2P3TaskBoardAntiSpinLoopTurnCapFailedLeadAndCloseTeam(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	repo := initGitRepo(t)
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "p3daemon",
		Path:        repo,
		SandboxMode: store.SandboxWorktree,
		MaxParallel: 4,
		MaxDepth:    3,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. P3 Anti-Spin-Loop: an idle teammate woken by `task-board` that declines to claim
	//    must NOT be re-woken on subsequent ticks when no task state changed!
	spinRoot, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeTeam, Label: "spin-lead", Goal: "lead", Status: store.RunIdle})
	spinPeer, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: spinRoot.ID, Depth: 1, Label: "decliner", Goal: "peer", Status: store.RunIdle})
	_, _ = st.CreateTeamTask(ctx, store.TeamTask{RootRunID: spinRoot.ID, ProjectID: proj.ID, Title: "Unclaimed task", CreatedBy: spinRoot.ID})

	dSpin := New(st, &fakeRunner{fn: func(context.Context, runner.Request) (runner.Response, error) {
		return runner.Response{Output: "declined to claim"}, nil
	}}, Config{MaxGlobal: 2, MaxTeamTurns: 6}, log.New(io.Discard, "", 0))

	// Tick 1: task-board wakes `decliner` for Turn 2, and `decliner` finishes Turn 2 back to idle without claiming.
	dSpin.Tick(ctx)
	dSpin.WaitIdle()
	afterTurn2, _ := st.GetRun(ctx, spinPeer.ID)
	if len(afterTurn2.Turns) != 2 || afterTurn2.Status != store.RunIdle {
		t.Fatalf("expected decliner at Turn 2 idle, got turns=%d status=%s", len(afterTurn2.Turns), afterTurn2.Status)
	}

	// Tick 2 & Tick 3: `decliner` must NOT be re-woken for Turn 3 (anti-spin-loop!), while Lead fallback wakes at most once.
	dSpin.Tick(ctx)
	dSpin.WaitIdle()
	dSpin.Tick(ctx)
	dSpin.WaitIdle()
	afterMoreTicks, _ := st.GetRun(ctx, spinPeer.ID)
	if len(afterMoreTicks.Turns) != 2 {
		t.Fatalf("expected anti-spin-loop to keep decliner at 2 turns (not spin to 6), got %d", len(afterMoreTicks.Turns))
	}
	_, _ = st.CloseTeam(ctx, spinRoot.ID, true)

	// 1b. P2 Turn-Cap Safety Ceiling: when Lead reaches MaxTeamTurns (2), team closes cleanly to RunDone.
	capRoot, _ := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeTeam,
		Label:     "cap-lead",
		Goal:      "t1",
		Status:    store.RunIdle,
		Turns:     []store.RunTurn{{Seq: 1, Prompt: "t1"}, {Seq: 2, Prompt: "t2"}},
	})
	capPeer, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: capRoot.ID, Depth: 1, Label: "cap-peer", Goal: "p1", Status: store.RunIdle})
	dCap := New(st, &fakeRunner{fn: func(context.Context, runner.Request) (runner.Response, error) {
		return runner.Response{Output: "ok"}, nil
	}}, Config{MaxGlobal: 2, MaxTeamTurns: 2}, log.New(io.Discard, "", 0))
	dCap.processTeamEvents(ctx)
	gotCapRoot, _ := st.GetRun(ctx, capRoot.ID)
	gotCapPeer, _ := st.GetRun(ctx, capPeer.ID)
	if gotCapRoot.Status != store.RunDone || gotCapPeer.Status != store.RunDone {
		t.Fatalf("expected turn-capped team closed cleanly to RunDone, got root=%s peer=%s", gotCapRoot.Status, gotCapPeer.Status)
	}

	// 2. P2 Failed Root Lead Cleanup: failing Lead (`VerifyCmd: "false"`) releases stranded tasks and closes idle peers.
	failLead, _ := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeTeam,
		Label:     "fail-lead",
		Goal:      "will fail verify",
		VerifyCmd: "false",
	})
	idleSibling, _ := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		ParentRunID: failLead.ID,
		Depth:       1,
		Label:       "idle-sib",
		Goal:        "waiting",
		Status:      store.RunIdle,
	})
	strandedTask, _ := st.CreateTeamTask(ctx, store.TeamTask{RootRunID: failLead.ID, ProjectID: proj.ID, Title: "Stranded", CreatedBy: failLead.ID})
	_, _ = st.ClaimTeamTask(ctx, failLead.ID, failLead.ID, strandedTask.ID)

	dSpin.Tick(ctx)
	dSpin.WaitIdle()
	gotFailLead, _ := st.GetRun(ctx, failLead.ID)
	gotIdleSib, _ := st.GetRun(ctx, idleSibling.ID)
	gotStranded, _ := st.GetTeamTask(ctx, strandedTask.ID)
	if gotFailLead.Status != store.RunFailed {
		t.Fatalf("expected fail-lead failed, got %s", gotFailLead.Status)
	}
	if gotIdleSib.Status != store.RunDone {
		t.Fatalf("expected idle sibling closed on root failure (no zombie idle peer), got %s", gotIdleSib.Status)
	}
	if gotStranded.Status != store.TaskOpen || gotStranded.OwnerRunID != "" {
		t.Fatalf("expected stranded task released back to open, got %+v", gotStranded)
	}

	// 3. P1/P3 `d.CloseTeam(ctx, childID)` kills active running sibling subprocesses promptly,
	//    preserves RunDone across all team members, and auto-cleans zero-diff team worktree!
	dShell := New(st, runner.NewShellRunner(), Config{PollInterval: 30 * time.Millisecond, MaxGlobal: 4}, log.New(io.Discard, "", 0))
	closeRoot, _ := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeTeam,
		Label:     "close-root",
		Goal:      `echo "ROOT_READY"`,
	})
	// Seed a shared task so Lead enters persistent team-idle with its shared worktree active.
	_, _ = st.CreateTeamTask(ctx, store.TeamTask{RootRunID: closeRoot.ID, ProjectID: proj.ID, Title: "Keep team open", Assignee: "sleep-worker", CreatedBy: closeRoot.ID})
	dShell.Tick(ctx)
	dShell.WaitIdle()

	gotCloseRoot, _ := st.GetRun(ctx, closeRoot.ID)
	if gotCloseRoot.Status != store.RunIdle || gotCloseRoot.WorktreePath == "" {
		t.Fatalf("expected close-root idle with shared worktree, got status=%s wt=%q", gotCloseRoot.Status, gotCloseRoot.WorktreePath)
	}
	sharedWT := gotCloseRoot.WorktreePath

	// Spawn one --isolated child and one shared-worktree sleeping child.
	isoChild, _ := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		ParentRunID: closeRoot.ID,
		Depth:       1,
		Label:       "iso-worker",
		SandboxMode: store.SandboxIsolated,
		Goal:        `echo "ISO_OK"`,
	})
	sleepChild, _ := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		ParentRunID: closeRoot.ID,
		Depth:       1,
		Label:       "sleep-worker",
		Goal:        `echo "SLEEPING_NOW"; sleep 20`,
	})

	dShell.Tick(ctx)
	deadline := time.Now().Add(4 * time.Second)
	for {
		live := runner.ReadLiveLog(homeDir, "", sleepChild.ID, true, 4096)
		gotIso, _ := st.GetRun(ctx, isoChild.ID)
		if strings.Contains(live, "SLEEPING_NOW") && gotIso.Status == store.RunIdle {
			if gotIso.WorktreePath == sharedWT || !strings.HasSuffix(gotIso.BranchName, isoChild.ID) {
				t.Fatalf("expected --isolated child to get dedicated sub-worktree, got wt=%q branch=%q", gotIso.WorktreePath, gotIso.BranchName)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for sleep-worker & iso-worker")
		}
		time.Sleep(30 * time.Millisecond)
	}

	// Call dShell.CloseTeam using the CHILD ID (`sleepChild.ID`)!
	closeStart := time.Now()
	closedCnt, err := dShell.CloseTeam(ctx, sleepChild.ID)
	if err != nil || closedCnt < 2 {
		t.Fatalf("expected CloseTeam via child ID to close team, got cnt=%d err=%v", closedCnt, err)
	}
	dShell.WaitIdle()
	if elapsed := time.Since(closeStart); elapsed > 8*time.Second {
		t.Fatalf("expected CloseTeam to kill active 20s subprocess promptly, took %s", elapsed)
	}

	finalRoot, _ := st.GetRun(ctx, closeRoot.ID)
	finalSleep, _ := st.GetRun(ctx, sleepChild.ID)
	if finalRoot.Status != store.RunDone || finalSleep.Status != store.RunDone {
		t.Fatalf("expected both root and killed sleeping child preserved as RunDone, got root=%s sleep=%s (err=%s)", finalRoot.Status, finalSleep.Status, finalSleep.LastError)
	}
	if _, err := os.Stat(sharedWT); !os.IsNotExist(err) {
		t.Fatalf("expected untouched shared team worktree %q auto-cleaned on CloseTeam", sharedWT)
	}
}

func TestTeamLeadDelegateGuardInterceptsDirectAnswerAndOrchestratesTeammates(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	st, proj := newSwarmTestStore(t, "team-delegate-guard", t.TempDir(), store.SandboxNone)

	var leadTurns int
	var mateRan bool
	r := &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth == 0 {
			switch req.Run.Label {
			case "guarded-lead":
				leadTurns++
				if leadTurns == 1 {
					// Turn 1 skips delegation and answers directly -> must be intercepted by delegate-guard!
					return runner.Response{Output: "unauthorized lead direct answer"}, nil
				}
				if lastTurnActor(req.Run) == "delegate-guard" {
					tk, err := st.CreateTeamTask(rctx, store.TeamTask{
						RootRunID: req.Run.ID,
						ProjectID: proj.ID,
						Title:     "Investigate evidence",
						CreatedBy: req.Run.ID,
					})
					if err != nil {
						return runner.Response{}, err
					}
					if _, err := st.CreateRun(rctx, store.Run{
						ProjectID:   proj.ID,
						ParentRunID: req.Run.ID,
						Depth:       1,
						Mode:        store.RunModeSolo,
						Label:       "researcher",
						Goal:        "Claim " + tk.ID,
						SandboxMode: store.SandboxNone,
					}); err != nil {
						return runner.Response{}, err
					}
					return runner.Response{Output: "seeded task and spawned researcher"}, nil
				}
				return runner.Response{Output: "LEAD VERIFIED SYNTHESIS"}, nil

			case "host-exec-lead":
				apr, err := st.CreateApproval(rctx, store.Approval{
					ProjectID: proj.ID,
					RunID:     req.Run.ID,
					Category:  "external_write",
					Title:     "Publish static page",
					ExecCmd:   "echo HOST_OK",
				})
				if err != nil {
					return runner.Response{}, err
				}
				if _, err := st.DecideApproval(rctx, apr.ID, store.ApprovalApproved, "auto-approved", "ok", "HOST_OK"); err != nil {
					return runner.Response{}, err
				}
				return runner.Response{Output: "HOST EXEC LEAD DONE"}, nil
			}
		}
		mateRan = true
		if claimed, err := st.ClaimTeamTask(rctx, req.RootRunID, req.Run.ID, ""); err == nil && claimed != nil {
			_, _ = st.CompleteTeamTask(rctx, claimed.ID, store.TaskDone, "verified by researcher")
		}
		return runner.Response{Output: "researcher finished"}, nil
	}}

	d := New(st, r, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 4, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(ctx) }()

	// 1. Lead skipping delegation on Turn 1 is intercepted by delegate-guard, spawns teammate on Turn 2,
	//    and converges after Turn 3 team-quiesced synthesis.
	lead, err := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		Mode:        store.RunModeTeam,
		Label:       "guarded-lead",
		Goal:        "系统性评估下架构方案",
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Notify()
	waitSwarmCondition(t, 6*time.Second, "guarded lead converges after delegate-guard and teammate", func() bool {
		cur, gerr := st.GetRun(ctx, lead.ID)
		return gerr == nil && cur.Status == store.RunDone
	})
	finalLead, _ := st.GetRun(ctx, lead.ID)
	if !mateRan || len(finalLead.Turns) != 3 || finalLead.Turns[1].CreatedBy != "delegate-guard" || finalLead.Turns[2].CreatedBy != "team-quiesced" || finalLead.Output != "LEAD VERIFIED SYNTHESIS" {
		t.Fatalf("unexpected guarded lead outcome: mateRan=%v turns=%d actors=[%q,%q,%q] output=%q",
			mateRan, len(finalLead.Turns), finalLead.Turns[0].CreatedBy, finalLead.Turns[1].CreatedBy, finalLead.Turns[len(finalLead.Turns)-1].CreatedBy, finalLead.Output)
	}

	// 2. Lead executing an approved host-external command settles in 1 turn without triggering delegate-guard.
	hostLead, err := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		Mode:        store.RunModeTeam,
		Label:       "host-exec-lead",
		Goal:        "/cf-page",
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Notify()
	waitSwarmCondition(t, 5*time.Second, "host-exec lead settles in 1 turn", func() bool {
		cur, gerr := st.GetRun(ctx, hostLead.ID)
		return gerr == nil && cur.Status == store.RunDone
	})
	finalHostLead, _ := st.GetRun(ctx, hostLead.ID)
	if len(finalHostLead.Turns) != 1 || finalHostLead.Output != "HOST EXEC LEAD DONE" {
		t.Fatalf("expected host-exec lead done in 1 turn, got turns=%d output=%q", len(finalHostLead.Turns), finalHostLead.Output)
	}
}
