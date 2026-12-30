package daemon_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
)

// TestHelperDetachedWorkerShim acts as the `_worker-shim` subprocess entrypoint inside `go test`,
// executing the real production runner.RunWorkerShim without needing a prebuilt binary.
func TestHelperDetachedWorkerShim(t *testing.T) {
	if os.Getenv("ENSEMBLE_TEST_WORKER_SHIM") != "1" {
		return
	}
	args := os.Args
	for i := 0; i < len(args); i++ {
		if args[i] == "_worker-shim" && i+2 < len(args) && args[i+1] == "--attempt-dir" {
			if err := runner.RunWorkerShim(args[i+2], daemon.NotifyDaemonSocket); err != nil {
				fmt.Fprintf(os.Stderr, "shim error: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(2)
}

func newTestDetachedShellRunner(t *testing.T) *runner.DetachedRunner {
	t.Helper()
	t.Setenv("ENSEMBLE_TEST_WORKER_SHIM", "1")
	dr := runner.NewDetachedRunner(runner.NewShellRunner(), os.Args[0])
	dr.ShimExtraArgs = []string{"-test.run=^TestHelperDetachedWorkerShim$", "--"}
	dr.PollInterval = 25 * time.Millisecond
	return dr
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestDetachedWorkerSurvivesDaemonRestartAndReattaches(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "detached-demo",
		Path:        repo,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatalf("upsert project: %v", err)
	}

	counterFile := filepath.Join(home, "exec-count.txt")
	startedMarker := filepath.Join(home, "worker-started.txt")
	releaseGate := filepath.Join(home, "worker-release.txt")
	script := fmt.Sprintf(
		`echo x >> %q; echo $$ > %q; while [ ! -f %q ]; do sleep 0.05; done; echo SURVIVED_DAEMON_RESTART`,
		counterFile, startedMarker, releaseGate,
	)

	run, err := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		Mode:        store.RunModeSolo,
		Goal:        script,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	dr1 := newTestDetachedShellRunner(t)
	d1 := daemon.New(st, dr1, daemon.Config{PollInterval: 30 * time.Millisecond, MaxGlobal: 4}, log.New(io.Discard, "", 0))
	ctx1, cancel1 := context.WithCancel(context.Background())
	d1Done := make(chan error, 1)
	go func() { d1Done <- d1.Run(ctx1) }()

	// Wait until the real detached worker is live and running.
	waitForCondition(t, 5*time.Second, "worker started marker", func() bool {
		_, serr := os.Stat(startedMarker)
		return serr == nil
	})
	state, _, meta, _ := dr1.InspectAttempt(home, run.ID)
	if state != runner.AttemptRunning || meta == nil || meta.ShimPID <= 0 {
		t.Fatalf("expected AttemptRunning with live meta, got state=%d meta=%+v", state, meta)
	}
	shimPID := meta.ShimPID

	// Simulate daemon SIGTERM restart while worker is mid-execution!
	cancel1()
	select {
	case err := <-d1Done:
		if err != nil {
			t.Fatalf("daemon 1 exit err: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("daemon 1 did not exit promptly on detach")
	}

	// Verify the worker shim is STILL alive and SQLite still shows running (NOT failed/pending).
	if err := syscall.Kill(shimPID, 0); err != nil {
		t.Fatalf("detached worker shim (pid=%d) was killed on daemon shutdown: %v", shimPID, err)
	}
	midRun, err := st.GetRun(ctx, run.ID)
	if err != nil || midRun.Status != store.RunRunning {
		t.Fatalf("expected run status to remain running across restart, got status=%q err=%v", midRun.Status, err)
	}

	// Boot Daemon #2 -> it must re-attach without re-running the script.
	dr2 := newTestDetachedShellRunner(t)
	d2 := daemon.New(st, dr2, daemon.Config{PollInterval: 30 * time.Millisecond, MaxGlobal: 4}, log.New(io.Discard, "", 0))
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	d2Done := make(chan error, 1)
	go func() { d2Done <- d2.Run(ctx2) }()

	// Release the worker now that Daemon #2 is attached.
	if err := os.WriteFile(releaseGate, []byte("go"), 0o644); err != nil {
		t.Fatal(err)
	}

	waitForCondition(t, 5*time.Second, "re-attached run completion", func() bool {
		r, gerr := st.GetRun(ctx, run.ID)
		return gerr == nil && r.Status == store.RunDone
	})

	finalRun, err := st.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(finalRun.Output, "SURVIVED_DAEMON_RESTART") {
		t.Fatalf("expected output SURVIVED_DAEMON_RESTART, got %q", finalRun.Output)
	}
	cntBytes, err := os.ReadFile(counterFile)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Fields(string(cntBytes)); len(lines) != 1 {
		t.Fatalf("expected worker to run exactly ONCE (re-attached, not re-executed), got %d executions", len(lines))
	}
	if _, serr := os.Stat(runner.AttemptDir(home, run.ID)); !os.IsNotExist(serr) {
		t.Fatalf("expected attempt dir to be cleaned up after completion")
	}

	cancel2()
	<-d2Done
}

func TestDetachedWorkerFinishedWhileDaemonOfflineReapedOnBoot(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "offline-finish",
		Path:        repo,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}

	counterFile := filepath.Join(home, "offline-count.txt")
	startedMarker := filepath.Join(home, "offline-started.txt")
	releaseGate := filepath.Join(home, "offline-release.txt")
	script := fmt.Sprintf(
		`echo x >> %q; touch %q; while [ ! -f %q ]; do sleep 0.04; done; echo FINISHED_OFFLINE`,
		counterFile, startedMarker, releaseGate,
	)

	run, err := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		Mode:        store.RunModeSolo,
		Goal:        script,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}

	dr1 := newTestDetachedShellRunner(t)
	d1 := daemon.New(st, dr1, daemon.Config{PollInterval: 30 * time.Millisecond, MaxGlobal: 4}, log.New(io.Discard, "", 0))
	ctx1, cancel1 := context.WithCancel(context.Background())
	d1Done := make(chan error, 1)
	go func() { d1Done <- d1.Run(ctx1) }()

	waitForCondition(t, 5*time.Second, "offline test worker start", func() bool {
		_, serr := os.Stat(startedMarker)
		return serr == nil
	})

	// Stop Daemon #1 completely.
	cancel1()
	<-d1Done

	// Let the worker finish while NO daemon is running at all.
	if err := os.WriteFile(releaseGate, []byte("go"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 5*time.Second, "result.json written while daemon offline", func() bool {
		_, serr := os.Stat(filepath.Join(runner.AttemptDir(home, run.ID), "result.json"))
		return serr == nil
	})

	// Boot Daemon #2 -> must harvest result.json cleanly with zero re-run.
	dr2 := newTestDetachedShellRunner(t)
	d2 := daemon.New(st, dr2, daemon.Config{PollInterval: 30 * time.Millisecond, MaxGlobal: 4}, log.New(io.Discard, "", 0))
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	d2Done := make(chan error, 1)
	go func() { d2Done <- d2.Run(ctx2) }()

	waitForCondition(t, 5*time.Second, "offline result harvested", func() bool {
		r, gerr := st.GetRun(ctx, run.ID)
		return gerr == nil && r.Status == store.RunDone
	})

	finalRun, _ := st.GetRun(ctx, run.ID)
	if !strings.Contains(finalRun.Output, "FINISHED_OFFLINE") {
		t.Fatalf("expected FINISHED_OFFLINE, got %q", finalRun.Output)
	}
	cntBytes, _ := os.ReadFile(counterFile)
	if lines := strings.Fields(string(cntBytes)); len(lines) != 1 {
		t.Fatalf("expected 1 execution, got %d", len(lines))
	}

	cancel2()
	<-d2Done
}

func TestDetachedWorkerExplicitCancelKillsProcessGroup(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "cancel-detached",
		Path:        repo,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}

	startedMarker := filepath.Join(home, "cancel-started.txt")
	script := fmt.Sprintf(`touch %q; exec sleep 30`, startedMarker)
	run, err := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		Mode:        store.RunModeSolo,
		Goal:        script,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}

	dr := newTestDetachedShellRunner(t)
	d := daemon.New(st, dr, daemon.Config{PollInterval: 30 * time.Millisecond, MaxGlobal: 4}, log.New(io.Discard, "", 0))
	dctx, cancelDaemon := context.WithCancel(context.Background())
	defer cancelDaemon()
	dDone := make(chan error, 1)
	go func() { dDone <- d.Run(dctx) }()

	waitForCondition(t, 5*time.Second, "cancelable worker started", func() bool {
		_, serr := os.Stat(startedMarker)
		return serr == nil
	})
	_, _, meta, _ := dr.InspectAttempt(home, run.ID)
	if meta == nil || meta.ShimPID <= 0 {
		t.Fatalf("expected valid meta before cancel")
	}
	shimPID := meta.ShimPID

	if err := d.CancelRun(ctx, run.ID); err != nil {
		t.Fatalf("CancelRun failed: %v", err)
	}

	waitForCondition(t, 5*time.Second, "shim process terminated after CancelRun", func() bool {
		return syscall.Kill(shimPID, 0) != nil
	})

	finalRun, _ := st.GetRun(ctx, run.ID)
	if finalRun.Status != store.RunCancelled {
		t.Fatalf("expected cancelled status, got %q", finalRun.Status)
	}

	cancelDaemon()
	<-dDone
}

func TestDetachedDeadShimSelfHealsToPendingOnBoot(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "orphan-heal",
		Path:        repo,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}

	run, err := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		Mode:        store.RunModeSolo,
		Goal:        `echo SELF_HEALED_OK`,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Put run in `running` with a dead attempt meta and no result.json.
	if err := st.UpdateRunStatus(ctx, run.ID, store.RunRunning, repo, "", "", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	attDir := runner.AttemptDir(home, run.ID)
	if err := os.MkdirAll(attDir, 0o755); err != nil {
		t.Fatal(err)
	}
	specRaw, _ := json.Marshal(runner.AttemptSpec{AttemptID: "att_dead", RunID: run.ID})
	metaRaw, _ := json.Marshal(runner.AttemptMeta{AttemptID: "att_dead", RunID: run.ID, ShimPID: 999999, ShimPGID: 999999, StartSignature: "stale"})
	_ = os.WriteFile(filepath.Join(attDir, "spec.json"), specRaw, 0o600)
	_ = os.WriteFile(filepath.Join(attDir, "meta.json"), metaRaw, 0o600)

	dr := newTestDetachedShellRunner(t)
	d := daemon.New(st, dr, daemon.Config{PollInterval: 30 * time.Millisecond, MaxGlobal: 4}, log.New(io.Discard, "", 0))
	dctx, cancelDaemon := context.WithCancel(context.Background())
	defer cancelDaemon()
	dDone := make(chan error, 1)
	go func() { dDone <- d.Run(dctx) }()

	waitForCondition(t, 5*time.Second, "dead shim self-healed and completed", func() bool {
		r, gerr := st.GetRun(ctx, run.ID)
		return gerr == nil && r.Status == store.RunDone
	})

	finalRun, _ := st.GetRun(ctx, run.ID)
	if !strings.Contains(finalRun.Output, "SELF_HEALED_OK") {
		t.Fatalf("expected SELF_HEALED_OK, got %q", finalRun.Output)
	}

	cancelDaemon()
	<-dDone
}
