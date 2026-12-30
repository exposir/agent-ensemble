package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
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

func postWithCSRF(url, contentType string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodPost, url, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("X-Ensemble-CSRF", "1")
	return http.DefaultClient.Do(req)
}

func TestLiveEndToEndHighAgencyWorkflow(t *testing.T) {
	homeDir := t.TempDir()
	workDir := t.TempDir()

	// 1. Exercise CLI entrypoints cleanly in-process.
	runMain([]string{"--home", homeDir, "init"})
	runMain([]string{"--home", homeDir, "project", "add", "--name", "e2e", "--path", workDir, "--sandbox", "none", "--max-parallel", "4", "--max-depth", "2"})
	runMain([]string{"--home", homeDir, "meter", "--project", "e2e"})
	runMain([]string{"--home", homeDir, "state", "--project", "e2e", "--path"})

	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Inject a sensitive credential into parent env to prove ShellRunner strips it from worker shells.
	t.Setenv("GITHUB_TOKEN", "ghp_secret_must_be_stripped")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{
		PollInterval: 50 * time.Millisecond,
		MaxGlobal:    4,
	}, log.New(io.Discard, "", 0))
	srv := web.NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	go func() { _ = d.Run(ctx) }()

	proj, err := st.GetProject(ctx, "e2e")
	if err != nil {
		t.Fatal(err)
	}
	stateFile := st.StateFilePath(proj.Name)

	// 2. Parent run executes inside real OS shell:
	//    - verifies GITHUB_TOKEN is stripped
	//    - verifies ENSEMBLE_* runtime lever env vars are present
	//    - updates native STATE.md directly via shell
	//    - spawns a depth-1 child via live HTTP API and posts a finding to the shared blackboard
	parentScript := strings.Join([]string{
		`set -eu`,
		`test -z "${GITHUB_TOKEN:-}"`,
		`test -n "${ENSEMBLE_RUN_ID:-}"`,
		`test "${ENSEMBLE_DEPTH:-}" = "0"`,
		`printf "\n- Verified live shell agency (ref: e2e:1)\n" >> "` + stateFile + `"`,
		`PAYLOAD='{"project_id":"` + proj.ID + `","parent_run_id":"'"$ENSEMBLE_RUN_ID"'","depth":1,"label":"child","goal":"echo child-depth-$ENSEMBLE_DEPTH"}'`,
		`curl -sf -X POST "` + ts.URL + `/api/runs" -H "Content-Type: application/json" -H "X-Ensemble-CSRF: 1" -d "$PAYLOAD" >/dev/null`,
		`POST_BODY='{"project_id":"` + proj.ID + `","channel":"e2e","from_run":"'"$ENSEMBLE_RUN_ID"'","tag":"finding","ref":"e2e:1","body":"parent completed and spawned child"}'`,
		`curl -sf -X POST "` + ts.URL + `/api/board" -H "Content-Type: application/json" -H "X-Ensemble-CSRF: 1" -d "$POST_BODY" >/dev/null`,
		`echo "PARENT_OK"`,
	}, "\n")

	parentRun, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeSolo,
		Label:     "parent",
		Goal:      parentScript,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Wait for both parent (depth 0) and child (depth 1) to complete.
	deadline := time.Now().Add(10 * time.Second)
	for {
		runs, _ := st.ListRuns(ctx, proj.ID, "", 10)
		doneCount := 0
		for _, r := range runs {
			if r.Status == store.RunDone {
				doneCount++
			}
			if r.Status == store.RunFailed {
				t.Fatalf("run %s failed: %s (out=%s)", r.ID, r.LastError, r.Output)
			}
		}
		if doneCount == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for parent+child runs to finish: %+v", runs)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 3. Verify native STATE.md was edited by the agent directly.
	sb, err := os.ReadFile(stateFile)
	if err != nil || !strings.Contains(string(sb), "Verified live shell agency") {
		t.Fatalf("expected STATE.md updated directly by agent, got:\n%s (err=%v)", string(sb), err)
	}

	// 4. Verify live HTTP overview reflects both runs & board post.
	resp, err := http.Get(ts.URL + "/api/overview")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var ov struct {
		Stats store.OverviewStats `json:"stats"`
		Runs  []store.Run         `json:"runs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ov); err != nil {
		t.Fatal(err)
	}
	if ov.Stats.DoneRuns != 2 || ov.Stats.TotalPosts != 1 {
		t.Fatalf("expected 2 done runs and 1 board post, got %+v", ov.Stats)
	}
	foundChild := false
	for _, r := range ov.Runs {
		if r.ParentRunID == parentRun.ID && r.Depth == 1 && strings.Contains(r.Output, "child-depth-1") {
			foundChild = true
		}
	}
	if !foundChild {
		t.Fatalf("expected depth-1 child run with output child-depth-1, got %+v", ov.Runs)
	}

	cancel()
}

func TestFullWorktreeSteerDiffLandAndGCWorkflow(t *testing.T) {
	homeDir := t.TempDir()
	repoDir := t.TempDir()

	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	git("init", "-b", "main")
	git("config", "user.email", "e2e@local")
	git("config", "user.name", "E2E")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-m", "initial")

	runMain([]string{"--home", homeDir, "init"})
	runMain([]string{"--home", homeDir, "project", "add", "--name", "wtdemo", "--path", repoDir, "--sandbox", "worktree"})
	runMain([]string{"--home", homeDir, "service", "plist"})

	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{
		PollInterval: 40 * time.Millisecond,
		MaxGlobal:    2,
	}, log.New(io.Discard, "", 0))
	srv := web.NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	go func() { _ = d.Run(ctx) }()

	proj, _ := st.GetProject(ctx, "wtdemo")

	// Turn 1: create step1.txt inside isolated worktree.
	r1, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeSolo,
		Label:     "feature-wt",
		Goal:      `printf "turn-1\n" > step1.txt && echo "TURN1_DONE"`,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitDone := func(id string) store.Run {
		deadline := time.Now().Add(30 * time.Second)
		for {
			cur, err := st.GetRun(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if cur.Status == store.RunDone {
				return cur
			}
			if cur.Status == store.RunFailed || cur.Status == store.RunCancelled {
				t.Fatalf("run %s ended %s: %s", id, cur.Status, cur.LastError)
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s (cur=%s)", id, cur.Status)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	done1 := waitDone(r1.ID)

	// Main repo must still be untouched before land.
	if _, err := os.Stat(filepath.Join(repoDir, "step1.txt")); !os.IsNotExist(err) {
		t.Fatal("step1.txt leaked to main repo before land")
	}

	// Turn 2: Steer via HTTP API to add step2.txt in the SAME worktree.
	steerRes, err := postWithCSRF(ts.URL+"/api/runs/"+r1.ID+"/steer", "application/json",
		strings.NewReader(`{"message":"test -f step1.txt && printf \"turn-2\\n\" > step2.txt && echo TURN2_DONE"}`))
	if err != nil || steerRes.StatusCode != 200 {
		t.Fatalf("steer failed: resp=%v err=%v", steerRes, err)
	}
	steerRes.Body.Close()
	done2 := waitDone(r1.ID)
	if len(done2.Turns) != 2 || !strings.Contains(done2.Turns[0].Output, "TURN1_DONE") || !strings.Contains(done2.Turns[1].Output, "TURN2_DONE") {
		t.Fatalf("expected 2 preserved turns after steer, got %+v", done2.Turns)
	}
	if done2.WorktreePath != done1.WorktreePath {
		t.Fatalf("expected steer to reuse worktree %s, got %s", done1.WorktreePath, done2.WorktreePath)
	}

	// Inspect diff via HTTP API & CLI entrypoints.
	diffRes, err := http.Get(ts.URL + "/api/runs/" + r1.ID + "/diff")
	if err != nil || diffRes.StatusCode != 200 {
		t.Fatalf("diff API failed: resp=%v err=%v", diffRes, err)
	}
	var drep sandbox.DiffReport
	_ = json.NewDecoder(diffRes.Body).Decode(&drep)
	diffRes.Body.Close()
	if !drep.HasChanges || len(drep.ChangedFiles) != 2 {
		t.Fatalf("expected 2 changed files in diff report, got %+v", drep)
	}

	runMain([]string{"--home", homeDir, "logs", r1.ID})
	runMain([]string{"--home", homeDir, "diff", "--stat", r1.ID})

	// Land worktree into main repo via HTTP API (auto-commits and cleans worktree).
	landRes, err := postWithCSRF(ts.URL+"/api/runs/"+r1.ID+"/land", "application/json", strings.NewReader(`{"cleanup":true}`))
	if err != nil || landRes.StatusCode != 200 {
		t.Fatalf("land API failed: resp=%v err=%v", landRes, err)
	}
	landRes.Body.Close()

	b1, err1 := os.ReadFile(filepath.Join(repoDir, "step1.txt"))
	b2, err2 := os.ReadFile(filepath.Join(repoDir, "step2.txt"))
	if err1 != nil || err2 != nil || strings.TrimSpace(string(b1)) != "turn-1" || strings.TrimSpace(string(b2)) != "turn-2" {
		t.Fatalf("expected both step1.txt & step2.txt landed in main repo; err1=%v err2=%v", err1, err2)
	}

	runMain([]string{"--home", homeDir, "gc", "--project", "wtdemo"})
}

func TestMultiAgentPeerCrossExaminationAndAutonomousDecision(t *testing.T) {
	homeDir := t.TempDir()
	repoDir := t.TempDir()

	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("config", "user.email", "team@local")
	git("config", "user.name", "TeamTest")
	_ = os.WriteFile(filepath.Join(repoDir, "cache.go"), []byte("package cache\n"), 0o644)
	git("add", ".")
	git("commit", "-m", "init")
	mainSHABefore := git("rev-parse", "refs/heads/main")

	runMain([]string{"--home", homeDir, "init"})
	runMain([]string{"--home", homeDir, "project", "add", "--name", "teamrepo", "--path", repoDir})

	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	dCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{
		PollInterval: 30 * time.Millisecond,
		MaxGlobal:    6,
	}, log.New(io.Discard, "", 0))

	proj, _ := st.GetProject(ctx, "teamrepo")

	// Root run creates isolated branch commit while main branch stays untouched.
	lead, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeTeam,
		Label:     "cache-arch-lead",
		Goal:      `echo "// v2 shard lock" >> cache.go && git add cache.go && git commit -m "feat: shard cache" && echo "LEAD_ROUND1"`,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Seed shared tasks with dependency t1 -> t2 so the team stays open in idle after Turn 1.
	t1, err := st.CreateTeamTask(ctx, store.TeamTask{RootRunID: lead.ID, ProjectID: proj.ID, Title: "Audit cache locking", CreatedBy: lead.ID})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := st.CreateTeamTask(ctx, store.TeamTask{RootRunID: lead.ID, ProjectID: proj.ID, Title: "Verify sharded mutex benchmark", BlockedBy: []string{t1.ID}, CreatedBy: lead.ID})
	if err != nil {
		t.Fatal(err)
	}

	// Teammate run enters persistent idle after Turn 1.
	mate, err := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		ParentRunID: lead.ID,
		Depth:       1,
		Mode:        store.RunModeSolo,
		Label:       "proposer",
		SandboxMode: store.SandboxReadonly,
		Goal:        `echo "PROPOSAL: global RWLock"`,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Run Turn 1 of lead + mate cleanly to idle (without auto-waking ShellRunner with markdown task prompts).
	d.Tick(dCtx)
	d.WaitIdle()

	// Exercise the full flat Peer-to-Peer Mesh CLI: peers, shared task list with blocked_by,
	// direct peer-to-peer mailbox send/broadcast/inbox, decide-team, and team close!
	t.Setenv("ENSEMBLE_RUN_ID", lead.ID)
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", lead.ID)
	t.Setenv("ENSEMBLE_PROJECT", "teamrepo")

	runMain([]string{"--home", homeDir, "peers"})
	runMain([]string{"--home", homeDir, "task", "list"})
	runMain([]string{"--home", homeDir, "task", "claim", t1.ID})
	runMain([]string{"--home", homeDir, "task", "done", t1.ID, "--result", "Found RWLock writer starvation"})

	// Direct peer-to-peer message from mate -> lead, plus broadcast!
	t.Setenv("ENSEMBLE_RUN_ID", mate.ID)
	runMain([]string{"--home", homeDir, "task", "claim", t2.ID})
	runMain([]string{"--home", homeDir, "task", "done", t2.ID, "--result", "16-way sharded mutex 3.2x faster"})
	runMain([]string{"--home", homeDir, "msg", "send", "lead", "--kind", "rebuttal", "--ref", "cache.go:1", "Benchmark verified: conceding RWLock, adopting 16-way sharded mutex"})
	runMain([]string{"--home", homeDir, "msg", "broadcast", "--ref", "cache.go:1", "All tasks verified; ready to close"})

	t.Setenv("ENSEMBLE_RUN_ID", lead.ID)
	runMain([]string{"--home", homeDir, "msg", "inbox"})
	runMain([]string{"--home", homeDir, "team", "close", "--chosen", "16-way sharded sync.Mutex", "--rejected", "Global sync.RWMutex (writer starvation)", "--ref", "cache.go:1"})
	t.Setenv("ENSEMBLE_RUN_ID", "")
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", "")
	t.Setenv("ENSEMBLE_PROJECT", "")

	// Verify team mailbox stream, shared tasks, team closure, and STATE.md update!
	teamPosts, err := st.ListTeamPosts(ctx, lead.ID)
	if err != nil || len(teamPosts) != 3 || !st.HasDecisionPost(ctx, lead.ID) {
		t.Fatalf("expected 3 ordered team mailbox/decision posts, got %d: %+v", len(teamPosts), teamPosts)
	}
	openCnt, inProgCnt, doneCnt, _ := st.CountTeamTasksByStatus(ctx, lead.ID)
	if openCnt != 0 || inProgCnt != 0 || doneCnt != 2 {
		t.Fatalf("expected 2 done shared tasks, got open=%d in_progress=%d done=%d", openCnt, inProgCnt, doneCnt)
	}
	closedLead, _ := st.GetRun(ctx, lead.ID)
	closedMate, _ := st.GetRun(ctx, mate.ID)
	if closedLead.Status != store.RunDone || closedMate.Status != store.RunDone {
		t.Fatalf("expected team close to mark all peers Done, got lead=%s mate=%s", closedLead.Status, closedMate.Status)
	}
	stateBytes, _ := os.ReadFile(st.StateFilePath("teamrepo"))
	if !strings.Contains(string(stateBytes), "16-way sharded sync.Mutex") {
		t.Fatalf("expected autonomous decision appended to STATE.md, got:\n%s", string(stateBytes))
	}

	// Verify main branch in repoDir was NOT modified or moved!
	mainSHAAfter := git("rev-parse", "refs/heads/main")
	if mainSHAAfter != mainSHABefore {
		t.Fatalf("main branch moved during autonomous run! before=%s after=%s", mainSHABefore, mainSHAAfter)
	}
	if mainContent, _ := os.ReadFile(filepath.Join(repoDir, "cache.go")); strings.Contains(string(mainContent), "v2 shard lock") {
		t.Fatal("autonomous branch commit leaked into main branch working tree!")
	}
}

func TestP2P3CLISpawnIsolatedAssigneeNoWakeScheduleAndApprovalCommands(t *testing.T) {
	homeDir := t.TempDir()
	workDir := t.TempDir()

	runMain([]string{"--home", homeDir, "init"})
	runMain([]string{"--home", homeDir, "project", "add", "--name", "clip3", "--path", workDir, "--sandbox", "readonly"})
	runMain([]string{"--home", homeDir, "project", "list"})
	runMain([]string{"--home", homeDir, "config", "approval-mode", "manual"})
	runMain([]string{"--home", homeDir, "config", "approval-mode"})

	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	if got := st.GetApprovalMode(ctx); got != store.ApprovalModeManual {
		t.Fatalf("expected CLI config approval-mode manual, got %s", got)
	}

	// Spawn a team root + isolated child + assigned task DAG + passive --no-wake message via CLI!
	runMain([]string{"--home", homeDir, "team", "--project", "clip3", "--label", "p3-lead", "Coordinate P3 audit"})
	runs, err := st.ListRuns(ctx, "", "", 10)
	if err != nil || len(runs) != 1 || runs[0].Mode != store.RunModeTeam {
		t.Fatalf("expected 1 team root run created via CLI, got %+v err=%v", runs, err)
	}
	root := runs[0]

	t.Setenv("ENSEMBLE_PROJECT", "clip3")
	t.Setenv("ENSEMBLE_RUN_ID", root.ID)
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", root.ID)

	runMain([]string{"--home", homeDir, "spawn", "--label", "iso-auditor", "--isolated", "Audit in isolated sub-worktree"})
	runMain([]string{"--home", homeDir, "task", "add", "--title", "Verify edge cases", "--assignee", "iso-auditor", "Check all P3 invariants"})
	runMain([]string{"--home", homeDir, "task", "list", "--json"})
	runMain([]string{"--home", homeDir, "peers", "--json"})
	runMain([]string{"--home", homeDir, "msg", "send", "iso-auditor", "--kind", "fyi", "--no-wake", "Passive context note"})
	runMain([]string{"--home", homeDir, "decide-team", "--chosen", "Transactional Quiescence", "--rejected", "Polling Heuristic", "--ref", "team.go:460"})

	t.Setenv("ENSEMBLE_RUN_ID", "")
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", "")
	t.Setenv("ENSEMBLE_PROJECT", "")

	peers, _ := st.ListTeamPeers(ctx, root.ID)
	if len(peers) != 2 || peers[1].SandboxMode != store.SandboxIsolated {
		t.Fatalf("expected isolated child run via --isolated flag, got %+v", peers)
	}
	tasks, _ := st.ListTeamTasks(ctx, root.ID)
	if len(tasks) != 1 || tasks[0].Assignee != "iso-auditor" {
		t.Fatalf("expected task Assignee='iso-auditor', got %+v", tasks)
	}
	posts, _ := st.ListTeamPosts(ctx, root.ID)
	var foundNoWake bool
	for _, p := range posts {
		if p.Kind == "fyi" && p.NoWake {
			foundNoWake = true
		}
	}
	if !foundNoWake {
		t.Fatalf("expected --no-wake post persisted with NoWake=true, got %+v", posts)
	}

	// Exercise task fail, runs list/show/cancel, post/board, approve/inbox/decide, schedule add/list/disable/enable/run, and status CLI!
	runMain([]string{"--home", homeDir, "task", "fail", tasks[0].ID, "--result", "Simulated failure check"})
	failedTask, _ := st.GetTeamTask(ctx, tasks[0].ID)
	if failedTask.Status != store.TaskFailed {
		t.Fatalf("expected TaskFailed, got %s", failedTask.Status)
	}

	runMain([]string{"--home", homeDir, "post", "--project", "clip3", "--tag", "p3", "CLI post smoke"})
	runMain([]string{"--home", homeDir, "board", "--project", "clip3", "--grep", "smoke"})
	runMain([]string{"--home", homeDir, "runs", "list", "--project", "clip3"})
	runMain([]string{"--home", homeDir, "runs", "show", root.ID})
	runMain([]string{"--home", homeDir, "runs", "cancel", peers[1].ID})

	apr, err := st.CreateApproval(ctx, store.Approval{
		ProjectID:   root.ProjectID,
		Category:    "decision",
		Title:       "Approve P3 gate",
		Recommended: "A",
	})
	if err != nil {
		t.Fatal(err)
	}
	runMain([]string{"--home", homeDir, "inbox"})
	runMain([]string{"--home", homeDir, "decide", apr.ID, "--approve", "--note", "verified"})
	decidedApr, _ := st.GetApproval(ctx, apr.ID)
	if decidedApr.Status != store.ApprovalApproved {
		t.Fatalf("expected CLI decide --approve to approve %s, got %s", apr.ID, decidedApr.Status)
	}

	runMain([]string{"--home", homeDir, "schedule", "add", "--project", "clip3", "--name", "p3-cron", "--every", "5m", "--goal", "echo cron"})
	runMain([]string{"--home", homeDir, "schedule", "list"})
	scs, _ := st.ListSchedules(ctx)
	if len(scs) != 1 {
		t.Fatalf("expected 1 schedule created via CLI, got %d", len(scs))
	}
	runMain([]string{"--home", homeDir, "schedule", "disable", scs[0].ID})
	runMain([]string{"--home", homeDir, "schedule", "enable", scs[0].ID})
	runMain([]string{"--home", homeDir, "schedule", "run", scs[0].ID})
	runMain([]string{"--home", homeDir, "status"})
}

func TestSpawnEachHomogeneousShardsAndTeamRetryFailedCLIAndHTTP(t *testing.T) {
	// 1. Deterministic unit checks on expandSpawnShards guardrails.
	if _, err := expandSpawnShards("Audit {{item}}", "audit", "only-one"); err == nil {
		t.Fatal("expected --each with <2 items to be rejected")
	}
	if _, err := expandSpawnShards("Audit everything without placeholder", "audit", "modA,modB"); err == nil {
		t.Fatal("expected --each without {{item}} placeholder to be rejected")
	}
	if _, err := expandSpawnShards("Audit {{item}}", "audit", "modA, modA"); err == nil {
		t.Fatal("expected --each with duplicate expanded shard prompts to be rejected")
	}
	shards, err := expandSpawnShards("Audit {{item}} [{{index}}/{{total}}]", "sec", "internal/store, internal/daemon, internal/web")
	if err != nil || len(shards) != 3 {
		t.Fatalf("expected 3 expanded shards, got %+v err=%v", shards, err)
	}
	if shards[0].Label != "sec-internal-store" || shards[1].Prompt != "Audit internal/daemon [2/3]" {
		t.Fatalf("unexpected expanded shard metadata: %+v", shards)
	}

	// 2. End-to-end CLI `spawn --each` inside a team + HTTP & CLI `retry-failed`.
	homeDir := t.TempDir()
	workDir := t.TempDir()
	runMain([]string{"--home", homeDir, "init"})
	runMain([]string{"--home", homeDir, "project", "add", "--name", "shardproj", "--path", workDir, "--sandbox", "none"})

	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	runMain([]string{"--home", homeDir, "team", "--project", "shardproj", "--label", "audit-lead", "Coordinate 3-shard review"})
	roots, _ := st.ListRuns(ctx, "", "", 10)
	if len(roots) != 1 {
		t.Fatalf("expected 1 root run, got %d", len(roots))
	}
	root := roots[0]

	t.Setenv("ENSEMBLE_PROJECT", "shardproj")
	t.Setenv("ENSEMBLE_RUN_ID", root.ID)
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", root.ID)
	runMain([]string{"--home", homeDir, "spawn", "--label", "audit", "--each", "pkg/alpha,pkg/beta,pkg/gamma", "Inspect {{item}} invariants"})
	t.Setenv("ENSEMBLE_RUN_ID", "")
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", "")
	t.Setenv("ENSEMBLE_PROJECT", "")

	peers, err := st.ListTeamPeers(ctx, root.ID)
	if err != nil || len(peers) != 4 {
		t.Fatalf("expected root + 3 shards = 4 team peers, got %d err=%v", len(peers), err)
	}
	// Mark root, alpha, gamma as Done, and beta as Failed; verify HTTP POST /api/runs/{id}/retry-failed wakes ONLY beta!
	_ = st.UpdateRunStatus(ctx, root.ID, store.RunDone, "", "", "initial partial summary", "", 0, 10)
	_ = st.UpdateRunStatus(ctx, peers[1].ID, store.RunDone, "", "", "alpha ok", "", 0, 10)
	_ = st.UpdateRunStatus(ctx, peers[2].ID, store.RunFailed, "", "", "", "beta timeout", 0, 10)
	_ = st.UpdateRunStatus(ctx, peers[3].ID, store.RunDone, "", "", "gamma ok", "", 0, 10)

	srv := web.NewServer(st, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := postWithCSRF(ts.URL+"/api/runs/"+root.ID+"/retry-failed", "application/json", strings.NewReader(`{"message":"Resume beta shard"}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /retry-failed failed: resp=%v err=%v", resp, err)
	}
	var payload struct {
		Retried int         `json:"retried"`
		Runs    []store.Run `json:"runs"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&payload)
	resp.Body.Close()
	if payload.Retried != 1 || len(payload.Runs) != 1 || payload.Runs[0].ID != peers[2].ID {
		t.Fatalf("expected HTTP retry-failed to retry only beta (%s), got %+v", peers[2].ID, payload)
	}

	gotRoot, _ := st.GetRun(ctx, root.ID)
	gotAlpha, _ := st.GetRun(ctx, peers[1].ID)
	gotBeta, _ := st.GetRun(ctx, peers[2].ID)
	gotGamma, _ := st.GetRun(ctx, peers[3].ID)
	if gotRoot.Status != store.RunIdle {
		t.Fatalf("expected finished team root returned to RunIdle awaiting retried shard, got %s", gotRoot.Status)
	}
	if gotAlpha.Status != store.RunDone || len(gotAlpha.Turns) != 1 || gotGamma.Status != store.RunDone || len(gotGamma.Turns) != 1 {
		t.Fatalf("expected completed shards alpha & gamma untouched, got alpha=%s(%d) gamma=%s(%d)", gotAlpha.Status, len(gotAlpha.Turns), gotGamma.Status, len(gotGamma.Turns))
	}
	if gotBeta.Status != store.RunPending || len(gotBeta.Turns) != 2 {
		t.Fatalf("expected beta woken to RunPending Turn #2, got status=%s turns=%d", gotBeta.Status, len(gotBeta.Turns))
	}

	// Also test CLI `ensemble team retry-failed` when another active shard fails.
	_, _ = st.SteerRun(ctx, peers[3].ID, "Run second pass on gamma")
	_ = st.UpdateRunStatus(ctx, peers[3].ID, store.RunFailed, "", "", "", "gamma flake", 0, 10)
	runMain([]string{"--home", homeDir, "team", "retry-failed", "--root", root.ID, "--prompt", "Re-verify gamma"})
	gotGammaAfter, _ := st.GetRun(ctx, peers[3].ID)
	if gotGammaAfter.Status != store.RunPending || len(gotGammaAfter.Turns) != 3 {
		t.Fatalf("expected CLI team retry-failed to wake gamma to RunPending Turn #3, got status=%s turns=%d", gotGammaAfter.Status, len(gotGammaAfter.Turns))
	}
}

func TestSpawnEachBoundaryMatrixAndLiveWaitExecution(t *testing.T) {
	// 1. Newline delimiters, empty entries, custom label template, slug collision dedup, CJK, symbol fallback, and 128-shard ceiling.
	nlShards, err := expandSpawnShards(
		"Check {{item}} (#{{index}}/{{total}})",
		"w-{{index}}-{{item}}",
		" , alpha \n beta \r\n , gamma , ",
	)
	if err != nil || len(nlShards) != 3 {
		t.Fatalf("expected 3 newline/comma shards, got %+v err=%v", nlShards, err)
	}
	if nlShards[0].Label != "w-1-alpha" || nlShards[2].Label != "w-3-gamma" || nlShards[1].Prompt != "Check beta (#2/3)" {
		t.Fatalf("unexpected custom template shards: %+v", nlShards)
	}

	// Distinct prompts ("a/b" vs "a-b") whose slugs collide ("a-b") must auto-deduplicate labels!
	collide, err := expandSpawnShards("Inspect {{item}}", "sec", "a/b, a-b")
	if err != nil || len(collide) != 2 || collide[0].Label != "sec-a-b" || collide[1].Label != "sec-a-b-2" {
		t.Fatalf("expected colliding shard slugs deduplicated, got %+v err=%v", collide, err)
	}

	// CJK and symbol-only shard items.
	cjkSym, err := expandSpawnShards("Audit {{item}}", "审", "存储引擎, @@@")
	if err != nil || len(cjkSym) != 2 || cjkSym[0].Label != "审-存储引擎" || cjkSym[1].Label != "审-shard-2" {
		t.Fatalf("unexpected CJK/symbol shard labels: %+v err=%v", cjkSym, err)
	}

	// 128 items accepted; 129 items rejected.
	items128 := make([]string, 128)
	for i := range items128 {
		items128[i] = filepath.Join("pkg", string(rune('a'+(i%26))), strconv.Itoa(i))
	}
	if ok128, err := expandSpawnShards("Check {{item}}", "b", strings.Join(items128, ",")); err != nil || len(ok128) != 128 {
		t.Fatalf("expected 128 shards accepted at ceiling, got len=%d err=%v", len(ok128), err)
	}
	items129 := append(append([]string(nil), items128...), "pkg/extra/129")
	if _, err := expandSpawnShards("Check {{item}}", "b", strings.Join(items129, ",")); err == nil {
		t.Fatal("expected 129 shards (> maxSpawnShards=128) to be rejected")
	}

	// 2. Live end-to-end `spawn --each --wait` + `team retry-failed --wait --json` against a real running ShellRunner Daemon!
	homeDir := t.TempDir()
	workDir := t.TempDir()
	runMain([]string{"--home", homeDir, "init"})
	runMain([]string{"--home", homeDir, "project", "add", "--name", "waitshards", "--path", workDir, "--sandbox", "none"})

	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	dCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{
		PollInterval:  20 * time.Millisecond,
		MaxGlobal:     6,
		LaunchSpacing: -1,
	}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(dCtx) }()

	runMain([]string{
		"--home", homeDir,
		"spawn", "--project", "waitshards",
		"--label", "live",
		"--each", "one,two,three",
		"--wait", "--timeout", "10s",
		"echo SHARD_DONE_{{item}}_{{index}}_OF_{{total}}",
	})

	runs, err := st.ListRuns(context.Background(), "", "", 10)
	if err != nil || len(runs) != 3 {
		t.Fatalf("expected 3 finished runs from spawn --each --wait, got %d err=%v", len(runs), err)
	}
	seenOutputs := make(map[string]bool)
	for _, r := range runs {
		if r.Status != store.RunDone {
			t.Fatalf("expected shard %s RunDone after --wait, got %s (%s)", r.Label, r.Status, r.LastError)
		}
		seenOutputs[strings.TrimSpace(r.Output)] = true
	}
	for _, wantOut := range []string{"SHARD_DONE_one_1_OF_3", "SHARD_DONE_two_2_OF_3", "SHARD_DONE_three_3_OF_3"} {
		if !seenOutputs[wantOut] {
			t.Fatalf("missing expected shard output %q in %v", wantOut, seenOutputs)
		}
	}

	// 3. Exercise `team retry-failed --wait --json` end-to-end when a shard fails initially and succeeds on retry!
	proj, _ := st.GetProject(context.Background(), "waitshards")
	flagFile := filepath.Join(workDir, "ready.flag")
	teamLead, _ := st.CreateRun(context.Background(), store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeTeam,
		Label:     "flag-lead",
		Goal:      "echo LEAD_INIT",
	})
	flakyChild, _ := st.CreateRun(context.Background(), store.Run{
		ProjectID:   proj.ID,
		ParentRunID: teamLead.ID,
		Depth:       1,
		Mode:        store.RunModeSolo,
		Label:       "flaky-child",
		Goal:        "test -f " + flagFile + " && echo CHILD_RECOVERED",
	})
	d.Notify()

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := st.GetRun(context.Background(), flakyChild.ID)
		if got.Status == store.RunFailed {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got, _ := st.GetRun(context.Background(), flakyChild.ID); got.Status != store.RunFailed {
		t.Fatalf("expected flakyChild to fail before ready.flag exists, got %s", got.Status)
	}

	if err := os.WriteFile(flagFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	runMain([]string{
		"--home", homeDir,
		"team", "retry-failed",
		"--root", teamLead.ID,
		"--prompt", "test -f " + flagFile + " && echo CHILD_RECOVERED",
		"--wait", "--timeout", "10s",
		"--json",
	})
	d.Notify()

	recoveredChild, _ := st.GetRun(context.Background(), flakyChild.ID)
	if (recoveredChild.Status != store.RunIdle && recoveredChild.Status != store.RunDone) || !strings.Contains(recoveredChild.Output, "CHILD_RECOVERED") {
		t.Fatalf("expected flakyChild recovered via CLI team retry-failed --wait, got status=%s out=%q", recoveredChild.Status, recoveredChild.Output)
	}
}

func TestCrossRepoChiefDelegationCLIAndAuditPost(t *testing.T) {
	homeDir := t.TempDir()
	homeRepo := t.TempDir()
	subRepo := t.TempDir()

	runMain([]string{"--home", homeDir, "init"})
	runMain([]string{"--home", homeDir, "project", "add", "--name", "ai-home", "--path", homeRepo, "--sandbox", "readonly"})
	runMain([]string{"--home", homeDir, "project", "add", "--name", "agent-peer", "--path", subRepo, "--sandbox", "readonly"})

	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	// Create parent ai-home Chief, then invoke `ensemble chief --project agent-peer ...` from inside its env!
	runMain([]string{"--home", homeDir, "chief", "--project", "ai-home", "Coordinate cross-repo audit"})
	homeProj, _ := st.GetProject(ctx, "ai-home")
	homeChief, err := st.GetProjectChief(ctx, homeProj.ID)
	if err != nil {
		t.Fatalf("expected ai-home standing chief, err=%v", err)
	}

	t.Setenv("ENSEMBLE_RUN_ID", homeChief.ID)
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", homeChief.ID)
	t.Setenv("ENSEMBLE_PROJECT", "ai-home")
	runMain([]string{"--home", homeDir, "chief", "--project", "agent-peer", "Audit daemon shutdown latency"})
	t.Setenv("ENSEMBLE_RUN_ID", "")
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", "")
	t.Setenv("ENSEMBLE_PROJECT", "")

	subProj, _ := st.GetProject(ctx, "agent-peer")
	subChief, err := st.GetProjectChief(ctx, subProj.ID)
	if err != nil || subChief.Mode != store.RunModeChief || !strings.Contains(subChief.Label, "常驻组长") {
		t.Fatalf("expected sub-repo standing chief created, got %+v err=%v", subChief, err)
	}

	posts, err := st.ListTeamPosts(ctx, homeChief.ID)
	if err != nil {
		t.Fatal(err)
	}
	var foundAudit bool
	for _, p := range posts {
		if p.Tag == "cross-repo" && p.NoWake && p.Ref == subChief.ID {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatalf("expected cross-repo audit post referencing %s on caller board, got %+v", subChief.ID, posts)
	}

	// CLI `ensemble swarm` creates 0-Lead virtual anchor + N equal workers + seeded tasks!
	runMain([]string{
		"--home", homeDir,
		"swarm", "--project", "agent-peer",
		"--workers", "2",
		"--sandbox", "readonly",
		"--task", "Audit IPC protocol",
		"--task", "Audit process reaper",
		"--json",
		"Leaderless peer audit",
	})
	peerRuns, _ := st.ListRuns(ctx, subProj.ID, "", 20)
	var swarmRoot *store.Run
	for i := range peerRuns {
		if peerRuns[i].Depth == 0 && peerRuns[i].Mode == store.RunModeSwarm {
			swarmRoot = &peerRuns[i]
			break
		}
	}
	if swarmRoot == nil || swarmRoot.Status != store.RunIdle {
		t.Fatalf("expected leaderless swarm anchor created via CLI, got %+v", swarmRoot)
	}
	swPeers, _ := st.ListTeamPeers(ctx, swarmRoot.ID)
	swTasks, _ := st.ListTeamTasks(ctx, swarmRoot.ID)
	if len(swPeers) != 3 || len(swTasks) != 2 {
		t.Fatalf("expected 1 anchor + 2 workers & 2 seeded tasks, got peers=%d tasks=%d", len(swPeers), len(swTasks))
	}
}

func TestAutopilotScheduleCLIGitChangeChiefRunAndDelete(t *testing.T) {
	homeDir := t.TempDir()
	repoDir := t.TempDir()

	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	git("init", "-b", "main")
	git("config", "user.email", "e2e@local")
	git("config", "user.name", "E2E")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# autoapp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-m", "initial")

	runMain([]string{"--home", homeDir, "init"})
	runMain([]string{"--home", homeDir, "project", "add", "--name", "autoapp", "--path", repoDir, "--sandbox", "worktree"})

	runMain([]string{
		"--home", homeDir,
		"schedule", "add",
		"--project", "autoapp",
		"--name", "commit-audit",
		"--trigger", "git_change",
		"--target", "chief",
		"--every", "15m",
		"--daily-budget", "12.5",
		"--sandbox", "worktree",
		"Audit newly landed commits for concurrency regressions",
	})

	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	scs, err := st.ListSchedules(ctx)
	if err != nil || len(scs) != 1 {
		t.Fatalf("expected 1 autopilot schedule, got %d err=%v", len(scs), err)
	}
	sc := scs[0]
	if sc.TriggerMode != store.TriggerGitChange || sc.TargetMode != store.RunModeChief || sc.DailyBudgetUSD != 12.5 || sc.IntervalSec != 900 || sc.SandboxMode != store.SandboxWorktree {
		t.Fatalf("unexpected autopilot schedule fields: %+v", sc)
	}
	if len(sc.LastSeenSHA) < 7 {
		t.Fatalf("expected git_change schedule add to baseline repo HEAD SHA, got %q", sc.LastSeenSHA)
	}
	if sc.Goal != "Audit newly landed commits for concurrency regressions" {
		t.Fatalf("expected positional schedule goal, got %q", sc.Goal)
	}

	runMain([]string{"--home", homeDir, "schedule", "run", sc.ID})
	proj, _ := st.GetProject(ctx, "autoapp")
	chief, err := st.GetProjectChief(ctx, proj.ID)
	if err != nil || chief.Mode != store.RunModeChief || !strings.Contains(chief.Goal, "Audit newly landed commits") {
		t.Fatalf("expected schedule run --target chief to dispatch to standing project chief, got %+v err=%v", chief, err)
	}

	runMain([]string{"--home", homeDir, "schedule", "delete", sc.ID})
	after, _ := st.ListSchedules(ctx)
	if len(after) != 0 {
		t.Fatalf("expected schedule delete to remove %s, remaining=%+v", sc.ID, after)
	}
}
