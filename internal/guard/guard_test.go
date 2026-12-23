package guard

import "testing"

func TestPolicyGuards(t *testing.T) {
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
}

func TestDetectHighRisk(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"run go test ./... and refactor handler", false},
		{"git push origin main --force", true},
		{"rm -rf /var/data/cache", true},
		{"git reset --hard HEAD~3", true},
		{"DROP TABLE users;", true},
		{"kubectl apply -f prod.yaml", true},
	}
	for _, tc := range cases {
		_, _, hit := DetectHighRisk(tc.text)
		if hit != tc.want {
			t.Errorf("DetectHighRisk(%q) = %v, want %v", tc.text, hit, tc.want)
		}
	}
}
