package daemon

import (
	"context"
	"fmt"
	"io"
	"log"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
)

func TestSwarmFollowupAfterTerminalWorkersClosesWithoutDuplicateSynthesis(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, proj := newSwarmTestStore(t, "gw-followup-terminal", t.TempDir(), store.SandboxNone)

	root, workers, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "Audit modules",
		Workers:     2,
		Tasks:       []string{"Check A"},
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	tasks, _ := st.ListTeamTasks(ctx, root.ID)
	if len(tasks) != 1 {
		t.Fatalf("expected 1 seeded task, got %d", len(tasks))
	}
	if _, err := st.CompleteTeamTask(ctx, tasks[0].ID, store.TaskDone, "verified"); err != nil {
		t.Fatal(err)
	}
	for _, w := range workers {
		if err := st.UpdateRunStatus(ctx, w.ID, store.RunDone, "", "", "worker done", "", 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	// Human follow-up Turn #2 on a swarm whose workers were all closed directly and
	// which never ran a team-quiesced synthesis turn (run_470bda54 regression).
	if _, queued, serr := st.SteerOrQueueRun(ctx, root.ID, "human", "what about module B?"); serr != nil || queued {
		t.Fatalf("follow-up steer queued=%v err=%v", queued, serr)
	}

	var rootCalls atomic.Int32
	r := &fakeRunner{fn: func(_ context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth > 0 {
			return runner.Response{}, fmt.Errorf("terminal worker must not run: %s", req.Run.ID)
		}
		rootCalls.Add(1)
		if req.Run.Turns[len(req.Run.Turns)-1].CreatedBy == "team-quiesced" {
			return runner.Response{}, fmt.Errorf("unexpected late team-quiesced synthesis turn")
		}
		return runner.Response{Output: "FOLLOWUP ANSWER"}, nil
	}}
	d := New(st, r, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 4, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	dCtx, cancelD := context.WithCancel(ctx)
	defer cancelD()
	go func() { _ = d.Run(dCtx) }()
	d.Notify()

	waitSwarmCondition(t, 5*time.Second, "follow-up answered and closed done", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		return gerr == nil && cur.Status == store.RunDone && cur.Output == "FOLLOWUP ANSWER" && len(cur.Turns) == 2
	})
	// Wait extra ticks to prove no late Turn #3 team-quiesced synthesis is emitted.
	time.Sleep(150 * time.Millisecond)
	finalRoot, _ := st.GetRun(ctx, root.ID)
	if finalRoot.Status != store.RunDone || len(finalRoot.Turns) != 2 || finalRoot.Output != "FOLLOWUP ANSWER" {
		t.Fatalf("unexpected final root: status=%s turns=%d output=%q", finalRoot.Status, len(finalRoot.Turns), finalRoot.Output)
	}
	if rootCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 gateway follow-up turn, got %d", rootCalls.Load())
	}
	for _, w := range workers {
		if got, _ := st.GetRun(ctx, w.ID); got.Status != store.RunDone {
			t.Fatalf("worker %s must stay done, got %s", w.ID, got.Status)
		}
	}
}

func TestSwarmPass3SettledFollowupFallbackClosesWithoutSynthesis(t *testing.T) {
	ctx := context.Background()
	st, proj := newSwarmTestStore(t, "gw-pass3-followup", t.TempDir(), store.SandboxNone)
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
	// Simulate a completed human follow-up turn already persisted while the daemon was down.
	if _, err := st.SteerRunByActor(ctx, root.ID, "human", "follow-up question"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateRunStatus(ctx, root.ID, store.RunIdle, "", "", "FOLLOWUP ANSWER", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	d := New(st, &fakeRunner{fn: func(context.Context, runner.Request) (runner.Response, error) {
		t.Fatal("Pass 3 fallback must close directly without waking gateway synthesis")
		return runner.Response{}, nil
	}}, Config{PollInterval: 20 * time.Millisecond, MaxGlobal: 4, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	d.processTeamEvents(ctx)

	finalRoot, _ := st.GetRun(ctx, root.ID)
	if finalRoot.Status != store.RunDone || len(finalRoot.Turns) != 2 || finalRoot.Output != "FOLLOWUP ANSWER" {
		t.Fatalf("Pass 3 fallback failed: status=%s turns=%d output=%q err=%q", finalRoot.Status, len(finalRoot.Turns), finalRoot.Output, finalRoot.LastError)
	}
}

func TestTeamManualCloseFollowupClosesDoneWithoutQuiescenceTurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, proj := newSwarmTestStore(t, "team-close-followup", t.TempDir(), store.SandboxNone)
	root, err := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeTeam, Label: "lead", Goal: "team mission", Status: store.RunIdle})
	if err != nil {
		t.Fatal(err)
	}
	mate, err := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: store.RunModeSolo, Label: "mate", Goal: "work", Status: store.RunIdle})
	if err != nil {
		t.Fatal(err)
	}
	if n, cerr := st.CloseTeam(ctx, root.ID, true); cerr != nil || n < 2 {
		t.Fatalf("manual CloseTeam n=%d err=%v", n, cerr)
	}
	if _, queued, serr := st.SteerOrQueueRun(ctx, root.ID, "human", "follow-up on closed team?"); serr != nil || queued {
		t.Fatalf("team follow-up steer queued=%v err=%v", queued, serr)
	}

	var rootCalls atomic.Int32
	r := &fakeRunner{fn: func(_ context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth > 0 {
			return runner.Response{}, fmt.Errorf("closed teammate must not run: %s", req.Run.ID)
		}
		rootCalls.Add(1)
		if req.Run.Turns[len(req.Run.Turns)-1].CreatedBy == "team-quiesced" {
			return runner.Response{}, fmt.Errorf("unexpected team-quiesced turn after manual close")
		}
		return runner.Response{Output: "TEAM FOLLOWUP ANSWER"}, nil
	}}
	d := New(st, r, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 4, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	dCtx, cancelD := context.WithCancel(ctx)
	defer cancelD()
	go func() { _ = d.Run(dCtx) }()
	d.Notify()

	waitSwarmCondition(t, 5*time.Second, "team follow-up answered and closed done", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		return gerr == nil && cur.Status == store.RunDone && cur.Output == "TEAM FOLLOWUP ANSWER" && len(cur.Turns) == 2
	})
	time.Sleep(150 * time.Millisecond)
	finalRoot, _ := st.GetRun(ctx, root.ID)
	if finalRoot.Status != store.RunDone || len(finalRoot.Turns) != 2 || finalRoot.Output != "TEAM FOLLOWUP ANSWER" {
		t.Fatalf("unexpected team root: status=%s turns=%d output=%q", finalRoot.Status, len(finalRoot.Turns), finalRoot.Output)
	}
	if rootCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 lead follow-up turn, got %d", rootCalls.Load())
	}
	if gotMate, _ := st.GetRun(ctx, mate.ID); gotMate.Status != store.RunDone {
		t.Fatalf("closed teammate must stay done, got %s", gotMate.Status)
	}
}

