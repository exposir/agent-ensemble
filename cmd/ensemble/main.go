package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/store"
	"github.com/exposir/agent-ensemble/internal/web"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}

	homeDir := store.DefaultHomeDir()
	args := os.Args[1:]
	if len(args) >= 2 && args[0] == "--home" {
		homeDir = args[1]
		args = args[2:]
	}
	if len(args) == 0 {
		usage()
		os.Exit(1)
	}

	st, err := store.Open(homeDir)
	if err != nil {
		fatal("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "init":
		fmt.Printf("Initialized agent-ensemble home at %s\nDB: %s\n", st.HomeDir(), st.DBPath())
	case "project":
		cmdProject(ctx, st, rest)
	case "goal", "task":
		cmdTask(ctx, st, cmd, rest)
	case "post":
		cmdPost(ctx, st, rest)
	case "board":
		cmdBoard(ctx, st, rest)
	case "inbox":
		cmdInbox(ctx, st, rest)
	case "decide":
		cmdDecide(ctx, st, rest)
	case "memory":
		cmdMemory(ctx, st, rest)
	case "schedule":
		cmdSchedule(ctx, st, rest)
	case "daemon":
		cmdDaemon(st, rest)
	case "status":
		cmdStatus(ctx, st, rest)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", cmd)
		usage()
		os.Exit(1)
	}
}

func usage() {
	fmt.Print(`agent-ensemble — local multi-agent orchestration & human escalation control plane

Usage:
  ensemble [--home DIR] <command> [flags]

Commands:
  init                                        Initialize ~/.ensemble SQLite WAL store
  project add --name N --path DIR [flags]     Register/update a workspace project
  project list                                List registered projects
  goal --project P "<title>" [flags]          Dispatch a high-level goal into the task pool
  task add|list|show|cancel ...               Manage hierarchical tasks
  post --kind K --body "..." [flags]          Post structured message to global blackboard
  board [--project P] [--kind K] [--tail N]   Read global structured blackboard
  inbox [--all]                               View pending human escalations
  decide <esc_id> --approve|--reject [flags]  Resolve escalation and unblock/cancel task
  memory add|list|render ...                  Manage provenance-tracked hot memory (STATE.md)
  schedule add|list|enable|disable|run ...    Manage recurring autonomous workflows
  daemon [--addr 127.0.0.1:7337] [flags]      Run event-driven coordinator daemon + web UI
  status [--json]                             Show system overview
`)
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", a...)
	os.Exit(1)
}

func cmdProject(ctx context.Context, st *store.Store, args []string) {
	if len(args) == 0 {
		fatal("usage: ensemble project <add|list>")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("project add", flag.ExitOnError)
		name := fs.String("name", "", "project name")
		path := fs.String("path", ".", "workspace directory")
		agent := fs.String("agent", "claude", "default agent CLI (claude|codex|qoder|dst|opencode|pi)")
		model := fs.String("model", "", "default model override")
		sandbox := fs.String("sandbox", "worktree", "sandbox mode (worktree|readonly|orbstack|none)")
		maxPar := fs.Int("max-parallel", 4, "max concurrent tasks in project")
		maxDepth := fs.Int("max-depth", 2, "max recursive delegation depth")
		maxBudget := fs.Float64("max-budget", 20.0, "max USD budget ceiling")
		prot := fs.String("protect", "", "comma-separated protected paths")
		_ = fs.Parse(args[1:])
		if *name == "" {
			abs, _ := filepath.Abs(*path)
			*name = filepath.Base(abs)
		}
		var protList []string
		for _, item := range strings.Split(*prot, ",") {
			if s := strings.TrimSpace(item); s != "" {
				protList = append(protList, s)
			}
		}
		p, err := st.UpsertProject(ctx, store.Project{
			Name:           *name,
			Path:           *path,
			DefaultAgent:   *agent,
			DefaultModel:   *model,
			SandboxMode:    store.SandboxMode(*sandbox),
			MaxParallel:    *maxPar,
			MaxDepth:       *maxDepth,
			MaxBudgetUSD:   *maxBudget,
			ProtectedPaths: protList,
		})
		if err != nil {
			fatal("%v", err)
		}
		_, _ = st.RenderStateMarkdown(ctx, p.ID)
		fmt.Printf("Registered project %s (%s) -> %s [sandbox=%s, parallel=%d, depth=%d, budget=$%.2f]\n",
			p.Name, p.ID, p.Path, p.SandboxMode, p.MaxParallel, p.MaxDepth, p.MaxBudgetUSD)
	case "list":
		list, err := st.ListProjects(ctx)
		if err != nil {
			fatal("%v", err)
		}
		for _, p := range list {
			fmt.Printf("%-18s %-14s sandbox=%-9s parallel=%d depth=%d spend=$%.2f/$%.2f  %s\n",
				p.Name, p.ID, p.SandboxMode, p.MaxParallel, p.MaxDepth, p.BudgetUsedUSD, p.MaxBudgetUSD, p.Path)
		}
	default:
		fatal("unknown project subcommand: %s", args[0])
	}
}

