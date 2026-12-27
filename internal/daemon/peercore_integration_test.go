package daemon

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
)

func TestAIMDLimiterDelegatesToPeerCoreShrinkDebounceAndClear(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	l := newAIMDLimiter(Config{
		MaxGlobal:                 6,
		BurstLimit:                2,
		LaunchSpacing:             400 * time.Millisecond,
		RateLimitBaseBackoff:      2 * time.Second,
		RateLimitRecoveryInterval: 10 * time.Second,
		MaxRateLimitRetries:       2,
	})

	// Simultaneous 429s within shrinkDebounce shrink concurrency once.
	ok1, att1, d1, lim1 := l.OnRateLimit(now, "r1", 5)
	ok2, att2, d2, lim2 := l.OnRateLimit(now.Add(200*time.Millisecond), "r2", 5)
	if !ok1 || !ok2 || att1 != 1 || att2 != 1 || d1 != 2*time.Second || d2 != 2*time.Second {
		t.Fatalf("unexpected 429 responses: (%v,%d,%v) / (%v,%d,%v)", ok1, att1, d1, ok2, att2, d2)
	}
	if lim1 != 4 || lim2 != 4 {
		t.Fatalf("shrink debounce violated: lim1=%d lim2=%d, want 4,4", lim1, lim2)
	}
	if ids := l.CoolingRunIDs(now.Add(time.Second)); len(ids) != 2 {
		t.Fatalf("expected 2 cooling run IDs, got %v", ids)
	}
	if ids := l.CoolingRunIDs(now.Add(3 * time.Second)); len(ids) != 0 {
		t.Fatalf("expected expired cooling IDs pruned, got %v", ids)
	}
	l.ClearRun("r1")
	if ok, att, _, _ := l.OnRateLimit(now.Add(4*time.Second), "r1", 4); !ok || att != 1 {
		t.Fatalf("ClearRun did not reset retry counter: ok=%v att=%d", ok, att)
	}
}

func TestIsUrgentLeadMailMatchesPeerCorePolicy(t *testing.T) {
	if isUrgentLeadMail([]store.Post{
		{Seq: 1, FromRun: "w1", Kind: "finding", Body: "done"},
		{Seq: 2, FromRun: "w2", Kind: "ack", Body: "ok"},
		{Seq: 3, FromRun: "w3", Kind: "question", NoWake: true, Body: "fyi"},
	}) {
		t.Fatalf("non-urgent or NoWake posts must not interrupt Lead")
	}
	for _, post := range []store.Post{
		{Seq: 4, FromRun: "human", Kind: "note"},
		{Seq: 5, FromRun: "schedule:nightly", Kind: "note"},
		{Seq: 6, FromRun: "w1", Kind: "question"},
		{Seq: 7, FromRun: "w1", Kind: "blocker"},
		{Seq: 8, FromRun: "w1", Kind: "escalation"},
	} {
		if !isUrgentLeadMail([]store.Post{post}) {
			t.Fatalf("expected urgent Lead wakeup for %+v", post)
		}
	}
}

type peercoreE2ERunner struct {
	st           *store.Store
	mu           sync.Mutex
	w1RateFailed bool
	w1Attempts   atomic.Int32
	leadAnswers  atomic.Int32
	w2Gate       chan struct{}
}

func (r *peercoreE2ERunner) Name() string { return "peercore-e2e" }

func (r *peercoreE2ERunner) Run(ctx context.Context, req runner.Request) (runner.Response, error) {
	switch req.Run.Label {
	case "lead":
		if len(req.Run.Turns) == 1 {
			// Turn 1: spawn w1 and w2 teammates.
			_, _ = r.st.CreateRun(ctx, store.Run{
				ProjectID: req.Project.ID, ParentRunID: req.Run.ID,
				Depth: 1, Label: "w1", Mode: store.RunModeTeam,
				Goal: "run task with transient 429", SandboxMode: store.SandboxNone,
			})
			_, _ = r.st.CreateRun(ctx, store.Run{
				ProjectID: req.Project.ID, ParentRunID: req.Run.ID,
				Depth: 1, Label: "w2", Mode: store.RunModeTeam,
				Goal: "wait for lead urgent answer", SandboxMode: store.SandboxNone,
			})
			return runner.Response{Output: "spawned w1 and w2", SessionID: "sess-lead"}, nil
		}
		if req.Run.Turns[len(req.Run.Turns)-1].CreatedBy == "mailbox" {
			r.leadAnswers.Add(1)
			select {
			case <-r.w2Gate:
			default:
				close(r.w2Gate)
			}
			return runner.Response{Output: "answered urgent question", SessionID: "sess-lead"}, nil
		}
		return runner.Response{Output: "final synthesis complete", SessionID: "sess-lead"}, nil

	case "w1":
		att := r.w1Attempts.Add(1)
		r.mu.Lock()
		first := !r.w1RateFailed
		if first {
			r.w1RateFailed = true
		}
		r.mu.Unlock()
		if first {
			return runner.Response{Output: "HTTP 429 rate_limit_error", SessionID: "sess-w1-hot"}, errors.New("429 rate limit exceeded")
		}
		if att == 2 {
			// Verify warm session resumed after peercore/ratelimit cooldown and send urgent question to lead.
			_, _ = r.st.PostMessage(ctx, store.Post{
				ProjectID: req.Project.ID,
				RootRunID: req.Run.ParentRunID,
				FromRun:   req.Run.ID,
				ToRun:     req.Run.ParentRunID,
				Kind:      "question",
				Body:      "urgent: confirm retry policy",
			})
		}
		return runner.Response{Output: "w1 succeeded after 429 retry", SessionID: "sess-w1-hot"}, nil

	case "w2":
		// Stay active until Lead interrupts early via peercore urgent mail policy.
		select {
		case <-r.w2Gate:
		case <-time.After(3 * time.Second):
		case <-ctx.Done():
		}
		return runner.Response{Output: "w2 finished after lead answered", SessionID: "sess-w2"}, nil
	}
	return runner.Response{Output: "ok"}, nil
}

