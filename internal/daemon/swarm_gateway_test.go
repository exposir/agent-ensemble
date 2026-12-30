package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
)

func waitSwarmCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func newSwarmTestStore(t *testing.T, name, path string, mode store.SandboxMode) (*store.Store, store.Project) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	proj, err := st.UpsertProject(context.Background(), store.Project{
		Name:         name,
		Path:         path,
		SandboxMode:  mode,
		MaxParallel:  6,
		MaxDepth:     2,
		MaxBudgetUSD: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	return st, proj
}

type gatewayCallLog struct {
	mu   sync.Mutex
	reqs []runner.Request
}

func (l *gatewayCallLog) add(req runner.Request) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reqs = append(l.reqs, req)
	return len(l.reqs)
}

func (l *gatewayCallLog) snapshot() []runner.Request {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]runner.Request, len(l.reqs))
	copy(out, l.reqs)
	return out
}

func TestSwarmGatewayAutoLifecycleReadOnlyQueryAndStructuredSynthesis(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st, proj := newSwarmTestStore(t, "gw-auto", t.TempDir(), store.SandboxNone)

	root, workers, tasks, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "- Build A\n- Build B",
		Workers:     0,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	if root.Status != store.RunPending || len(workers) != 0 || len(tasks) != 0 {
		t.Fatalf("auto CreateSwarm = root:%s workers:%d tasks:%d", root.Status, len(workers), len(tasks))
	}

	var (
		gwLog       gatewayCallLog
		workerCalls = map[string]int{}
		workerMu    sync.Mutex
		peer1Once   sync.Once
	)
	peer1Started := make(chan struct{})
	peer1Release := make(chan struct{})
	runnerImpl := &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth == 0 {
			n := gwLog.add(req)
			_ = n
			if len(req.Run.Turns) == 1 {
				if req.SwarmHasWorkers {
					return runner.Response{}, fmt.Errorf("turn 1 must be launch phase (no workers yet)")
				}
				if _, _, lerr := st.LaunchSwarmWorkers(rctx, req.Run.ID, 2, []string{"Build A", "Build B"}); lerr != nil {
					return runner.Response{}, lerr
				}
				return runner.Response{Output: "launched 2 workers"}, nil
			}
			last := req.Run.Turns[len(req.Run.Turns)-1]
			switch last.CreatedBy {
			case "human":
				if !req.SwarmHasWorkers {
					return runner.Response{}, fmt.Errorf("observe query must report SwarmHasWorkers=true")
				}
				return runner.Response{Output: "PROGRESS: workers are healthy"}, nil
			case "team-quiesced":
				if !req.SwarmHasWorkers {
					return runner.Response{}, fmt.Errorf("synthesis turn must report SwarmHasWorkers=true")
				}
				return runner.Response{Output: "FINAL SYNTHESIS: A & B delivered"}, nil
			default:
				return runner.Response{Output: "unexpected gateway turn"}, nil
			}
		}
		workerMu.Lock()
		workerCalls[req.Run.Label]++
		workerMu.Unlock()
		if req.Run.Label == "peer-1" {
			peer1Once.Do(func() { close(peer1Started) })
			select {
			case <-peer1Release:
			case <-rctx.Done():
				return runner.Response{}, rctx.Err()
			}
		}
		var completed []string
		for {
			claimed, cerr := st.ClaimTeamTask(rctx, req.RootRunID, req.Run.ID, "")
			if cerr != nil || claimed == nil {
				break
			}
			_, _ = st.CompleteTeamTask(rctx, claimed.ID, store.TaskDone, "delivered by "+req.Run.Label)
			completed = append(completed, claimed.Title)
		}
		if len(completed) > 0 {
			if req.Run.Label == "peer-2" {
				_, _ = st.PostMessage(rctx, store.Post{
					ProjectID: proj.ID,
					RootRunID: req.RootRunID,
					Channel:   "team:" + req.RootRunID,
					FromRun:   req.Run.ID,
					ToRun:     "*",
					Kind:      "note",
					NoWake:    true,
					Body:      "peer-2 blackboard note",
				})
			}
			return runner.Response{Output: "completed " + strings.Join(completed, ", "), CostUSD: 0.01}, nil
		}
		return runner.Response{Output: "no remaining task"}, nil
	}}

	d := New(st, runnerImpl, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 6, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(ctx) }()
	d.Notify()

	// Wait for Turn 1 to launch 2 workers, peer-1 to block mid-run, and peer-2 to clear both tasks.
	waitSwarmCondition(t, 5*time.Second, "gateway launch + running peer-1 + completed tasks", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		if gerr != nil || cur.Status != store.RunIdle || len(cur.Turns) != 1 {
			return false
		}
		peers, _ := st.ListTeamPeers(ctx, root.ID)
		if len(peers) != 3 {
			return false
		}
		select {
		case <-peer1Started:
		default:
			return false
		}
		_, _, done, _ := st.CountTeamTasksByStatus(ctx, root.ID)
		return done == 2
	})
	beforeQueryReqs := len(gwLog.snapshot())
	beforeTasks, _ := st.ListTeamTasks(ctx, root.ID)
	beforePosts, _ := st.ListTeamPosts(ctx, root.ID)
	workerMu.Lock()
	beforeWorkerCalls := workerCalls["peer-1"] + workerCalls["peer-2"]
	workerMu.Unlock()

	// Mid-run human query: default steer wakes ONLY the Gateway, never writes board/tasks or touches workers.
	out, queued, err := st.SteerOrQueueRun(ctx, root.ID, "human", "What is the progress?")
	if err != nil || queued || out.Status != store.RunPending || out.Priority != 95 {
		t.Fatalf("mid-run gateway steer = out=%+v queued=%v err=%v", out, queued, err)
	}
	d.Notify()
	waitSwarmCondition(t, 5*time.Second, "mid-run gateway progress answer", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		return gerr == nil && cur.Status == store.RunIdle && len(cur.Turns) == 2 && cur.Turns[1].FinishedAt != nil
	})
	midRoot, _ := st.GetRun(ctx, root.ID)
	if midRoot.Output != "PROGRESS: workers are healthy" {
		t.Fatalf("unexpected mid-run gateway output: %q", midRoot.Output)
	}
	peersMid, _ := st.ListTeamPeers(ctx, root.ID)
	for _, p := range peersMid {
		if p.Depth == 0 {
			continue
		}
		if p.Label == "peer-1" && p.Status != store.RunRunning {
			t.Fatalf("read-only query must not interrupt running peer-1, got %s", p.Status)
		}
	}
	afterTasks, _ := st.ListTeamTasks(ctx, root.ID)
	afterPosts, _ := st.ListTeamPosts(ctx, root.ID)
	if len(afterTasks) != len(beforeTasks) || len(afterPosts) != len(beforePosts) {
		t.Fatalf("default steer mutated shared state: tasks %d->%d posts %d->%d", len(beforeTasks), len(afterTasks), len(beforePosts), len(afterPosts))
	}
	workerMu.Lock()
	afterWorkerCalls := workerCalls["peer-1"] + workerCalls["peer-2"]
	workerMu.Unlock()
	if afterWorkerCalls != beforeWorkerCalls {
		t.Fatalf("read-only query woke workers: calls %d -> %d", beforeWorkerCalls, afterWorkerCalls)
	}
	if got := len(gwLog.snapshot()); got != beforeQueryReqs+1 {
		t.Fatalf("expected exactly one gateway turn for human query, calls=%d", got-beforeQueryReqs)
	}

	// Release peer-1: natural quiescence wakes the Gateway ONCE for structured synthesis.
	close(peer1Release)
	waitSwarmCondition(t, 6*time.Second, "swarm structured synthesis done", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		return gerr == nil && cur.Status == store.RunDone
	})
	finalRoot, _ := st.GetRun(ctx, root.ID)
	if finalRoot.Output != "FINAL SYNTHESIS: A & B delivered" || len(finalRoot.Turns) != 3 {
		t.Fatalf("unexpected final root: output=%q turns=%d", finalRoot.Output, len(finalRoot.Turns))
	}
	allReqs := gwLog.snapshot()
	if len(allReqs) != 3 {
		t.Fatalf("expected 3 gateway turns (launch, query, synthesis), got %d", len(allReqs))
	}
	if allReqs[0].SwarmHasWorkers {
		t.Fatal("launch turn must see SwarmHasWorkers=false")
	}
	if allReqs[1].Run.Turns[len(allReqs[1].Run.Turns)-1].CreatedBy != "human" || !allReqs[1].SwarmHasWorkers {
		t.Fatalf("unexpected query turn: %+v", allReqs[1])
	}
	synth := allReqs[2]
	synthPrompt := synth.Run.Turns[len(synth.Run.Turns)-1].Prompt
	if synth.Run.Turns[len(synth.Run.Turns)-1].CreatedBy != "team-quiesced" || !synth.SwarmHasWorkers {
		t.Fatalf("unexpected synthesis turn metadata: %+v", synth.Run.Turns[len(synth.Run.Turns)-1])
	}
	for _, want := range []string{
		"Roster", "Shared Task Outcomes", "delivered by peer-2",
		"Blackboard Discussion", "peer-2 blackboard note",
		"Worker Outputs", "completed Build A",
		"ensemble show", "ensemble diff " + root.ID, "ensemble board --run " + root.ID,
	} {
		if !strings.Contains(synthPrompt, want) {
			t.Fatalf("synthesis prompt missing %q:\n%s", want, synthPrompt)
		}
	}
	peersFinal, _ := st.ListTeamPeers(ctx, root.ID)
	for _, p := range peersFinal {
		if p.ID != root.ID && p.Status != store.RunDone {
			t.Fatalf("worker %s not closed done: %s", p.Label, p.Status)
		}
	}
}

