package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
	"github.com/exposir/agent-ensemble/internal/web"
)

func TestLiveEndToEndV2HighAgencyWorkflow(t *testing.T) {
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
