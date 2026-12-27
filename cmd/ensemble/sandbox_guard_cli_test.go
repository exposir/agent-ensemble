// [INPUT]: 依赖同包 CLI 命令、internal/store/daemon/runner/web 测试夹具与测试子进程自举入口
// [OUTPUT]: 验证沙盒 CLI 越权硬拦截矩阵、合法自治路径与 daemon HTTP close/cancel 优先通路
// [POS]: cmd/ensemble 的安全边界回归测试套件，覆盖人类/工蜂身份与跨团队作用域隔离
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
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
	"github.com/exposir/agent-ensemble/internal/store"
	"github.com/exposir/agent-ensemble/internal/web"
)

func TestEnsembleCLIMainHelper(t *testing.T) {
	if os.Getenv("ENSEMBLE_CLI_TEST_HELPER") != "1" {
		return
	}
	var args []string
	if err := json.Unmarshal([]byte(os.Getenv("ENSEMBLE_CLI_TEST_ARGS")), &args); err != nil {
		os.Exit(2)
	}
	runMain(args)
	os.Exit(0)
}

func runCLISubprocess(t *testing.T, homeDir string, extraEnv map[string]string, args ...string) (int, string) {
	t.Helper()
	raw, err := json.Marshal(append([]string{"--home", homeDir}, args...))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestEnsembleCLIMainHelper$")
	env := make([]string, 0, len(os.Environ())+len(extraEnv)+2)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "ENSEMBLE_") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "ENSEMBLE_CLI_TEST_HELPER=1", "ENSEMBLE_CLI_TEST_ARGS="+string(raw))
	for k, v := range extraEnv {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), string(out)
		}
		t.Fatalf("run CLI helper %v: %v\n%s", args, err, string(out))
	}
	return 0, string(out)
}

