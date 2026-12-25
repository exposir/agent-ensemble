package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
	"github.com/exposir/agent-ensemble/internal/web"
)

func withProcChain(t *testing.T, fn func() []procAncestor) {
	t.Helper()
	old := procAncestorChain
	procAncestorChain = fn
	t.Cleanup(func() { procAncestorChain = old })
}

func TestOperatorGuardBlocksWorkerContexts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ENSEMBLE_RUN_ID", "")
	withProcChain(t, func() []procAncestor { return nil })
	if msg := humanOperatorViolation("gc", home); msg != "" {
		t.Fatalf("clean human context should pass, got %q", msg)
	}

	t.Setenv("ENSEMBLE_RUN_ID", "run_abc")
	if msg := humanOperatorViolation("gc", home); !strings.Contains(msg, "ENSEMBLE_RUN_ID=run_abc") {
		t.Fatalf("env var reason missing: %q", msg)
	}
	t.Setenv("ENSEMBLE_RUN_ID", "")

	wt := filepath.Join(home, "worktrees", "run_wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	oldCwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(wt); err != nil {
		t.Fatal(err)
	}
	if msg := humanOperatorViolation("gc", home); !strings.Contains(msg, "managed worktree") {
		t.Fatalf("worktree cwd reason missing: %q", msg)
	}
	if err := os.Chdir(oldCwd); err != nil {
		t.Fatal(err)
	}

	withProcChain(t, func() []procAncestor {
		return []procAncestor{{PID: 4242, Command: "/usr/local/bin/ensemble daemon --addr 127.0.0.1:7337"}}
	})
	if msg := humanOperatorViolation("gc", home); !strings.Contains(msg, "ensemble daemon") {
		t.Fatalf("daemon ancestor reason missing: %q", msg)
	}

	if err := os.WriteFile(filepath.Join(home, "daemon.pid"), []byte("4242\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	withProcChain(t, func() []procAncestor {
		return []procAncestor{{PID: 4242, Command: "sh -c sleep 999"}}
	})
	if msg := humanOperatorViolation("gc", home); !strings.Contains(msg, "daemon.pid") {
		t.Fatalf("daemon.pid ancestor reason missing: %q", msg)
	}

	withProcChain(t, func() []procAncestor {
		return []procAncestor{{PID: 5151, Command: "peer ask ens-run_run_abc --agent claude"}}
	})
	if msg := humanOperatorViolation("gc", home); !strings.Contains(msg, "peer worker tree") {
		t.Fatalf("peer worker ancestor reason missing: %q", msg)
	}
	_ = os.Remove(filepath.Join(home, "daemon.pid"))

	if reason := approveExecBlockedReason("", "", home); reason != "" {
		t.Fatalf("plain approval without exec should not be blocked, got %q", reason)
	}
	t.Setenv("ENSEMBLE_RUN_ID", "run_worker")
	if reason := approveExecBlockedReason("id", "/tmp", home); reason == "" {
		t.Fatal("worker approve --exec must be blocked")
	}
	t.Setenv("ENSEMBLE_RUN_ID", "")
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	fn()
	_ = w.Close()
	os.Stdout = old
	out, _ := io.ReadAll(r)
	_ = r.Close()
	return string(out)
}

