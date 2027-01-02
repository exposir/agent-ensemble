// [INPUT]: 依赖 internal/store、internal/daemon、同包 turn_orchestration.go 与标准库 encoding/json、flag、fmt、io、mime、net/http、os、path/filepath、sort、strconv、strings
// [OUTPUT]: 提供远程运维 CLI 子命令（cmdPS 含 --archived、cmdShow 含归档池回落与轮次编排事实摘要、cmdArchive、cmdRename 与 cmdSwarmScale 优先 daemon HTTP、cmdProjectSetBudget）、本地附件归档器 appendCLIAttachments 与工作目录项目自动匹配
// [POS]: cmd/ensemble 的远程终端视图与附件桥接层，支撑 Paseo/终端单命令查看团队进度、提取结论、挂载图片附件与调整预算上限
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/store"
)

const (
	cliMaxAttachmentBytes = 25 << 20 // 25 MB (aligned with internal/web/handlers_attachments.go)
	cliAttachmentsHeader  = "## Attached Files (Inspect directly with Read/image tools)"
)

type psTeamSummary struct {
	Root      store.Run        `json:"root"`
	Project   string           `json:"project"`
	Peers     []store.Run      `json:"peers"`
	Tasks     []store.TeamTask `json:"tasks"`
	TasksDone int              `json:"tasks_done"`
	TotalUSD  float64          `json:"total_usd"`
	Active    bool             `json:"active"`
}

func isRunActiveStatus(st store.RunStatus) bool {
	return st != "" && !st.IsTerminal()
}

func runErrorSnippet(r store.Run) string {
	if s := strings.TrimSpace(r.LastError); s != "" {
		return trimLine(s, 140)
	}
	if n := len(r.Turns); n > 0 {
		if s := strings.TrimSpace(r.Turns[n-1].Error); s != "" {
			return trimLine(s, 140)
		}
	}
	return ""
}

func latestOutputTurn(r store.Run) (store.RunTurn, int) {
	for i := len(r.Turns) - 1; i >= 0; i-- {
		if strings.TrimSpace(r.Turns[i].Output) != "" {
			return r.Turns[i], i
		}
	}
	if n := len(r.Turns); n > 0 {
		return r.Turns[n-1], n - 1
	}
	return store.RunTurn{
		Seq:        1,
		CreatedBy:  r.CreatedBy,
		CreatedAt:  r.CreatedAt,
		FinishedAt: r.FinishedAt,
	}, 0
}

func latestTurnOutput(r store.Run) string {
	for i := len(r.Turns) - 1; i >= 0; i-- {
		if out := strings.TrimSpace(r.Turns[i].Output); out != "" {
			return out
		}
	}
	return strings.TrimSpace(r.Output)
}

func buildPSTeams(ctx context.Context, st *store.Store, projFilter string) ([]psTeamSummary, error) {
	projects, err := st.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	projNames := make(map[string]string, len(projects))
	var filterPID string
	for _, p := range projects {
		projNames[p.ID] = p.Name
		if projFilter != "" && (p.ID == projFilter || p.Name == projFilter) {
			filterPID = p.ID
		}
	}
	if projFilter != "" && filterPID == "" {
		return nil, fmt.Errorf("project %q not found", projFilter)
	}

	// Fetch unfiltered active runs first so cross-repo children stay attached to their
	// initiating root session rather than turning into orphan top-level sessions under --project.
	runs, err := st.ListRuns(ctx, "", "", 400)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]store.Run, len(runs))
	for _, r := range runs {
		byID[r.ID] = r
	}

	rootOf := func(r store.Run) string {
		cur := r
		for hop := 0; hop < 8 && cur.ParentRunID != ""; hop++ {
			parent, ok := byID[cur.ParentRunID]
			if !ok {
				fetched, ferr := st.GetRun(ctx, cur.ParentRunID)
				if ferr != nil {
					break
				}
				byID[fetched.ID] = fetched
				parent = fetched
			}
			cur = parent
		}
		return cur.ID
	}

	groups := make(map[string]*psTeamSummary)
	for _, r := range runs {
		rid := rootOf(r)
		g, ok := groups[rid]
		if !ok {
			rootRun, exists := byID[rid]
			if !exists {
				rootRun = r
			}
			pName := projNames[rootRun.ProjectID]
			if pName == "" {
				pName = rootRun.ProjectID
			}
			g = &psTeamSummary{
				Root:    rootRun,
				Project: pName,
			}
			groups[rid] = g
		}
		if r.ID != rid {
			g.Peers = append(g.Peers, r)
		}
		g.TotalUSD += r.CostUSD
		if isRunActiveStatus(r.Status) {
			g.Active = true
		}
	}

	out := make([]psTeamSummary, 0, len(groups))
	for _, g := range groups {
		if filterPID != "" && g.Root.ProjectID != filterPID {
			continue
		}
		sort.Slice(g.Peers, func(i, j int) bool {
			return g.Peers[i].CreatedAt.Before(g.Peers[j].CreatedAt)
		})
		if tasks, err := st.ListTeamTasks(ctx, g.Root.ID); err == nil {
			g.Tasks = tasks
			for _, t := range tasks {
				if t.Status == store.TaskDone {
					g.TasksDone++
				}
			}
		}
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Active != out[j].Active {
			return out[i].Active
		}
		return out[i].Root.UpdatedAt.After(out[j].Root.UpdatedAt)
	})
	return out, nil
}