func TestSandboxCLIHardBlockMatrix(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "guard", Path: t.TempDir(), SandboxMode: store.SandboxNone})
	if err != nil {
		t.Fatal(err)
	}
	mkRun := func(parent string, depth int, mode store.RunMode, label string, status store.RunStatus) store.Run {
		t.Helper()
		r, rerr := st.CreateRun(ctx, store.Run{
			ProjectID:   proj.ID,
			ParentRunID: parent,
			Depth:       depth,
			Mode:        mode,
			Label:       label,
			Goal:        "goal-" + label,
			Status:      status,
		})
		if rerr != nil {
			t.Fatal(rerr)
		}
		return r
	}
	teamRoot := mkRun("", 0, store.RunModeTeam, "team-root", store.RunIdle)
	worker := mkRun(teamRoot.ID, 1, store.RunModeSolo, "worker", store.RunIdle)
	sibling := mkRun(teamRoot.ID, 1, store.RunModeSolo, "sibling", store.RunIdle)
	extraMate := mkRun(teamRoot.ID, 1, store.RunModeSolo, "extra-mate", store.RunIdle)
	victim := mkRun(worker.ID, 2, store.RunModeSolo, "victim", store.RunIdle)
	otherRoot := mkRun("", 0, store.RunModeTeam, "other-root", store.RunIdle)
	otherChild := mkRun(otherRoot.ID, 1, store.RunModeSolo, "other-child", store.RunIdle)
	swarmRoot := mkRun("", 0, store.RunModeSwarm, "swarm-root", store.RunIdle)
	archRun := mkRun("", 0, store.RunModeSolo, "arch-candidate", store.RunDone)
	closeRoot := mkRun("", 0, store.RunModeTeam, "close-root", store.RunIdle)
	_ = mkRun(closeRoot.ID, 1, store.RunModeSolo, "close-child", store.RunIdle)
	humanCancelRun := mkRun("", 0, store.RunModeSolo, "human-cancel", store.RunIdle)
	steerHumanRun := mkRun("", 0, store.RunModeSolo, "steer-human", store.RunDone)
	swarmHumanClose := mkRun("", 0, store.RunModeSwarm, "swarm-human-close", store.RunIdle)
	_ = mkRun(swarmHumanClose.ID, 1, store.RunModeSwarm, "swarm-human-worker", store.RunIdle)
	failedChild := mkRun(teamRoot.ID, 1, store.RunModeSolo, "failed-child", store.RunFailed)

	ownTask, _ := st.CreateTeamTask(ctx, store.TeamTask{RootRunID: teamRoot.ID, ProjectID: proj.ID, Title: "own task", CreatedBy: teamRoot.ID})
	otherTask, _ := st.CreateTeamTask(ctx, store.TeamTask{RootRunID: otherRoot.ID, ProjectID: proj.ID, Title: "other task", CreatedBy: otherRoot.ID})
	claimTask, _ := st.CreateTeamTask(ctx, store.TeamTask{RootRunID: teamRoot.ID, ProjectID: proj.ID, Title: "claim me", CreatedBy: teamRoot.ID})
	sc, err := st.CreateSchedule(ctx, store.Schedule{ProjectID: proj.ID, Name: "cron", IntervalSec: 300, Goal: "echo cron"})
	if err != nil {
		t.Fatal(err)
	}

	teamEnv := func(runID, rootID string) map[string]string {
		return map[string]string{"ENSEMBLE_RUN_ID": runID, "ENSEMBLE_ROOT_RUN_ID": rootID}
	}
	workerEnv := teamEnv(worker.ID, teamRoot.ID)
	rootEnv := teamEnv(teamRoot.ID, teamRoot.ID)
	expectExit := func(env map[string]string, want int, wantSubstr string, args ...string) string {
		t.Helper()
		code, out := runCLISubprocess(t, homeDir, env, args...)
		if code != want {
			t.Fatalf("args=%v exit=%d want=%d out=%s", args, code, want, out)
		}
		if wantSubstr != "" && !strings.Contains(out, wantSubstr) {
			t.Fatalf("args=%v output missing %q:\n%s", args, wantSubstr, out)
		}
		return out
	}

	// Human operators keep full access to admin/config/schedule/archive/swarm paths.
	expectExit(nil, 0, "Registered", "project", "add", "--name", "humanp", "--path", t.TempDir(), "--sandbox", "none")
	expectExit(nil, 0, "approval_mode=manual", "config", "approval-mode", "manual")
	expectExit(nil, 0, "Created schedule", "schedule", "add", "--project", "guard", "--name", "humancron", "--every", "5m", "echo human")
	expectExit(nil, 0, "Schedule "+sc.ID+" disabled", "schedule", "disable", sc.ID)
	expectExit(nil, 0, "Schedule "+sc.ID+" enabled", "schedule", "enable", sc.ID)
	expectExit(nil, 0, "Archived session", "archive", archRun.ID)
	expectExit(nil, 0, "Restored session", "unarchive", archRun.ID)
	expectExit(nil, 0, "Started leaderless swarm", "swarm", "--project", "guard", "--workers", "2", "--sandbox", "none", "Human swarm mission")
	expectExit(nil, 0, "Closed team", "team", "close", "--root", swarmHumanClose.ID)
	expectExit(nil, 0, "Cancelled "+humanCancelRun.ID, "runs", "cancel", humanCancelRun.ID)
	expectExit(nil, 0, "Steered "+steerHumanRun.ID, "steer", steerHumanRun.ID, "human follow-up")
	if got, _ := st.GetRun(ctx, humanCancelRun.ID); got.Status != store.RunCancelled {
		t.Fatalf("human cancel status = %s", got.Status)
	}
	if got, _ := st.GetRun(ctx, steerHumanRun.ID); len(got.Turns) != 2 || got.Turns[1].CreatedBy != "human" {
		t.Fatalf("human steer must keep human actor, turns=%+v", got.Turns)
	}
	if got, _ := st.GetRun(ctx, archRun.ID); got.ArchivedAt != nil {
		t.Fatal("human unarchive did not clear archived_at")
	}
	if got, _ := st.GetRun(ctx, swarmHumanClose.ID); got.Status != store.RunDone {
		t.Fatalf("human swarm close status = %s", got.Status)
	}

	// Sandbox: admin/config/schedule/archive/swarm writes are hard-blocked (exit 126).
	expectExit(workerEnv, 126, "restricted to human operators", "project", "add", "--name", "evil", "--path", t.TempDir())
	expectExit(workerEnv, 126, "restricted to human operators", "project", "sync", "--root", t.TempDir())
	expectExit(workerEnv, 126, "restricted to human operators", "config", "approval-mode", "auto")
	expectExit(workerEnv, 126, "restricted to human operators", "schedule", "add", "--project", "guard", "--name", "evil", "--every", "5m", "echo evil")
	expectExit(workerEnv, 126, "restricted to human operators", "schedule", "enable", sc.ID)
	expectExit(workerEnv, 126, "restricted to human operators", "schedule", "disable", sc.ID)
	expectExit(workerEnv, 126, "restricted to human operators", "schedule", "delete", sc.ID)
	expectExit(workerEnv, 126, "restricted to human operators", "schedule", "run", sc.ID)
	expectExit(workerEnv, 126, "restricted to human operators", "archive", archRun.ID)
	expectExit(workerEnv, 126, "restricted to human operators", "unarchive", archRun.ID)
	expectExit(workerEnv, 126, "restricted to human operators", "swarm", "--project", "guard", "--workers", "2", "evil swarm")
	// Read-only paths stay usable inside sandboxes.
	expectExit(workerEnv, 0, "manual", "config", "approval-mode")
	expectExit(workerEnv, 0, "", "schedule", "list")

	// Cross-team root scope: reads/writes must stay inside caller's own root.
	expectExit(workerEnv, 1, "cannot target root", "task", "add", "--root", otherRoot.ID, "--title", "x", "bad")
	expectExit(workerEnv, 1, "cannot target root", "msg", "send", "lead", "--root", otherRoot.ID, "bad")
	expectExit(workerEnv, 1, "cannot target root", "msg", "broadcast", "--root", otherRoot.ID, "bad")
	expectExit(workerEnv, 1, "cannot target root", "post", "--root", otherRoot.ID, "bad")
	spoofEnv := map[string]string{"ENSEMBLE_RUN_ID": worker.ID, "ENSEMBLE_ROOT_RUN_ID": otherRoot.ID}
	expectExit(spoofEnv, 1, "cannot target root", "task", "add", "--title", "spoof", "env root mismatch")
	expectExit(workerEnv, 0, "", "task", "add", "--title", "same team", "allowed same team")
	expectExit(workerEnv, 1, "belongs to team root", "task", "done", otherTask.ID, "--result", "bad")
	expectExit(workerEnv, 1, "belongs to team root", "task", "fail", otherTask.ID, "--result", "bad")
	expectExit(workerEnv, 0, "Marked "+ownTask.ID+" as done", "task", "done", ownTask.ID, "--result", "same team assist")
	expectExit(workerEnv, 0, "Claimed "+claimTask.ID, "task", "claim", "--owner", "run_forged_identity", claimTask.ID)
	if got, _ := st.GetTeamTask(ctx, claimTask.ID); got.OwnerRunID != worker.ID {
		t.Fatalf("task claim --owner must be locked to ENSEMBLE_RUN_ID %s, got %s", worker.ID, got.OwnerRunID)
	}
	expectExit(workerEnv, 0, "Sent #", "msg", "send", "sibling", "--root", teamRoot.ID, "same team ok")
	expectExit(workerEnv, 0, "Broadcast #", "msg", "broadcast", "--root", teamRoot.ID, "same team broadcast")
	expectExit(workerEnv, 0, "#", "post", "--root", teamRoot.ID, "--body", "same team post")

	// runs cancel: only strict descendants of caller are cancellable.
	expectExit(workerEnv, 1, "cannot cancel itself", "runs", "cancel", worker.ID)
	expectExit(workerEnv, 1, "strict descendants", "runs", "cancel", teamRoot.ID)
	expectExit(workerEnv, 1, "strict descendants", "runs", "cancel", sibling.ID)
	expectExit(workerEnv, 1, "strict descendants", "runs", "cancel", otherChild.ID)
	expectExit(workerEnv, 0, "Cancelled "+victim.ID, "runs", "cancel", victim.ID)
	if got, _ := st.GetRun(ctx, victim.ID); got.Status != store.RunCancelled {
		t.Fatalf("strict descendant cancel status = %s", got.Status)
	}

	// steer: agents cannot steer roots/cross-team runs and never forge human actor.
	expectExit(workerEnv, 1, "cannot steer depth-0 root", "steer", teamRoot.ID, "bad root steer")
	expectExit(workerEnv, 1, "cross team boundaries", "steer", otherChild.ID, "bad cross-team steer")
	expectExit(workerEnv, 0, "Steered "+sibling.ID, "steer", sibling.ID, "peer follow-up")
	gotSibling, _ := st.GetRun(ctx, sibling.ID)
	if len(gotSibling.Turns) != 2 || gotSibling.Turns[1].CreatedBy != "peer:"+worker.ID {
		t.Fatalf("peer steer must use peer actor, turns=%+v", gotSibling.Turns)
	}
	expectExit(rootEnv, 1, "cannot steer depth-0 root", "steer", otherRoot.ID, "bad root steer")
	expectExit(rootEnv, 1, "cross team boundaries", "steer", otherChild.ID, "bad cross-team steer")
	expectExit(rootEnv, 0, "Steered "+extraMate.ID, "steer", extraMate.ID, "lead to teammate")
	gotMate, _ := st.GetRun(ctx, extraMate.ID)
	if len(gotMate.Turns) != 2 || gotMate.Turns[1].CreatedBy != "peer:"+teamRoot.ID {
		t.Fatalf("lead peer steer must not forge human, turns=%+v", gotMate.Turns)
	}

	// team retry-failed: only the owning depth-0 non-swarm root may call it.
	expectExit(workerEnv, 1, "depth-0 team root", "team", "retry-failed", "--root", teamRoot.ID)
	expectExit(teamEnv(swarmRoot.ID, swarmRoot.ID), 1, "depth-0 team root", "team", "retry-failed", "--root", swarmRoot.ID)
	expectExit(rootEnv, 1, "another team root", "team", "retry-failed", "--root", otherRoot.ID)
	expectExit(rootEnv, 0, "Retrying failed shard", "team", "retry-failed", "--root", teamRoot.ID, "--prompt", "recover shard")
	if got, _ := st.GetRun(ctx, failedChild.ID); got.Status != store.RunPending || len(got.Turns) != 2 {
		t.Fatalf("team retry-failed wake failed: status=%s turns=%d", got.Status, len(got.Turns))
	}

	// team close: workers, swarm roots and cross-team roots are rejected; owning team root passes.
	expectExit(workerEnv, 1, "Team root", "team", "close", "--root", teamRoot.ID)
	expectExit(teamEnv(sibling.ID, teamRoot.ID), 1, "Team root", "team", "close", "--root", teamRoot.ID)
	expectExit(teamEnv(swarmRoot.ID, swarmRoot.ID), 1, "leaderless swarm", "team", "close", "--root", swarmRoot.ID)
	expectExit(rootEnv, 1, "leaderless swarm", "team", "close", "--root", swarmRoot.ID)
	expectExit(rootEnv, 1, "another team root", "team", "close", "--root", otherRoot.ID)
	expectExit(rootEnv, 0, "Closed team "+teamRoot.ID, "team", "close", "--root", teamRoot.ID, "--summary", "done")
	for _, id := range []string{teamRoot.ID, worker.ID, sibling.ID, extraMate.ID, failedChild.ID} {
		if got, _ := st.GetRun(ctx, id); got.Status != store.RunDone {
			t.Fatalf("team close should mark %s done, got %s", id, got.Status)
		}
	}
}

