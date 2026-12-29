package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
)

func TestWebSecurityMiddlewareHostOriginCSRFAndContentType(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := NewServer(st, nil)
	handler := srv.Handler()
	target := "http://127.0.0.1:7337/api/settings/approval-mode"

	do := func(method, body string, mutate func(*http.Request)) int {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Host = "127.0.0.1:7337"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Ensemble-CSRF", "1")
		if mutate != nil {
			mutate(req)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}
	body := `{"mode":"manual"}`

	if code := do(http.MethodGet, "", func(r *http.Request) { r.Host = "evil.example:7337" }); code != http.StatusForbidden {
		t.Fatalf("GET bad Host = %d, want 403", code)
	}
	if code := do(http.MethodPost, body, func(r *http.Request) { r.Host = "evil.example:7337" }); code != http.StatusForbidden {
		t.Fatalf("bad Host = %d, want 403", code)
	}
	if code := do(http.MethodPost, body, func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") }); code != http.StatusForbidden {
		t.Fatalf("bad Origin = %d, want 403", code)
	}
	if code := do(http.MethodPost, body, func(r *http.Request) { r.Header.Set("Origin", "null") }); code != http.StatusForbidden {
		t.Fatalf("null Origin = %d, want 403", code)
	}
	if code := do(http.MethodPost, body, func(r *http.Request) { r.Header.Del("X-Ensemble-CSRF") }); code != http.StatusForbidden {
		t.Fatalf("missing CSRF = %d, want 403", code)
	}
	if code := do(http.MethodPost, body, func(r *http.Request) {
		r.Header.Del("X-Ensemble-CSRF")
		r.Header.Set("X-Requested-With", "XMLHttpRequest")
		r.Header.Set("Origin", "http://localhost:7337")
	}); code != http.StatusOK {
		t.Fatalf("X-Requested-With + loopback Origin = %d, want 200", code)
	}
	if code := do(http.MethodPost, body, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }); code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain Content-Type = %d, want 415", code)
	}
	if code := do(http.MethodPost, body, func(r *http.Request) {
		r.Host = "[::1]:7337"
		r.Header.Set("Content-Type", "application/json; charset=utf-8")
	}); code != http.StatusOK {
		t.Fatalf("IPv6 loopback + json charset = %d, want 200", code)
	}
	if code := do(http.MethodPost, body, func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }); code != http.StatusUnsupportedMediaType {
		t.Fatalf("form Content-Type = %d, want 415", code)
	}
}

