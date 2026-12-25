package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/exposir/agent-ensemble/internal/store"
)

func TestParseClaudeStreamJSONAndResumeArgs(t *testing.T) {
	raw := strings.Join([]string{
		`{"type":"system","subtype":"init","session_id":"sess-001"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"working"}]}}`,
		`{"type":"result","subtype":"success","result":"final answer","total_cost_usd":0.25,"usage":{"input_tokens":120,"output_tokens":30},"session_id":"sess-001"}`,
	}, "\n")
	text, cost, inTok, outTok, sid, ok := ParseClaudeStreamJSON(raw)
	if !ok || text != "final answer" || cost != 0.25 || inTok != 120 || outTok != 30 || sid != "sess-001" {
		t.Fatalf("stream parse = %q cost=%v in=%d out=%d sid=%q ok=%v", text, cost, inTok, outTok, sid, ok)
	}
	if _, _, _, _, _, ok := ParseClaudeStreamJSON("plain text fallback"); ok {
		t.Fatal("plain text must not be treated as stream-json")
	}
	if got := claudeResumeArgs("sess-001", true); strings.Join(got, " ") != "--resume sess-001" {
		t.Fatalf("resume args = %v", got)
	}
	if got := claudeResumeArgs("", true); strings.Join(got, " ") != "--continue" {
		t.Fatalf("fallback steer args = %v", got)
	}
	if got := claudeResumeArgs("", false); len(got) != 0 {
		t.Fatalf("first-turn args should be empty, got %v", got)
	}
}

func TestClaudeRunnerResumeUsesSessionIDAndFallbackContinue(t *testing.T) {
	home := t.TempDir()
	workDir := t.TempDir()
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	script := filepath.Join(t.TempDir(), "fake-claude.sh")
	body := `#!/bin/sh
printf '%s\n' "$@" > "$ARGS_FILE"
cat >/dev/null
printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess-123"}'
printf '%s\n' '{"type":"result","subtype":"success","result":"stream ok","total_cost_usd":0.02,"usage":{"input_tokens":11,"output_tokens":7},"session_id":"sess-123"}'
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARGS_FILE", argsFile)
	r := &ClaudeRunner{Bin: script}
	req := Request{
		HomeDir: home,
		Project: store.Project{Name: "p", Path: workDir},
		Run:     store.Run{ID: "run_claude_1", Depth: 0, Mode: store.RunModeSolo, Goal: "first turn"},
		WorkDir: workDir,
		Meter:   store.Meter{ProjectName: "p", RunID: "run_claude_1"},
	}
	resp, err := r.Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Output != "stream ok" || resp.SessionID != "sess-123" || resp.CostUSD != 0.02 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	readArgs := func() string {
		t.Helper()
		b, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	firstArgs := readArgs()
	if !strings.Contains(firstArgs, "stream-json") || strings.Contains(firstArgs, "--continue") || strings.Contains(firstArgs, "--resume") {
		t.Fatalf("first-turn args unexpected:\n%s", firstArgs)
	}

	steerReq := req
	steerReq.Run.ClaudeSessionID = "sess-123"
	steerReq.Run.Turns = []store.RunTurn{{Seq: 1, Prompt: "first"}, {Seq: 2, Prompt: "second"}}
	if _, err := r.Run(context.Background(), steerReq); err != nil {
		t.Fatal(err)
	}
	resumeArgs := readArgs()
	if !strings.Contains(resumeArgs, "--resume\nsess-123\n") || strings.Contains(resumeArgs, "--continue") {
		t.Fatalf("expected --resume sess-123 args, got:\n%s", resumeArgs)
	}

	fallbackReq := steerReq
	fallbackReq.Run.ClaudeSessionID = ""
	if _, err := r.Run(context.Background(), fallbackReq); err != nil {
		t.Fatal(err)
	}
	fallbackArgs := readArgs()
	if !strings.Contains(fallbackArgs, "--continue") || strings.Contains(fallbackArgs, "--resume") {
		t.Fatalf("expected conservative --continue fallback, got:\n%s", fallbackArgs)
	}
}