func buildArchivedPSTeams(ctx context.Context, st *store.Store, projFilter string, limit int) ([]psTeamSummary, error) {
	projects, err := st.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	projNames := make(map[string]string, len(projects))
	var filterPID string
	for _, p := range projects {
		projNames[p.ID] = p.Name
		if projFilter != "" && (p.ID == projFilter || p.Name == projFilter) {
			filterPID = p.ID
		}
	}
	if projFilter != "" && filterPID == "" {
		return nil, fmt.Errorf("project %q not found", projFilter)
	}
	fetchLimit := 200
	if limit > 0 && limit < fetchLimit {
		fetchLimit = limit
	}
	roots, err := st.ListArchivedRuns(ctx, filterPID, fetchLimit)
	if err != nil {
		return nil, err
	}
	out := make([]psTeamSummary, 0, len(roots))
	for _, root := range roots {
		pName := projNames[root.ProjectID]
		if pName == "" {
			pName = root.ProjectID
		}
		g := psTeamSummary{Root: root, Project: pName}
		peers, _ := st.ListTeamPeers(ctx, root.ID)
		for _, p := range peers {
			g.TotalUSD += p.CostUSD
			if p.ID != root.ID {
				g.Peers = append(g.Peers, p)
			}
		}
		if tasks, terr := st.ListTeamTasks(ctx, root.ID); terr == nil {
			g.Tasks = tasks
			for _, t := range tasks {
				if t.Status == store.TaskDone {
					g.TasksDone++
				}
			}
		}
		out = append(out, g)
	}
	return out, nil
}

func cmdArchive(ctx context.Context, st *store.Store, args []string) {
	requireHumanOperator("archive", st.HomeDir())
	fs := flag.NewFlagSet("archive", flag.ExitOnError)
	unarchive := fs.Bool("unarchive", false, "restore an archived session back to the active list")
	pos := parseFlagsAnywhere(fs, args)
	id := ""
	if len(pos) > 0 {
		id = strings.TrimSpace(pos[0])
	}
	if id == "" {
		fatal("usage: ensemble archive <run_id> [--unarchive]")
	}
	archived := !*unarchive
	affected := 0
	if handled, n, derr := tryDaemonArchive(ctx, st, id, archived); handled {
		if derr != nil {
			fatal("%v", derr)
		}
		affected = n
	} else {
		n, err := st.ArchiveRunFamily(ctx, id, archived)
		if err != nil {
			fatal("%v", err)
		}
		affected = n
		daemon.NotifyDaemonSocket(st.HomeDir())
	}
	if archived {
		fmt.Printf("Archived session %s (%d runs; worktree/branch preserved). Restore with `ensemble archive %s --unarchive` or view with `ensemble ps --archived`.\n", id, affected, id)
		return
	}
	fmt.Printf("Restored session %s (%d runs). View with `ensemble ps --all` or `ensemble show %s`.\n", id, affected, id)
}

func cmdRename(ctx context.Context, st *store.Store, args []string) {
	if len(args) < 2 {
		fatal("usage: ensemble rename <run_id> \"<title>\"")
	}
	id := strings.TrimSpace(args[0])
	label := strings.TrimSpace(strings.Join(args[1:], " "))
	if id == "" || label == "" {
		fatal("usage: ensemble rename <run_id> \"<title>\"")
	}
	var (
		updated store.Run
		err     error
	)
	if handled, res, derr := tryDaemonRename(ctx, st, id, label); handled {
		if derr != nil {
			fatal("%v", derr)
		}
		updated = res
	} else {
		updated, err = st.RenameRun(ctx, id, label)
		if err != nil {
			fatal("%v", err)
		}
		daemon.NotifyDaemonSocket(st.HomeDir())
	}
	fmt.Printf("Renamed %s -> %s\n", updated.ID, updated.Label)
}

