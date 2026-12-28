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
			name: "worker falls back to global claude",
			req:  Request{Project: store.Project{}, Run: store.Run{Depth: 2}},
			want: "claude",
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
			name:  "worker defaults to deepseek medium",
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
