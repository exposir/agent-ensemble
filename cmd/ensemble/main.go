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
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/guard"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
	"github.com/exposir/agent-ensemble/internal/web"
)

func main() {
	runMain(os.Args[1:])
}

func runMain(args []string) {
	if len(args) < 1 {
		usage()
		os.Exit(1)
	}

	homeDir := store.DefaultHomeDir()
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
	case "goal", "spawn":
		cmdSpawn(ctx, st, cmd, rest)
	case "steer":
		cmdSteer(ctx, st, rest)
	case "wait":
		cmdWait(ctx, st, rest)
	case "runs", "run":
		cmdRuns(ctx, st, rest)
	case "meter":
		cmdMeter(ctx, st, rest)
	case "post":
		cmdPost(ctx, st, rest)
	case "board":
		cmdBoard(ctx, st, rest)
	case "approve":
		cmdApprove(ctx, st, rest)
	case "inbox":
		cmdInbox(ctx, st, rest)
	case "decide":
		cmdDecide(ctx, st, rest)
	case "state":
		cmdState(ctx, st, rest)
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
	fmt.Print(`agent-ensemble v2 — High-Agency local multi-agent runtime (Hard Outer Walls + Live Meter + Runtime Levers)

Usage:
  ensemble [--home DIR] <command> [flags]

Workspace & Host:
  init                                        Initialize ~/.ensemble SQLite WAL store
  project add --name N --path DIR [flags]     Register/update workspace & outer boundaries
  project list                                List registered workspaces
  daemon [--addr 127.0.0.1:7337] [flags]      Start thin host loop + embedded Web UI
  status [--json]                             Show global overview

Live Runtime Levers (usable by both humans and live agents in shell):
  goal|spawn [--project P] [--wait] "<goal>"  Queue a run (enforces max_depth & budget; --wait blocks and prints output)
  steer <run_id> [--wait] "<follow-up>"       Continue an existing run in its same worktree & warm peer session (priority 90)
  wait [--timeout 30m] <run_id...>            Wait for parallel runs to reach terminal state
  runs [list|show|cancel] ...                 Inspect or cancel runs
  meter [--project P] [--run R] [--json]      Print objective one-line resource meter
  post [--project P] [--tag T] "<body...>"    Publish finding/note to shared blackboard
  board [--project P] [--grep Q] [--tail N]   Pull posts from shared blackboard on demand
  approve --title "..." [--exec CMD] [--wait] Request human approval (host executes --exec out-of-band on approval)
  inbox [--all]                               List pending human approvals
  decide <apr_id> --approve|--reject [flags]  Resolve approval (executes --exec on host if approved)
  state [--project P]                         Print path and contents of native STATE.md
  schedule add|list|enable|disable|run ...    Manage recurring autonomous goals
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
		agent := fs.String("agent", "claude", "default agent CLI")
		model := fs.String("model", "", "default model override")
		sb := fs.String("sandbox", "worktree", "sandbox mode (worktree|readonly|orbstack|none)")
		maxPar := fs.Int("max-parallel", 4, "max concurrent runs")
		maxDepth := fs.Int("max-depth", 2, "max recursive spawn depth")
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
			SandboxMode:    store.SandboxMode(*sb),
			MaxParallel:    *maxPar,
			MaxDepth:       *maxDepth,
			MaxBudgetUSD:   *maxBudget,
			ProtectedPaths: protList,
		})
		if err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Registered %s (%s) -> %s [sandbox=%s, parallel=%d, depth=%d, budget=$%.2f, state=%s]\n",
			p.Name, p.ID, p.Path, p.SandboxMode, p.MaxParallel, p.MaxDepth, p.MaxBudgetUSD, st.StateFilePath(p.Name))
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

func cmdSpawn(ctx context.Context, st *store.Store, cmd string, args []string) {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	projName := fs.String("project", os.Getenv("ENSEMBLE_PROJECT"), "project name or ID")
	goal := fs.String("goal", "", "objective for the run")
	label := fs.String("label", "", "optional free-form label (e.g. blind-review, explore-db)")
	sb := fs.String("sandbox", "", "sandbox override (worktree|readonly|orbstack|none)")
	cwdFlag := fs.String("cwd", "", "explicit working directory for readonly/none child runs (defaults to parent worktree when spawning readonly in same project)")
	agent := fs.String("agent", "", "agent CLI override")
	model := fs.String("model", "", "model override")
	verifyCmd := fs.String("verify", "", "optional deterministic verify command")
	prio := fs.Int("priority", 50, "priority (higher runs first)")
	deps := fs.String("depends-on", "", "comma-separated dependency run IDs")
	waitFlag := fs.Bool("wait", false, "block until run completes and print its output")
	timeout := fs.Duration("timeout", 30*time.Minute, "wait timeout when --wait is set")
	_ = fs.Parse(args)

	if *goal == "" && fs.NArg() > 0 {
		*goal = strings.Join(fs.Args(), " ")
	}
	if strings.TrimSpace(*goal) == "" {
		fatal("usage: ensemble %s [--project P] [--label L] [--wait] \"<goal>\"", cmd)
	}

	proj, err := resolveProject(ctx, st, *projName)
	if err != nil {
		fatal("%v", err)
	}

	parentRunID := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
	depth := 0
	createdBy := "human"
	var inheritedWorkDir string
	if *cwdFlag != "" {
		if abs, err := filepath.Abs(*cwdFlag); err == nil {
			inheritedWorkDir = abs
		}
	}
	if parentRunID != "" {
		createdBy = parentRunID
		if pr, err := st.GetRun(ctx, parentRunID); err == nil {
			depth = pr.Depth + 1
			// When a parent inside a worktree spawns a readonly/none child (e.g. blind reviewer)
			// in the same project, default to inspecting the parent's live worktree directly.
			effMode := store.SandboxMode(*sb)
			if effMode == "" {
				effMode = proj.SandboxMode
			}
			if inheritedWorkDir == "" && pr.ProjectID == proj.ID && pr.WorktreePath != "" && (effMode == store.SandboxReadonly || effMode == store.SandboxNone) {
				inheritedWorkDir = pr.WorktreePath
			}
		} else if dStr := os.Getenv("ENSEMBLE_DEPTH"); dStr != "" {
			if pd, err := strconv.Atoi(dStr); err == nil {
				depth = pd + 1
			}
		}
	}

	policy := guard.Policy{
		HomeDir:        st.HomeDir(),
		ProtectedPaths: proj.ProtectedPaths,
		MaxDepth:       proj.MaxDepth,
		MaxBudgetUSD:   proj.MaxBudgetUSD,
	}
	if err := policy.CheckDepth(depth); err != nil {
		fatal("%v", err)
	}
	if err := policy.CheckBudget(proj.BudgetUsedUSD); err != nil {
		fatal("%v", err)
	}

	var depList []string
	for _, d := range strings.Split(*deps, ",") {
		if s := strings.TrimSpace(d); s != "" {
			depList = append(depList, s)
		}
	}

	r, err := st.CreateRun(ctx, store.Run{
		ProjectID:    proj.ID,
		ParentRunID:  parentRunID,
		Depth:        depth,
		Label:        *label,
		Goal:         *goal,
		SandboxMode:  store.SandboxMode(*sb),
		WorktreePath: inheritedWorkDir,
		AgentCLI:     *agent,
		Model:        *model,
		VerifyCmd:    *verifyCmd,
		Priority:     *prio,
		DependsOn:    depList,
		CreatedBy:    createdBy,
	})
	if err != nil {
		fatal("%v", err)
	}

	if !*waitFlag {
		fmt.Printf("%s\n", r.ID)
		return
	}

	res, err := waitForRuns(ctx, st, []string{r.ID}, *timeout)
	if err != nil {
		fatal("%v", err)
	}
	final := res[0]
	if final.Status != store.RunDone {
		fmt.Fprintf(os.Stderr, "run %s ended with status=%s error=%s\n", final.ID, final.Status, final.LastError)
		if final.Output != "" {
			fmt.Println(final.Output)
		}
		os.Exit(2)
	}
	fmt.Println(final.Output)
}

func cmdSteer(ctx context.Context, st *store.Store, args []string) {
	if len(args) < 1 {
		fatal("usage: ensemble steer <run_id> [--wait] [--timeout 30m] \"<follow-up>\"")
	}
	id := args[0]
	fs := flag.NewFlagSet("steer", flag.ExitOnError)
	waitFlag := fs.Bool("wait", false, "block until steered turn completes")
	timeout := fs.Duration("timeout", 30*time.Minute, "wait timeout")
	_ = fs.Parse(args[1:])
	msg := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if msg == "" {
		fatal("steer message is required")
	}
	r, err := st.SteerRun(ctx, id, msg)
	if err != nil {
		fatal("%v", err)
	}
	if !*waitFlag {
		fmt.Printf("Steered %s (priority=%d, worktree=%s)\n", r.ID, r.Priority, r.WorktreePath)
		return
	}
	res, err := waitForRuns(ctx, st, []string{r.ID}, *timeout)
	if err != nil {
		fatal("%v", err)
	}
	final := res[0]
	if final.Status != store.RunDone {
		fmt.Fprintf(os.Stderr, "run %s ended with status=%s error=%s\n", final.ID, final.Status, final.LastError)
		if final.Output != "" {
			fmt.Println(final.Output)
		}
		os.Exit(2)
	}
	fmt.Println(final.Output)
}

func cmdWait(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("wait", flag.ExitOnError)
	timeout := fs.Duration("timeout", 30*time.Minute, "max wait duration")
	asJSON := fs.Bool("json", false, "output JSON array")
	_ = fs.Parse(args)
	ids := fs.Args()
	if len(ids) == 0 {
		fatal("usage: ensemble wait [--timeout 30m] <run_id...>")
	}
	res, err := waitForRuns(ctx, st, ids, *timeout)
	if err != nil {
		fatal("%v", err)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		return
	}
	failed := false
	for _, r := range res {
		fmt.Printf("=== %s [%s] (%dms) ===\n%s\n", r.ID, r.Status, r.DurationMS, r.Output)
		if r.LastError != "" {
			fmt.Printf("error: %s\n", r.LastError)
		}
		if r.Status != store.RunDone {
			failed = true
		}
	}
	if failed {
		os.Exit(2)
	}
}

func waitForRuns(ctx context.Context, st *store.Store, ids []string, timeout time.Duration) ([]store.Run, error) {
	deadline := time.Now().Add(timeout)
	for {
		out := make([]store.Run, 0, len(ids))
		allDone := true
		for _, id := range ids {
			r, err := st.GetRun(ctx, id)
			if err != nil {
				return nil, err
			}
			out = append(out, r)
			if !r.Status.IsTerminal() {
				allDone = false
			}
		}
		if allDone {
			return out, nil
		}
		if time.Now().After(deadline) {
			return out, fmt.Errorf("timed out waiting for runs %v", ids)
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func cmdRuns(ctx context.Context, st *store.Store, args []string) {
	sub := "list"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}
	switch sub {
	case "list":
		fs := flag.NewFlagSet("runs list", flag.ExitOnError)
		projName := fs.String("project", "", "project filter")
		status := fs.String("status", "", "status filter")
		limit := fs.Int("limit", 40, "limit")
		_ = fs.Parse(rest)
		var pid string
		if *projName != "" {
			if p, err := st.GetProject(ctx, *projName); err == nil {
				pid = p.ID
			}
		}
		list, err := st.ListRuns(ctx, pid, store.RunStatus(*status), *limit)
		if err != nil {
			fatal("%v", err)
		}
		for _, r := range list {
			goalLine := strings.ReplaceAll(r.Goal, "\n", " ")
			if len(goalLine) > 72 {
				goalLine = goalLine[:72] + "..."
			}
			fmt.Printf("%-13s %-16s d=%d %-14s %s\n", r.ID, r.Status, r.Depth, r.Label, goalLine)
		}
	case "show":
		if len(rest) < 1 {
			fatal("usage: ensemble runs show <run_id>")
		}
		r, err := st.GetRun(ctx, rest[0])
		if err != nil {
			fatal("%v", err)
		}
		b, _ := json.MarshalIndent(r, "", "  ")
		fmt.Println(string(b))
	case "cancel":
		if len(rest) < 1 {
			fatal("usage: ensemble runs cancel <run_id>")
		}
		if err := st.UpdateRunStatus(ctx, rest[0], store.RunCancelled, "", "", "", "cancelled by human", 0, 0); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Cancelled %s\n", rest[0])
	default:
		fatal("unknown runs subcommand: %s", sub)
	}
}

func cmdMeter(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("meter", flag.ExitOnError)
	projName := fs.String("project", os.Getenv("ENSEMBLE_PROJECT"), "project name or ID")
	runID := fs.String("run", os.Getenv("ENSEMBLE_RUN_ID"), "run ID")
	asJSON := fs.Bool("json", false, "output JSON")
	_ = fs.Parse(args)
	proj, err := resolveProject(ctx, st, *projName)
	if err != nil {
		fatal("%v", err)
	}
	m, err := st.GetMeter(ctx, proj.ID, *runID)
	if err != nil {
		fatal("%v", err)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(m, "", "  ")
		fmt.Println(string(b))
		return
	}
	fmt.Println(runner.FormatMeter(m))
}

func cmdPost(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("post", flag.ExitOnError)
	projName := fs.String("project", os.Getenv("ENSEMBLE_PROJECT"), "project name or ID")
	channel := fs.String("channel", "global", "channel name")
	tag := fs.String("tag", "", "optional free-form tag (e.g. finding, decision, blocker)")
	ref := fs.String("ref", "", "optional evidence ref (file:line, commit, URL)")
	body := fs.String("body", "", "message body")
	_ = fs.Parse(args)
	if *body == "" && fs.NArg() > 0 {
		*body = strings.Join(fs.Args(), " ")
	}
	var pid string
	if *projName != "" {
		if p, err := st.GetProject(ctx, *projName); err == nil {
			pid = p.ID
		}
	}
	from := os.Getenv("ENSEMBLE_RUN_ID")
	if from == "" {
		from = "human"
	}
	p, err := st.PostMessage(ctx, store.Post{
		ProjectID: pid,
		Channel:   *channel,
		FromRun:   from,
		Tag:       *tag,
		Ref:       *ref,
		Body:      *body,
	})
	if err != nil {
		fatal("%v", err)
	}
	fmt.Printf("#%d\n", p.Seq)
}

func cmdBoard(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("board", flag.ExitOnError)
	projName := fs.String("project", "", "project filter")
	channel := fs.String("channel", "", "channel filter")
	tag := fs.String("tag", "", "tag filter")
	grep := fs.String("grep", "", "substring search across body/ref/tag")
	since := fs.Int64("since", 0, "since seq")
	tail := fs.Int("tail", 30, "limit")
	asJSON := fs.Bool("json", false, "output JSON")
	_ = fs.Parse(args)
	var pid string
	if *projName != "" {
		if p, err := st.GetProject(ctx, *projName); err == nil {
			pid = p.ID
		}
	}
	posts, err := st.ListPosts(ctx, pid, *channel, *tag, *grep, *since, *tail)
	if err != nil {
		fatal("%v", err)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(posts, "", "  ")
		fmt.Println(string(b))
		return
	}
	for _, p := range posts {
		tagStr := ""
		if p.Tag != "" {
			tagStr = "#" + p.Tag + " "
		}
		fmt.Printf("#%-4d [%-10s] %-13s %s%s", p.Seq, p.Channel, p.FromRun, tagStr, p.Body)
		if p.Ref != "" {
			fmt.Printf("  (ref: %s)", p.Ref)
		}
		fmt.Println()
	}
}

func cmdApprove(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("approve", flag.ExitOnError)
	projName := fs.String("project", os.Getenv("ENSEMBLE_PROJECT"), "project name or ID")
	category := fs.String("category", "external_write", "category (external_write|destructive_op|arch_choice|other)")
	title := fs.String("title", "", "short approval title")
	contextStr := fs.String("context", "", "concise context for human decision")
	options := fs.String("options", "", "pipe-separated options (e.g. 'A (Recommended): ...|B: ...')")
	recommend := fs.String("recommend", "A", "single recommended option")
	execCmd := fs.String("exec", "", "optional command for the HOST to execute upon human approval")
	execDir := fs.String("dir", "", "working dir for --exec (defaults to current directory)")
	waitFlag := fs.Bool("wait", false, "block until human decides and return JSON result")
	timeout := fs.Duration("timeout", 24*time.Hour, "wait timeout")
	_ = fs.Parse(args)

	if *title == "" && fs.NArg() > 0 {
		*title = strings.Join(fs.Args(), " ")
	}
	var pid string
	if *projName != "" {
		if p, err := st.GetProject(ctx, *projName); err == nil {
			pid = p.ID
		}
	}
	if *execCmd != "" && *execDir == "" {
		*execDir, _ = os.Getwd()
	}
	var optList []string
	if *options != "" {
		for _, o := range strings.Split(*options, "|") {
			if s := strings.TrimSpace(o); s != "" {
				optList = append(optList, s)
			}
		}
	}
	apr, err := st.CreateApproval(ctx, store.Approval{
		ProjectID:   pid,
		RunID:       os.Getenv("ENSEMBLE_RUN_ID"),
		Category:    *category,
		Title:       *title,
		Context:     *contextStr,
		Options:     optList,
		Recommended: *recommend,
		ExecCmd:     *execCmd,
		ExecDir:     *execDir,
	})
	if err != nil {
		fatal("%v", err)
	}
	if !*waitFlag {
		fmt.Println(apr.ID)
		return
	}

	deadline := time.Now().Add(*timeout)
	for {
		cur, err := st.GetApproval(ctx, apr.ID)
		if err != nil {
			fatal("%v", err)
		}
		if cur.Status != store.ApprovalPending {
			b, _ := json.MarshalIndent(cur, "", "  ")
			fmt.Println(string(b))
			if cur.Status == store.ApprovalRejected {
				os.Exit(2)
			}
			return
		}
		if time.Now().After(deadline) {
			fatal("timed out waiting for approval %s", apr.ID)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func cmdInbox(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("inbox", flag.ExitOnError)
	all := fs.Bool("all", false, "show decided approvals too")
	_ = fs.Parse(args)
	status := store.ApprovalPending
	if *all {
		status = ""
	}
	list, err := st.ListApprovals(ctx, status, 50)
	if err != nil {
		fatal("%v", err)
	}
	if len(list) == 0 {
		fmt.Println("Approval inbox is clear.")
		return
	}
	for _, a := range list {
		fmt.Printf("[%s] %s (%s) — %s\n  run=%s recommend=%s\n", a.Status, a.ID, a.Category, a.Title, a.RunID, a.Recommended)
		if a.Context != "" {
			fmt.Printf("  context: %s\n", a.Context)
		}
		if a.ExecCmd != "" {
			fmt.Printf("  host_exec: `%s` (dir: %s)\n", a.ExecCmd, a.ExecDir)
		}
	}
}

func cmdDecide(ctx context.Context, st *store.Store, args []string) {
	if len(args) < 1 {
		fatal("usage: ensemble decide <apr_id> --approve|--reject [--choice X] [--note ...]")
	}
	id := args[0]
	fs := flag.NewFlagSet("decide", flag.ExitOnError)
	approve := fs.Bool("approve", false, "approve request")
	reject := fs.Bool("reject", false, "reject request")
	choice := fs.String("choice", "", "chosen option")
	note := fs.String("note", "", "decision note")
	_ = fs.Parse(args[1:])

	apr, err := st.GetApproval(ctx, id)
	if err != nil {
		fatal("%v", err)
	}
	status := store.ApprovalApproved
	if *reject {
		status = store.ApprovalRejected
	} else if !*approve {
		fatal("specify --approve or --reject")
	}
	if *choice == "" {
		if status == store.ApprovalApproved && apr.Recommended != "" {
			*choice = apr.Recommended
		} else {
			*choice = string(status)
		}
	}

	var execOut string
	if status == store.ApprovalApproved && apr.ExecCmd != "" {
		out, execErr := sandbox.ExecuteApprovedOnHost(ctx, apr.ExecDir, apr.ExecCmd)
		execOut = out
		if execErr != nil {
			execOut = strings.TrimSpace(out + "\n(host exec error: " + execErr.Error() + ")")
		}
	}

	out, err := st.DecideApproval(ctx, id, status, *choice, *note, execOut)
	if err != nil {
		fatal("%v", err)
	}
	fmt.Printf("Approval %s -> %s (%s)\n", out.ID, out.Status, out.Decision)
	if out.ExecOutput != "" {
		fmt.Printf("Host exec output:\n%s\n", out.ExecOutput)
	}
}

func cmdState(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("state", flag.ExitOnError)
	projName := fs.String("project", os.Getenv("ENSEMBLE_PROJECT"), "project name or ID")
	pathOnly := fs.Bool("path", false, "print only file path")
	_ = fs.Parse(args)
	proj, err := resolveProject(ctx, st, *projName)
	if err != nil {
		fatal("%v", err)
	}
	path, err := st.EnsureStateFile(proj)
	if err != nil {
		fatal("%v", err)
	}
	if *pathOnly {
		fmt.Println(path)
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		fatal("%v", err)
	}
	fmt.Printf("# Path: %s\n\n%s", path, string(b))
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
		label := fs.String("label", "", "optional label")
		sb := fs.String("sandbox", "readonly", "sandbox mode")
		goal := fs.String("goal", "", "recurring goal")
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
			Label:       *label,
			SandboxMode: store.SandboxMode(*sb),
			Goal:        *goal,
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
			fmt.Printf("%-13s enabled=%-5v every=%-6ds next=%s  %s\n",
				sc.ID, sc.Enabled, sc.IntervalSec, sc.NextRunAt.Format(time.RFC3339), sc.Name)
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
		r, err := st.CreateRun(ctx, store.Run{
			ProjectID:   sc.ProjectID,
			Label:       "manual:" + sc.Name,
			Goal:        sc.Goal,
			SandboxMode: sc.SandboxMode,
			VerifyCmd:   sc.VerifyCmd,
			Priority:    60,
			CreatedBy:   "schedule:" + sc.ID,
		})
		if err != nil {
			fatal("%v", err)
		}
		fmt.Println(r.ID)
	default:
		fatal("unknown schedule subcommand: %s", args[0])
	}
}

func cmdDaemon(st *store.Store, args []string) {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:7337", "HTTP control plane listen address (empty to disable)")
	runnerName := fs.String("runner", "peer", "worker runner backend (peer|claude|shell)")
	interval := fs.Duration("interval", 1*time.Second, "poll interval")
	maxGlobal := fs.Int("max-global", 8, "max concurrent runs globally")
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
	}, log.Default())

	if *addr != "" {
		srv := web.NewServer(st, d)
		go func() {
			log.Printf("[ensemble-web] Control plane & Approval Inbox -> http://%s", *addr)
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
	fmt.Printf("Runs                : pending=%d running=%d waiting_approval=%d done=%d failed=%d\n",
		stats.PendingRuns, stats.RunningRuns, stats.WaitingRuns, stats.DoneRuns, stats.FailedRuns)
	fmt.Printf("Pending Approvals   : %d\n", stats.PendingApprovals)
	fmt.Printf("Board Posts         : %d\n", stats.TotalPosts)
	fmt.Printf("Enabled Schedules   : %d\n", stats.EnabledSchedules)
	fmt.Printf("Total Spend (USD)   : $%.4f\n", stats.TotalSpendUSD)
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
