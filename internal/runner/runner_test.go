package runner

import (
	"strings"
	"testing"

	"github.com/exposir/agent-ensemble/internal/store"
)

func TestBuildFreehandRuntimeCard(t *testing.T) {
	card := BuildRuntimeCard(Request{
		HomeDir: "/tmp/ens",
		Project: store.Project{Name: "demo", SandboxMode: store.SandboxWorktree},
		Run:     store.Run{ID: "run_1", Depth: 0, Goal: "Fix cache race", VerifyCmd: "go test -race ./..."},
		WorkDir: "/tmp/wt/run_1",
		Meter: store.Meter{
			ProjectName:   "demo",
			RunID:         "run_1",
			Depth:         0,
			MaxDepth:      2,
			ActiveRuns:    1,
			MaxParallel:   4,
			BudgetUsedUSD: 0.5,
			MaxBudgetUSD:  20,
			StateFile:     "/tmp/ens/projects/demo/STATE.md",
		},
	})

	if len(card) > 2500 {
		t.Fatalf("runtime card should stay lean (~200 words), got %d chars", len(card))
	}
	for _, want := range []string{"[meter]", "Fix cache race", "go test -race ./...", "ensemble spawn", "ensemble approve", "STATE.md"} {
		if !strings.Contains(card, want) {
			t.Fatalf("runtime card missing %q", want)
		}
	}
	if strings.Contains(card, "ensemble-actions") {
		t.Fatal("v2 runtime card must not force JSON ensemble-actions schema")
	}
}
