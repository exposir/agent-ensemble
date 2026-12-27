// [INPUT]: 依赖 internal/store、internal/daemon 与标准库 flag、encoding/json、fmt、io、os
// [OUTPUT]: 提供团队协作 CLI 子命令（cmdTeamCommand 含 close/retry-failed、cmdPeers、cmdTask、cmdMsg、cmdSwarm 含 --turn、cmdSwarmLaunch、resolveActiveRootID、轮内未读信箱与活跃任务随路提示）
// [POS]: cmd/ensemble 的平级多智能体运行时杠杆，供沙盒内 Agent 与人类执行 Swarm Gateway 一次性 launch、任务池自认领、点对点发信、失败分片补跑与团队收口
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/store"
)

func resolveActiveRootID(ctx context.Context, st *store.Store, explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return st.ResolveRootRunID(ctx, s)
	}
	if s := strings.TrimSpace(os.Getenv("ENSEMBLE_ROOT_RUN_ID")); s != "" {
		return st.ResolveRootRunID(ctx, s)
	}
	if s := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID")); s != "" {
		return st.ResolveRootRunID(ctx, s)
	}
	return ""
}

// notifyUnreadPeerMailTo surfaces unread peer mailbox messages onto w (typically stderr)
// when a live worker calls coordination levers mid-turn, without mutating stdout or popping
// unread state (so Pass 1 idle hot-wake still fires if the worker exits without reading).
func notifyUnreadPeerMailTo(ctx context.Context, st *store.Store, rootID string, w io.Writer) {
	runID := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
	if runID == "" || rootID == "" || w == nil {
		return
	}
	msgs, err := st.PeekUndeliveredMail(ctx, rootID, runID)
	if err != nil || len(msgs) == 0 {
		return
	}
	fmt.Fprintf(w, "[ensemble mailbox] %d unread peer message(s) — run `ensemble msg inbox` to acknowledge:\n", len(msgs))
	limit := len(msgs)
	if limit > 5 {
		limit = 5
	}
	for _, m := range msgs[:limit] {
		scope := "direct"
		if m.ToRun == "*" {
			scope = "broadcast"
		}
		fmt.Fprintf(w, "  #%d [%s %s] from=%s: %s\n", m.Seq, m.Kind, scope, m.FromRun, trimLine(m.Body, 140))
	}
	if len(msgs) > limit {
		fmt.Fprintf(w, "  ... (+%d more)\n", len(msgs)-limit)
	}
}

func notifyUnreadPeerMail(ctx context.Context, st *store.Store, rootID string) {
	notifyUnreadPeerMailTo(ctx, st, rootID, os.Stderr)
}

// notifyExistingBoardTasksTo alerts a live worker adding a new task when peers already
// hold active open/in_progress tasks on the shared board, reducing cold-start duplicate overlap.
func notifyExistingBoardTasksTo(ctx context.Context, st *store.Store, rootID, excludeTaskID string, w io.Writer) {
	runID := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
	if runID == "" || rootID == "" || w == nil {
		return
	}
	tasks, err := st.ListTeamTasks(ctx, rootID)
	if err != nil || len(tasks) == 0 {
		return
	}
	var active []store.TeamTask
	for _, t := range tasks {
		if t.ID == excludeTaskID || (t.Status != store.TaskOpen && t.Status != store.TaskInProgress) {
			continue
		}
		active = append(active, t)
	}
	if len(active) == 0 {
		return
	}
	fmt.Fprintf(w, "[ensemble board] %d other active task(s) already on board:\n", len(active))
	limit := len(active)
	if limit > 5 {
		limit = 5
	}
	for _, t := range active[:limit] {
		owner := t.OwnerRunID
		if owner == "" {
			owner = "-"
		}
		fmt.Fprintf(w, "  %s [%s] owner=%s: %s\n", t.ID, t.Status, owner, trimLine(t.Title, 96))
	}
	if len(active) > limit {
		fmt.Fprintf(w, "  ... (+%d more)\n", len(active)-limit)
	}
}

func notifyExistingBoardTasks(ctx context.Context, st *store.Store, rootID, excludeTaskID string) {
	notifyExistingBoardTasksTo(ctx, st, rootID, excludeTaskID, os.Stderr)
}

