package daemon

import (
	"context"
	"errors"
	"io"
	"log"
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