func TestSwarmGatewayDirectAnswerBlockedAndAutoDispatchesThreePeers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	st, proj := newSwarmTestStore(t, "gw-auto-guard", t.TempDir(), store.SandboxNone)

	root, _, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "系统性评估下糖尿病逆转路径",
		Workers:     0,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	var (
		gwLog      gatewayCallLog
		workerMu   sync.Mutex
		workerRuns = map[string]int{}
	)
	r := &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth == 0 {
			n := gwLog.add(req)
			if n == 1 {
				// Gateway disobeys prompt and tries to answer directly without calling swarm-launch!
				return runner.Response{Output: "unauthorized direct answer from gateway"}, nil
			}
			return runner.Response{Output: "VERIFIED SYNTHESIS FROM 3 AUTO PEERS"}, nil
		}
		workerMu.Lock()
		workerRuns[req.Run.Label]++
		workerMu.Unlock()
		for {
			claimed, cerr := st.ClaimTeamTask(rctx, req.RootRunID, req.Run.ID, "")
			if cerr != nil || claimed == nil {
				break
			}
			_, _ = st.CompleteTeamTask(rctx, claimed.ID, store.TaskDone, "verified by "+req.Run.Label)
		}
		return runner.Response{Output: "evidence from " + req.Run.Label}, nil
	}}
	d := New(st, r, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 6, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	events := d.Broker().Subscribe()
	defer d.Broker().Unsubscribe(events)
	go func() { _ = d.Run(ctx) }()
	d.Notify()

	waitSwarmCondition(t, 6*time.Second, "auto-dispatched 3 peers + team-quiesced synthesis done", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		return gerr == nil && cur.Status == store.RunDone
	})
	done, _ := st.GetRun(ctx, root.ID)
	if done.Output != "VERIFIED SYNTHESIS FROM 3 AUTO PEERS" || len(done.Turns) != 2 {
		t.Fatalf("expected 2 gateway turns ending in verified synthesis, got turns=%d output=%q", len(done.Turns), done.Output)
	}
	if done.Turns[1].CreatedBy != "team-quiesced" {
		t.Fatalf("expected Turn 2 created by team-quiesced, got %q", done.Turns[1].CreatedBy)
	}
	peers, _ := st.ListTeamPeers(ctx, root.ID)
	if len(peers) != 4 {
		t.Fatalf("expected 1 gateway + 3 auto-dispatched peers, got %d peers", len(peers))
	}
	tasks, _ := st.ListTeamTasks(ctx, root.ID)
	if len(tasks) != 3 {
		t.Fatalf("expected 3 orthogonal fallback tasks, got %d", len(tasks))
	}
	for _, tk := range tasks {
		if tk.Status != store.TaskDone || !strings.Contains(tk.Body, "系统性评估下糖尿病逆转路径") {
			t.Fatalf("unexpected fallback task: %+v", tk)
		}
	}
	sawAutoDispatchEvent := false
	for _, ev := range drainBrokerEvents(events) {
		if ev.Type == "run.updated" && ev.RefID == root.ID && strings.Contains(ev.Message, "Swarm gateway skipped launch; host auto-dispatched 3 equal peers") {
			sawAutoDispatchEvent = true
		}
	}
	if !sawAutoDispatchEvent {
		t.Fatal("expected run.updated SSE explaining host auto-dispatched 3 equal peers")
	}

	// Historical 0-worker session steered with a new Turn 2 human follow-up ("系统性评估下...")
	// must also auto-dispatch 3 peers carrying the Turn 2 prompt in fallback tasks.
	histRoot, _, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "历史首轮简介",
		Workers:     0,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateRunStatus(ctx, histRoot.ID, store.RunDone, "", "", "old direct answer", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, queued, serr := st.SteerOrQueueRun(ctx, histRoot.ID, "human", "系统性评估下胰岛素抵抗"); serr != nil || queued {
		t.Fatalf("steer historical 0-worker swarm queued=%v err=%v", queued, serr)
	}
	d.Notify()
	waitSwarmCondition(t, 6*time.Second, "historical 0-worker follow-up auto-dispatched and converged", func() bool {
		cur, gerr := st.GetRun(ctx, histRoot.ID)
		return gerr == nil && cur.Status == store.RunDone && len(cur.Turns) == 3
	})
	histTasks, _ := st.ListTeamTasks(ctx, histRoot.ID)
	if len(histTasks) != 3 {
		t.Fatalf("expected 3 fallback tasks for historical follow-up, got %d", len(histTasks))
	}
	for _, tk := range histTasks {
		if !strings.Contains(tk.Body, "系统性评估下胰岛素抵抗") || !strings.Contains(tk.Body, "历史首轮简介") {
			t.Fatalf("expected fallback task to carry both latest follow-up and original goal, got %q", tk.Body)
		}
	}
}