func cmdPeers(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("peers", flag.ExitOnError)
	rootFlag := fs.String("root", "", "root run ID (defaults to current team)")
	asJSON := fs.Bool("json", false, "output JSON")
	_ = fs.Parse(args)

	rootID := resolveActiveRootID(ctx, st, *rootFlag)
	if rootID == "" {
		fatal("usage: ensemble peers --root <root_run_id> (or run inside a team agent shell)")
	}
	peers, err := st.ListTeamPeers(ctx, rootID)
	if err != nil {
		fatal("%v", err)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(peers, "", "  ")
		fmt.Println(string(b))
		return
	}
	if len(peers) == 0 {
		fmt.Println("No peers in team.")
		return
	}
	tasks, _ := st.ListTeamTasks(ctx, rootID)
	inProgByOwner := map[string]string{}
	for _, t := range tasks {
		if t.Status == store.TaskInProgress && t.OwnerRunID != "" {
			inProgByOwner[t.OwnerRunID] = fmt.Sprintf("%s:%s", t.ID, trimLine(t.Title, 40))
		}
	}
	for _, p := range peers {
		role := "peer"
		if p.Depth == 0 {
			role = "lead"
		}
		name := p.Label
		if name == "" {
			name = p.ID
		}
		curTask := ""
		if ct, ok := inProgByOwner[p.ID]; ok {
			curTask = "  working=" + ct
		}
		fmt.Printf("%-22s %-13s role=%-4s status=%-10s turns=%-2d branch=%s%s\n",
			name, p.ID, role, p.Status, len(p.Turns), p.BranchName, curTask)
	}
	notifyUnreadPeerMail(ctx, st, rootID)
}

