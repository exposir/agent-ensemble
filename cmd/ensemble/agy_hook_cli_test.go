package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func runDelegateHookWithInput(t *testing.T, homeDir string, args []string, stdin string) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if stdin != "" {
		if _, err := w.WriteString(stdin); err != nil {
			t.Fatal(err)
		}
	}
	_ = w.Close()
	oldStdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = oldStdin; _ = r.Close() }()
	return captureStdout(t, func() { runDelegateHook(homeDir, args) })
}

func parseAgyDecision(t *testing.T, raw string) (decision, reason string, keys map[string]any) {
	t.Helper()
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &keys); err != nil {
		t.Fatalf("invalid agy hook output %q: %v", raw, err)
	}
	decision, _ = keys["decision"].(string)
	reason, _ = keys["reason"].(string)
	return decision, reason, keys
}

func TestDelegateHookCLIAgySessionStartInjection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ENSEMBLE_DELEGATE_MODE", "1")
	t.Setenv("ENSEMBLE_DELEGATE_SYSTEM_PROMPT", "delegate prompt")
	t.Setenv("ENSEMBLE_WORKER_SYSTEM_PROMPT", "")

	out := runDelegateHookWithInput(t, home, []string{"--format", "agy", "--event", "session-start"}, "")
	var parsed struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &parsed); err != nil {
		t.Fatalf("invalid session-start output %q: %v", out, err)
	}
	if len(parsed.InjectSteps) != 1 || parsed.InjectSteps[0].SystemMessage.SystemMessage != "delegate prompt" {
		t.Fatalf("delegate session-start injection = %q", out)
	}

	// Worker mode injects the worker autonomy prompt instead.
	t.Setenv("ENSEMBLE_DELEGATE_MODE", "")
	t.Setenv("ENSEMBLE_WORKER_SYSTEM_PROMPT", "worker prompt")
	out = runDelegateHookWithInput(t, home, []string{"--format=agy", "--event=session-start"}, "")
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &parsed); err != nil {
		t.Fatalf("invalid worker session-start output %q: %v", out, err)
	}
	if len(parsed.InjectSteps) != 1 || parsed.InjectSteps[0].SystemMessage.SystemMessage != "worker prompt" {
		t.Fatalf("worker session-start injection = %q", out)
	}

	// No prompt -> empty object.
	t.Setenv("ENSEMBLE_WORKER_SYSTEM_PROMPT", "")
	if got := strings.TrimSpace(runDelegateHookWithInput(t, home, []string{"--format", "agy", "--event", "session-start"}, "")); got != "{}" {
		t.Fatalf("empty session-start injection = %q, want {}", got)
	}
}

func TestDelegateHookCLIAgyPreToolDelegateMode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ENSEMBLE_DELEGATE_MODE", "1")
	t.Setenv("ENSEMBLE_HOOK_ROLE", "")
	t.Setenv("ENSEMBLE_SWARM_GATEWAY_MODE", "")

	allowRaw := `{"hookEventName":"PreToolUse","toolCall":{"id":"t1","name":"run_command","args":{"CommandLine":"ensemble task add -q \"Audit\""}}}`
	out := runDelegateHookWithInput(t, home, []string{"--format", "agy", "--event", "pre-tool"}, allowRaw)
	if got := strings.TrimSpace(out); got != `{"decision":"allow"}` {
		t.Fatalf("delegate allow = %q, want strict allow protojson", got)
	}

	denyRaw := `{"hookEventName":"PreToolUse","toolCall":{"id":"t2","name":"run_command","args":{"CommandLine":"ls -la"}}}`
	decision, reason, keys := parseAgyDecision(t, runDelegateHookWithInput(t, home, []string{"--format", "agy"}, denyRaw))
	if decision != "deny" || reason == "" {
		t.Fatalf("delegate deny = decision:%q reason:%q", decision, reason)
	}
	if len(keys) != 2 {
		t.Fatalf("deny payload must only contain decision+reason, got %v", keys)
	}

	readState := `{"toolCall":{"name":"read_file","args":{"Path":"STATE.md"}}}`
	if decision, _, _ := parseAgyDecision(t, runDelegateHookWithInput(t, home, []string{"--format", "agy", "--event", "pre-tool"}, readState)); decision != "allow" {
		t.Fatalf("read STATE.md must allow, got %q", decision)
	}
	writeTool := `{"toolCall":{"name":"write_to_file","args":{"Path":"x.go"}}}`
	if decision, _, _ := parseAgyDecision(t, runDelegateHookWithInput(t, home, []string{"--format", "agy", "--event", "pre-tool"}, writeTool)); decision != "deny" {
		t.Fatalf("write_to_file must deny, got %q", decision)
	}
	if decision, _, _ := parseAgyDecision(t, runDelegateHookWithInput(t, home, []string{"--format", "agy", "--event", "pre-tool"}, "{")); decision != "deny" {
		t.Fatalf("malformed agy input must fail closed, got %q", decision)
	}
}

