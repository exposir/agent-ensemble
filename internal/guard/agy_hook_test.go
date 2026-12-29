package guard

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTranslateAgyPreToolUse(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantOK   bool
		wantTool string
		wantKey  string
		wantVal  string
	}{
		{
			name:     "run_command CommandLine maps to Bash",
			raw:      `{"hookEventName":"PreToolUse","toolCall":{"id":"t1","name":"run_command","args":{"CommandLine":"ensemble peers"}}}`,
			wantOK:   true,
			wantTool: "Bash",
			wantKey:  "command",
			wantVal:  "ensemble peers",
		},
		{
			name:     "run_command lowercase command fallback",
			raw:      `{"toolCall":{"name":"run_command","args":{"command":"ensemble task list"}}}`,
			wantOK:   true,
			wantTool: "Bash",
			wantKey:  "command",
			wantVal:  "ensemble task list",
		},
		{
			name:     "read_file Path maps to Read",
			raw:      `{"toolCall":{"name":"read_file","args":{"Path":"STATE.md"}}}`,
			wantOK:   true,
			wantTool: "Read",
			wantKey:  "file_path",
			wantVal:  "STATE.md",
		},
		{
			name:     "view_file AbsolutePath maps to Read",
			raw:      `{"toolCall":{"name":"view_file","args":{"AbsolutePath":"/tmp/x/main.go"}}}`,
			wantOK:   true,
			wantTool: "Read",
			wantKey:  "file_path",
			wantVal:  "/tmp/x/main.go",
		},
		{
			name:     "read_file file_path fallback",
			raw:      `{"toolCall":{"name":"read_file","args":{"file_path":"/tmp/attachments/a.png"}}}`,
			wantOK:   true,
			wantTool: "Read",
			wantKey:  "file_path",
			wantVal:  "/tmp/attachments/a.png",
		},
		{
			name:     "other tool keeps raw name",
			raw:      `{"toolCall":{"name":"write_to_file","args":{"Path":"x.go","Content":"package main"}}}`,
			wantOK:   true,
			wantTool: "write_to_file",
			wantKey:  "Path",
			wantVal:  "x.go",
		},
		{
			name:   "invalid json fails closed",
			raw:    `{"toolCall":`,
			wantOK: false,
		},
	}
	for _, tc := range cases {
		got, ok := TranslateAgyPreToolUse([]byte(tc.raw))
		if ok != tc.wantOK {
			t.Fatalf("%s: ok = %v, want %v", tc.name, ok, tc.wantOK)
		}
		if !tc.wantOK {
			continue
		}
		if got.ToolName != tc.wantTool {
			t.Fatalf("%s: ToolName = %q, want %q", tc.name, got.ToolName, tc.wantTool)
		}
		if tc.wantKey != "" {
			if v, _ := got.ToolInput[tc.wantKey].(string); v != tc.wantVal {
				t.Fatalf("%s: ToolInput[%q] = %q, want %q", tc.name, tc.wantKey, v, tc.wantVal)
			}
		}
	}
}

func TestAgyPreToolUsesClaudeDelegateBoundaries(t *testing.T) {
	home := t.TempDir()
	allowRaw := `{"hookEventName":"PreToolUse","toolCall":{"name":"run_command","args":{"CommandLine":"ensemble task add -q \"Audit\""}}}`
	allowInput, ok := TranslateAgyPreToolUse([]byte(allowRaw))
	if !ok {
		t.Fatal("expected valid agy input")
	}
	if d := EvaluateDelegateHook(allowInput, home); !d.Allow {
		t.Fatalf("expected ensemble orchestration command allowed, got %+v", d)
	}
	approveExecRaw := `{"hookEventName":"PreToolUse","toolCall":{"name":"run_command","args":{"CommandLine":"ensemble approve --category external_write --title \"Push release\" --exec \"git push origin HEAD\" --dir \"/tmp/work\""}}}`
	approveExecInput, ok := TranslateAgyPreToolUse([]byte(approveExecRaw))
	if !ok {
		t.Fatal("expected valid agy approve exec input")
	}
	if d := EvaluateDelegateHook(approveExecInput, home); !d.Allow {
		t.Fatalf("expected lead approve --exec/--dir allowed, got %+v", d)
	}

	denyCases := []string{
		`{"toolCall":{"name":"run_command","args":{"CommandLine":"ls -la"}}}`,
		`{"toolCall":{"name":"read_file","args":{"Path":"/tmp/repo/main.go"}}}`,
		`{"toolCall":{"name":"write_to_file","args":{"Path":"x.go"}}}`,
		`{"toolCall":{"name":"replace_file_content","args":{}}}`,
		`{"toolCall":{"name":"grep_search","args":{"Query":"secret"}}}`,
		`{"toolCall":{"name":"invoke_subagent","args":{}}}`,
		`{"toolCall":{"name":"call_mcp_tool","args":{}}}`,
		`{"toolCall":{}}`,
	}
	for _, raw := range denyCases {
		input, ok := TranslateAgyPreToolUse([]byte(raw))
		if !ok {
			t.Fatalf("expected valid json for %s", raw)
		}
		if d := EvaluateDelegateHook(input, home); d.Allow {
			t.Fatalf("expected agy tool %q denied in delegate mode", raw)
		}
	}
}

