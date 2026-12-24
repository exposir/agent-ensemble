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
	"github.com/exposir/agent-ensemble/internal/service"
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
	case "team":
		cmdTeamCommand(ctx, st, rest)
	case "peers", "peer":
		cmdPeers(ctx, st, rest)
	case "task", "tasks":
		cmdTask(ctx, st, rest)
	case "msg", "mail":
		cmdMsg(ctx, st, rest)
	case "steer":
		cmdSteer(ctx, st, rest)
	case "ask-peer":
		cmdAskPeer(ctx, st, rest)
	case "decide-team":
		cmdDecideTeam(ctx, st, rest)
	case "wait":
		cmdWait(ctx, st, rest)
	case "runs", "run":
		cmdRuns(ctx, st, rest)
	case "logs", "log":
		cmdLogs(ctx, st, rest)
	case "diff":
		cmdDiff(ctx, st, rest)
	case "land":
		cmdLand(ctx, st, rest)
	case "clean":
		cmdClean(ctx, st, rest)
	case "gc":
		cmdGC(ctx, st, rest)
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
	case "config":
		cmdConfig(ctx, st, rest)
	case "state":
		cmdState(ctx, st, rest)
	case "schedule":
		cmdSchedule(ctx, st, rest)
	case "service":
		cmdService(st, rest)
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
	fmt.Print(`agent-ensemble — Local multi-agent runtime (Hard Outer Walls + Live Meter + Runtime Levers)

Usage:
  ensemble [--home DIR] <command> [flags]

Workspace & Host:
  init                                        Initialize ~/.ensemble SQLite WAL store
  project add --name N --path DIR [flags]     Register/update workspace (defaults: peer + claude + group/deepseek1214)
  project sync [--root DIR]                   Auto-discover & register git repositories under DIR
  project list                                List registered workspaces
  daemon [--addr 127.0.0.1:7337] [flags]      Start thin host loop + embedded Web UI
  service <install|uninstall|status|plist>    Manage macOS launchd background daemon
  status [--json]                             Show global overview

Live Runtime Levers (usable by both humans and live agents in shell):
  team|goal|spawn [--project P] "<goal>"      Queue an autonomous run (root defaults to flat peer-to-peer team; spawn is async by default)
  peers [--root RUN] [--json]                 List live team roster (lead + persistent teammates & statuses)
  task add|list|claim|done|fail [flags]       Shared team task list with --blocked-by dependencies & atomic self-claiming
  msg send|broadcast|inbox [flags]            Direct peer-to-peer mailbox messaging (auto-wakes idle recipients)
  team close [--summary "..."]                Close an active team and transition all idle peers cleanly to done
  ask-peer <teammate_id> "<challenge>"        Legacy sync peer challenge (prefer 'msg send' for flat async peer-to-peer mesh)
  decide-team --chosen "..." --rejected "..." Record the team's converged autonomous decision (and append to STATE.md)
  steer <run_id> [--wait] "<follow-up>"       Continue a finished run in its same worktree & warm session (priority 90)
  wait [--timeout 30m] <run_id...>            Wait for parallel runs to reach terminal state
  runs [list|show|cancel] ...                 Inspect or cancel runs (kills active subprocess group)
  logs <run_id> [-f]                          Read or follow live stdout/stderr & peer stream of a run
  diff <run_id> [--stat] [--json]             Inspect committed + uncommitted + untracked changes in run worktree
  land <run_id> [--message M] [--keep]        [Human-only] Merge run worktree locally into target repo (never pushes)
  clean <run_id> [--force]                    [Human-only] Remove a finished run's managed worktree
  gc [--project P] [--force]                  [Human-only] Garbage-collect clean/merged terminal worktrees
  meter [--project P] [--run R] [--json]      Print objective one-line resource meter
  post [--kind K] [--tag T] "<body...>"       Publish hypothesis/critique/rebuttal/note to shared blackboard
  board [--root RUN] [--grep Q] [--tail N]    Pull posts from shared blackboard or team debate room
  approve --title "..." [--exec CMD] [--wait] Request human approval (host executes --exec out-of-band on approval)
  inbox [--all]                               List pending human approvals
  decide <apr_id> --approve|--reject [flags]  Resolve approval (executes --exec on host if approved)
  config approval-mode [auto|manual]          Get or set approval mode (default: auto, Claude Code Auto Mode)
  state [--project P]                         Print path and contents of native STATE.md
  schedule add|list|enable|disable|run ...    Manage recurring autonomous goals
`)
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", a...)
	os.Exit(1)
}