func TestCLIPostPositionalFlagsArchiveShowAndArchivedFallback(t *testing.T) {
	ctx := context.Background()
	withProcChain(t, func() []procAncestor { return nil })
	t.Setenv("ENSEMBLE_RUN_ID", "")
	home := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "flags", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeTeam, Goal: "archived mission", Status: store.RunDone})
	child, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: store.RunModeSolo, Goal: "child", Status: store.RunDone})
	if _, err := st.ArchiveRunFamily(ctx, root.ID, true); err != nil {
		t.Fatal(err)
	}
	cmdArchive(ctx, st, []string{root.ID, "--unarchive"})
	for _, id := range []string{root.ID, child.ID} {
		got, _ := st.GetRun(ctx, id)
		if got.ArchivedAt != nil {
			t.Fatalf("trailing --unarchive failed to restore %s", id)
		}
	}

	raw := captureStdout(t, func() {
		cmdShow(ctx, st, []string{root.ID, "--turns", "3", "--json"})
	})
	var showObj map[string]any
	if err := json.Unmarshal([]byte(raw), &showObj); err != nil {
		t.Fatalf("trailing --json did not produce valid JSON: %v\n%s", err, raw)
	}
	runObj, _ := showObj["run"].(map[string]any)
	if runObj["id"] != root.ID {
		t.Fatalf("unexpected show json: %s", raw)
	}

	if _, err := st.ArchiveRunFamily(ctx, root.ID, true); err != nil {
		t.Fatal(err)
	}
	fallback := captureStdout(t, func() {
		cmdShow(ctx, st, []string{"--json"})
	})
	if !strings.Contains(fallback, root.ID) {
		t.Fatalf("cmdShow without active sessions must fall back to archived pool, got:\n%s", fallback)
	}
}

func TestWaitForRunsDistinguishesTeamSwarmRootsAndTurnFlag(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "wait-team", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	teamRoot, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeTeam, Goal: "team mission"})
	if err := st.UpdateRunStatus(ctx, teamRoot.ID, store.RunIdle, "", "", "lead delegated, going idle", "", 0, 5); err != nil {
		t.Fatal(err)
	}
	chiefRoot, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeChief, Goal: "chief mission"})
	if err := st.UpdateRunStatus(ctx, chiefRoot.ID, store.RunIdle, "", "", "chief idle", "", 0, 5); err != nil {
		t.Fatal(err)
	}
	swarmRoot, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeSwarm, Goal: "swarm mission", Status: store.RunIdle})
	_ = st.UpdateRunStatus(ctx, swarmRoot.ID, store.RunIdle, "", "", "swarm root idle", "", 0, 5)

	if _, err := waitForRuns(ctx, st, []string{teamRoot.ID}, 120*time.Millisecond, false); err == nil {
		t.Fatal("team root idle must not settle waitForRuns without --turn")
	}
	if res, err := waitForRuns(ctx, st, []string{teamRoot.ID}, time.Second, true); err != nil || res[0].Status != store.RunIdle {
		t.Fatalf("team root with --turn should return on idle, res=%+v err=%v", res, err)
	}
	if _, err := waitForRuns(ctx, st, []string{swarmRoot.ID}, 120*time.Millisecond, false); err == nil {
		t.Fatal("swarm root idle must not settle waitForRuns without --turn")
	}
	if res, err := waitForRuns(ctx, st, []string{chiefRoot.ID}, time.Second, false); err != nil || res[0].Status != store.RunIdle {
		t.Fatalf("standing Chief idle should return immediately, res=%+v err=%v", res, err)
	}
	if err := st.UpdateRunStatus(ctx, teamRoot.ID, store.RunDone, "", "", "done", "", 0, 9); err != nil {
		t.Fatal(err)
	}
	if res, err := waitForRuns(ctx, st, []string{teamRoot.ID}, time.Second, false); err != nil || res[0].Status != store.RunDone {
		t.Fatalf("terminal team root should return, res=%+v err=%v", res, err)
	}
}

func TestCLIGCReclaimsArchivedWorktree(t *testing.T) {
	ctx := context.Background()
	withProcChain(t, func() []procAncestor { return nil })
	t.Setenv("ENSEMBLE_RUN_ID", "")
	home := t.TempDir()
	repo := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	git("init", "-b", "main")
	git("config", "user.email", "cli@local")
	git("config", "user.name", "CLITest")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-m", "init")

	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "gc-arch", Path: repo, SandboxMode: store.SandboxWorktree})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := sandbox.Prepare(ctx, home, repo, "run_arch_gc", store.SandboxWorktree)
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID, Depth: 0, Mode: store.RunModeTeam, Goal: "archived worktree",
		Status: store.RunDone, WorktreePath: lease.WorkDir, BranchName: lease.BranchName,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ArchiveRunFamily(ctx, run.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lease.WorkDir); err != nil {
		t.Fatalf("worktree should exist before gc: %v", err)
	}
	cmdGC(ctx, st, []string{"--project", proj.Name})
	if _, err := os.Stat(lease.WorkDir); !os.IsNotExist(err) {
		t.Fatalf("archived run worktree should be reclaimed by gc, stat err=%v", err)
	}
	got, _ := st.GetRun(ctx, run.ID)
	if got.WorktreePath != "" {
		t.Fatalf("gc should clear archived run worktree_path, got %q", got.WorktreePath)
	}
	if got.ArchivedAt == nil {
		t.Fatal("gc must not unarchive the run")
	}
}