func TestSwarmGatewayApprovedHostExecAllowsZeroWorkerDirectDone(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	repo := initGitRepo(t)
	st, proj := newSwarmTestStore(t, "gw-host-exec-only", repo, store.SandboxWorktree)

	root, _, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "/cf-page",
		Workers:     0,
		SandboxMode: store.SandboxWorktree,
	})
	if err != nil {
		t.Fatal(err)
	}
	var gwLog gatewayCallLog
	r := &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth == 0 {
			n := gwLog.add(req)
			if n == 1 {
				apr, aerr := st.CreateApproval(rctx, store.Approval{
					ProjectID: proj.ID,
					RunID:     req.Run.ID,
					Category:  "external_write",
					Title:     "Publish static page via /cf-page",
					ExecCmd:   "echo DEPLOY_OK",
					ExecDir:   repo,
				})
				if aerr != nil {
					return runner.Response{}, aerr
				}
				if _, derr := st.DecideApproval(rctx, apr.ID, store.ApprovalApproved, "auto-approved", "ok", "DEPLOY_OK"); derr != nil {
					return runner.Response{}, derr
				}
				return runner.Response{Output: "Deployed via approved host exec"}, nil
			}
			return runner.Response{Output: "Clarified deploy URL"}, nil
		}
		return runner.Response{}, fmt.Errorf("approved host-exec direct flow must not spawn workers")
	}}
	d := New(st, r, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 4, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(ctx) }()
	d.Notify()

	waitSwarmCondition(t, 5*time.Second, "host-exec-only gateway done", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		return gerr == nil && cur.Status == store.RunDone
	})
	done, _ := st.GetRun(ctx, root.ID)
	if done.Output != "Deployed via approved host exec" || len(done.Turns) != 1 {
		t.Fatalf("unexpected host-exec direct result: output=%q turns=%d", done.Output, len(done.Turns))
	}
	if done.WorktreePath != "" {
		t.Fatalf("gateway must not bind a writable worktree path, got %q", done.WorktreePath)
	}
	if _, statErr := os.Stat(filepath.Join(st.HomeDir(), "worktrees", root.ID)); !os.IsNotExist(statErr) {
		t.Fatalf("gateway must not create a managed worktree, stat err=%v", statErr)
	}
	peers, _ := st.ListTeamPeers(ctx, root.ID)
	if len(peers) != 1 {
		t.Fatalf("approved host-exec flow must keep 0 workers, got %d peers", len(peers))
	}
}

