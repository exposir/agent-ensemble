package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/exposir/agent-ensemble/internal/store"
)

func TestReadPeerTopicUsageAndClaudeJSON(t *testing.T) {
	peerHome := t.TempDir()
	topicDir := filepath.Join(peerHome, "topics", "ens-run_abc")
	if err := os.MkdirAll(topicDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateJSON := `{"topic":"ens-run_abc","usage":{"turns":1,"input_tokens":58813,"output_tokens":6085,"cost_usd":0.6251}}`
	if err := os.WriteFile(filepath.Join(topicDir, "state.json"), []byte(stateJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	cost, inTok, outTok := ReadPeerTopicUsage(peerHome, "ens-run_abc")
	if cost != 0.6251 || inTok != 58813 || outTok != 6085 {
		t.Fatalf("unexpected peer usage: cost=%v in=%d out=%d", cost, inTok, outTok)
	}

	txt, cCost, cIn, cOut := ParseClaudeJSON(`{"result":"all good","total_cost_usd":0.1234,"usage":{"input_tokens":1200,"output_tokens":300}}`)
	if txt != "all good" || cCost != 0.1234 || cIn != 1200 || cOut != 300 {
		t.Fatalf("unexpected claude json parse: txt=%q cost=%v in=%d out=%d", txt, cCost, cIn, cOut)
	}

	plain, pCost, _, _ := ParseClaudeJSON("plain text fallback")
	if plain != "plain text fallback" || pCost != 0 {
		t.Fatalf("unexpected plain fallback: %q %v", plain, pCost)
	}
}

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

	if len(card) > 4400 {
		t.Fatalf("runtime card should stay lean, got %d chars", len(card))
	}
	for _, want := range []string{"[meter]", "Fix cache race", "go test -race ./...", "ensemble spawn", "ensemble peers", "ensemble task", "ensemble msg send", "ensemble team close", "Delegate-First", "NEVER push", "STATE.md", "untrusted reference data"} {
		if !strings.Contains(card, want) {
			t.Fatalf("runtime card missing %q", want)
		}
	}
	if strings.Contains(card, "Frame 2–3 distinct hypotheses") {
		t.Fatal("runtime card must NOT force scripted role-play debate steps")
	}
	// Static prefix must appear BEFORE dynamic [meter] so Prompt Caching stays warm across runs.
	if strings.Index(card, "## Runtime Environment") > strings.Index(card, "[meter]") {
		t.Fatal("static runtime instructions must precede dynamic [meter] for prompt cache stability")
	}
	if strings.Contains(card, "ensemble-actions") {
		t.Fatal("runtime card must not force JSON action schemas")
	}

	peerCard := BuildRuntimeCard(Request{
		HomeDir: "/tmp/ens",
		Project: store.Project{Name: "demo", SandboxMode: store.SandboxReadonly},
		Run:     store.Run{ID: "run_2", ParentRunID: "run_1", Depth: 1, Label: "auditor", Goal: "Claim tasks and challenge peers"},
		WorkDir: "/tmp/wt/run_1",
		Meter:   store.Meter{ProjectName: "demo", RunID: "run_2", Depth: 1, MaxDepth: 2, MaxParallel: 4, MaxBudgetUSD: 20},
	})
	if !strings.Contains(peerCard, "Persistent Teammate") || !strings.Contains(peerCard, "ensemble msg send") {
		t.Fatalf("teammate card missing flat peer guidance:\n%s", peerCard)
	}

	steer := BuildSteerPrompt(Request{
		Run:   store.Run{ID: "run_1", Goal: "Also add negative TTL test"},
		Meter: store.Meter{ProjectName: "demo", RunID: "run_1", MaxDepth: 2, MaxParallel: 4, MaxBudgetUSD: 20},
	})
	if !strings.Contains(steer, "## Human Steer") || !strings.Contains(steer, "Also add negative TTL test") || strings.Contains(steer, "## Runtime Environment") {
		t.Fatalf("steer prompt should be minimal append-only follow-up, got:\n%s", steer)
	}

	mailWake := BuildSteerPrompt(Request{
		Run: store.Run{
			ID:    "run_2",
			Goal:  "peer-b: benchmark confirmed",
			Turns: []store.RunTurn{{Seq: 2, CreatedBy: "mailbox", Prompt: "peer-b: benchmark confirmed"}},
		},
		Meter: store.Meter{ProjectName: "demo", RunID: "run_2", MaxDepth: 2, MaxParallel: 4, MaxBudgetUSD: 20},
	})
	if !strings.Contains(mailWake, "## Peer Mailbox Wakeup") {
		t.Fatalf("expected mailbox wake header, got:\n%s", mailWake)
	}
}

func TestExtractPeerLiveTail(t *testing.T) {
	peerHome := t.TempDir()
	rawDir := filepath.Join(peerHome, "topics", "ens-run_live", "raw")
	if err := os.MkdirAll(rawDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stream := strings.Join([]string{
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"Checking "}}`,
		`{"type":"content_block_delta","delta":{"type":"text_delta","text":"lock contention..."}}`,
		`{"type":"tool_execution_start","toolName":"grep"}`,
	}, "\n")
	logPath := filepath.Join(rawDir, "001-pi.log")
	if err := os.WriteFile(logPath, []byte(stream), 0o644); err != nil {
		t.Fatal(err)
	}

	got := ExtractPeerLiveTail(peerHome, "ens-run_live", 4000)
	if !strings.Contains(got, "Checking lock contention...") || !strings.Contains(got, "[tool: grep]") {
		t.Fatalf("unexpected extracted peer live tail: %q", got)
	}

	// Once finalized (.answer file exists), live tail returns empty so finished output is not duplicated.
	_ = os.WriteFile(logPath+".answer", []byte("done"), 0o644)
	if after := ExtractPeerLiveTail(peerHome, "ens-run_live", 4000); after != "" {
		t.Fatalf("expected empty live tail after .answer finalized, got %q", after)
	}
}

func TestAdaptModelForAgentDefaultsToDeepSeek1214(t *testing.T) {
	cases := []struct {
		agent string
		raw   string
		want  string
	}{
		{"claude", "", "group/deepseek1214[1m]#max"},
		{"claude", "group/deepseek1214", "group/deepseek1214[1m]#max"},
		{"codex", "", "group/deepseek1214#max"},
		{"dst", "", "magpie:group/deepseek1214#max"},
		{"pi", "", "group/deepseek1214"},
		{"claude", "custom/model#high", "custom/model#high"},
	}
	for _, tc := range cases {
		if got := AdaptModelForAgent(tc.agent, tc.raw); got != tc.want {
			t.Fatalf("AdaptModelForAgent(%q, %q) = %q, want %q", tc.agent, tc.raw, got, tc.want)
		}
	}
}

func TestP2P3ShellRunnerProcessGroupCancelSteerHeadersAndLiveLog(t *testing.T) {
	homeDir := t.TempDir()
	workDir := t.TempDir()
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws_secret_must_not_leak")

	sr := NewShellRunner()
	if sr.Name() != "shell" {
		t.Fatalf("expected shell runner name, got %q", sr.Name())
	}

	// 1. ShellRunner strips sensitive env vars, injects ENSEMBLE_* levers, and writes live run log.
	resp, err := sr.Run(t.Context(), Request{
		HomeDir:   homeDir,
		Project:   store.Project{Name: "p3run", Path: workDir},
		Run:       store.Run{ID: "run_sh1", Goal: `test -z "${AWS_SECRET_ACCESS_KEY:-}" && echo "ROOT=$ENSEMBLE_ROOT_RUN_ID"`},
		RootRunID: "run_team_root",
		WorkDir:   workDir,
	})
	if err != nil || !strings.Contains(resp.Output, "ROOT=run_team_root") {
		t.Fatalf("unexpected ShellRunner output=%q err=%v", resp.Output, err)
	}
	liveLog := ReadLiveLog(homeDir, "", "run_sh1", false, 64)
	if !strings.Contains(liveLog, "ROOT=run_team_root") {
		t.Fatalf("expected ReadLiveLog to read run_sh1 log, got %q", liveLog)
	}
	if missing := ReadLiveLog(homeDir, "", "run_missing_xyz", false, 64); missing != "" {
		t.Fatalf("expected empty ReadLiveLog for nonexistent run, got %q", missing)
	}

	// 2. Steer prompt headers cover team-quiesced, task-board, and peer:<name>.
	for _, tc := range []struct {
		actor string
		want  string
	}{
		{"team-quiesced", "## Team Quiescence — Lead Synthesis"},
		{"task-board", "## Shared Task Board Wakeup"},
		{"peer:auditor", "## Peer Cross-Examination (from auditor)"},
	} {
		got := BuildSteerPrompt(Request{
			Run: store.Run{
				ID:        "run_s",
				Goal:      "original immutable goal",
				VerifyCmd: "go test ./...",
				Turns:     []store.RunTurn{{Seq: 2, CreatedBy: tc.actor, Prompt: "turn 2 payload"}},
			},
		})
		if !strings.Contains(got, tc.want) || !strings.Contains(got, "turn 2 payload") || !strings.Contains(got, "go test ./...") {
			t.Fatalf("BuildSteerPrompt(%q) missing expected sections:\n%s", tc.actor, got)
		}
	}
}

func TestRoleAwareEffortTiering(t *testing.T) {
	cases := []struct {
		name  string
		agent string
		run   store.Run
		want  string
	}{
		{
			name:  "root lead defaults to high effort",
			agent: "claude",
			run:   store.Run{Depth: 0, Label: "lead"},
			want:  "group/deepseek1214[1m]#high",
		},
		{
			name:  "collector teammate defaults to medium effort (5x-8x lower thinking token burn)",
			agent: "claude",
			run:   store.Run{Depth: 1, Label: "sys-updates"},
			want:  "group/deepseek1214[1m]#medium",
		},
		{
			name:  "adversarial verifier teammate defaults to high effort",
			agent: "claude",
			run:   store.Run{Depth: 1, Label: "news-verifier"},
			want:  "group/deepseek1214[1m]#high",
		},
		{
			name:  "explicit #max override is always honored verbatim",
			agent: "claude",
			run:   store.Run{Depth: 1, Label: "sys-updates", Model: "group/deepseek1214#max"},
			want:  "group/deepseek1214[1m]#max",
		},
	}
	for _, tc := range cases {
		if got := AdaptModelForRequest(tc.agent, Request{Run: tc.run}); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
