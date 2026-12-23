package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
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
	PollInterval time.Duration
	MaxGlobal    int
	EnableRecall bool
}

type Daemon struct {
	store  *store.Store
	runner runner.Runner
	broker *Broker
	cfg    Config
	sem    chan struct{}
	wg     sync.WaitGroup
	logger *log.Logger
}

func New(st *store.Store, r runner.Runner, cfg Config, logger *log.Logger) *Daemon {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 1500 * time.Millisecond
	}
	if cfg.MaxGlobal <= 0 {
		cfg.MaxGlobal = 8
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
	}
}

func (d *Daemon) Broker() *Broker { return d.broker }

// Run starts the event-driven coordinator loop until ctx is canceled.
func (d *Daemon) Run(ctx context.Context) error {
	d.logger.Printf("[ensemble-daemon] started (runner=%s, max_global=%d, poll=%s)", d.runner.Name(), d.cfg.MaxGlobal, d.cfg.PollInterval)
	d.broker.Publish(Event{Type: "daemon.started", Message: "Coordinator daemon started"})

	ticker := time.NewTicker(d.cfg.PollInterval)
	defer ticker.Stop()

	d.Tick(ctx)
	for {
		select {
		case <-ctx.Done():
			d.logger.Printf("[ensemble-daemon] draining active workers...")
			d.wg.Wait()
			return nil
		case <-ticker.C:
			d.Tick(ctx)
		}
	}
}

// Tick executes one coordinator cycle:
// 1. Trigger due schedules -> enqueue pending tasks
// 2. Process unhandled @handoff posts -> spawn bounded follow-up tasks
// 3. Claim ready pending tasks up to available worker slots and dispatch asynchronously
func (d *Daemon) Tick(ctx context.Context) {
	d.processDueSchedules(ctx)
	d.processHandoffs(ctx)
	d.dispatchPendingTasks(ctx)
}

// WaitIdle waits for all currently dispatched worker goroutines to complete (useful for tests/CLI one-shot).
func (d *Daemon) WaitIdle() {
	d.wg.Wait()
}

func (d *Daemon) processDueSchedules(ctx context.Context) {
	due, err := d.store.PopDueSchedules(ctx, time.Now().UTC())
	if err != nil {
		d.logger.Printf("[schedule] query error: %v", err)
		return
	}
	for _, sc := range due {
		t, err := d.store.CreateTask(ctx, store.Task{
			ProjectID:   sc.ProjectID,
			Title:       "[Scheduled] " + sc.Name,
			Description: sc.Prompt,
			RoleHint:    sc.RoleHint,
			SandboxMode: sc.SandboxMode,
			VerifyCmd:   sc.VerifyCmd,
			Priority:    40,
			CreatedBy:   "schedule:" + sc.ID,
		})
		if err != nil {
			d.logger.Printf("[schedule] create task failed for %s: %v", sc.ID, err)
			continue
		}
		d.broker.Publish(Event{
			Type:      "schedule.triggered",
			ProjectID: sc.ProjectID,
			RefID:     t.ID,
			Message:   fmt.Sprintf("Schedule %q queued task %s", sc.Name, t.ID),
		})
	}
}