func TestSwarmGatewayMidRunFailureDoesNotKillWorkers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st, proj := newSwarmTestStore(t, "gw-iso", t.TempDir(), store.SandboxNone)

	root, workers, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "Build feature safely",
		Workers:     2,
		Tasks:       []string{"Build feature"},
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	if root.Status != store.RunIdle || len(workers) != 2 {
		t.Fatalf("explicit swarm setup mismatch: root=%s workers=%d", root.Status, len(workers))
	}

	var (
		gatewayMu    sync.Mutex
		gatewayCalls []runner.Request
	)
	releaseWorkers := make(chan struct{})
	workerStarted := make(chan struct{}, 2)
	runnerImpl := &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth == 0 {
			gatewayMu.Lock()
			gatewayCalls = append(gatewayCalls, req)
			gatewayMu.Unlock()
			last := req.Run.Turns[len(req.Run.Turns)-1]
			if last.CreatedBy == "human" {
				return runner.Response{}, fmt.Errorf("upstream gateway 502 bad gateway")
			}
			if last.CreatedBy == "team-quiesced" {
				return runner.Response{Output: "FINAL AFTER MID FAILURE"}, nil
			}
			return runner.Response{Output: "unexpected"}, nil
		}
		select {
		case workerStarted <- struct{}{}:
		default:
		}
		select {
		case <-releaseWorkers:
		case <-rctx.Done():
			return runner.Response{}, rctx.Err()
		}
		if claimed, cerr := st.ClaimTeamTask(rctx, req.RootRunID, req.Run.ID, ""); cerr == nil && claimed != nil {
			_, _ = st.CompleteTeamTask(rctx, claimed.ID, store.TaskDone, "done by "+req.Run.Label)
			return runner.Response{Output: "completed " + claimed.Title}, nil
		}
		return runner.Response{Output: "no remaining task"}, nil
	}}
	d := New(st, runnerImpl, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 6, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(ctx) }()
	d.Notify()

	waitSwarmCondition(t, 5*time.Second, "both workers running", func() bool {
		peers, _ := st.ListTeamPeers(ctx, root.ID)
		running := 0
		for _, p := range peers {
			if p.Depth > 0 && p.Status == store.RunRunning {
				running++
			}
		}
		return running == 2
	})

	// Human progress query fails upstream while both workers are still running.
	if _, queued, serr := st.SteerOrQueueRun(ctx, root.ID, "human", "progress?"); serr != nil || queued {
		t.Fatalf("steer mid-run swarm queued=%v err=%v", queued, serr)
	}
	d.Notify()
	waitSwarmCondition(t, 5*time.Second, "gateway failure isolated to idle", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		return gerr == nil && cur.Status == store.RunIdle && strings.Contains(cur.LastError, "upstream gateway 502")
	})
	if cur, _ := st.GetRun(ctx, root.ID); cur.Status == store.RunFailed {
		t.Fatalf("gateway mid-run failure must not mark root failed: %+v", cur)
	}
	peers, _ := st.ListTeamPeers(ctx, root.ID)
	for _, p := range peers {
		if p.Depth > 0 && p.Status != store.RunRunning {
			t.Fatalf("gateway failure must not touch running worker %s, status=%s", p.Label, p.Status)
		}
	}

	close(releaseWorkers)
	waitSwarmCondition(t, 6*time.Second, "swarm recovers and finishes", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		return gerr == nil && cur.Status == store.RunDone
	})
	finalRoot, _ := st.GetRun(ctx, root.ID)
	if finalRoot.Output != "FINAL AFTER MID FAILURE" {
		t.Fatalf("expected final synthesis after recovery, got %q", finalRoot.Output)
	}
	_, _, doneCnt, _ := st.CountTeamTasksByStatus(ctx, root.ID)
	if doneCnt != 1 {
		t.Fatalf("expected worker task completed after release, done=%d", doneCnt)
	}
	gatewayMu.Lock()
	defer gatewayMu.Unlock()
	if len(gatewayCalls) != 2 {
		t.Fatalf("expected 2 gateway turns (failed query + synthesis), got %d", len(gatewayCalls))
	}
}

