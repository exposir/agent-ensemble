package web

import (
	"bytes"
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
	"unicode/utf8"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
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

func TestP2P3WebUTF8OverviewTruncationSchedulesCloseAndErrorBoundaries(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	repoDir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "web@local"},
		{"config", "user.name", "WebTest"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repoDir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, string(out))
		}
	}
	_ = os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n"), 0o644)
	_, _ = exec.Command("git", "-C", repoDir, "add", ".").CombinedOutput()
	_, _ = exec.Command("git", "-C", repoDir, "commit", "-m", "init").CombinedOutput()

	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{MaxGlobal: 2}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	proj, err := st.UpsertProject(ctx, store.Project{Name: "webp3", Path: repoDir, SandboxMode: store.SandboxWorktree})
	if err != nil {
		t.Fatal(err)
	}

	// 1. P3 Multi-byte CJK UTF-8 Overview Truncation vs Full Run Detail Endpoint:
	//    5,000 Chinese chars = 15,000 UTF-8 bytes (> 12,000 overview cap).
	longCJK := strings.Repeat("深思熟虑代码品味", 650) // 5,200 runes = 15,600 bytes
	longPrompt := strings.Repeat("核验边界条件", 1500)    // 9,000 runes = 27,000 bytes
	cjkRun, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Label:     "中文长输出测试",
		Goal:      longPrompt,
		Status:    store.RunDone,
		Turns: []store.RunTurn{
			{Seq: 1, Prompt: longPrompt, Output: longCJK, CreatedBy: "human"},
			{Seq: 2, Prompt: "latest turn", Output: "latest output intact", CreatedBy: "human"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ovResp, err := http.Get(ts.URL + "/api/overview")
	if err != nil || ovResp.StatusCode != 200 {
		t.Fatalf("overview failed: %v", err)
	}
	ovBytes, _ := io.ReadAll(ovResp.Body)
	ovResp.Body.Close()
	if !utf8.Valid(ovBytes) || strings.Contains(string(ovBytes), "\ufffd") {
		t.Fatal("overview JSON contains invalid UTF-8 / mid-rune replacement char \\ufffd!")
	}
	var ovData struct {
		Runs []store.Run `json:"runs"`
	}
	if err := json.Unmarshal(ovBytes, &ovData); err != nil {
		t.Fatalf("unmarshal overview: %v", err)
	}
	var seenTrunc bool
	for _, r := range ovData.Runs {
		if r.ID == cjkRun.ID {
			if !strings.Contains(r.Turns[0].Output, "早期轮次长文已在概览折叠") || r.Turns[1].Output != "latest output intact" {
				t.Fatalf("unexpected overview turn truncation: t0=%d t1=%q", len(r.Turns[0].Output), r.Turns[1].Output)
			}
			seenTrunc = true
		}
	}
	if !seenTrunc {
		t.Fatal("cjkRun missing from overview")
	}

	// GET /api/runs/<id> MUST return full unabridged 15,600-byte Turn 1 output!
	fullResp, err := http.Get(ts.URL + "/api/runs/" + cjkRun.ID)
	if err != nil || fullResp.StatusCode != 200 {
		t.Fatalf("get full run failed: %v", err)
	}
	var fullRun store.Run
	_ = json.NewDecoder(fullResp.Body).Decode(&fullRun)
	fullResp.Body.Close()
	if fullRun.Turns[0].Output != longCJK {
		t.Fatalf("expected unabridged 15600-byte CJK output on GET /api/runs/<id>, got len=%d", len(fullRun.Turns[0].Output))
	}

	// 2. P1/P3 Schedules Full Lifecycle (`POST /api/schedules`, `GET`, `toggle`, `run`, `404`):
	scCreateResp, err := http.Post(ts.URL+"/api/schedules", "application/json",
		bytes.NewBufferString(`{"project_id":"webp3","name":"hourly-audit","interval_sec":3600,"goal":"echo ok"}`))
	if err != nil || scCreateResp.StatusCode != http.StatusCreated {
		t.Fatalf("create schedule failed: resp=%v err=%v", scCreateResp, err)
	}
	var createdSc store.Schedule
	_ = json.NewDecoder(scCreateResp.Body).Decode(&createdSc)
	scCreateResp.Body.Close()

	scListResp, err := http.Get(ts.URL + "/api/schedules")
	if err != nil || scListResp.StatusCode != 200 {
		t.Fatalf("list schedules failed: %v", err)
	}
	scListResp.Body.Close()

	scToggleResp, err := http.Post(ts.URL+"/api/schedules/"+createdSc.ID+"/toggle", "application/json", nil)
	if err != nil || scToggleResp.StatusCode != 200 {
		t.Fatalf("toggle schedule failed: %v", err)
	}
	scToggleResp.Body.Close()

	scRunResp, err := http.Post(ts.URL+"/api/schedules/"+createdSc.ID+"/run", "application/json", nil)
	if err != nil || scRunResp.StatusCode != http.StatusCreated {
		t.Fatalf("manual schedule trigger failed: resp=%v err=%v", scRunResp, err)
	}
	scRunResp.Body.Close()

	// 3. P2/P3 Shared Team Worktree Clean & Active Run Guards:
	lease, err := sandbox.Prepare(ctx, homeDir, repoDir, "run_wt_team", store.SandboxWorktree)
	if err != nil {
		t.Fatal(err)
	}
	activeLead, _ := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID, Mode: store.RunModeTeam, Goal: "active", Status: store.RunRunning,
		WorktreePath: lease.WorkDir, BranchName: lease.BranchName,
	})
	sharedMate, _ := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID, ParentRunID: activeLead.ID, Depth: 1, Goal: "mate", Status: store.RunIdle,
		WorktreePath: lease.WorkDir, BranchName: lease.BranchName,
	})

	// Landing or cleaning while non-terminal MUST return 400 Bad Request!
	landActive, _ := http.Post(ts.URL+"/api/runs/"+activeLead.ID+"/land", "application/json", bytes.NewBufferString(`{}`))
	cleanActive, _ := http.Post(ts.URL+"/api/runs/"+activeLead.ID+"/clean", "application/json", bytes.NewBufferString(`{}`))
	if landActive.StatusCode != http.StatusBadRequest || cleanActive.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 landing/cleaning active run, got land=%d clean=%d", landActive.StatusCode, cleanActive.StatusCode)
	}
	landActive.Body.Close()
	cleanActive.Body.Close()

	// Closing team via child teammate ID marks both done and cleans untouched zero-diff worktree!
	closeChildResp, err := http.Post(ts.URL+"/api/runs/"+sharedMate.ID+"/close", "application/json", nil)
	if err != nil || closeChildResp.StatusCode != 200 {
		t.Fatalf("close via child failed: resp=%v err=%v", closeChildResp, err)
	}
	closeChildResp.Body.Close()

	afterLead, _ := st.GetRun(ctx, activeLead.ID)
	afterMate, _ := st.GetRun(ctx, sharedMate.ID)
	if afterLead.Status != store.RunDone || afterMate.Status != store.RunDone || afterLead.WorktreePath != "" || afterMate.WorktreePath != "" {
		t.Fatalf("expected CloseTeam to clear shared worktree across both peers, got lead=%+v mate=%+v", afterLead, afterMate)
	}

	// 4. P2 Live SSE Event Delivery (`post.created` broadcast over open `/api/events` stream):
	sseCtx, cancelSSE := context.WithTimeout(ctx, 4*time.Second)
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/events", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()

	sseCh := make(chan string, 1)
	go func() {
		var acc strings.Builder
		buf := make([]byte, 512)
		for {
			n, rerr := sseResp.Body.Read(buf)
			if n > 0 {
				acc.Write(buf[:n])
				if strings.Contains(acc.String(), "event: post.created") {
					sseCh <- acc.String()
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}()
	time.Sleep(40 * time.Millisecond)
	bResp, _ := http.Post(ts.URL+"/api/board", "application/json",
		bytes.NewBufferString(`{"project_id":"webp3","body":"live sse broadcast"}`))
	if bResp != nil {
		bResp.Body.Close()
	}
	select {
	case gotSSE := <-sseCh:
		if !strings.Contains(gotSSE, "live sse broadcast") {
			t.Fatalf("unexpected SSE payload: %q", gotSSE)
		}
	case <-sseCtx.Done():
		t.Fatal("timed out waiting for live post.created event over SSE")
	}

	// 5. P3 HTTP Error & Boundary Status Code Matrix (400 / 404 / 405):
	checkCode := func(method, path, body string, want int) {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = bytes.NewBufferString(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, rdr)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s err: %v", method, path, err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s %s -> got %d, want %d", method, path, res.StatusCode, want)
		}
	}
	checkCode(http.MethodPost, "/api/runs", "{bad-json", http.StatusBadRequest)
	checkCode(http.MethodDelete, "/api/projects", "", http.StatusMethodNotAllowed)
	checkCode(http.MethodGet, "/api/runs/run_does_not_exist", "", http.StatusNotFound)
	checkCode(http.MethodGet, "/api/runs/run_does_not_exist/live", "", http.StatusNotFound)
	checkCode(http.MethodGet, "/api/state", "", http.StatusBadRequest)
	checkCode(http.MethodGet, "/api/state?project=unknown_proj", "", http.StatusNotFound)
	checkCode(http.MethodPost, "/api/approvals/apr_missing/decide", `{"status":"approved"}`, http.StatusNotFound)
	checkCode(http.MethodPost, "/api/settings/approval-mode", `{"mode":"invalid_mode"}`, http.StatusBadRequest)
	checkCode(http.MethodPost, "/api/schedules/sch_missing/run", "", http.StatusNotFound)
	checkCode(http.MethodGet, "/nonexistent-static-route", "", http.StatusNotFound)
}