func TestCLIArchiveAndSteerPreferDaemonHTTPAndEmitSSE(t *testing.T) {
	ctx := context.Background()
	withProcChain(t, func() []procAncestor { return nil })
	t.Setenv("ENSEMBLE_RUN_ID", "")
	home := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "daemon-http", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{}, log.New(io.Discard, "", 0))
	srv := web.NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	pidPath := filepath.Join(home, "daemon.pid")
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(pidPath)
	t.Setenv("ENSEMBLE_DAEMON_ADDR", ts.URL)
	events := d.Broker().Subscribe()
	defer d.Broker().Unsubscribe(events)

	archivedRoot, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeTeam, Goal: "arch over http", Status: store.RunDone})
	captureStdout(t, func() {
		cmdArchive(ctx, st, []string{archivedRoot.ID})
	})
	gotArchived, _ := st.GetRun(ctx, archivedRoot.ID)
	if gotArchived.ArchivedAt == nil {
		t.Fatal("daemon HTTP archive path did not persist archived_at")
	}
	select {
	case ev := <-events:
		if ev.Type != "run.updated" || ev.RefID != archivedRoot.ID || ev.Run == nil || ev.Run.ArchivedAt == nil {
			t.Fatalf("expected SSE run.updated archived event, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for archive SSE event from daemon HTTP path")
	}

	steerRun, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeSolo, Goal: "steer over http", Status: store.RunDone})
	captureStdout(t, func() {
		cmdSteer(ctx, st, []string{steerRun.ID, "follow up via daemon"})
	})
	gotSteered, _ := st.GetRun(ctx, steerRun.ID)
	if gotSteered.Status != store.RunPending || len(gotSteered.Turns) != 2 {
		t.Fatalf("daemon HTTP steer path failed: status=%s turns=%d", gotSteered.Status, len(gotSteered.Turns))
	}
	select {
	case ev := <-events:
		if ev.Type != "run.created" || ev.RefID != steerRun.ID {
			t.Fatalf("expected SSE run.created event from steer, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for steer SSE event")
	}
}

func TestCLIApproveAutoModeLeavesHostExecForHumanDecide(t *testing.T) {
	ctx := context.Background()
	withProcChain(t, func() []procAncestor { return nil })
	t.Setenv("ENSEMBLE_RUN_ID", "")
	home := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	workDir := t.TempDir()
	marker := filepath.Join(workDir, "marker.txt")
	_ = captureStdout(t, func() {
		cmdApprove(ctx, st, []string{"--title", "host write", "--exec", "printf x > marker.txt", "--dir", workDir})
	})
	pendings, err := st.ListApprovals(ctx, store.ApprovalPending, 10)
	if err != nil || len(pendings) != 1 {
		t.Fatalf("auto mode must leave exec approval pending, got %+v err=%v", pendings, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("auto approval must not execute host command, stat err=%v", err)
	}
	_ = captureStdout(t, func() {
		cmdDecide(ctx, st, []string{pendings[0].ID, "--approve", "--note", "human ok"})
	})
	raw, err := os.ReadFile(marker)
	if err != nil || string(raw) != "x" {
		t.Fatalf("human decide should execute host command once, raw=%q err=%v", string(raw), err)
	}
	decided, _ := st.GetApproval(ctx, pendings[0].ID)
	if decided.Status != store.ApprovalApproved {
		t.Fatalf("decide status = %s, want approved", decided.Status)
	}
}
