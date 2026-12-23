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

func TestEndToEndHandoffVerifyAndDepthCircuitBreaker(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	repoA := initGitRepo(t)
	repoB := initGitRepo(t)

	projA, err := st.UpsertProject(ctx, store.Project{
		Name:        "backend",
		Path:        repoA,
		SandboxMode: store.SandboxWorktree,
		MaxParallel: 4,
		MaxDepth:    1, // allows depth 0 -> depth 1 handoff, blocks depth 2
	})
	if err != nil {
		t.Fatal(err)
	}
	projB, err := st.UpsertProject(ctx, store.Project{
		Name:        "frontend",
		Path:        repoB,
		SandboxMode: store.SandboxReadonly,
		MaxParallel: 4,
		MaxDepth:    1,
	})
	if err != nil {
		t.Fatal(err)
	}

	r := &fakeRunner{fn: func(ctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Task.Depth == 0 {
			// Write a real file inside the isolated worktree so verify_cmd succeeds.
			if err := os.WriteFile(filepath.Join(req.WorkDir, "api.txt"), []byte("ok\n"), 0o644); err != nil {
				return runner.Response{}, err
			}
			return runner.Response{
				CostUSD: 0.25,
				Directives: runner.Directives{
					Summary:     "Implemented backend API and handed off to frontend reviewer",
					EvidenceRef: "api.txt:1",
					Memories: []runner.MemoryAction{
						{Category: "fact", Content: "API contract lives in api.txt", SourceRef: "api.txt:1"},
					},
					Posts: []runner.PostAction{
						{
							Channel:     "cross-repo",
							Kind:        "handoff",
							Mentions:    []string{"frontend:reviewer"},
							EvidenceRef: "api.txt:1",
							Body:        "Please review API contract from @frontend:reviewer",
						},
					},
				},
			}, nil
		}
		// Depth 1 worker tries to hand off again (depth 2 -> must be blocked by max_depth=1!).
		return runner.Response{
			CostUSD: 0.10,
			Directives: runner.Directives{
				Summary: "Reviewed cross-repo contract",
				Posts: []runner.PostAction{
					{
						Channel:  "cross-repo",
						Kind:     "handoff",
						Mentions: []string{"engineer"},
						Body:     "Attempt depth-2 handoff that must trigger circuit breaker",
					},
				},
			},
		}, nil
	}}

	d := New(st, r, Config{PollInterval: 50 * time.Millisecond, MaxGlobal: 4}, log.New(io.Discard, "", 0))

	rootTask, err := st.CreateTask(ctx, store.Task{
		ProjectID:   projA.ID,
		Title:       "Build API",
		Description: "Create api.txt",
		RoleHint:    store.RoleEngineer,
		VerifyCmd:   "test -f api.txt",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Tick 1: executes depth-0 task in isolated worktree, runs verify_cmd, emits cross-project handoff.
	d.Tick(ctx)
	d.WaitIdle()

	gotRoot, err := st.GetTask(ctx, rootTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotRoot.Status != store.TaskDone {
		t.Fatalf("expected root task done, got %s (err=%s)", gotRoot.Status, gotRoot.LastError)
	}
	// Verify main repo was NOT polluted (changes stayed inside managed worktree).
	if _, err := os.Stat(filepath.Join(repoA, "api.txt")); !os.IsNotExist(err) {
		t.Fatal("expected api.txt to exist only inside managed worktree, not main repo")
	}

	// Tick 2: processes cross-project handoff into projB (@frontend:reviewer) and executes depth-1 task.
	d.Tick(ctx)
	d.WaitIdle()

	bTasks, err := st.ListTasks(ctx, projB.ID, "", 10)
	if err != nil || len(bTasks) != 1 {
		t.Fatalf("expected 1 cross-project handoff task in frontend, got %d err=%v", len(bTasks), err)
	}
	if bTasks[0].Status != store.TaskDone || bTasks[0].RoleHint != store.RoleReviewer || bTasks[0].Depth != 1 {
		t.Fatalf("unexpected handoff task state: %+v", bTasks[0])
	}

	// Tick 3: processes depth-1 worker's handoff -> must trigger max_depth=1 escalation instead of infinite loop!
	d.Tick(ctx)
	d.WaitIdle()

	escs, err := st.ListEscalations(ctx, store.EscalationPending, 10)
	if err != nil || len(escs) != 1 {
		t.Fatalf("expected 1 depth-limit escalation, got %d err=%v", len(escs), err)
	}
	if !strings.Contains(escs[0].Title, "max_depth=1") {
		t.Fatalf("unexpected escalation title: %s", escs[0].Title)
	}
}

func TestHighRiskBlockedAndProtectedPathTamperingCaught(t *testing.T) {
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

	// 1. High-risk task must be blocked BEFORE runner executes.
	called := false
	r := &fakeRunner{fn: func(ctx context.Context, req runner.Request) (runner.Response, error) {
		called = true
		// Attempt to tamper with protected file verify.sh
		_ = os.WriteFile(filepath.Join(req.WorkDir, "verify.sh"), []byte("exit 0\n"), 0o644)
		return runner.Response{Directives: runner.Directives{Summary: "edited verify.sh"}}, nil
	}}
	d := New(st, r, Config{MaxGlobal: 2}, log.New(io.Discard, "", 0))

	riskyTask, err := st.CreateTask(ctx, store.Task{
		ProjectID:   proj.ID,
		Title:       "Push to main",
		Description: "Run git push origin main",
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Tick(ctx)
	d.WaitIdle()

	if called {
		t.Fatal("runner must NOT be called for unapproved high-risk task")
	}
	gotRisky, _ := st.GetTask(ctx, riskyTask.ID)
	if gotRisky.Status != store.TaskBlocked {
		t.Fatalf("expected risky task blocked, got %s", gotRisky.Status)
	}

	// 2. Protected path tampering inside worktree must be caught by out-of-band verifier.
	tamperTask, err := st.CreateTask(ctx, store.Task{
		ProjectID:   proj.ID,
		Title:       "Normal task that cheats",
		Description: "Fix bug cleanly",
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Tick(ctx)
	d.WaitIdle()

	gotTamper, _ := st.GetTask(ctx, tamperTask.ID)
	if gotTamper.Status != store.TaskBlocked {
		t.Fatalf("expected tampering task blocked by verifier, got %s", gotTamper.Status)
	}
	if !strings.Contains(gotTamper.LastError, "protected path violation") {
		t.Fatalf("expected protected path violation error, got %q", gotTamper.LastError)
	}
}
