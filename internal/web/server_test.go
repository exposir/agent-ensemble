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
	if steered.Status != store.RunPending || steered.Priority != 90 || steered.Goal != "initial" || len(steered.Turns) != 2 || steered.Turns[1].Prompt != "follow up steer" {
		t.Fatalf("unexpected steered run: %+v", steered)
	}
	detailResp, err := http.Get(ts.URL + "/api/runs/" + run.ID)
	if err != nil || detailResp.StatusCode != 200 {
		t.Fatalf("get single run detail failed: %v", err)
	}
	detailResp.Body.Close()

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

func TestWebAPIOverviewNonNullArraysAndRunLifecycle(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Fresh DB /api/overview must serialize empty slices as [] (never JSON null).
	resp, err := http.Get(ts.URL + "/api/overview")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("overview failed: resp=%v err=%v", resp, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid overview json: %v", err)
	}
	for _, key := range []string{"projects", "runs", "approvals", "posts", "schedules", "tasks"} {
		if _, ok := parsed[key].([]any); !ok {
			t.Fatalf("expected %q to be a JSON array, got %T (%v)", key, parsed[key], parsed[key])
		}
	}

	// 2. Embedded Vite static assets are served with immutable cache headers.
	idxResp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	idxHTML, _ := io.ReadAll(idxResp.Body)
	idxResp.Body.Close()
	if !strings.Contains(string(idxHTML), "/assets/index-") {
		t.Fatalf("expected Vite bundle asset reference in index.html, got: %s", string(idxHTML))
	}

	// 3. Create project, run, post to board, check live log, cancel run, and subscribe SSE.
	workDir := t.TempDir()
	proj, err := st.UpsertProject(context.Background(), store.Project{
		Name:        "apitest",
		Path:        workDir,
		SandboxMode: store.SandboxReadonly,
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateRun(context.Background(), store.Run{
		ProjectID: proj.ID,
		Goal:      "verify cancel and live endpoint",
		Status:    store.RunPending,
	})
	if err != nil {
		t.Fatal(err)
	}

	liveResp, err := http.Get(ts.URL + "/api/runs/" + run.ID + "/live")
	if err != nil || liveResp.StatusCode != http.StatusOK {
		t.Fatalf("live log endpoint failed: resp=%v err=%v", liveResp, err)
	}
	liveResp.Body.Close()

	cancelResp, err := http.Post(ts.URL+"/api/runs/"+run.ID+"/cancel", "application/json", nil)
	if err != nil || cancelResp.StatusCode != http.StatusOK {
		t.Fatalf("cancel endpoint failed: resp=%v err=%v", cancelResp, err)
	}
	cancelResp.Body.Close()
	cancelled, _ := st.GetRun(context.Background(), run.ID)
	if cancelled.Status != store.RunCancelled {
		t.Fatalf("expected RunCancelled, got %s", cancelled.Status)
	}

	postResp, err := http.Post(ts.URL+"/api/board", "application/json",
		bytes.NewBufferString(`{"project_id":"`+proj.ID+`","tag":"test","body":"board smoke"}`))
	if err != nil || postResp.StatusCode != http.StatusCreated {
		t.Fatalf("board post failed: resp=%v err=%v", postResp, err)
	}
	postResp.Body.Close()

	// 3b. Shared team task board API & team close API.
	taskResp, err := http.Post(ts.URL+"/api/tasks", "application/json",
		bytes.NewBufferString(`{"root_run_id":"`+run.ID+`","title":"Investigate lock"}`))
	if err != nil || taskResp.StatusCode != http.StatusCreated {
		t.Fatalf("create task API failed: resp=%v err=%v", taskResp, err)
	}
	taskResp.Body.Close()

	closeResp, err := http.Post(ts.URL+"/api/runs/"+run.ID+"/close", "application/json", nil)
	if err != nil || closeResp.StatusCode != http.StatusOK {
		t.Fatalf("close team API failed: resp=%v err=%v", closeResp, err)
	}
	closeResp.Body.Close()

	// 3c. Default approval_mode is "auto" and can be toggled via API.
	if parsed["approval_mode"] != "auto" {
		t.Fatalf("expected default approval_mode=auto in overview, got %v", parsed["approval_mode"])
	}
	modeResp, err := http.Post(ts.URL+"/api/settings/approval-mode", "application/json",
		bytes.NewBufferString(`{"mode":"manual"}`))
	if err != nil || modeResp.StatusCode != http.StatusOK {
		t.Fatalf("set approval-mode failed: resp=%v err=%v", modeResp, err)
	}
	modeResp.Body.Close()
	if st.GetApprovalMode(context.Background()) != store.ApprovalModeManual {
		t.Fatal("expected approval_mode updated to manual")
	}

	// 4. Verify SSE endpoint flushes connected event immediately.
	sseCtx, cancelSSE := context.WithCancel(context.Background())
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/events", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil || sseResp.StatusCode != http.StatusOK {
		t.Fatalf("sse failed: resp=%v err=%v", sseResp, err)
	}
	buf := make([]byte, 128)
	n, _ := sseResp.Body.Read(buf)
	cancelSSE()
	sseResp.Body.Close()
	if !strings.Contains(string(buf[:n]), "event: connected") {
		t.Fatalf("expected SSE connected event, got %q", string(buf[:n]))
	}
}
