package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/exposir/agent-ensemble/internal/guard"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
	"github.com/exposir/agent-ensemble/internal/verifier"
)

type Event struct {
	Type      string    `json:"type"`
	ProjectID string    `json:"project_id,omitempty"`
	RefID     string    `json:"ref_id,omitempty"`
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
}

type Broker struct {
	mu   sync.RWMutex
	subs map[chan Event]struct{}
}

func NewBroker() *Broker {
	return &Broker{subs: make(map[chan Event]struct{})}
}

func (b *Broker) Subscribe() chan Event {
	ch := make(chan Event, 32)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

func (b *Broker) Unsubscribe(ch chan Event) {
	b.mu.Lock()
	delete(b.subs, ch)
	b.mu.Unlock()
	close(ch)
}

func (b *Broker) Publish(ev Event) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

type Config struct {
	PollInterval    time.Duration
	MaxGlobal       int
	EnforceTeamGate bool
}

// Daemon is the thin outer host loop:
// - Triggers due schedules
// - Claims ready runs up to concurrency slots
// - Enforces outer walls (budget, sandbox, protected paths, optional verify_cmd)
// - Never micromanages how an agent solves its goal inside the sandbox.
type Daemon struct {
	store  *store.Store
	runner runner.Runner
	broker *Broker
	cfg    Config
	sem    chan struct{}
	wg     sync.WaitGroup
	logger *log.Logger

	mu     sync.Mutex
	active map[string]context.CancelFunc
}

func New(st *store.Store, r runner.Runner, cfg Config, logger *log.Logger) *Daemon {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 1 * time.Second
	}
	if cfg.MaxGlobal <= 0 {
		cfg.MaxGlobal = 24
	}
	if logger == nil {
		logger = log.Default()
	}
	return &Daemon{
		store:  st,
		runner: r,
		broker: NewBroker(),
		cfg:    cfg,
		sem:    make(chan struct{}, cfg.MaxGlobal),
		logger: logger,
		active: make(map[string]context.CancelFunc),
	}
}

func (d *Daemon) Broker() *Broker { return d.broker }

// CancelRun marks a run cancelled in SQLite and immediately cancels its live worker context if running.
func (d *Daemon) CancelRun(ctx context.Context, runID string) error {
	r, err := d.store.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	if !r.Status.IsTerminal() {
		if err := d.store.UpdateRunStatus(ctx, runID, store.RunCancelled, "", "", "", "cancelled by human", 0, 0); err != nil {
			return err
		}
	}
	d.mu.Lock()
	cancelFn := d.active[runID]
	d.mu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
	d.broker.Publish(Event{
		Type:      "run.cancelled",
		ProjectID: r.ProjectID,
		RefID:     runID,
		Message:   "Cancelled " + runID,
	})
	return nil
}

func (d *Daemon) registerActive(runID string, cancel context.CancelFunc) {
	d.mu.Lock()
	d.active[runID] = cancel
	d.mu.Unlock()
}

func (d *Daemon) unregisterActive(runID string) {
	d.mu.Lock()
	delete(d.active, runID)
	d.mu.Unlock()
}

func (d *Daemon) syncExternalCancels(ctx context.Context) {
	d.mu.Lock()
	if len(d.active) == 0 {
		d.mu.Unlock()
		return
	}
	entries := make(map[string]context.CancelFunc, len(d.active))
	for id, fn := range d.active {
		entries[id] = fn
	}
	d.mu.Unlock()

	for id, fn := range entries {
		if r, err := d.store.GetRun(ctx, id); err == nil && r.Status == store.RunCancelled {
			fn()
		}
	}
}