func requireHumanOperator(cmdName string) {
	if caller := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID")); caller != "" {
		fmt.Fprintf(os.Stderr, "[ensemble-guard] BLOCKED: 'ensemble %s' is restricted to human operators outside agent sandboxes (caller=%s).\n", cmdName, caller)
		os.Exit(126)
	}
}

func cmdProject(ctx context.Context, st *store.Store, args []string) {
	if len(args) == 0 {
		fatal("usage: ensemble project <add|sync|list>")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("project add", flag.ExitOnError)
		name := fs.String("name", "", "project name")
		path := fs.String("path", ".", "workspace directory")
		agent := fs.String("agent", store.DefaultAgent, "default peer agent CLI (claude|codex|pi|opencode|qoder|dst)")
		model := fs.String("model", store.DefaultModel, "default model (default: group/deepseek1214)")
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
		fmt.Printf("Registered %s (%s) -> %s [agent=%s, model=%s, sandbox=%s, parallel=%d, depth=%d, budget=$%.2f]\n",
			p.Name, p.ID, p.Path, p.DefaultAgent, p.DefaultModel, p.SandboxMode, p.MaxParallel, p.MaxDepth, p.MaxBudgetUSD)
	case "sync":
		fs := flag.NewFlagSet("project sync", flag.ExitOnError)
		root := fs.String("root", ".", "parent directory containing git repositories")
		agent := fs.String("agent", store.DefaultAgent, "default peer agent CLI for newly discovered repos")
		model := fs.String("model", store.DefaultModel, "default model for newly discovered repos")
		sb := fs.String("sandbox", "worktree", "default sandbox mode")
		maxBudget := fs.Float64("max-budget", 20.0, "default max USD budget")
		_ = fs.Parse(args[1:])
		absRoot, err := filepath.Abs(*root)
		if err != nil {
			fatal("%v", err)
		}
		entries, err := os.ReadDir(absRoot)
		if err != nil {
			fatal("read root %s: %v", absRoot, err)
		}
		added, existed := 0, 0
		registerIfGit := func(dirPath string) {
			if _, err := os.Stat(filepath.Join(dirPath, ".git")); err != nil {
				return
			}
			repoName := filepath.Base(dirPath)
			if _, err := st.GetProjectByName(ctx, repoName); err == nil {
				existed++
				return
			}
			if _, err := st.UpsertProject(ctx, store.Project{
				Name:         repoName,
				Path:         dirPath,
				DefaultAgent: *agent,
				DefaultModel: *model,
				SandboxMode:  store.SandboxMode(*sb),
				MaxParallel:  4,
				MaxDepth:     2,
				MaxBudgetUSD: *maxBudget,
			}); err == nil {
				added++
				fmt.Printf("+ %-22s -> %s (%s / %s)\n", repoName, dirPath, *agent, *model)
			}
		}
		registerIfGit(absRoot)
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			registerIfGit(filepath.Join(absRoot, e.Name()))
		}
		fmt.Printf("Sync complete: added=%d existing=%d\n", added, existed)
	case "list":
		list, err := st.ListProjects(ctx)
		if err != nil {
			fatal("%v", err)
		}
		for _, p := range list {
			fmt.Printf("%-20s %-13s agent=%-7s model=%-20s sandbox=%-9s spend=$%.2f/$%.2f  %s\n",
				p.Name, p.ID, p.DefaultAgent, p.DefaultModel, p.SandboxMode, p.BudgetUsedUSD, p.MaxBudgetUSD, p.Path)
		}
	default:
		fatal("unknown project subcommand: %s", args[0])
	}
}