func TestCLITeamCloseAndRunsCancelPreferDaemonHTTP(t *testing.T) {
	ctx := context.Background()
	withProcChain(t, func() []procAncestor { return nil })
	t.Setenv("ENSEMBLE_RUN_ID", "")
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", "")
	home := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "daemon-close", Path: t.TempDir()})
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
	waitEvent := func(typ, ref string) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case ev := <-events:
				if ev.Type == typ && ev.RefID == ref {
					return
				}
			case <-deadline:
				t.Fatalf("timed out waiting for SSE %s ref=%s", typ, ref)
			}
		}
	}

	root, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeTeam, Goal: "close over http", Status: store.RunIdle})
	child, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: store.RunModeSolo, Goal: "child", Status: store.RunIdle})
	captureStdout(t, func() {
		cmdTeamCommand(ctx, st, []string{"close", "--root", root.ID})
	})
	waitEvent("run.done", root.ID)
	if gotRoot, _ := st.GetRun(ctx, root.ID); gotRoot.Status != store.RunDone {
		t.Fatalf("team close HTTP root status = %s", gotRoot.Status)
	}
	if gotChild, _ := st.GetRun(ctx, child.ID); gotChild.Status != store.RunDone {
		t.Fatalf("team close HTTP child status = %s", gotChild.Status)
	}

	cancelRun, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeSolo, Goal: "cancel over http"})
	captureStdout(t, func() {
		cmdRuns(ctx, st, []string{"cancel", cancelRun.ID})
	})
	waitEvent("run.cancelled", cancelRun.ID)
	if got, _ := st.GetRun(ctx, cancelRun.ID); got.Status != store.RunCancelled {
		t.Fatalf("runs cancel HTTP status = %s", got.Status)
	}
}