func cmdTask(ctx context.Context, st *store.Store, top string, args []string) {
	if top == "goal" {
		args = append([]string{"add"}, args...)
	}
	if len(args) == 0 {
		fatal("usage: ensemble task <add|list|show|cancel>")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("task add", flag.ExitOnError)
		projName := fs.String("project", "", "project name or ID")
		title := fs.String("title", "", "task title")
		desc := fs.String("desc", "", "task description")
		role := fs.String("role", "coordinator", "role hint (coordinator|researcher|engineer|verifier|reviewer)")
		sandbox := fs.String("sandbox", "", "sandbox override")
		verifyCmd := fs.String("verify", "", "deterministic verify command")
		prio := fs.Int("priority", 50, "priority (higher runs first)")
		deps := fs.String("depends-on", "", "comma-separated dependency task IDs")
		_ = fs.Parse(args[1:])

		if *title == "" && fs.NArg() > 0 {
			*title = strings.Join(fs.Args(), " ")
		}
		if *desc == "" {
			*desc = *title
		}
		proj, err := resolveProject(ctx, st, *projName)
		if err != nil {
			fatal("%v", err)
		}
		var depList []string
		for _, d := range strings.Split(*deps, ",") {
			if s := strings.TrimSpace(d); s != "" {
				depList = append(depList, s)
			}
		}
		t, err := st.CreateTask(ctx, store.Task{
			ProjectID:   proj.ID,
			Title:       *title,
			Description: *desc,
			RoleHint:    store.Role(*role),
			SandboxMode: store.SandboxMode(*sandbox),
			VerifyCmd:   *verifyCmd,
			Priority:    *prio,
			DependsOn:   depList,
			CreatedBy:   "human",
		})
		if err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Queued %s [%s @%s] %s\n", t.ID, proj.Name, t.RoleHint, t.Title)
	case "list":
		fs := flag.NewFlagSet("task list", flag.ExitOnError)
		projName := fs.String("project", "", "filter by project")
		status := fs.String("status", "", "filter by status")
		limit := fs.Int("limit", 40, "max rows")
		_ = fs.Parse(args[1:])
		var pid string
		if *projName != "" {
			if p, err := st.GetProject(ctx, *projName); err == nil {
				pid = p.ID
			}
		}
		list, err := st.ListTasks(ctx, pid, store.TaskStatus(*status), *limit)
		if err != nil {
			fatal("%v", err)
		}
		for _, t := range list {
			fmt.Printf("%-14s %-10s @%-11s d=%d try=%d/%d  %s\n", t.ID, t.Status, t.RoleHint, t.Depth, t.Attempts, t.MaxAttempts, t.Title)
		}
	case "show":
		if len(args) < 2 {
			fatal("usage: ensemble task show <task_id>")
		}
		t, err := st.GetTask(ctx, args[1])
		if err != nil {
			fatal("%v", err)
		}
		b, _ := json.MarshalIndent(t, "", "  ")
		fmt.Println(string(b))
	case "cancel":
		if len(args) < 2 {
			fatal("usage: ensemble task cancel <task_id>")
		}
		if err := st.UpdateTaskState(ctx, args[1], store.TaskCancelled, "cancelled by human", "", "", ""); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Cancelled %s\n", args[1])
	default:
		fatal("unknown task subcommand: %s", args[0])
	}
}

