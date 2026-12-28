package store

import (
	"context"
	"testing"
)

func TestWorkerInheritedAgentModel(t *testing.T) {
	cases := []struct {
		rootAgent, rootModel string
		wantAgent, wantModel string
	}{
		{"", "", "", ""},
		{"agy", "gemini-4-neon-high", "", ""},
		{"AGY", "anything", "", ""},
		{"codex", "gemini-4-neon-high", "codex", ""},
		{"codex", "gemini-4-neon-high#high", "codex", ""},
		{"claude", "group/deepseek1214", "claude", "group/deepseek1214"},
		{"claude", "", "claude", ""},
		{" codex ", " custom#high ", "codex", "custom#high"},
	}
	for _, tc := range cases {
		agent, model := workerInheritedAgentModel(tc.rootAgent, tc.rootModel)
		if agent != tc.wantAgent || model != tc.wantModel {
			t.Fatalf("workerInheritedAgentModel(%q, %q) = (%q, %q), want (%q, %q)",
				tc.rootAgent, tc.rootModel, agent, model, tc.wantAgent, tc.wantModel)
		}
	}
}

func TestRootAndWorkerHeterogeneousAgentModelDefaults(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "tier-defaults", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if proj.DefaultAgent != DefaultAgent || proj.DefaultModel != DefaultModel {
		t.Fatalf("project defaults = (%q, %q), want (%q, %q)", proj.DefaultAgent, proj.DefaultModel, DefaultAgent, DefaultModel)
	}

	root, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeTeam, Goal: "root default"})
	if err != nil {
		t.Fatal(err)
	}
	if root.AgentCLI != DefaultRootAgent || root.Model != DefaultRootModel {
		t.Fatalf("root default = (%q, %q), want (%q, %q)", root.AgentCLI, root.Model, DefaultRootAgent, DefaultRootModel)
	}

	rootAgy, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeSolo, Goal: "root agy explicit", AgentCLI: "agy"})
	if err != nil {
		t.Fatal(err)
	}
	if rootAgy.AgentCLI != "agy" || rootAgy.Model != DefaultRootModel {
		t.Fatalf("explicit agy root = (%q, %q), want (agy, %q)", rootAgy.AgentCLI, rootAgy.Model, DefaultRootModel)
	}

	rootClaude, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeSolo, Goal: "root claude explicit", AgentCLI: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if rootClaude.AgentCLI != "claude" || rootClaude.Model != "" {
		t.Fatalf("explicit claude root = (%q, %q), want (claude, empty)", rootClaude.AgentCLI, rootClaude.Model)
	}

	worker, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: RunModeSolo, Goal: "worker default"})
	if err != nil {
		t.Fatal(err)
	}
	if worker.AgentCLI != "" || worker.Model != "" {
		t.Fatalf("worker default = (%q, %q), want empty to resolve claude/deepseek at run time", worker.AgentCLI, worker.Model)
	}

	explicitRoot, explicitWorkers, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID,
		Workers:   2,
		Goal:      "default swarm",
	})
	if err != nil {
		t.Fatal(err)
	}
	if explicitRoot.AgentCLI != DefaultRootAgent || explicitRoot.Model != DefaultRootModel {
		t.Fatalf("explicit swarm root = (%q, %q)", explicitRoot.AgentCLI, explicitRoot.Model)
	}
	for _, w := range explicitWorkers {
		if w.AgentCLI != "" || w.Model != "" {
			t.Fatalf("swarm worker must not inherit agy/gemini, got (%q, %q)", w.AgentCLI, w.Model)
		}
	}

	agyRoot, agyWorkers, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID,
		Workers:   2,
		Goal:      "agy override swarm",
		AgentCLI:  "agy",
		Model:     "gemini-4-neon-high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if agyRoot.AgentCLI != "agy" || agyRoot.Model != "gemini-4-neon-high" {
		t.Fatalf("agy override root = (%q, %q)", agyRoot.AgentCLI, agyRoot.Model)
	}
	for _, w := range agyWorkers {
		if w.AgentCLI != "" || w.Model != "" {
			t.Fatalf("agy override worker must fall back to claude/deepseek, got (%q, %q)", w.AgentCLI, w.Model)
		}
	}

	codexRoot, codexWorkers, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID,
		Workers:   2,
		Goal:      "codex override swarm",
		AgentCLI:  "codex",
		Model:     "gemini-4-neon-high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if codexRoot.AgentCLI != "codex" || codexRoot.Model != "gemini-4-neon-high" {
		t.Fatalf("codex override root = (%q, %q)", codexRoot.AgentCLI, codexRoot.Model)
	}
	for _, w := range codexWorkers {
		if w.AgentCLI != "codex" || w.Model != "" {
			t.Fatalf("codex worker must inherit codex but clear gemini model, got (%q, %q)", w.AgentCLI, w.Model)
		}
	}

	claudeRoot, claudeWorkers, _, err := st.CreateSwarm(ctx, SwarmRequest{
		ProjectID: proj.ID,
		Workers:   2,
		Goal:      "claude override swarm",
		AgentCLI:  "claude",
		Model:     "group/deepseek1214",
	})
	if err != nil {
		t.Fatal(err)
	}
	if claudeRoot.AgentCLI != "claude" || claudeRoot.Model != "group/deepseek1214" {
		t.Fatalf("claude override root = (%q, %q)", claudeRoot.AgentCLI, claudeRoot.Model)
	}
	for _, w := range claudeWorkers {
		if w.AgentCLI != "claude" || w.Model != "group/deepseek1214" {
			t.Fatalf("claude worker must inherit claude/deepseek, got (%q, %q)", w.AgentCLI, w.Model)
		}
	}

	autoRoot, _, _, err := st.CreateSwarm(ctx, SwarmRequest{ProjectID: proj.ID, Workers: 0, Goal: "auto swarm"})
	if err != nil {
		t.Fatal(err)
	}
	if autoRoot.AgentCLI != DefaultRootAgent || autoRoot.Model != DefaultRootModel {
		t.Fatalf("auto swarm root = (%q, %q)", autoRoot.AgentCLI, autoRoot.Model)
	}
	launched, _, err := st.LaunchSwarmWorkers(ctx, autoRoot.ID, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range launched {
		if w.AgentCLI != "" || w.Model != "" {
			t.Fatalf("auto launched worker must not inherit gateway agy/gemini, got (%q, %q)", w.AgentCLI, w.Model)
		}
	}

	chief, created, _, err := st.DispatchToProjectChief(ctx, proj.ID, "chief mission", "", "", SandboxNone, "")
	if err != nil || !created {
		t.Fatalf("chief create = created:%v err:%v", created, err)
	}
	if chief.AgentCLI != DefaultRootAgent || chief.Model != DefaultRootModel {
		t.Fatalf("chief default = (%q, %q)", chief.AgentCLI, chief.Model)
	}

	proj2, err := st.UpsertProject(ctx, Project{Name: "tier-explicit-chief", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	chief2, created2, _, err := st.DispatchToProjectChief(ctx, proj2.ID, "explicit chief", "claude", "group/deepseek1214", SandboxNone, "")
	if err != nil || !created2 {
		t.Fatalf("explicit chief create = created:%v err:%v", created2, err)
	}
	if chief2.AgentCLI != "claude" || chief2.Model != "group/deepseek1214" {
		t.Fatalf("explicit chief = (%q, %q)", chief2.AgentCLI, chief2.Model)
	}
}
