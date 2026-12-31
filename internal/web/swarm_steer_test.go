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
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
)

func TestSwarmSteerGatewayDefaultVsBlackboardDeliver(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "web-swarm", Path: t.TempDir(), SandboxMode: store.SandboxNone})
	if err != nil {
		t.Fatal(err)
	}
	d := daemon.New(st, runner.NewShellRunner(), daemon.Config{MaxGlobal: 2}, log.New(io.Discard, "", 0))
	srv := NewServer(st, d)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	root, workers, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Workers:     2,
		Tasks:       []string{"Initial task"},
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	events := d.Broker().Subscribe()
	defer d.Broker().Unsubscribe(events)

	waitEvent := func(t *testing.T, wantType, wantRef, wantSubstr string) daemon.Event {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case ev := <-events:
				if ev.Type == wantType && ev.RefID == wantRef && strings.Contains(ev.Message, wantSubstr) {
					return ev
				}
			case <-deadline:
				t.Fatalf("timed out waiting for SSE %s %s %q", wantType, wantRef, wantSubstr)
			}
		}
	}

	// 1. Default steer (deliver omitted or "gateway") wakes ONLY the Gateway.
	for _, body := range []string{
		`{"message":"progress?"}`,
		`{"message":"progress again?","deliver":"gateway"}`,
	} {
		res, err := postWithCSRF(ts.URL+"/api/runs/"+root.ID+"/steer", "application/json", bytes.NewBufferString(body))
		if err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("gateway steer failed: resp=%v err=%v", res, err)
		}
		var out store.Run
		_ = json.NewDecoder(res.Body).Decode(&out)
		res.Body.Close()
		if out.Status != store.RunPending || out.Priority != 95 || res.Header.Get("X-Ensemble-Queued") == "1" {
			t.Fatalf("unexpected gateway steer response: status=%s prio=%d", out.Status, out.Priority)
		}
		waitEvent(t, "run.created", root.ID, "Steered "+root.ID)
		tasks, _ := st.ListTeamTasks(ctx, root.ID)
		if len(tasks) != 1 {
			t.Fatalf("default steer must not write tasks, got %d", len(tasks))
		}
		if posts, _ := st.ListTeamPosts(ctx, root.ID); len(posts) != 0 {
			t.Fatalf("default steer must not post broadcast, got %+v", posts)
		}
		for _, w := range workers {
			got, _ := st.GetRun(ctx, w.ID)
			if got.Status != store.RunPending {
				t.Fatalf("default steer disturbed worker %s: %s", w.Label, got.Status)
			}
		}
		// Reset root idle for the next request.
		_ = st.UpdateRunStatus(ctx, root.ID, store.RunIdle, "", "", "idle", "", 0, 0)
	}

	// 2. Busy Gateway steer queues only into root's urgent mailbox (X-Ensemble-Queued=1).
	_ = st.UpdateRunStatus(ctx, root.ID, store.RunRunning, "", "", "", "", 0, 0)
	qRes, err := postWithCSRF(ts.URL+"/api/runs/"+root.ID+"/steer", "application/json", bytes.NewBufferString(`{"message":"busy progress?"}`))
	if err != nil || qRes.StatusCode != http.StatusOK {
		t.Fatalf("busy gateway steer failed: resp=%v err=%v", qRes, err)
	}
	qRes.Body.Close()
	if qRes.Header.Get("X-Ensemble-Queued") != "1" {
		t.Fatalf("expected X-Ensemble-Queued=1, got %q", qRes.Header.Get("X-Ensemble-Queued"))
	}
	waitEvent(t, "run.created", root.ID, "Queued follow-up")
	if tasks, _ := st.ListTeamTasks(ctx, root.ID); len(tasks) != 1 {
		t.Fatalf("busy gateway steer must not write tasks, got %d", len(tasks))
	}
	posts, _ := st.ListTeamPosts(ctx, root.ID)
	if len(posts) != 1 || posts[0].ToRun != root.ID || posts[0].FromRun != "human" {
		t.Fatalf("busy gateway steer posts = %+v, want single root mailbox message", posts)
	}

	// 3. deliver="blackboard" writes task + broadcast; default 1-task selectively revives done worker[1],
	// while explicit wake_workers=-1 revives all remaining terminal workers including failed worker[0].
	_ = st.UpdateRunStatus(ctx, root.ID, store.RunDone, "", "", "final", "", 0, 0)
	_ = st.UpdateRunStatus(ctx, workers[0].ID, store.RunFailed, "", "", "", "boom", 0, 0)
	_ = st.UpdateRunStatus(ctx, workers[1].ID, store.RunDone, "", "", "done", "", 0, 0)
	bRes, err := postWithCSRF(ts.URL+"/api/runs/"+root.ID+"/steer", "application/json",
		bytes.NewBufferString(`{"message":"New wave task","deliver":"blackboard"}`))
	if err != nil || bRes.StatusCode != http.StatusOK {
		t.Fatalf("blackboard steer failed: resp=%v err=%v", bRes, err)
	}
	var bOut store.Run
	_ = json.NewDecoder(bRes.Body).Decode(&bOut)
	bRes.Body.Close()
	if bOut.Status != store.RunIdle {
		t.Fatalf("blackboard steer should leave root idle, got %s", bOut.Status)
	}
	waitEvent(t, "run.created", root.ID, "blackboard")
	tasks, _ := st.ListTeamTasks(ctx, root.ID)
	if len(tasks) != 2 || tasks[0].Title != "New wave task" || tasks[0].Priority != 90 {
		t.Fatalf("blackboard steer tasks = %+v", tasks)
	}
	allPosts, _ := st.ListTeamPosts(ctx, root.ID)
	if len(allPosts) != 2 || allPosts[1].ToRun != "*" || allPosts[1].Ref != tasks[0].ID {
		t.Fatalf("blackboard steer posts = %+v", allPosts)
	}
	if got1, _ := st.GetRun(ctx, workers[1].ID); got1.Status != store.RunIdle || got1.LastError != "" {
		t.Fatalf("blackboard steer did not revive done worker %s: status=%s err=%q", workers[1].Label, got1.Status, got1.LastError)
	}
	if got0, _ := st.GetRun(ctx, workers[0].ID); got0.Status != store.RunFailed {
		t.Fatalf("default 1-task blackboard steer should leave failed worker %s asleep, got %s", workers[0].Label, got0.Status)
	}
	bAllRes, err := postWithCSRF(ts.URL+"/api/runs/"+root.ID+"/steer", "application/json",
		bytes.NewBufferString(`{"message":"Wake everyone","deliver":"blackboard","wake_workers":-1}`))
	if err != nil || bAllRes.StatusCode != http.StatusOK {
		t.Fatalf("blackboard wake-all steer failed: resp=%v err=%v", bAllRes, err)
	}
	bAllRes.Body.Close()
	for _, w := range workers {
		got, _ := st.GetRun(ctx, w.ID)
		if got.Status != store.RunIdle || got.LastError != "" {
			t.Fatalf("blackboard wake-all did not revive worker %s: status=%s err=%q", w.Label, got.Status, got.LastError)
		}
	}

	// 4. Invalid deliver is rejected; non-swarm blackboard delivery is rejected.
	bad, err := postWithCSRF(ts.URL+"/api/runs/"+root.ID+"/steer", "application/json",
		bytes.NewBufferString(`{"message":"x","deliver":"bogus"}`))
	if err != nil || bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid deliver status=%v err=%v", bad, err)
	}
	bad.Body.Close()
	teamRoot, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeTeam, Goal: "team"})
	nonSwarm, err := postWithCSRF(ts.URL+"/api/runs/"+teamRoot.ID+"/steer", "application/json",
		bytes.NewBufferString(`{"message":"x","deliver":"blackboard"}`))
	if err != nil || nonSwarm.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-swarm blackboard status=%v err=%v", nonSwarm, err)
	}
	nonSwarm.Body.Close()

	// 5. POST /api/runs mode=swarm with workers omitted/0 creates a pending auto Gateway.
	autoRes, err := postWithCSRF(ts.URL+"/api/runs", "application/json",
		bytes.NewBufferString(`{"project_id":"`+proj.ID+`","mode":"swarm","goal":"Auto decide workers"}`))
	if err != nil || autoRes.StatusCode != http.StatusCreated {
		t.Fatalf("auto swarm create failed: resp=%v err=%v", autoRes, err)
	}
	var autoRoot store.Run
	_ = json.NewDecoder(autoRes.Body).Decode(&autoRoot)
	autoRes.Body.Close()
	if autoRoot.Mode != store.RunModeSwarm || autoRoot.Status != store.RunPending {
		t.Fatalf("auto swarm root = %+v, want pending gateway", autoRoot)
	}
	autoPeers, _ := st.ListTeamPeers(ctx, autoRoot.ID)
	if len(autoPeers) != 1 {
		t.Fatalf("auto swarm should start with 0 workers, got %d peers", len(autoPeers))
	}
}