func cmdPost(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("post", flag.ExitOnError)
	projName := fs.String("project", "", "project name or ID")
	channel := fs.String("channel", "global", "channel name")
	kind := fs.String("kind", "finding", "finding|handoff|question|blocker|decision|digest")
	from := fs.String("from", "human", "sender id")
	taskID := fs.String("task", "", "related task ID")
	ref := fs.String("evidence", "", "evidence reference")
	body := fs.String("body", "", "message body")
	_ = fs.Parse(args)
	if *body == "" && fs.NArg() > 0 {
		*body = strings.Join(fs.Args(), " ")
	}
	var pid string
	if *projName != "" {
		p, err := st.GetProject(ctx, *projName)
		if err != nil {
			fatal("%v", err)
		}
		pid = p.ID
	}
	p, err := st.PostMessage(ctx, store.Post{
		ProjectID:    pid,
		Channel:      *channel,
		FromEnsemble: *from,
		Kind:         store.PostKind(*kind),
		TaskID:       *taskID,
		EvidenceRef:  *ref,
		Body:         *body,
	})
	if err != nil {
		fatal("%v", err)
	}
	fmt.Printf("Posted #%d [%s/%s] mentions=%v\n", p.Seq, p.Channel, p.Kind, p.Mentions)
}

func cmdBoard(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("board", flag.ExitOnError)
	projName := fs.String("project", "", "project filter")
	channel := fs.String("channel", "", "channel filter")
	kind := fs.String("kind", "", "kind filter")
	since := fs.Int64("since", 0, "since seq")
	tail := fs.Int("tail", 30, "limit")
	_ = fs.Parse(args)
	var pid string
	if *projName != "" {
		if p, err := st.GetProject(ctx, *projName); err == nil {
			pid = p.ID
		}
	}
	posts, err := st.ListPosts(ctx, pid, *channel, store.PostKind(*kind), *since, *tail)
	if err != nil {
		fatal("%v", err)
	}
	for _, p := range posts {
		fmt.Printf("#%-4d [%-8s/%-10s] %-14s %s", p.Seq, p.Kind, p.Channel, p.FromEnsemble, p.Body)
		if p.EvidenceRef != "" {
			fmt.Printf("  (ref: %s)", p.EvidenceRef)
		}
		fmt.Println()
	}
}

func cmdInbox(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("inbox", flag.ExitOnError)
	all := fs.Bool("all", false, "include decided escalations")
	_ = fs.Parse(args)
	status := store.EscalationPending
	if *all {
		status = ""
	}
	list, err := st.ListEscalations(ctx, status, 50)
	if err != nil {
		fatal("%v", err)
	}
	if len(list) == 0 {
		fmt.Println("Escalation inbox is clear.")
		return
	}
	for _, e := range list {
		fmt.Printf("[%s] %s (%s) — %s\n  from=%s task=%s rec=%s\n  %s\n",
			e.Status, e.ID, e.Category, e.Title, e.FromEnsemble, e.TaskID, e.Recommended, strings.ReplaceAll(e.Context, "\n", "\n  "))
	}
}

func cmdDecide(ctx context.Context, st *store.Store, args []string) {
	if len(args) < 1 {
		fatal("usage: ensemble decide <esc_id> --approve|--reject [--choice X] [--note ...]")
	}
	id := args[0]
	fs := flag.NewFlagSet("decide", flag.ExitOnError)
	approve := fs.Bool("approve", false, "approve escalation")
	reject := fs.Bool("reject", false, "reject escalation")
	choice := fs.String("choice", "", "selected option")
	note := fs.String("note", "", "decision note")
	_ = fs.Parse(args[1:])
	status := store.EscalationResolved
	if *approve {
		status = store.EscalationApproved
	} else if *reject {
		status = store.EscalationRejected
	}
	if *choice == "" {
		*choice = string(status)
	}
	out, err := st.DecideEscalation(ctx, id, status, *choice, *note)
	if err != nil {
		fatal("%v", err)
	}
	fmt.Printf("Escalation %s -> %s (%s)\n", out.ID, out.Status, out.Decision)
}

