package verifier

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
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

// Run executes out-of-band deterministic verification:
// 1. Inspects git status for protected-path tampering (scheduler/hooks/secrets/protected_paths).
// 2. Runs verifyCmd (if specified) inside the worktree or OrbStack container.
func Run(ctx context.Context, lease *sandbox.Lease, policy guard.Policy, verifyCmd string) Result {
	res := Result{Passed: true}

	changed, err := lease.ChangedFiles(ctx)
	if err == nil {
		res.ChangedFiles = changed
		violations := policy.CheckChangedFiles(changed)
		if len(violations) > 0 {
			res.Passed = false
			res.ProtectedViolation = violations
			res.Output = fmt.Sprintf("protected path violation: modified %s", strings.Join(violations, ", "))
			return res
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
		args := sandbox.BuildOrbStackArgs(lease.WorkDir, "", verifyCmd)
		cmd = exec.CommandContext(vctx, "docker", args...)
	} else {
		cmd = exec.CommandContext(vctx, "sh", "-lc", verifyCmd)
		cmd.Dir = lease.WorkDir
	}

	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err = cmd.Run()
	res.Output = strings.TrimSpace(buf.String())
	if err != nil {
		res.Passed = false
		if res.Output == "" {
			res.Output = err.Error()
		} else {
			res.Output = res.Output + "\n(exit: " + err.Error() + ")"
		}
	}
	return res
}