func TestSwarmPass3WorkerlessAutoDirectAnswerNotMarkedFailed(t *testing.T) {
	ctx := context.Background()
	st, proj := newSwarmTestStore(t, "gw-workerless", t.TempDir(), store.SandboxNone)
	root, _, tasks, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "Explain CAP",
		Workers:     0,
		Tasks:       []string{"leftover seeded task"},
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected 1 seeded task, got %d", len(tasks))
	}
	if err := st.UpdateRunStatus(ctx, root.ID, store.RunIdle, "", "", "direct answer", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	d := New(st, &fakeRunner{fn: func(context.Context, runner.Request) (runner.Response, error) {
		t.Fatal("workerless Pass 3 must not wake runner")
		return runner.Response{}, nil
	}}, Config{PollInterval: 20 * time.Millisecond, MaxGlobal: 4, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	d.processTeamEvents(ctx)

	got, _ := st.GetRun(ctx, root.ID)
	if got.Status == store.RunFailed || got.LastError != "" {
		t.Fatalf("workerless auto swarm must not be marked failed in Pass 3: status=%s err=%q", got.Status, got.LastError)
	}
}

func TestSyncExternalCancelsReactsToAnyTerminalStatus(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "cancel-any", Path: t.TempDir(), SandboxMode: store.SandboxNone})
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	cancelled := make(chan struct{})
	r := &fakeRunner{fn: func(rctx context.Context, _ runner.Request) (runner.Response, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-rctx.Done()
		close(cancelled)
		return runner.Response{}, rctx.Err()
	}}
	d := New(st, r, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 2, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	dCtx, cancelD := context.WithCancel(ctx)
	defer cancelD()
	go func() { _ = d.Run(dCtx) }()

	run, err := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeSolo, Goal: "externally terminated"})
	if err != nil {
		t.Fatal(err)
	}
	d.Notify()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for run to start")
	}
	// Externally mark the active run failed (not cancelled): daemon must still terminate the child context.
	if err := st.UpdateRunStatus(ctx, run.ID, store.RunFailed, "", "", "", "external failure", 0, 0); err != nil {
		t.Fatal(err)
	}
	d.Notify()
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("syncExternalCancels did not cancel active run on terminal status failed")
	}
	d.WaitIdle()
	if got, _ := st.GetRun(ctx, run.ID); got.Status != store.RunFailed {
		t.Fatalf("external terminal status must be preserved, got %s", got.Status)
	}
}

