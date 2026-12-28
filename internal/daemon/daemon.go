// [INPUT]: 依赖 internal/store、internal/runner、internal/sandbox、internal/guard、internal/verifier 与 Unix Domain Socket
// [OUTPUT]: 导出 Daemon、Config、Event、NotifyDaemonSocket 与守护进程主事件循环 Run
// [POS]: internal/daemon 的零轮询事件驱动调度核心，统筹任务抢占、沙盒建立、验收回滚、Auto 安全裁决、Claude Session ID 落库与 SSE 广播
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package daemon

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/exposir/agent-ensemble/internal/guard"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
	"github.com/exposir/agent-ensemble/internal/verifier"
)

type Event struct {
	ID        uint64          `json:"-"`
	Type      string          `json:"type"`
	ProjectID string          `json:"project_id,omitempty"`
	RefID     string          `json:"ref_id,omitempty"`
	Message   string          `json:"message"`
	Timestamp time.Time       `json:"timestamp"`
	Run       *store.Run      `json:"run,omitempty"`
	Post      *store.Post     `json:"post,omitempty"`
	Task      *store.TeamTask `json:"task,omitempty"`
	Approval  *store.Approval `json:"approval,omitempty"`
	Project   *store.Project  `json:"project,omitempty"`
	Headline  string          `json:"headline,omitempty"`
}

type Config struct {
	PollInterval              time.Duration
	MaxGlobal                 int
	MaxTeamTurns              int
	BurstLimit                int
	LaunchSpacing             time.Duration
	RateLimitBaseBackoff      time.Duration
	RateLimitRecoveryInterval time.Duration
	MaxRateLimitRetries       int
}

// Daemon is the thin outer host loop:
// - Triggers due schedules
// - Claims ready runs up to concurrency slots (with AIMD 429 congestion control & paced burst launch)
// - Enforces outer walls (budget, sandbox, protected paths, optional verify_cmd)
// - Never micromanages how an agent solves its goal inside the sandbox.
type Daemon struct {
	store   *store.Store
	runner  runner.Runner
	broker  *Broker
	cfg     Config
	sem     chan struct{}
	wakeCh  chan struct{}
	tickMu  sync.Mutex
	wg      sync.WaitGroup
	logger  *log.Logger
	tails   *LiveTailTracker
	limiter *aimdLimiter

	mu               sync.Mutex
	active           map[string]context.CancelFunc
	leadClosePending map[string]bool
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
	var homeDir string
	if st != nil {
		homeDir = st.HomeDir()
	}
	return &Daemon{
		store:   st,
		runner:  r,
		broker:  NewBroker(),
		cfg:     cfg,
		sem:     make(chan struct{}, cfg.MaxGlobal),
		wakeCh:  make(chan struct{}, 1),
		logger:  logger,
		tails:   newLiveTailTracker(homeDir),
		limiter: newAIMDLimiter(cfg),
		active:           make(map[string]context.CancelFunc),
		leadClosePending: make(map[string]bool),
	}
}

func (d *Daemon) Broker() *Broker { return d.broker }

// Notify wakes the event-driven scheduler loop immediately (<50µs) without waiting for PollInterval.
func (d *Daemon) Notify() {
	select {
	case d.wakeCh <- struct{}{}:
	default:
	}
}

// LiveHeadlinesSnapshot returns currently cached incremental live tool headlines for active runs.
func (d *Daemon) LiveHeadlinesSnapshot() map[string]string {
	d.mu.Lock()
	ids := make([]string, 0, len(d.active))
	for id := range d.active {
		ids = append(ids, id)
	}
	d.mu.Unlock()
	out := make(map[string]string, len(ids))
	for _, id := range ids {
		if hl := d.tails.Headline(id); hl != "" {
			out[id] = hl
		}
	}
	return out
}