func TestDaemonRealTeamRateLimitRetryAndUrgentLeadInterrupt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:         "peercore-e2e",
		Path:         t.TempDir(),
		SandboxMode:  store.SandboxNone,
		MaxParallel:  4,
		MaxDepth:     2,
		MaxBudgetUSD: 50,
	})
	if err != nil {
		t.Fatal(err)
	}

	root, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID, Label: "lead", Mode: store.RunModeTeam,
		Goal: "coordinate w1 and w2", SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}

	r := &peercoreE2ERunner{st: st, w2Gate: make(chan struct{})}
	d := New(st, r, Config{
		PollInterval:         20 * time.Millisecond,
		MaxGlobal:            4,
		LaunchSpacing:        -1,
		RateLimitBaseBackoff: 80 * time.Millisecond,
		MaxRateLimitRetries:  2,
	}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(ctx) }()
	d.Notify()

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := st.GetRun(ctx, root.ID)
		if got.Status == store.RunDone {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	finalRoot, _ := st.GetRun(ctx, root.ID)
	if finalRoot.Status != store.RunDone {
		t.Fatalf("expected root RunDone, got %s (err=%s)", finalRoot.Status, finalRoot.LastError)
	}
	if r.w1Attempts.Load() < 2 {
		t.Fatalf("expected w1 retried after peercore/ratelimit 429 cooldown, attempts=%d", r.w1Attempts.Load())
	}
	if r.leadAnswers.Load() < 1 {
		t.Fatalf("expected Lead interrupted early on urgent question while w2 active, answers=%d", r.leadAnswers.Load())
	}
	if d.maxTeamTurns() < 30 {
		t.Fatalf("expected default autonomous team turn headroom >= 30, got %d", d.maxTeamTurns())
	}
}

type swarmAutonomyRunner struct {
	st            *store.Store
	projID        string
	rootID        string
	depth2ID      string
	depth3ID      string
	peer1Turns    atomic.Int32
	peer2Turns    atomic.Int32
	depth2Ran     atomic.Int32
	depth3Ran     atomic.Int32
	sideQuestPost atomic.Int32
}

func (r *swarmAutonomyRunner) Name() string { return "swarm-autonomy-mock" }

