package verifier

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/exposir/agent-ensemble/internal/guard"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
)

type Result struct {
	Passed             bool
	Output             string
	ChangedFiles       []string
	ProtectedViolation []string
}

// Run performs out-of-band verification after a run finishes:
// 1. Checks git status for protected-path tampering.
// 2. Runs optional deterministic verifyCmd in the worktree (or OrbStack container).
func Run(ctx context.Context, lease *sandbox.Lease, policy guard.Policy, verifyCmd string) Result {
	res := Result{Passed: true}

	// Hard outer wall A: verify protected branches (main/master/host HEAD) were not moved or deleted.
	if branchViolations := lease.VerifyAndRestoreProtectedBranches(ctx); len(branchViolations) > 0 {
		res.Passed = false
		res.ProtectedViolation = branchViolations
		res.Output = fmt.Sprintf("protected branch violation: %s", strings.Join(branchViolations, "; "))
		return res
	}

	// Readonly runs operate under read-only agent sandboxes directly on RepoRoot (where the human
	// may legitimately have local uncommitted edits); skip spawning `git status` on RepoRoot.
	if lease != nil && lease.Mode != store.SandboxReadonly {
		if changed, err := lease.ChangedFiles(ctx); err == nil {
			res.ChangedFiles = changed
			if violations := policy.CheckChangedFiles(changed); len(violations) > 0 {
				res.Passed = false
				res.ProtectedViolation = violations
				res.Output = fmt.Sprintf("protected path violation: modified %s", strings.Join(violations, ", "))
				return res
			}
		}
	}

	verifyCmd = strings.TrimSpace(verifyCmd)
	if verifyCmd == "" {
		return res
	}

	vctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	var cmd *exec.Cmd
	if lease.Mode == store.SandboxOrbStack {
		cmd = exec.CommandContext(vctx, "docker", sandbox.BuildOrbStackArgs(lease.WorkDir, "", verifyCmd)...)
	} else {
		cmd = exec.CommandContext(vctx, "sh", "-lc", verifyCmd)
		cmd.Dir = lease.WorkDir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil && cmd.Process.Pid > 0 {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 500 * time.Millisecond

	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	res.Output = strings.TrimSpace(buf.String())
	if err != nil {
		res.Passed = false
		if res.Output == "" {
			res.Output = err.Error()
		} else {
			res.Output += "\n(exit: " + err.Error() + ")"
		}
	}
	return res
}
