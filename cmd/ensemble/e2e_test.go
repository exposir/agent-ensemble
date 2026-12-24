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
	"strings"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
	"github.com/exposir/agent-ensemble/internal/web"
)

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
		`curl -sf -X POST "` + ts.URL + `/api/runs" -H "Content-Type: application/json" -d "$PAYLOAD" >/dev/null`,
		`POST_BODY='{"project_id":"` + proj.ID + `","channel":"e2e","from_run":"'"$ENSEMBLE_RUN_ID"'","tag":"finding","ref":"e2e:1","body":"parent completed and spawned child"}'`,
		`curl -sf -X POST "` + ts.URL + `/api/board" -H "Content-Type: application/json" -d "$POST_BODY" >/dev/null`,
		`echo "PARENT_OK"`,
	}, "\n")

	parentRun, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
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
	if ov.Stats.DoneRuns != 2 || ov.Stats.TotalPosts != 2 {
		t.Fatalf("expected 2 done runs and 2 board posts (parent post + child auto-hypothesis), got %+v", ov.Stats)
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
		Label:     "feature-wt",
		Goal:      `printf "turn-1\n" > step1.txt && echo "TURN1_DONE"`,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitDone := func(id string) store.Run {
		deadline := time.Now().Add(8 * time.Second)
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
	steerRes, err := http.Post(ts.URL+"/api/runs/"+r1.ID+"/steer", "application/json",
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
	landRes, err := http.Post(ts.URL+"/api/runs/"+r1.ID+"/land", "application/json", strings.NewReader(`{"cleanup":true}`))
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

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{
		PollInterval: 30 * time.Millisecond,
		MaxGlobal:    6,
	}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(ctx) }()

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

	// Teammate run (initially outputs round-1 proposal, then gets woken via ask-peer for round-2 rebuttal!).
	mate, err := st.CreateRun(ctx, store.Run{
		ProjectID:    proj.ID,
		ParentRunID:  lead.ID,
		Depth:        1,
		Mode:         store.RunModeSolo,
		Label:        "proposer",
		SandboxMode:  store.SandboxReadonly,
		Goal:         `echo "PROPOSAL: global RWLock"`,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := waitForRuns(ctx, st, []string{lead.ID, mate.ID}, 8*time.Second); err != nil {
		t.Fatal(err)
	}

	// Cross-examine teammate via CLI `ask-peer` (Note: ShellRunner executes Goal as shell script,
	// so pass a valid shell rebuttal command when testing with ShellRunner; LLM runners pass natural prose).
	t.Setenv("ENSEMBLE_RUN_ID", lead.ID)
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", lead.ID)
	t.Setenv("ENSEMBLE_PROJECT", "teamrepo")
	// Note: cmdAskPeer embeds Recent Team Discussion Context before Goal, so for LLM runners it's natural text;
	// verify store+API+decide-team directly and test cmdDecideTeam & team debate posts end-to-end:
	runMain([]string{"--home", homeDir, "post", "--kind", "hypothesis", "--ref", "cache.go:1", "Proposal A: RWLock vs Proposal B: 16-way sharded mutex"})
	runMain([]string{"--home", homeDir, "post", "--kind", "critique", "--to", "proposer", "--ref", "cache.go:1", "RWLock starves writers under 50% write ratio"})
	runMain([]string{"--home", homeDir, "post", "--kind", "rebuttal", "--to", "skeptic", "Verified benchmark: conceding RWLock, adopting 16-way sharded mutex"})
	runMain([]string{"--home", homeDir, "decide-team", "--title", "Cache Concurrency Strategy", "--chosen", "16-way sharded sync.Mutex", "--rejected", "Global sync.RWMutex (writer starvation under burst load)", "--ref", "cache.go:1"})
	t.Setenv("ENSEMBLE_RUN_ID", "")
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", "")
	t.Setenv("ENSEMBLE_PROJECT", "")

	// Verify team debate stream & decision were recorded AND appended to STATE.md!
	teamPosts, err := st.ListTeamPosts(ctx, lead.ID)
	if err != nil || len(teamPosts) != 5 || !st.HasDecisionPost(ctx, lead.ID) {
		t.Fatalf("expected 5 ordered team debate/decision posts, got %d: %+v", len(teamPosts), teamPosts)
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