func (d *Daemon) publishRunEvent(ctx context.Context, typ, projectID, runID, msg string) {
	ev := Event{
		Type:      typ,
		ProjectID: projectID,
		RefID:     runID,
		Message:   msg,
	}
	if r, err := d.store.GetRun(ctx, runID); err == nil {
		slim := store.CompactRunForOverview(r)
		ev.Run = &slim
		if ev.ProjectID == "" {
			ev.ProjectID = r.ProjectID
		}
	}
	d.broker.Publish(ev)
}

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
	_, _ = d.store.ReleaseOwnerTasks(ctx, runID)
	d.mu.Lock()
	cancelFn := d.active[runID]
	d.mu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
	// If cancelling a team root, also cancel any non-terminal teammates so idle peers don't linger.
	if r.Depth == 0 {
		if peers, err := d.store.ListTeamPeers(ctx, runID); err == nil {
			for _, p := range peers {
				if p.ID == runID || p.Status.IsTerminal() {
					continue
				}
				_ = d.store.UpdateRunStatus(ctx, p.ID, store.RunCancelled, "", "", "", "parent team cancelled", 0, 0)
				_, _ = d.store.ReleaseOwnerTasks(ctx, p.ID)
				d.mu.Lock()
				childCancel := d.active[p.ID]
				d.mu.Unlock()
				if childCancel != nil {
					childCancel()
				}
			}
		}
	}
	d.publishRunEvent(ctx, "run.cancelled", r.ProjectID, runID, "Cancelled "+runID)
	d.Notify()
	return nil
}

// CloseTeam resolves the root team ID for runID, marks all non-terminal members done,
// releases stranded in-progress tasks, cancels any in-flight subprocesses cleanly, and
// auto-cleans an untouched zero-diff shared worktree.
func (d *Daemon) CloseTeam(ctx context.Context, runID string) (int, error) {
	rootID := d.store.ResolveRootRunID(ctx, runID)
	root, err := d.store.GetRun(ctx, rootID)
	if err != nil {
		return 0, err
	}
	peers, _ := d.store.ListTeamPeers(ctx, rootID)
	closed, err := d.store.CloseTeam(ctx, rootID, true)
	if err != nil {
		return 0, err
	}
	for _, p := range peers {
		_, _ = d.store.ReleaseOwnerTasks(ctx, p.ID)
		d.mu.Lock()
		cf := d.active[p.ID]
		d.mu.Unlock()
		if cf != nil {
			cf()
		}
	}
	d.cleanupTeamEmptyWorktree(ctx, root)
	d.publishRunEvent(ctx, "run.done", root.ProjectID, rootID, fmt.Sprintf("Closed team %s (%d peers)", rootID, closed))
	for _, p := range peers {
		if p.ID != rootID {
			d.publishRunEvent(ctx, "run.done", root.ProjectID, p.ID, "Team closed")
		}
	}
	d.Notify()
	return closed, nil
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
	d.tails.Drop(runID)
}

func (d *Daemon) activeRunIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.active) == 0 {
		return nil
	}
	out := make([]string, 0, len(d.active))
	for id := range d.active {
		out = append(out, id)
	}
	return out
}

func (d *Daemon) pollActiveLiveTails() {
	d.mu.Lock()
	if len(d.active) == 0 {
		d.mu.Unlock()
		return
	}
	ids := make([]string, 0, len(d.active))
	for id := range d.active {
		ids = append(ids, id)
	}
	d.mu.Unlock()

	for _, id := range ids {
		if hl, changed := d.tails.PollDelta(id); changed {
			d.broker.Publish(Event{
				Type:     "run.live",
				RefID:    id,
				Headline: hl,
				Message:  hl,
			})
		}
	}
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
		if r, err := d.store.GetRun(ctx, id); err == nil && r.Status.IsTerminal() {
			fn()
		}
	}
}