func TestWebAPIAttachmentXSSHeadersBitmapVsActiveContent(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := NewServer(st, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	upload := func(name string, raw []byte) attachmentMeta {
		t.Helper()
		payload := map[string]string{
			"name":        name,
			"data_base64": base64.StdEncoding.EncodeToString(raw),
		}
		b, _ := json.Marshal(payload)
		resp, err := postWithCSRF(ts.URL+"/api/attachments", "application/json", bytes.NewReader(b))
		if err != nil || resp.StatusCode != http.StatusCreated {
			t.Fatalf("upload %s failed: resp=%v err=%v", name, resp, err)
		}
		defer resp.Body.Close()
		var meta attachmentMeta
		if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
			t.Fatal(err)
		}
		return meta
	}
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`)
	html := []byte(`<html><script>alert(1)</script></html>`)

	pngMeta := upload("ok.png", png)
	svgMeta := upload("evil.svg", svg)
	htmlMeta := upload("evil.html", html)

	check := func(meta attachmentMeta, wantType, wantDisposition string) {
		t.Helper()
		resp, err := http.Get(ts.URL + meta.URL)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: resp=%v err=%v", meta.URL, resp, err)
		}
		defer resp.Body.Close()
		if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s nosniff = %q", meta.Name, got)
		}
		if got := resp.Header.Get("Content-Security-Policy"); got != attachmentCSP {
			t.Fatalf("%s CSP = %q, want %q", meta.Name, got, attachmentCSP)
		}
		if !strings.HasPrefix(resp.Header.Get("Content-Type"), wantType) {
			t.Fatalf("%s Content-Type = %q, want prefix %q", meta.Name, resp.Header.Get("Content-Type"), wantType)
		}
		disp := resp.Header.Get("Content-Disposition")
		if wantDisposition == "" && strings.HasPrefix(disp, "attachment") {
			t.Fatalf("%s bitmap must stay inline, got Content-Disposition %q", meta.Name, disp)
		}
		if wantDisposition != "" && !strings.HasPrefix(disp, wantDisposition) {
			t.Fatalf("%s Content-Disposition = %q, want prefix %q", meta.Name, disp, wantDisposition)
		}
	}
	check(pngMeta, "image/png", "")
	check(svgMeta, "image/svg+xml", "attachment")
	check(htmlMeta, "text/html", "attachment")
}

func TestWebAPIApprovalDecideCASReturns409AndExecutesOnce(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	workDir := t.TempDir()
	apr, err := st.CreateApproval(ctx, store.Approval{
		Category:    "external_write",
		Title:       "Run once",
		ExecCmd:     "printf x >> exec-count.txt",
		ExecDir:     workDir,
		Recommended: "A",
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(st, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		codes   []int
		payload = `{"status":"approved","decision":"A","note":"go"}`
	)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := postWithCSRF(ts.URL+"/api/approvals/"+apr.ID+"/decide", "application/json", strings.NewReader(payload))
			if err != nil {
				return
			}
			resp.Body.Close()
			mu.Lock()
			codes = append(codes, resp.StatusCode)
			mu.Unlock()
		}()
	}
	wg.Wait()
	sort.Ints(codes)
	if len(codes) != 2 || codes[0] != http.StatusOK || codes[1] != http.StatusConflict {
		t.Fatalf("concurrent decide statuses = %v, want [200 409]", codes)
	}
	raw, err := os.ReadFile(filepath.Join(workDir, "exec-count.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "x" {
		t.Fatalf("host exec ran %q times, want exactly once", string(raw))
	}
	again, err := postWithCSRF(ts.URL+"/api/approvals/"+apr.ID+"/decide", "application/json", strings.NewReader(`{"status":"rejected"}`))
	if err != nil {
		t.Fatal(err)
	}
	again.Body.Close()
	if again.StatusCode != http.StatusConflict {
		t.Fatalf("repeat decide = %d, want 409", again.StatusCode)
	}
	bad, err := postWithCSRF(ts.URL+"/api/approvals/"+apr.ID+"/decide", "application/json", strings.NewReader(`{"status":"pending"}`))
	if err != nil {
		t.Fatal(err)
	}
	bad.Body.Close()
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid status decide = %d, want 400", bad.StatusCode)
	}
	missing, err := postWithCSRF(ts.URL+"/api/approvals/apr_missing/decide", "application/json", strings.NewReader(`{"status":"approved"}`))
	if err != nil {
		t.Fatal(err)
	}
	missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("missing approval decide = %d, want 404", missing.StatusCode)
	}
}

func TestWebAPIRunFamilyDetailQuery(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "famweb", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeTeam, Goal: "root", Status: store.RunDone})
	child, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: store.RunModeSolo, Goal: "child", Status: store.RunDone})
	_, _ = st.CreateTeamTask(ctx, store.TeamTask{RootRunID: root.ID, ProjectID: proj.ID, Title: "task"})
	_, _ = st.PostMessage(ctx, store.Post{ProjectID: proj.ID, RootRunID: root.ID, Channel: "team:" + root.ID, FromRun: root.ID, Body: "post"})
	if _, err := st.ArchiveRunFamily(ctx, root.ID, true); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(st, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/runs/" + child.ID + "?family=1")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("family detail failed: resp=%v err=%v", resp, err)
	}
	var detail store.RunFamilyDetail
	if err := json.NewDecoder(resp.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if detail.Run.ID != child.ID || len(detail.FamilyRuns) != 2 || len(detail.Tasks) != 1 || len(detail.Posts) != 1 {
		t.Fatalf("unexpected family detail: run=%s family=%d tasks=%d posts=%d", detail.Run.ID, len(detail.FamilyRuns), len(detail.Tasks), len(detail.Posts))
	}

	plain, err := http.Get(ts.URL + "/api/runs/" + child.ID)
	if err != nil || plain.StatusCode != http.StatusOK {
		t.Fatalf("plain run GET failed: resp=%v err=%v", plain, err)
	}
	var plainObj map[string]any
	if err := json.NewDecoder(plain.Body).Decode(&plainObj); err != nil {
		t.Fatal(err)
	}
	plain.Body.Close()
	if plainObj["id"] != child.ID {
		t.Fatalf("plain GET should return Run directly, got %+v", plainObj)
	}
	if _, has := plainObj["family_runs"]; has {
		t.Fatal("plain GET must not wrap in family detail envelope")
	}
}

func TestWebSSELastEventIDReplayAndResync(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	for i := 0; i < 3; i++ {
		d.Broker().Publish(daemon.Event{Type: "run.updated", Message: "seed"})
	}
	readUntil := func(lastEventID, want string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", nil)
		if lastEventID != "" {
			req.Header.Set("Last-Event-ID", lastEventID)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("SSE request failed: %v", err)
		}
		defer resp.Body.Close()
		found := make(chan string, 1)
		go func() {
			var acc strings.Builder
			buf := make([]byte, 1024)
			for {
				n, rerr := resp.Body.Read(buf)
				if n > 0 {
					acc.Write(buf[:n])
					if strings.Contains(acc.String(), want) {
						found <- acc.String()
						return
					}
				}
				if rerr != nil {
					found <- acc.String()
					return
				}
			}
		}()
		select {
		case body := <-found:
			return body
		case <-ctx.Done():
			t.Fatalf("timed out waiting for SSE %q", want)
			return ""
		}
	}

	replayed := readUntil("1", "id: 3\nevent: run.updated")
	if !strings.Contains(replayed, "id: 2\nevent: run.updated") || strings.Contains(replayed, "id: 1\n") {
		t.Fatalf("unexpected replay payload: %q", replayed)
	}

	for i := 0; i < 600; i++ {
		d.Broker().Publish(daemon.Event{Type: "run.updated", Message: "gap"})
	}
	resyncBody := readUntil("1", "event: resync")
	if !strings.Contains(resyncBody, "event: resync") {
		t.Fatalf("expected resync event for out-of-ring cursor, got %q", resyncBody)
	}
}

func TestListenAndServeEnforcesSecurityMiddlewareOnRealListener(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := NewServer(st, nil)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe(ctx, addr) }()

	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, gerr := client.Get("http://" + addr + "/api/overview?slim=1")
		if gerr == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("ListenAndServe did not become ready on %s", addr)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 1. GET with spoofed Host must be blocked with 403 (DNS rebinding guard)
	badHostReq, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/api/overview", nil)
	badHostReq.Host = "evil.example.com"
	resp1, err := client.Do(badHostReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusForbidden {
		t.Fatalf("real ListenAndServe GET bad Host = %d, want 403", resp1.StatusCode)
	}

	// 2. POST without CSRF header must be blocked with 403
	noCSRFReq, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/api/settings/approval-mode", strings.NewReader(`{"mode":"manual"}`))
	noCSRFReq.Header.Set("Content-Type", "application/json")
	resp2, err := client.Do(noCSRFReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("real ListenAndServe POST without CSRF = %d, want 403", resp2.StatusCode)
	}

	// 3. Valid loopback POST with CSRF header succeeds
	okReq, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/api/settings/approval-mode", strings.NewReader(`{"mode":"manual"}`))
	okReq.Header.Set("Content-Type", "application/json")
	okReq.Header.Set("X-Ensemble-CSRF", "1")
	resp3, err := client.Do(okReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("real ListenAndServe POST with CSRF = %d, want 200", resp3.StatusCode)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("ListenAndServe shutdown error: %v", err)
	}
}

func TestWebAPIApprovalDecideWritesTeamBlackboardTraceAndTruncatesOutput(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "traceweb", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, err := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeTeam, Goal: "root"})
	if err != nil {
		t.Fatal(err)
	}
	worker, err := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: store.RunModeSolo, Goal: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	const execCmd = `head -c 2000 /dev/zero | tr '\0' 'Q'`
	apr, err := st.CreateApproval(ctx, store.Approval{
		ProjectID:   proj.ID,
		RunID:       worker.ID,
		Category:    "external_write",
		Title:       "Push release",
		Context:     "Lead reviewed prepared deploy script",
		ExecCmd:     execCmd,
		ExecDir:     workDir,
		Recommended: "A",
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(st, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := postWithCSRF(ts.URL+"/api/approvals/"+apr.ID+"/decide", "application/json", strings.NewReader(`{"status":"approved","decision":"A","note":"ship it"}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("decide approval failed: resp=%v err=%v", resp, err)
	}
	var decided store.Approval
	if err := json.NewDecoder(resp.Body).Decode(&decided); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if decided.Status != store.ApprovalApproved || len(decided.ExecOutput) != 2000 {
		t.Fatalf("expected 2000-char host exec output, got status=%s len=%d", decided.Status, len(decided.ExecOutput))
	}

	posts, err := st.ListTeamPosts(ctx, root.ID)
	if err != nil {
		t.Fatal(err)
	}
	var trace *store.Post
	for i := range posts {
		if posts[i].Ref == apr.ID && posts[i].Kind == "decision" {
			trace = &posts[i]
			break
		}
	}
	if trace == nil {
		t.Fatalf("expected approval decision trace on root team board %s, posts=%+v", root.ID, posts)
	}
	if trace.FromRun != "human" || trace.ToRun != "*" || trace.Tag != "approval" || !trace.NoWake || trace.RootRunID != root.ID || trace.Channel != "team:"+root.ID {
		t.Fatalf("unexpected approval trace metadata: %+v", trace)
	}
	for _, want := range []string{"Push release", "A", "ship it", execCmd} {
		if !strings.Contains(trace.Body, want) {
			t.Fatalf("approval trace body missing %q: %s", want, trace.Body)
		}
	}
	const outputPrefix = "\nOutput:\n"
	idx := strings.Index(trace.Body, outputPrefix)
	if idx < 0 {
		t.Fatalf("approval trace body missing exec output section: %s", trace.Body)
	}
	outPart := trace.Body[idx+len(outputPrefix):]
	if runes := []rune(outPart); len(runes) != 1600 || !strings.HasSuffix(outPart, "…") {
		t.Fatalf("expected exec output truncated to 1600 runes with ellipsis, got runes=%d tail=%q", len([]rune(outPart)), outPart[max(0, len(outPart)-10):])
	}
}