func (d *Daemon) processHandoffs(ctx context.Context) {
	posts, err := d.store.ListUnhandledHandoffs(ctx, 20)
	if err != nil {
		return
	}
	for _, post := range posts {
		_ = d.store.MarkPostHandled(ctx, post.Seq)
		if post.ProjectID == "" {
			continue
		}
		proj, err := d.store.GetProject(ctx, post.ProjectID)
		if err != nil {
			continue
		}

		parentDepth := 0
		if post.TaskID != "" {
			if pt, err := d.store.GetTask(ctx, post.TaskID); err == nil {
				parentDepth = pt.Depth
			}
		}
		nextDepth := parentDepth + 1
		policy := guard.Policy{
			HomeDir:        d.store.HomeDir(),
			ProtectedPaths: proj.ProtectedPaths,
			MaxDepth:       proj.MaxDepth,
			MaxBudgetUSD:   proj.MaxBudgetUSD,
		}
		if err := policy.CheckDepth(nextDepth); err != nil {
			_, _ = d.store.CreateEscalation(ctx, store.Escalation{
				ProjectID:    proj.ID,
				TaskID:       post.TaskID,
				FromEnsemble: post.FromEnsemble,
				Category:     "budget_limit",
				Title:        fmt.Sprintf("Handoff #%d blocked by max_depth=%d", post.Seq, proj.MaxDepth),
				Context:      fmt.Sprintf("%v\n\nHandoff body:\n%s", err, post.Body),
				Options:      []string{"A (Recommended): Stop recursion and review current output", "B: Approve one extra hop manually"},
				Recommended:  "A",
			})
			d.broker.Publish(Event{Type: "escalation.created", ProjectID: proj.ID, Message: err.Error()})
			continue
		}

		targetRole := inferRoleFromMentions(post.Mentions)
		targetProjectID := proj.ID
		// Support cross-project mention format: @projectName:role
		for _, m := range post.Mentions {
			if parts := strings.SplitN(m, ":", 2); len(parts) == 2 {
				if tp, err := d.store.GetProject(ctx, parts[0]); err == nil {
					targetProjectID = tp.ID
					targetRole = normalizeRole(parts[1])
					break
				}
			}
		}

		nt, err := d.store.CreateTask(ctx, store.Task{
			ProjectID:    targetProjectID,
			ParentTaskID: post.TaskID,
			Depth:        nextDepth,
			Title:        fmt.Sprintf("Handoff #%d -> @%s", post.Seq, targetRole),
			Description:  fmt.Sprintf("Triggered by board handoff #%d from %s (evidence: %s):\n\n%s", post.Seq, post.FromEnsemble, post.EvidenceRef, post.Body),
			RoleHint:     targetRole,
			Priority:     60,
			CreatedBy:    post.FromEnsemble,
		})
		if err == nil {
			d.broker.Publish(Event{
				Type:      "handoff.dispatched",
				ProjectID: targetProjectID,
				RefID:     nt.ID,
				Message:   fmt.Sprintf("Board handoff #%d spawned task %s (@%s)", post.Seq, nt.ID, targetRole),
			})
		}
	}
}

func (d *Daemon) dispatchPendingTasks(ctx context.Context) {
	for {
		select {
		case d.sem <- struct{}{}:
		default:
			return // global concurrency saturated
		}

		workerID := store.NewID("wrk")
		task, err := d.store.ClaimNextTask(ctx, workerID)
		if err != nil {
			<-d.sem
			d.logger.Printf("[claim] error: %v", err)
			return
		}
		if task == nil {
			<-d.sem
			return
		}

		d.wg.Add(1)
		go func(t store.Task, wid string) {
			defer d.wg.Done()
			defer func() { <-d.sem }()
			d.executeTask(ctx, t, wid)
		}(*task, workerID)
	}
}