func cmdSpawn(ctx context.Context, st *store.Store, cmd string, args []string) {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	projName := fs.String("project", os.Getenv("ENSEMBLE_PROJECT"), "project name or ID")
	goal := fs.String("goal", "", "objective for the run")
	label := fs.String("label", "", "optional free-form label (e.g. blind-review, skeptic-auditor)")
	modeFlag := fs.String("mode", "", "execution mode (team|solo; root defaults to team, child defaults to solo)")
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

	runMode := store.RunMode(*modeFlag)
	if cmd == "team" && runMode == "" {
		runMode = store.RunModeTeam
	}

	r, err := st.CreateRun(ctx, store.Run{
		ProjectID:    proj.ID,
		ParentRunID:  parentRunID,
		Depth:        depth,
		Mode:         runMode,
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
	if final.Status != store.RunDone && final.Status != store.RunIdle {
		fmt.Fprintf(os.Stderr, "run %s ended with status=%s error=%s\n", final.ID, final.Status, final.LastError)
		if final.Output != "" {
			fmt.Println(final.Output)
		}
		os.Exit(2)
	}
	fmt.Println(final.Output)
}

// cmdAskPeer sends a cross-examination challenge/question to a teammate run, wakes its warm
// session with recent team debate context, records both critique and rebuttal on the team stream,
// and prints the teammate's rebuttal.
func cmdAskPeer(ctx context.Context, st *store.Store, args []string) {
	if len(args) < 1 {
		fatal("usage: ensemble ask-peer <teammate_run_id> [--kind critique|question] [--wait=true] \"<message>\"")
	}
	targetID := args[0]
	fs := flag.NewFlagSet("ask-peer", flag.ExitOnError)
	kind := fs.String("kind", "critique", "message kind (critique|question)")
	ref := fs.String("ref", "", "optional file:line evidence reference")
	waitFlag := fs.Bool("wait", true, "wait for teammate's rebuttal turn to complete")
	timeout := fs.Duration("timeout", 20*time.Minute, "wait timeout")
	_ = fs.Parse(args[1:])

	msg := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if msg == "" {
		fatal("ask-peer message is required")
	}

	target, err := st.GetRun(ctx, targetID)
	if err != nil {
		fatal("target run %s: %v", targetID, err)
	}
	// If target is still finishing its previous turn, wait for it before waking it.
	if !target.Status.IsTerminal() {
		waited, werr := waitForRuns(ctx, st, []string{target.ID}, *timeout)
		if werr != nil {
			fatal("%v", werr)
		}
		target = waited[0]
	}

	callerID := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
	callerName := callerID
	if callerID != "" {
		if cr, err := st.GetRun(ctx, callerID); err == nil && cr.Label != "" {
			callerName = fmt.Sprintf("%s(%s)", cr.Label, cr.ID)
		}
	} else {
		callerName = "team-lead"
	}
	targetName := target.ID
	if target.Label != "" {
		targetName = fmt.Sprintf("%s(%s)", target.Label, target.ID)
	}
	rootID := st.ResolveRootRunID(ctx, target.ID)
	channel := "team:" + rootID

	// 1. Record outgoing peer critique/challenge on the team debate stream.
	_, _ = st.PostMessage(ctx, store.Post{
		ProjectID: target.ProjectID,
		RootRunID: rootID,
		Channel:   channel,
		FromRun:   callerName,
		ToRun:     targetName,
		Kind:      *kind,
		Tag:       *kind,
		Ref:       *ref,
		Body:      msg,
	})

	// 2. Include recent team debate context so the woken teammate sees sibling evidence.
	recent, _ := st.ListTeamPosts(ctx, rootID)
	var promptBuf strings.Builder
	if len(recent) > 0 {
		promptBuf.WriteString("### Recent Team Discussion Context\n")
		startIdx := 0
		if len(recent) > 8 {
			startIdx = len(recent) - 8
		}
		for _, p := range recent[startIdx:] {
			toStr := ""
			if p.ToRun != "" {
				toStr = " -> " + p.ToRun
			}
			fmt.Fprintf(&promptBuf, "- [%s] %s%s: %s\n", p.Kind, p.FromRun, toStr, trimLine(p.Body, 280))
		}
		promptBuf.WriteString("\n")
	}
	promptBuf.WriteString("### Direct Challenge / Question\n")
	promptBuf.WriteString(msg)

	if _, err := st.SteerRunByActor(ctx, target.ID, "peer:"+callerName, promptBuf.String(), false); err != nil {
		fatal("%v", err)
	}
	if !*waitFlag {
		fmt.Printf("Challenged %s\n", target.ID)
		return
	}

	res, err := waitForRuns(ctx, st, []string{target.ID}, *timeout)
	if err != nil {
		fatal("%v", err)
	}
	final := res[0]
	rebuttal := strings.TrimSpace(final.Output)
	if rebuttal != "" {
		_, _ = st.PostMessage(ctx, store.Post{
			ProjectID: target.ProjectID,
			RootRunID: rootID,
			Channel:   channel,
			FromRun:   targetName,
			ToRun:     callerName,
			Kind:      "rebuttal",
			Tag:       "rebuttal",
			Body:      rebuttal,
		})
	}
	if final.Status != store.RunDone {
		fmt.Fprintf(os.Stderr, "peer %s ended with status=%s error=%s\n", final.ID, final.Status, final.LastError)
		if rebuttal != "" {
			fmt.Println(rebuttal)
		}
		os.Exit(2)
	}
	fmt.Println(rebuttal)
}

// cmdDecideTeam records the team's converged autonomous decision on the blackboard & STATE.md
// without interrupting or waiting on a human.
func cmdDecideTeam(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("decide-team", flag.ExitOnError)
	projName := fs.String("project", os.Getenv("ENSEMBLE_PROJECT"), "project name or ID")
	rootFlag := fs.String("root", os.Getenv("ENSEMBLE_ROOT_RUN_ID"), "root run ID")
	title := fs.String("title", "", "short decision title")
	chosen := fs.String("chosen", "", "winning decision / plan")
	rejected := fs.String("rejected", "", "falsified alternatives and why they were rejected")
	ref := fs.String("ref", "", "supporting file:line, benchmark, or test reference")
	_ = fs.Parse(args)

	if *chosen == "" && fs.NArg() > 0 {
		*chosen = strings.Join(fs.Args(), " ")
	}
	if strings.TrimSpace(*chosen) == "" {
		fatal("usage: ensemble decide-team --chosen \"<winning plan>\" [--rejected \"<falsified options>\"] [--ref \"file:line\"]")
	}

	callerID := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
	rootID := strings.TrimSpace(*rootFlag)
	if rootID == "" && callerID != "" {
		rootID = st.ResolveRootRunID(ctx, callerID)
	}
	var pid string
	var proj store.Project
	if *projName != "" {
		if p, err := st.GetProject(ctx, *projName); err == nil {
			proj = p
			pid = p.ID
		}
	} else if rootID != "" {
		if rr, err := st.GetRun(ctx, rootID); err == nil {
			if p, err := st.GetProject(ctx, rr.ProjectID); err == nil {
				proj = p
				pid = p.ID
			}
		}
	}

	var body strings.Builder
	if strings.TrimSpace(*title) != "" {
		fmt.Fprintf(&body, "结论标题：%s\n", strings.TrimSpace(*title))
	}
	fmt.Fprintf(&body, "最终决策：%s", strings.TrimSpace(*chosen))
	if strings.TrimSpace(*rejected) != "" {
		fmt.Fprintf(&body, "\n排除方案与依据：%s", strings.TrimSpace(*rejected))
	}

	channel := "decisions"
	if rootID != "" {
		channel = "team:" + rootID
	}
	from := callerID
	if from == "" {
		from = "team-lead"
	}
	post, err := st.PostMessage(ctx, store.Post{
		ProjectID: pid,
		RootRunID: rootID,
		Channel:   channel,
		FromRun:   from,
		Kind:      "decision",
		Tag:       "decision",
		Ref:       strings.TrimSpace(*ref),
		Body:      body.String(),
	})
	if err != nil {
		fatal("%v", err)
	}

	// Also append durable decision summary to project STATE.md if project is resolved.
	if proj.Name != "" {
		if statePath, err := st.EnsureStateFile(proj); err == nil {
			entry := fmt.Sprintf("\n- [%s] (%s) %s", time.Now().Format("2006-01-02 15:04"), from, strings.TrimSpace(*chosen))
			if strings.TrimSpace(*ref) != "" {
				entry += fmt.Sprintf(" (`%s`)", strings.TrimSpace(*ref))
			}
			entry += "\n"
			if f, err := os.OpenFile(statePath, os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
				_, _ = f.WriteString(entry)
				_ = f.Close()
			}
		}
	}

	fmt.Printf("Recorded autonomous decision #%d\n", post.Seq)
}

func trimLine(s string, maxLen int) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	if len(s) > maxLen {
		return s[:maxLen] + "..."
	}
	return s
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
	if final.Status != store.RunDone && final.Status != store.RunIdle {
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
			turnSettled := r.Status == store.RunIdle && len(r.Turns) > 0 && r.Turns[len(r.Turns)-1].FinishedAt != nil
			if !r.Status.IsTerminal() && !turnSettled {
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
			basePrompt := r.Goal
			if len(r.Turns) > 0 && r.Turns[0].Prompt != "" {
				basePrompt = r.Turns[0].Prompt
			}
			goalLine := strings.ReplaceAll(basePrompt, "\n", " ")
			if len(goalLine) > 68 {
				goalLine = goalLine[:68] + "..."
			}
			turnBadge := ""
			if len(r.Turns) > 1 {
				turnBadge = fmt.Sprintf(" [%dt]", len(r.Turns))
			}
			fmt.Printf("%-13s %-16s d=%d %-14s %s%s\n", r.ID, r.Status, r.Depth, r.Label, goalLine, turnBadge)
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

func cmdLogs(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("logs", flag.ExitOnError)
	follow := fs.Bool("f", false, "follow live output until run finishes")
	maxBytes := fs.Int("bytes", 32768, "max tail bytes")
	_ = fs.Parse(args)
	if fs.NArg() < 1 {
		fatal("usage: ensemble logs [-f] <run_id>")
	}
	id := fs.Arg(0)

	lastPrinted := ""
	for {
		r, err := st.GetRun(ctx, id)
		if err != nil {
			fatal("%v", err)
		}
		text := runner.ReadLiveLog(st.HomeDir(), "", r.ID, !r.Status.IsTerminal(), *maxBytes)
		if text == "" && r.Output != "" {
			text = r.Output
		}
		if text != lastPrinted {
			if strings.HasPrefix(text, lastPrinted) && lastPrinted != "" {
				fmt.Print(text[len(lastPrinted):])
				if !strings.HasSuffix(text, "\n") {
					fmt.Println()
				}
			} else if text != "" {
				fmt.Println(text)
			}
			lastPrinted = text
		}
		if !*follow || r.Status.IsTerminal() {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func cmdDiff(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("diff", flag.ExitOnError)
	statOnly := fs.Bool("stat", false, "show diffstat only")
	asJSON := fs.Bool("json", false, "output JSON report")
	_ = fs.Parse(args)
	if fs.NArg() < 1 {
		fatal("usage: ensemble diff [--stat] [--json] <run_id>")
	}
	r, err := st.GetRun(ctx, fs.Arg(0))
	if err != nil {
		fatal("%v", err)
	}
	var repoRoot string
	if proj, err := st.GetProject(ctx, r.ProjectID); err == nil {
		repoRoot = proj.Path
	}
	rep, err := sandbox.InspectDiff(ctx, repoRoot, r.WorktreePath, r.BranchName, *statOnly)
	if err != nil {
		fatal("%v", err)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(b))
		return
	}
	if !rep.Exists {
		fmt.Printf("Run %s has no active worktree on disk.\n", r.ID)
		return
	}
	if !rep.HasChanges {
		fmt.Printf("Worktree %s (%s) is clean (0 changes vs %s).\n", rep.WorkDir, rep.BranchName, rep.BaseRef)
		return
	}
	fmt.Printf("# Worktree: %s (branch=%s, commits_ahead=%d, uncommitted=%d)\n", rep.WorkDir, rep.BranchName, rep.CommitsAhead, rep.Uncommitted)
	if rep.Stat != "" {
		fmt.Println(rep.Stat)
	}
	if !*statOnly && rep.Patch != "" {
		fmt.Println()
		fmt.Println(rep.Patch)
	}
}

func cmdLand(ctx context.Context, st *store.Store, args []string) {
	requireHumanOperator("land")
	fs := flag.NewFlagSet("land", flag.ExitOnError)
	msg := fs.String("message", "", "commit message if uncommitted edits exist or merge commit needed")
	keep := fs.Bool("keep", false, "keep worktree after landing instead of cleaning it up")
	_ = fs.Parse(args)
	if fs.NArg() < 1 {
		fatal("usage: ensemble land [--message M] [--keep] <run_id>")
	}
	r, err := st.GetRun(ctx, fs.Arg(0))
	if err != nil {
		fatal("%v", err)
	}
	if !r.Status.IsTerminal() {
		fatal("run %s is %s; wait or cancel before landing", r.ID, r.Status)
	}
	proj, err := st.GetProject(ctx, r.ProjectID)
	if err != nil {
		fatal("%v", err)
	}
	commitMsg := strings.TrimSpace(*msg)
	if commitMsg == "" {
		title := r.Label
		if title == "" && len(r.Turns) > 0 {
			title = r.Turns[0].Prompt
		}
		if idx := strings.IndexByte(title, '\n'); idx >= 0 {
			title = title[:idx]
		}
		if len(title) > 64 {
			title = title[:64]
		}
		commitMsg = fmt.Sprintf("feat(%s): %s (%s)", proj.Name, strings.TrimSpace(title), r.ID)
	}
	res, err := sandbox.LandWorktree(ctx, st.HomeDir(), proj.Path, r.WorktreePath, r.BranchName, commitMsg, !*keep)
	if err != nil {
		fatal("%v", err)
	}
	if res.Cleaned {
		_ = st.ClearRunWorktree(ctx, r.ID)
	}
	if res.AlreadyUpToDate {
		fmt.Printf("Already up to date at %s (cleaned=%v)\n", res.CommitSHA, res.Cleaned)
		return
	}
	fmt.Printf("Landed %s into %s -> %s (ff=%v, cleaned=%v)\n", r.ID, proj.Path, res.CommitSHA, res.FastForward, res.Cleaned)
}

func cmdClean(ctx context.Context, st *store.Store, args []string) {
	requireHumanOperator("clean")
	fs := flag.NewFlagSet("clean", flag.ExitOnError)
	force := fs.Bool("force", false, "discard unmerged/uncommitted worktree changes")
	_ = fs.Parse(args)
	if fs.NArg() < 1 {
		fatal("usage: ensemble clean [--force] <run_id>")
	}
	r, err := st.GetRun(ctx, fs.Arg(0))
	if err != nil {
		fatal("%v", err)
	}
	if !r.Status.IsTerminal() {
		fatal("run %s is %s; cancel or wait before cleaning", r.ID, r.Status)
	}
	var repoRoot string
	if proj, err := st.GetProject(ctx, r.ProjectID); err == nil {
		repoRoot = proj.Path
	}
	if err := sandbox.CleanWorktree(ctx, st.HomeDir(), repoRoot, r.WorktreePath, r.BranchName, *force); err != nil {
		fatal("%v", err)
	}
	_ = st.ClearRunWorktree(ctx, r.ID)
	fmt.Printf("Cleaned worktree for %s\n", r.ID)
}

func cmdGC(ctx context.Context, st *store.Store, args []string) {
	requireHumanOperator("gc")
	fs := flag.NewFlagSet("gc", flag.ExitOnError)
	projName := fs.String("project", "", "optional project filter")
	force := fs.Bool("force", false, "remove terminal worktrees even if unmerged")
	_ = fs.Parse(args)

	var pid string
	if *projName != "" {
		p, err := st.GetProject(ctx, *projName)
		if err != nil {
			fatal("%v", err)
		}
		pid = p.ID
	}
	runs, err := st.ListRuns(ctx, pid, "", 500)
	if err != nil {
		fatal("%v", err)
	}
	cleaned, skipped := 0, 0
	for _, r := range runs {
		if !r.Status.IsTerminal() || !sandbox.IsManagedWorktreePath(st.HomeDir(), r.WorktreePath) {
			continue
		}
		var repoRoot string
		if p, err := st.GetProject(ctx, r.ProjectID); err == nil {
			repoRoot = p.Path
		}
		if err := sandbox.CleanWorktree(ctx, st.HomeDir(), repoRoot, r.WorktreePath, r.BranchName, *force); err != nil {
			skipped++
			fmt.Printf("skip  %-13s (%v)\n", r.ID, err)
			continue
		}
		_ = st.ClearRunWorktree(ctx, r.ID)
		cleaned++
		fmt.Printf("clean %-13s\n", r.ID)
	}
	fmt.Printf("GC complete: cleaned=%d skipped=%d\n", cleaned, skipped)
}

func cmdService(st *store.Store, args []string) {
	requireHumanOperator("service")
	sub := "status"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("service "+sub, flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:7337", "HTTP listen address")
	runnerName := fs.String("runner", "peer", "worker runner backend")
	binPath := fs.String("bin", "", "override ensemble binary path")
	plistPath := fs.String("plist", "", "override LaunchAgent plist path")
	_ = fs.Parse(rest)

	cfg, err := service.NormalizeConfig(service.Config{
		BinaryPath: *binPath,
		HomeDir:    st.HomeDir(),
		Addr:       *addr,
		Runner:     *runnerName,
		PlistPath:  *plistPath,
	})
	if err != nil {
		fatal("%v", err)
	}

	switch sub {
	case "plist":
		fmt.Print(service.BuildLaunchdPlist(cfg))
	case "install":
		p, err := service.Install(cfg)
		if err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Installed and started launchd service %s\nPlist: %s\nWeb  : http://%s\n", service.ServiceLabel, p, cfg.Addr)
	case "uninstall":
		if err := service.Uninstall(cfg.PlistPath); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Uninstalled launchd service %s (%s)\n", service.ServiceLabel, cfg.PlistPath)
	case "status":
		info := service.Status(cfg.PlistPath, cfg.Addr)
		fmt.Printf("Service Label   : %s\n", info.Label)
		fmt.Printf("Plist           : %s (installed=%v)\n", info.PlistPath, info.PlistInstalled)
		fmt.Printf("Launchd Loaded  : %v\n", info.LaunchdLoaded)
		fmt.Printf("HTTP Control UI : http://%s (reachable=%v)\n", info.Addr, info.HTTPReachable)
	default:
		fatal("usage: ensemble service <install|uninstall|status|plist>")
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
	rootID := fs.String("root", os.Getenv("ENSEMBLE_ROOT_RUN_ID"), "optional root run ID")
	channel := fs.String("channel", "", "channel name (defaults to team:<root> or global)")
	toRun := fs.String("to", "", "optional target teammate run/label")
	kind := fs.String("kind", "post", "entry kind (post|hypothesis|critique|rebuttal|decision)")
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
	} else if r, err := st.GetRun(ctx, from); err == nil && r.Label != "" {
		from = fmt.Sprintf("%s(%s)", r.Label, r.ID)
	}
	ch := *channel
	if ch == "" {
		if *rootID != "" {
			ch = "team:" + *rootID
		} else {
			ch = "global"
		}
	}
	p, err := st.PostMessage(ctx, store.Post{
		ProjectID: pid,
		RootRunID: *rootID,
		Channel:   ch,
		FromRun:   from,
		ToRun:     *toRun,
		Kind:      *kind,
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
	rootID := fs.String("root", "", "filter to a specific root run's team debate stream")
	channel := fs.String("channel", "", "channel filter")
	tag := fs.String("tag", "", "tag filter")
	grep := fs.String("grep", "", "substring search across body/ref/tag")
	since := fs.Int64("since", 0, "since seq")
	tail := fs.Int("tail", 30, "limit")
	asJSON := fs.Bool("json", false, "output JSON")
	_ = fs.Parse(args)
	var (
		posts []store.Post
		err   error
	)
	if *rootID != "" {
		posts, err = st.ListTeamPosts(ctx, *rootID)
	} else {
		var pid string
		if *projName != "" {
			if p, gerr := st.GetProject(ctx, *projName); gerr == nil {
				pid = p.ID
			}
		}
		posts, err = st.ListPosts(ctx, pid, *channel, *tag, *grep, *since, *tail)
	}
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
		if p.Tag != "" && p.Tag != p.Kind {
			tagStr = "#" + p.Tag + " "
		}
		arrow := ""
		if p.ToRun != "" {
			arrow = " -> " + p.ToRun
		}
		fmt.Printf("#%-4d [%-10s] %s%s %s%s", p.Seq, p.Kind, p.FromRun, arrow, tagStr, p.Body)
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
	if st.GetApprovalMode(ctx) == store.ApprovalModeAuto {
		dec := guard.EvaluateAutoApproval(apr)
		if !dec.Allow {
			_, _ = st.DecideApproval(ctx, apr.ID, store.ApprovalRejected, dec.Decision, dec.Reason, "")
		} else if apr.ExecCmd == "" {
			_, _ = st.DecideApproval(ctx, apr.ID, store.ApprovalApproved, dec.Decision, dec.Reason, "")
		} else if os.Getenv("ENSEMBLE_RUN_ID") == "" {
			out, execErr := sandbox.ExecuteApprovedOnHost(ctx, apr.ExecDir, apr.ExecCmd)
			if execErr != nil {
				out = strings.TrimSpace(out + "\n(host exec error: " + execErr.Error() + ")")
			}
			_, _ = st.DecideApproval(ctx, apr.ID, store.ApprovalApproved, dec.Decision, dec.Reason, out)
		}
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

func cmdConfig(ctx context.Context, st *store.Store, args []string) {
	if len(args) == 0 {
		fmt.Printf("approval_mode=%s\n", st.GetApprovalMode(ctx))
		return
	}
	switch args[0] {
	case "approval-mode":
		if len(args) == 1 {
			fmt.Println(st.GetApprovalMode(ctx))
			return
		}
		mode := store.ApprovalMode(strings.ToLower(strings.TrimSpace(args[1])))
		if err := st.SetApprovalMode(ctx, mode); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("approval_mode=%s\n", mode)
	default:
		fatal("unknown config key: %s (expected approval-mode)", args[0])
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
	requireHumanOperator("decide")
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