func cmdTask(ctx context.Context, st *store.Store, args []string) {
	if len(args) == 0 {
		fatal("usage: ensemble task <add|list|claim|done|fail> [flags]")
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "add":
		fs := flag.NewFlagSet("task add", flag.ExitOnError)
		rootFlag := fs.String("root", "", "root run ID")
		title := fs.String("title", "", "short task title")
		blockedBy := fs.String("blocked-by", "", "comma-separated dependency task IDs")
		assignee := fs.String("assignee", "", "optional target peer label or run ID (e.g. verifier)")
		prio := fs.Int("priority", 50, "task priority (higher claimed first)")
		quiet := fs.Bool("quiet", false, "print only the created task ID")
		quietShort := fs.Bool("q", false, "print only the created task ID (shorthand)")
		_ = fs.Parse(rest)

		rootID := resolveActiveRootID(ctx, st, *rootFlag)
		if rootID == "" {
			fatal("task add requires --root or ENSEMBLE_ROOT_RUN_ID")
		}
		body := strings.TrimSpace(strings.Join(fs.Args(), " "))
		tTitle := strings.TrimSpace(*title)
		if tTitle == "" {
			tTitle = trimLine(body, 96)
		}
		if tTitle == "" {
			fatal("usage: ensemble task add [-q|--quiet] [--title \"...\"] [--blocked-by task_a,task_b] \"<details>\"")
		}
		var deps []string
		for _, d := range strings.Split(*blockedBy, ",") {
			if s := strings.TrimSpace(d); s != "" {
				deps = append(deps, s)
			}
		}
		var projID string
		if rr, err := st.GetRun(ctx, rootID); err == nil {
			projID = rr.ProjectID
		}
		createdBy := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
		if createdBy == "" {
			createdBy = "human"
		}
		t, err := st.CreateTeamTask(ctx, store.TeamTask{
			RootRunID: rootID,
			ProjectID: projID,
			Title:     tTitle,
			Body:      body,
			Priority:  *prio,
			Assignee:  strings.TrimSpace(*assignee),
			BlockedBy: deps,
			CreatedBy: createdBy,
		})
		if err != nil {
			fatal("%v", err)
		}
		daemon.NotifyDaemonSocket(st.HomeDir())
		if *quiet || *quietShort {
			fmt.Println(t.ID)
		} else {
			fmt.Printf("%s\t[%s]\t%s\n", t.ID, t.Status, t.Title)
			notifyExistingBoardTasks(ctx, st, rootID, t.ID)
			notifyUnreadPeerMail(ctx, st, rootID)
		}

	case "list", "ls":
		fs := flag.NewFlagSet("task list", flag.ExitOnError)
		rootFlag := fs.String("root", "", "root run ID")
		asJSON := fs.Bool("json", false, "output JSON")
		_ = fs.Parse(rest)

		rootID := resolveActiveRootID(ctx, st, *rootFlag)
		tasks, err := st.ListTeamTasks(ctx, rootID)
		if err != nil {
			fatal("%v", err)
		}
		if *asJSON {
			b, _ := json.MarshalIndent(tasks, "", "  ")
			fmt.Println(string(b))
			return
		}
		if len(tasks) == 0 {
			fmt.Println("No tasks on shared board.")
			notifyUnreadPeerMail(ctx, st, rootID)
			return
		}
		for _, t := range tasks {
			owner := t.OwnerRunID
			if owner == "" {
				owner = "-"
			}
			deps := ""
			if len(t.BlockedBy) > 0 {
				deps = fmt.Sprintf(" blocked_by=%v", t.BlockedBy)
			}
			asg := ""
			if t.Assignee != "" {
				asg = " assignee=" + t.Assignee
			}
			fmt.Printf("%-14s %-11s prio=%-3d owner=%-13s %s%s%s\n", t.ID, t.Status, t.Priority, owner, t.Title, asg, deps)
			if t.Result != "" {
				fmt.Printf("   result: %s\n", trimLine(t.Result, 180))
			}
		}
		notifyUnreadPeerMail(ctx, st, rootID)

	case "claim":
		fs := flag.NewFlagSet("task claim", flag.ExitOnError)
		rootFlag := fs.String("root", "", "root run ID")
		ownerFlag := fs.String("owner", os.Getenv("ENSEMBLE_RUN_ID"), "claiming run ID")
		_ = fs.Parse(rest)

		rootID := resolveActiveRootID(ctx, st, *rootFlag)
		owner := strings.TrimSpace(*ownerFlag)
		if owner == "" {
			owner = "human"
		}
		taskID := ""
		if fs.NArg() > 0 {
			taskID = strings.TrimSpace(fs.Arg(0))
		}
		if rootID == "" && taskID != "" {
			if t, err := st.GetTeamTask(ctx, taskID); err == nil {
				rootID = t.RootRunID
			}
		}
		if rootID == "" {
			fatal("task claim requires --root or ENSEMBLE_ROOT_RUN_ID")
		}
		claimed, err := st.ClaimTeamTask(ctx, rootID, owner, taskID)
		if err != nil {
			fatal("%v", err)
		}
		if claimed == nil {
			fmt.Println("No unblocked open tasks available.")
			notifyUnreadPeerMail(ctx, st, rootID)
			return
		}
		fmt.Printf("Claimed %s: %s\n", claimed.ID, claimed.Title)
		if claimed.Body != "" && claimed.Body != claimed.Title {
			fmt.Println(claimed.Body)
		}
		notifyUnreadPeerMail(ctx, st, rootID)

	case "done", "fail":
		if len(rest) < 1 {
			fatal("usage: ensemble task %s <task_id> [--result \"...\"]", sub)
		}
		taskID := rest[0]
		fs := flag.NewFlagSet("task "+sub, flag.ExitOnError)
		result := fs.String("result", "", "summary of outcome / evidence")
		_ = fs.Parse(rest[1:])
		resText := strings.TrimSpace(*result)
		if resText == "" && fs.NArg() > 0 {
			resText = strings.TrimSpace(strings.Join(fs.Args(), " "))
		}
		stVal := store.TaskDone
		if sub == "fail" {
			stVal = store.TaskFailed
		}
		t, err := st.CompleteTeamTask(ctx, taskID, stVal, resText)
		if err != nil {
			fatal("%v", err)
		}
		daemon.NotifyDaemonSocket(st.HomeDir())
		fmt.Printf("Marked %s as %s\n", t.ID, t.Status)
		if stVal == store.TaskDone {
			if unblocked, _ := st.ListUnblockedOpenTasks(ctx, t.RootRunID); len(unblocked) > 0 {
				var ids []string
				for _, u := range unblocked {
					ids = append(ids, fmt.Sprintf("%s(%s)", u.ID, trimLine(u.Title, 40)))
				}
				fmt.Printf("Unblocked open tasks: %s\n", strings.Join(ids, ", "))
			}
		}
		notifyUnreadPeerMail(ctx, st, t.RootRunID)

	default:
		fatal("unknown task subcommand: %s (expected add|list|claim|done|fail)", sub)
	}
}

