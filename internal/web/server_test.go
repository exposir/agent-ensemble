package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"mime/multipart"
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
	resp2, err := postWithCSRF(ts.URL+"/api/projects", "application/json",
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
	putReq.Header.Set("X-Ensemble-CSRF", "1")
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
	steerResp, err := postWithCSRF(ts.URL+"/api/runs/"+run.ID+"/steer", "application/json",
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

	prioResp, err := postWithCSRF(ts.URL+"/api/runs/"+run.ID+"/priority", "application/json",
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
	resp3, err := postWithCSRF(ts.URL+"/api/approvals/"+apr.ID+"/decide", "application/json",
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

	cancelResp, err := postWithCSRF(ts.URL+"/api/runs/"+run.ID+"/cancel", "application/json", nil)
	if err != nil || cancelResp.StatusCode != http.StatusOK {
		t.Fatalf("cancel endpoint failed: resp=%v err=%v", cancelResp, err)
	}
	cancelResp.Body.Close()
	cancelled, _ := st.GetRun(context.Background(), run.ID)
	if cancelled.Status != store.RunCancelled {
		t.Fatalf("expected RunCancelled, got %s", cancelled.Status)
	}

	postResp, err := postWithCSRF(ts.URL+"/api/board", "application/json",
		bytes.NewBufferString(`{"project_id":"`+proj.ID+`","tag":"test","body":"board smoke"}`))
	if err != nil || postResp.StatusCode != http.StatusCreated {
		t.Fatalf("board post failed: resp=%v err=%v", postResp, err)
	}
	postResp.Body.Close()

	// 3b. Shared team task board API & team close API.
	taskResp, err := postWithCSRF(ts.URL+"/api/tasks", "application/json",
		bytes.NewBufferString(`{"root_run_id":"`+run.ID+`","title":"Investigate lock"}`))
	if err != nil || taskResp.StatusCode != http.StatusCreated {
		t.Fatalf("create task API failed: resp=%v err=%v", taskResp, err)
	}
	taskResp.Body.Close()

	closeResp, err := postWithCSRF(ts.URL+"/api/runs/"+run.ID+"/close", "application/json", nil)
	if err != nil || closeResp.StatusCode != http.StatusOK {
		t.Fatalf("close team API failed: resp=%v err=%v", closeResp, err)
	}
	closeResp.Body.Close()

	// 3c. Default approval_mode is "auto" and can be toggled via API.
	if parsed["approval_mode"] != "auto" {
		t.Fatalf("expected default approval_mode=auto in overview, got %v", parsed["approval_mode"])
	}
	modeResp, err := postWithCSRF(ts.URL+"/api/settings/approval-mode", "application/json",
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
	longCJK := strings.Repeat("深思熟虑代码品味", 650)   // 5,200 runes = 15,600 bytes
	longPrompt := strings.Repeat("核验边界条件", 1500) // 9,000 runes = 27,000 bytes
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
	scCreateResp, err := postWithCSRF(ts.URL+"/api/schedules", "application/json",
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

	scToggleResp, err := postWithCSRF(ts.URL+"/api/schedules/"+createdSc.ID+"/toggle", "application/json", nil)
	if err != nil || scToggleResp.StatusCode != 200 {
		t.Fatalf("toggle schedule failed: %v", err)
	}
	scToggleResp.Body.Close()

	scRunResp, err := postWithCSRF(ts.URL+"/api/schedules/"+createdSc.ID+"/run", "application/json", nil)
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
	landActive, _ := postWithCSRF(ts.URL+"/api/runs/"+activeLead.ID+"/land", "application/json", bytes.NewBufferString(`{}`))
	cleanActive, _ := postWithCSRF(ts.URL+"/api/runs/"+activeLead.ID+"/clean", "application/json", bytes.NewBufferString(`{}`))
	if landActive.StatusCode != http.StatusBadRequest || cleanActive.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 landing/cleaning active run, got land=%d clean=%d", landActive.StatusCode, cleanActive.StatusCode)
	}
	landActive.Body.Close()
	cleanActive.Body.Close()

	// Closing team via child teammate ID marks both done and cleans untouched zero-diff worktree!
	closeChildResp, err := postWithCSRF(ts.URL+"/api/runs/"+sharedMate.ID+"/close", "application/json", nil)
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
	bResp, _ := postWithCSRF(ts.URL+"/api/board", "application/json",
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
		req.Header.Set("X-Ensemble-CSRF", "1")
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

func TestWebAPIRetryFailedSSEDeltaEmptyBodyAndErrorMatrix(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "webretry",
		Path:        t.TempDir(),
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}

	root, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeTeam, Label: "lead", Goal: "team", Status: store.RunDone})
	donePeer, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Label: "ok", Goal: "ok", Status: store.RunDone})
	cancPeer, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Label: "canc", Goal: "canc", Status: store.RunCancelled})
	failPeer, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Label: "fail", Goal: "fail", Status: store.RunFailed, LastError: "crash"})

	// Subscribe to live /api/events SSE stream before calling POST /api/runs/<child_id>/retry-failed with empty body.
	sseCtx, cancelSSE := context.WithTimeout(ctx, 4*time.Second)
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/events", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()

	sseDone := make(chan string, 1)
	go func() {
		var acc strings.Builder
		buf := make([]byte, 1024)
		for {
			n, rerr := sseResp.Body.Read(buf)
			if n > 0 {
				acc.Write(buf[:n])
				s := acc.String()
				if strings.Contains(s, "Retried failed shard "+failPeer.ID) {
					sseDone <- s
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}()
	time.Sleep(35 * time.Millisecond)

	// Empty-body POST on child ID must succeed (ContentLength == 0 -> uses DefaultRetryFailedPrompt).
	res, err := postWithCSRF(ts.URL+"/api/runs/"+failPeer.ID+"/retry-failed", "application/json", nil)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("empty-body POST /retry-failed failed: resp=%v err=%v", res, err)
	}
	var out struct {
		Retried int         `json:"retried"`
		Runs    []store.Run `json:"runs"`
	}
	_ = json.NewDecoder(res.Body).Decode(&out)
	res.Body.Close()
	if out.Retried != 1 || len(out.Runs) != 1 || out.Runs[0].ID != failPeer.ID {
		t.Fatalf("expected 1 retried shard (%s), got %+v", failPeer.ID, out)
	}

	select {
	case ssePayload := <-sseDone:
		if !strings.Contains(ssePayload, "event: run.updated") {
			t.Fatalf("expected run.updated SSE delta frame, got %q", ssePayload)
		}
	case <-sseCtx.Done():
		t.Fatal("timed out waiting for retry-failed SSE run.updated event")
	}

	// Verify DB invariants: root -> idle, donePeer -> done, cancPeer -> cancelled, failPeer -> pending Turn #2.
	rRoot, _ := st.GetRun(ctx, root.ID)
	rDone, _ := st.GetRun(ctx, donePeer.ID)
	rCanc, _ := st.GetRun(ctx, cancPeer.ID)
	rFail, _ := st.GetRun(ctx, failPeer.ID)
	if rRoot.Status != store.RunIdle || rDone.Status != store.RunDone || rCanc.Status != store.RunCancelled || rFail.Status != store.RunPending || len(rFail.Turns) != 2 {
		t.Fatalf("unexpected statuses after HTTP retry-failed: root=%s done=%s canc=%s fail=%s(%d)",
			rRoot.Status, rDone.Status, rCanc.Status, rFail.Status, len(rFail.Turns))
	}

	// Calling retry-failed again when zero failed runs remain MUST return 400 Bad Request (and keep cancPeer cancelled).
	dupRes, err := postWithCSRF(ts.URL+"/api/runs/"+root.ID+"/retry-failed", "application/json", bytes.NewBufferString(`{}`))
	if err != nil || dupRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when no failed shards remain, got resp=%v err=%v", dupRes, err)
	}
	dupRes.Body.Close()

	// Calling retry-failed on nonexistent run ID MUST return 400 Bad Request.
	missingRes, err := postWithCSRF(ts.URL+"/api/runs/run_missing_404/retry-failed", "application/json", nil)
	if err != nil || missingRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on nonexistent run ID, got resp=%v err=%v", missingRes, err)
	}
	missingRes.Body.Close()

	// POST /api/projects/{id}/chief: 201 Created -> 200 queued_to_mailbox while active -> 404 on unknown project.
	c1Res, err := postWithCSRF(ts.URL+"/api/projects/"+proj.ID+"/chief", "application/json",
		bytes.NewBufferString(`{"message":"Chief first mission"}`))
	if err != nil || c1Res.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/projects/{id}/chief create failed: resp=%v err=%v", c1Res, err)
	}
	var c1Body struct {
		Run             store.Run `json:"run"`
		Created         bool      `json:"created"`
		QueuedToMailbox bool      `json:"queued_to_mailbox"`
	}
	_ = json.NewDecoder(c1Res.Body).Decode(&c1Body)
	c1Res.Body.Close()
	if !c1Body.Created || c1Body.QueuedToMailbox || c1Body.Run.Mode != store.RunModeChief {
		t.Fatalf("unexpected chief create response: %+v", c1Body)
	}

	c2Res, err := postWithCSRF(ts.URL+"/api/projects/"+proj.ID+"/chief", "application/json",
		bytes.NewBufferString(`{"message":"Follow-up while chief pending"}`))
	if err != nil || c2Res.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/projects/{id}/chief busy queue failed: resp=%v err=%v", c2Res, err)
	}
	var c2Body struct {
		Created         bool `json:"created"`
		QueuedToMailbox bool `json:"queued_to_mailbox"`
	}
	_ = json.NewDecoder(c2Res.Body).Decode(&c2Body)
	c2Res.Body.Close()
	if c2Body.Created || !c2Body.QueuedToMailbox {
		t.Fatalf("expected queued_to_mailbox=true while chief is active, got %+v", c2Body)
	}

	missingProjRes, _ := postWithCSRF(ts.URL+"/api/projects/proj_missing_404/chief", "application/json",
		bytes.NewBufferString(`{"message":"hello"}`))
	if missingProjRes.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown project chief dispatch, got %d", missingProjRes.StatusCode)
	}
	missingProjRes.Body.Close()
}