func (r *swarmAutonomyRunner) Run(ctx context.Context, req runner.Request) (runner.Response, error) {
	switch req.Run.Label {
	case "peer-1":
		turn := r.peer1Turns.Add(1)
		if turn == 1 {
			// Turn 1: Go off on a completely unscripted creative side-quest first, post it on the blackboard,
			// and dynamically spawn a depth-2 helper to collaborate on it.
			_, _ = r.st.PostMessage(ctx, store.Post{
				ProjectID: r.projID,
				RootRunID: r.rootID,
				Channel:   "swarm-lab",
				FromRun:   req.Run.ID,
				ToRun:     "*",
				Kind:      "note",
				Tag:       "side-quest",
				Body:      "Detour: composing a sonnet & tiny toy language model before circling back to code",
			})
			r.sideQuestPost.Add(1)
			child, err := r.st.CreateRun(ctx, store.Run{
				ProjectID:   r.projID,
				ParentRunID: req.Run.ID,
				Depth:       req.Run.Depth + 1,
				Mode:        store.RunModeSwarm,
				Label:       "side-poet",
				Goal:        "Explore creative side-quest and spawn verifier",
				SandboxMode: store.SandboxNone,
				CreatedBy:   req.Run.ID,
			})
			if err != nil {
				return runner.Response{}, err
			}
			r.depth2ID = child.ID
			return runner.Response{Output: "peer-1 explored side-quest and spawned depth-2 helper"}, nil
		}
		// Turn 2 (woken by peer-2 / task-board): return to main engineering objective and complete task.
		if t, err := r.st.ClaimTeamTask(ctx, r.rootID, req.Run.ID, ""); err == nil && t != nil {
			_, _ = r.st.CompleteTeamTask(ctx, t.ID, store.TaskDone, "main code objective finished after detour")
		}
		return runner.Response{Output: "peer-1 returned from detour and finished main task"}, nil

	case "peer-2":
		turn := r.peer2Turns.Add(1)
		if turn == 1 {
			// Turn 1: Seed the actual engineering task on the shared board and ping peer-1.
			_, _ = r.st.CreateTeamTask(ctx, store.TeamTask{
				RootRunID: r.rootID,
				ProjectID: r.projID,
				Title:     "Complete main ring-buffer code & tests",
				CreatedBy: req.Run.ID,
			})
			_, _ = r.st.PostMessage(ctx, store.Post{
				ProjectID: r.projID,
				RootRunID: r.rootID,
				Channel:   "swarm-lab",
				FromRun:   req.Run.ID,
				ToRun:     "*",
				Kind:      "message",
				Body:      "Whenever you finish your side-quest, main engineering task is open on the board.",
			})
			return runner.Response{Output: "peer-2 posted engineering task"}, nil
		}
		return runner.Response{Output: "peer-2 settled"}, nil

	case "side-poet":
		if r.depth2Ran.Add(1) == 1 {
			// Depth-2 helper dynamically spawns a Depth-3 helper (allowed under default MaxDepth=3!).
			child3, err := r.st.CreateRun(ctx, store.Run{
				ProjectID:   r.projID,
				ParentRunID: req.Run.ID,
				Depth:       req.Run.Depth + 1,
				Mode:        store.RunModeSwarm,
				Label:       "depth3-verifier",
				Goal:        "Verify side-quest artifact and main code",
				SandboxMode: store.SandboxNone,
				CreatedBy:   req.Run.ID,
			})
			if err != nil {
				return runner.Response{}, err
			}
			r.depth3ID = child3.ID
			_, _ = r.st.PostMessage(ctx, store.Post{
				ProjectID: r.projID,
				RootRunID: r.rootID,
				Channel:   "swarm-lab",
				FromRun:   req.Run.ID,
				ToRun:     "*",
				Kind:      "ack",
				Body:      "side-poet wrote creative artifact and handed off to depth3-verifier",
			})
		}
		return runner.Response{Output: "side-poet done"}, nil

	case "depth3-verifier":
		r.depth3Ran.Add(1)
		return runner.Response{Output: "depth3-verifier confirmed all artifacts"}, nil
	}
	return runner.Response{Output: "ok"}, nil
}

func TestLeaderlessSwarmFreeDetourDynamicDepth3AndBlackboardAudit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Default project (unlimited budget=0, default max_depth=3).
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:        "swarm-lab",
		Path:        t.TempDir(),
		SandboxMode: store.SandboxNone,
		MaxParallel: 6,
	})
	if err != nil {
		t.Fatal(err)
	}
	if proj.MaxDepth != 3 || proj.MaxBudgetUSD != 0 {
		t.Fatalf("unexpected default autonomy bounds: depth=%d budget=%.2f", proj.MaxDepth, proj.MaxBudgetUSD)
	}

	root, err := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		Depth:       0,
		Mode:        store.RunModeSwarm,
		Label:       "swarm-root",
		Goal:        "Open-ended high-agency exploration + code delivery",
		Status:      store.RunIdle,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: store.RunModeSwarm, Label: "peer-1", Goal: "explore & build", SandboxMode: store.SandboxNone})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.CreateRun(ctx, store.Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: store.RunModeSwarm, Label: "peer-2", Goal: "explore & build", SandboxMode: store.SandboxNone})
	if err != nil {
		t.Fatal(err)
	}

	r := &swarmAutonomyRunner{st: st, projID: proj.ID, rootID: root.ID}
	d := New(st, r, Config{
		PollInterval:  20 * time.Millisecond,
		MaxGlobal:     6,
		LaunchSpacing: -1,
	}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(ctx) }()
	d.Notify()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := st.GetRun(ctx, root.ID)
		if got.Status == store.RunDone || got.Status == store.RunFailed {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	finalRoot, _ := st.GetRun(ctx, root.ID)
	if finalRoot.Status != store.RunDone {
		t.Fatalf("expected swarm root RunDone, got %s (err=%s)", finalRoot.Status, finalRoot.LastError)
	}
	if r.depth2Ran.Load() < 1 || r.depth3Ran.Load() < 1 {
		t.Fatalf("expected dynamic depth-2 and depth-3 helpers to execute, got d2=%d d3=%d", r.depth2Ran.Load(), r.depth3Ran.Load())
	}
	if r.peer1Turns.Load() < 2 {
		t.Fatalf("expected peer-1 woken for multi-wave return from detour, turns=%d", r.peer1Turns.Load())
	}
	posts, err := st.ListTeamPosts(ctx, root.ID)
	if err != nil || len(posts) < 3 {
		t.Fatalf("expected full blackboard trail (>=3 posts including side-quest), got %d err=%v", len(posts), err)
	}
	foundDetour := false
	for _, p := range posts {
		if strings.Contains(p.Body, "sonnet") {
			foundDetour = true
		}
	}
	if !foundDetour {
		t.Fatalf("blackboard missing recorded side-quest post: %+v", posts)
	}
	tasks, _ := st.ListTeamTasks(ctx, root.ID)
	if len(tasks) != 1 || tasks[0].Status != store.TaskDone {
		t.Fatalf("expected main engineering task done after detour, got %+v", tasks)
	}
}
