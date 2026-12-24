package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
)

func TestWebAPIStateViewerAndHostExecApproval(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Embedded UI loads cleanly.
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "Agent Ensemble") {
		t.Fatalf("unexpected index response: code=%d", resp.StatusCode)
	}

	// 2. Register project via API & inspect + update native STATE.md.
	workDir := t.TempDir()
	resp2, err := http.Post(ts.URL+"/api/projects", "application/json",
		bytes.NewBufferString(`{"name":"webdemo","path":"`+workDir+`","sandbox_mode":"readonly"}`))
	if err != nil || resp2.StatusCode != http.StatusCreated {
		t.Fatalf("create project failed: resp=%v err=%v", resp2, err)
	}
	var proj store.Project
	_ = json.NewDecoder(resp2.Body).Decode(&proj)
	resp2.Body.Close()

	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/state",
		bytes.NewBufferString(`{"project":"webdemo","content":"# webdemo\nupdated inline\n"}`))
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil || putResp.StatusCode != 200 {
		t.Fatalf("put state failed: %v", err)
	}
	putResp.Body.Close()

	respState, err := http.Get(ts.URL + "/api/state?project=webdemo")
	if err != nil || respState.StatusCode != 200 {
		t.Fatalf("state endpoint failed: %v", err)
	}
	var stateResp map[string]string
	_ = json.NewDecoder(respState.Body).Decode(&stateResp)
	respState.Body.Close()
	if !strings.Contains(stateResp["content"], "updated inline") {
		t.Fatalf("unexpected STATE.md content: %+v", stateResp)
	}

	// 2b. Create and steer a run via API.
	run, err := st.CreateRun(context.Background(), store.Run{ProjectID: proj.ID, Goal: "initial", Status: store.RunDone})
	if err != nil {
		t.Fatal(err)
	}
	steerResp, err := http.Post(ts.URL+"/api/runs/"+run.ID+"/steer", "application/json",
		bytes.NewBufferString(`{"message":"follow up steer"}`))
	if err != nil || steerResp.StatusCode != 200 {
		t.Fatalf("steer run failed: resp=%v err=%v", steerResp, err)
	}
	steerResp.Body.Close()
	steered, _ := st.GetRun(context.Background(), run.ID)
	if steered.Status != store.RunPending || steered.Priority != 90 || steered.Goal != "follow up steer" {
		t.Fatalf("unexpected steered run: %+v", steered)
	}

	prioResp, err := http.Post(ts.URL+"/api/runs/"+run.ID+"/priority", "application/json",
		bytes.NewBufferString(`{"priority":75}`))
	if err != nil || prioResp.StatusCode != 200 {
		t.Fatalf("set priority failed: resp=%v err=%v", prioResp, err)
	}
	prioResp.Body.Close()
	reprio, _ := st.GetRun(context.Background(), run.ID)
	if reprio.Priority != 75 {
		t.Fatalf("expected priority 75, got %d", reprio.Priority)
	}

	// 3. Create approval with host ExecCmd and approve via API -> host executes command out-of-band!
	apr, err := st.CreateApproval(context.Background(), store.Approval{
		ProjectID:   proj.ID,
		Category:    "external_write",
		Title:       "Run privileged host action",
		ExecCmd:     "echo host-executed-ok",
		ExecDir:     workDir,
		Recommended: "A",
	})
	if err != nil {
		t.Fatal(err)
	}
	resp3, err := http.Post(ts.URL+"/api/approvals/"+apr.ID+"/decide", "application/json",
		bytes.NewBufferString(`{"status":"approved","decision":"A","note":"ship it"}`))
	if err != nil || resp3.StatusCode != http.StatusOK {
		t.Fatalf("decide approval failed: resp=%v err=%v", resp3, err)
	}
	var decided store.Approval
	_ = json.NewDecoder(resp3.Body).Decode(&decided)
	resp3.Body.Close()
	if decided.ExecOutput != "host-executed-ok" {
		t.Fatalf("expected host exec output 'host-executed-ok', got %q", decided.ExecOutput)
	}
}