func TestWebAPIAutopilotScheduleGitChangeChiefAndDelete(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	repoDir := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		out, gerr := cmd.CombinedOutput()
		if gerr != nil {
			t.Fatalf("git %v failed: %v\n%s", args, gerr, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("config", "user.email", "web@local")
	git("config", "user.name", "WebTest")
	_ = os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# demo\n"), 0o644)
	git("add", ".")
	git("commit", "-m", "init")
	headSHA := git("rev-parse", "HEAD")

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "web-autopilot",
		Path:        repoDir,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}

	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. POST /api/schedules with trigger_mode=git_change auto-seeds LastSeenSHA = HEAD!
	createBody := `{"project_id":"` + proj.ID + `","name":"git-audit","interval_sec":900,"trigger_mode":"git_change","target_mode":"chief","daily_budget_usd":15,"sandbox_mode":"readonly","goal":"Audit commits"}`
	res, err := postWithCSRF(ts.URL+"/api/schedules", "application/json", bytes.NewBufferString(createBody))
	if err != nil || res.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/schedules failed: resp=%v err=%v", res, err)
	}
	var sc store.Schedule
	_ = json.NewDecoder(res.Body).Decode(&sc)
	res.Body.Close()
	if sc.TriggerMode != store.TriggerGitChange || sc.TargetMode != store.RunModeChief || sc.DailyBudgetUSD != 15 || sc.LastSeenSHA != headSHA {
		t.Fatalf("unexpected created autopilot schedule: %+v (want LastSeenSHA=%s)", sc, headSHA)
	}

	// 2. POST /api/schedules/{id}/run dispatches to workspace Standing Chief!
	runRes, err := postWithCSRF(ts.URL+"/api/schedules/"+sc.ID+"/run", "application/json", nil)
	if err != nil || runRes.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/schedules/{id}/run failed: resp=%v err=%v", runRes, err)
	}
	runRes.Body.Close()
	chief, err := st.GetProjectChief(ctx, proj.ID)
	if err != nil || chief.Mode != store.RunModeChief {
		t.Fatalf("expected schedule run-now to dispatch to standing Chief, got chief=%+v err=%v", chief, err)
	}

	// 3. DELETE /api/schedules/{id} removes rule cleanly; repeat delete returns 404!
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/schedules/"+sc.ID, nil)
	delReq.Header.Set("X-Ensemble-CSRF", "1")
	delRes, err := http.DefaultClient.Do(delReq)
	if err != nil || delRes.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/schedules/{id} failed: resp=%v err=%v", delRes, err)
	}
	delRes.Body.Close()

	delReq2, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/schedules/"+sc.ID, nil)
	delReq2.Header.Set("X-Ensemble-CSRF", "1")
	delRes2, err := http.DefaultClient.Do(delReq2)
	if err != nil || delRes2.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on repeat DELETE schedule, got resp=%v err=%v", delRes2, err)
	}
	delRes2.Body.Close()

	// 4. Per-schedule dedicated Session Lead (target_mode=team) + active Lead busy-steer mailbox queuing!
	teamSchedRes, err := postWithCSRF(ts.URL+"/api/schedules", "application/json",
		bytes.NewBufferString(`{"project_id":"`+proj.ID+`","name":"per-rule-audit","interval_sec":900,"trigger_mode":"git_change","target_mode":"team","daily_budget_usd":15,"sandbox_mode":"readonly","goal":"Audit per rule"}`))
	if err != nil || teamSchedRes.StatusCode != http.StatusCreated {
		t.Fatalf("POST team schedule failed: resp=%v err=%v", teamSchedRes, err)
	}
	var scTeam store.Schedule
	_ = json.NewDecoder(teamSchedRes.Body).Decode(&scTeam)
	teamSchedRes.Body.Close()

	tr1, err := postWithCSRF(ts.URL+"/api/schedules/"+scTeam.ID+"/run", "application/json", nil)
	if err != nil || tr1.StatusCode != http.StatusCreated {
		t.Fatalf("trigger team schedule failed: resp=%v err=%v", tr1, err)
	}
	var schedRun store.Run
	_ = json.NewDecoder(tr1.Body).Decode(&schedRun)
	tr1.Body.Close()
	if schedRun.Mode != store.RunModeTeam || !strings.Contains(schedRun.Label, "巡航 · per-rule-audit") {
		t.Fatalf("expected dedicated per-rule team Lead, got %+v", schedRun)
	}

	// Steering the currently pending Session Lead queues directly into its human mailbox with X-Ensemble-Queued=1!
	qRes, err := postWithCSRF(ts.URL+"/api/runs/"+schedRun.ID+"/steer", "application/json",
		bytes.NewBufferString(`{"message":"Follow-up while active"}`))
	if err != nil || qRes.StatusCode != http.StatusOK || qRes.Header.Get("X-Ensemble-Queued") != "1" {
		t.Fatalf("expected busy Session Lead steer queued to mailbox, got resp=%v err=%v", qRes, err)
	}
	qRes.Body.Close()
	posts, _ := st.ListTeamPosts(ctx, schedRun.ID)
	if len(posts) != 1 || posts[0].FromRun != "human" || posts[0].ToRun != schedRun.ID {
		t.Fatalf("expected 1 queued human mailbox post on %s, got %+v", schedRun.ID, posts)
	}

	// 5. POST /api/runs with mode=swarm creates 0-Lead anchor + N equal peer workers + seeded tasks!
	swRes, err := postWithCSRF(ts.URL+"/api/runs", "application/json",
		bytes.NewBufferString(`{"project_id":"`+proj.ID+`","mode":"swarm","workers":3,"sandbox_mode":"readonly","goal":"- Audit store\n- Audit daemon"}`))
	if err != nil || swRes.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/runs swarm failed: resp=%v err=%v", swRes, err)
	}
	var swRoot store.Run
	_ = json.NewDecoder(swRes.Body).Decode(&swRoot)
	swRes.Body.Close()
	if swRoot.Mode != store.RunModeSwarm || swRoot.Status != store.RunIdle {
		t.Fatalf("expected swarm virtual root idle, got %+v", swRoot)
	}
	swPeers, _ := st.ListTeamPeers(ctx, swRoot.ID)
	swTasks, _ := st.ListTeamTasks(ctx, swRoot.ID)
	if len(swPeers) != 4 || len(swTasks) != 2 {
		t.Fatalf("expected 1 anchor + 3 equal workers (4 peers) and 2 seeded tasks, got peers=%d tasks=%d", len(swPeers), len(swTasks))
	}
}