func (d *Daemon) Run(ctx context.Context) error {
	if recovered, err := d.store.RecoverInterruptedRuns(ctx); err == nil && recovered > 0 {
		d.logger.Printf("[ensemble-daemon] self-healed %d interrupted run(s) back to pending", recovered)
	}
	d.logger.Printf("[ensemble-daemon] started (runner=%s, max_global=%d, poll=%s)", d.runner.Name(), d.cfg.MaxGlobal, d.cfg.PollInterval)
	d.broker.Publish(Event{Type: "daemon.started", Message: "Host loop started"})

	ticker := time.NewTicker(d.cfg.PollInterval)
	defer ticker.Stop()

	d.Tick(ctx)
	for {
		select {
		case <-ctx.Done():
			d.logger.Printf("[ensemble-daemon] draining active runs...")
			d.wg.Wait()
			return nil
		case <-ticker.C:
			d.Tick(ctx)
		}
	}
}

func (d *Daemon) Tick(ctx context.Context) {
	d.syncExternalCancels(ctx)
	d.processDueSchedules(ctx)
	d.dispatchPendingRuns(ctx)
}

func (d *Daemon) WaitIdle() { d.wg.Wait() }

func (d *Daemon) processDueSchedules(ctx context.Context) {
	due, err := d.store.PopDueSchedules(ctx, time.Now().UTC())
	if err != nil {
		d.logger.Printf("[schedule] query error: %v", err)
		return
	}
	for _, sc := range due {
		r, err := d.store.CreateRun(ctx, store.Run{
			ProjectID:   sc.ProjectID,
			Label:       "schedule:" + sc.Name,
			Goal:        sc.Goal,
			SandboxMode: sc.SandboxMode,
			VerifyCmd:   sc.VerifyCmd,
			Priority:    40,
			CreatedBy:   "schedule:" + sc.ID,
		})
		if err != nil {
			continue
		}
		d.broker.Publish(Event{
			Type:      "schedule.triggered",
			ProjectID: sc.ProjectID,
			RefID:     r.ID,
			Message:   fmt.Sprintf("Schedule %q queued %s", sc.Name, r.ID),
		})
	}
}

func (d *Daemon) dispatchPendingRuns(ctx context.Context) {
	for {
		select {
		case d.sem <- struct{}{}:
		default:
			return
		}

		workerID := store.NewID("slot")
		run, err := d.store.ClaimNextRun(ctx, workerID)
		if err != nil {
			<-d.sem
			d.logger.Printf("[claim] error: %v", err)
			return
		}
		if run == nil {
			<-d.sem
			return
		}

		d.wg.Add(1)
		go func(r store.Run) {
			defer d.wg.Done()
			defer func() { <-d.sem }()
			d.executeRun(ctx, r)
		}(*run)
	}
}