func (d *Daemon) executeTask(ctx context.Context, task store.Task, workerID string) {
	proj, err := d.store.GetProject(ctx, task.ProjectID)
	if err != nil {
		_ = d.store.UpdateTaskState(ctx, task.ID, store.TaskFailed, "", "", "project not found: "+err.Error(), "")
		return
	}

	policy := guard.Policy{
		HomeDir:        d.store.HomeDir(),
		ProtectedPaths: proj.ProtectedPaths,
		MaxDepth:       proj.MaxDepth,
		MaxBudgetUSD:   proj.MaxBudgetUSD,
	}

	// Circuit breaker 1: Budget check before spawning worker.
	if err := policy.CheckBudget(proj.BudgetUsedUSD); err != nil {
		_ = d.store.UpdateTaskState(ctx, task.ID, store.TaskBlocked, "", "", err.Error(), "")
		_, _ = d.store.CreateEscalation(ctx, store.Escalation{
			ProjectID:    proj.ID,
			TaskID:       task.ID,
			FromEnsemble: "coordinator",
			Category:     "budget_limit",
			Title:        fmt.Sprintf("Project %s hit budget ceiling ($%.2f)", proj.Name, proj.MaxBudgetUSD),
			Context:      fmt.Sprintf("Task %s (%s) paused before launch: %v", task.ID, task.Title, err),
			Options:      []string{"A (Recommended): Pause project & inspect spend", "B: Increase budget and resume task"},
			Recommended:  "A",
		})
		d.broker.Publish(Event{Type: "escalation.created", ProjectID: proj.ID, RefID: task.ID, Message: err.Error()})
		return
	}

	// Circuit breaker 2: High-risk intent detection on task description before execution.
	if cat, label, hit := guard.DetectHighRisk(task.Title + "\n" + task.Description); hit && !strings.Contains(task.Description, "[HUMAN DECISION") {
		_ = d.store.UpdateTaskState(ctx, task.ID, store.TaskBlocked, "", "", "requires human approval: "+label, "")
		_, _ = d.store.CreateEscalation(ctx, store.Escalation{
			ProjectID:    proj.ID,
			TaskID:       task.ID,
			FromEnsemble: "coordinator",
			Category:     cat,
			Title:        fmt.Sprintf("High-risk action detected (%s): %s", label, task.Title),
			Context:      fmt.Sprintf("Task %s matches high-risk guard %q (%s). Review before execution:\n\n%s", task.ID, label, cat, task.Description),
			Options:      []string{"A (Recommended): Reject or rewrite safely without external/destructive side effects", "B: Approve execution explicitly"},
			Recommended:  "A",
		})
		d.broker.Publish(Event{Type: "escalation.created", ProjectID: proj.ID, RefID: task.ID, Message: "High-risk task blocked: " + label})
		return
	}

	mode := task.SandboxMode
	if mode == "" {
		mode = proj.SandboxMode
	}
	lease, err := sandbox.Prepare(ctx, d.store.HomeDir(), proj.Path, task.ID, mode)
	if err != nil {
		_ = d.store.UpdateTaskState(ctx, task.ID, store.TaskFailed, "", "", "sandbox prepare failed: "+err.Error(), "")
		return
	}

	ens, err := d.store.CreateEnsemble(ctx, store.Ensemble{
		ProjectID:    proj.ID,
		Depth:        task.Depth,
		Name:         fmt.Sprintf("%s-%s-%s", proj.Name, task.RoleHint, task.ID[len(task.ID)-4:]),
		Role:         task.RoleHint,
		AgentCLI:     proj.DefaultAgent,
		Model:        proj.DefaultModel,
		WorktreePath: lease.WorkDir,
		BranchName:   lease.BranchName,
		Status:       "running",
	})
	if err != nil {
		_ = d.store.UpdateTaskState(ctx, task.ID, store.TaskFailed, "", "", err.Error(), lease.WorkDir)
		return
	}

	_ = d.store.UpdateTaskState(ctx, task.ID, store.TaskRunning, "", "", "", lease.WorkDir)
	d.broker.Publish(Event{
		Type:      "task.running",
		ProjectID: proj.ID,
		RefID:     task.ID,
		Message:   fmt.Sprintf("Started %s (%s) via %s in %s", task.Title, task.RoleHint, d.runner.Name(), lease.WorkDir),
	})

	hotMem, _ := d.store.RenderStateMarkdown(ctx, proj.ID)
	recentPosts, _ := d.store.ListPosts(ctx, proj.ID, "", "", 0, 12)
	var coldMem string
	if d.cfg.EnableRecall {
		coldMem = runner.RecallColdMemory(ctx, task.Title)
	}

	resp, runErr := d.runner.Run(ctx, runner.Request{
		Project:     proj,
		Task:        task,
		Ensemble:    ens,
		WorkDir:     lease.WorkDir,
		HotMemory:   hotMem,
		RecentPosts: recentPosts,
		ColdMemory:  coldMem,
	})

	_ = d.store.AddProjectSpend(ctx, proj.ID, resp.CostUSD)

	if runErr != nil {
		_ = d.store.UpdateEnsembleStatus(ctx, ens.ID, "failed", 1, resp.CostUSD)
		d.handleFailure(ctx, proj, task, ens.ID, runErr.Error(), lease.WorkDir)
		return
	}

	// Deterministic Verification Gate (runs out-of-band outside worker control).
	_ = d.store.UpdateTaskState(ctx, task.ID, store.TaskVerifying, resp.Directives.Summary, resp.Directives.EvidenceRef, "", lease.WorkDir)
	vres := verifier.Run(ctx, lease, policy, task.VerifyCmd)
	if !vres.Passed {
		_ = d.store.UpdateEnsembleStatus(ctx, ens.ID, "failed", 1, resp.CostUSD)
		if len(vres.ProtectedViolation) > 0 {
			_ = d.store.UpdateTaskState(ctx, task.ID, store.TaskBlocked, resp.Directives.Summary, "", vres.Output, lease.WorkDir)
			_, _ = d.store.CreateEscalation(ctx, store.Escalation{
				ProjectID:    proj.ID,
				TaskID:       task.ID,
				FromEnsemble: ens.ID,
				Category:     "security_bypass",
				Title:        fmt.Sprintf("Protected path tampering blocked on %s", task.ID),
				Context:      vres.Output,
				Options:      []string{"A (Recommended): Reject and clean worktree", "B: Inspect manually and approve"},
				Recommended:  "A",
			})
			d.broker.Publish(Event{Type: "escalation.created", ProjectID: proj.ID, RefID: task.ID, Message: vres.Output})
			return
		}
		d.handleFailure(ctx, proj, task, ens.ID, "verification failed:\n"+vres.Output, lease.WorkDir)
		return
	}

	// Apply structured directives from worker output.
	blockedByEsc := d.applyDirectives(ctx, proj, task, ens, policy, resp.Directives)

	finalTaskStatus := store.TaskDone
	finalEnsStatus := "done"
	if blockedByEsc {
		finalTaskStatus = store.TaskBlocked
		finalEnsStatus = "blocked"
	}

	_ = d.store.UpdateEnsembleStatus(ctx, ens.ID, finalEnsStatus, 1, resp.CostUSD)
	_ = d.store.UpdateTaskState(ctx, task.ID, finalTaskStatus, resp.Directives.Summary, resp.Directives.EvidenceRef, "", lease.WorkDir)

	if len(resp.Directives.Posts) == 0 && strings.TrimSpace(resp.Directives.Summary) != "" {
		_, _ = d.store.PostMessage(ctx, store.Post{
			ProjectID:    proj.ID,
			Channel:      proj.Name,
			FromEnsemble: ens.ID,
			Kind:         store.PostFinding,
			TaskID:       task.ID,
			EvidenceRef:  resp.Directives.EvidenceRef,
			Body:         resp.Directives.Summary,
		})
	}

	d.broker.Publish(Event{
		Type:      "task." + string(finalTaskStatus),
		ProjectID: proj.ID,
		RefID:     task.ID,
		Message:   fmt.Sprintf("Task %s -> %s: %s", task.ID, finalTaskStatus, resp.Directives.Summary),
	})
}