func TestWebAPIAttachmentsUploadFetchAndTraversalBlock(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	srv := NewServer(st, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Multipart image upload (1x1 valid PNG bytes)
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89,
	}
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, err := mw.CreateFormFile("file", "UI 截图.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(pngBytes)
	_ = mw.Close()

	res, err := postWithCSRF(ts.URL+"/api/attachments", mw.FormDataContentType(), &mpBuf)
	if err != nil || res.StatusCode != http.StatusCreated {
		t.Fatalf("multipart POST /api/attachments failed: resp=%v err=%v", res, err)
	}
	var meta1 attachmentMeta
	_ = json.NewDecoder(res.Body).Decode(&meta1)
	res.Body.Close()
	if !meta1.IsImage || meta1.MimeType != "image/png" || meta1.Size != int64(len(pngBytes)) || !strings.HasPrefix(meta1.URL, "/api/attachments/att_") {
		t.Fatalf("unexpected multipart attachment metadata: %+v", meta1)
	}
	if _, err := os.Stat(meta1.Path); err != nil {
		t.Fatalf("expected attachment persisted on disk at %s: %v", meta1.Path, err)
	}

	// 2. GET /api/attachments/<stored_name> returns exact bytes + image/png + nosniff
	getRes, err := http.Get(ts.URL + meta1.URL)
	if err != nil || getRes.StatusCode != http.StatusOK {
		t.Fatalf("GET %s failed: resp=%v err=%v", meta1.URL, getRes, err)
	}
	gotBytes, _ := io.ReadAll(getRes.Body)
	getRes.Body.Close()
	if !bytes.Equal(gotBytes, pngBytes) || !strings.HasPrefix(getRes.Header.Get("Content-Type"), "image/png") || getRes.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected attachment GET response: len=%d ct=%q nosniff=%q", len(gotBytes), getRes.Header.Get("Content-Type"), getRes.Header.Get("X-Content-Type-Options"))
	}

	// 3. JSON data-URL base64 upload (non-image markdown doc)
	docContent := "# Architecture Spec\nMultimodal test"
	b64 := "data:text/markdown;base64," + base64.StdEncoding.EncodeToString([]byte(docContent))
	res2, err := postWithCSRF(ts.URL+"/api/attachments", "application/json",
		bytes.NewBufferString(`{"name":"spec.md","data_base64":"`+b64+`"}`))
	if err != nil || res2.StatusCode != http.StatusCreated {
		t.Fatalf("JSON base64 POST /api/attachments failed: resp=%v err=%v", res2, err)
	}
	var meta2 attachmentMeta
	_ = json.NewDecoder(res2.Body).Decode(&meta2)
	res2.Body.Close()
	if meta2.IsImage || !strings.HasSuffix(meta2.StoredName, ".md") {
		t.Fatalf("unexpected JSON doc attachment metadata: %+v", meta2)
	}

	// 4. Path traversal attempts MUST be blocked with 404!
	for _, bad := range []string{"/api/attachments/..%2Fensemble.db", "/api/attachments/sub/file.png", "/api/attachments/.."} {
		badRes, err := http.Get(ts.URL + bad)
		if err != nil {
			t.Fatal(err)
		}
		badRes.Body.Close()
		if badRes.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404 for traversal path %q, got %d", bad, badRes.StatusCode)
		}
	}

	// 5. Method guards, empty/bad payloads, extensionless PNG magic sniff, long CJK filename sanitization, and HEAD!
	if gRes, err := http.Get(ts.URL + "/api/attachments"); err != nil || gRes.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET /api/attachments, got resp=%v err=%v", gRes, err)
	}
	if pRes, err := postWithCSRF(ts.URL+meta1.URL, "application/json", nil); err != nil || pRes.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST /api/attachments/<file>, got resp=%v err=%v", pRes, err)
	}
	if hRes, err := http.Head(ts.URL + meta1.URL); err != nil || hRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on HEAD %s, got resp=%v err=%v", meta1.URL, hRes, err)
	}
	if emptyRes, err := postWithCSRF(ts.URL+"/api/attachments", "application/json", bytes.NewBufferString(`{"name":"empty.txt","data_base64":""}`)); err != nil || emptyRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty attachment, got resp=%v err=%v", emptyRes, err)
	}
	if badB64Res, err := postWithCSRF(ts.URL+"/api/attachments", "application/json", bytes.NewBufferString(`{"name":"bad.png","data_base64":"!!!not-base64!!!"}`)); err != nil || badB64Res.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid base64, got resp=%v err=%v", badB64Res, err)
	}
	// Extensionless PNG bytes with hostile path & >90-rune name -> sanitized & auto-suffixed .png
	longHostile := "../../" + strings.Repeat("截图测试", 25) + " ?*<>|"
	var mpLong bytes.Buffer
	mwLong := multipart.NewWriter(&mpLong)
	fwLong, _ := mwLong.CreateFormFile("file", longHostile)
	_, _ = fwLong.Write(pngBytes)
	_ = mwLong.Close()
	longRes, err := postWithCSRF(ts.URL+"/api/attachments", mwLong.FormDataContentType(), &mpLong)
	if err != nil || longRes.StatusCode != http.StatusCreated {
		t.Fatalf("long hostile filename upload failed: resp=%v err=%v", longRes, err)
	}
	var longMeta attachmentMeta
	_ = json.NewDecoder(longRes.Body).Decode(&longMeta)
	longRes.Body.Close()
	if !longMeta.IsImage || !strings.HasSuffix(longMeta.StoredName, ".png") || strings.Contains(longMeta.StoredName, "..") || strings.Contains(longMeta.StoredName, "/") {
		t.Fatalf("expected sanitized .png stored name, got %+v", longMeta)
	}

	// 6. Oversize (>25MB) payload rejected with 413 Request Entity Too Large
	tooBig := bytes.Repeat([]byte("A"), (25<<20)+64)
	var mpBig bytes.Buffer
	mwBig := multipart.NewWriter(&mpBig)
	fwBig, _ := mwBig.CreateFormFile("file", "huge.bin")
	_, _ = fwBig.Write(tooBig)
	_ = mwBig.Close()
	bigRes, err := postWithCSRF(ts.URL+"/api/attachments", mwBig.FormDataContentType(), &mpBig)
	if err != nil || bigRes.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on >25MB upload, got resp=%v err=%v", bigRes, err)
	}
	bigRes.Body.Close()

	// 7. Autopilot schedule with target_mode=swarm triggers an auto Swarm Gateway root via POST /api/schedules/{id}/run!
	proj, _ := st.UpsertProject(context.Background(), store.Project{Name: "sw-sched", Path: t.TempDir(), SandboxMode: store.SandboxNone})
	scRes, err := postWithCSRF(ts.URL+"/api/schedules", "application/json",
		bytes.NewBufferString(`{"project_id":"`+proj.ID+`","name":"nightly-swarm","interval_sec":3600,"trigger_mode":"timer","target_mode":"swarm","sandbox_mode":"readonly","goal":"- Sweep A\n- Sweep B"}`))
	if err != nil || scRes.StatusCode != http.StatusCreated {
		t.Fatalf("POST swarm schedule failed: resp=%v err=%v", scRes, err)
	}
	var scSwarm store.Schedule
	_ = json.NewDecoder(scRes.Body).Decode(&scSwarm)
	scRes.Body.Close()
	trigRes, err := postWithCSRF(ts.URL+"/api/schedules/"+scSwarm.ID+"/run", "application/json", nil)
	if err != nil || trigRes.StatusCode != http.StatusCreated {
		t.Fatalf("trigger swarm schedule failed: resp=%v err=%v", trigRes, err)
	}
	var trigRoot store.Run
	_ = json.NewDecoder(trigRes.Body).Decode(&trigRoot)
	trigRes.Body.Close()
	swPeers, _ := st.ListTeamPeers(context.Background(), trigRoot.ID)
	if trigRoot.Mode != store.RunModeSwarm || trigRoot.Status != store.RunPending || len(swPeers) != 1 {
		t.Fatalf("expected auto Swarm Gateway root (pending) from schedule trigger, got root=%s(%s) peers=%d", trigRoot.Mode, trigRoot.Status, len(swPeers))
	}
}