func TestSwarmGatewayHumanPromptSettledAllowsSwarmPost(t *testing.T) {
	settledPeers := []store.Run{
		{ID: "run_root", Depth: 0, Mode: store.RunModeSwarm, Status: store.RunIdle},
		{ID: "run_w1", ParentRunID: "run_root", Depth: 1, Mode: store.RunModeSwarm, Status: store.RunDone},
	}
	settled := formatSwarmGatewayHumanPrompt("run_root", []store.Post{{FromRun: "human", Body: "补查模块 C"}}, "", map[string]string{}, nil, settledPeers)
	if !strings.Contains(settled, "swarm-post") || !strings.Contains(settled, "existing verified worker outputs") || !strings.Contains(settled, "ensemble approve --category external_write") || !strings.Contains(settled, "--exec") || strings.Contains(settled, "Do NOT") || strings.Contains(settled, "(Read-Only)") {
		t.Fatalf("settled follow-up prompt must allow swarm-post and depth-0 host approve without read-only wording:\n%s", settled)
	}
	activePeers := []store.Run{
		{ID: "run_root", Depth: 0, Mode: store.RunModeSwarm, Status: store.RunIdle},
		{ID: "run_w1", ParentRunID: "run_root", Depth: 1, Mode: store.RunModeSwarm, Status: store.RunRunning},
	}
	active := formatSwarmGatewayHumanPrompt("run_root", []store.Post{{FromRun: "human", Body: "进度?"}}, "", map[string]string{}, nil, activePeers)
	if strings.Contains(active, "swarm-post") || strings.Contains(active, "ensemble approve") || strings.Contains(active, "Do NOT") || !strings.Contains(active, "ensemble swarm-scale") {
		t.Fatalf("active observe prompt must advertise swarm-scale without swarm-post/approve or defensive Do NOT wording:\n%s", active)
	}
	quiesced := buildSwarmQuiescencePrompt(settledPeers[0], settledPeers, nil, nil, nil)
	if strings.Contains(quiesced, "Do NOT") {
		t.Fatalf("quiescence synthesis prompt must not contain defensive Do NOT wording:\n%s", quiesced)
	}
}