func (d *Daemon) handleFailure(ctx context.Context, proj store.Project, task store.Task, ensID, errMsg, workDir string) {
	if task.Attempts < task.MaxAttempts {
		_ = d.store.UpdateTaskState(ctx, task.ID, store.TaskPending, "", "", errMsg, workDir)
		d.broker.Publish(Event{
			Type:      "task.retrying",
			ProjectID: proj.ID,
			RefID:     task.ID,
			Message:   fmt.Sprintf("Task %s failed attempt %d/%d; requeued", task.ID, task.Attempts, task.MaxAttempts),
		})
		return
	}
	_ = d.store.UpdateTaskState(ctx, task.ID, store.TaskFailed, "", "", errMsg, workDir)
	_, _ = d.store.CreateEscalation(ctx, store.Escalation{
		ProjectID:    proj.ID,
		TaskID:       task.ID,
		FromEnsemble: ensID,
		Category:     "verify_failed",
		Title:        fmt.Sprintf("Task failed after %d attempts: %s", task.Attempts, task.Title),
		Context:      errMsg,
		Options:      []string{"A (Recommended): Inspect worktree and provide guidance to retry", "B: Cancel task"},
		Recommended:  "A",
	})
	d.broker.Publish(Event{
		Type:      "task.failed",
		ProjectID: proj.ID,
		RefID:     task.ID,
		Message:   fmt.Sprintf("Task %s exhausted retries -> escalated", task.ID),
	})
}