func cmdSwarmScale(ctx context.Context, st *store.Store, args []string) {
	if err := runSwarmScale(ctx, st, args, os.Stdout); err != nil {
		fatal("%v", err)
	}
}

func runSwarmScale(ctx context.Context, st *store.Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("swarm-scale", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addFlag := fs.Int("add", 0, "number of new equal peer workers to add (1..16)")
	targetFlag := fs.Int("target", 0, "desired active worker concurrency (1..16; scales up or down)")
	asJSON := fs.Bool("json", false, "output JSON")
	pos := parseFlagsAnywhere(fs, args)
	id := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
	if len(pos) > 0 {
		id = strings.TrimSpace(pos[0])
	}
	if id == "" || (*addFlag <= 0 && *targetFlag <= 0) {
		return fmt.Errorf("usage: ensemble swarm-scale [run_id] [--add N | --target N] [--json]")
	}
	var res store.SwarmScaleResult
	var err error
	if handled, daemonRes, derr := tryDaemonScaleSwarm(ctx, st, id, *addFlag, *targetFlag); handled {
		if derr != nil {
			return derr
		}
		res = daemonRes
	} else {
		rootID := st.ResolveRootRunID(ctx, id)
		peers, perr := st.ListTeamPeers(ctx, rootID)
		if perr != nil {
			return perr
		}
		var allWorkers, activeWorkers []store.Run
		for _, p := range peers {
			if p.Depth > 0 {
				allWorkers = append(allWorkers, p)
				if !p.Status.IsTerminal() {
					activeWorkers = append(activeWorkers, p)
				}
			}
		}
		if *addFlag <= 0 && *targetFlag > 0 && *targetFlag < len(activeWorkers) {
			drop := len(activeWorkers) - *targetFlag
			sort.SliceStable(activeWorkers, func(i, j int) bool { return activeWorkers[i].CreatedAt.After(activeWorkers[j].CreatedAt) })
			cancelled := make([]store.Run, 0, drop)
			for _, v := range activeWorkers[:drop] {
				if uerr := st.UpdateRunStatus(ctx, v.ID, store.RunCancelled, "", "", "", "scaled down via CLI", 0, 0); uerr != nil {
					return uerr
				}
				_, _ = st.ReleaseOwnerTasks(ctx, v.ID)
				if cur, gerr := st.GetRun(ctx, v.ID); gerr == nil {
					cancelled = append(cancelled, cur)
				}
			}
			root, _ := st.GetRun(ctx, rootID)
			res = store.SwarmScaleResult{Root: root, Woken: []store.Run{}, Spawned: []store.Run{}, Cancelled: cancelled, PoolSize: len(allWorkers), ActiveSize: max(0, len(activeWorkers)-len(cancelled))}
		} else {
			if res, err = st.ScaleSwarmWorkers(ctx, rootID, *addFlag, *targetFlag); err != nil {
				return err
			}
		}
		daemon.NotifyDaemonSocket(st.HomeDir())
	}
	if *asJSON {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Fprintln(out, string(b))
		return nil
	}
	fmt.Fprintf(out, "Scaled swarm %s: pool=%d active=%d (woken=%d, spawned=%d, cancelled=%d)\n",
		res.Root.ID, res.PoolSize, res.ActiveSize, len(res.Woken), len(res.Spawned), len(res.Cancelled))
	return nil
}

func cmdPS(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("ps", flag.ExitOnError)
	allFlag := fs.Bool("all", false, "include finished recent sessions")
	archivedFlag := fs.Bool("archived", false, "show archived sessions pool")
	projFilter := fs.String("project", "", "filter by project name or ID")
	limit := fs.Int("limit", 10, "max sessions to display when --all or --archived is set")
	asJSON := fs.Bool("json", false, "output JSON")
	_ = parseFlagsAnywhere(fs, args)

	var (
		teams []psTeamSummary
		err   error
	)
	if *archivedFlag {
		teams, err = buildArchivedPSTeams(ctx, st, strings.TrimSpace(*projFilter), *limit)
	} else {
		teams, err = buildPSTeams(ctx, st, strings.TrimSpace(*projFilter))
	}
	if err != nil {
		fatal("%v", err)
	}
	var shown []psTeamSummary
	activeCount := 0
	if *archivedFlag {
		shown = teams
	} else {
		for _, tm := range teams {
			if tm.Active {
				activeCount++
			}
			if *allFlag || tm.Active {
				shown = append(shown, tm)
			}
		}
	}
	if (*allFlag || *archivedFlag) && *limit > 0 && len(shown) > *limit {
		shown = shown[:*limit]
	}
	if *asJSON {
		b, _ := json.MarshalIndent(shown, "", "  ")
		fmt.Println(string(b))
		return
	}
	if len(shown) == 0 {
		if *archivedFlag {
			fmt.Println("No archived sessions. (Use `ensemble ps --all` to view active and recent sessions.)")
			return
		}
		fmt.Println("No active sessions. (Use `ensemble ps --all` to view recent completed sessions, or `ensemble ps --archived` for archived sessions.)")
		return
	}
	if *archivedFlag {
		fmt.Printf("Archived sessions: %d shown\n", len(shown))
	} else {
		fmt.Printf("Sessions: %d shown (%d active)\n", len(shown), activeCount)
	}
	projNames := map[string]string{}
	if projs, perr := st.ListProjects(ctx); perr == nil {
		for _, p := range projs {
			projNames[p.ID] = p.Name
		}
	}
	for _, tm := range shown {
		mode := tm.Root.Mode
		if mode == "" {
			mode = store.RunModeTeam
		}
		taskPart := ""
		if len(tm.Tasks) > 0 {
			taskPart = fmt.Sprintf("  tasks=%d/%d", tm.TasksDone, len(tm.Tasks))
		}
		goal := trimLine(tm.Root.Goal, 72)
		fmt.Printf("\n%s  [%s · %s]  %-10s  turns=%d%s  spend=$%.2f\n  %s\n",
			tm.Root.ID, tm.Project, mode, tm.Root.Status, len(tm.Root.Turns), taskPart, tm.TotalUSD, goal)
		if errTxt := runErrorSnippet(tm.Root); errTxt != "" {
			fmt.Printf("  ! root error: %s\n", errTxt)
		}
		for i, p := range tm.Peers {
			branch := "├─"
			if i == len(tm.Peers)-1 {
				branch = "└─"
			}
			lbl := p.Label
			if lbl == "" {
				lbl = "peer"
			}
			repoTag := ""
			if p.ProjectID != "" && p.ProjectID != tm.Root.ProjectID {
				name := projNames[p.ProjectID]
				if name == "" {
					name = p.ProjectID
				}
				repoTag = " [" + name + "]"
			}
			errSuffix := ""
			if e := runErrorSnippet(p); e != "" {
				errSuffix = "  err: " + trimLine(e, 90)
			}
			fmt.Printf("  %s %-16s (%s)%s  %-10s  %dt  $%.2f%s\n",
				branch, lbl, p.ID, repoTag, p.Status, len(p.Turns), p.CostUSD, errSuffix)
		}
	}
}

func cmdShow(ctx context.Context, st *store.Store, args []string) {
	fs := flag.NewFlagSet("show", flag.ExitOnError)
	allTurns := fs.Bool("turns", false, "print every turn instead of only the latest output")
	asJSON := fs.Bool("json", false, "output JSON")
	pos := parseFlagsAnywhere(fs, args)

	targetID := ""
	if len(pos) > 0 {
		targetID = strings.TrimSpace(pos[0])
	}
	if err := renderShowTo(ctx, st, targetID, *allTurns, *asJSON, os.Stdout); err != nil {
		fatal("%v", err)
	}
}

func renderShowTo(ctx context.Context, st *store.Store, targetID string, allTurns, asJSON bool, w io.Writer) error {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		teams, err := buildPSTeams(ctx, st, "")
		if err != nil {
			return err
		}
		if len(teams) == 0 {
			archived, aerr := buildArchivedPSTeams(ctx, st, "", 1)
			if aerr != nil {
				return aerr
			}
			if len(archived) == 0 {
				return fmt.Errorf("no runs found")
			}
			targetID = archived[0].Root.ID
		} else {
			targetID = teams[0].Root.ID
		}
	}

	r, err := st.GetRun(ctx, targetID)
	if err != nil {
		return err
	}
	rootID := st.ResolveRootRunID(ctx, r.ID)
	peers, _ := st.ListTeamPeers(ctx, rootID)
	tasks, _ := st.ListTeamTasks(ctx, rootID)
	projName := r.ProjectID
	if p, perr := st.GetProject(ctx, r.ProjectID); perr == nil {
		projName = p.Name
	}

	if asJSON {
		b, _ := json.MarshalIndent(map[string]any{
			"run":     r,
			"project": projName,
			"peers":   peers,
			"tasks":   tasks,
		}, "", "  ")
		fmt.Fprintln(w, string(b))
		return nil
	}

	posts, _ := st.ListTeamPosts(ctx, rootID)
	approvals, _ := st.ListApprovals(ctx, "", 500)

	totalUSD := 0.0
	for _, p := range peers {
		totalUSD += p.CostUSD
	}
	if totalUSD == 0 {
		totalUSD = r.CostUSD
	}
	fmt.Fprintf(w, "=== %s [%s · %s] status=%s turns=%d spend=$%.2f ===\n",
		r.ID, projName, r.Mode, r.Status, len(r.Turns), totalUSD)
	fmt.Fprintf(w, "Goal: %s\n", trimLine(r.Goal, 160))
	if errTxt := runErrorSnippet(r); errTxt != "" {
		fmt.Fprintf(w, "Error: %s\n", errTxt)
	}
	if len(peers) > 1 {
		parts := make([]string, 0, len(peers)-1)
		for _, p := range peers {
			if p.ID == rootID {
				continue
			}
			lbl := p.Label
			if lbl == "" {
				lbl = p.ID
			}
			parts = append(parts, fmt.Sprintf("%s=%s", lbl, p.Status))
		}
		fmt.Fprintf(w, "Peers: %s\n", strings.Join(parts, ", "))
	}
	if len(tasks) > 0 {
		done := 0
		for _, t := range tasks {
			if t.Status == store.TaskDone {
				done++
			}
		}
		fmt.Fprintf(w, "Tasks: %d/%d done\n", done, len(tasks))
	}

	if allTurns && len(r.Turns) > 0 {
		for i, t := range r.Turns {
			fmt.Fprintf(w, "\n--- Turn #%d (%s) ---\n", t.Seq, t.CreatedBy)
			fmt.Fprintf(w, "[编排] %s\n", formatTurnOrchestrationLine(r, t, i, peers, tasks, posts, approvals))
			if out := strings.TrimSpace(t.Output); out != "" {
				fmt.Fprintln(w, out)
			} else if t.Error != "" {
				fmt.Fprintf(w, "error: %s\n", t.Error)
			} else {
				fmt.Fprintln(w, "(no output)")
			}
		}
		return nil
	}

	turn, turnIdx := latestOutputTurn(r)
	fmt.Fprintf(w, "\n[编排] %s\n", formatTurnOrchestrationLine(r, turn, turnIdx, peers, tasks, posts, approvals))
	if out := latestTurnOutput(r); out != "" {
		fmt.Fprintln(w, out)
	} else {
		fmt.Fprintln(w, "(no output yet)")
	}
	return nil
}