func TestSwarmGatewaySynthesisFailureFallsBackToHostSummary(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	st, proj := newSwarmTestStore(t, "gw-fallback", t.TempDir(), store.SandboxNone)

	root, _, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "Audit both modules",
		Workers:     2,
		Tasks:       []string{"Audit A", "Audit B"},
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	var gatewayAttempts atomic.Int32
	r := &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth == 0 {
			gatewayAttempts.Add(1)
			return runner.Response{}, fmt.Errorf("synthesis upstream exploded")
		}
		if claimed, cerr := st.ClaimTeamTask(rctx, req.RootRunID, req.Run.ID, ""); cerr == nil && claimed != nil {
			_, _ = st.CompleteTeamTask(rctx, claimed.ID, store.TaskDone, "audited by "+req.Run.Label)
			return runner.Response{Output: "completed " + claimed.Title}, nil
		}
		return runner.Response{Output: "no task"}, nil
	}}
	d := New(st, r, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 6, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(ctx) }()
	d.Notify()

	waitSwarmCondition(t, 6*time.Second, "fallback summary closes swarm", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		return gerr == nil && cur.Status == store.RunDone
	})
	finalRoot, _ := st.GetRun(ctx, root.ID)
	if !strings.Contains(finalRoot.Output, "无组长蜂群自动汇总（0 Lead Token）") || !strings.Contains(finalRoot.Output, "完成 `2`") || !strings.Contains(finalRoot.Output, "收口兜底说明") {
		t.Fatalf("unexpected host fallback summary:\n%s", finalRoot.Output)
	}
	if gatewayAttempts.Load() != 1 {
		t.Fatalf("expected single failed synthesis attempt, got %d", gatewayAttempts.Load())
	}
	peers, _ := st.ListTeamPeers(ctx, root.ID)
	for _, p := range peers {
		if p.Status != store.RunDone {
			t.Fatalf("peer %s not closed after fallback: %s", p.ID, p.Status)
		}
	}
}