func TestEmptyCollectionEndpointsReturnJSONArray(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{MaxGlobal: 2}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	for _, ep := range []string{
		"/api/schedules",
		"/api/projects",
		"/api/runs",
		"/api/approvals",
		"/api/board",
		"/api/tasks",
	} {
		resp, err := http.Get(ts.URL + ep)
		if err != nil {
			t.Fatalf("GET %s failed: %v", ep, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		body := strings.TrimSpace(string(raw))
		if resp.StatusCode != http.StatusOK || body != "[]" {
			t.Fatalf("GET %s = (%d, %q), want (200, \"[]\")", ep, resp.StatusCode, body)
		}
	}
}

func TestWebAPIUnifiedAgyNeonHighDefaults(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{MaxGlobal: 2}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. POST /api/projects without agent/model defaults to agy + gemini-4-neon-high.
	projRes, err := postWithCSRF(ts.URL+"/api/projects", "application/json",
		bytes.NewBufferString(`{"name":"agy-all","path":"`+t.TempDir()+`","sandbox_mode":"readonly"}`))
	if err != nil || projRes.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/projects failed: resp=%v err=%v", projRes, err)
	}
	var proj store.Project
	if err := json.NewDecoder(projRes.Body).Decode(&proj); err != nil {
		t.Fatal(err)
	}
	projRes.Body.Close()
	if proj.DefaultAgent != store.DefaultAgent || proj.DefaultModel != store.DefaultModel {
		t.Fatalf("project defaults = (%q, %q), want (agy, gemini-4-neon-high)", proj.DefaultAgent, proj.DefaultModel)
	}

	// 2. POST /api/runs (swarm with 2 workers, omitted agent/model) persists agy + gemini-4-neon-high on root and all workers.
	swarmRes, err := postWithCSRF(ts.URL+"/api/runs", "application/json",
		bytes.NewBufferString(`{"project_id":"`+proj.ID+`","mode":"swarm","workers":2,"goal":"Audit A and B"}`))
	if err != nil || swarmRes.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/runs swarm failed: resp=%v err=%v", swarmRes, err)
	}
	var swarmRoot store.Run
	if err := json.NewDecoder(swarmRes.Body).Decode(&swarmRoot); err != nil {
		t.Fatal(err)
	}
	swarmRes.Body.Close()
	if swarmRoot.AgentCLI != "agy" || swarmRoot.Model != "gemini-4-neon-high" {
		t.Fatalf("swarm root = (%q, %q), want (agy, gemini-4-neon-high)", swarmRoot.AgentCLI, swarmRoot.Model)
	}
	peers, err := st.ListTeamPeers(context.Background(), swarmRoot.ID)
	if err != nil || len(peers) != 3 {
		t.Fatalf("expected root + 2 workers, got %d err=%v", len(peers), err)
	}
	for _, p := range peers {
		if p.AgentCLI != "agy" || p.Model != "gemini-4-neon-high" {
			t.Fatalf("swarm member %s (depth=%d) = (%q, %q), want (agy, gemini-4-neon-high)", p.Label, p.Depth, p.AgentCLI, p.Model)
		}
	}

	// 3. POST /api/runs (team, omitted agent/model) persists agy + gemini-4-neon-high on root.
	teamRes, err := postWithCSRF(ts.URL+"/api/runs", "application/json",
		bytes.NewBufferString(`{"project_id":"`+proj.ID+`","mode":"team","goal":"Lead team check"}`))
	if err != nil || teamRes.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/runs team failed: resp=%v err=%v", teamRes, err)
	}
	var teamRoot store.Run
	if err := json.NewDecoder(teamRes.Body).Decode(&teamRoot); err != nil {
		t.Fatal(err)
	}
	teamRes.Body.Close()
	if teamRoot.AgentCLI != "agy" || teamRoot.Model != "gemini-4-neon-high" {
		t.Fatalf("team root = (%q, %q), want (agy, gemini-4-neon-high)", teamRoot.AgentCLI, teamRoot.Model)
	}
}