func cmdMemory(ctx context.Context, st *store.Store, args []string) {
	if len(args) == 0 {
		fatal("usage: ensemble memory <add|list|render>")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("memory add", flag.ExitOnError)
		projName := fs.String("project", "", "project name or ID")
		cat := fs.String("category", "fact", "goal|fact|decision|pitfall|open_question")
		source := fs.String("source", "", "mandatory provenance (file:line, commit, #seq)")
		content := fs.String("content", "", "memory content")
		_ = fs.Parse(args[1:])
		if *content == "" && fs.NArg() > 0 {
			*content = strings.Join(fs.Args(), " ")
		}
		proj, err := resolveProject(ctx, st, *projName)
		if err != nil {
			fatal("%v", err)
		}
		m, err := st.AddMemory(ctx, store.MemoryItem{
			ProjectID: proj.ID,
			Category:  store.MemoryCategory(*cat),
			Content:   *content,
			SourceRef: *source,
			CreatedBy: "human",
		})
		if err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Saved memory %s -> %s\n", m.ID, st.StateFilePath(proj.Name))
	case "list":
		fs := flag.NewFlagSet("memory list", flag.ExitOnError)
		projName := fs.String("project", "", "project name or ID")
		_ = fs.Parse(args[1:])
		proj, err := resolveProject(ctx, st, *projName)
		if err != nil {
			fatal("%v", err)
		}
		items, err := st.ListMemories(ctx, proj.ID, true)
		if err != nil {
			fatal("%v", err)
		}
		for _, it := range items {
			fmt.Printf("%-14s [%-13s] %s  (source: %s)\n", it.ID, it.Category, it.Content, it.SourceRef)
		}
	case "render":
		fs := flag.NewFlagSet("memory render", flag.ExitOnError)
		projName := fs.String("project", "", "project name or ID")
		_ = fs.Parse(args[1:])
		proj, err := resolveProject(ctx, st, *projName)
		if err != nil {
			fatal("%v", err)
		}
		md, err := st.RenderStateMarkdown(ctx, proj.ID)
		if err != nil {
			fatal("%v", err)
		}
		fmt.Print(md)
	default:
		fatal("unknown memory subcommand: %s", args[0])
	}
}

func cmdSchedule(ctx context.Context, st *store.Store, args []string) {
	if len(args) == 0 {
		fatal("usage: ensemble schedule <add|list|enable|disable|run>")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("schedule add", flag.ExitOnError)
		projName := fs.String("project", "", "project name or ID")
		name := fs.String("name", "", "schedule name")
		every := fs.Duration("every", time.Hour, "run interval (min 1m)")
		role := fs.String("role", "researcher", "role hint")
		sandbox := fs.String("sandbox", "readonly", "sandbox mode")
		prompt := fs.String("prompt", "", "task prompt")
		verify := fs.String("verify", "", "optional verify command")
		_ = fs.Parse(args[1:])
		proj, err := resolveProject(ctx, st, *projName)
		if err != nil {
			fatal("%v", err)
		}
		sc, err := st.CreateSchedule(ctx, store.Schedule{
			ProjectID:   proj.ID,
			Name:        *name,
			IntervalSec: int(every.Seconds()),
			RoleHint:    store.Role(*role),
			SandboxMode: store.SandboxMode(*sandbox),
			Prompt:      *prompt,
			VerifyCmd:   *verify,
		})
		if err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Created schedule %s (%s) every %ds next=%s\n", sc.ID, sc.Name, sc.IntervalSec, sc.NextRunAt.Format(time.RFC3339))
	case "list":
		list, err := st.ListSchedules(ctx)
		if err != nil {
			fatal("%v", err)
		}
		for _, sc := range list {
			fmt.Printf("%-14s enabled=%-5v every=%-6ds @%-10s next=%s  %s\n",
				sc.ID, sc.Enabled, sc.IntervalSec, sc.RoleHint, sc.NextRunAt.Format(time.RFC3339), sc.Name)
		}
	case "enable", "disable":
		if len(args) < 2 {
			fatal("usage: ensemble schedule %s <schedule_id>", args[0])
		}
		if err := st.SetScheduleEnabled(ctx, args[1], args[0] == "enable"); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Schedule %s %sd\n", args[1], args[0])
	case "run":
		if len(args) < 2 {
			fatal("usage: ensemble schedule run <schedule_id>")
		}
		sc, err := st.GetSchedule(ctx, args[1])
		if err != nil {
			fatal("%v", err)
		}
		t, err := st.CreateTask(ctx, store.Task{
			ProjectID:   sc.ProjectID,
			Title:       "[Manual Run] " + sc.Name,
			Description: sc.Prompt,
			RoleHint:    sc.RoleHint,
			SandboxMode: sc.SandboxMode,
			VerifyCmd:   sc.VerifyCmd,
			Priority:    60,
			CreatedBy:   "schedule:" + sc.ID,
		})
		if err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Enqueued task %s from schedule %s\n", t.ID, sc.Name)
	default:
		fatal("unknown schedule subcommand: %s", args[0])
	}
}

