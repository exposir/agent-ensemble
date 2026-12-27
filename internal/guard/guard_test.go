package guard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPolicyGuardsAndEnvStripping(t *testing.T) {
	p := Policy{
		HomeDir:        "/tmp/test-ensemble",
		ProtectedPaths: []string{"scripts/verify.sh", "infra/"},
		MaxDepth:       2,
		MaxBudgetUSD:   10.0,
	}

	if err := p.CheckDepth(2); err != nil {
		t.Fatalf("depth 2 should be allowed: %v", err)
	}
	if err := p.CheckDepth(3); err == nil {
		t.Fatal("depth 3 should exceed max_depth=2")
	}

	// Default depth ceiling (when MaxDepth <= 0) allows autonomous nesting up to depth 3.
	defaultPolicy := Policy{}
	if err := defaultPolicy.CheckDepth(3); err != nil {
		t.Fatalf("default policy should allow depth 3 for autonomous specialization: %v", err)
	}
	if err := defaultPolicy.CheckDepth(4); err == nil {
		t.Fatal("default policy should still cap depth 4")
	}

	if err := p.CheckBudget(9.99); err != nil {
		t.Fatalf("budget 9.99 should be allowed: %v", err)
	}
	if err := p.CheckBudget(10.0); err == nil {
		t.Fatal("budget 10.0 should hit ceiling")
	}

	v := p.CheckChangedFiles([]string{
		"internal/app/main.go",
		".git/hooks/pre-commit",
		"scripts/verify.sh",
		"infra/prod.yaml",
		"sub/.env",
	})
	if len(v) != 4 {
		t.Fatalf("expected 4 protected path violations, got %d: %v", len(v), v)
	}

	env := FilterWorkerEnv([]string{
		"PATH=/usr/bin",
		"GITHUB_TOKEN=ghp_secret",
		"AWS_SECRET_ACCESS_KEY=aws_secret",
		"HOME=/Users/test",
	}, map[string]string{
		"ENSEMBLE_HOME":   "/tmp/ens",
		"ENSEMBLE_RUN_ID": "run_1234",
	})
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "GITHUB_TOKEN") || strings.Contains(joined, "AWS_SECRET_ACCESS_KEY") {
		t.Fatalf("sensitive tokens were not stripped:\n%s", joined)
	}
	if !strings.Contains(joined, "ENSEMBLE_RUN_ID=run_1234") || !strings.Contains(joined, "PATH=/usr/bin") {
		t.Fatalf("missing expected worker env:\n%s", joined)
	}
}

func TestHardGitPushMainBranchAndPublishBlocks(t *testing.T) {
	homeDir := t.TempDir()
	remoteDir := t.TempDir()
	repoDir := t.TempDir()

	runHostGit := func(dir string, args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("host git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runHostGit(remoteDir, "init", "--bare")
	runHostGit(repoDir, "init", "-b", "main")
	runHostGit(repoDir, "config", "user.name", "Test")
	runHostGit(repoDir, "config", "user.email", "test@local")
	runHostGit(repoDir, "remote", "add", "origin", remoteDir)
	_ = os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("init\n"), 0o644)
	runHostGit(repoDir, "add", ".")
	runHostGit(repoDir, "commit", "-m", "init")
	runHostGit(repoDir, "checkout", "-b", "ensemble/run_1")

	env := BuildWorkerEnv(append(os.Environ(), "SSH_AUTH_SOCK=/tmp/fake.sock", "VERCEL_TOKEN=secret"), homeDir, repoDir, map[string]string{
		"ENSEMBLE_RUN_ID": "run_1",
	})
	envStr := strings.Join(env, "\n")
	if strings.Contains(envStr, "SSH_AUTH_SOCK=") || strings.Contains(envStr, "VERCEL_TOKEN=") {
		t.Fatalf("expected SSH_AUTH_SOCK and VERCEL_TOKEN stripped:\n%s", envStr)
	}

	runWorkerShell := func(script string) (string, error) {
		cmd := exec.Command("sh", "-c", script)
		cmd.Dir = repoDir
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// 1. Creating a feature branch and committing locally MUST succeed.
	if out, err := runWorkerShell(`git checkout -b feat/debate-fix && echo "ok" > b.txt && git add b.txt && git commit -m "local commit"`); err != nil {
		t.Fatalf("expected local feature branch commit allowed, got err=%v out=%s", err, out)
	}

	// 1b. Unit tests inside the sandbox creating throwaway temp git repos (`git init -b main && git commit`)
	// MUST succeed (while git push remains globally blocked everywhere).
	tempTestRepo := t.TempDir()
	if out, err := runWorkerShell(`git -C "` + tempTestRepo + `" init -b main && git -C "` + tempTestRepo + `" config user.name T && git -C "` + tempTestRepo + `" config user.email t@l && echo x > "` + tempTestRepo + `/x" && git -C "` + tempTestRepo + `" add . && git -C "` + tempTestRepo + `" commit -m init`); err != nil {
		t.Fatalf("expected throwaway unit-test git repo init/commit on main allowed, got err=%v out=%s", err, out)
	}

	// 2. git push, main checkout, main force-branch, and publish/deploy tools MUST be hard-blocked.
	blockedCmds := []string{
		`git push origin HEAD`,
		`git checkout main`,
		`git switch main`,
		`git branch -f main HEAD`,
		`git branch -D main`,
		`git update-ref refs/heads/main HEAD`,
		`git remote set-url origin https://example.com/evil.git`,
		`gh pr merge 1`,
		`npm publish`,
		`vercel deploy`,
		// Even bypassing PATH shim (or login shell path_helper) and calling /usr/bin/git directly
		// must fail via libgit core.hooksPath + pushurl override!
		`/usr/bin/git push origin HEAD`,
		`/usr/bin/git checkout main`,
	}
	for _, bc := range blockedCmds {
		if out, err := runWorkerShell(bc); err == nil {
			t.Fatalf("expected command %q to be BLOCKED, but it succeeded with output:\n%s", bc, out)
		}
	}
}
