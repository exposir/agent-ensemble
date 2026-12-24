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

	"github.com/exposir/agent-ensemble/internal/runner"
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

	// Second run should hit the $1.00 budget ceiling and create a human approval.
	r2, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Goal: "Should stop on budget"})
	d.Tick(ctx)
	d.WaitIdle()

	got2, _ := st.GetRun(ctx, r2.ID)
	if got2.Status != store.RunFailed || !strings.Contains(got2.LastError, "budget ceiling") {
		t.Fatalf("expected budget ceiling stop, got status=%s err=%q", got2.Status, got2.LastError)
	}
	aprs, _ := st.ListApprovals(ctx, store.ApprovalPending, 10)
	if len(aprs) != 1 || aprs[0].Category != "budget_limit" {
		t.Fatalf("expected 1 budget_limit approval, got %+v", aprs)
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

	parent, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Goal: "make change"})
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

func TestTeamConvergenceGateDeadlockFreedomAndCrashRecovery(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Intentionally set MaxParallel=1 to prove a waiting Team Lead never deadlocks its own spawned teammates!
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "teamgate",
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

	// 2. Team convergence gate + MaxParallel=1 parent-child deadlock freedom.
	r := &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth > 0 {
			return runner.Response{Output: "teammate findings for " + req.Run.Label}, nil
		}
		// Turn 1: Lead forgets to spawn teammates or record decision -> EnforceTeamGate must auto-steer it!
		if len(req.Run.Turns) == 1 {
			return runner.Response{Output: "premature solo answer"}, nil
		}
		// Turn 2 (woken by team-gate): Lead spawns 2 teammates, waits for both while occupying the project,
		// and records an autonomous decision without human intervention.
		c1, err := st.CreateRun(rctx, store.Run{ProjectID: proj.ID, ParentRunID: req.Run.ID, Depth: 1, Label: "proposer", Goal: "propose"})
		if err != nil {
			return runner.Response{}, err
		}
		c2, err := st.CreateRun(rctx, store.Run{ProjectID: proj.ID, ParentRunID: req.Run.ID, Depth: 1, Label: "skeptic", Goal: "challenge"})
		if err != nil {
			return runner.Response{}, err
		}
		// Block until both children complete (proving MaxParallel=1 does not deadlock!).
		deadline := time.Now().Add(5 * time.Second)
		for {
			g1, _ := st.GetRun(rctx, c1.ID)
			g2, _ := st.GetRun(rctx, c2.ID)
			if g1.Status == store.RunDone && g2.Status == store.RunDone {
				break
			}
			if time.Now().After(deadline) {
				return runner.Response{}, context.DeadlineExceeded
			}
			time.Sleep(25 * time.Millisecond)
		}
		_, err = st.PostMessage(rctx, store.Post{
			ProjectID: proj.ID,
			RootRunID: req.Run.ID,
			Channel:   "team:" + req.Run.ID,
			FromRun:   req.Run.ID,
			Kind:      "decision",
			Body:      "最终决策：采纳无锁分片方案",
		})
		if err != nil {
			return runner.Response{}, err
		}
		return runner.Response{Output: "converged team solution"}, nil
	}}

	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d := New(st, r, Config{PollInterval: 25 * time.Millisecond, MaxGlobal: 4, EnforceTeamGate: true}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(pctx) }()

	root, err := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeTeam, Goal: "Design lock-free shard map"})
	if err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(8 * time.Second)
	for {
		cur, _ := st.GetRun(ctx, root.ID)
		if cur.Status == store.RunDone && st.HasDecisionPost(ctx, root.ID) {
			if cur.AutoSteered != 1 || len(cur.Turns) != 2 {
				t.Fatalf("expected 1 team-gate auto-steer and 2 turns, got auto_steered=%d turns=%d", cur.AutoSteered, len(cur.Turns))
			}
			break
		}
		if cur.Status == store.RunFailed {
			t.Fatalf("team root run failed: %s", cur.LastError)
		}
		if time.Now().After(deadline) {
			cur, _ := st.GetRun(ctx, root.ID)
			t.Fatalf("timed out waiting for team convergence; cur=%+v", cur)
		}
		time.Sleep(30 * time.Millisecond)
	}
}