func cmdMsg(ctx context.Context, st *store.Store, args []string) {
	if len(args) == 0 {
		fatal("usage: ensemble msg <send|broadcast|inbox> [flags]")
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "send":
		if len(rest) < 1 {
			fatal("usage: ensemble msg send <peer_name_or_id|lead> [--kind message|critique|rebuttal|finding] [--ref file:line] \"<message>\"")
		}
		targetRef := rest[0]
		fs := flag.NewFlagSet("msg send", flag.ExitOnError)
		rootFlag := fs.String("root", "", "root run ID")
		kind := fs.String("kind", "message", "message kind (message|critique|rebuttal|finding|question|blocker|ack|fyi)")
		ref := fs.String("ref", "", "optional file:line or commit reference")
		noWake := fs.Bool("no-wake", false, "record in mailbox without triggering an LLM wakeup turn")
		_ = fs.Parse(rest[1:])
		body := strings.TrimSpace(strings.Join(fs.Args(), " "))
		if body == "" {
			fatal("message body is required")
		}
		rootID := resolveActiveRootID(ctx, st, *rootFlag)
		if rootID == "" && strings.HasPrefix(targetRef, "run_") {
			rootID = st.ResolveRootRunID(ctx, targetRef)
		}
		if rootID == "" {
			fatal("msg send requires --root or ENSEMBLE_ROOT_RUN_ID")
		}
		target, err := st.ResolveTeamPeer(ctx, rootID, targetRef)
		if err != nil {
			fatal("%v", err)
		}
		fromRun := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
		if fromRun == "" {
			fromRun = "human"
		}
		p, err := st.PostMessage(ctx, store.Post{
			ProjectID: target.ProjectID,
			RootRunID: rootID,
			Channel:   "team:" + rootID,
			FromRun:   fromRun,
			ToRun:     target.ID,
			Kind:      *kind,
			Tag:       *kind,
			Ref:       strings.TrimSpace(*ref),
			Body:      body,
			NoWake:    *noWake,
		})
		if err != nil {
			fatal("%v", err)
		}
		if !p.NoWake {
			daemon.NotifyDaemonSocket(st.HomeDir())
		}
		targetName := target.ID
		if target.Label != "" {
			targetName = fmt.Sprintf("%s(%s)", target.Label, target.ID)
		}
		fmt.Printf("Sent #%d to %s (auto-delivered when peer is idle)\n", p.Seq, targetName)
		notifyUnreadPeerMail(ctx, st, rootID)

	case "broadcast":
		fs := flag.NewFlagSet("msg broadcast", flag.ExitOnError)
		rootFlag := fs.String("root", "", "root run ID")
		kind := fs.String("kind", "broadcast", "message kind")
		ref := fs.String("ref", "", "optional file:line or commit reference")
		noWake := fs.Bool("no-wake", false, "record broadcast without triggering LLM wakeup turns")
		_ = fs.Parse(rest)
		body := strings.TrimSpace(strings.Join(fs.Args(), " "))
		if body == "" {
			fatal("broadcast message body is required")
		}
		rootID := resolveActiveRootID(ctx, st, *rootFlag)
		if rootID == "" {
			fatal("msg broadcast requires --root or ENSEMBLE_ROOT_RUN_ID")
		}
		var projID string
		if rr, err := st.GetRun(ctx, rootID); err == nil {
			projID = rr.ProjectID
		}
		fromRun := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
		if fromRun == "" {
			fromRun = "human"
		}
		p, err := st.PostMessage(ctx, store.Post{
			ProjectID: projID,
			RootRunID: rootID,
			Channel:   "team:" + rootID,
			FromRun:   fromRun,
			ToRun:     "*",
			Kind:      *kind,
			Tag:       *kind,
			Ref:       strings.TrimSpace(*ref),
			Body:      body,
			NoWake:    *noWake,
		})
		if err != nil {
			fatal("%v", err)
		}
		if !p.NoWake {
			daemon.NotifyDaemonSocket(st.HomeDir())
		}
		fmt.Printf("Broadcast #%d to team %s\n", p.Seq, rootID)
		notifyUnreadPeerMail(ctx, st, rootID)

	case "inbox":
		fs := flag.NewFlagSet("msg inbox", flag.ExitOnError)
		rootFlag := fs.String("root", "", "root run ID")
		ack := fs.Bool("ack", true, "mark fetched messages as delivered/read")
		_ = fs.Parse(rest)
		runID := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
		rootID := resolveActiveRootID(ctx, st, *rootFlag)
		if runID == "" {
			runID = rootID
		}
		if rootID == "" || runID == "" {
			fatal("msg inbox requires ENSEMBLE_RUN_ID or --root")
		}
		if strings.TrimSpace(os.Getenv("ENSEMBLE_SWARM_GATEWAY_MODE")) != "" || strings.TrimSpace(os.Getenv("ENSEMBLE_HOOK_ROLE")) == "swarm-gateway" {
			// Defense in depth: Swarm Gateway must never mutate delivered_to_json.
			*ack = false
		}
		var (
			msgs []store.Post
			err  error
		)
		if *ack {
			msgs, err = st.PopUndeliveredMail(ctx, rootID, runID)
		} else {
			msgs, err = st.PeekUndeliveredMail(ctx, rootID, runID)
		}
		if err != nil {
			fatal("%v", err)
		}
		if len(msgs) == 0 {
			fmt.Println("No unread messages.")
			return
		}
		for _, m := range msgs {
			scope := "direct"
			if m.ToRun == "*" {
				scope = "broadcast"
			}
			fmt.Printf("#%d [%s %s] from=%s: %s\n", m.Seq, m.Kind, scope, m.FromRun, m.Body)
		}

	default:
		fatal("unknown msg subcommand: %s (expected send|broadcast|inbox)", sub)
	}
}

