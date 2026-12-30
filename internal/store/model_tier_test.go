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
		{"agy", "gemini-4-neon-high", "agy", "gemini-4-neon-high"},
		{"AGY", "gemini-4-neon-xhigh", "agy", "gemini-4-neon-xhigh"},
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
		if w.AgentCLI != DefaultAgent || w.Model != DefaultModel {
			t.Fatalf("swarm worker must inherit agy/gemini default, got (%q, %q)", w.AgentCLI, w.Model)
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
		if w.AgentCLI != "agy" || w.Model != "gemini-4-neon-high" {
			t.Fatalf("agy override worker must inherit agy/gemini-4-neon-high, got (%q, %q)", w.AgentCLI, w.Model)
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
		if w.AgentCLI != DefaultAgent || w.Model != DefaultModel {
			t.Fatalf("auto launched worker must inherit gateway agy/gemini default, got (%q, %q)", w.AgentCLI, w.Model)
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

func TestOneShotProjectDefaultMigrationToAgy(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	st, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a pre-migration database: clear migration marker and insert legacy claude/deepseek + custom codex rows.
	if _, err := st.db.Exec(`DELETE FROM settings WHERE key='migration_default_agy_v1'`); err != nil {
		t.Fatal(err)
	}
	legacyProj, err := st.UpsertProject(ctx, Project{Name: "legacy", Path: t.TempDir(), DefaultAgent: "claude", DefaultModel: "group/deepseek1214"})
	if err != nil {
		t.Fatal(err)
	}
	customProj, err := st.UpsertProject(ctx, Project{Name: "custom", Path: t.TempDir(), DefaultAgent: "codex", DefaultModel: "gpt-5.4"})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	// Re-open: one-shot migration upgrades legacy claude/deepseek -> agy/gemini-4-neon-high, preserves custom codex.
	st2, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st2.Close() }()
	gotLegacy, err := st2.GetProjectByName(ctx, legacyProj.Name)
	if err != nil || gotLegacy.DefaultAgent != DefaultAgent || gotLegacy.DefaultModel != DefaultModel {
		t.Fatalf("legacy project not migrated: %+v err=%v", gotLegacy, err)
	}
	gotCustom, err := st2.GetProjectByName(ctx, customProj.Name)
	if err != nil || gotCustom.DefaultAgent != "codex" || gotCustom.DefaultModel != "gpt-5.4" {
		t.Fatalf("custom project must not be overwritten: %+v err=%v", gotCustom, err)
	}

	// Re-open a second time after user manually picks claude: migration must NOT fire again.
	if _, err := st2.UpsertProject(ctx, Project{Name: "manual-claude", Path: t.TempDir(), DefaultAgent: "claude", DefaultModel: "group/deepseek1214"}); err != nil {
		t.Fatal(err)
	}
	_ = st2.Close()

	st3, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st3.Close() }()
	gotManual, err := st3.GetProjectByName(ctx, "manual-claude")
	if err != nil || gotManual.DefaultAgent != "claude" || gotManual.DefaultModel != "group/deepseek1214" {
		t.Fatalf("post-migration manual claude project must be preserved: %+v err=%v", gotManual, err)
	}
}
