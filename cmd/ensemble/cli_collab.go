// [INPUT]: 依赖 internal/store、internal/daemon、internal/guard、internal/runner、internal/sandbox、internal/web 与信号监听库
// [OUTPUT]: 提供黑板通信、Auto/手动审批网关（仅 depth-0 根组长/入口可提交 --exec/--dir，Auto 绝不执行宿主命令，决定后黑板留痕）、STATE.md、定时与信号巡航调度及守护进程启动 CLI 子命令（post、board、approve、config、inbox、decide、state、schedule、daemon、status）
// [POS]: cmd/ensemble 的协作治理与宿主服务入口，负责启动 HTTP/SSE 控制平面与后台 Daemon 主循环
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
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
	if err := validateSandboxRootScope(ctx, st, "post", *rootID); err != nil {
		fatal("%v", err)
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
	if *rootID != "" {
		notifyUnreadPeerMail(ctx, st, *rootID)
	}
}

func cmdBoard(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("board", flag.ExitOnError)
	projName := fs.String("project", "", "project filter")
	rootID := fs.String("root", "", "filter to a specific root run's team debate stream")
	runID := fs.String("run", "", "alias for --root (defaults to current ENSEMBLE_ROOT_RUN_ID)")
	channel := fs.String("channel", "", "channel filter")
	tag := fs.String("tag", "", "tag filter")
	grep := fs.String("grep", "", "substring search across body/ref/tag")
	since := fs.Int64("since", 0, "since seq")
	tail := fs.Int("tail", 30, "limit")
	limit := fs.Int("limit", 0, "limit (alias for --tail)")
	asJSON := fs.Bool("json", false, "output JSON")
	_ = fs.Parse(args)
	effectiveRoot := strings.TrimSpace(*rootID)
	if effectiveRoot == "" {
		effectiveRoot = strings.TrimSpace(*runID)
	}
	if effectiveRoot == "" {
		effectiveRoot = resolveActiveRootID(ctx, st, "")
	}
	var (
		posts []store.Post
		err   error
	)
	if effectiveRoot != "" {
		posts, err = st.ListTeamPosts(ctx, effectiveRoot)
		if err == nil && *limit > 0 && len(posts) > *limit {
			posts = posts[len(posts)-*limit:]
		}
	} else {
		lim := *limit
		if lim <= 0 {
			lim = *tail
		}
		var pid string
		if *projName != "" {
			if p, gerr := st.GetProject(ctx, *projName); gerr == nil {
				pid = p.ID
			}
		}
		posts, err = st.ListPosts(ctx, pid, *channel, *tag, *grep, *since, lim)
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
	execCmd := fs.String("exec", "", "optional command for the HOST daemon to execute outside sandboxes")
	execDir := fs.String("dir", "", "working dir for --exec (defaults to current directory)")
	confirmFlag := fs.Bool("confirm", false, "require explicit human confirmation in UI/Paseo even in Auto mode")
	waitFlag := fs.Bool("wait", false, "block until decided (and host execution finishes) and return JSON result")
	timeout := fs.Duration("timeout", 24*time.Hour, "wait timeout")
	_ = fs.Parse(args)

	if *title == "" && fs.NArg() > 0 {
		*title = strings.Join(fs.Args(), " ")
	}
	runID := os.Getenv("ENSEMBLE_RUN_ID")
	if reason := approveExecBlockedReason(ctx, st, runID, *execCmd, *execDir, st.HomeDir()); reason != "" {
		fatal("approve --exec/--dir is blocked (%s)", reason)
	}
	cat := *category
	if *confirmFlag {
		cat = guard.CategoryConfirmRequired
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
		RunID:       runID,
		Category:    cat,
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
	daemon.NotifyDaemonSocket(st.HomeDir())
	// Host-exec approvals MUST be adjudicated & executed by the un-sandboxed daemon (or human
	// operator), never finalized inside a sandboxed CLI subprocess. Only plain non-exec approvals
	// can be settled inline when Auto mode applies.
	if st.GetApprovalMode(ctx) == store.ApprovalModeAuto && strings.TrimSpace(apr.ExecCmd) == "" {
		isPrivilegedRoot := false
		if strings.TrimSpace(runID) != "" {
			if r, rerr := st.GetRun(ctx, runID); rerr == nil && r.Depth == 0 {
				isPrivilegedRoot = true
			}
		}
		dec := guard.EvaluateAutoApprovalWithPrivilege(apr, isPrivilegedRoot)
		if dec.Decision != guard.DecisionRequiresHuman {
			status := store.ApprovalRejected
			if dec.Allow {
				status = store.ApprovalApproved
			}
			if claimed, cerr := st.ClaimApproval(ctx, apr.ID, status, dec.Decision, dec.Reason); cerr == nil {
				_, _ = st.FinalizeApproval(ctx, claimed.ID, "")
			}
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
		settled := cur.Status != store.ApprovalPending &&
			(cur.Status != store.ApprovalApproved || strings.TrimSpace(cur.ExecCmd) == "" || cur.DecidedAt != nil)
		if settled {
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
		time.Sleep(200 * time.Millisecond)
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
		requireHumanOperator("config approval-mode", st.HomeDir())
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
	requireHumanOperator("decide", st.HomeDir())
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

	claimed, err := st.ClaimApproval(ctx, id, status, *choice, *note)
	if err != nil {
		if errors.Is(err, store.ErrApprovalAlreadyDecided) {
			fatal("approval %s is already decided", id)
		}
		fatal("%v", err)
	}
	var execOut string
	if claimed.Status == store.ApprovalApproved && apr.ExecCmd != "" {
		out, execErr := sandbox.ExecuteApprovedOnHost(ctx, apr.ExecDir, apr.ExecCmd)
		execOut = out
		if execErr != nil {
			execOut = strings.TrimSpace(out + "\n(host exec error: " + execErr.Error() + ")")
		}
	}

	out, err := st.FinalizeApproval(ctx, claimed.ID, execOut)
	if err != nil {
		fatal("%v", err)
	}
	_, _ = st.PostApprovalBoardTrace(ctx, out)
	daemon.NotifyDaemonSocket(st.HomeDir())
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
		fatal("usage: ensemble schedule <add|list|enable|disable|run|delete>")
	}
	switch args[0] {
	case "add":
		requireHumanOperator("schedule add", st.HomeDir())
		fs := flag.NewFlagSet("schedule add", flag.ExitOnError)
		projName := fs.String("project", "", "project name or ID")
		name := fs.String("name", "", "schedule name")
		every := fs.Duration("every", time.Hour, "poll/run interval (min 1m)")
		trigger := fs.String("trigger", string(store.TriggerTimer), "trigger mode (timer|git_change)")
		target := fs.String("target", string(store.RunModeTeam), "target dispatch mode (team|chief|solo)")
		dailyBudget := fs.Float64("daily-budget", 0, "daily USD budget cap (0 = unlimited)")
		label := fs.String("label", "", "optional label")
		sb := fs.String("sandbox", "readonly", "sandbox mode")
		goal := fs.String("goal", "", "recurring goal (or trailing positional text)")
		verify := fs.String("verify", "", "optional verify command")
		_ = fs.Parse(args[1:])
		if strings.TrimSpace(*verify) != "" {
			requireHumanOperator("schedule add --verify", st.HomeDir())
		}
		if *goal == "" && fs.NArg() > 0 {
			*goal = strings.Join(fs.Args(), " ")
		}
		targetMode := store.RunMode(strings.ToLower(strings.TrimSpace(*target)))
		if targetMode == "" {
			targetMode = store.RunModeTeam
		}
		if targetMode != store.RunModeTeam && targetMode != store.RunModeChief && targetMode != store.RunModeSolo {
			fatal("invalid schedule target %q (expected team|chief|solo)", *target)
		}
		proj, err := resolveProject(ctx, st, *projName)
		if err != nil {
			fatal("%v", err)
		}
		trig := store.ScheduleTrigger(strings.ToLower(strings.TrimSpace(*trigger)))
		var lastSHA string
		if trig == store.TriggerGitChange {
			lastSHA = sandbox.ReadRepoHeadSHA(proj.Path)
		}
		sc, err := st.CreateSchedule(ctx, store.Schedule{
			ProjectID:      proj.ID,
			Name:           *name,
			IntervalSec:    int(every.Seconds()),
			Label:          *label,
			SandboxMode:    store.SandboxMode(*sb),
			TriggerMode:    trig,
			LastSeenSHA:    lastSHA,
			TargetMode:     targetMode,
			DailyBudgetUSD: *dailyBudget,
			Goal:           *goal,
			VerifyCmd:      *verify,
		})
		if err != nil {
			fatal("%v", err)
		}
		daemon.NotifyDaemonSocket(st.HomeDir())
		fmt.Printf("Created schedule %s (%s) trigger=%s target=%s every=%ds budget=$%.2f next=%s\n",
			sc.ID, sc.Name, sc.TriggerMode, sc.TargetMode, sc.IntervalSec, sc.DailyBudgetUSD, sc.NextRunAt.Format(time.RFC3339))
	case "list":
		list, err := st.ListSchedules(ctx)
		if err != nil {
			fatal("%v", err)
		}
		for _, sc := range list {
			fmt.Printf("%-13s enabled=%-5v trigger=%-10s target=%-5s every=%-6ds budget=$%-6.2f next=%s  %s\n",
				sc.ID, sc.Enabled, sc.TriggerMode, sc.TargetMode, sc.IntervalSec, sc.DailyBudgetUSD, sc.NextRunAt.Format(time.RFC3339), sc.Name)
		}
	case "enable", "disable":
		requireHumanOperator("schedule "+args[0], st.HomeDir())
		if len(args) < 2 {
			fatal("usage: ensemble schedule %s <schedule_id>", args[0])
		}
		if err := st.SetScheduleEnabled(ctx, args[1], args[0] == "enable"); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Schedule %s %sd\n", args[1], args[0])
	case "delete", "rm":
		requireHumanOperator("schedule delete", st.HomeDir())
		if len(args) < 2 {
			fatal("usage: ensemble schedule delete <schedule_id>")
		}
		if err := st.DeleteSchedule(ctx, args[1]); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Deleted schedule %s\n", args[1])
	case "run":
		requireHumanOperator("schedule run", st.HomeDir())
		if len(args) < 2 {
			fatal("usage: ensemble schedule run <schedule_id>")
		}
		sc, err := st.GetSchedule(ctx, args[1])
		if err != nil {
			fatal("%v", err)
		}
		var r store.Run
		switch sc.TargetMode {
		case store.RunModeChief:
			r, _, _, err = st.DispatchToProjectChief(ctx, sc.ProjectID, sc.Goal, "", "", sc.SandboxMode, sc.VerifyCmd)
		case store.RunModeTeam, "":
			r, _, _, err = st.DispatchToScheduleLead(ctx, sc, sc.Goal)
		default:
			r, err = st.CreateRun(ctx, store.Run{
				ProjectID:   sc.ProjectID,
				Mode:        sc.TargetMode,
				Label:       "manual:" + sc.Name,
				Goal:        sc.Goal,
				SandboxMode: sc.SandboxMode,
				VerifyCmd:   sc.VerifyCmd,
				Priority:    60,
				CreatedBy:   "schedule:" + sc.ID,
			})
		}
		if err != nil {
			fatal("%v", err)
		}
		daemon.NotifyDaemonSocket(st.HomeDir())
		fmt.Println(r.ID)
	default:
		fatal("unknown schedule subcommand: %s", args[0])
	}
}

func runWorkerShimCLI(args []string) {
	fs := flag.NewFlagSet("_worker-shim", flag.ExitOnError)
	attemptDir := fs.String("attempt-dir", "", "detached attempt directory containing spec.json")
	_ = fs.Parse(args)
	if strings.TrimSpace(*attemptDir) == "" {
		fatal("_worker-shim requires --attempt-dir")
	}
	if err := runner.RunWorkerShim(*attemptDir, daemon.NotifyDaemonSocket); err != nil {
		fatal("_worker-shim: %v", err)
	}
}

func cmdDaemon(st *store.Store, args []string) {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:7337", "HTTP control plane listen address (empty to disable)")
	uiDir := fs.String("ui-dir", "", "optional on-disk static UI dist directory (hot-reload override; falls back to embedded assets)")
	runnerName := fs.String("runner", "peer", "worker runner backend (peer|claude|shell)")
	detached := fs.Bool("detached", true, "run workers in independent setsid shims so daemon restarts never kill in-flight runs")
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
	if *detached {
		r = runner.NewDetachedRunner(r, "")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	d := daemon.New(st, r, daemon.Config{
		PollInterval: *interval,
		MaxGlobal:    *maxGlobal,
	}, log.Default())

	if *addr != "" {
		resolvedUI := web.ResolveUIDir(st.HomeDir(), *uiDir)
		srv := web.NewServerWithUIDir(st, d, resolvedUI)
		go func() {
			if resolvedUI != "" {
				log.Printf("[ensemble-web] Control plane & Approval Inbox -> http://%s (ui-override=%s)", *addr, resolvedUI)
			} else {
				log.Printf("[ensemble-web] Control plane & Approval Inbox -> http://%s (embedded UI)", *addr)
			}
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