func cmdProjectSetBudget(ctx context.Context, st *store.Store, args []string) {
	requireHumanOperator("project set-budget", st.HomeDir())
	if len(args) < 2 {
		fatal("usage: ensemble project set-budget <project|all> <usd|0|unlimited>")
	}
	projRef := strings.TrimSpace(args[0])
	rawVal := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(args[1]), "$"))
	var usd float64
	switch rawVal {
	case "0", "unlimited", "off", "none":
		usd = 0
	default:
		v, err := strconv.ParseFloat(rawVal, 64)
		if err != nil || v < 0 {
			fatal("budget must be >= 0 USD or 'unlimited', got %q", args[1])
		}
		usd = v
	}
	formatBudget := func(v float64) string {
		if v <= 0 {
			return "unlimited"
		}
		return fmt.Sprintf("$%.2f/session", v)
	}
	if strings.EqualFold(projRef, "all") {
		list, err := st.ListProjects(ctx)
		if err != nil {
			fatal("%v", err)
		}
		for _, p := range list {
			p.MaxBudgetUSD = usd
			if _, err := st.UpsertProject(ctx, p); err != nil {
				fatal("update %s: %v", p.Name, err)
			}
		}
		fmt.Printf("Updated %d project(s) per-session budget ceiling -> %s\n", len(list), formatBudget(usd))
		return
	}
	p, err := st.GetProject(ctx, projRef)
	if err != nil {
		fatal("project %q not found: %v", projRef, err)
	}
	oldMax := p.MaxBudgetUSD
	p.MaxBudgetUSD = usd
	updated, err := st.UpsertProject(ctx, p)
	if err != nil {
		fatal("%v", err)
	}
	fmt.Printf("Updated %s per-session budget: %s -> %s (cumulative spend: $%.2f)\n",
		updated.Name, formatBudget(oldMax), formatBudget(updated.MaxBudgetUSD), updated.BudgetUsedUSD)
}

