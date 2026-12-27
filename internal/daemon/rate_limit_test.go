package daemon

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
)

func TestAIMDLimiterBurstPacingShrinkAndRecovery(t *testing.T) {
	lim := newAIMDLimiter(Config{
		MaxGlobal:                 6,
		BurstLimit:                2,
		LaunchSpacing:             100 * time.Millisecond,
		RateLimitBaseBackoff:      50 * time.Millisecond,
		RateLimitRecoveryInterval: 200 * time.Millisecond,
		MaxRateLimitRetries:       3,
	})

	t0 := time.Now()
	if got := lim.EffectiveLimit(t0); got != 6 {
		t.Fatalf("expected initial effective limit 6, got %d", got)
	}

	// First 2 burst launches have 0 delay; launches #3 and #4 pace at 100ms increments.
	if d1 := lim.ReserveLaunchDelay(t0, 1); d1 != 0 {
		t.Fatalf("expected burst launch #1 delay 0, got %s", d1)
	}
	if d2 := lim.ReserveLaunchDelay(t0, 2); d2 != 0 {
		t.Fatalf("expected burst launch #2 delay 0, got %s", d2)
	}
	if d3 := lim.ReserveLaunchDelay(t0, 3); d3 != 100*time.Millisecond {
		t.Fatalf("expected paced launch #3 delay 100ms, got %s", d3)
	}
	if d4 := lim.ReserveLaunchDelay(t0, 4); d4 != 200*time.Millisecond {
		t.Fatalf("expected paced launch #4 delay 200ms, got %s", d4)
	}

	// 429 rate-limit shrinks effective capacity from observed active=4 down to 3 and starts 50ms cooldown.
	ok, attempt, delay, capNow := lim.OnRateLimit(t0, "run_a", 4)
	if !ok || attempt != 1 || delay != 50*time.Millisecond || capNow != 3 {
		t.Fatalf("unexpected OnRateLimit #1: ok=%v attempt=%d delay=%s cap=%d", ok, attempt, delay, capNow)
	}
	if cooling := lim.CoolingRunIDs(t0.Add(10 * time.Millisecond)); len(cooling) != 1 || cooling[0] != "run_a" {
		t.Fatalf("expected run_a in cooldown window, got %v", cooling)
	}
	if cooling := lim.CoolingRunIDs(t0.Add(60 * time.Millisecond)); len(cooling) != 0 {
		t.Fatalf("expected run_a cooldown expired at +60ms, got %v", cooling)
	}

	// Exponential backoff on attempts #2 (100ms) and #3 (200ms), then cap exceeded on #4.
	ok2, attempt2, delay2, _ := lim.OnRateLimit(t0.Add(60*time.Millisecond), "run_a", 3)
	if !ok2 || attempt2 != 2 || delay2 != 100*time.Millisecond {
		t.Fatalf("unexpected OnRateLimit #2: ok=%v attempt=%d delay=%s", ok2, attempt2, delay2)
	}
	ok3, attempt3, delay3, _ := lim.OnRateLimit(t0.Add(170*time.Millisecond), "run_a", 2)
	if !ok3 || attempt3 != 3 || delay3 != 200*time.Millisecond {
		t.Fatalf("unexpected OnRateLimit #3: ok=%v attempt=%d delay=%s", ok3, attempt3, delay3)
	}
	ok4, attempt4, _, _ := lim.OnRateLimit(t0.Add(380*time.Millisecond), "run_a", 2)
	if ok4 || attempt4 != 4 {
		t.Fatalf("expected attempt #4 to exceed MaxRateLimitRetries=3, got ok=%v attempt=%d", ok4, attempt4)
	}

	// Additive recovery (+1 per quiet recoveryInterval) up toward MaxGlobal.
	curCap := lim.EffectiveLimit(t0.Add(170 * time.Millisecond))
	recoveredCap := lim.EffectiveLimit(t0.Add(400 * time.Millisecond))
	if recoveredCap != curCap+1 {
		t.Fatalf("expected additive +1 recovery after quiet interval (%d -> %d)", curCap, recoveredCap)
	}
}

type scriptedRateLimitRunner struct {
	mu    sync.Mutex
	calls map[string]int
	seen  map[string][]store.RunStatus
}

func (r *scriptedRateLimitRunner) Name() string { return "scripted-429" }

func (r *scriptedRateLimitRunner) Run(_ context.Context, req runner.Request) (runner.Response, error) {
	r.mu.Lock()
	key := req.Run.Label
	if key == "" {
		key = req.Run.ID
	}
	r.calls[key]++
	callNum := r.calls[key]
	r.mu.Unlock()

	switch key {
	case "warm-429":
		if callNum == 1 {
			return runner.Response{
				Output:   "HTTP 429 Too Many Requests: rate_limit_error",
				CostUSD:  0.01,
				Duration: 5 * time.Millisecond,
			}, errors.New("peer exited with status 4: 429 rate limit")
		}
		return runner.Response{
			Output:   "WARM_RETRY_OK",
			CostUSD:  0.02,
			Duration: 5 * time.Millisecond,
		}, nil

	case "shard-fail-once":
		if callNum == 1 {
			return runner.Response{
				Output:   "fatal compile failure",
				CostUSD:  0.01,
				Duration: 5 * time.Millisecond,
			}, errors.New("exit status 1: syntax error")
		}
		return runner.Response{
			Output:   "SHARD_RECOVERED_OK",
			CostUSD:  0.02,
			Duration: 5 * time.Millisecond,
		}, nil

	default:
		return runner.Response{
			Output:   "OK:" + key,
			CostUSD:  0.01,
			Duration: 5 * time.Millisecond,
		}, nil
	}
}