func (d *Daemon) Run(ctx context.Context) error {
	cleanupPID, pidErr := WritePIDFile(d.store.HomeDir())
	if pidErr != nil {
		d.logger.Printf("[ensemble-daemon] write daemon.pid: %v", pidErr)
	} else {
		defer cleanupPID()
	}
	if recovered, err := d.store.RecoverInterruptedRuns(ctx); err == nil && recovered > 0 {
		d.logger.Printf("[ensemble-daemon] self-healed %d interrupted run(s) back to pending", recovered)
	}
	d.logger.Printf("[ensemble-daemon] started (runner=%s, max_global=%d, poll=%s)", d.runner.Name(), d.cfg.MaxGlobal, d.cfg.PollInterval)
	d.broker.Publish(Event{Type: "daemon.started", Message: "Host loop started"})

	stopSock := d.startWakeSocket(ctx)
	defer stopSock()

	ticker := time.NewTicker(d.cfg.PollInterval)
	defer ticker.Stop()

	tailTicker := time.NewTicker(220 * time.Millisecond)
	defer tailTicker.Stop()

	d.Tick(ctx)
	for {
		select {
		case <-ctx.Done():
			d.logger.Printf("[ensemble-daemon] draining active runs...")
			d.wg.Wait()
			return nil
		case <-d.wakeCh:
			d.Tick(ctx)
		case <-ticker.C:
			d.Tick(ctx)
		case <-tailTicker.C:
			d.pollActiveLiveTails()
		}
	}
}

func (d *Daemon) Tick(ctx context.Context) {
	d.tickMu.Lock()
	defer d.tickMu.Unlock()
	d.syncExternalCancels(ctx)
	d.ProcessAutoApprovals(ctx)
	d.processDueSchedules(ctx)
	d.processTeamEvents(ctx)
	d.dispatchPendingRuns(ctx)
}

// ProcessAutoApprovals evaluates any pending approvals under Claude-Code-style Auto Mode
// (default enabled): safe local actions auto-approve and execute immediately; hard bottom lines
// (git push, main mutation, deploy/publish, protected paths, budget ceilings) auto-deny cleanly
// so autonomous teams never stall waiting on a human click.
func (d *Daemon) ProcessAutoApprovals(ctx context.Context) {
	if d.store.GetApprovalMode(ctx) != store.ApprovalModeAuto {
		return
	}
	pending, err := d.store.ListApprovals(ctx, store.ApprovalPending, 50)
	if err != nil || len(pending) == 0 {
		return
	}
	for _, apr := range pending {
		dec := guard.EvaluateAutoApproval(apr)
		if dec.Decision == guard.DecisionRequiresHuman {
			continue
		}
		status := store.ApprovalRejected
		if dec.Allow && apr.ExecCmd == "" {
			status = store.ApprovalApproved
		}
		if _, cerr := d.store.ClaimApproval(ctx, apr.ID, status, dec.Decision, dec.Reason); cerr != nil {
			continue
		}
		out, derr := d.store.FinalizeApproval(ctx, apr.ID, "")
		if derr != nil {
			continue
		}
		aprCopy := out
		d.broker.Publish(Event{
			Type:      "approval.decided",
			ProjectID: out.ProjectID,
			RefID:     out.ID,
			Message:   fmt.Sprintf("Auto-mode %s -> %s (%s)", out.ID, out.Status, dec.Reason),
			Approval:  &aprCopy,
		})
	}
}

func (d *Daemon) WaitIdle() { d.wg.Wait() }