func TestSyncExternalCancelsReactsToExternalDoneAndSettledSwarmPostStillOpensWave2(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, proj := newSwarmTestStore(t, "cancel-done-and-wave2", t.TempDir(), store.SandboxNone)

	// Part 1: External mark `done` terminates an active running worker context immediately.
	started := make(chan struct{}, 1)
	stopped := make(chan struct{})
	d1 := New(st, &fakeRunner{fn: func(rctx context.Context, _ runner.Request) (runner.Response, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-rctx.Done()
		close(stopped)
		return runner.Response{}, rctx.Err()
	}}, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 2, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	d1Ctx, cancelD1 := context.WithCancel(ctx)
	go func() { _ = d1.Run(d1Ctx) }()
	activeRun, err := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Mode: store.RunModeSolo, Goal: "external done"})
	if err != nil {
		t.Fatal(err)
	}
	d1.Notify()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for activeRun start")
	}
	if err := st.UpdateRunStatus(ctx, activeRun.ID, store.RunDone, "", "", "externally closed", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	d1.Notify()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("syncExternalCancels did not stop active worker marked externally done")
	}
	cancelD1()
	d1.WaitIdle()

	// Part 2: Regression guard — if a swarm closed WITHOUT team-quiesced (like manual close) and
	// human follow-up Turn #2 calls PostSwarmFollowupWave, settle_guard MUST NOT prematurely close
	// root; it must yield to idle, run Wave 2 workers, and then emit a real Wave 2 team-quiesced synthesis.
	root, workers, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "Wave 1",
		Workers:     2,
		Tasks:       []string{"T1"},
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	t1s, _ := st.ListTeamTasks(ctx, root.ID)
	_, _ = st.CompleteTeamTask(ctx, t1s[0].ID, store.TaskDone, "done")
	for _, w := range workers {
		_ = st.UpdateRunStatus(ctx, w.ID, store.RunDone, "", "", "done", "", 0, 0)
	}
	_ = st.UpdateRunStatus(ctx, root.ID, store.RunDone, "", "", "manually closed", "", 0, 0)

	if _, _, err := st.SteerOrQueueRun(ctx, root.ID, "human", "漏查了 C，补查一下"); err != nil {
		t.Fatal(err)
	}
	d2 := New(st, &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth == 0 {
			if req.SwarmPhase == "settled" {
				if _, _, _, err := st.PostSwarmFollowupWave(rctx, req.Run.ID, req.Run.ID, "补查模块 C", nil, true); err != nil {
					return runner.Response{}, err
				}
				return runner.Response{Output: "已发黑板补查"}, nil
			}
			return runner.Response{Output: "WAVE2 SYNTHESIS OK"}, nil
		}
		task, err := st.ClaimTeamTask(rctx, req.RootRunID, req.Run.ID, "")
		if err == nil && task != nil {
			_, _ = st.CompleteTeamTask(rctx, task.ID, store.TaskDone, "C checked")
		}
		return runner.Response{Output: "worker wave2 done"}, nil
	}}, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 4, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	d2Ctx, cancelD2 := context.WithCancel(ctx)
	defer cancelD2()
	go func() { _ = d2.Run(d2Ctx) }()
	d2.Notify()

	waitSwarmCondition(t, 5*time.Second, "wave 2 synthesis after manual-close followup", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		return gerr == nil && cur.Status == store.RunDone && cur.Output == "WAVE2 SYNTHESIS OK" && len(cur.Turns) == 3
	})
}

func TestCloseTeamForLeadPreservesRunningLeadSynthesis(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, proj := newSwarmTestStore(t, "lead-self-close", t.TempDir(), store.SandboxNone)

	var d *Daemon
	leadTurn := 0
	d = New(st, &fakeRunner{fn: func(rctx context.Context, req runner.Request) (runner.Response, error) {
		if req.Run.Depth == 0 {
			leadTurn++
			if leadTurn == 1 {
				if _, err := st.CreateRun(rctx, store.Run{
					ProjectID:   proj.ID,
					ParentRunID: req.Run.ID,
					Depth:       1,
					Mode:        store.RunModeTeam,
					Label:       "inspector",
					Goal:        "inspect",
					SandboxMode: store.SandboxNone,
				}); err != nil {
					return runner.Response{}, err
				}
				return runner.Response{Output: "Dispatched inspector"}, nil
			}
			// Turn 2: Lead calls CloseTeamForLead mid-turn (simulating `ensemble team close --summary ...`).
			if _, err := d.CloseTeamForLead(rctx, req.Run.ID); err != nil {
				return runner.Response{}, err
			}
			// Sleep past several daemon ticks to prove neither CloseTeamForLead nor syncExternalCancels
			// SIGTERMs the running Lead before it finishes emitting its final synthesis.
			select {
			case <-rctx.Done():
				return runner.Response{}, rctx.Err()
			case <-time.After(120 * time.Millisecond):
			}
			return runner.Response{Output: "LEAD FINAL SYNTHESIS INTACT"}, nil
		}
		return runner.Response{Output: "inspector verified 3 functions"}, nil
	}}, Config{PollInterval: 15 * time.Millisecond, MaxGlobal: 4, LaunchSpacing: -1}, log.New(io.Discard, "", 0))

	dCtx, cancelD := context.WithCancel(ctx)
	defer cancelD()
	go func() { _ = d.Run(dCtx) }()

	root, err := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		Mode:        store.RunModeTeam,
		Goal:        "audit agy_hook.go",
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Notify()

	waitSwarmCondition(t, 5*time.Second, "team lead self-close preserves full Turn 2 output", func() bool {
		cur, gerr := st.GetRun(ctx, root.ID)
		return gerr == nil && cur.Status == store.RunDone && cur.Output == "LEAD FINAL SYNTHESIS INTACT" && len(cur.Turns) == 2
	})
	peers, _ := st.ListTeamPeers(ctx, root.ID)
	for _, p := range peers {
		if p.Status != store.RunDone {
			t.Fatalf("expected all peers done after lead self-close, got %s=%s", p.ID, p.Status)
		}
	}
}