func cmdDaemon(st *store.Store, args []string) {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:7337", "HTTP dashboard listen address (empty to disable)")
	runnerName := fs.String("runner", "peer", "worker runner backend (peer|claude|shell)")
	interval := fs.Duration("interval", 2*time.Second, "poll interval")
	maxGlobal := fs.Int("max-global", 8, "max concurrent workers across all projects")
	recall := fs.Bool("recall", true, "enable cold memory recall via `memory` CLI")
	_ = fs.Parse(args)

	var r runner.Runner
	switch *runnerName {
	case "peer":
		r = runner.NewPeerRunner()
	case "claude":
		r = runner.NewClaudeRunner()
	case "shell":
		r = runner.NewShellRunner()
	default:
		fatal("unknown runner %q (use peer|claude|shell)", *runnerName)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	d := daemon.New(st, r, daemon.Config{
		PollInterval: *interval,
		MaxGlobal:    *maxGlobal,
		EnableRecall: *recall,
	}, log.Default())

	if *addr != "" {
		srv := web.NewServer(st, d)
		go func() {
			log.Printf("[ensemble-web] Control plane & Escalation Inbox -> http://%s", *addr)
			if err := srv.ListenAndServe(ctx, *addr); err != nil {
				log.Printf("[ensemble-web] error: %v", err)
			}
		}()
	}

	if err := d.Run(ctx); err != nil {
		fatal("daemon: %v", err)
	}
}

func cmdStatus(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	_ = fs.Parse(args)
	stats, err := st.Stats(ctx)
	if err != nil {
		fatal("%v", err)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(stats, "", "  ")
		fmt.Println(string(b))
		return
	}
	fmt.Printf("Agent Ensemble Home : %s\n", st.HomeDir())
	fmt.Printf("Projects            : %d\n", stats.Projects)
	fmt.Printf("Tasks               : pending=%d running=%d blocked=%d done=%d failed=%d\n",
		stats.PendingTasks, stats.RunningTasks, stats.BlockedTasks, stats.DoneTasks, stats.FailedTasks)
	fmt.Printf("Pending Escalations : %d\n", stats.PendingEscalations)
	fmt.Printf("Board Posts         : %d\n", stats.TotalPosts)
	fmt.Printf("Active Hot Memories : %d\n", stats.ActiveMemories)
	fmt.Printf("Enabled Schedules   : %d\n", stats.EnabledSchedules)
	fmt.Printf("Total Spend (USD)   : $%.4f\n", stats.TotalBudgetUsedUSD)
}

func resolveProject(ctx context.Context, st *store.Store, nameOrID string) (store.Project, error) {
	if nameOrID != "" {
		return st.GetProject(ctx, nameOrID)
	}
	list, err := st.ListProjects(ctx)
	if err != nil {
		return store.Project{}, err
	}
	if len(list) == 1 {
		return list[0], nil
	}
	return store.Project{}, fmt.Errorf("specify --project (found %d registered projects)", len(list))
}
