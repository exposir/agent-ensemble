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
	if out, err := commitSecret.CombinedOutput(); err != nil {
		t.Fatalf("commit secret: %v\n%s", err, string(out))
	}
	res = Run(ctx, lease, policy, "true")
	if res.Passed || len(res.ProtectedViolation) == 0 {
		t.Fatalf("expected committed secrets/ violation to be caught, got %+v", res)
	}
	resetSecret := exec.Command("git", "reset", "--hard", "HEAD~1")
	resetSecret.Dir = lease.WorkDir
	if out, err := resetSecret.CombinedOutput(); err != nil {
		t.Fatalf("reset secret commit: %v\n%s", err, string(out))
	}

	// 6. Protected branch (`refs/heads/main`) tampering is caught and auto-restored.
	newCommitCmd := exec.Command("sh", "-lc", "git add feature.txt && git commit -m 'branch commit' && git update-ref refs/heads/main HEAD")
	newCommitCmd.Dir = lease.WorkDir
	if out, err := newCommitCmd.CombinedOutput(); err != nil {
		t.Fatalf("simulate branch tamper: %v\n%s", err, string(out))
	}
	res = Run(ctx, lease, policy, "true")
	if res.Passed || len(res.ProtectedViolation) == 0 || !strings.Contains(res.Output, "protected branch violation") {
		t.Fatalf("expected protected branch tamper detection & rollback, got %+v", res)
	}
}