func (d *Daemon) executeRun(ctx context.Context, run store.Run) {
	proj, err := d.store.GetProject(ctx, run.ProjectID)
	if err != nil {
		_ = d.store.UpdateRunStatus(ctx, run.ID, store.RunFailed, "", "", "", "project not found: "+err.Error(), 0, 0)
		return
	}

	policy := guard.Policy{
		HomeDir:        d.store.HomeDir(),
		ProtectedPaths: proj.ProtectedPaths,
		MaxDepth:       proj.MaxDepth,
		MaxBudgetUSD:   proj.MaxBudgetUSD,
	}

	// Hard outer wall 1: budget ceiling.
	if err := policy.CheckBudget(proj.BudgetUsedUSD); err != nil {
		_ = d.store.UpdateRunStatus(ctx, run.ID, store.RunFailed, "", "", "", err.Error(), 0, 0)
		_, _ = d.store.CreateApproval(ctx, store.Approval{
			ProjectID:   proj.ID,
			RunID:       run.ID,
			Category:    "budget_limit",
			Title:       fmt.Sprintf("Budget ceiling reached for %s ($%.2f)", proj.Name, proj.MaxBudgetUSD),
			Context:     fmt.Sprintf("Run %s paused before launch: %v", run.ID, err),
			Options:     []string{"A (Recommended): Keep paused and review spend", "B: Increase project max_budget"},
			Recommended: "A",
		})
		d.broker.Publish(Event{Type: "approval.created", ProjectID: proj.ID, RefID: run.ID, Message: err.Error()})
		return
	}

	// Hard outer wall 2: depth limit.
	if err := policy.CheckDepth(run.Depth); err != nil {
		_ = d.store.UpdateRunStatus(ctx, run.ID, store.RunFailed, "", "", "", err.Error(), 0, 0)
		return
	}

	mode := run.SandboxMode
	if mode == "" {
		mode = proj.SandboxMode
	}
	basePath := proj.Path
	if run.WorktreePath != "" && (mode == store.SandboxReadonly || mode == store.SandboxNone) {
		basePath = run.WorktreePath
	}
	lease, err := sandbox.Prepare(ctx, d.store.HomeDir(), basePath, run.ID, mode)
	if err != nil {
		_ = d.store.UpdateRunStatus(ctx, run.ID, store.RunFailed, "", "", "", "sandbox prepare failed: "+err.Error(), 0, 0)
		return
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	d.registerActive(run.ID, cancelRun)
	defer func() {
		d.unregisterActive(run.ID)
		cancelRun()
	}()

	// Refresh run from DB in case it was cancelled just before launch.
	if latest, err := d.store.GetRun(ctx, run.ID); err == nil && latest.Status == store.RunCancelled {
		return
	}

	_ = d.store.UpdateRunStatus(ctx, run.ID, store.RunRunning, lease.WorkDir, lease.BranchName, "", "", 0, 0)
	d.broker.Publish(Event{
		Type:      "run.running",
		ProjectID: proj.ID,
		RefID:     run.ID,
		Message:   fmt.Sprintf("Started %s (%s) in %s", run.ID, d.runner.Name(), lease.WorkDir),
	})

	meter, _ := d.store.GetMeter(ctx, proj.ID, run.ID)
	resp, runErr := d.runner.Run(runCtx, runner.Request{
		HomeDir: d.store.HomeDir(),
		Project: proj,
		Run:     run,
		WorkDir: lease.WorkDir,
		Meter:   meter,
	})
	_ = d.store.AddProjectSpend(ctx, proj.ID, resp.CostUSD)

	if runCtx.Err() != nil {
		if latest, err := d.store.GetRun(ctx, run.ID); err == nil && latest.Status == store.RunCancelled {
			_ = d.store.UpdateRunMetrics(ctx, run.ID, store.RunCancelled, lease.WorkDir, lease.BranchName, resp.Output, latest.LastError, resp.CostUSD, resp.InputTokens, resp.OutputTokens, resp.Duration.Milliseconds())
			return
		}
	}

	if runErr != nil {
		_ = d.store.UpdateRunMetrics(ctx, run.ID, store.RunFailed, lease.WorkDir, lease.BranchName, resp.Output, runErr.Error(), resp.CostUSD, resp.InputTokens, resp.OutputTokens, resp.Duration.Milliseconds())
		d.broker.Publish(Event{Type: "run.failed", ProjectID: proj.ID, RefID: run.ID, Message: runErr.Error()})
		return
	}

	// Hard outer wall 3: out-of-band protected-path check + optional deterministic verify_cmd.
	_ = d.store.UpdateRunMetrics(ctx, run.ID, store.RunVerifying, lease.WorkDir, lease.BranchName, resp.Output, "", resp.CostUSD, resp.InputTokens, resp.OutputTokens, resp.Duration.Milliseconds())
	vres := verifier.Run(runCtx, lease, policy, run.VerifyCmd)
	if !vres.Passed {
		_ = d.store.UpdateRunStatus(ctx, run.ID, store.RunFailed, lease.WorkDir, lease.BranchName, resp.Output, vres.Output, 0, resp.Duration.Milliseconds())
		if len(vres.ProtectedViolation) > 0 {
			_, _ = d.store.CreateApproval(ctx, store.Approval{
				ProjectID:   proj.ID,
				RunID:       run.ID,
				Category:    "protected_path",
				Title:       fmt.Sprintf("Protected path modified in %s", run.ID),
				Context:     vres.Output,
				Options:     []string{"A (Recommended): Reject and discard worktree", "B: Inspect changes manually"},
				Recommended: "A",
			})
			d.broker.Publish(Event{Type: "approval.created", ProjectID: proj.ID, RefID: run.ID, Message: vres.Output})
		} else {
			d.broker.Publish(Event{Type: "run.failed", ProjectID: proj.ID, RefID: run.ID, Message: "verify failed: " + vres.Output})
		}
		return
	}

	// Team convergence gate: ensure autonomous TEAM runs actually spawn >=2 teammates
	// and record an explicit autonomous decision (`decide-team`) before closing.
	if d.shouldEnforceTeamGate(run) {
		children := d.store.CountChildRuns(ctx, run.ID)
		hasDecision := d.store.HasDecisionPost(ctx, run.ID)
		if children < 2 || !hasDecision {
			gateMsg := fmt.Sprintf("[team-gate] This run is in autonomous TEAM mode (spawned_teammates=%d, decision_recorded=%v). Before finishing: (1) ensure at least 2 distinct teammates have investigated/challenged competing angles via `ensemble spawn` and `ensemble ask-peer`, and (2) record the final autonomous decision via `ensemble decide-team --chosen \"...\" --rejected \"...\" --ref \"...\"` without asking the human.", children, hasDecision)
			_ = d.store.UpdateRunStatus(ctx, run.ID, store.RunDone, lease.WorkDir, lease.BranchName, resp.Output, "", 0, resp.Duration.Milliseconds())
			if _, err := d.store.SteerRunByActor(ctx, run.ID, "team-gate", gateMsg, true); err == nil {
				d.broker.Publish(Event{
					Type:      "run.created",
					ProjectID: proj.ID,
					RefID:     run.ID,
					Message:   "Team convergence gate triggered warm follow-up on " + run.ID,
				})
				return
			}
		}
	}

	// Record spawned child teammate's initial findings on the team debate stream automatically
	// so the multi-agent discussion timeline captures Round-1 hypotheses even if the child only wrote to stdout.
	if run.Depth > 0 && resp.Output != "" {
		rootID := d.store.ResolveRootRunID(ctx, run.ID)
		fromName := run.ID
		if run.Label != "" {
			fromName = fmt.Sprintf("%s(%s)", run.Label, run.ID)
		}
		existing, _ := d.store.ListTeamPosts(ctx, rootID)
		alreadyPosted := false
		for _, p := range existing {
			if p.FromRun == fromName || p.FromRun == run.ID {
				alreadyPosted = true
				break
			}
		}
		if !alreadyPosted {
			_, _ = d.store.PostMessage(ctx, store.Post{
				ProjectID: proj.ID,
				RootRunID: rootID,
				Channel:   "team:" + rootID,
				FromRun:   fromName,
				Kind:      "hypothesis",
				Tag:       "hypothesis",
				Body:      resp.Output,
			})
		}
	}

	_ = d.store.UpdateRunStatus(ctx, run.ID, store.RunDone, lease.WorkDir, lease.BranchName, resp.Output, "", 0, resp.Duration.Milliseconds())
	d.broker.Publish(Event{
		Type:      "run.done",
		ProjectID: proj.ID,
		RefID:     run.ID,
		Message:   fmt.Sprintf("Completed %s in %s", run.ID, resp.Duration.Round(time.Millisecond)),
	})
}

func (d *Daemon) shouldEnforceTeamGate(run store.Run) bool {
	if run.Depth != 0 || run.Mode != store.RunModeTeam || run.AutoSteered >= 1 {
		return false
	}
	if d.cfg.EnforceTeamGate {
		return true
	}
	name := d.runner.Name()
	return name == "peer" || name == "claude"
}

func MarshalEventSSE(ev Event) string {
	b, _ := json.Marshal(ev)
	return fmt.Sprintf("event: %s\ndata: %s\n\n", ev.Type, string(b))
}