func matchProjectByCWD(projects []store.Project, cwd string) (store.Project, bool) {
	absCWD, err := filepath.Abs(cwd)
	if err != nil {
		return store.Project{}, false
	}
	if realCWD, err := filepath.EvalSymlinks(absCWD); err == nil && realCWD != "" {
		absCWD = realCWD
	}
	var best store.Project
	bestLen := -1
	for _, p := range projects {
		pPath := filepath.Clean(p.Path)
		if realP, err := filepath.EvalSymlinks(pPath); err == nil && realP != "" {
			pPath = realP
		}
		if absCWD == pPath || strings.HasPrefix(absCWD, pPath+string(os.PathSeparator)) {
			if len(pPath) > bestLen {
				best = p
				bestLen = len(pPath)
			}
		}
	}
	return best, bestLen >= 0
}

func appendCLIAttachments(homeDir, prompt string, paths []string) (string, error) {
	if len(paths) == 0 {
		return prompt, nil
	}
	dir := filepath.Join(homeDir, "attachments")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	lines := make([]string, 0, len(paths))
	for _, rawPath := range paths {
		src := strings.TrimSpace(rawPath)
		if src == "" {
			continue
		}
		info, err := os.Stat(src)
		if err != nil {
			return "", fmt.Errorf("attach %q: %w", src, err)
		}
		if info.IsDir() {
			return "", fmt.Errorf("attach %q: directories are not supported", src)
		}
		if info.Size() == 0 {
			return "", fmt.Errorf("attach %q: file is empty", src)
		}
		if info.Size() > cliMaxAttachmentBytes {
			return "", fmt.Errorf("attach %q: exceeds 25MB limit", src)
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return "", fmt.Errorf("attach %q: %w", src, err)
		}
		origName := filepath.Base(src)
		mimeType := detectCLIAttachmentMime(origName, data)
		safeName := sanitizeCLIAttachmentName(origName)
		attID := store.NewID("att")
		storedName := fmt.Sprintf("%s_%s", attID, safeName)
		dst := filepath.Join(dir, storedName)
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return "", fmt.Errorf("write attachment %q: %w", dst, err)
		}
		kind := "file"
		if strings.HasPrefix(strings.ToLower(mimeType), "image/") {
			kind = "image"
		}
		lines = append(lines, fmt.Sprintf("- [%s] %s (`%s`, %s) | url:/api/attachments/%s | path:`%s`",
			kind, origName, mimeType, fmtCLIAttachmentSize(int64(len(data))), storedName, dst))
	}
	if len(lines) == 0 {
		return prompt, nil
	}
	base := strings.TrimSpace(prompt)
	if base == "" {
		base = "请结合附件内容进行分析与处理。"
	}
	return base + "\n\n" + cliAttachmentsHeader + "\n" + strings.Join(lines, "\n"), nil
}