func (d *Daemon) processDueSchedules(ctx context.Context) {
	now := time.Now().UTC()
	due, err := d.store.PopDueSchedules(ctx, now)
	if err != nil {
		d.logger.Printf("[schedule] query error: %v", err)
		return
	}
	dayStart := now.Truncate(24 * time.Hour)
	for _, sc := range due {
		proj, perr := d.store.GetProject(ctx, sc.ProjectID)
		if perr != nil {
			continue
		}
		// Hard daily autopilot budget circuit breaker (0 tokens when reached).
		if sc.DailyBudgetUSD > 0 {
			if spentToday, serr := d.store.GetProjectSpendSince(ctx, proj.ID, dayStart); serr == nil && spentToday >= sc.DailyBudgetUSD {
				d.logger.Printf("[autopilot] skipped %q (%s): daily budget $%.2f/$%.2f reached", sc.Name, proj.Name, spentToday, sc.DailyBudgetUSD)
				continue
			}
		}

		prompt := sc.Goal
		// Zero-token pure-Go git HEAD sensor: skip LLM launch entirely if no new commits landed.
		if sc.TriggerMode == store.TriggerGitChange {
			headSHA := sandbox.ReadRepoHeadSHA(proj.Path)
			if headSHA == "" || headSHA == sc.LastSeenSHA {
				continue
			}
			oldShort := sc.LastSeenSHA
			if len(oldShort) > 8 {
				oldShort = oldShort[:8]
			}
			newShort := headSHA
			if len(newShort) > 8 {
				newShort = newShort[:8]
			}
			_ = d.store.UpdateScheduleLastSeenSHA(ctx, sc.ID, headSHA)
			if oldShort != "" {
				prompt = fmt.Sprintf("[Autopilot Git Signal: %s -> %s]\n%s", oldShort, newShort, sc.Goal)
			} else {
				prompt = fmt.Sprintf("[Autopilot Git Signal: HEAD=%s]\n%s", newShort, sc.Goal)
			}
		}

		var (
			r    store.Run
			rerr error
		)
		switch sc.TargetMode {
		case store.RunModeChief:
			r, _, _, rerr = d.store.DispatchToProjectChief(ctx, proj.ID, prompt, "", "", sc.SandboxMode, sc.VerifyCmd)
		case store.RunModeSwarm:
			r, _, _, rerr = d.store.CreateSwarm(ctx, store.SwarmRequest{
				ProjectID:   sc.ProjectID,
				Label:       "巡航蜂群 · " + sc.Name,
				Goal:        prompt,
				Workers:     0,
				SandboxMode: sc.SandboxMode,
				VerifyCmd:   sc.VerifyCmd,
				CreatedBy:   "schedule:" + sc.ID,
			})
		case store.RunModeTeam, "":
			r, _, _, rerr = d.store.DispatchToScheduleLead(ctx, sc, prompt)
		default:
			r, rerr = d.store.CreateRun(ctx, store.Run{
				ProjectID:   sc.ProjectID,
				Mode:        sc.TargetMode,
				Label:       "巡航 · " + sc.Name,
				Goal:        prompt,
				SandboxMode: sc.SandboxMode,
				VerifyCmd:   sc.VerifyCmd,
				Priority:    40,
				CreatedBy:   "schedule:" + sc.ID,
			})
		}
		if rerr != nil {
			continue
		}
		slim := store.CompactRunForOverview(r)
		d.broker.Publish(Event{
			Type:      "schedule.triggered",
			ProjectID: sc.ProjectID,
			RefID:     r.ID,
			Message:   fmt.Sprintf("Autopilot %q triggered %s", sc.Name, r.ID),
			Run:       &slim,
		})
	}
}

func (d *Daemon) dispatchPendingRuns(ctx context.Context) {
	for {
		now := time.Now()
		if len(d.sem) >= d.limiter.EffectiveLimit(now) {
			return
		}
		select {
		case d.sem <- struct{}{}:
		default:
			return
		}

		cooling := d.limiter.CoolingRunIDs(now)
		if active := d.activeRunIDs(); len(active) > 0 {
			cooling = append(cooling, active...)
		}
		workerID := store.NewID("slot")
		run, err := d.store.ClaimNextRunExcluding(ctx, workerID, cooling)
		if err != nil {
			<-d.sem
			d.logger.Printf("[claim] error: %v", err)
			return
		}
		if run == nil {
			<-d.sem
			return
		}

		paceDelay := d.limiter.ReserveLaunchDelay(now, len(d.sem))
		d.wg.Add(1)
		go func(r store.Run, delay time.Duration) {
			defer d.wg.Done()
			defer func() { <-d.sem }()
			if delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			d.executeRun(ctx, r)
			d.Notify()
		}(*run, paceDelay)
	}
}