func cmdTeamCommand(ctx context.Context, st *store.Store, args []string) {
	if len(args) > 0 && args[0] == "close" {
		fs := flag.NewFlagSet("team close", flag.ExitOnError)
		rootFlag := fs.String("root", "", "root run ID")
		summary := fs.String("summary", "", "optional final summary / decision")
		chosen := fs.String("chosen", "", "optional winning decision")
		rejected := fs.String("rejected", "", "optional falsified alternatives")
		ref := fs.String("ref", "", "optional file:line or test reference")
		_ = fs.Parse(args[1:])

		rootID := resolveActiveRootID(ctx, st, *rootFlag)
		if rootID == "" && fs.NArg() > 0 && strings.HasPrefix(fs.Arg(0), "run_") {
			rootID = st.ResolveRootRunID(ctx, fs.Arg(0))
		}
		if rootID == "" {
			fatal("usage: ensemble team close [--root <root_run_id>] [--summary \"...\"]")
		}

		decText := strings.TrimSpace(*chosen)
		if decText == "" {
			decText = strings.TrimSpace(*summary)
		}
		if decText != "" {
			var body strings.Builder
			fmt.Fprintf(&body, "最终决策：%s", decText)
			if strings.TrimSpace(*rejected) != "" {
				fmt.Fprintf(&body, "\n排除方案与依据：%s", strings.TrimSpace(*rejected))
			}
			var proj store.Project
			var pid string
			if rr, err := st.GetRun(ctx, rootID); err == nil {
				pid = rr.ProjectID
				if p, perr := st.GetProject(ctx, pid); perr == nil {
					proj = p
				}
			}
			from := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
			if from == "" {
				from = rootID
			}
			_, _ = st.PostMessage(ctx, store.Post{
				ProjectID: pid,
				RootRunID: rootID,
				Channel:   "team:" + rootID,
				FromRun:   from,
				Kind:      "decision",
				Tag:       "decision",
				Ref:       strings.TrimSpace(*ref),
				Body:      body.String(),
			})
			if proj.Name != "" {
				_, _ = st.AppendStateDecision(proj, from, decText, strings.TrimSpace(*ref))
			}
		}

		n, err := st.CloseTeam(ctx, rootID, true)
		if err != nil {
			fatal("%v", err)
		}
		daemon.NotifyDaemonSocket(st.HomeDir())
		fmt.Printf("Closed team %s (%d peer(s) transitioned to done)\n", rootID, n)
		return
	}
	if len(args) > 0 && (args[0] == "retry-failed" || args[0] == "retry") {
		fs := flag.NewFlagSet("team retry-failed", flag.ExitOnError)
		rootFlag := fs.String("root", "", "root or member run ID (defaults to current team)")
		promptFlag := fs.String("prompt", "", "optional custom recovery instruction for failed shards")
		waitFlag := fs.Bool("wait", false, "wait until retried shards reach idle/done")
		timeout := fs.Duration("timeout", 30*time.Minute, "wait timeout when --wait is set")
		asJSON := fs.Bool("json", false, "output retried runs as JSON")
		_ = fs.Parse(args[1:])

		targetID := strings.TrimSpace(*rootFlag)
		remArgs := fs.Args()
		if targetID == "" && len(remArgs) > 0 && strings.HasPrefix(remArgs[0], "run_") {
			targetID = remArgs[0]
			remArgs = remArgs[1:]
		}
		rootID := resolveActiveRootID(ctx, st, targetID)
		if rootID == "" {
			fatal("usage: ensemble team retry-failed [--root <root_run_id>] [--prompt \"...\"]")
		}
		prompt := strings.TrimSpace(*promptFlag)
		if prompt == "" && len(remArgs) > 0 {
			prompt = strings.TrimSpace(strings.Join(remArgs, " "))
		}
		actor := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
		if actor == "" {
			actor = "human"
		}
		retried, err := st.RetryFailedTeamRuns(ctx, rootID, actor, prompt)
		if err != nil {
			fatal("%v", err)
		}
		daemon.NotifyDaemonSocket(st.HomeDir())
		if *asJSON {
			b, _ := json.MarshalIndent(retried, "", "  ")
			fmt.Println(string(b))
		} else {
			for _, r := range retried {
				name := r.ID
				if r.Label != "" {
					name = fmt.Sprintf("%s(%s)", r.Label, r.ID)
				}
				fmt.Printf("Retrying failed shard %s [turn=%d]\n", name, len(r.Turns))
			}
		}
		if *waitFlag {
			ids := make([]string, 0, len(retried))
			for _, r := range retried {
				ids = append(ids, r.ID)
			}
			if _, err := waitForRuns(ctx, st, ids, *timeout, false); err != nil {
				fatal("%v", err)
			}
		}
		return
	}
	if len(args) > 0 && args[0] == "status" {
		cmdPeers(ctx, st, args[1:])
		return
	}
	cmdSpawn(ctx, st, "team", args)
}

