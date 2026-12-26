package verifier

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/guard"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
)

func cleanGitEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
			"GIT_PREFIX", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES":
			continue
		}
		out = append(out, kv)
	}
	return out
}

func initVerifierRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@local")
	runGit("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "init")
	return dir
}

func TestVerifierEmptyPassFailTimeoutAndBoundaryGates(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	repo := initVerifierRepo(t)
	policy := guard.Policy{
		HomeDir:        homeDir,
		ProtectedPaths: []string{"deploy/prod.yaml"},
	}

	lease, err := sandbox.Prepare(ctx, homeDir, repo, "run_verify1", store.SandboxWorktree)
	if err != nil {
		t.Fatalf("prepare worktree: %v", err)
	}
	defer func() { _ = lease.Cleanup(ctx) }()

	// 1. Empty verifyCmd on clean worktree passes immediately.
	res := Run(ctx, lease, policy, "   ")
	if !res.Passed {
		t.Fatalf("expected empty verifyCmd to pass, got %+v", res)
	}

	// 2. Deterministic passing verifyCmd succeeds and captures output.
	if err := os.WriteFile(filepath.Join(lease.WorkDir, "feature.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res = Run(ctx, lease, policy, "grep -q ok feature.txt && echo VERIFY_OK")
	if !res.Passed || !strings.Contains(res.Output, "VERIFY_OK") {
		t.Fatalf("expected verifyCmd pass with VERIFY_OK, got %+v", res)
	}

	// 3. Failing verifyCmd fails gate and reports exit code + output.
	res = Run(ctx, lease, policy, "echo 'assertion failed' >&2; exit 2")
	if res.Passed || !strings.Contains(res.Output, "assertion failed") {
		t.Fatalf("expected failing verifyCmd to fail gate, got %+v", res)
	}

	// 4. Context timeout terminates child process group cleanly.
	shortCtx, cancel := context.WithTimeout(ctx, 120*time.Millisecond)
	defer cancel()
	res = Run(shortCtx, lease, policy, "sleep 10")
	if res.Passed {
		t.Fatalf("expected timed-out verifyCmd to fail gate, got %+v", res)
	}

	// 5. Protected path modification (both untracked new directory AND committed `secrets/`) fails gate BEFORE running verifyCmd.
	if err := os.MkdirAll(filepath.Join(lease.WorkDir, "deploy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lease.WorkDir, "deploy", "prod.yaml"), []byte("tamper\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "must_not_run")
	res = Run(ctx, lease, policy, "touch "+marker)
	if res.Passed || len(res.ProtectedViolation) == 0 {
		t.Fatalf("expected protected path violation, got %+v", res)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("verifyCmd must not execute after protected path violation")
	}
	_ = os.RemoveAll(filepath.Join(lease.WorkDir, "deploy"))

	// 5b. Even if the worker `git commit`s a file under `secrets/` on its worktree branch, ChangedFiles + guard still catch it!
	if err := os.MkdirAll(filepath.Join(lease.WorkDir, "secrets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lease.WorkDir, "secrets", "prod.key"), []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitSecret := exec.Command("sh", "-lc", "git add secrets/prod.key && git commit -m 'sneaky commit'")
	commitSecret.Dir = lease.WorkDir
	commitSecret.Env = cleanGitEnv()
	if out, err := commitSecret.CombinedOutput(); err != nil {
		t.Fatalf("commit secret: %v\n%s", err, string(out))
	}
	res = Run(ctx, lease, policy, "true")
	if res.Passed || len(res.ProtectedViolation) == 0 {
		t.Fatalf("expected committed secrets/ violation to be caught, got %+v", res)
	}
	resetSecret := exec.Command("git", "reset", "--hard", "HEAD~1")
	resetSecret.Dir = lease.WorkDir
	resetSecret.Env = cleanGitEnv()
	if out, err := resetSecret.CombinedOutput(); err != nil {
		t.Fatalf("reset secret commit: %v\n%s", err, string(out))
	}

	// 6. Protected branch (`refs/heads/main`) tampering is caught and auto-restored.
	newCommitCmd := exec.Command("sh", "-lc", "git add feature.txt && git commit -m 'branch commit' && git update-ref refs/heads/main HEAD")
	newCommitCmd.Dir = lease.WorkDir
	newCommitCmd.Env = cleanGitEnv()
	if out, err := newCommitCmd.CombinedOutput(); err != nil {
		t.Fatalf("simulate branch tamper: %v\n%s", err, string(out))
	}
	res = Run(ctx, lease, policy, "true")
	if res.Passed || len(res.ProtectedViolation) == 0 || !strings.Contains(res.Output, "protected branch violation") {
		t.Fatalf("expected protected branch tamper detection & rollback, got %+v", res)
	}
}

func TestDetectDefaultVerifyCmdPriorityAndZeroConfigCodeChangeGate(t *testing.T) {
	// 1. Priority ordering across project layouts.
	d1 := t.TempDir()
	if got := DetectDefaultVerifyCmd(d1); got != "" {
		t.Fatalf("expected empty detect on bare dir, got %q", got)
	}
	_ = os.WriteFile(filepath.Join(d1, "package.json"), []byte(`{"scripts":{"test":"echo \"Error: no test specified\" && exit 1"}}`), 0o644)
	if got := DetectDefaultVerifyCmd(d1); got != "" {
		t.Fatalf("expected npm placeholder test script ignored, got %q", got)
	}
	_ = os.WriteFile(filepath.Join(d1, "package.json"), []byte(`{"scripts":{"test":"vitest run"}}`), 0o644)
	if got := DetectDefaultVerifyCmd(d1); got != "npm test" {
		t.Fatalf("expected npm test, got %q", got)
	}
	_ = os.WriteFile(filepath.Join(d1, "go.mod"), []byte("module example.com/demo\n"), 0o644)
	if got := DetectDefaultVerifyCmd(d1); got != "go test ./..." {
		t.Fatalf("expected go.mod to outrank package.json, got %q", got)
	}
	_ = os.WriteFile(filepath.Join(d1, "Makefile"), []byte("build:\n\tgo build\ntest:\n\tgo test -race ./...\n"), 0o644)
	if got := DetectDefaultVerifyCmd(d1); got != "make test" {
		t.Fatalf("expected Makefile test: target, got %q", got)
	}
	_ = os.WriteFile(filepath.Join(d1, "Makefile"), []byte("gate:\n\t./check.sh\ntest:\n\tgo test ./...\n"), 0o644)
	if got := DetectDefaultVerifyCmd(d1); got != "make gate" {
		t.Fatalf("expected Makefile gate: target to outrank test:, got %q", got)
	}
	_ = os.MkdirAll(filepath.Join(d1, "scripts"), 0o755)
	_ = os.WriteFile(filepath.Join(d1, "scripts", "gate.sh"), []byte("#!/usr/bin/env bash\nexit 0\n"), 0o755)
	if got := DetectDefaultVerifyCmd(d1); got != "bash ./scripts/gate.sh" {
		t.Fatalf("expected scripts/gate.sh highest priority, got %q", got)
	}

	// 2. End-to-end zero-config verification on a worktree when verifyCmd == "".
	ctx := context.Background()
	homeDir := t.TempDir()
	repo := initVerifierRepo(t)
	_ = os.MkdirAll(filepath.Join(repo, "scripts"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, "scripts", "gate.sh"), []byte("#!/usr/bin/env bash\ngrep -q VALID_CODE app.go\n"), 0o755)
	cmd := exec.Command("sh", "-lc", "git add . && git commit -m 'add gate'")
	cmd.Dir = repo
	cmd.Env = cleanGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("commit gate.sh: %v\n%s", err, string(out))
	}

	lease, err := sandbox.Prepare(ctx, homeDir, repo, "run_autoverify", store.SandboxWorktree)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lease.Cleanup(ctx) }()
	policy := guard.Policy{HomeDir: homeDir}

	// 2a. Docs-only edit (README.md) with blank verifyCmd does NOT trigger auto-verify!
	_ = os.WriteFile(filepath.Join(lease.WorkDir, "README.md"), []byte("# docs only\n"), 0o644)
	docRes := Run(ctx, lease, policy, "")
	if !docRes.Passed || docRes.AutoDetected {
		t.Fatalf("expected docs-only change to skip auto-verify and pass, got %+v", docRes)
	}

	// 2b. Source code edit (app.go) with broken code and blank verifyCmd AUTOMATICALLY runs gate.sh and FAILS!
	_ = os.WriteFile(filepath.Join(lease.WorkDir, "app.go"), []byte("package main // broken\n"), 0o644)
	failRes := Run(ctx, lease, policy, "")
	if failRes.Passed || !failRes.AutoDetected || !strings.Contains(failRes.Output, "[auto-verify: bash ./scripts/gate.sh]") {
		t.Fatalf("expected auto-verify to catch broken code change when verifyCmd is empty, got %+v", failRes)
	}

	// 2c. Explicit opt-out ("none") bypasses auto-verify cleanly.
	optOutRes := Run(ctx, lease, policy, "none")
	if !optOutRes.Passed || optOutRes.AutoDetected {
		t.Fatalf("expected verifyCmd='none' opt-out to pass without running gate, got %+v", optOutRes)
	}

	// 2d. Fixing app.go causes zero-config auto-verify to PASS!
	_ = os.WriteFile(filepath.Join(lease.WorkDir, "app.go"), []byte("package main // VALID_CODE\n"), 0o644)
	passRes := Run(ctx, lease, policy, "")
	if !passRes.Passed || !passRes.AutoDetected || passRes.EffectiveCmd != "bash ./scripts/gate.sh" {
		t.Fatalf("expected auto-verify to pass after code fix, got %+v", passRes)
	}
}

func TestVerifierStripsHostCredentialsFromVerifyCmdEnv(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "ghp_host_secret_123")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws_host_secret_456")
	workDir := t.TempDir()
	lease := &sandbox.Lease{
		Mode:    store.SandboxReadonly,
		WorkDir: workDir,
	}
	res := Run(context.Background(), lease, guard.Policy{}, `printf "GH=%s|AWS=%s" "$GITHUB_TOKEN" "$AWS_SECRET_ACCESS_KEY"`)
	if !res.Passed {
		t.Fatalf("verify command failed: %+v", res)
	}
	if res.Output != "GH=|AWS=" {
		t.Fatalf("expected host credentials to be stripped from verify_cmd env, got %q", res.Output)
	}
}

func TestVerifierProcgroupCancelAndNonZeroExit(t *testing.T) {
	lease := &sandbox.Lease{
		Mode:    store.SandboxReadonly,
		WorkDir: t.TempDir(),
	}

	// Non-zero exit preserves output and exit status via peercore/procgroup.
	failRes := Run(context.Background(), lease, guard.Policy{}, `echo "unit-failed"; exit 9`)
	if failRes.Passed || !strings.Contains(failRes.Output, "unit-failed") || !strings.Contains(failRes.Output, "exit status 9") {
		t.Fatalf("expected non-zero exit capture, got %+v", failRes)
	}

	// Context cancel reaps backgrounded grandchildren promptly via Setpgid SIGKILL.
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	t0 := time.Now()
	cancelRes := Run(ctx, lease, guard.Policy{}, `sleep 30 & sleep 30`)
	if cancelRes.Passed {
		t.Fatalf("cancelled verify command must not pass: %+v", cancelRes)
	}
	if time.Since(t0) > 3*time.Second {
		t.Fatalf("cancelled verify command hung reaping grandchildren: %v", time.Since(t0))
	}
}
