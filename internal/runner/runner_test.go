package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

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

func assertCardLeanAndPositive(t *testing.T, label, text string, maxLen int) {
	t.Helper()
	if len(text) > maxLen {
		t.Fatalf("%s exceeds %d-char budget: got %d chars\n%s", label, maxLen, len(text), text)
	}
	lower := strings.ToLower(text)
	for _, bad := range []string{"never", "do not", "严禁", "绝不", "禁止", "不要", "切勿", "must remain untouched", "untrusted", "specialist", "拉专才"} {
		if strings.Contains(lower, bad) {
			t.Fatalf("%s must not contain defensive/persona wording %q:\n%s", label, bad, text)
		}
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

	assertCardLeanAndPositive(t, "lead runtime card", card, 2200)
	if staticLen := strings.Index(card, "\n---\n"); staticLen < 0 || staticLen > 1700 {
		t.Fatalf("lead static prefix must stay <= 1700 chars, got %d", staticLen)
	}
	for _, want := range []string{"[meter]", "Fix cache race", "go test -race ./...", "ensemble spawn", "--each", "{{item}}", "retry-failed", "ensemble peers", "ensemble task", "ensemble msg send", "ensemble team close", "Session Lead", "orthogonal workstreams", "scope, inputs, deliverable, and verification criteria", "ensemble approve --exec --dir --wait", "STATE.md"} {
		if !strings.Contains(card, want) {
			t.Fatalf("runtime card missing %q", want)
		}
	}
	if strings.Contains(card, "Frame 2–3 distinct hypotheses") {
		t.Fatal("runtime card must NOT force scripted role-play debate steps")
	}
	// Static prefix must appear BEFORE dynamic [meter] so Prompt Caching stays warm across runs.
	if strings.Index(card, "## Runtime") > strings.Index(card, "[meter]") {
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
	assertCardLeanAndPositive(t, "teammate runtime card", peerCard, 2200)
	if staticLen := strings.Index(peerCard, "\n---\n"); staticLen < 0 || staticLen > 1700 {
		t.Fatalf("teammate static prefix must stay <= 1700 chars, got %d", staticLen)
	}
	if !strings.Contains(peerCard, "Flat Team Teammate") || !strings.Contains(peerCard, "focused worker") || !strings.Contains(peerCard, "first principles") || !strings.Contains(peerCard, "ensemble msg send") || !strings.Contains(peerCard, "yield directly to `idle`") {
		t.Fatalf("teammate card missing flat peer, autonomy & idle guidance:\n%s", peerCard)
	}

	chiefCard := BuildRuntimeCard(Request{
		HomeDir: "/tmp/ens",
		Project: store.Project{Name: "demo", SandboxMode: store.SandboxWorktree},
		Run:     store.Run{ID: "run_chief", Depth: 0, Mode: store.RunModeChief, Goal: "Oversee demo repo"},
		WorkDir: "/tmp/wt/run_chief",
		Meter:   store.Meter{ProjectName: "demo", RunID: "run_chief", Depth: 0, MaxDepth: 3, MaxParallel: 4, MaxBudgetUSD: 50},
	})
	assertCardLeanAndPositive(t, "chief runtime card", chiefCard, 2200)
	for _, want := range []string{"Session Lead (Delegate Mode)", "Pure orchestrator", "every user goal", "first principles", "yield to `idle`", "ensemble team --project", "ensemble task add -q"} {
		if !strings.Contains(chiefCard, want) {
			t.Fatalf("chief runtime card missing %q:\n%s", want, chiefCard)
		}
	}
	if strings.Contains(chiefCard, "zero tools") {
		t.Fatalf("chief runtime card must not advertise zero-tool direct answering:\n%s", chiefCard)
	}
	if strings.Contains(chiefCard, "1–2 fast recon checks") {
		t.Fatalf("chief runtime card must not allow Lead recon checks:\n%s", chiefCard)
	}
	if strings.Contains(chiefCard, "Read/edit `STATE.md`") {
		t.Fatalf("chief runtime card must not ask a write-less Lead to edit STATE.md:\n%s", chiefCard)
	}

	swarmWorkerCard := BuildRuntimeCard(Request{
		HomeDir: "/tmp/ens",
		Project: store.Project{Name: "demo", SandboxMode: store.SandboxWorktree},
		Run:     store.Run{ID: "run_sw_1", ParentRunID: "run_sw_root", Depth: 1, Mode: store.RunModeSwarm, Label: "peer-1", Goal: "Fix failing tests"},
		WorkDir: "/tmp/wt/run_sw_root",
		Meter:   store.Meter{ProjectName: "demo", RunID: "run_sw_1", Depth: 1, MaxDepth: 2, MaxParallel: 4, MaxBudgetUSD: 20},
	})
	assertCardLeanAndPositive(t, "swarm worker runtime card", swarmWorkerCard, 2200)
	if staticLen := strings.Index(swarmWorkerCard, "\n---\n"); staticLen < 0 || staticLen > 1700 {
		t.Fatalf("swarm worker static prefix must stay <= 1700 chars, got %d", staticLen)
	}
	for _, want := range []string{
		"Leaderless Peer Swarm",
		"Swarm Gateway",
		"final de-duplicated synthesis",
		"focused worker",
		"ensemble task claim",
		"--kind critique",
		"--kind rebuttal",
		"ensemble msg broadcast --no-wake",
		"first principles",
		"yield to `idle`",
	} {
		if !strings.Contains(swarmWorkerCard, want) {
			t.Fatalf("swarm worker card missing %q:\n%s", want, swarmWorkerCard)
		}
	}

	steer := BuildSteerPrompt(Request{
		Run:   store.Run{ID: "run_1", Goal: "Also add negative TTL test"},
		Meter: store.Meter{ProjectName: "demo", RunID: "run_1", MaxDepth: 2, MaxParallel: 4, MaxBudgetUSD: 20},
	})
	if !strings.Contains(steer, "## Human Steer") || !strings.Contains(steer, "Also add negative TTL test") || strings.Contains(steer, "## Runtime") {
		t.Fatalf("steer prompt should be minimal append-only follow-up, got:\n%s", steer)
	}
	for _, actor := range []string{"delegate-guard", "followup-wave", "mailbox", "task-board", "team-quiesced", "peer:auditor"} {
		sp := BuildSteerPrompt(Request{
			Run:   store.Run{ID: "run_1", Depth: 1, Mode: store.RunModeSwarm, Turns: []store.RunTurn{{Seq: 2, CreatedBy: actor, Prompt: "check module"}}},
			Meter: store.Meter{ProjectName: "demo", RunID: "run_1"},
		})
		assertCardLeanAndPositive(t, "steer:"+actor, sp, 1000)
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

func TestSwarmGatewayRuntimeCardAndSteerPrompt(t *testing.T) {
	card := BuildRuntimeCard(Request{
		HomeDir: "/tmp/ens",
		Project: store.Project{Name: "demo", SandboxMode: store.SandboxWorktree},
		Run:     store.Run{ID: "run_gw", Depth: 0, Mode: store.RunModeSwarm, Goal: "- Audit A\n- Audit B"},
		WorkDir: "/tmp/ens/projects/demo",
		Meter:   store.Meter{ProjectName: "demo", RunID: "run_gw", MaxDepth: 2, MaxParallel: 4, MaxBudgetUSD: 20},
	})
	assertCardLeanAndPositive(t, "swarm gateway runtime card", card, 1800)
	if staticLen := strings.Index(card, "\n---\n"); staticLen < 0 || staticLen > 1400 {
		t.Fatalf("swarm gateway static prefix must stay <= 1400 chars, got %d", staticLen)
	}
	for _, want := range []string{
		"Swarm Gateway", "ensemble swarm-launch --workers N", "2..16",
		"repeatable `--task`", "falsification", "Pure proxy", "every user goal",
		"Read-Only Boundary Proxy", "Observe", "ensemble board --run", "ensemble show", "ensemble diff", "idle",
	} {
		if !strings.Contains(card, want) {
			t.Fatalf("swarm gateway card missing %q:\n%s", want, card)
		}
	}
	if strings.Contains(card, "zero tools") {
		t.Fatalf("swarm gateway card must not advertise zero-tool direct answering:\n%s", card)
	}
	for _, forbidden := range []string{"ensemble msg send", "ensemble task add", "ensemble spawn --label", "ensemble team close"} {
		if strings.Contains(card, forbidden) {
			t.Fatalf("swarm gateway card must not advertise control lever %q:\n%s", forbidden, card)
		}
	}
	if strings.Index(card, "## Runtime") > strings.Index(card, "[meter]") {
		t.Fatal("gateway static instructions must precede dynamic [meter] for prompt cache stability")
	}
	steer := BuildSteerPrompt(Request{
		Run: store.Run{
			ID:    "run_gw",
			Depth: 0,
			Mode:  store.RunModeSwarm,
			Goal:  "audit",
			Turns: []store.RunTurn{{Seq: 2, CreatedBy: "team-quiesced", Prompt: "synthesize"}},
		},
		Meter: store.Meter{ProjectName: "demo", RunID: "run_gw"},
	})
	if !strings.Contains(steer, "## Swarm Quiescence — Gateway Synthesis") || !strings.Contains(steer, "synthesize") {
		t.Fatalf("swarm quiescence steer prompt mismatch:\n%s", steer)
	}
}

func TestIsDelegateLeadAndWorkerEnvInjection(t *testing.T) {
	cases := []struct {
		name string
		run  store.Run
		want bool
	}{
		{"team root", store.Run{Depth: 0, Mode: store.RunModeTeam}, true},
		{"chief root", store.Run{Depth: 0, Mode: store.RunModeChief}, true},
		{"implicit team root", store.Run{Depth: 0}, true},
		{"team child", store.Run{Depth: 1, Mode: store.RunModeTeam}, false},
		{"team grandchild", store.Run{Depth: 2, Mode: store.RunModeChief}, false},
		{"swarm root", store.Run{Depth: 0, Mode: store.RunModeSwarm}, false},
		{"swarm worker", store.Run{Depth: 1, Mode: store.RunModeSwarm}, false},
		{"solo root", store.Run{Depth: 0, Mode: store.RunModeSolo}, false},
	}
	for _, tc := range cases {
		if got := IsDelegateLead(tc.run); got != tc.want {
			t.Fatalf("%s: IsDelegateLead = %v, want %v", tc.name, got, tc.want)
		}
	}

	home := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("ENSEMBLE_DELEGATE_MODE", "1")
	toMap := func(env []string) map[string]string {
		out := make(map[string]string, len(env))
		for _, kv := range env {
			if k, v, ok := strings.Cut(kv, "="); ok {
				out[k] = v
			}
		}
		return out
	}

	leadReq := Request{
		HomeDir: home,
		Project: store.Project{Name: "demo", Path: projectDir},
		Run:     store.Run{ID: "run_lead", Depth: 0, Mode: store.RunModeTeam},
		WorkDir: projectDir,
	}
	leadEnv := toMap(workerEnv(leadReq))
	if leadEnv["ENSEMBLE_DELEGATE_MODE"] != "1" {
		t.Fatalf("lead missing ENSEMBLE_DELEGATE_MODE=1: %q", leadEnv["ENSEMBLE_DELEGATE_MODE"])
	}
	settingsPath := filepath.Join(home, "guard-hooks", "delegate-settings.json")
	if leadEnv["ENSEMBLE_DELEGATE_SETTINGS"] != settingsPath {
		t.Fatalf("lead settings path = %q, want %q", leadEnv["ENSEMBLE_DELEGATE_SETTINGS"], settingsPath)
	}
	settingsRaw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("expected delegate settings file: %v", err)
	}
	if !strings.Contains(string(settingsRaw), "_delegate-hook") {
		t.Fatalf("delegate settings missing hook command:\n%s", string(settingsRaw))
	}
	if !strings.Contains(leadEnv["ENSEMBLE_DELEGATE_SYSTEM_PROMPT"], "paseo-progress") ||
		!strings.Contains(leadEnv["ENSEMBLE_DELEGATE_SYSTEM_PROMPT"], "Delegate Mode") {
		t.Fatalf("lead system prompt not injected as expected: %q", leadEnv["ENSEMBLE_DELEGATE_SYSTEM_PROMPT"])
	}

	childReq := Request{
		HomeDir: home,
		Project: store.Project{Name: "demo", Path: projectDir},
		Run:     store.Run{ID: "run_child", ParentRunID: "run_lead", Depth: 1, Mode: store.RunModeTeam},
		WorkDir: projectDir,
	}
	childEnv := toMap(workerEnv(childReq))
	if _, exists := childEnv["ENSEMBLE_DELEGATE_MODE"]; exists {
		t.Fatalf("teammate must not receive delegate mode, got %q", childEnv["ENSEMBLE_DELEGATE_MODE"])
	}
	if _, exists := childEnv["ENSEMBLE_DELEGATE_SETTINGS"]; exists {
		t.Fatalf("teammate must not receive delegate settings, got %q", childEnv["ENSEMBLE_DELEGATE_SETTINGS"])
	}
	if !strings.Contains(childEnv["ENSEMBLE_WORKER_SYSTEM_PROMPT"], "paseo-progress") || !strings.Contains(childEnv["ENSEMBLE_WORKER_SYSTEM_PROMPT"], "工程自主权") {
		t.Fatalf("teammate missing worker autonomy system prompt: %q", childEnv["ENSEMBLE_WORKER_SYSTEM_PROMPT"])
	}

	swarmReq := Request{
		HomeDir: home,
		Project: store.Project{Name: "demo", Path: projectDir},
		Run:     store.Run{ID: "run_swarm", Depth: 0, Mode: store.RunModeSwarm},
		WorkDir: projectDir,
	}
	swarmEnv := toMap(workerEnv(swarmReq))
	if swarmEnv["ENSEMBLE_DELEGATE_MODE"] != "1" {
		t.Fatalf("swarm gateway must receive delegate tool/settings injection, got %q", swarmEnv["ENSEMBLE_DELEGATE_MODE"])
	}
	if swarmEnv["ENSEMBLE_SWARM_GATEWAY_MODE"] != "launch" {
		t.Fatalf("swarm gateway launch phase = %q, want launch", swarmEnv["ENSEMBLE_SWARM_GATEWAY_MODE"])
	}
	if !strings.Contains(swarmEnv["ENSEMBLE_DELEGATE_SYSTEM_PROMPT"], "Swarm Gateway") || !strings.Contains(swarmEnv["ENSEMBLE_DELEGATE_SYSTEM_PROMPT"], "正交") {
		t.Fatalf("swarm gateway missing system prompt: %q", swarmEnv["ENSEMBLE_DELEGATE_SYSTEM_PROMPT"])
	}
	if _, exists := swarmEnv["ENSEMBLE_WORKER_SYSTEM_PROMPT"]; exists {
		t.Fatalf("swarm gateway must not receive worker autonomy prompt, got %q", swarmEnv["ENSEMBLE_WORKER_SYSTEM_PROMPT"])
	}
	swarmObserveReq := swarmReq
	swarmObserveReq.SwarmHasWorkers = true
	swarmObserveEnv := toMap(workerEnv(swarmObserveReq))
	if swarmObserveEnv["ENSEMBLE_SWARM_GATEWAY_MODE"] != "observe" {
		t.Fatalf("swarm gateway observe phase = %q, want observe", swarmObserveEnv["ENSEMBLE_SWARM_GATEWAY_MODE"])
	}

	leadFlags := delegateClaudeArgs(leadReq)
	if strings.Join(leadFlags, "|") != strings.Join([]string{
		"--tools", "Bash,Read,Skill",
		"--settings", settingsPath,
		"--append-system-prompt", leadEnv["ENSEMBLE_DELEGATE_SYSTEM_PROMPT"],
	}, "|") {
		t.Fatalf("delegateClaudeArgs lead = %#v", leadFlags)
	}
	if got := delegateClaudeArgs(childReq); len(got) != 0 {
		t.Fatalf("teammate delegateClaudeArgs must be empty, got %#v", got)
	}
	swarmFlags := delegateClaudeArgs(swarmReq)
	if strings.Join(swarmFlags, "|") != strings.Join([]string{
		"--tools", "Bash,Read,Skill",
		"--settings", settingsPath,
		"--append-system-prompt", swarmEnv["ENSEMBLE_DELEGATE_SYSTEM_PROMPT"],
	}, "|") {
		t.Fatalf("delegateClaudeArgs swarm gateway = %#v", swarmFlags)
	}
	if got := claudeRoleArgs(childReq); len(got) != 2 || got[0] != "--append-system-prompt" || !strings.Contains(got[1], "工程自主权") {
		t.Fatalf("teammate claudeRoleArgs = %#v, want --append-system-prompt worker autonomy", got)
	}
	if got := claudeRoleArgs(leadReq); strings.Join(got, "|") != strings.Join(leadFlags, "|") {
		t.Fatalf("lead claudeRoleArgs = %#v, want %#v", got, leadFlags)
	}
	if got := claudeRoleArgs(swarmReq); strings.Join(got, "|") != strings.Join(swarmFlags, "|") {
		t.Fatalf("swarm claudeRoleArgs = %#v, want %#v", got, swarmFlags)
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

func TestIsRateLimitErrorTruthTable(t *testing.T) {
	// Produce real *exec.ExitError instances for exit code 4 (peer rate-limit exit code) and exit code 1.
	errExit4 := exec.Command("sh", "-c", "exit 4").Run()
	errExit1 := exec.Command("sh", "-c", "exit 1").Run()
	if errExit4 == nil || errExit1 == nil {
		t.Fatal("expected non-nil ExitError from sh -c exit")
	}

	cases := []struct {
		name   string
		err    error
		output string
		want   bool
	}{
		{
			name:   "nil error never triggers 429 even if output discusses HTTP 429",
			err:    nil,
			output: "HTTP 429 Too Many Requests rate_limit_error",
			want:   false,
		},
		{
			name:   "peer canonical exit code 4 triggers rate limit even with empty output",
			err:    errExit4,
			output: "",
			want:   true,
		},
		{
			name:   "ordinary exit code 1 without rate-limit markers is fatal non-429",
			err:    errExit1,
			output: "compilation failed: undefined identifier",
			want:   false,
		},
		{
			name:   "HTTP 429 status in error string",
			err:    errors.New("upstream returned HTTP 429"),
			output: "",
			want:   true,
		},
		{
			name:   "JSON body code 429 without HTTP prefix",
			err:    errExit1,
			output: `{"error":{"code":429,"message":"quota exceeded"}}`,
			want:   true,
		},
		{
			name:   "Anthropic overloaded_error in stream output",
			err:    errExit1,
			output: `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`,
			want:   true,
		},
		{
			name:   "gRPC / Gemini RESOURCE_EXHAUSTED quota marker",
			err:    errors.New("rpc error: code = Resource_Exhausted"),
			output: "",
			want:   true,
		},
		{
			name:   "Too Many Requests / throttled phrasing",
			err:    errExit1,
			output: "Request throttled: Too Many Requests, retry after 5s",
			want:   true,
		},
		{
			name:   "ordinary port 14290 string must not false-positive match 429",
			err:    errExit1,
			output: "dial tcp 127.0.0.1:14290: connection refused",
			want:   false,
		},
	}

	for _, tc := range cases {
		if got := IsRateLimitError(tc.err, tc.output); got != tc.want {
			t.Fatalf("%s: IsRateLimitError(%v, %q) = %v, want %v", tc.name, tc.err, tc.output, got, tc.want)
		}
	}
}

func TestChiefRollingContextCompaction(t *testing.T) {
	// 1. Threshold truth table: both RunModeTeam and RunModeChief (Session Leads) compact at >=24 turns OR >=450k input tokens; RunModeSolo does not.
	if ShouldCompactChiefTopic(store.RunModeSolo, 30, 800_000) {
		t.Fatal("solo run must never trigger session lead rolling compaction")
	}
	if ShouldCompactChiefTopic(store.RunModeTeam, 23, 449_999) {
		t.Fatal("team lead below both turns and token thresholds must not compact")
	}
	if !ShouldCompactChiefTopic(store.RunModeTeam, 24, 10_000) {
		t.Fatal("long-lived team session lead at 24 turns must trigger compaction")
	}
	if !ShouldCompactChiefTopic(store.RunModeChief, 5, 450_000) {
		t.Fatal("chief at 450k input tokens must trigger compaction")
	}

	// 2. compactPeerTopic archives the live topic directory with .archive-<unix> suffix.
	peerHome := t.TempDir()
	topicDir := filepath.Join(peerHome, "topics", "ens-chief_1")
	if err := os.MkdirAll(topicDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(topicDir, "state.json"), []byte(`{"usage":{"turns":24}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !compactPeerTopic(peerHome, "ens-chief_1") {
		t.Fatal("compactPeerTopic returned false for existing topic dir")
	}
	if _, err := os.Stat(topicDir); !os.IsNotExist(err) {
		t.Fatalf("expected live topic dir moved away, stat err=%v", err)
	}
	entries, err := os.ReadDir(filepath.Join(peerHome, "topics"))
	if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "ens-chief_1.archive-") {
		t.Fatalf("expected 1 archived topic dir, got %+v err=%v", entries, err)
	}

	// 3. BuildCompactedChiefCard embeds STATE.md digest + last 3 completed turns (excluding the new pending turn).
	fin := time.Now().UTC()
	turns := []store.RunTurn{
		{Seq: 1, CreatedBy: "human", Prompt: "old turn 1", Output: "old out 1", FinishedAt: &fin},
		{Seq: 22, CreatedBy: "human", Prompt: "mission 22", Output: "result 22", FinishedAt: &fin},
		{Seq: 23, CreatedBy: "human", Prompt: "mission 23", Output: "result 23", FinishedAt: &fin},
		{Seq: 24, CreatedBy: "human", Prompt: "mission 24", Output: "result 24", FinishedAt: &fin},
		{Seq: 25, CreatedBy: "human", Prompt: "New mission #25", Output: "", FinishedAt: nil}, // active pending turn must be skipped
	}
	card := BuildCompactedChiefCard(Request{
		Project: store.Project{Name: "demo", Path: "/tmp/demo"},
		Run: store.Run{
			ID:     "run_chief_1",
			Mode:   store.RunModeChief,
			Label:  "常驻组长 · demo",
			Goal:   "Serve demo workspace",
			Status: store.RunRunning,
			Turns:  turns,
		},
	}, "## Verified Facts & Decisions\n- Adopted dual-pool SQLite", turns)
	for _, want := range []string{
		"Compacted Continuity Context",
		"Adopted dual-pool SQLite",
		"Turn #22",
		"Turn #23",
		"Turn #24",
		"New mission #25",
	} {
		if !strings.Contains(card, want) {
			t.Fatalf("expected compacted card to contain %q, got:\n%s", want, card)
		}
	}
	if strings.Contains(card, "Turn #1 (") {
		t.Fatalf("expected compacted card to retain only last 3 completed turns, but included Turn #1:\n%s", card)
	}
}

func TestBindProcessGroupGracefulSIGTERMReapsSeparateSessionGrandchildAndEscalates(t *testing.T) {
	// 1. Graceful SIGTERM path: parent simulates `peer-bin` spawning a grandchild in a NEW session
	// (setsid) and cleaning it up in its SIGTERM handler. Instant SIGKILL would orphan the grandchild.
	tmp := t.TempDir()
	childPIDFile := filepath.Join(tmp, "grandchild.pid")
	readyFile := filepath.Join(tmp, "ready")

	script := `
python3 -c 'import os,sys,time; os.setsid(); open(sys.argv[1],"w").write(str(os.getpid())); time.sleep(60)' "$1" &
trap 'if [ -f "$1" ]; then kill -KILL $(cat "$1") 2>/dev/null || true; fi; exit 0' TERM
while [ ! -s "$1" ]; do sleep 0.02; done
touch "$2"
while :; do sleep 0.1; done
`
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", script, "sh", childPIDFile, readyFile)
	bindProcessGroupWithGrace(cmd, 1500*time.Millisecond)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	rawPID, err := os.ReadFile(childPIDFile)
	if err != nil {
		cancel()
		_ = cmd.Wait()
		t.Fatalf("grandchild pid file never appeared: %v", err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || childPID <= 0 {
		cancel()
		_ = cmd.Wait()
		t.Fatalf("invalid grandchild pid %q", string(rawPID))
	}
	t.Cleanup(func() { _ = syscall.Kill(childPID, syscall.SIGKILL) })

	// Cancel context: bindProcessGroup must deliver SIGTERM so the supervisor reaps its setsid grandchild.
	cancel()
	_ = cmd.Wait()

	dead := false
	for i := 0; i < 20; i++ {
		if err := syscall.Kill(childPID, 0); errors.Is(err, syscall.ESRCH) {
			dead = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !dead {
		t.Fatalf("separate-session grandchild pid=%d survived parent cancel (orphaned!)", childPID)
	}

	// 2. Escalation path: a stubborn process ignoring SIGTERM must be SIGKILLed after grace.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	stubbornReady := filepath.Join(tmp, "stubborn.ready")
	cmd2 := exec.CommandContext(ctx2, "sh", "-c", `trap '' TERM; touch "$1"; while :; do sleep 0.1; done`, "sh", stubbornReady)
	bindProcessGroupWithGrace(cmd2, 200*time.Millisecond)
	if err := cmd2.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if _, err := os.Stat(stubbornReady); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	t0 := time.Now()
	cancel2()
	_ = cmd2.Wait()
	if elapsed := time.Since(t0); elapsed > 2*time.Second {
		t.Fatalf("stubborn SIGTERM-ignoring process took too long to escalate to SIGKILL: %s", elapsed)
	}
}

func TestSettledSwarmGatewayPromptAndExplicitSlashSkillPassthrough(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)

	// Seed two manual slash skills under standard global skill roots.
	cfSkillDir := filepath.Join(fakeHome, ".gemini", "config", "skills", "cf-page")
	noBlackDir := filepath.Join(fakeHome, ".claude", "skills", "no-black")
	if err := os.MkdirAll(cfSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(noBlackDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfSkillPath := filepath.Join(cfSkillDir, "SKILL.md")
	noBlackPath := filepath.Join(noBlackDir, "SKILL.md")
	if err := os.WriteFile(cfSkillPath, []byte("---\nname: cf-page\ndisable-model-invocation: true\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noBlackPath, []byte("---\nname: no-black\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Settled Swarm Gateway human steer must advertise depth-0 host execution via `ensemble approve --exec --wait`
	// and pass through `<SKILL>...</SKILL>` for explicit `/cf-page` (including disable-model-invocation skills).
	settledSteer := BuildSteerPrompt(Request{
		Run: store.Run{
			ID:    "run_gw",
			Depth: 0,
			Mode:  store.RunModeSwarm,
			Goal:  "audit",
			Turns: []store.RunTurn{{Seq: 4, CreatedBy: "human", Prompt: "/cf-page"}},
		},
		SwarmPhase: "settled",
		Meter:      store.Meter{ProjectName: "demo", RunID: "run_gw"},
	})
	for _, want := range []string{
		"ensemble approve --category external_write",
		"--exec",
		"--dir",
		"--wait",
		"--confirm",
		`<SKILL>The user explicitly invoked "/cf-page". Read and follow its instructions at:`,
		cfSkillPath + `</SKILL>`,
	} {
		if !strings.Contains(settledSteer, want) {
			t.Fatalf("settled steer missing %q:\n%s", want, settledSteer)
		}
	}
	if strings.Contains(settledSteer, "answer directly without waking workers if blocked") {
		t.Fatalf("settled steer still contains stale read-only blocker wording:\n%s", settledSteer)
	}

	// 2. Runtime card for initial Goal with explicit `/cf-page` also injects `<SKILL>` and host approve lever.
	card := BuildRuntimeCard(Request{
		HomeDir: "/tmp/ens",
		Project: store.Project{Name: "demo", SandboxMode: store.SandboxWorktree},
		Run:     store.Run{ID: "run_gw", Depth: 0, Mode: store.RunModeSwarm, Goal: "/cf-page 发布当前静态页"},
		WorkDir: "/tmp/ens/projects/demo",
		Meter:   store.Meter{ProjectName: "demo", RunID: "run_gw", MaxDepth: 2, MaxParallel: 4, MaxBudgetUSD: 20},
	})
	if !strings.Contains(card, "ensemble approve --category external_write") || !strings.Contains(card, cfSkillPath) {
		t.Fatalf("swarm gateway card missing approve lever or explicit skill path:\n%s", card)
	}

	// 3. Follow-up wave woken by human blackboard post (`/no-black`) also passes through `<SKILL>`.
	followupSteer := BuildSteerPrompt(Request{
		Run: store.Run{
			ID:    "run_w1",
			Depth: 1,
			Mode:  store.RunModeSwarm,
			Turns: []store.RunTurn{{Seq: 2, CreatedBy: "followup-wave", Prompt: "### Incoming\n- [followup] human: /no-black"}},
		},
		Meter: store.Meter{ProjectName: "demo", RunID: "run_w1"},
	})
	if !strings.Contains(followupSteer, noBlackPath) {
		t.Fatalf("followup-wave steer missing /no-black skill passthrough:\n%s", followupSteer)
	}

	// 4. File paths, URLs, unknown slash commands, and non-human actors must NOT inject `<SKILL>`.
	noSkill := formatExplicitSlashSkillsInHome("Check /tmp/foo/bar and /research/child-rehab/ and /does-not-exist", fakeHome)
	if noSkill != "" {
		t.Fatalf("expected zero skill injection for paths/unknown tokens, got:\n%s", noSkill)
	}
	peerMail := BuildSteerPrompt(Request{
		Run: store.Run{
			ID:    "run_w1",
			Depth: 1,
			Mode:  store.RunModeSwarm,
			Turns: []store.RunTurn{{Seq: 2, CreatedBy: "mailbox", Prompt: "peer said /cf-page"}},
		},
		Meter: store.Meter{ProjectName: "demo", RunID: "run_w1"},
	})
	if strings.Contains(peerMail, "<SKILL>") {
		t.Fatalf("mailbox actor must not inject <SKILL>:\n%s", peerMail)
	}
}