func TestWebAPISwarmScaleUpDownAndTaskRelease(t *testing.T) {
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

	proj, err := st.UpsertProject(ctx, store.Project{Name: "webscale", Path: t.TempDir(), SandboxMode: store.SandboxNone})
	if err != nil {
		t.Fatal(err)
	}
	root, workers, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID: proj.ID, Goal: "Live elastic swarm", Workers: 3, SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range workers {
		_ = st.UpdateRunStatus(ctx, w.ID, store.RunRunning, "", "", "", "", 0, 0)
	}
	task, err := st.CreateTeamTask(ctx, store.TeamTask{
		RootRunID: root.ID, ProjectID: proj.ID, Title: "Owned by peer-3", CreatedBy: root.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimTeamTask(ctx, root.ID, workers[2].ID, task.ID); err != nil {
		t.Fatal(err)
	}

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
				if strings.Contains(acc.String(), "Scaled up swarm peer peer-4") {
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

	// 1. Scale up mid-wave by +2 -> pool=5, active=5, peer-4 & peer-5 created + SSE broadcast.
	upRes, err := postWithCSRF(ts.URL+"/api/runs/"+root.ID+"/scale", "application/json",
		bytes.NewBufferString(`{"add":2}`))
	if err != nil || upRes.StatusCode != http.StatusOK {
		t.Fatalf("scale up failed: resp=%v err=%v", upRes, err)
	}
	var upOut store.SwarmScaleResult
	if err := json.NewDecoder(upRes.Body).Decode(&upOut); err != nil {
		t.Fatal(err)
	}
	upRes.Body.Close()
	if upOut.PoolSize != 5 || upOut.ActiveSize != 5 || len(upOut.Spawned) != 2 {
		t.Fatalf("unexpected scale-up result: %+v", upOut)
	}
	select {
	case <-sseCh:
	case <-sseCtx.Done():
		t.Fatal("timed out waiting for SSE run.created on swarm scale-up")
	}

	// 2. Scale down to target=2 -> cancels 3 active workers (pending peer-4/peer-5 + newest running peer-3),
	//    and releases peer-3's in_progress task back to open for remaining peers.
	downRes, err := postWithCSRF(ts.URL+"/api/runs/"+root.ID+"/scale", "application/json",
		bytes.NewBufferString(`{"target":2}`))
	if err != nil || downRes.StatusCode != http.StatusOK {
		t.Fatalf("scale down failed: resp=%v err=%v", downRes, err)
	}
	var downOut store.SwarmScaleResult
	if err := json.NewDecoder(downRes.Body).Decode(&downOut); err != nil {
		t.Fatal(err)
	}
	downRes.Body.Close()
	if downOut.PoolSize != 5 || downOut.ActiveSize != 2 || len(downOut.Cancelled) != 3 {
		t.Fatalf("unexpected scale-down result: %+v", downOut)
	}
	tasksAfter, _ := st.ListTeamTasks(ctx, root.ID)
	if len(tasksAfter) != 1 || tasksAfter[0].Status != store.TaskOpen || tasksAfter[0].OwnerRunID != "" {
		t.Fatalf("expected cancelled worker's in_progress task released back to open, got %+v", tasksAfter)
	}

	// 3. Invalid scale payload returns 400.
	badRes, err := postWithCSRF(ts.URL+"/api/runs/"+root.ID+"/scale", "application/json",
		bytes.NewBufferString(`{"add":0,"target":0}`))
	if err != nil {
		t.Fatal(err)
	}
	badRes.Body.Close()
	if badRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid scale payload, got %d", badRes.StatusCode)
	}
}