func TestAgyPreToolUsesSwarmGatewayThreeStateBoundaries(t *testing.T) {
	home := t.TempDir()
	eval := func(phase, raw string) DelegateHookDecision {
		t.Helper()
		input, ok := TranslateAgyPreToolUse([]byte(raw))
		if !ok {
			t.Fatalf("invalid agy hook json: %s", raw)
		}
		return EvaluateSwarmGatewayHook(input, home, phase)
	}

	launchOK := `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble swarm-launch --workers 3 --task \"Audit\""}}}`
	if d := eval("launch", launchOK); !d.Allow {
		t.Fatalf("launch swarm-launch must allow, got %+v", d)
	}
	if d := eval("observe", launchOK); d.Allow {
		t.Fatalf("observe swarm-launch must deny, got %+v", d)
	}
	observeApprove := `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble approve --title \"Push release\" --exec \"git push origin HEAD\" --dir \"/tmp/work\""}}}`
	for _, phase := range []string{"launch", "observe", "settled"} {
		if d := eval(phase, observeApprove); !d.Allow {
			t.Fatalf("phase %s approve --exec/--dir must allow, got %+v", phase, d)
		}
	}
	if d := eval("observe", `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble approve --title x --unknown flag"}}}`); d.Allow {
		t.Fatalf("approve with unlisted flag must deny, got %+v", d)
	}
	if d := eval("observe", `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble approve --title x --exec \"$(cat /etc/passwd)\""}}}`); d.Allow {
		t.Fatalf("approve with command substitution must deny, got %+v", d)
	}
	observeRead := `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble board --run run_root --limit 5"}}}`
	if d := eval("observe", observeRead); !d.Allow {
		t.Fatalf("observe read-only board must allow, got %+v", d)
	}
	observeInboxAck := `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble msg inbox"}}}`
	if d := eval("observe", observeInboxAck); d.Allow {
		t.Fatalf("observe bare msg inbox must deny, got %+v", d)
	}
	observeInboxNoAck := `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble msg inbox --ack=false"}}}`
	if d := eval("observe", observeInboxNoAck); !d.Allow {
		t.Fatalf("observe msg inbox --ack=false must allow, got %+v", d)
	}
	settledPost := `{"toolCall":{"name":"run_command","args":{"CommandLine":"ensemble swarm-post \"Check edge case\""}}}`
	if d := eval("settled", settledPost); !d.Allow {
		t.Fatalf("settled swarm-post must allow, got %+v", d)
	}
	if d := eval("launch", settledPost); d.Allow {
		t.Fatalf("launch swarm-post must deny, got %+v", d)
	}
	if d := eval("observe", `{"toolCall":{"name":"write_to_file","args":{}}}`); d.Allow {
		t.Fatalf("write_to_file must always deny in swarm gateway")
	}
	if d := eval("settled", `{"toolCall":{"name":"read_file","args":{"Path":"/Users/expo/.gemini/config/skills/no-black/SKILL.md"}}}`); !d.Allow {
		t.Fatalf("agy read_file on global SKILL.md must allow in swarm gateway, got %+v", d)
	}
	if d := eval("settled", `{"toolCall":{"name":"read_file","args":{"Path":"/Users/expo/.gemini/config/skills/../../secret.go"}}}`); d.Allow {
		t.Fatalf("agy read_file path traversal must deny, got %+v", d)
	}
	if d := eval("bogus", observeRead); d.Allow {
		t.Fatalf("invalid phase must fail closed")
	}
}

func TestFormatAgyPreToolDecisionAndSessionStartInjection(t *testing.T) {
	allow := string(FormatAgyPreToolDecision(DelegateHookDecision{Allow: true, Reason: "ok"}))
	if allow != `{"decision":"allow"}` {
		t.Fatalf("allow decision = %q, want strict protojson", allow)
	}
	deny := string(FormatAgyPreToolDecision(DelegateHookDecision{Allow: false, Reason: "nope"}))
	var denyMap map[string]any
	if err := json.Unmarshal([]byte(deny), &denyMap); err != nil {
		t.Fatalf("deny decision invalid json %q: %v", deny, err)
	}
	if len(denyMap) != 2 || denyMap["decision"] != "deny" || denyMap["reason"] != "nope" {
		t.Fatalf("deny decision = %q, want decision+reason only", deny)
	}

	if got := string(FormatAgySessionStartInjection("  ")); got != `{}` {
		t.Fatalf("empty injection = %q, want {}", got)
	}
	raw := FormatAgySessionStartInjection("delegate prompt")
	var parsed struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("session start injection invalid json %q: %v", string(raw), err)
	}
	if len(parsed.InjectSteps) != 1 || parsed.InjectSteps[0].SystemMessage.SystemMessage != "delegate prompt" {
		t.Fatalf("session start injection = %s", string(raw))
	}
	if strings.Contains(string(raw), "metadata") || strings.Contains(string(raw), "userMessage") {
		t.Fatalf("unexpected keys in session start injection: %s", string(raw))
	}
}

func TestStrippedEnvKeysCoversHookRole(t *testing.T) {
	found := false
	for _, k := range StrippedEnvKeys {
		if k == "ENSEMBLE_HOOK_ROLE" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("ENSEMBLE_HOOK_ROLE must be in StrippedEnvKeys")
	}
	env := FilterWorkerEnv([]string{"ENSEMBLE_HOOK_ROLE=delegate-lead", "KEEP=1"}, map[string]string{})
	m := testEnvMap(env)
	if _, exists := m["ENSEMBLE_HOOK_ROLE"]; exists {
		t.Fatalf("ENSEMBLE_HOOK_ROLE must be stripped from child env, got %q", m["ENSEMBLE_HOOK_ROLE"])
	}
	if m["KEEP"] != "1" {
		t.Fatalf("non-sensitive env must survive, got %v", m)
	}
}