func TestWebAPIOverviewBootIDHeader(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{}, log.New(io.Discard, "", 0))
	srv1 := NewServer(st, d)
	ts1 := httptest.NewServer(srv1.Handler())
	defer ts1.Close()

	getBootID := func(url string) string {
		t.Helper()
		resp, err := http.Get(url)
		if err != nil {
			t.Fatalf("GET %s failed: %v", url, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d, want 200", url, resp.StatusCode)
		}
		return strings.TrimSpace(resp.Header.Get("X-Ensemble-Boot-ID"))
	}

	id1a := getBootID(ts1.URL + "/api/overview")
	id1b := getBootID(ts1.URL + "/api/overview?slim=1")
	if id1a == "" || id1a != id1b {
		t.Fatalf("expected stable non-empty X-Ensemble-Boot-ID on same Server, got %q and %q", id1a, id1b)
	}

	srv2 := NewServer(st, d)
	ts2 := httptest.NewServer(srv2.Handler())
	defer ts2.Close()

	id2 := getBootID(ts2.URL + "/api/overview?slim=1")
	if id2 == "" || id2 == id1a {
		t.Fatalf("expected distinct non-empty X-Ensemble-Boot-ID across Server instances, got srv1=%q srv2=%q", id1a, id2)
	}
}

func TestWebAPIRenameRunPreservesUpdatedAtAndBroadcastsSSE(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	proj, err := st.UpsertProject(ctx, store.Project{Name: "webrename", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeSwarm,
		Label:     "无组长蜂群（网关自动编队）",
		Goal:      "original mission",
		Status:    store.RunDone,
	})
	if err != nil {
		t.Fatal(err)
	}
	origUpdatedAt := run.UpdatedAt
	time.Sleep(15 * time.Millisecond)

	// Subscribe to SSE before renaming so we observe the incremental run.updated frame.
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
		buf := make([]byte, 1024)
		for {
			n, rerr := sseResp.Body.Read(buf)
			if n > 0 {
				acc.Write(buf[:n])
				s := acc.String()
				if strings.Contains(s, "Renamed "+run.ID) {
					sseCh <- s
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}()
	time.Sleep(40 * time.Millisecond)

	// 1. Valid rename collapses newlines, trims whitespace, returns 200, keeps updated_at untouched, and broadcasts SSE.
	resp, err := postWithCSRF(ts.URL+"/api/runs/"+run.ID+"/rename", "application/json",
		bytes.NewBufferString(`{"label":"  杭州出生率\n系统性分析  "}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename status=%d, want 200", resp.StatusCode)
	}
	var renamed store.Run
	if err := json.NewDecoder(resp.Body).Decode(&renamed); err != nil {
		t.Fatal(err)
	}
	if renamed.Label != "杭州出生率 系统性分析" {
		t.Fatalf("renamed label = %q, want %q", renamed.Label, "杭州出生率 系统性分析")
	}
	if !renamed.UpdatedAt.Equal(origUpdatedAt) {
		t.Fatalf("rename must not modify updated_at: got %v, want %v", renamed.UpdatedAt, origUpdatedAt)
	}
	select {
	case gotSSE := <-sseCh:
		if !strings.Contains(gotSSE, "event: run.updated") || !strings.Contains(gotSSE, "杭州出生率 系统性分析") {
			t.Fatalf("unexpected rename SSE frame: %q", gotSSE)
		}
	case <-sseCtx.Done():
		t.Fatal("timed out waiting for rename run.updated SSE event")
	}

	// 2. Truncates overlong labels to 160 runes.
	longLabel := strings.Repeat("测", 180)
	longResp, err := postWithCSRF(ts.URL+"/api/runs/"+run.ID+"/rename", "application/json",
		bytes.NewBufferString(`{"label":"`+longLabel+`"}`))
	if err != nil || longResp.StatusCode != http.StatusOK {
		t.Fatalf("long rename failed: resp=%v err=%v", longResp, err)
	}
	var longRenamed store.Run
	if err := json.NewDecoder(longResp.Body).Decode(&longRenamed); err != nil {
		t.Fatal(err)
	}
	longResp.Body.Close()
	if got := len([]rune(longRenamed.Label)); got != 160 {
		t.Fatalf("expected truncated length 160 runes, got %d", got)
	}

	// 3. Blank label returns 400; missing run returns 404.
	blankResp, err := postWithCSRF(ts.URL+"/api/runs/"+run.ID+"/rename", "application/json",
		bytes.NewBufferString(`{"label":"   \n  "}`))
	if err != nil {
		t.Fatal(err)
	}
	blankResp.Body.Close()
	if blankResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("blank rename status=%d, want 400", blankResp.StatusCode)
	}

	missingResp, err := postWithCSRF(ts.URL+"/api/runs/run_missing/rename", "application/json",
		bytes.NewBufferString(`{"label":"valid"}`))
	if err != nil {
		t.Fatal(err)
	}
	missingResp.Body.Close()
	if missingResp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing run rename status=%d, want 404", missingResp.StatusCode)
	}
}