type multiStringFlag []string

func (m *multiStringFlag) String() string { return strings.Join(*m, ",") }
func (m *multiStringFlag) Set(v string) error {
	if s := strings.TrimSpace(v); s != "" {
		*m = append(*m, s)
	}
	return nil
}

func cmdSwarm(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("swarm", flag.ExitOnError)
	projRef := fs.String("project", os.Getenv("ENSEMBLE_PROJECT"), "project name or ID")
	workers := fs.Int("workers", 0, "number of equal leaderless peer workers (2..16; 0 = auto Swarm Gateway decides)")
	label := fs.String("label", "", "optional swarm label")
	sandboxMode := fs.String("sandbox", "", "sandbox mode override (worktree|isolated|readonly|orbstack|none)")
	agentCLI := fs.String("agent", "", "agent CLI override")
	model := fs.String("model", "", "model override")
	verifyCmd := fs.String("verify", "", "objective test oracle command")
	waitFlag := fs.Bool("wait", false, "wait until swarm completes")
	turnFlag := fs.Bool("turn", false, "with --wait, return once the swarm root yields idle instead of waiting for terminal state")
	timeout := fs.Duration("timeout", 30*time.Minute, "wait timeout when --wait is set")
	asJSON := fs.Bool("json", false, "output JSON")
	var taskFlags multiStringFlag
	fs.Var(&taskFlags, "task", "seed shared lock task (repeatable)")
	var attachFlags multiStringFlag
	fs.Var(&attachFlags, "attach", "attach local image/file path (repeatable, max 25MB each)")
	_ = fs.Parse(args)
	if strings.TrimSpace(*verifyCmd) != "" {
		requireHumanOperator("swarm --verify", st.HomeDir())
	}

	goal := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if len(attachFlags) > 0 {
		enriched, aerr := appendCLIAttachments(st.HomeDir(), goal, attachFlags)
		if aerr != nil {
			fatal("%v", aerr)
		}
		goal = enriched
	}
	proj, err := resolveProject(ctx, st, *projRef)
	if err != nil {
		fatal("%v", err)
	}
	root, peers, tasks, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Label:       *label,
		Goal:        goal,
		Workers:     *workers,
		Tasks:       taskFlags,
		SandboxMode: store.SandboxMode(*sandboxMode),
		AgentCLI:    *agentCLI,
		Model:       *model,
		VerifyCmd:   *verifyCmd,
		CreatedBy:   "human",
	})
	if err != nil {
		fatal("create swarm: %v", err)
	}
	daemon.NotifyDaemonSocket(st.HomeDir())
	if *asJSON {
		b, _ := json.MarshalIndent(map[string]any{
			"root":    root,
			"workers": peers,
			"tasks":   tasks,
		}, "", "  ")
		fmt.Println(string(b))
	} else if len(peers) == 0 {
		fmt.Printf("Started Swarm Gateway %s (auto mode: gateway will evaluate and launch workers)\n", root.ID)
	} else {
		fmt.Printf("Started leaderless swarm %s (%d equal peers, %d seeded tasks, 0 Lead tokens)\n", root.ID, len(peers), len(tasks))
	}
	if *waitFlag {
		if _, err := waitForRuns(ctx, st, []string{root.ID}, *timeout, *turnFlag); err != nil {
			fatal("%v", err)
		}
	}
}