func TestDaemonRateLimitWarmRetryAndSelectiveRetryFailedTeamShards(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	homeDir := t.TempDir()
	repoDir := t.TempDir()
	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:         "aimd-proj",
		Path:         repoDir,
		SandboxMode:  store.SandboxNone,
		MaxParallel:  6,
		MaxDepth:     3,
		MaxBudgetUSD: 50,
	})
	if err != nil {
		t.Fatal(err)
	}

	sr := &scriptedRateLimitRunner{
		calls: make(map[string]int),
		seen:  make(map[string][]store.RunStatus),
	}
	d := New(st, sr, Config{
		PollInterval:              25 * time.Millisecond,
		MaxGlobal:                 6,
		BurstLimit:                4,
		LaunchSpacing:             -1,
		RateLimitBaseBackoff:      35 * time.Millisecond,
		RateLimitRecoveryInterval: 200 * time.Millisecond,
		MaxRateLimitRetries:       3,
	}, log.New(io.Discard, "", 0))

	// Part 1: 429 rate-limit suspends back to pending and succeeds on warm retry #2 WITHOUT ever failing or creating Turn #2!
	warmRun, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeSolo,
		Label:     "warm-429",
		Goal:      "Audit rate limit resilience",
	})
	if err != nil {
		t.Fatal(err)
	}
	warmID := warmRun.ID

	sub := d.Broker().Subscribe()
	defer d.Broker().Unsubscribe(sub)
	var sawFailedForWarm429 atomic.Bool
	doneConsume := make(chan struct{})

	go func() {
		defer close(doneConsume)
		for ev := range sub {
			if ev.RefID == warmID && ev.Type == "run.failed" {
				sawFailedForWarm429.Store(true)
			}
		}
	}()

	go func() { _ = d.Run(ctx) }()
	d.Notify()

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := st.GetRun(ctx, warmRun.ID)
		if got.Status == store.RunDone {
			if len(got.Turns) != 1 {
				t.Fatalf("expected warm 429 retry to reuse Turn #1 instead of appending turns, got %d turns", len(got.Turns))
			}
			if got.Output != "WARM_RETRY_OK" {
				t.Fatalf("expected WARM_RETRY_OK output, got %q", got.Output)
			}
			break
		}
		if got.Status == store.RunFailed {
			t.Fatalf("429 rate-limited run must NOT be marked failed before retry cap! err=%s", got.LastError)
		}
		time.Sleep(15 * time.Millisecond)
	}
	gotWarm, _ := st.GetRun(ctx, warmRun.ID)
	if gotWarm.Status != store.RunDone {
		t.Fatalf("warm-429 did not finish in time: status=%s err=%s", gotWarm.Status, gotWarm.LastError)
	}

	// Part 2: Team with 1 succeeded shard + 1 failed shard -> RetryFailedTeamRuns wakes ONLY the failed shard
	// AND triggers a fresh post-quiescence Lead synthesis turn once the retried shard finishes!
	lead, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeTeam,
		Label:     "team-lead",
		Goal:      "Coordinate 2 shards",
	})
	if err != nil {
		t.Fatal(err)
	}
	shardOK, err := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		ParentRunID: lead.ID,
		Depth:       1,
		Mode:        store.RunModeSolo,
		Label:       "shard-ok",
		Goal:        "Shard A",
	})
	if err != nil {
		t.Fatal(err)
	}
	shardFail, err := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		ParentRunID: lead.ID,
		Depth:       1,
		Mode:        store.RunModeSolo,
		Label:       "shard-fail-once",
		Goal:        "Shard B",
	})
	if err != nil {
		t.Fatal(err)
	}
	failedTask, err := st.CreateTeamTask(ctx, store.TeamTask{
		RootRunID: lead.ID,
		ProjectID: proj.ID,
		Title:     "Recover failed shard task",
		Status:    store.TaskFailed,
		Result:    "initial failure",
		CreatedBy: lead.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Notify()

	// Wait for initial team pass to converge (shard-fail-once fails, shard-ok & lead finish/close).
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rLead, _ := st.GetRun(ctx, lead.ID)
		rOK, _ := st.GetRun(ctx, shardOK.ID)
		rFail, _ := st.GetRun(ctx, shardFail.ID)
		if rFail.Status == store.RunFailed && rLead.Status == store.RunDone && rOK.Status == store.RunDone {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	rFailBefore, _ := st.GetRun(ctx, shardFail.ID)
	rLeadBefore, _ := st.GetRun(ctx, lead.ID)
	if rFailBefore.Status != store.RunFailed {
		t.Fatalf("expected shard-fail-once to be RunFailed initially, got %s", rFailBefore.Status)
	}
	leadTurnsBefore := len(rLeadBefore.Turns)

	// Retry failed team runs: reopen failed task -> complete it once reopened, wake ONLY shard-fail-once, and re-synthesize Lead!
	retried, err := st.RetryFailedTeamRuns(ctx, lead.ID, "human", "Retry failed shard B")
	if err != nil || len(retried) != 1 || retried[0].ID != shardFail.ID {
		t.Fatalf("expected RetryFailedTeamRuns to wake ONLY %s, got %+v err=%v", shardFail.ID, retried, err)
	}
	reopenedTask, _ := st.GetTeamTask(ctx, failedTask.ID)
	if reopenedTask.Status != store.TaskOpen {
		t.Fatalf("expected failed team_task reopened to open, got %s", reopenedTask.Status)
	}
	_, _ = st.CompleteTeamTask(ctx, failedTask.ID, store.TaskDone, "recovered on retry")
	d.Notify()

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rLead, _ := st.GetRun(ctx, lead.ID)
		rOK, _ := st.GetRun(ctx, shardOK.ID)
		rFail, _ := st.GetRun(ctx, shardFail.ID)
		if rLead.Status == store.RunDone && rOK.Status == store.RunDone && rFail.Status == store.RunDone {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	rLeadAfter, _ := st.GetRun(ctx, lead.ID)
	rOKAfter, _ := st.GetRun(ctx, shardOK.ID)
	rFailAfter, _ := st.GetRun(ctx, shardFail.ID)
	if rLeadAfter.Status != store.RunDone || rOKAfter.Status != store.RunDone || rFailAfter.Status != store.RunDone {
		t.Fatalf("expected all team members RunDone after selective retry, got lead=%s ok=%s fail=%s", rLeadAfter.Status, rOKAfter.Status, rFailAfter.Status)
	}
	if len(rLeadAfter.Turns) <= leadTurnsBefore {
		t.Fatalf("expected Lead to run a fresh post-retry synthesis turn (%d -> %d)", leadTurnsBefore, len(rLeadAfter.Turns))
	}

	sr.mu.Lock()
	okCalls := sr.calls["shard-ok"]
	failCalls := sr.calls["shard-fail-once"]
	warmCalls := sr.calls["warm-429"]
	sr.mu.Unlock()

	if okCalls != 1 {
		t.Fatalf("expected succeeded shard-ok NEVER re-run (calls=1), got calls=%d", okCalls)
	}
	if failCalls != 2 {
		t.Fatalf("expected failed shard-fail-once run twice (initial + retry), got calls=%d", failCalls)
	}
	if warmCalls != 2 {
		t.Fatalf("expected warm-429 executed twice (429 + warm success), got calls=%d", warmCalls)
	}

	cancel()
	if sawFailedForWarm429.Load() {
		t.Fatal("warm-429 emitted a run.failed SSE event during 429 warm backoff!")
	}
}

type pacingAndExhaustRunner struct {
	mu         sync.Mutex
	calls      map[string]int
	startTimes []time.Time
}

func (r *pacingAndExhaustRunner) Name() string { return "pacing-exhaust" }

func (r *pacingAndExhaustRunner) Run(ctx context.Context, req runner.Request) (runner.Response, error) {
	now := time.Now()
	r.mu.Lock()
	label := req.Run.Label
	r.calls[label]++
	callNum := r.calls[label]
	if strings.HasPrefix(label, "pace-") {
		r.startTimes = append(r.startTimes, now)
	}
	r.mu.Unlock()

	switch {
	case label == "always-429":
		return runner.Response{
			Output:   `{"error":{"code":429,"message":"persistent upstream 429"}}`,
			CostUSD:  0.01,
			Duration: 3 * time.Millisecond,
		}, errors.New("upstream 429")

	case label == "cancel-in-cooldown":
		if callNum == 1 {
			return runner.Response{
				Output:   "HTTP 429 Too Many Requests",
				Duration: 3 * time.Millisecond,
			}, errors.New("HTTP 429")
		}
		return runner.Response{Output: "SHOULD_NOT_RUN_AFTER_CANCEL"}, nil

	case strings.HasPrefix(label, "pace-"):
		select {
		case <-ctx.Done():
			return runner.Response{}, ctx.Err()
		case <-time.After(90 * time.Millisecond):
			return runner.Response{Output: "PACED_OK"}, nil
		}
	}
	return runner.Response{Output: "OK"}, nil
}

func TestDaemonRateLimitExhaustionCancelDuringCooldownAndBurstWallClockPacing(t *testing.T) {
	// Part A: MaxRateLimitRetries exhaustion -> marks RunFailed & releases owned tasks;
	//         Human CancelRun during 429 cooldown -> stays RunCancelled and never executes retry #2.
	t.Run("exhaustion_and_cancel_during_cooldown", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		st, err := store.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()

		proj, err := st.UpsertProject(ctx, store.Project{
			Name:         "exhaust-proj",
			Path:         t.TempDir(),
			SandboxMode:  store.SandboxNone,
			MaxParallel:  4,
			MaxDepth:     2,
			MaxBudgetUSD: 20,
		})
		if err != nil {
			t.Fatal(err)
		}

		pr := &pacingAndExhaustRunner{calls: make(map[string]int)}
		d := New(st, pr, Config{
			PollInterval:         20 * time.Millisecond,
			MaxGlobal:            4,
			BurstLimit:           4,
			LaunchSpacing:        -1,
			RateLimitBaseBackoff: 25 * time.Millisecond,
			MaxRateLimitRetries:  2, // 1 initial + 2 warm retries = 3 total attempts before failing
		}, log.New(io.Discard, "", 0))

		go func() { _ = d.Run(ctx) }()

		exhaustRun, _ := st.CreateRun(ctx, store.Run{
			ProjectID: proj.ID,
			Mode:      store.RunModeSolo,
			Label:     "always-429",
			Goal:      "Exhaust 429 retries",
		})
		ownedTask, _ := st.CreateTeamTask(ctx, store.TeamTask{
			RootRunID:  exhaustRun.ID,
			ProjectID:  proj.ID,
			Title:      "Task held by rate-limited worker",
			Status:     store.TaskInProgress,
			OwnerRunID: exhaustRun.ID,
			CreatedBy:  exhaustRun.ID,
		})
		d.Notify()

		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			got, _ := st.GetRun(ctx, exhaustRun.ID)
			if got.Status == store.RunFailed {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		gotExhaust, _ := st.GetRun(ctx, exhaustRun.ID)
		if gotExhaust.Status != store.RunFailed {
			t.Fatalf("expected always-429 to transition to RunFailed after exhausting retries, got %s", gotExhaust.Status)
		}
		pr.mu.Lock()
		exhaustCalls := pr.calls["always-429"]
		pr.mu.Unlock()
		if exhaustCalls != 3 {
			t.Fatalf("expected 1 initial + 2 warm retries = 3 total calls, got %d", exhaustCalls)
		}
		releasedTask, _ := st.GetTeamTask(ctx, ownedTask.ID)
		if releasedTask.Status != store.TaskOpen || releasedTask.OwnerRunID != "" {
			t.Fatalf("expected owned task released back to open after retry exhaustion, got %+v", releasedTask)
		}

		// Now test human CancelRun during a longer 429 cooldown window.
		dLong := New(st, pr, Config{
			PollInterval:         20 * time.Millisecond,
			MaxGlobal:            4,
			BurstLimit:           4,
			LaunchSpacing:        -1,
			RateLimitBaseBackoff: 160 * time.Millisecond,
			MaxRateLimitRetries:  3,
		}, log.New(io.Discard, "", 0))
		ctx2, cancel2 := context.WithCancel(context.Background())
		defer cancel2()
		cancel() // stop first daemon cleanly before running dLong on same store
		go func() { _ = dLong.Run(ctx2) }()

		coolRun, _ := st.CreateRun(ctx2, store.Run{
			ProjectID: proj.ID,
			Mode:      store.RunModeSolo,
			Label:     "cancel-in-cooldown",
			Goal:      "Cancel during 429 backoff",
		})
		dLong.Notify()

		// Wait until Attempt #1 hits 429 and suspends coolRun back to pending with backoff note.
		deadline = time.Now().Add(3 * time.Second)
		suspended := false
		for time.Now().Before(deadline) {
			got, _ := st.GetRun(ctx2, coolRun.ID)
			if got.Status == store.RunPending && strings.Contains(got.LastError, "429 rate-limited") {
				suspended = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !suspended {
			t.Fatal("expected cancel-in-cooldown to suspend into 429 cooldown pending state")
		}

		if err := dLong.CancelRun(ctx2, coolRun.ID); err != nil {
			t.Fatalf("CancelRun during cooldown failed: %v", err)
		}
		// Wait past the 160ms cooldown timer firing to ensure it never executes Attempt #2!
		time.Sleep(220 * time.Millisecond)

		gotCancelled, _ := st.GetRun(ctx2, coolRun.ID)
		pr.mu.Lock()
		coolCalls := pr.calls["cancel-in-cooldown"]
		pr.mu.Unlock()
		if gotCancelled.Status != store.RunCancelled || coolCalls != 1 {
			t.Fatalf("expected cancelled run never retried after cooldown (status=%s calls=%d)", gotCancelled.Status, coolCalls)
		}
	})

	// Part B: Real wall-clock burst launch pacing (BurstLimit=2 immediate, #3 & #4 staggered by 45ms).
	t.Run("burst_launch_wall_clock_pacing", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		st, err := store.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()

		proj, _ := st.UpsertProject(ctx, store.Project{
			Name:         "pace-proj",
			Path:         t.TempDir(),
			SandboxMode:  store.SandboxNone,
			MaxParallel:  6,
			MaxDepth:     2,
			MaxBudgetUSD: 20,
		})

		pr := &pacingAndExhaustRunner{calls: make(map[string]int)}
		d := New(st, pr, Config{
			PollInterval:  30 * time.Millisecond,
			MaxGlobal:     6,
			BurstLimit:    2,
			LaunchSpacing: 45 * time.Millisecond,
		}, log.New(io.Discard, "", 0))

		var ids []string
		for _, lbl := range []string{"pace-1", "pace-2", "pace-3", "pace-4"} {
			r, _ := st.CreateRun(ctx, store.Run{
				ProjectID: proj.ID,
				Mode:      store.RunModeSolo,
				Label:     lbl,
				Goal:      "Paced shard",
			})
			ids = append(ids, r.ID)
		}

		go func() { _ = d.Run(ctx) }()
		d.Notify()

		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			allDone := true
			for _, id := range ids {
				if r, _ := st.GetRun(ctx, id); r.Status != store.RunDone {
					allDone = false
					break
				}
			}
			if allDone {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}

		pr.mu.Lock()
		starts := append([]time.Time(nil), pr.startTimes...)
		pr.mu.Unlock()
		if len(starts) != 4 {
			t.Fatalf("expected 4 recorded start timestamps, got %d", len(starts))
		}
		slices.SortFunc(starts, func(a, b time.Time) int { return a.Compare(b) })

		gap3 := starts[2].Sub(starts[0])
		gap4 := starts[3].Sub(starts[0])
		if gap3 < 35*time.Millisecond || gap4 < 75*time.Millisecond {
			t.Fatalf("expected paced launch delays (#3 >= 35ms, #4 >= 75ms), got gap3=%s gap4=%s", gap3, gap4)
		}
	})
}

type standingChiefRunner struct {
	mu          sync.Mutex
	store       *store.Store
	chiefCalls  int
	workerCalls int
	inTurn1     chan struct{}
	releaseT1   chan struct{}
}

func (r *standingChiefRunner) Name() string { return "standing-chief" }

func (r *standingChiefRunner) Run(ctx context.Context, req runner.Request) (runner.Response, error) {
	if req.Run.Mode == store.RunModeChief {
		r.mu.Lock()
		r.chiefCalls++
		n := r.chiefCalls
		r.mu.Unlock()
		if n == 1 && r.inTurn1 != nil {
			close(r.inTurn1)
			select {
			case <-r.releaseT1:
			case <-ctx.Done():
				return runner.Response{}, ctx.Err()
			}
			return runner.Response{Output: "CHIEF_DIRECT_T1"}, nil
		}
		if n == 2 {
			// On Turn 2 (woken by busy human mailbox!), spawn a child sub-worker.
			_, _ = r.store.CreateRun(ctx, store.Run{
				ProjectID:   req.Project.ID,
				ParentRunID: req.Run.ID,
				Depth:       1,
				Mode:        store.RunModeSolo,
				Label:       "sub-worker",
				Goal:        "Handle delegated sub-mission",
			})
			return runner.Response{Output: "CHIEF_DELEGATED_T2"}, nil
		}
		return runner.Response{Output: "CHIEF_SYNTH_T3"}, nil
	}
	r.mu.Lock()
	r.workerCalls++
	r.mu.Unlock()
	return runner.Response{Output: "SUB_WORKER_DONE"}, nil
}

func TestStandingChiefPerennialIdleBusyMailboxWakeAndSubWorkerArchive(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:         "chief-live",
		Path:         t.TempDir(),
		SandboxMode:  store.SandboxNone,
		MaxParallel:  4,
		MaxDepth:     3,
		MaxBudgetUSD: 50,
	})
	if err != nil {
		t.Fatal(err)
	}

	scr := &standingChiefRunner{
		store:     st,
		inTurn1:   make(chan struct{}),
		releaseT1: make(chan struct{}),
	}
	d := New(st, scr, Config{
		PollInterval:  20 * time.Millisecond,
		MaxGlobal:     4,
		LaunchSpacing: -1,
	}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(ctx) }()

	chief, created, queued, err := st.DispatchToProjectChief(ctx, proj.ID, "Hello chief", "", "", store.SandboxNone, "")
	if err != nil || !created || queued {
		t.Fatalf("initial chief dispatch failed: %+v %v %v %v", chief, created, queued, err)
	}
	d.Notify()

	// Wait until Chief is mid-Turn 1, then send a second human message while Chief is busy!
	select {
	case <-scr.inTurn1:
	case <-time.After(3 * time.Second):
		t.Fatal("chief did not start Turn 1 in time")
	}
	_, _, queued2, err := st.DispatchToProjectChief(ctx, proj.ID, "Now delegate a sub-mission", "", "", store.SandboxNone, "")
	if err != nil || !queued2 {
		t.Fatalf("expected second message while busy queued to mailbox, got queued=%v err=%v", queued2, err)
	}
	close(scr.releaseT1)
	d.Notify()

	// Chief should execute:
	// - Turn 1 (direct) -> enters idle -> Pass 1 wakes Turn 2 from human mailbox -> spawns sub-worker -> enters idle
	// - sub-worker runs -> enters idle -> Pass 3 wakes Chief Turn 3 (team-quiesced) -> synthesizes
	// - Chief settles BACK to standing RunIdle (NOT RunDone!), while sub-worker is archived to RunDone!
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, _ := st.GetRun(ctx, chief.ID)
		peers, _ := st.ListTeamPeers(ctx, chief.ID)
		if c.Status == store.RunIdle && len(c.Turns) == 3 && len(peers) == 2 && peers[1].Status == store.RunDone {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	finalChief, _ := st.GetRun(ctx, chief.ID)
	peers, _ := st.ListTeamPeers(ctx, chief.ID)
	if finalChief.Status != store.RunIdle || len(finalChief.Turns) != 3 || finalChief.Output != "CHIEF_SYNTH_T3" {
		t.Fatalf("expected standing Chief back in RunIdle after 3 turns, got status=%s turns=%d out=%q", finalChief.Status, len(finalChief.Turns), finalChief.Output)
	}
	if len(peers) != 2 || peers[1].Status != store.RunDone {
		t.Fatalf("expected sub-worker archived to RunDone while Chief stays idle, got peers=%+v", peers)
	}
}

func TestAutopilotGitChangeSensorDailyBudgetBreakerAndChiefTarget(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	repoDir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		out, gerr := cmd.CombinedOutput()
		if gerr != nil {
			t.Fatalf("git %v failed: %v\n%s", args, gerr, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("config", "user.email", "auto@local")
	git("config", "user.name", "AutoTest")
	_ = os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("v1\n"), 0o644)
	git("add", ".")
	git("commit", "-m", "init v1")
	sha1 := git("rev-parse", "HEAD")

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:         "autopilot-proj",
		Path:         repoDir,
		SandboxMode:  store.SandboxNone,
		MaxParallel:  4,
		MaxDepth:     2,
		MaxBudgetUSD: 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	sc, err := st.CreateSchedule(ctx, store.Schedule{
		ProjectID:      proj.ID,
		Name:           "git-audit",
		Goal:           "Audit latest commit",
		IntervalSec:    60,
		TriggerMode:    store.TriggerGitChange,
		LastSeenSHA:    sha1,
		TargetMode:     store.RunModeChief,
		DailyBudgetUSD: 10.0,
		SandboxMode:    store.SandboxNone,
		Enabled:        true,
		NextRunAt:      time.Now().UTC().Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	d := New(st, runner.NewShellRunner(), Config{
		PollInterval:  50 * time.Millisecond,
		MaxGlobal:     4,
		LaunchSpacing: -1,
	}, log.New(io.Discard, "", 0))

	// 1. Unchanged HEAD -> 0-token skip: zero runs created!
	d.processDueSchedules(ctx)
	runs, _ := st.ListRuns(ctx, proj.ID, "", 10)
	if len(runs) != 0 {
		t.Fatalf("expected 0 runs when git HEAD unchanged, got %d", len(runs))
	}

	// 2. New commit lands -> wakes/creates workspace Standing Chief with git signal prefix & updates LastSeenSHA!
	_ = os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("v2\n"), 0o644)
	git("add", ".")
	git("commit", "-m", "feat v2")
	sha2 := git("rev-parse", "HEAD")
	_ = st.SetScheduleNextRun(ctx, sc.ID, time.Now().UTC().Add(-time.Minute))

	d.processDueSchedules(ctx)
	chief, err := st.GetProjectChief(ctx, proj.ID)
	if err != nil {
		t.Fatalf("expected git_change schedule to create standing Chief, err=%v", err)
	}
	if !strings.Contains(chief.Goal, "[Autopilot Git Signal:") || !strings.Contains(chief.Goal, sha2[:8]) {
		t.Fatalf("expected Chief goal to carry git signal SHA %s, got %q", sha2[:8], chief.Goal)
	}
	scAfter, _ := st.GetSchedule(ctx, sc.ID)
	if scAfter.LastSeenSHA != sha2 {
		t.Fatalf("expected LastSeenSHA updated to %s, got %s", sha2, scAfter.LastSeenSHA)
	}

	// 3. Daily budget circuit breaker: simulate $12.50 spent today (>= $10 DailyBudgetUSD), land commit #3 -> 0-token skip!
	_ = st.UpdateRunStatus(ctx, chief.ID, store.RunIdle, "", "", "v2 audited", "", 12.50, 50)
	_ = os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("v3\n"), 0o644)
	git("add", ".")
	git("commit", "-m", "feat v3")
	_ = st.SetScheduleNextRun(ctx, sc.ID, time.Now().UTC().Add(-time.Minute))

	d.processDueSchedules(ctx)
	chiefAfterBudget, _ := st.GetProjectChief(ctx, proj.ID)
	if chiefAfterBudget.Status != store.RunIdle || len(chiefAfterBudget.Turns) != 1 {
		t.Fatalf("expected daily budget breaker to block commit #3 dispatch, got status=%s turns=%d",
			chiefAfterBudget.Status, len(chiefAfterBudget.Turns))
	}
}

func TestP0P1MailboxWaveResetCappedTeammateNoLivelockAndConcurrentScheduleDispatch(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:         "p0p1-proj",
		Path:         t.TempDir(),
		SandboxMode:  store.SandboxNone,
		MaxParallel:  6,
		MaxDepth:     2,
		MaxBudgetUSD: 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	d := New(st, runner.NewShellRunner(), Config{
		PollInterval:  50 * time.Millisecond,
		MaxGlobal:     6,
		MaxTeamTurns:  3,
		LaunchSpacing: -1,
	}, log.New(io.Discard, "", 0))

	// P0-1 & P0-3: Single-member root Session Lead past maxTeamTurns (len=4 >= 3) sitting idle with
	// a queued human/schedule follow-up MUST wake on Pass 1 and reset wave actor (NOT swallow/close!).
	now := time.Now().UTC()
	root1, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeTeam,
		Label:     "long-lived-lead",
		Goal:      "Wave 1",
		Status:    store.RunIdle,
		Turns: []store.RunTurn{
			{Seq: 1, Prompt: "w1", CreatedBy: "human", CreatedAt: now},
			{Seq: 2, Prompt: "w1a", CreatedBy: "mailbox", CreatedAt: now},
			{Seq: 3, Prompt: "w1b", CreatedBy: "mailbox", CreatedAt: now},
			{Seq: 4, Prompt: "w2", CreatedBy: "human", CreatedAt: now},
			{Seq: 5, Prompt: "w2a", CreatedBy: "mailbox", CreatedAt: now},
			{Seq: 6, Prompt: "w2b", CreatedBy: "mailbox", CreatedAt: now}, // wave 2 at cap (turnsSince=3 == maxTeamTurns)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.PostMessage(ctx, store.Post{
		ProjectID: proj.ID,
		RootRunID: root1.ID,
		Channel:   "team:" + root1.ID,
		FromRun:   "schedule:sched_wave",
		ToRun:     root1.ID,
		Kind:      "message",
		Body:      "Wave 3 urgent schedule trigger",
	})
	if err != nil {
		t.Fatal(err)
	}

	d.processTeamEvents(ctx)
	got1, _ := st.GetRun(ctx, root1.ID)
	if got1.Status != store.RunPending || len(got1.Turns) != 7 || got1.Turns[6].CreatedBy != "schedule:sched_wave" {
		t.Fatalf("P0-1/P0-3 failed: expected capped idle Lead woken by schedule follow-up with wave-reset CreatedBy, got status=%s turns=%d lastActor=%q",
			got1.Status, len(got1.Turns), lastTurnActor(got1))
	}

	// P0-2: Root Lead has higher wave cap (prior=3 -> rootCap=6), while teammate T already hit
	// maxTeamTurns=3 and has unread mail -> WakeLeadQuiesced MUST NOT livelock; Lead must wake!
	root2, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeTeam,
		Label:     "multi-wave-lead",
		Goal:      "Wave 1",
		Status:    store.RunIdle,
		Turns: []store.RunTurn{
			{Seq: 1, Prompt: "w1", CreatedBy: "human", CreatedAt: now},
			{Seq: 2, Prompt: "w1a", CreatedBy: "mailbox", CreatedAt: now},
			{Seq: 3, Prompt: "w1b", CreatedBy: "team-quiesced", CreatedAt: now},
			{Seq: 4, Prompt: "w2", CreatedBy: "human", CreatedAt: now}, // rootCap = 3 + 3 = 6
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mate, err := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		ParentRunID: root2.ID,
		Depth:       1,
		Mode:        store.RunModeSolo,
		Label:       "capped-mate",
		Goal:        "Do work",
		Status:      store.RunIdle,
		Turns: []store.RunTurn{
			{Seq: 1, Prompt: "t1", CreatedBy: "human", CreatedAt: now},
			{Seq: 2, Prompt: "t2", CreatedBy: "mailbox", CreatedAt: now},
			{Seq: 3, Prompt: "t3", CreatedBy: "mailbox", CreatedAt: now}, // capped at maxTeamTurns=3
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Send unread wakeable message to already-capped teammate.
	_, _ = st.PostMessage(ctx, store.Post{
		ProjectID: proj.ID,
		RootRunID: root2.ID,
		Channel:   "team:" + root2.ID,
		FromRun:   root2.ID,
		ToRun:     mate.ID,
		Kind:      "message",
		Body:      "Late note after teammate hit turn cap",
	})

	d.processTeamEvents(ctx)
	got2, _ := st.GetRun(ctx, root2.ID)
	if got2.Status != store.RunPending || lastTurnActor(got2) != "team-quiesced" {
		t.Fatalf("P0-2 livelock detected: expected Lead woken via team-quiesced despite capped teammate unread mail, got status=%s lastActor=%q",
			got2.Status, lastTurnActor(got2))
	}

	// P1-1 & P1-2: 8 concurrent DispatchToScheduleLead calls MUST create EXACTLY ONE dedicated root
	// and queue the remaining 7 triggers into its mailbox atomically under -race!
	sc, err := st.CreateSchedule(ctx, store.Schedule{
		ProjectID:   proj.ID,
		Name:        "race-autopilot",
		Goal:        "Concurrent trigger check",
		IntervalSec: 300,
		TargetMode:  store.RunModeTeam,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	var (
		wg         sync.WaitGroup
		createdCnt atomic.Int32
		queuedCnt  atomic.Int32
		errCnt     atomic.Int32
		rootIDs    sync.Map
	)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r, created, queued, derr := st.DispatchToScheduleLead(ctx, sc, "trigger")
			if derr != nil {
				errCnt.Add(1)
				return
			}
			rootIDs.Store(r.ID, true)
			if created {
				createdCnt.Add(1)
			}
			if queued {
				queuedCnt.Add(1)
			}
		}(i)
	}
	wg.Wait()

	var uniqueRoots int
	rootIDs.Range(func(_, _ any) bool { uniqueRoots++; return true })
	if errCnt.Load() != 0 || createdCnt.Load() != 1 || queuedCnt.Load() != 7 || uniqueRoots != 1 {
		t.Fatalf("P1 concurrent DispatchToScheduleLead race: errs=%d created=%d queued=%d uniqueRoots=%d",
			errCnt.Load(), createdCnt.Load(), queuedCnt.Load(), uniqueRoots)
	}

	// Second-order linearizability:
	// 1. FinalizeRootIfNoUnreadMail refuses to mark done when a concurrent human/schedule post is unread
	//    (transitions to RunIdle instead so Pass 1 wakes it), and closes cleanly when no unread mail exists.
	linRoot, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeTeam,
		Label:     "linear-root",
		Goal:      "Race close vs enqueue",
		Status:    store.RunRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, queuedLin, err := st.SteerOrQueueRun(ctx, linRoot.ID, "human", "Concurrent follow-up right before close")
	if err != nil || !queuedLin {
		t.Fatalf("expected queuedLin=true while running, got %v err=%v", queuedLin, err)
	}
	closedLin, err := st.FinalizeRootIfNoUnreadMail(ctx, linRoot.ID, "", "", "Turn 1 done", 50, true, false)
	if err != nil || closedLin {
		t.Fatalf("FinalizeRootIfNoUnreadMail must NOT close while unread mail exists, got closed=%v err=%v", closedLin, err)
	}
	afterLin, _ := st.GetRun(ctx, linRoot.ID)
	if afterLin.Status != store.RunIdle {
		t.Fatalf("expected root kept in RunIdle when unread mail blocked close, got %s", afterLin.Status)
	}

	// 2. CloseTeamIfNoUnreadMail also refuses to close idle root while unread human mail exists.
	_, didClose, err := st.CloseTeamIfNoUnreadMail(ctx, linRoot.ID, true)
	if err != nil || didClose {
		t.Fatalf("CloseTeamIfNoUnreadMail must NOT close idle root with unread human mail, got didClose=%v err=%v", didClose, err)
	}

	// 3. WakeLeadQuiesced preserves human/schedule wave-reset CreatedBy inside its own write transaction.
	wokenQ, err := st.WakeLeadQuiesced(ctx, linRoot.ID, 3, 90, func(unread []store.Post) string { return "combined" })
	if err != nil || lastTurnActor(wokenQ) != "human" {
		t.Fatalf("expected WakeLeadQuiesced to preserve human wave-reset actor, got actor=%q err=%v", lastTurnActor(wokenQ), err)
	}

	// 4. Once all mail is delivered, FinalizeRootIfNoUnreadMail closes cleanly to RunDone!
	closedNow, err := st.FinalizeRootIfNoUnreadMail(ctx, linRoot.ID, "", "", "Turn 2 done", 40, true, false)
	if err != nil || !closedNow {
		t.Fatalf("expected FinalizeRootIfNoUnreadMail to close once mail delivered, got closed=%v err=%v", closedNow, err)
	}
	doneLin, _ := st.GetRun(ctx, linRoot.ID)
	if doneLin.Status != store.RunDone {
		t.Fatalf("expected RunDone after clean finalize, got %s", doneLin.Status)
	}
}

type leaderlessSwarmRunner struct {
	st             *store.Store
	gatewayCalls   atomic.Int32
	workerCalls    atomic.Int32
	lastGatewayReq atomic.Value
}

func (r *leaderlessSwarmRunner) Name() string { return "leaderless-swarm" }

func (r *leaderlessSwarmRunner) Run(ctx context.Context, req runner.Request) (runner.Response, error) {
	if req.Run.Depth == 0 {
		r.gatewayCalls.Add(1)
		r.lastGatewayReq.Store(req)
		return runner.Response{Output: "synthesized final answer from swarm evidence", CostUSD: 0.02, Duration: 5 * time.Millisecond}, nil
	}
	r.workerCalls.Add(1)
	rootID := req.RootRunID
	claimed, err := r.st.ClaimTeamTask(ctx, rootID, req.Run.ID, "")
	if err != nil || claimed == nil {
		return runner.Response{Output: "no remaining tasks; yielding idle"}, nil
	}
	_, _ = r.st.CompleteTeamTask(ctx, claimed.ID, store.TaskDone, "verified by "+req.Run.Label)
	return runner.Response{
		Output:   "completed " + claimed.Title,
		CostUSD:  0.05,
		Duration: 5 * time.Millisecond,
	}, nil
}

func TestLeaderlessPeerSwarmSelfClaimGatewaySynthesisAndReadOnlyFollowUp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:         "swarm-proj",
		Path:         t.TempDir(),
		SandboxMode:  store.SandboxNone,
		MaxParallel:  6,
		MaxDepth:     2,
		MaxBudgetUSD: 50,
	})
	if err != nil {
		t.Fatal(err)
	}

	root, workers, tasks, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "- Fix parser edge case\n- Fix lexer unicode\n- Fix codegen spill\n- Fix linker reloc",
		Workers:     3,
		SandboxMode: store.SandboxNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	if root.Mode != store.RunModeSwarm || root.Status != store.RunIdle || len(workers) != 3 || len(tasks) != 4 {
		t.Fatalf("unexpected CreateSwarm result: root=%s(%s) workers=%d tasks=%d", root.Mode, root.Status, len(workers), len(tasks))
	}

	sr := &leaderlessSwarmRunner{st: st}
	d := New(st, sr, Config{
		PollInterval:  20 * time.Millisecond,
		MaxGlobal:     6,
		LaunchSpacing: -1,
	}, log.New(io.Discard, "", 0))
	go func() { _ = d.Run(ctx) }()
	d.Notify()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := st.GetRun(ctx, root.ID)
		if got.Status == store.RunDone {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	finalRoot, _ := st.GetRun(ctx, root.ID)
	if finalRoot.Status != store.RunDone {
		t.Fatalf("expected swarm root auto-closed to RunDone, got %s", finalRoot.Status)
	}
	if sr.gatewayCalls.Load() != 1 {
		t.Fatalf("expected exactly ONE gateway quiescence synthesis call, got %d", sr.gatewayCalls.Load())
	}
	if finalRoot.Output != "synthesized final answer from swarm evidence" {
		t.Fatalf("expected gateway structured synthesis output, got:\n%s", finalRoot.Output)
	}
	if req, ok := sr.lastGatewayReq.Load().(runner.Request); !ok || req.Run.ID != root.ID || !req.SwarmHasWorkers {
		t.Fatalf("expected synthesis turn request with SwarmHasWorkers=true, got %+v", sr.lastGatewayReq.Load())
	}

	// Default follow-up steer on a finished swarm wakes ONLY the Gateway (no new task/broadcast, workers stay done).
	beforeWorkers := sr.workerCalls.Load()
	if _, queued, err := st.SteerOrQueueRun(ctx, root.ID, "human", "what shipped?"); err != nil || queued {
		t.Fatalf("swarm follow-up Gateway steer failed: queued=%v err=%v", queued, err)
	}
	d.Notify()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := st.GetRun(ctx, root.ID)
		if got.Status == store.RunDone && sr.gatewayCalls.Load() >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	afterFollowUp, _ := st.GetRun(ctx, root.ID)
	_, _, doneAfter, _ := st.CountTeamTasksByStatus(ctx, root.ID)
	if afterFollowUp.Status != store.RunDone || doneAfter != 4 {
		t.Fatalf("expected read-only follow-up to return done with 4 tasks, got status=%s done=%d", afterFollowUp.Status, doneAfter)
	}
	if sr.workerCalls.Load() != beforeWorkers {
		t.Fatalf("read-only Gateway follow-up must not wake workers: workerCalls %d -> %d", beforeWorkers, sr.workerCalls.Load())
	}
	if len(afterFollowUp.Turns) != 3 {
		t.Fatalf("expected gateway initial + synthesis + follow-up turns, got %d", len(afterFollowUp.Turns))
	}
}

func TestSwarmBoundaryClampingNumberedTasksCapExhaustionAndAutopilotTrigger(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	proj, err := st.UpsertProject(ctx, store.Project{
		Name:         "swarm-edge",
		Path:         t.TempDir(),
		SandboxMode:  store.SandboxNone,
		MaxParallel:  6,
		MaxDepth:     2,
		MaxBudgetUSD: 50,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Validation & dispatch modes: Workers=0 -> pending Swarm Gateway with 0 workers;
	//    explicit N clamps to 2..16 with numbered-task extraction & dedup.
	if _, _, _, err := st.CreateSwarm(ctx, store.SwarmRequest{ProjectID: proj.ID}); err == nil {
		t.Fatal("expected CreateSwarm with empty goal & tasks to fail")
	}
	autoRoot, wAuto, tAuto, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID: proj.ID,
		Workers:   0,
		Goal:      "Audit the codebase",
	})
	if err != nil || autoRoot.Status != store.RunPending || autoRoot.Mode != store.RunModeSwarm || len(wAuto) != 0 || len(tAuto) != 0 {
		t.Fatalf("expected Workers=0 auto gateway pending with 0 workers/tasks, got root=%s(%s) w=%d t=%d err=%v", autoRoot.Mode, autoRoot.Status, len(wAuto), len(tAuto), err)
	}
	_, wNumbered, tNumbered, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID: proj.ID,
		Workers:   3,
		Goal:      "1. Audit A\n2. Audit B\n3) Audit C\n4) Audit A",
	})
	if err != nil || len(wNumbered) != 3 || len(tNumbered) != 3 {
		t.Fatalf("expected explicit 3 workers & 3 deduplicated numbered tasks, got w=%d t=%d err=%v", len(wNumbered), len(tNumbered), err)
	}
	_, wMin, _, err := st.CreateSwarm(ctx, store.SwarmRequest{ProjectID: proj.ID, Workers: 1, Goal: "Min clamp"})
	if err != nil || len(wMin) != 2 {
		t.Fatalf("expected Workers=1 clamped to 2, got %d err=%v", len(wMin), err)
	}
	_, wMax, _, err := st.CreateSwarm(ctx, store.SwarmRequest{ProjectID: proj.ID, Workers: 99, Goal: "Max clamp"})
	if err != nil || len(wMax) != 16 {
		t.Fatalf("expected Workers=99 clamped to 16, got %d err=%v", len(wMax), err)
	}

	// 2. Cap exhaustion: if all swarm workers hit maxTeamTurns while an open task remains,
	//    Pass 3 MUST fail explicitly instead of silently closing leftover open tasks!
	capRoot, capWorkers, _, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID: proj.ID,
		Workers:   2,
		Tasks:     []string{"Unfinished leftover task"},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, w := range capWorkers {
		// Simulate worker having reached maxTeamTurns=2 and settled to idle.
		_ = st.UpdateRunStatus(ctx, w.ID, store.RunIdle, "", "", "did turn 1", "", 0.01, 10)
		_, _ = st.SteerRunByActor(ctx, w.ID, "task-board", "turn 2")
		_ = st.UpdateRunStatus(ctx, w.ID, store.RunIdle, "", "", "did turn 2", "", 0.01, 10)
	}
	d := New(st, runner.NewShellRunner(), Config{PollInterval: 50 * time.Millisecond, MaxGlobal: 4, MaxTeamTurns: 2, LaunchSpacing: -1}, log.New(io.Discard, "", 0))
	d.processTeamEvents(ctx)
	closedCap, _ := st.GetRun(ctx, capRoot.ID)
	if closedCap.Status != store.RunFailed || !strings.Contains(closedCap.LastError, "open task") {
		t.Fatalf("expected capped swarm failed explicitly with leftover open tasks, got status=%s err=%q", closedCap.Status, closedCap.LastError)
	}
	tasksLeft, _ := st.ListTeamTasks(ctx, capRoot.ID)
	if len(tasksLeft) != 1 || tasksLeft[0].Status != store.TaskOpen {
		t.Fatalf("leftover open task must stay open, got %+v", tasksLeft)
	}

	// 3. Daemon processDueSchedules with TargetMode=RunModeSwarm creates auto Swarm Gateway root (Workers=0)!
	sc, err := st.CreateSchedule(ctx, store.Schedule{
		ProjectID:   proj.ID,
		Name:        "timer-swarm",
		Goal:        "- Check A\n- Check B",
		IntervalSec: 60,
		TriggerMode: store.TriggerTimer,
		TargetMode:  store.RunModeSwarm,
		SandboxMode: store.SandboxNone,
		Enabled:     true,
		NextRunAt:   now.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	d.processDueSchedules(ctx)
	allRuns, _ := st.ListRuns(ctx, proj.ID, "", 50)
	var foundSchedSwarm *store.Run
	for i := range allRuns {
		if allRuns[i].Depth == 0 && allRuns[i].Mode == store.RunModeSwarm && allRuns[i].CreatedBy == "schedule:"+sc.ID {
			foundSchedSwarm = &allRuns[i]
			break
		}
	}
	if foundSchedSwarm == nil || foundSchedSwarm.Status != store.RunPending {
		t.Fatalf("expected processDueSchedules to spawn auto Swarm Gateway root (pending), got %+v", foundSchedSwarm)
	}
	schedPeers, _ := st.ListTeamPeers(ctx, foundSchedSwarm.ID)
	if len(schedPeers) != 1 {
		t.Fatalf("expected 1 auto Swarm Gateway root (deferred worker launch), got %d", len(schedPeers))
	}
}