func TestDelegateHookCLIAgyPreToolNoopOutsideDelegateMode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ENSEMBLE_DELEGATE_MODE", "")
	t.Setenv("ENSEMBLE_HOOK_ROLE", "swarm-gateway")
	t.Setenv("ENSEMBLE_SWARM_GATEWAY_MODE", "observe")
	raw := `{"toolCall":{"name":"write_to_file","args":{"Path":"x.go"}}}`
	if got := strings.TrimSpace(runDelegateHookWithInput(t, home, []string{"--format", "agy", "--event", "pre-tool"}, raw)); got != "{}" {
		t.Fatalf("non-delegate agy hook must no-op allow with {}, got %q", got)
	}
}

func TestDelegateHookCLIAgyPreToolSwarmGatewayPhases(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ENSEMBLE_DELEGATE_MODE", "1")
	t.Setenv("ENSEMBLE_HOOK_ROLE", "swarm-gateway")

	check := func(phase, raw, want string) {
		t.Helper()
		t.Setenv("ENSEMBLE_SWARM_GATEWAY_MODE", phase)
		decision, _, _ := parseAgyDecision(t, runDelegateHookWithInput(t, home, []string{"--format", "agy", "--event", "pre-tool"}, raw))
		if decision != want {
			t.Fatalf("phase %s input %s = %s, want %s", phase, raw, decision, want)
		}
	}
	check("launch", `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble swarm-launch --workers 2 --task \"Audit\""}}}`, "allow")
	check("observe", `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble board --run run_root --limit 3"}}}`, "allow")
	check("observe", `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble msg inbox"}}}`, "deny")
	check("observe", `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble msg inbox --ack=false"}}}`, "allow")
	check("settled", `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble swarm-post \"Check edge case\""}}}`, "allow")
	check("settled", `{"toolCall":{"name":"read_file","args":{"Path":"/Users/expo/.gemini/config/skills/cf-page/SKILL.md"}}}`, "allow")
	check("settled", `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble approve --category external_write --title deploy --context cf-page --exec \"echo ok\" --dir /tmp --wait"}}}`, "allow")
	check("settled", `{"toolCall":{"name":"run_command","args":{"CommandLine":"git push origin main"}}}`, "deny")
	check("observe", `{"toolCall":{"name":"write_to_file","args":{}}}`, "deny")

	// Missing phase with swarm-gateway role must fail closed.
	t.Setenv("ENSEMBLE_SWARM_GATEWAY_MODE", "")
	decision, _, _ := parseAgyDecision(t, runDelegateHookWithInput(t, home, []string{"--format", "agy", "--event", "pre-tool"},
		`{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble board --run run_root"}}}`))
	if decision != "deny" {
		t.Fatalf("swarm-gateway with empty phase must fail closed, got %q", decision)
	}
}

func TestDelegateHookMainPassesFlagsThroughHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ENSEMBLE_DELEGATE_MODE", "1")
	t.Setenv("ENSEMBLE_DELEGATE_SYSTEM_PROMPT", "delegate prompt")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	oldStdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = oldStdin; _ = r.Close() }()
	out := captureStdout(t, func() {
		runMain([]string{"--home", home, "_delegate-hook", "--format", "agy", "--event", "session-start"})
	})
	if !strings.Contains(out, `"delegate prompt"`) {
		t.Fatalf("runMain did not forward hook flags with --home: %q", out)
	}
}
