package guard

import (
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