func sanitizeCLIAttachmentName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == "/" || base == ".." {
		base = "attachment"
	}
	var b strings.Builder
	for _, r := range base {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_':
			b.WriteRune(r)
		case r >= 0x4e00 && r <= 0x9fff:
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	clean := strings.Trim(b.String(), "._")
	if clean == "" {
		clean = "attachment"
	}
	return clean
}

func detectCLIAttachmentMime(filename string, data []byte) string {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".md", ".markdown":
		return "text/markdown"
	}
	if ext := strings.ToLower(filepath.Ext(filename)); ext != "" {
		if byExt := mime.TypeByExtension(ext); byExt != "" {
			return strings.Split(byExt, ";")[0]
		}
	}
	if len(data) > 0 {
		return strings.Split(http.DetectContentType(data), ";")[0]
	}
	return "application/octet-stream"
}

func fmtCLIAttachmentSize(bytes int64) string {
	if bytes <= 0 {
		return "0 B"
	}
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	units := []string{"KB", "MB", "GB"}
	v := float64(bytes) / 1024.0
	idx := 0
	for v >= 1024 && idx < len(units)-1 {
		v /= 1024
		idx++
	}
	if v >= 10 {
		return fmt.Sprintf("%.0f %s", v, units[idx])
	}
	return fmt.Sprintf("%.1f %s", v, units[idx])
}