func TestSwarmWorkerHardBoundaryRegression(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "swarm-guard", Path: t.TempDir(), SandboxMode: store.SandboxNone})
	if err != nil {
		t.Fatal(err)
	}
	swarmRoot, workers, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Workers:     2,
		Tasks:       []string{"Primary task"},
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	otherSwarm, _, otherTasks, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Workers:     2,
		Tasks:       []string{"Other swarm task"},
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	peer1, peer2 := workers[0], workers[1]
	_ = st.UpdateRunStatus(ctx, peer1.ID, store.RunRunning, "", "", "", "", 0, 0)
	_ = st.UpdateRunStatus(ctx, peer2.ID, store.RunIdle, "", "", "idle", "", 0, 0)

	peer1Env := map[string]string{
		"ENSEMBLE_RUN_ID":      peer1.ID,
		"ENSEMBLE_ROOT_RUN_ID": swarmRoot.ID,
	}
	expectBlock := func(wantCode int, wantSubstr string, args ...string) {
		t.Helper()
		code, out := runCLISubprocess(t, homeDir, peer1Env, args...)
		if code != wantCode {
			t.Fatalf("swarm worker args=%v exit=%d want=%d out=%s", args, code, wantCode, out)
		}
		if wantSubstr != "" && !strings.Contains(out, wantSubstr) {
			t.Fatalf("swarm worker args=%v missing %q:\n%s", args, wantSubstr, out)
		}
	}

	// Exact run_470bda54 regression: depth=1 swarm worker calling `team close` (implicit or explicit --root) MUST fail.
	expectBlock(1, "cannot close", "team", "close")
	expectBlock(1, "cannot close", "team", "close", "--root", swarmRoot.ID, "--summary", "premature close")
	expectBlock(1, "depth-0 team root", "team", "retry-failed")
	expectBlock(1, "cannot steer depth-0 root", "steer", swarmRoot.ID, "spoof human wakeup")
	expectBlock(1, "strict descendants", "runs", "cancel", swarmRoot.ID)
	expectBlock(1, "strict descendants", "runs", "cancel", peer2.ID)
	expectBlock(1, "belongs to team root", "task", "done", otherTasks[0].ID, "--result", "cross-swarm hijack")
	expectBlock(1, "cannot target root", "msg", "broadcast", "--root", otherSwarm.ID, "cross-swarm spam")
	expectBlock(126, "restricted to human operators", "swarm", "--project", "swarm-guard", "--workers", "2", "spawn rogue swarm")

	// Verify Gateway root and peer2 remain completely intact after all blocked attempts.
	gotRoot, _ := st.GetRun(ctx, swarmRoot.ID)
	if gotRoot.Status != store.RunIdle || len(gotRoot.Turns) != 1 {
		t.Fatalf("swarm root mutated despite blocks: status=%s turns=%d", gotRoot.Status, len(gotRoot.Turns))
	}
	gotPeer2, _ := st.GetRun(ctx, peer2.ID)
	if gotPeer2.Status != store.RunIdle {
		t.Fatalf("sibling peer2 mutated despite blocks: status=%s", gotPeer2.Status)
	}
}
