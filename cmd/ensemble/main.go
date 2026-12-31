// [INPUT]: 依赖 internal/store、internal/daemon、internal/guard、internal/runner、internal/web 与标准库 flag/os
// [OUTPUT]: 提供 ensemble CLI 进程入口 main/runMain，以及工作区注册与自治任务派生子命令（project、spawn/goal、ask-peer、decide-team）
// [POS]: cmd/ensemble 的命令分发枢纽，连接终端指令、本地 SQLite 存储与后台守护进程唤醒套接字，并校验人类操作者边界
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/guard"
	"github.com/exposir/agent-ensemble/internal/store"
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
	if args[0] == "_delegate-hook" {
		runDelegateHook(homeDir, args[1:])
		return
	}
	if args[0] == "_worker-shim" {
		runWorkerShimCLI(args[1:])
		return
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
	case "chief", "ask":
		cmdChief(ctx, st, rest)
	case "goal", "spawn":
		cmdSpawn(ctx, st, cmd, rest)
	case "swarm":
		cmdSwarm(ctx, st, rest)
	case "swarm-launch":
		cmdSwarmLaunch(ctx, st, rest)
	case "swarm-post":
		cmdSwarmPost(ctx, st, rest)
	case "swarm-scale":
		cmdSwarmScale(ctx, st, rest)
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
	case "archive":
		cmdArchive(ctx, st, rest)
	case "unarchive":
		cmdArchive(ctx, st, append([]string{"--unarchive"}, rest...))
	case "rename":
		cmdRename(ctx, st, rest)
	case "ps":
		cmdPS(ctx, st, rest)
	case "show":
		cmdShow(ctx, st, rest)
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
  project add --name N --path DIR [flags]     Register/update workspace (defaults: peer + agy + gemini-4-neon-high)
  project sync [--root DIR]                   Auto-discover & register git repositories under DIR
  project list                                List registered workspaces
  project set-budget <project> <usd>          [Human-only] Update a project's USD budget ceiling
  daemon [--addr 127.0.0.1:7337] [flags]      Start thin host loop + embedded Web UI
  service <install|uninstall|status|plist>    Manage macOS launchd background daemon
  status [--json]                             Show global overview
  ps [--all] [--archived] [--project P] [--json] Grouped session tree (active teams; --archived shows archived pool)
  show [run_id] [--turns] [--json]            Print latest converged conclusion of a session (defaults to most recent)
  archive <run_id> [--unarchive]              Soft-archive or restore a terminal root session (alias: unarchive <run_id>)
  rename <run_id> "<title>"                   Rename a session display label without changing timeline order

Live Runtime Levers (usable by both humans and live agents in shell):
  chief|ask [--project P] "<message>"         Route message to the workspace's single standing Chief Coordinator (auto-creates/wakes/queues)
  team|goal|spawn [--project P] "<goal>"      Queue an autonomous run (root defaults to flat peer-to-peer team; spawn is async by default)
  swarm --project P [--workers N] "<mission>" Start a leaderless swarm (0 = auto Swarm Gateway decides N; 2..16 = direct launch)
  swarm-post [--workers N|all] [--peers P] [--task "..."] "<follow-up>" [Settled Swarm Gateway] Post follow-up to blackboard & selectively wake warm workers
  swarm-launch --workers N [--task "..."]  One-shot gateway command: spawn N equal peer workers for the current swarm root
  swarm-scale <run_id> [--add N|--target N]   Elastically scale active swarm workers up or down (cap 16)
  spawn --each "a,b,c" "...{{item}}..."       Homogeneous shard fan-out (expands {{item}} into N distinct parallel runs)
  peers [--root RUN] [--json]                 List live team roster (lead + persistent teammates & statuses)
  task add|list|claim|done|fail [flags]       Shared team task list with --blocked-by dependencies & atomic self-claiming
  msg send|broadcast|inbox [flags]            Direct peer-to-peer mailbox messaging (auto-wakes idle recipients)
  team retry-failed [--root RUN]              Selectively wake only failed shards in a team while keeping completed peers intact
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
  board [--run RUN] [--limit N] [--root RUN] Pull posts from shared blackboard or current team debate room
  approve --title "..." [--exec CMD] [--wait] Request human approval (host executes --exec out-of-band on approval)
  inbox [--all]                               List pending human approvals
  decide <apr_id> --approve|--reject [flags]  Resolve approval (executes --exec on host if approved)
  config approval-mode [auto|manual]          Get or set approval mode (default: auto, Claude Code Auto Mode)
  state [--project P]                         Print path and contents of native STATE.md
  schedule add|list|enable|disable|run|delete  Manage timer or git_change autopilot schedules
`)
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", a...)
	os.Exit(1)
}

func cmdProject(ctx context.Context, st *store.Store, args []string) {
	if len(args) == 0 {
		fatal("usage: ensemble project <add|sync|list|set-budget>")
	}
	switch args[0] {
	case "add":
		requireHumanOperator("project add", st.HomeDir())
		fs := flag.NewFlagSet("project add", flag.ExitOnError)
		name := fs.String("name", "", "project name")
		path := fs.String("path", ".", "workspace directory")
		agent := fs.String("agent", store.DefaultAgent, "default peer agent CLI (agy|claude|codex|pi|opencode|qoder|dst)")
		model := fs.String("model", store.DefaultModel, "default model (default: gemini-4-neon-high)")
		sb := fs.String("sandbox", "worktree", "sandbox mode (worktree|readonly|orbstack|none)")
		maxPar := fs.Int("max-parallel", 4, "max concurrent runs")
		maxDepth := fs.Int("max-depth", 3, "max recursive spawn depth")
		maxBudget := fs.Float64("max-budget", 0, "per-session USD budget ceiling (0 = unlimited)")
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
		requireHumanOperator("project sync", st.HomeDir())
		fs := flag.NewFlagSet("project sync", flag.ExitOnError)
		root := fs.String("root", ".", "parent directory containing git repositories")
		agent := fs.String("agent", store.DefaultAgent, "default peer agent CLI for newly discovered repos")
		model := fs.String("model", store.DefaultModel, "default model for newly discovered repos")
		sb := fs.String("sandbox", "worktree", "default sandbox mode")
		maxBudget := fs.Float64("max-budget", 0, "default per-session USD budget ceiling (0 = unlimited)")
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
				MaxDepth:     3,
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
			limitStr := "unlimited"
			if p.MaxBudgetUSD > 0 {
				limitStr = fmt.Sprintf("$%.2f/session", p.MaxBudgetUSD)
			}
			fmt.Printf("%-20s %-13s agent=%-7s model=%-20s sandbox=%-9s spend=$%.2f (%s)  %s\n",
				p.Name, p.ID, p.DefaultAgent, p.DefaultModel, p.SandboxMode, p.BudgetUsedUSD, limitStr, p.Path)
		}
	case "set-budget", "budget":
		cmdProjectSetBudget(ctx, st, args[1:])
	default:
		fatal("unknown project subcommand: %s", args[0])
	}
}

func cmdChief(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("chief", flag.ExitOnError)
	projName := fs.String("project", os.Getenv("ENSEMBLE_PROJECT"), "project name or ID")
	agent := fs.String("agent", "", "agent CLI override")
	model := fs.String("model", "", "model override")
	sb := fs.String("sandbox", "", "sandbox override (worktree|readonly|orbstack|none)")
	verifyCmd := fs.String("verify", "", "optional deterministic verify command")
	waitFlag := fs.Bool("wait", false, "wait until Chief settles to idle/done and print output")
	timeout := fs.Duration("timeout", 30*time.Minute, "wait timeout when --wait is set")
	_ = fs.Parse(args)
	if strings.TrimSpace(*verifyCmd) != "" {
		requireHumanOperator("chief --verify", st.HomeDir())
	}

	msg := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if msg == "" {
		fatal("usage: ensemble chief [--project P] [--wait] \"<message>\"")
	}
	proj, err := resolveProject(ctx, st, *projName)
	if err != nil {
		fatal("%v", err)
	}
	r, created, queued, err := st.DispatchToProjectChief(ctx, proj.ID, msg, *agent, *model, store.SandboxMode(*sb), *verifyCmd)
	if err != nil {
		fatal("%v", err)
	}
	if callerID := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID")); callerID != "" && callerID != r.ID {
		callerRoot := resolveActiveRootID(ctx, st, "")
		if callerRoot != "" {
			var callerProjID string
			if cr, cerr := st.GetRun(ctx, callerRoot); cerr == nil {
				callerProjID = cr.ProjectID
			}
			_, _ = st.PostMessage(ctx, store.Post{
				ProjectID: callerProjID,
				RootRunID: callerRoot,
				Channel:   "team:" + callerRoot,
				FromRun:   callerID,
				Kind:      "finding",
				Tag:       "cross-repo",
				Ref:       r.ID,
				NoWake:    true,
				Body:      fmt.Sprintf("Delegated cross-repo mission to %s Chief (%s): %s", proj.Name, r.ID, trimLine(msg, 180)),
			})
		}
	}
	daemon.NotifyDaemonSocket(st.HomeDir())
	if !*waitFlag {
		switch {
		case created:
			fmt.Printf("%s (created standing chief for %s)\n", r.ID, proj.Name)
		case queued:
			fmt.Printf("%s (queued to busy chief mailbox)\n", r.ID)
		default:
			fmt.Printf("%s (woke standing chief turn=%d)\n", r.ID, len(r.Turns))
		}
		return
	}
	res, err := waitForRuns(ctx, st, []string{r.ID}, *timeout, false)
	if err != nil {
		fatal("%v", err)
	}
	fmt.Println(res[0].Output)
}

func cmdSpawn(ctx context.Context, st *store.Store, cmd string, args []string) {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	projName := fs.String("project", os.Getenv("ENSEMBLE_PROJECT"), "project name or ID")
	goal := fs.String("goal", "", "objective for the run")
	label := fs.String("label", "", "optional free-form label (e.g. repo-slice, perf-verify)")
	eachFlag := fs.String("each", "", "comma/newline-separated shard items for homogeneous fan-out (requires {{item}} in goal)")
	modeFlag := fs.String("mode", "", "execution mode (team|solo; root defaults to team, child defaults to solo)")
	sb := fs.String("sandbox", "", "sandbox override (worktree|isolated|readonly|orbstack|none)")
	isolated := fs.Bool("isolated", false, "create a dedicated sub-worktree off the team branch instead of sharing the team worktree")
	cwdFlag := fs.String("cwd", "", "explicit working directory for readonly/none child runs (defaults to parent worktree when spawning readonly in same project)")
	agent := fs.String("agent", "", "agent CLI override")
	model := fs.String("model", "", "model override")
	verifyCmd := fs.String("verify", "", "optional deterministic verify command")
	prio := fs.Int("priority", 50, "priority (higher runs first)")
	deps := fs.String("depends-on", "", "comma-separated dependency run IDs")
	waitFlag := fs.Bool("wait", false, "block until run completes and print its output")
	turnFlag := fs.Bool("turn", false, "with --wait, return once team/swarm Lead yields idle instead of waiting for terminal state")
	timeout := fs.Duration("timeout", 30*time.Minute, "wait timeout when --wait is set")
	var attachFlags multiStringFlag
	fs.Var(&attachFlags, "attach", "attach local image/file path (repeatable, max 25MB each)")
	_ = fs.Parse(args)
	if strings.TrimSpace(*verifyCmd) != "" {
		requireHumanOperator(cmd+" --verify", st.HomeDir())
	}

	if *goal == "" && fs.NArg() > 0 {
		*goal = strings.Join(fs.Args(), " ")
	}
	if len(attachFlags) > 0 {
		enriched, aerr := appendCLIAttachments(st.HomeDir(), *goal, attachFlags)
		if aerr != nil {
			fatal("%v", aerr)
		}
		*goal = enriched
	}
	if strings.TrimSpace(*goal) == "" {
		fatal("usage: ensemble %s [--project P] [--label L] [--attach FILE] [--wait] \"<goal>\"", cmd)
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
	if parentRunID != "" {
		if err := policy.CheckBudget(st.TeamSpendUSD(ctx, parentRunID)); err != nil {
			fatal("%v", err)
		}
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

	if *isolated && *sb == "" {
		*sb = string(store.SandboxIsolated)
	}

	if strings.TrimSpace(*eachFlag) != "" {
		shards, err := expandSpawnShards(*goal, *label, *eachFlag)
		if err != nil {
			fatal("%v", err)
		}
		shardMode := store.RunMode(*modeFlag)
		if shardMode == "" {
			shardMode = store.RunModeSolo
		}
		ids := make([]string, 0, len(shards))
		for _, sh := range shards {
			sr, err := st.CreateRun(ctx, store.Run{
				ProjectID:    proj.ID,
				ParentRunID:  parentRunID,
				Depth:        depth,
				Mode:         shardMode,
				Label:        sh.Label,
				Goal:         sh.Prompt,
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
			ids = append(ids, sr.ID)
		}
		daemon.NotifyDaemonSocket(st.HomeDir())
		if !*waitFlag {
			for _, id := range ids {
				fmt.Println(id)
			}
			return
		}
		res, err := waitForRuns(ctx, st, ids, *timeout, *turnFlag)
		if err != nil {
			fatal("%v", err)
		}
		failedAny := false
		for _, final := range res {
			fmt.Printf("=== %s (%s) [%s] ===\n", final.Label, final.ID, final.Status)
			if final.Output != "" {
				fmt.Println(final.Output)
			}
			if final.Status != store.RunDone && final.Status != store.RunIdle {
				fmt.Fprintf(os.Stderr, "shard %s ended with status=%s error=%s\n", final.ID, final.Status, final.LastError)
				failedAny = true
			}
		}
		if failedAny {
			os.Exit(2)
		}
		return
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
	daemon.NotifyDaemonSocket(st.HomeDir())

	if !*waitFlag {
		fmt.Printf("%s\n", r.ID)
		return
	}

	res, err := waitForRuns(ctx, st, []string{r.ID}, *timeout, *turnFlag)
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

func cmdAskPeer(ctx context.Context, st *store.Store, args []string) {
	if len(args) < 1 {
		fatal("usage: ensemble ask-peer <teammate_name_or_id> [--kind critique|question] [--wait=true] \"<message>\"")
	}
	targetRef := args[0]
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

	rootID := resolveActiveRootID(ctx, st, "")
	if rootID == "" && strings.HasPrefix(targetRef, "run_") {
		rootID = st.ResolveRootRunID(ctx, targetRef)
	}
	var (
		target store.Run
		err    error
	)
	if rootID != "" {
		target, err = st.ResolveTeamPeer(ctx, rootID, targetRef)
	} else {
		target, err = st.GetRun(ctx, targetRef)
		if err == nil {
			rootID = st.ResolveRootRunID(ctx, target.ID)
		}
	}
	if err != nil {
		fatal("target peer %s: %v", targetRef, err)
	}
	if !target.Status.IsTerminal() && target.Status != store.RunIdle {
		waited, werr := waitForRuns(ctx, st, []string{target.ID}, *timeout, false)
		if werr != nil {
			fatal("%v", werr)
		}
		target = waited[0]
	}

	callerID := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
	if callerID == "" {
		callerID = rootID
	}
	_, _ = st.PostMessage(ctx, store.Post{
		ProjectID: target.ProjectID,
		RootRunID: rootID,
		Channel:   "team:" + rootID,
		FromRun:   callerID,
		ToRun:     target.ID,
		Kind:      *kind,
		Tag:       *kind,
		Ref:       *ref,
		Body:      msg,
		NoWake:    true,
	})
	if _, err := st.SteerRunByActor(ctx, target.ID, "peer:"+callerID, msg); err != nil {
		fatal("%v", err)
	}
	if !*waitFlag {
		fmt.Printf("Challenged %s\n", target.ID)
		return
	}
	res, err := waitForRuns(ctx, st, []string{target.ID}, *timeout, false)
	if err != nil {
		fatal("%v", err)
	}
	final := res[0]
	rebuttal := strings.TrimSpace(final.Output)
	if rebuttal != "" {
		_, _ = st.PostMessage(ctx, store.Post{
			ProjectID: target.ProjectID,
			RootRunID: rootID,
			Channel:   "team:" + rootID,
			FromRun:   target.ID,
			ToRun:     callerID,
			Kind:      "rebuttal",
			Tag:       "rebuttal",
			Body:      rebuttal,
			NoWake:    true,
		})
	}
	if final.Status != store.RunDone && final.Status != store.RunIdle {
		fmt.Fprintf(os.Stderr, "peer %s ended with status=%s error=%s\n", final.ID, final.Status, final.LastError)
		if rebuttal != "" {
			fmt.Println(rebuttal)
		}
		os.Exit(2)
	}
	fmt.Println(rebuttal)
}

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

	if proj.Name != "" {
		_, _ = st.AppendStateDecision(proj, from, strings.TrimSpace(*chosen), strings.TrimSpace(*ref))
	}

	fmt.Printf("Recorded autonomous decision #%d\n", post.Seq)
}

func trimLine(s string, maxLen int) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	runes := []rune(s)
	if len(runes) > maxLen {
		return string(runes[:maxLen]) + "..."
	}
	return s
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
	if cwd, err := os.Getwd(); err == nil {
		if matched, ok := matchProjectByCWD(list, cwd); ok {
			return matched, nil
		}
	}
	return store.Project{}, fmt.Errorf("specify --project (found %d registered projects)", len(list))
}
