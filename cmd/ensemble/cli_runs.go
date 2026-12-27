// [INPUT]: 依赖 internal/store、internal/daemon、internal/runner、internal/sandbox、internal/service 与标准库 flag/json
// [OUTPUT]: 提供会话生命周期、终态感知等待（waitForRuns 区分 Chief 与 team/swarm 根）、归档候选 GC、Git 隔离沙盒、launchd 服务与资源计量 CLI 子命令（steer、wait、runs、logs、diff、land、clean、gc、service、meter）
// [POS]: cmd/ensemble 的运行态与沙盒操作执行器，由 main.go 的 runMain 分发调用
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/runner"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/service"
	"github.com/exposir/agent-ensemble/internal/store"
)

func cmdSteer(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("steer", flag.ExitOnError)
	waitFlag := fs.Bool("wait", false, "block until steered turn completes")
	turnFlag := fs.Bool("turn", false, "with --wait, return once the next turn settles to idle (skip terminal wait for team/swarm roots)")
	timeout := fs.Duration("timeout", 30*time.Minute, "wait timeout")
	var attachFlags multiStringFlag
	fs.Var(&attachFlags, "attach", "attach local image/file path (repeatable, max 25MB each)")
	pos := parseFlagsAnywhere(fs, args)
	if len(pos) < 1 {
		fatal("usage: ensemble steer <run_id> [--wait] [--turn] [--timeout 30m] \"<follow-up>\"")
	}
	id := pos[0]
	msg := strings.TrimSpace(strings.Join(pos[1:], " "))
	if len(attachFlags) > 0 {
		enriched, aerr := appendCLIAttachments(st.HomeDir(), msg, attachFlags)
		if aerr != nil {
			fatal("%v", aerr)
		}
		msg = enriched
	}
	if msg == "" {
		fatal("steer message is required")
	}
	callerID := sandboxCallerID()
	var (
		r      store.Run
		queued bool
	)
	if callerID != "" {
		if err := validateSandboxSteer(ctx, st, id); err != nil {
			fatal("%v", err)
		}
		out, err := st.SteerRunByActor(ctx, id, "peer:"+callerID, msg)
		if err != nil {
			fatal("%v", err)
		}
		r = out
		daemon.NotifyDaemonSocket(st.HomeDir())
	} else if handled, out, q, derr := tryDaemonSteer(ctx, st, id, msg); handled {
		if derr != nil {
			fatal("%v", derr)
		}
		r, queued = out, q
	} else {
		out, err := st.SteerRun(ctx, id, msg)
		if err != nil {
			fatal("%v", err)
		}
		r = out
		daemon.NotifyDaemonSocket(st.HomeDir())
	}
	if !*waitFlag {
		if queued {
			fmt.Printf("Queued follow-up to active Session Lead %s (priority=%d)\n", r.ID, r.Priority)
		} else {
			fmt.Printf("Steered %s (priority=%d, worktree=%s)\n", r.ID, r.Priority, r.WorktreePath)
		}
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

func cmdWait(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("wait", flag.ExitOnError)
	timeout := fs.Duration("timeout", 30*time.Minute, "max wait duration")
	teamFlag := fs.Bool("team", false, "wait until entire team converges (all teammates settled & tasks closed)")
	turnFlag := fs.Bool("turn", false, "return when idle after the current turn instead of waiting for team/swarm terminal state")
	asJSON := fs.Bool("json", false, "output JSON array")
	pos := parseFlagsAnywhere(fs, args)
	ids := pos
	if len(ids) == 0 {
		fatal("usage: ensemble wait [--team] [--turn] [--timeout 30m] <run_id...>")
	}
	var (
		res []store.Run
		err error
	)
	if *teamFlag {
		res, err = waitForTeamRuns(ctx, st, ids, *timeout)
	} else {
		res, err = waitForRuns(ctx, st, ids, *timeout, *turnFlag)
	}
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
		fmt.Printf("=== %s [%s] (%dms) ===\n%s\n", r.ID, r.Status, r.DurationMS, latestTurnOutput(r))
		if errTxt := runErrorSnippet(r); errTxt != "" {
			fmt.Printf("error: %s\n", errTxt)
		}
		if r.Status != store.RunDone && r.Status != store.RunIdle {
			failed = true
		}
	}
	if failed {
		os.Exit(2)
	}
}

func waitForTeamRuns(ctx context.Context, st *store.Store, ids []string, timeout time.Duration) ([]store.Run, error) {
	deadline := time.Now().Add(timeout)
	for {
		out := make([]store.Run, 0, len(ids))
		allDone := true
		for _, id := range ids {
			rootID := st.ResolveRootRunID(ctx, id)
			r, err := st.GetRun(ctx, rootID)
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
			return out, fmt.Errorf("timed out waiting for team runs %v", ids)
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func runWaitSettled(r store.Run, turnOnly bool) bool {
	if r.Status.IsTerminal() {
		return true
	}
	turnSettled := r.Status == store.RunIdle && len(r.Turns) > 0 && r.Turns[len(r.Turns)-1].FinishedAt != nil
	if !turnSettled {
		return false
	}
	if !turnOnly && r.Depth == 0 && (r.Mode == store.RunModeTeam || r.Mode == store.RunModeSwarm) {
		return false
	}
	return true
}

func waitForRuns(ctx context.Context, st *store.Store, ids []string, timeout time.Duration, turnOnly bool) ([]store.Run, error) {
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
			if !runWaitSettled(r, turnOnly) {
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
		case <-time.After(40 * time.Millisecond):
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
		targetID := rest[0]
		if err := validateSandboxRunsCancel(ctx, st, targetID); err != nil {
			fatal("%v", err)
		}
		if handled, derr := tryDaemonCancelRun(ctx, st, targetID); handled {
			if derr != nil {
				fatal("%v", derr)
			}
		} else {
			if err := st.UpdateRunStatus(ctx, targetID, store.RunCancelled, "", "", "", "cancelled by human", 0, 0); err != nil {
				fatal("%v", err)
			}
			daemon.NotifyDaemonSocket(st.HomeDir())
		}
		fmt.Printf("Cancelled %s\n", targetID)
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
	wtPath, branchName := st.ResolveRunWorktree(ctx, r)
	rep, err := sandbox.InspectDiff(ctx, repoRoot, wtPath, branchName, *statOnly)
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
	requireHumanOperator("land", st.HomeDir())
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
	wtPath, branchName := st.ResolveRunWorktree(ctx, r)
	res, err := sandbox.LandWorktree(ctx, st.HomeDir(), proj.Path, wtPath, branchName, commitMsg, !*keep)
	if err != nil {
		fatal("%v", err)
	}
	if res.Cleaned {
		_ = st.ClearWorktreeByPath(ctx, wtPath)
		_ = st.ClearRunWorktree(ctx, r.ID)
	}
	if res.AlreadyUpToDate {
		fmt.Printf("Already up to date at %s (cleaned=%v)\n", res.CommitSHA, res.Cleaned)
		return
	}
	fmt.Printf("Landed %s into %s -> %s (ff=%v, cleaned=%v)\n", r.ID, proj.Path, res.CommitSHA, res.FastForward, res.Cleaned)
}

func cmdClean(ctx context.Context, st *store.Store, args []string) {
	requireHumanOperator("clean", st.HomeDir())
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
	wtPath, branchName := st.ResolveRunWorktree(ctx, r)
	if err := sandbox.CleanWorktree(ctx, st.HomeDir(), repoRoot, wtPath, branchName, *force); err != nil {
		fatal("%v", err)
	}
	_ = st.ClearWorktreeByPath(ctx, wtPath)
	_ = st.ClearRunWorktree(ctx, r.ID)
	fmt.Printf("Cleaned worktree for %s\n", r.ID)
}

func cmdGC(ctx context.Context, st *store.Store, args []string) {
	requireHumanOperator("gc", st.HomeDir())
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
	runs, err := st.ListTerminalRunsForGC(ctx, pid)
	if err != nil {
		fatal("%v", err)
	}
	cleaned, skipped := 0, 0
	for _, r := range runs {
		if !sandbox.IsManagedWorktreePath(st.HomeDir(), r.WorktreePath) {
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
	requireHumanOperator("service", st.HomeDir())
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
