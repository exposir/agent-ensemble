package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/exposir/agent-ensemble/internal/store"
)

func TestEffectiveAgentForRequest(t *testing.T) {
	cases := []struct {
		name string
		req  Request
		want string
	}{
		{
			name: "depth 0 defaults to agy",
			req:  Request{Project: store.Project{DefaultAgent: "claude"}, Run: store.Run{Depth: 0}},
			want: "agy",
		},
		{
			name: "depth 0 solo also defaults to agy",
			req:  Request{Project: store.Project{DefaultAgent: "codex"}, Run: store.Run{Depth: 0, Mode: store.RunModeSolo}},
			want: "agy",
		},
		{
			name: "depth 0 explicit agent wins",
			req:  Request{Project: store.Project{DefaultAgent: "claude"}, Run: store.Run{Depth: 0, AgentCLI: "claude"}},
			want: "claude",
		},
		{
			name: "legacy depth 0 with deepseek model and empty agent infers claude",
			req:  Request{Project: store.Project{DefaultAgent: "claude"}, Run: store.Run{Depth: 0, Model: "group/deepseek1214"}},
			want: "claude",
		},
		{
			name: "depth 0 with gpt model and empty agent infers codex",
			req:  Request{Project: store.Project{}, Run: store.Run{Depth: 0, Model: "gpt-5.4"}},
			want: "codex",
		},
		{
			name: "worker uses project default agent",
			req:  Request{Project: store.Project{DefaultAgent: "codex"}, Run: store.Run{Depth: 1}},
			want: "codex",
		},
		{
			name: "worker falls back to global agy",
			req:  Request{Project: store.Project{}, Run: store.Run{Depth: 2}},
			want: "agy",
		},
		{
			name: "worker explicit agent wins",
			req:  Request{Project: store.Project{DefaultAgent: "claude"}, Run: store.Run{Depth: 1, AgentCLI: "pi"}},
			want: "pi",
		},
	}
	for _, tc := range cases {
		if got := EffectiveAgentForRequest(tc.req); got != tc.want {
			t.Fatalf("%s: EffectiveAgentForRequest = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestAdaptModelForRequestHeterogeneousTiers(t *testing.T) {
	cases := []struct {
		name  string
		agent string
		req   Request
		want  string
	}{
		{
			name:  "agy root ignores project deepseek default",
			agent: "agy",
			req:   Request{Project: store.Project{DefaultModel: "group/deepseek1214"}, Run: store.Run{Depth: 0}},
			want:  "gemini-4-neon-high",
		},
		{
			name:  "agy root with empty project model",
			agent: "agy",
			req:   Request{Run: store.Run{Depth: 0}},
			want:  "gemini-4-neon-high",
		},
		{
			name:  "agy model passes through without synthetic effort",
			agent: "agy",
			req:   Request{Run: store.Run{Depth: 0, Model: "gemini-4-neon-high"}},
			want:  "gemini-4-neon-high",
		},
		{
			name:  "agy explicit effort is preserved",
			agent: "agy",
			req:   Request{Run: store.Run{Depth: 0, Model: "gemini-4-neon-high#high"}},
			want:  "gemini-4-neon-high#high",
		},
		{
			name:  "agy explicit deepseek alias falls back to agy root model",
			agent: "agy",
			req:   Request{Run: store.Run{Depth: 0, Model: "group/deepseek1214"}},
			want:  store.DefaultRootModel,
		},
		{
			name:  "agy worker defaults to gemini-4-neon-high",
			agent: "agy",
			req:   Request{Project: store.Project{DefaultModel: "gemini-4-neon-high"}, Run: store.Run{Depth: 1, Label: "collector"}},
			want:  "gemini-4-neon-high",
		},
		{
			name:  "resumed legacy claude worker ignores migrated gemini project default",
			agent: "claude",
			req:   Request{Project: store.Project{DefaultModel: "gemini-4-neon-high"}, Run: store.Run{Depth: 1, Label: "collector"}},
			want:  "group/deepseek1214[1m]#medium",
		},
		{
			name:  "worker defaults to deepseek medium when explicitly on claude",
			agent: "claude",
			req:   Request{Project: store.Project{DefaultModel: "group/deepseek1214"}, Run: store.Run{Depth: 1, Label: "collector"}},
			want:  "group/deepseek1214[1m]#medium",
		},
		{
			name:  "root claude override keeps high effort",
			agent: "claude",
			req:   Request{Run: store.Run{Depth: 0, Label: "lead"}},
			want:  "group/deepseek1214[1m]#high",
		},
		{
			name:  "explicit effort is honored verbatim",
			agent: "claude",
			req:   Request{Run: store.Run{Depth: 1, Model: "group/deepseek1214#max"}},
			want:  "group/deepseek1214[1m]#max",
		},
		{
			name:  "project custom model keeps role effort",
			agent: "claude",
			req:   Request{Project: store.Project{DefaultModel: "custom/model"}, Run: store.Run{Depth: 1}},
			want:  "custom/model#medium",
		},
	}
	for _, tc := range cases {
		if got := AdaptModelForRequest(tc.agent, tc.req); got != tc.want {
			t.Fatalf("%s: AdaptModelForRequest(%q) = %q, want %q", tc.name, tc.agent, got, tc.want)
		}
	}
	if got := AdaptModelForAgent("agy", "gemini-4-neon-high#low"); got != "gemini-4-neon-high#low" {
		t.Fatalf("AdaptModelForAgent agy passthrough = %q", got)
	}
	if got := AdaptModelForRequest("agy", Request{
		Run: store.Run{Depth: 0, AgentCLI: "agy", Model: "group/deepseek1214"},
	}); got != store.DefaultRootModel {
		t.Fatalf("AdaptModelForRequest agy must guard against DeepSeek alias, got %q want %q", got, store.DefaultRootModel)
	}
}

func TestExtractPeerLiveTailAgyStreamJSON(t *testing.T) {
	peerHome := t.TempDir()
	rawDir := filepath.Join(peerHome, "topics", "ens-run_agy", "raw")
	if err := os.MkdirAll(rawDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stream := strings.Join([]string{
		`{"event":"init","conversation_id":"c1","init":{"model":"gemini-4-neon-high"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"c1","step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"Checking "}}`,
		`{"event":"step_update","step_update":{"conversation_id":"c1","step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"lock contention..."}}`,
		`{"event":"step_update","step_update":{"conversation_id":"c1","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"git status --short"}}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"c1","step_index":3,"state":"ACTIVE","step_type":"tool","tool_name":"view_file","tool_info":{"name":"view_file","parameters":{"Path":"/tmp/app.go"}}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"c1","step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"git status --short"},"output":"ok"}}}`,
		`{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","response":"done"}}`,
	}, "\n")
	logPath := filepath.Join(rawDir, "001-agy.log")
	if err := os.WriteFile(logPath, []byte(stream), 0o644); err != nil {
		t.Fatal(err)
	}

	got := ExtractPeerLiveTail(peerHome, "ens-run_agy", 4000)
	if !strings.Contains(got, "Checking lock contention...") {
		t.Fatalf("missing agy text delta in live tail: %q", got)
	}
	if !strings.Contains(got, "[tool: run_command — git status --short]") {
		t.Fatalf("missing agy run_command tool line: %q", got)
	}
	if !strings.Contains(got, "[tool: view_file — /tmp/app.go]") {
		t.Fatalf("missing agy view_file tool line: %q", got)
	}
	if strings.Count(got, "run_command") != 1 {
		t.Fatalf("DONE tool step must not duplicate ACTIVE line: %q", got)
	}

	_ = os.WriteFile(logPath+".answer", []byte("done"), 0o644)
	if after := ExtractPeerLiveTail(peerHome, "ens-run_agy", 4000); after != "" {
		t.Fatalf("expected empty live tail after .answer finalized, got %q", after)
	}
}

func TestReadPeerTopicBindingPrefersMetaAndFallsBackToState(t *testing.T) {
	peerHome := t.TempDir()
	topicDir := filepath.Join(peerHome, "topics", "ens-run_legacy")
	if err := os.MkdirAll(topicDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(topicDir, "meta"), []byte("agent=claude\nsession=sess-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	agent, warm := readPeerTopicBinding(peerHome, "ens-run_legacy")
	if agent != "claude" || !warm {
		t.Fatalf("expected claude + warm from meta, got agent=%q warm=%v", agent, warm)
	}

	topicDir2 := filepath.Join(peerHome, "topics", "ens-run_state_only")
	if err := os.MkdirAll(topicDir2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(topicDir2, "state.json"), []byte(`{"agent":"codex","session":"s2","turns":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	agent2, warm2 := readPeerTopicBinding(peerHome, "ens-run_state_only")
	if agent2 != "codex" || !warm2 {
		t.Fatalf("expected codex + warm from state.json, got agent=%q warm=%v", agent2, warm2)
	}
}

func TestPeerRunnerUnifiedAgyAndLegacyClaudeCompatibility(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	cfSkillDir := filepath.Join(fakeHome, ".gemini", "config", "skills", "cf-page")
	if err := os.MkdirAll(cfSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfSkillPath := filepath.Join(cfSkillDir, "SKILL.md")
	if err := os.WriteFile(cfSkillPath, []byte("---\nname: cf-page\ndisable-model-invocation: true\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Fake `peer` binary records CLI args, key env vars, and stdin prompt into capture files.
	binDir := t.TempDir()
	captureDir := t.TempDir()
	peerScript := filepath.Join(binDir, "peer")
	scriptBody := `#!/bin/sh
set -eu
out_dir="$CAPTURE_DIR"
printf '%s\n' "$@" > "$out_dir/args.txt"
cat > "$out_dir/stdin.txt"
printf 'DELEGATE=%s\nSWARM_PHASE=%s\nWORKER_PROMPT=%s\nPEER_HOME=%s\n' \
  "${ENSEMBLE_DELEGATE_MODE:-}" \
  "${ENSEMBLE_SWARM_GATEWAY_MODE:-}" \
  "${ENSEMBLE_WORKER_SYSTEM_PROMPT:+present}" \
  "${PEER_HOME:-}" > "$out_dir/env.txt"
echo "mock-peer-ok"
`
	if err := os.WriteFile(peerScript, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAPTURE_DIR", captureDir)

	ensHome := t.TempDir()
	workDir := t.TempDir()
	migratedProj := store.Project{
		Name:         "demo",
		Path:         workDir,
		DefaultAgent: store.DefaultAgent,
		DefaultModel: store.DefaultModel,
		SandboxMode:  store.SandboxWorktree,
	}
	pr := &PeerRunner{PeerBin: peerScript}

	readCapture := func() (args, env, stdin string) {
		t.Helper()
		ab, err := os.ReadFile(filepath.Join(captureDir, "args.txt"))
		if err != nil {
			t.Fatal(err)
		}
		eb, err := os.ReadFile(filepath.Join(captureDir, "env.txt"))
		if err != nil {
			t.Fatal(err)
		}
		sb, err := os.ReadFile(filepath.Join(captureDir, "stdin.txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(ab), string(eb), string(sb)
	}

	// Case 1: New depth=1 worker with empty AgentCLI/Model uses agy + gemini-4-neon-high & worker env.
	resp, err := pr.Run(t.Context(), Request{
		HomeDir: ensHome,
		Project: migratedProj,
		Run:     store.Run{ID: "run_w_agy", ParentRunID: "run_root", Depth: 1, Mode: store.RunModeSwarm, Label: "peer-1", Goal: "Inspect module"},
		WorkDir: workDir,
	})
	if err != nil || resp.Output != "mock-peer-ok" {
		t.Fatalf("case 1 PeerRunner.Run = (%q, %v)", resp.Output, err)
	}
	args, env, _ := readCapture()
	if !strings.Contains(args, "--agent\nagy\n") || !strings.Contains(args, "--model\ngemini-4-neon-high\n") {
		t.Fatalf("case 1 expected --agent agy --model gemini-4-neon-high, got:\n%s", args)
	}
	if !strings.Contains(env, "DELEGATE=\n") || !strings.Contains(env, "WORKER_PROMPT=present\n") || !strings.Contains(env, "PEER_HOME="+filepath.Join(ensHome, "peer")+"\n") {
		t.Fatalf("case 1 unexpected env:\n%s", env)
	}

	// Case 2: Warm settled Swarm Gateway steered with `/cf-page` passes agy/gemini-4-neon-high + <SKILL> + approve lever.
	gwTopicDir := filepath.Join(ensHome, "peer", "topics", "ens-run_gw_cf")
	if err := os.MkdirAll(gwTopicDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gwTopicDir, "meta"), []byte("agent=agy\nsession=sess-gw\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := pr.Run(t.Context(), Request{
		HomeDir:    ensHome,
		Project:    migratedProj,
		SwarmPhase: "settled",
		Run: store.Run{
			ID:    "run_gw_cf",
			Depth: 0,
			Mode:  store.RunModeSwarm,
			Goal:  "audit",
			Turns: []store.RunTurn{{Seq: 2, CreatedBy: "human", Prompt: "/cf-page"}},
		},
		WorkDir: workDir,
	}); err != nil {
		t.Fatalf("case 2 PeerRunner.Run err: %v", err)
	}
	args, env, stdin := readCapture()
	if !strings.Contains(args, "--agent\nagy\n") || !strings.Contains(args, "--model\ngemini-4-neon-high\n") {
		t.Fatalf("case 2 expected agy/gemini-4-neon-high, got:\n%s", args)
	}
	if !strings.Contains(env, "DELEGATE=1\n") || !strings.Contains(env, "SWARM_PHASE=settled\n") {
		t.Fatalf("case 2 unexpected env:\n%s", env)
	}
	if !strings.Contains(stdin, cfSkillPath+"</SKILL>") || !strings.Contains(stdin, "ensemble approve --category external_write") {
		t.Fatalf("case 2 stdin missing <SKILL> or approve lever:\n%s", stdin)
	}

	// Case 3: Resumed legacy warm claude worker topic on migrated agy/gemini project keeps claude + deepseek1214.
	legacyTopicDir := filepath.Join(ensHome, "peer", "topics", "ens-run_old_claude")
	if err := os.MkdirAll(legacyTopicDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyTopicDir, "meta"), []byte("agent=claude\nsession=sess-legacy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := pr.Run(t.Context(), Request{
		HomeDir: ensHome,
		Project: migratedProj,
		Run: store.Run{
			ID:          "run_old_claude",
			ParentRunID: "run_root",
			Depth:       1,
			Mode:        store.RunModeSwarm,
			Label:       "peer-2",
			Goal:        "continue legacy task",
			Turns:       []store.RunTurn{{Seq: 2, CreatedBy: "followup-wave", Prompt: "check edge case"}},
		},
		WorkDir: workDir,
	}); err != nil {
		t.Fatalf("case 3 PeerRunner.Run err: %v", err)
	}
	args, _, _ = readCapture()
	if !strings.Contains(args, "--agent\nclaude\n") || !strings.Contains(args, "--model\ngroup/deepseek1214[1m]#medium\n") {
		t.Fatalf("case 3 legacy claude topic must keep claude + deepseek (never gemini), got:\n%s", args)
	}

	// Case 4: Explicit agy xhigh worker keeps gemini-4-neon-xhigh verbatim without synthetic effort suffix.
	if _, err := pr.Run(t.Context(), Request{
		HomeDir: ensHome,
		Project: migratedProj,
		Run:     store.Run{ID: "run_w_xhigh", ParentRunID: "run_root", Depth: 1, Mode: store.RunModeTeam, Label: "auditor", AgentCLI: "agy", Model: "gemini-4-neon-xhigh", Goal: "deep audit"},
		WorkDir: workDir,
	}); err != nil {
		t.Fatalf("case 4 PeerRunner.Run err: %v", err)
	}
	args, _, _ = readCapture()
	if !strings.Contains(args, "--agent\nagy\n") || !strings.Contains(args, "--model\ngemini-4-neon-xhigh\n") {
		t.Fatalf("case 4 expected agy + gemini-4-neon-xhigh verbatim, got:\n%s", args)
	}
}
