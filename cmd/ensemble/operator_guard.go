// [INPUT]: 依赖 internal/store（DefaultHomeDir、GetRun 与 Run 状态模型）、标准库 context、os、os/exec、path/filepath、strconv、strings 与 fmt
// [OUTPUT]: 提供 agentSandboxReason、humanOperatorViolation、requireHumanOperator 与 approveExecBlockedReason 权限边界判定器
// [POS]: cmd/ensemble 的人类操作者身份校验层，覆盖环境变量、托管 worktree 路径、daemon.pid、祖先进程链检测与 depth-0 根组长 --exec/--dir 审批资格核验
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/exposir/agent-ensemble/internal/store"
)

type procAncestor struct {
	PID     int
	Command string
}

// procAncestorChain is replaceable by unit tests to simulate live daemon or peer worker ancestry.
var procAncestorChain = defaultProcAncestorChain

func defaultProcAncestorChain() []procAncestor {
	var out []procAncestor
	pid := os.Getppid()
	for hop := 0; hop < 16 && pid > 1; hop++ {
		raw, err := exec.Command("ps", "-o", "ppid=,command=", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			break
		}
		line := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
		if line == "" {
			break
		}
		idx := strings.IndexAny(line, " \t")
		if idx <= 0 {
			break
		}
		ppid, err := strconv.Atoi(strings.TrimSpace(line[:idx]))
		if err != nil {
			break
		}
		out = append(out, procAncestor{PID: pid, Command: strings.TrimSpace(line[idx:])})
		if ppid == pid {
			break
		}
		pid = ppid
	}
	return out
}

func absResolved(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil && real != "" {
		return real
	}
	return abs
}

func pathInsideDir(path, dir string) bool {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(dir) == "" {
		return false
	}
	p := absResolved(path)
	d := absResolved(dir)
	if p == d {
		return true
	}
	return strings.HasPrefix(p, d+string(os.PathSeparator))
}

func managedWorktreeRoots(homeDir string) []string {
	var roots []string
	seen := map[string]bool{}
	for _, home := range []string{homeDir, store.DefaultHomeDir()} {
		if strings.TrimSpace(home) == "" {
			continue
		}
		root := absResolved(filepath.Join(home, "worktrees"))
		if !seen[root] {
			seen[root] = true
			roots = append(roots, root)
		}
	}
	return roots
}

func daemonPIDMatches(homeDir string, ancestors []procAncestor) (int, bool) {
	if len(ancestors) == 0 {
		return 0, false
	}
	byPID := make(map[int]bool, len(ancestors))
	for _, a := range ancestors {
		byPID[a.PID] = true
	}
	seen := map[string]bool{}
	for _, home := range []string{homeDir, store.DefaultHomeDir()} {
		if strings.TrimSpace(home) == "" {
			continue
		}
		path := filepath.Join(home, "daemon.pid")
		if seen[path] {
			continue
		}
		seen[path] = true
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err == nil && pid > 0 && byPID[pid] {
			return pid, true
		}
	}
	return 0, false
}

func commandRunsEnsembleDaemon(cmd string) bool {
	fields := strings.Fields(cmd)
	if len(fields) < 2 {
		return false
	}
	bin := strings.ToLower(filepath.Base(fields[0]))
	if !strings.Contains(bin, "ensemble") {
		return false
	}
	for _, field := range fields[1:] {
		if field == "--" {
			break
		}
		if field == "daemon" {
			return true
		}
	}
	return false
}

func commandIsPeerWorker(cmd string) bool {
	fields := strings.Fields(cmd)
	if len(fields) < 2 {
		return false
	}
	bin := strings.ToLower(filepath.Base(fields[0]))
	if !strings.Contains(bin, "peer") {
		return false
	}
	for _, field := range fields[1:] {
		if strings.HasPrefix(field, "ens-run_") {
			return true
		}
	}
	return false
}

func agentSandboxReason(homeDir string) string {
	if caller := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID")); caller != "" {
		return "ENSEMBLE_RUN_ID=" + caller
	}
	if cwd, err := os.Getwd(); err == nil {
		for _, root := range managedWorktreeRoots(homeDir) {
			if pathInsideDir(cwd, root) {
				return "cwd inside managed worktree sandbox " + root
			}
		}
	}
	ancestors := procAncestorChain()
	if pid, ok := daemonPIDMatches(homeDir, ancestors); ok {
		return fmt.Sprintf("ancestor pid %d matched daemon.pid", pid)
	}
	for _, a := range ancestors {
		if commandRunsEnsembleDaemon(a.Command) {
			return fmt.Sprintf("ancestor pid %d is ensemble daemon", a.PID)
		}
		if commandIsPeerWorker(a.Command) {
			return fmt.Sprintf("ancestor pid %d is peer worker tree", a.PID)
		}
	}
	return ""
}

// approveExecBlockedReason decides whether the caller may attach --exec/--dir to an approval.
// Humans outside agent sandboxes always pass. Inside a sandbox only a verified depth-0,
// non-terminal root run (team lead or swarm gateway) read from SQLite is allowed; child
// workers, missing ENSEMBLE_RUN_ID and terminal roots stay hard-blocked.
func approveExecBlockedReason(ctx context.Context, st *store.Store, runID, execCmd, execDir, homeDir string) string {
	if strings.TrimSpace(execCmd) == "" && strings.TrimSpace(execDir) == "" {
		return ""
	}
	sandbox := agentSandboxReason(homeDir)
	if sandbox == "" {
		return ""
	}
	const callerHint = "only a human operator or a verified depth-0 root lead/swarm gateway (non-terminal run) may submit --exec/--dir; workers must report prepared scripts, commands and verification evidence to the lead/gateway for review（子工蜂请将准备好的脚本、命令与验证证据上报组长或蜂群入口）"
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return sandbox + "; missing ENSEMBLE_RUN_ID root identity: " + callerHint
	}
	if st == nil {
		return fmt.Sprintf("%s; cannot verify ENSEMBLE_RUN_ID=%s without store: %s", sandbox, runID, callerHint)
	}
	run, err := st.GetRun(ctx, runID)
	if err != nil {
		return fmt.Sprintf("%s; ENSEMBLE_RUN_ID=%s not found: %s", sandbox, runID, callerHint)
	}
	if run.Depth == 0 && !run.Status.IsTerminal() {
		return ""
	}
	return fmt.Sprintf("%s; ENSEMBLE_RUN_ID=%s (depth=%d status=%s): %s", sandbox, runID, run.Depth, run.Status, callerHint)
}

func humanOperatorViolation(cmdName, homeDir string) string {
	reason := agentSandboxReason(homeDir)
	if reason == "" {
		return ""
	}
	return fmt.Sprintf("[ensemble-guard] BLOCKED: 'ensemble %s' is restricted to human operators outside agent sandboxes (%s).", cmdName, reason)
}

func requireHumanOperator(cmdName, homeDir string) {
	if msg := humanOperatorViolation(cmdName, homeDir); msg != "" {
		fmt.Fprintln(os.Stderr, msg)
		os.Exit(126)
	}
}
