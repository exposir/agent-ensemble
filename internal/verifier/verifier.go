// [INPUT]: 依赖 internal/guard、internal/sandbox、internal/store、pkg/peercore/procgroup 与标准库 os、os/exec、encoding/json、context
// [OUTPUT]: 导出 Result 结构、DetectDefaultVerifyCmd 仓库默认门禁探测器与 Run 确定性验收执行器
// [POS]: internal/verifier 的独立客观验收层，在轮次结束时核验受保护分支/路径并在代码改动时兜底执行仓库测试门禁
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package verifier

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/exposir/agent-ensemble/internal/guard"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
	"github.com/exposir/agent-peer/pkg/peercore/procgroup"
)

type Result struct {
	Passed             bool
	Output             string
	EffectiveCmd       string
	AutoDetected       bool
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
	if isVerifyOptOut(verifyCmd) {
		return res
	}
	if verifyCmd == "" && lease != nil && lease.Mode != store.SandboxReadonly && hasVerifiableCodeChanges(res.ChangedFiles) {
		if detected := DetectDefaultVerifyCmd(lease.WorkDir); detected != "" {
			verifyCmd = detected
			res.AutoDetected = true
		}
	}
	if verifyCmd == "" {
		return res
	}
	res.EffectiveCmd = verifyCmd

	if lease.Mode == store.SandboxOrbStack {
		vctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(vctx, "docker", sandbox.BuildOrbStackArgs(lease.WorkDir, "", verifyCmd)...)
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
			if res.AutoDetected {
				res.Output = fmt.Sprintf("[auto-verify: %s]\n%s", verifyCmd, res.Output)
			}
		}
		return res
	}

	sres, err := procgroup.RunShell(ctx, verifyCmd, procgroup.ShellOpts{
		ShellBin:  "sh",
		Login:     true,
		CWD:       lease.WorkDir,
		Env:       guard.FilterWorkerEnv(os.Environ(), nil),
		Timeout:   5 * time.Minute,
		WaitDelay: 500 * time.Millisecond,
	})
	res.Output = strings.TrimSpace(sres.Output)
	if err != nil || sres.ExitCode != 0 {
		res.Passed = false
		exitNote := ""
		if err != nil {
			exitNote = err.Error()
		} else if sres.TimedOut {
			exitNote = "timed out (exit 124)"
		} else {
			exitNote = fmt.Sprintf("exit status %d", sres.ExitCode)
		}
		if res.Output == "" {
			res.Output = exitNote
		} else {
			res.Output += "\n(exit: " + exitNote + ")"
		}
		if res.AutoDetected {
			res.Output = fmt.Sprintf("[auto-verify: %s]\n%s", verifyCmd, res.Output)
		}
	}
	return res
}

func isVerifyOptOut(cmd string) bool {
	switch strings.ToLower(strings.TrimSpace(cmd)) {
	case "none", "off", "skip":
		return true
	default:
		return false
	}
}

func hasVerifiableCodeChanges(changed []string) bool {
	for _, f := range changed {
		clean := strings.TrimSpace(f)
		if clean == "" {
			continue
		}
		base := strings.ToLower(filepath.Base(clean))
		if base == "license" || base == "notice" || strings.HasPrefix(base, "state.") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(base))
		switch ext {
		case ".md", ".mdx", ".txt", ".rst", ".adoc",
			".png", ".jpg", ".jpeg", ".gif", ".svg", ".webp", ".ico", ".pdf":
			continue
		default:
			return true
		}
	}
	return false
}

// DetectDefaultVerifyCmd inspects a workspace directory and returns its canonical deterministic
// test/gate command when no explicit VerifyCmd was configured.
func DetectDefaultVerifyCmd(workDir string) string {
	if strings.TrimSpace(workDir) == "" {
		return ""
	}
	if st, err := os.Stat(filepath.Join(workDir, "scripts", "gate.sh")); err == nil && !st.IsDir() {
		return "bash ./scripts/gate.sh"
	}
	if mkBytes, err := os.ReadFile(filepath.Join(workDir, "Makefile")); err == nil {
		mk := string(mkBytes)
		if hasMakefileTarget(mk, "gate") {
			return "make gate"
		}
		if hasMakefileTarget(mk, "test") {
			return "make test"
		}
	}
	if st, err := os.Stat(filepath.Join(workDir, "go.mod")); err == nil && !st.IsDir() {
		return "go test ./..."
	}
	if st, err := os.Stat(filepath.Join(workDir, "Cargo.toml")); err == nil && !st.IsDir() {
		return "cargo test"
	}
	if pkgBytes, err := os.ReadFile(filepath.Join(workDir, "package.json")); err == nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(pkgBytes, &pkg) == nil {
			testScript := strings.TrimSpace(pkg.Scripts["test"])
			if testScript != "" && !strings.Contains(strings.ToLower(testScript), "no test specified") {
				return "npm test"
			}
		}
	}
	if st, err := os.Stat(filepath.Join(workDir, "pyproject.toml")); err == nil && !st.IsDir() {
		return "pytest"
	}
	if st, err := os.Stat(filepath.Join(workDir, "pytest.ini")); err == nil && !st.IsDir() {
		return "pytest"
	}
	return ""
}

func hasMakefileTarget(content, target string) bool {
	prefix := target + ":"
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, prefix) {
			rest := strings.TrimPrefix(line, prefix)
			if rest == "" || rest[0] != '=' {
				return true
			}
		}
	}
	return false
}
