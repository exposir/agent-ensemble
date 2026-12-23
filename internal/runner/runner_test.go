package runner

import (
	"strings"
	"testing"

	"github.com/exposir/agent-ensemble/internal/store"
)

func TestParseDirectivesAndAssemblePrompt(t *testing.T) {
	raw := "Finished auditing handler.\n\n```ensemble-actions\n" +
		`{"summary":"Found race in cache","evidence_ref":"cache.go:42","posts":[{"kind":"handoff","mentions":["engineer"],"body":"Fix lock"}],"memories":[{"category":"pitfall","content":"Map read without RLock","source_ref":"cache.go:42"}]}` +
		"\n```\n"

	d := ParseDirectives(raw)
	if d.Summary != "Found race in cache" || d.EvidenceRef != "cache.go:42" {
		t.Fatalf("unexpected directives: %+v", d)
	}
	if len(d.Posts) != 1 || len(d.Memories) != 1 {
		t.Fatalf("expected 1 post and 1 memory, got %+v", d)
	}

	// Fallback when no action block emitted
	plain := ParseDirectives("Plain text answer without json block")
	if plain.Summary != "Plain text answer without json block" {
		t.Fatalf("unexpected fallback summary: %q", plain.Summary)
	}

	prompt := AssemblePrompt(Request{
		Project:   store.Project{Name: "demo", MaxDepth: 2},
		Task:      store.Task{ID: "task_1", Title: "Fix bug", Description: "Details", Attempts: 1, MaxAttempts: 3, VerifyCmd: "go test ./..."},
		Ensemble:  store.Ensemble{ID: "ens_1", Role: store.RoleEngineer},
		WorkDir:   "/tmp/demo",
		HotMemory: "# demo\n- Fact A",
	})
	for _, needle := range []string{"Fix bug", "go test ./...", "Hot Memory", "ensemble-actions"} {
		if !strings.Contains(prompt, needle) {
			t.Fatalf("prompt missing %q", needle)
		}
	}
}