func TestSwarmQuiescenceRevivesFailedWorkerForOpenTask(t *testing.T) {
	ctx := context.Background()
	st, proj := newSwarmTestStore(t, "gw-revive", t.TempDir(), store.SandboxNone)
	root, workers, tasks, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "Recover open task",
		Workers:     2,
		Tasks:       []string{"Open task"},
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(workers) != 2 || len(tasks) != 1 {
		t.Fatalf("unexpected setup: workers=%d tasks=%d", len(workers), len(tasks))
	}
	for _, w := range workers {
		if err := st.UpdateRunStatus(ctx, w.ID, store.RunFailed, "", "", "", "boom", 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	d := New(st, &fakeRunner{fn: func(context.Context, runner.Request) (runner.Response, error) {
		return runner.Response{Output: "ok"}, nil
	}}, Config{PollInterval: 20 * time.Millisecond, MaxGlobal: 4, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	d.processTeamEvents(ctx)

	revived, _ := st.GetRun(ctx, workers[0].ID)
	if revived.Status != store.RunPending {
		t.Fatalf("expected failed worker revived to pending for open task, got %s", revived.Status)
	}
	stillFailed, _ := st.GetRun(ctx, workers[1].ID)
	if stillFailed.Status != store.RunFailed {
		t.Fatalf("expected only one failed worker revived, second=%s", stillFailed.Status)
	}
	curRoot, _ := st.GetRun(ctx, root.ID)
	if curRoot.Status != store.RunIdle {
		t.Fatalf("root should stay idle while revived worker handles open task, got %s", curRoot.Status)
	}
	remaining, _ := st.ListTeamTasks(ctx, root.ID)
	if len(remaining) != 1 || remaining[0].Status != store.TaskOpen {
		t.Fatalf("open task must stay open for revived worker, got %+v", remaining)
	}
}

func TestSwarmGatewayTurnCapFallsBackWithoutDeadlock(t *testing.T) {
	ctx := context.Background()
	st, proj := newSwarmTestStore(t, "gw-cap", t.TempDir(), store.SandboxNone)

	root, workers, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "Audit cap",
		Workers:     2,
		Tasks:       []string{"Done task"},
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	tasks, _ := st.ListTeamTasks(ctx, root.ID)
	if _, err := st.CompleteTeamTask(ctx, tasks[0].ID, store.TaskDone, "finished"); err != nil {
		t.Fatal(err)
	}
	for _, w := range workers {
		if err := st.UpdateRunStatus(ctx, w.ID, store.RunDone, "", "", "done", "", 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	// Push root to the configured 2-turn autonomous cap while staying idle (autonomous mailbox wake,
	// not a settled human follow-up answer that must be preserved verbatim).
	if _, err := st.SteerRunByActor(ctx, root.ID, "mailbox", "second autonomous turn"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateRunStatus(ctx, root.ID, store.RunIdle, "", "", "turn 2 done", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	d := New(st, &fakeRunner{fn: func(context.Context, runner.Request) (runner.Response, error) {
		t.Fatal("gateway must not be woken at turn cap; expected host fallback")
		return runner.Response{}, nil
	}}, Config{PollInterval: 20 * time.Millisecond, MaxGlobal: 4, MaxTeamTurns: 2, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	d.processTeamEvents(ctx)

	finalRoot, _ := st.GetRun(ctx, root.ID)
	if finalRoot.Status != store.RunDone {
		t.Fatalf("expected turn-cap fallback to close swarm done, got %s (err=%s)", finalRoot.Status, finalRoot.LastError)
	}
	if !strings.Contains(finalRoot.Output, "无组长蜂群自动汇总（0 Lead Token）") || !strings.Contains(finalRoot.Output, "gateway turn cap reached") {
		t.Fatalf("unexpected turn-cap fallback output:\n%s", finalRoot.Output)
	}
}

func TestSwarmGatewayReadonlySandboxNoPrematureFallbackAndHumanMailTOCTOU(t *testing.T) {
	ctx := context.Background()
	st, proj := newSwarmTestStore(t, "gw-hardening", t.TempDir(), store.SandboxWorktree)

	var seenSandbox store.SandboxMode
	d := New(st, &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth == 0 {
			seenSandbox = req.Run.SandboxMode
			if len(req.Run.Turns) == 1 {
				apr, _ := st.CreateApproval(rctx, store.Approval{
					ProjectID: proj.ID,
					RunID:     req.Run.ID,
					Category:  "external_write",
					Title:     "Readonly host check",
					ExecCmd:   "echo OK",
				})
				_, _ = st.DecideApproval(rctx, apr.ID, store.ApprovalApproved, "auto-approved", "ok", "OK")
			}
			return runner.Response{Output: "Direct readonly host exec"}, nil
		}
		return runner.Response{Output: "worker"}, nil
	}}, Config{PollInterval: 20 * time.Millisecond, MaxGlobal: 4, LaunchSpacing: -1}, log.New(io.Discard, "", 0))

	root, _, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Workers:     0,
		Goal:        "Check readonly propagation",
		SandboxMode: store.SandboxWorktree,
	})
	if err != nil {
		t.Fatal(err)
	}
	dCtx, cancel := context.WithCancel(ctx)
	doneCh := make(chan error, 1)
	go func() { doneCh <- d.Run(dCtx) }()
	defer func() {
		cancel()
		<-doneCh
	}()
	waitSwarmCondition(t, 3*time.Second, "direct readonly gateway done", func() bool {
		r, err := st.GetRun(ctx, root.ID)
		return err == nil && r.Status == store.RunDone
	})
	if seenSandbox != store.SandboxReadonly {
		t.Fatalf("Gateway runner.Request.Run.SandboxMode = %q, want %q", seenSandbox, store.SandboxReadonly)
	}

	// Verify finalizeSwarmFallback refuses to close when a worker is still active.
	activeRoot, activeWorkers, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID: proj.ID,
		Workers:   2,
		Goal:      "Active swarm",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdateRunStatus(ctx, activeWorkers[0].ID, store.RunRunning, "", "", "", "", 0, 0)
	_ = st.UpdateRunStatus(ctx, activeWorkers[1].ID, store.RunIdle, "", "", "idle", "", 0, 0)
	closed, ferr := d.finalizeSwarmFallback(ctx, proj.ID, activeRoot.ID, "should defer")
	if ferr != nil || closed {
		t.Fatalf("finalizeSwarmFallback must not close active swarm: closed=%v err=%v", closed, ferr)
	}
	gotActiveRoot, _ := st.GetRun(ctx, activeRoot.ID)
	if gotActiveRoot.Status != store.RunIdle {
		t.Fatalf("active swarm root status mutated to %s, want idle", gotActiveRoot.Status)
	}

	// Verify WakeLeadQuiesced returns ErrTeamNotQuiescent when human mail arrives concurrently on swarm.
	qRoot, qWorkers, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID: proj.ID,
		Workers:   2,
		Goal:      "TOCTOU swarm",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range qWorkers {
		_ = st.UpdateRunStatus(ctx, w.ID, store.RunIdle, "", "", "done", "", 0, 0)
	}
	_, _ = st.PostMessage(ctx, store.Post{
		ProjectID: proj.ID, RootRunID: qRoot.ID, Channel: "team:" + qRoot.ID,
		FromRun: "human", ToRun: qRoot.ID, Kind: "message", Tag: "human", Body: "quick status?",
	})
	if _, werr := st.WakeLeadQuiesced(ctx, qRoot.ID, 10, 90, func([]store.Post) string { return "synth" }); !errors.Is(werr, store.ErrTeamNotQuiescent) {
		t.Fatalf("WakeLeadQuiesced with pending human mail on swarm = %v, want ErrTeamNotQuiescent", werr)
	}
}

func TestSwarmGatewayTwoWaveSettledFollowupRaceClaimAndResynthesis(t *testing.T) {
	ctx := context.Background()
	st, proj := newSwarmTestStore(t, "gw-wave2", t.TempDir(), store.SandboxNone)

	var (
		mu              sync.Mutex
		gatewayPhases   []string
		wave2WorkerHits = map[string]int{}
		wave2ClaimedBy  string
	)
	d := New(st, &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth == 0 {
			mu.Lock()
			gatewayPhases = append(gatewayPhases, req.SwarmPhase)
			mu.Unlock()
			switch req.SwarmPhase {
			case "launch":
				if _, _, err := st.LaunchSwarmWorkers(rctx, req.Run.ID, 2, []string{"Wave1-A", "Wave1-B"}); err != nil {
					return runner.Response{}, err
				}
				return runner.Response{Output: "Launched 2 workers for wave 1"}, nil
			case "settled":
				if _, _, _, err := st.PostSwarmFollowupWaveWithOptions(rctx, req.Run.ID, req.Run.ID, "漏查了模块 C，请补查", store.SwarmFollowupOptions{
					RequireSettled: true,
					WakeWorkers:    -1, // explicit --workers all for full-cohort race test
				}); err != nil {
					return runner.Response{}, err
				}
				return runner.Response{Output: "已把模块 C 补查写入黑板并唤醒全部热工蜂"}, nil
			default: // observe -> quiescence synthesis
				tasks, _ := st.ListTeamTasks(rctx, req.Run.ID)
				return runner.Response{Output: fmt.Sprintf("Structured synthesis covering %d completed tasks", len(tasks))}, nil
			}
		}
		// Equal peer worker: atomically claim highest-priority open task; if none left, yield immediately!
		lastActor := ""
		if n := len(req.Run.Turns); n > 0 {
			lastActor = req.Run.Turns[n-1].CreatedBy
		}
		if lastActor == "followup-wave" {
			mu.Lock()
			wave2WorkerHits[req.Run.Label]++
			mu.Unlock()
		}
		task, err := st.ClaimTeamTask(rctx, req.RootRunID, req.Run.ID, "")
		if err != nil || task == nil {
			// Another peer already won the exclusive atomic lock -> yield cleanly without duplicate work.
			return runner.Response{Output: "Sole follow-up card already claimed by peer; yielding to idle"}, nil
		}
		if lastActor == "followup-wave" {
			mu.Lock()
			wave2ClaimedBy = req.Run.Label
			mu.Unlock()
		}
		_, _ = st.CompleteTeamTask(rctx, task.ID, store.TaskDone, "verified "+task.Title+" by "+req.Run.Label)
		return runner.Response{Output: "Completed " + task.Title}, nil
	}}, Config{PollInterval: 20 * time.Millisecond, MaxGlobal: 6, LaunchSpacing: -1}, log.New(io.Discard, "", 0))

	dCtx, cancel := context.WithCancel(ctx)
	doneCh := make(chan error, 1)
	go func() { doneCh <- d.Run(dCtx) }()
	defer func() {
		cancel()
		<-doneCh
	}()

	// Wave 1: Auto Swarm -> launch -> 2 workers finish -> quiescence synthesis -> done!
	root, _, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Workers:     0,
		Goal:        "Check A and B",
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitSwarmCondition(t, 5*time.Second, "wave 1 done", func() bool {
		r, err := st.GetRun(ctx, root.ID)
		return err == nil && r.Status == store.RunDone
	})
	r1, _ := st.GetRun(ctx, root.ID)
	if !strings.Contains(r1.Output, "2 completed tasks") {
		t.Fatalf("unexpected wave 1 output: %q", r1.Output)
	}

	// Wave 2: Human asks Gateway after convergence ("漏查了模块 C，再补查下") -> phase=settled -> swarm-post wakes BOTH warm workers -> 1 claims exclusive prio=90 lock, 1 yields -> Gateway synthesizes Wave 1+2!
	if _, _, err := st.SteerOrQueueRun(ctx, root.ID, "human", "漏查了模块 C，再补查下"); err != nil {
		t.Fatal(err)
	}
	d.Notify()

	waitSwarmCondition(t, 5*time.Second, "wave 2 done", func() bool {
		r, err := st.GetRun(ctx, root.ID)
		return err == nil && r.Status == store.RunDone && strings.Contains(r.Output, "3 completed tasks")
	})

	mu.Lock()
	phases := append([]string(nil), gatewayPhases...)
	hits := len(wave2WorkerHits)
	winner := wave2ClaimedBy
	mu.Unlock()
	if strings.Join(phases, "->") != "launch->observe->settled->observe" {
		t.Fatalf("expected gateway phase progression launch->observe->settled->observe, got %v", phases)
	}
	if hits != 2 {
		t.Fatalf("expected BOTH warm workers woken by followup-wave broadcast, got %d (%v)", hits, wave2WorkerHits)
	}
	if winner == "" {
		t.Fatal("expected exactly one worker to win the atomic follow-up task lock")
	}
}

func TestSwarmGatewaySettledHumanFollowupFailurePreservesErrorAndDoesNotOverwriteWithHostSummary(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	st, proj := newSwarmTestStore(t, "gw-human-fail", t.TempDir(), store.SandboxNone)

	root, _, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "Analyze topic X",
		Workers:     2,
		Tasks:       []string{"Part A", "Part B"},
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}

	r := &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth == 0 {
			last := req.Run.Turns[len(req.Run.Turns)-1]
			if last.CreatedBy == "team-quiesced" {
				return runner.Response{Output: "WAVE 1 FINAL SYNTHESIS"}, nil
			}
			// Human follow-up "/cf-page" fails upstream!
			return runner.Response{}, fmt.Errorf("peer: 话题绑定失败")
		}
		if claimed, cerr := st.ClaimTeamTask(rctx, req.RootRunID, req.Run.ID, ""); cerr == nil && claimed != nil {
			_, _ = st.CompleteTeamTask(rctx, claimed.ID, store.TaskDone, "done "+claimed.Title)
			return runner.Response{Output: "completed " + claimed.Title}, nil
		}
		return runner.Response{Output: "idle"}, nil
	}}
	d := New(st, r, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 6, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(ctx) }()
	d.Notify()

	waitSwarmCondition(t, 6*time.Second, "wave 1 settled", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		return gerr == nil && cur.Status == store.RunDone && cur.Output == "WAVE 1 FINAL SYNTHESIS"
	})

	// Now user sends a direct human follow-up "/cf-page" on the settled swarm, which fails.
	if _, _, serr := st.SteerOrQueueRun(ctx, root.ID, "human", "/cf-page"); serr != nil {
		t.Fatal(serr)
	}
	d.Notify()

	waitSwarmCondition(t, 6*time.Second, "failed human follow-up recorded cleanly", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		return gerr == nil && cur.Status == store.RunFailed
	})
	finalRoot, _ := st.GetRun(ctx, root.ID)
	if !strings.Contains(finalRoot.LastError, "话题绑定失败") {
		t.Fatalf("expected real failure error preserved, got %q", finalRoot.LastError)
	}
	if strings.Contains(finalRoot.Output, "无组长蜂群自动汇总") {
		t.Fatalf("human follow-up failure must NEVER be overwritten with host fallback summary: %q", finalRoot.Output)
	}
	lastTurn := finalRoot.Turns[len(finalRoot.Turns)-1]
	if lastTurn.Prompt != "/cf-page" || !strings.Contains(lastTurn.Error, "话题绑定失败") || strings.Contains(lastTurn.Output, "无组长蜂群自动汇总") {
		t.Fatalf("unexpected failed human turn: %+v", lastTurn)
	}
}