func cmdSwarmLaunch(ctx context.Context, st *store.Store, args []string) {
	if err := runSwarmLaunch(ctx, st, args, os.Stdout); err != nil {
		fatal("%v", err)
	}
}

func runSwarmLaunch(ctx context.Context, st *store.Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("swarm-launch", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	workers := fs.Int("workers", 3, "number of equal leaderless peer workers (2..16)")
	var taskFlags multiStringFlag
	fs.Var(&taskFlags, "task", "seed shared lock task (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("swarm-launch accepts no positional arguments: %v", fs.Args())
	}
	callerID := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
	if callerID == "" {
		return fmt.Errorf("swarm-launch requires ENSEMBLE_RUN_ID of a depth-0 swarm root")
	}
	caller, err := st.GetRun(ctx, callerID)
	if err != nil {
		return fmt.Errorf("load caller run %s: %w", callerID, err)
	}
	if caller.Depth != 0 || caller.Mode != store.RunModeSwarm {
		return fmt.Errorf("caller %s is not a depth-0 swarm root (depth=%d mode=%s)", caller.ID, caller.Depth, caller.Mode)
	}
	peers, tasks, err := st.LaunchSwarmWorkers(ctx, caller.ID, *workers, taskFlags)
	if err != nil {
		return err
	}
	daemon.NotifyDaemonSocket(st.HomeDir())
	fmt.Fprintf(out, "Launched %d leaderless swarm workers under %s:\n", len(peers), caller.ID)
	for _, p := range peers {
		label := p.Label
		if label == "" {
			label = p.ID
		}
		fmt.Fprintf(out, "- %s\t%s\t[%s]\n", label, p.ID, p.Status)
	}
	if len(tasks) > 0 {
		fmt.Fprintf(out, "Seeded %d shared task(s).\n", len(tasks))
	}
	return nil
}

func cmdSwarmPost(ctx context.Context, st *store.Store, args []string) {
	if err := runSwarmPost(ctx, st, args, os.Stdout); err != nil {
		fatal("%v", err)
	}
}

func runSwarmPost(ctx context.Context, st *store.Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("swarm-post", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var taskFlags multiStringFlag
	fs.Var(&taskFlags, "task", "high-priority follow-up task (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	body := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if body == "" && len(taskFlags) == 0 {
		return fmt.Errorf("usage: ensemble swarm-post [--task \"...\"] \"<follow-up mission>\"")
	}
	callerID := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
	if callerID == "" {
		return fmt.Errorf("swarm-post requires ENSEMBLE_RUN_ID of a depth-0 swarm root")
	}
	caller, err := st.GetRun(ctx, callerID)
	if err != nil {
		return fmt.Errorf("load caller run %s: %w", callerID, err)
	}
	if caller.Depth != 0 || caller.Mode != store.RunModeSwarm {
		return fmt.Errorf("caller %s is not a depth-0 swarm root (depth=%d mode=%s)", caller.ID, caller.Depth, caller.Mode)
	}
	_, tasks, woken, err := st.PostSwarmFollowupWave(ctx, caller.ID, caller.ID, body, taskFlags, true)
	if err != nil {
		return err
	}
	daemon.NotifyDaemonSocket(st.HomeDir())
	fmt.Fprintf(out, "Posted follow-up wave to swarm %s blackboard (%d high-priority task(s), reopened %d warm worker(s)):\n", caller.ID, len(tasks), woken)
	for _, t := range tasks {
		fmt.Fprintf(out, "- %s [prio=%d] %s\n", t.ID, t.Priority, t.Title)
	}
	return nil
}