func (d *Daemon) applyDirectives(ctx context.Context, proj store.Project, task store.Task, ens store.Ensemble, policy guard.Policy, dir runner.Directives) (hasEscalation bool) {
	for _, pa := range dir.Posts {
		kind := store.PostKind(strings.ToLower(strings.TrimSpace(pa.Kind)))
		if !store.ValidPostKind(kind) {
			kind = store.PostFinding
		}
		ch := pa.Channel
		if ch == "" {
			ch = proj.Name
		}
		_, _ = d.store.PostMessage(ctx, store.Post{
			ProjectID:    proj.ID,
			Channel:      ch,
			FromEnsemble: ens.ID,
			Kind:         kind,
			Mentions:     pa.Mentions,
			TaskID:       task.ID,
			EvidenceRef:  pa.EvidenceRef,
			Body:         pa.Body,
		})
	}

	for _, ma := range dir.Memories {
		if strings.TrimSpace(ma.Content) == "" || strings.TrimSpace(ma.SourceRef) == "" {
			continue // provenance mandatory
		}
		_, _ = d.store.AddMemory(ctx, store.MemoryItem{
			ProjectID: proj.ID,
			Category:  store.MemoryCategory(ma.Category),
			Content:   ma.Content,
			SourceRef: ma.SourceRef,
			CreatedBy: ens.ID,
		})
	}

	for _, st := range dir.Subtasks {
		if strings.TrimSpace(st.Title) == "" {
			continue
		}
		nextDepth := task.Depth + 1
		if err := policy.CheckDepth(nextDepth); err != nil {
			_, _ = d.store.CreateEscalation(ctx, store.Escalation{
				ProjectID:    proj.ID,
				TaskID:       task.ID,
				FromEnsemble: ens.ID,
				Category:     "budget_limit",
				Title:        fmt.Sprintf("Subtask %q blocked by max_depth=%d", st.Title, proj.MaxDepth),
				Context:      err.Error(),
				Options:      []string{"A (Recommended): Keep current depth and review", "B: Approve manually"},
				Recommended:  "A",
			})
			hasEscalation = true
			continue
		}
		_, _ = d.store.CreateTask(ctx, store.Task{
			ProjectID:    proj.ID,
			ParentTaskID: task.ID,
			Depth:        nextDepth,
			Title:        st.Title,
			Description:  st.Description,
			RoleHint:     normalizeRole(st.RoleHint),
			VerifyCmd:    st.VerifyCmd,
			Priority:     st.Priority,
			CreatedBy:    ens.ID,
		})
	}

	for _, ea := range dir.Escalations {
		if strings.TrimSpace(ea.Title) == "" {
			continue
		}
		_, _ = d.store.CreateEscalation(ctx, store.Escalation{
			ProjectID:    proj.ID,
			TaskID:       task.ID,
			FromEnsemble: ens.ID,
			Category:     ea.Category,
			Title:        ea.Title,
			Context:      ea.Context,
			Options:      ea.Options,
			Recommended:  ea.Recommended,
		})
		hasEscalation = true
	}
	return hasEscalation
}

func inferRoleFromMentions(mentions []string) store.Role {
	for _, m := range mentions {
		parts := strings.SplitN(m, ":", 2)
		r := parts[len(parts)-1]
		if norm := normalizeRole(r); norm != "" {
			return norm
		}
	}
	return store.RoleEngineer
}

func normalizeRole(r string) store.Role {
	switch strings.ToLower(strings.TrimSpace(r)) {
	case "coordinator":
		return store.RoleCoordinator
	case "researcher":
		return store.RoleResearcher
	case "engineer":
		return store.RoleEngineer
	case "verifier":
		return store.RoleVerifier
	case "reviewer":
		return store.RoleReviewer
	default:
		return store.RoleEngineer
	}
}

func MarshalEventSSE(ev Event) string {
	b, _ := json.Marshal(ev)
	return fmt.Sprintf("event: %s\ndata: %s\n\n", ev.Type, string(b))
}