func TestSwarmGatewaySelectiveFollowupWakeOnlyRunsSelectedPeersAndPreventsStaleWake(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st, proj := newSwarmTestStore(t, "gw-selective-wake", t.TempDir(), store.SandboxNone)

	var (
		mu         sync.Mutex
		wave2Peers = map[string]int{}
		wave3Peers = map[string]int{}
		wave       = 1
	)
	r := &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth == 0 {
			if req.SwarmPhase == "settled" {
				mu.Lock()
				curWave := wave
				mu.Unlock()
				if curWave == 2 {
					if _, _, _, err := st.PostSwarmFollowupWaveWithOptions(rctx, req.Run.ID, req.Run.ID, "单点定向补查 peer-2", store.SwarmFollowupOptions{
						RequireSettled: true,
						TargetPeers:    []string{"peer-2"},
					}); err != nil {
						return runner.Response{}, err
					}
					return runner.Response{Output: "仅唤醒 peer-2 处理单点补查"}, nil
				}
				if _, _, _, err := st.PostSwarmFollowupWaveWithOptions(rctx, req.Run.ID, req.Run.ID, "第三波仅唤醒 peer-1", store.SwarmFollowupOptions{
					RequireSettled: true,
					TargetPeers:    []string{"peer-1"},
				}); err != nil {
					return runner.Response{}, err
				}
				return runner.Response{Output: "仅唤醒 peer-1 处理第三波"}, nil
			}
			tasks, _ := st.ListTeamTasks(rctx, req.Run.ID)
			return runner.Response{Output: fmt.Sprintf("SYNTHESIS tasks=%d", len(tasks))}, nil
		}
		mu.Lock()
		curWave := wave
		if curWave == 2 {
			wave2Peers[req.Run.Label]++
		} else if curWave == 3 {
			wave3Peers[req.Run.Label]++
		}
		mu.Unlock()
		if claimed, cerr := st.ClaimTeamTask(rctx, req.RootRunID, req.Run.ID, ""); cerr == nil && claimed != nil {
			_, _ = st.CompleteTeamTask(rctx, claimed.ID, store.TaskDone, "done by "+req.Run.Label)
			return runner.Response{Output: "completed " + claimed.Title}, nil
		}
		return runner.Response{Output: "idle"}, nil
	}}
	d := New(st, r, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 6, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(ctx) }()

	root, workers, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "Wave 1 parallel",
		Workers:     3,
		Tasks:       []string{"W1-A", "W1-B", "W1-C"},
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Notify()
	waitSwarmCondition(t, 6*time.Second, "wave 1 settled", func() bool {
		cur, _ := st.GetRun(ctx, root.ID)
		return cur.Status == store.RunDone && strings.Contains(cur.Output, "tasks=3")
	})

	// Wave 2: wake ONLY peer-2.
	mu.Lock()
	wave = 2
	mu.Unlock()
	if _, _, err := st.SteerOrQueueRun(ctx, root.ID, "human", "只让 peer-2 补查一处"); err != nil {
		t.Fatal(err)
	}
	d.Notify()
	waitSwarmCondition(t, 6*time.Second, "wave 2 settled", func() bool {
		cur, _ := st.GetRun(ctx, root.ID)
		return cur.Status == store.RunDone && strings.Contains(cur.Output, "tasks=4")
	})
	mu.Lock()
	w2 := len(wave2Peers)
	w2Peer2 := wave2Peers["peer-2"]
	mu.Unlock()
	if w2 != 1 || w2Peer2 != 1 {
		t.Fatalf("wave 2 must wake ONLY peer-2 once, got %v", wave2Peers)
	}

	// Wave 3: wake ONLY peer-1 and verify peer-1 runs ONCE (not haunted by Wave 2's suppressed broadcast).
	mu.Lock()
	wave = 3
	mu.Unlock()
	if _, _, err := st.SteerOrQueueRun(ctx, root.ID, "human", "只让 peer-1 查另一处"); err != nil {
		t.Fatal(err)
	}
	d.Notify()
	waitSwarmCondition(t, 6*time.Second, "wave 3 settled", func() bool {
		cur, _ := st.GetRun(ctx, root.ID)
		return cur.Status == store.RunDone && strings.Contains(cur.Output, "tasks=5")
	})
	mu.Lock()
	w3 := len(wave3Peers)
	w3Peer1 := wave3Peers["peer-1"]
	mu.Unlock()
	if w3 != 1 || w3Peer1 != 1 {
		t.Fatalf("wave 3 must wake ONLY peer-1 once (zero stale wave-2 spillover), got %v", wave3Peers)
	}
	// Verify peer-3 stayed completely untouched since Wave 1 (still only 1 turn).
	p3, _ := st.GetRun(ctx, workers[2].ID)
	if len(p3.Turns) != 1 || p3.Status != store.RunDone {
		t.Fatalf("peer-3 must stay completely asleep at 1 turn across waves 2 & 3, got turns=%d status=%s", len(p3.Turns), p3.Status)
	}
}