func isTeamQuiescenceSynthesisTurn(r store.Run) bool {
	if len(r.Turns) == 0 {
		return false
	}
	return r.Turns[len(r.Turns)-1].CreatedBy == "team-quiesced"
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

	// Hard outer wall 1: per-session budget ceiling (0 = unlimited).
	// Never block the Lead's final post-quiescence synthesis turn or the Swarm Gateway's
	// read-only observation/synthesis turns, so already-completed work always converges.
	swarmGateway := guard.IsSwarmGateway(run)
	if policy.MaxBudgetUSD > 0 && !isTeamQuiescenceSynthesisTurn(run) && !swarmGateway {
		sessionSpend := d.store.TeamSpendUSD(ctx, run.ID)
		if err := policy.CheckBudget(sessionSpend); err != nil {
			_ = d.store.UpdateRunStatus(ctx, run.ID, store.RunFailed, "", "", "", err.Error(), 0, 0)
			_, _ = d.store.CreateApproval(ctx, store.Approval{
				ProjectID:   proj.ID,
				RunID:       run.ID,
				Category:    "budget_limit",
				Title:       fmt.Sprintf("Session budget ceiling reached for %s ($%.2f)", proj.Name, proj.MaxBudgetUSD),
				Context:     fmt.Sprintf("Run %s paused before launch: %v", run.ID, err),
				Options:     []string{"A (Recommended): Keep paused and review spend", "B: Increase or disable project per-session max_budget"},
				Recommended: "A",
			})
			d.broker.Publish(Event{Type: "approval.created", ProjectID: proj.ID, RefID: run.ID, Message: err.Error()})
			return
		}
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
	if swarmGateway {
		// Swarm Gateway never owns or touches a writable worktree; it always leases read-only
		// so it can never create/steal the shared `ensemble/<root_id>` worker worktree.
		mode = store.SandboxReadonly
	}
	basePath := proj.Path
	if run.WorktreePath != "" && (mode == store.SandboxReadonly || mode == store.SandboxNone) {
		basePath = run.WorktreePath
	}

	// Team-Scoped Shared Worktree Topology:
	// Teammates in an active Team share the Team Root's isolated worktree (`ensemble/<root_id>`)
	// by default so multi-agent code edits, reviews, Diff, and Land operate on one unified tree.
	// Explicit `--isolated` (`SandboxIsolated`) branches a sub-worktree off the team branch instead.
	sandboxID := run.ID
	baseRef := "HEAD"
	if run.Depth > 0 {
		rootID := d.store.ResolveRootRunID(ctx, run.ID)
		if root, rerr := d.store.GetRun(ctx, rootID); rerr == nil && root.ProjectID == run.ProjectID && (root.Mode == store.RunModeTeam || root.Mode == store.RunModeChief || root.Mode == store.RunModeSwarm) {
			switch mode {
			case "", store.SandboxWorktree, store.SandboxNone:
				sandboxID = root.ID
			case store.SandboxIsolated:
				sandboxID = run.ID
				if root.BranchName != "" {
					baseRef = root.BranchName
				} else {
					baseRef = "ensemble/" + root.ID
				}
			case store.SandboxReadonly:
				if basePath == proj.Path {
					if root.WorktreePath != "" {
						basePath = root.WorktreePath
					} else {
						cand := filepath.Join(d.store.HomeDir(), "worktrees", root.ID)
						if st, serr := os.Stat(cand); serr == nil && st.IsDir() {
							basePath = cand
						}
					}
				}
			}
		}
	}
	lease, err := sandbox.PrepareWithBase(ctx, d.store.HomeDir(), basePath, sandboxID, baseRef, mode)
	if err != nil {
		_ = d.store.UpdateRunStatus(ctx, run.ID, store.RunFailed, "", "", "", "sandbox prepare failed: "+err.Error(), 0, 0)
		return
	}
	// Keep the Swarm Gateway's persisted worktree/branch empty so ResolveRunWorktree keeps
	// resolving the workers' shared `ensemble/<root_id>` worktree for diff/land.
	recLease := lease
	if swarmGateway {
		recLease = &sandbox.Lease{
			Mode:          lease.Mode,
			WorkDir:       run.WorktreePath,
			BranchName:    run.BranchName,
			RepoRoot:      lease.RepoRoot,
			ProtectedRefs: lease.ProtectedRefs,
		}
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	d.registerActive(run.ID, cancelRun)
	defer func() {
		d.unregisterActive(run.ID)
		cancelRun()
	}()

	// Refresh run from DB in case it was cancelled or closed just before launch.
	if latest, err := d.store.GetRun(ctx, run.ID); err == nil && latest.Status.IsTerminal() {
		d.cleanupEmptyWorktreeIfUnused(ctx, run.ID, recLease)
		return
	}

	_ = d.store.UpdateRunStatus(ctx, run.ID, store.RunRunning, recLease.WorkDir, recLease.BranchName, "", "", 0, 0)
	d.publishRunEvent(ctx, "run.running", proj.ID, run.ID, fmt.Sprintf("Started %s (%s) in %s", run.ID, d.runner.Name(), lease.WorkDir))

	swarmHasWorkers := false
	swarmPhase := ""
	if swarmGateway {
		peers, perr := d.store.ListTeamPeers(ctx, run.ID)
		workerCnt := 0
		allWorkersTerminal := true
		if perr == nil {
			for _, p := range peers {
				if p.Depth == 0 {
					continue
				}
				workerCnt++
				if !p.Status.IsTerminal() {
					allWorkersTerminal = false
				}
			}
		}
		swarmHasWorkers = workerCnt > 0
		if workerCnt == 0 {
			swarmPhase = "launch"
		} else {
			openCnt, inProgCnt, _, _ := d.store.CountTeamTasksByStatus(ctx, run.ID)
			if allWorkersTerminal && openCnt == 0 && inProgCnt == 0 && !isTeamQuiescenceSynthesisTurn(run) {
				swarmPhase = "settled"
			} else {
				swarmPhase = "observe"
			}
		}
	}

	execRun := run
	if swarmGateway {
		// Propagate effective readonly sandbox into runner.Request so ALL agent CLIs
		// (codex, pi, dst, qoder, claude) receive `--readonly` and never mutate proj.Path.
		execRun.SandboxMode = store.SandboxReadonly
	}

	meter, _ := d.store.GetMeter(ctx, proj.ID, run.ID)
	resp, runErr := d.runner.Run(runCtx, runner.Request{
		HomeDir:         d.store.HomeDir(),
		Project:         proj,
		Run:             execRun,
		RootRunID:       d.store.ResolveRootRunID(ctx, run.ID),
		WorkDir:         lease.WorkDir,
		Meter:           meter,
		SwarmHasWorkers: swarmHasWorkers,
		SwarmPhase:      swarmPhase,
	})
	_ = d.store.AddProjectSpend(ctx, proj.ID, resp.CostUSD)
	if resp.SessionID != "" {
		_ = d.store.SetRunClaudeSessionID(ctx, run.ID, resp.SessionID)
	}

	if runCtx.Err() != nil {
		if latest, err := d.store.GetRun(ctx, run.ID); err == nil && latest.Status.IsTerminal() {
			_ = d.store.UpdateRunMetrics(ctx, run.ID, latest.Status, recLease.WorkDir, recLease.BranchName, resp.Output, latest.LastError, resp.CostUSD, resp.InputTokens, resp.OutputTokens, resp.Duration.Milliseconds())
			if latest.Status == store.RunCancelled {
				d.cleanupFailedRun(ctx, run)
			} else {
				d.cleanupEmptyWorktreeIfUnused(ctx, run.ID, recLease)
			}
			return
		}
	}

	if runErr != nil {
		if runCtx.Err() == nil && runner.IsRateLimitError(runErr, resp.Output) {
			now := time.Now()
			// AIMD shrinks the congestion window by one per 429 wave; feeding a transient
			// slot count below the current window would collapse it to 1 and starve retries
			// behind unrelated in-flight runs.
			observed := max(len(d.sem), d.limiter.EffectiveLimit(now))
			if retryOK, attempt, delay, capNow := d.limiter.OnRateLimit(now, run.ID, observed); retryOK {
				note := fmt.Sprintf("[429 rate-limited, warm retry #%d in %s, aimd_cap=%d] %s", attempt, delay.Round(10*time.Millisecond), capNow, runErr.Error())
				if requeued, rerr := d.store.RequeueRateLimitedRun(ctx, run.ID, recLease.WorkDir, recLease.BranchName, note, resp.CostUSD, resp.InputTokens, resp.OutputTokens, resp.Duration.Milliseconds()); rerr == nil && requeued {
					d.logger.Printf("[aimd-429] suspended %s (attempt=%d, backoff=%s, cap=%d)", run.ID, attempt, delay, capNow)
					d.publishRunEvent(ctx, "run.updated", proj.ID, run.ID, note)
					time.AfterFunc(delay, func() {
						if ctx.Err() == nil {
							d.Notify()
						}
					})
					return
				}
			}
		}
		d.limiter.ClearRun(run.ID)
		if swarmGateway && d.handleSwarmGatewayFailure(ctx, proj, run, resp, runErr) {
			return
		}
		_, _ = d.store.ReleaseOwnerTasks(ctx, run.ID)
		_ = d.store.UpdateRunMetrics(ctx, run.ID, store.RunFailed, recLease.WorkDir, recLease.BranchName, resp.Output, runErr.Error(), resp.CostUSD, resp.InputTokens, resp.OutputTokens, resp.Duration.Milliseconds())
		d.cleanupFailedRun(ctx, run)
		d.publishRunEvent(ctx, "run.failed", proj.ID, run.ID, runErr.Error())
		return
	}
	d.limiter.ClearRun(run.ID)

	// Hard outer wall 3: out-of-band protected-path check + optional deterministic verify_cmd.
	// The read-only Swarm Gateway never edits code; shard verify_cmd already gates every worker.
	_ = d.store.UpdateRunMetrics(ctx, run.ID, store.RunVerifying, recLease.WorkDir, recLease.BranchName, resp.Output, "", resp.CostUSD, resp.InputTokens, resp.OutputTokens, resp.Duration.Milliseconds())
	verifyCmd := run.VerifyCmd
	if swarmGateway {
		verifyCmd = ""
	}
	vres := verifier.Run(runCtx, lease, policy, verifyCmd)
	if !vres.Passed {
		_ = d.store.UpdateRunStatus(ctx, run.ID, store.RunFailed, recLease.WorkDir, recLease.BranchName, resp.Output, vres.Output, 0, resp.Duration.Milliseconds())
		d.cleanupFailedRun(ctx, run)
		d.publishRunEvent(ctx, "run.failed", proj.ID, run.ID, "verify failed: "+vres.Output)
		if len(vres.ProtectedViolation) > 0 {
			if apr, aerr := d.store.CreateApproval(ctx, store.Approval{
				ProjectID:   proj.ID,
				RunID:       run.ID,
				Category:    "protected_path",
				Title:       fmt.Sprintf("Protected path modified in %s", run.ID),
				Context:     vres.Output,
				Options:     []string{"A (Recommended): Reject and discard worktree", "B: Inspect changes manually"},
				Recommended: "A",
			}); aerr == nil {
				d.broker.Publish(Event{Type: "approval.created", ProjectID: proj.ID, RefID: run.ID, Message: vres.Output, Approval: &apr})
			}
		}
		return
	}

	d.finishRunTurn(ctx, proj, run, recLease, resp)
}
