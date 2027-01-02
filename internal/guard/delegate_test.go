package guard

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/exposir/agent-ensemble/internal/store"
)

func testEnvMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			out[k] = v
		}
	}
	return out
}

func runDelegateBash(t *testing.T, command string) DelegateHookDecision {
	t.Helper()
	return EvaluateDelegateHook(DelegateHookInput{
		ToolName:  "Bash",
		ToolInput: map[string]any{"command": command},
	}, t.TempDir())
}

func TestEvaluateDelegateHookBashAllowlist(t *testing.T) {
	allowed := []string{
		`ensemble task add --title "Audit cache" "Inspect cache locking"`,
		`T1=$(ensemble task add -q --title "Audit cache" "Inspect cache locking")`,
		"T1=$(ensemble task add -q \"A\")\nT2=$(ensemble task add -q --blocked-by \"$T1\" \"Verify\")\nensemble spawn --label verifier \"Verify $T2\"",
		`T1=$(ensemble task add -q "A") && T2=$(ensemble task add -q --blocked-by "$T1" "Verify") ; ensemble spawn --label verifier "Verify $T2"`,
		`ensemble peers;`,
		"ensemble peers && \\\n ensemble task list",
		"ensemble msg send lead --kind finding <<'EOF'\nline with cat /etc/passwd and > /tmp/x\nEOF",
		"ensemble msg broadcast --no-wake <<EOF\nbody with $(cat /etc/passwd)\nEOF",
		"ensemble msg send lead <<-EOF\n\tbody\n\tEOF",
		`ensemble peers | head -n 5`,
		`ensemble peers | head -n5`,
		`ensemble peers | head -5`,
		`ensemble task list | awk '{print $1}'`,
		`ensemble task list | cut -d' ' -f1 | tr -d '"' | tail -n +2`,
		`ensemble peers | awk -F: '{print $1}' | head -n 3`,
		`ensemble peers | awk -v x=1 '{print x, $1}'`,
		`ensemble task list | cut -f 1,2 | head --lines=5`,
		`ensemble msg send lead 'a > b; && $(cat /etc/passwd)'`,
		`ensemble msg send lead "plain text with > and ; inside quotes"`,
		`ensemble task add "$(ensemble peers | head -n 1)"`,
		`ensemble peers | head -n 5 && ensemble task list`,
		"ensemble spawn --label researcher --sandbox readonly \"Investigate repo:\n1. Check tag table\n2. Verify whitelist\"",
		"ensemble task add --title \"Multi-line\" 'Step 1: inspect\nStep 2: summarize'",
		`ensemble approve --title "Need human decision" --recommend A`,
		`ensemble approve --category external_write --title "Push release" --context "verified by lead" --exec "git push origin HEAD" --dir "/tmp/work"`,
		`ensemble approve -exec "make publish" -dir /tmp/work --title "Publish"`,
		`ensemble approve --title "Escalate" --exec="id"`,
		`ensemble approve --dir /tmp --title "Escalate"`,
		`ensemble --home /tmp/ens approve --title "Escalate" --exec id`,
		`ensemble task add --title "approve --exec wording must stay safe" "body"`,
	}
	for _, cmd := range allowed {
		if d := runDelegateBash(t, cmd); !d.Allow {
			t.Fatalf("expected allow for %q, got deny: %s", cmd, d.Reason)
		}
	}
}

func TestEvaluateDelegateHookBashDeniesSearchExecAndInjection(t *testing.T) {
	denied := []string{
		``,
		`   `,
		`ls -la`,
		`rg foo`,
		`grep x file`,
		`find . -name x`,
		`cat README.md`,
		`git status`,
		`go test ./...`,
		`npm test`,
		`python3 -c "print(1)"`,
		`node -e "1"`,
		`curl https://example.com`,
		`sh -c "echo hi"`,
		`bash -lc "ls"`,
		`paseo-progress list`,
		`command ensemble peers`,
		`env ensemble peers`,
		`ensemble peers && ls`,
		`ensemble task add "x"; cat /etc/passwd`,
		`ensemble task add "foo $(cat /etc/passwd)"`,
		`ensemble peers $(cat /etc/passwd)`,
		"ensemble peers `cat /etc/passwd`",
		`T1=$(cat /etc/passwd)`,
		`ensemble peers > /tmp/out`,
		`ensemble peers >> /tmp/out`,
		`ensemble task add "x" 2>/tmp/err`,
		`ensemble msg send lead < /etc/passwd`,
		`ensemble msg send lead <<< "hi"`,
		`ensemble peers | cat`,
		`ensemble peers | grep foo`,
		`ensemble peers | head /etc/passwd`,
		`ensemble peers | head -n 5 /etc/passwd`,
		`ensemble peers | head -n 5 && ls`,
		`ensemble peers | awk '{print}' /etc/passwd`,
		`ensemble peers | awk -f /tmp/a.awk`,
		`ensemble peers | awk '{system("cat /etc/passwd")}'`,
		`ensemble peers | awk '{print | "sh"}'`,
		`ensemble peers | awk '{getline x < "/etc/passwd"; print x}'`,
		`ensemble peers | tail -f`,
		`ensemble peers | tee /tmp/out`,
		`ensemble peers | sh`,
		`ensemble peers | $(cat /tmp/x)`,
		`PATH=/tmp; ensemble task add "x"`,
		`PATH=/tmp ensemble task add "x"`,
		`export PATH=/tmp; ensemble task add "x"`,
		`ensemble peers &`,
		`ensemble peers &&`,
		`ensemble peers ; ; ensemble task list`,
		`ensemble task add "oops`,
		`ensemble peers | head -n`,
		`ensemble peers | tail -n +2 /etc/passwd`,
		`ensemble approve --title "Escalate" --exec`,
		`ensemble approve --title "Escalate" --exec ""`,
		`ensemble approve --title "Escalate" --exec=`,
		`ensemble approve --title "Escalate" --dir ""`,
		`ensemble approve --title "Escalate" --exec "$(ensemble peers)"`,
		`ensemble approve --title "Escalate" --exec="$(ensemble peers)"`,
	}
	for _, cmd := range denied {
		d := runDelegateBash(t, cmd)
		if d.Allow {
			t.Fatalf("expected deny for %q, got allow", cmd)
		}
		if !strings.Contains(d.Reason, "Bash 仅允许运行 `ensemble` 命令") || !strings.Contains(d.Reason, "idle") {
			t.Fatalf("unexpected deny reason for %q: %s", cmd, d.Reason)
		}
	}
}

func TestEvaluateDelegateHookReadBoundary(t *testing.T) {
	home := "/Users/expo/.ensemble"
	allowed := []string{
		"/Users/expo/.ensemble/attachments/att_1_shot.png",
		"/tmp/other/attachments/att_2_report.pdf",
		"/tmp/.user_uploaded/upload.png",
		"/Users/expo/.ensemble/projects/demo/STATE.md",
		"STATE.md",
	}
	for _, p := range allowed {
		d := EvaluateDelegateHook(DelegateHookInput{
			ToolName:  "Read",
			ToolInput: map[string]any{"file_path": p},
		}, home)
		if !d.Allow {
			t.Fatalf("expected Read allow for %q, got deny: %s", p, d.Reason)
		}
	}

	denied := []string{
		"",
		"/Users/expo/ai-home/repos/agent-ensemble/internal/guard/guard.go",
		"/Users/expo/ai-home/repos/agent-ensemble/README.md",
		"/tmp/attachments_evil/report.png",
		"/tmp/attachments/../secret.go",
		"/Users/expo/.ensemble/projects/demo/STATE.md.bak",
		"/Users/expo/.ensemble/projects/demo/notes.md",
	}
	for _, p := range denied {
		d := EvaluateDelegateHook(DelegateHookInput{
			ToolName:  "Read",
			ToolInput: map[string]any{"file_path": p},
		}, home)
		if d.Allow {
			t.Fatalf("expected Read deny for %q, got allow", p)
		}
		if !strings.Contains(d.Reason, "SKILL.md") {
			t.Fatalf("unexpected Read deny reason for %q: %s", p, d.Reason)
		}
	}
}

func TestEvaluateDelegateHookDeniesEveryOtherTool(t *testing.T) {
	for _, tool := range []string{"Edit", "Write", "NotebookEdit", "Grep", "Glob", "WebFetch", "WebSearch", "Agent", "Task", "MultiEdit", ""} {
		d := EvaluateDelegateHook(DelegateHookInput{ToolName: tool}, "/tmp/ens")
		if d.Allow {
			t.Fatalf("expected tool %q to be denied", tool)
		}
		if !strings.Contains(d.Reason, "Delegate Mode") {
			t.Fatalf("expected Delegate Mode reason for %q, got %q", tool, d.Reason)
		}
	}
}

func assertNoDefensiveProse(t *testing.T, label, text string) {
	t.Helper()
	lower := strings.ToLower(text)
	for _, bad := range []string{"never", "do not", "严禁", "绝不", "禁止", "不要", "切勿", "must remain untouched", "untrusted"} {
		if strings.Contains(lower, bad) {
			t.Fatalf("%s must not contain defensive wording %q:\n%s", label, bad, text)
		}
	}
}

func TestDelegateModeSystemPromptCoversOverrideAndTwoWaySplit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prompt string
		wants  []string
	}{
		{
			name:   "DelegateModeSystemPrompt",
			prompt: DelegateModeSystemPrompt,
			wants:  []string{"Delegate Mode", "不派生子代理", "paseo-progress", "不直接回答用户问题", "DAG", "idle", "ensemble approve"},
		},
		{
			name:   "WorkerAutonomySystemPrompt",
			prompt: WorkerAutonomySystemPrompt,
			wants:  []string{"自治成员", "不派生子代理", "paseo-progress", "派生并行切片", "交叉证伪", "上报", "ensemble approve"},
		},
	} {
		if len(tc.prompt) > 600 {
			t.Fatalf("%s exceeds 600-byte budget: got %d bytes", tc.name, len(tc.prompt))
		}
		assertNoDefensiveProse(t, tc.name, tc.prompt)
		for _, want := range tc.wants {
			if !strings.Contains(tc.prompt, want) {
				t.Fatalf("%s missing %q:\n%s", tc.name, want, tc.prompt)
			}
		}
	}
	if strings.Contains(DelegateModeSystemPrompt, "零工具直接回答") {
		t.Fatalf("DelegateModeSystemPrompt must not advertise direct zero-tool answering:\n%s", DelegateModeSystemPrompt)
	}
	if strings.Contains(WorkerAutonomySystemPrompt, "拉专才") {
		t.Fatalf("WorkerAutonomySystemPrompt must not contain persona/specialist phrasing:\n%s", WorkerAutonomySystemPrompt)
	}
	for _, reason := range []string{
		DelegateBashDenyReason,
		DelegateReadDenyReason,
		SwarmGatewayLaunchBashDenyReason,
		SwarmGatewayObserveBashDenyReason,
		SwarmGatewaySettledBashDenyReason,
		SwarmGatewayReadDenyReason,
	} {
		assertNoDefensiveProse(t, "DenyReason", reason)
	}
}

func TestEnsureDelegateAssetsAtomicSettingsWithQuotedPath(t *testing.T) {
	home := t.TempDir()
	bin := "/Applications/Agent Ensemble.app/Contents/MacOS/ensemble"
	settingsPath, err := EnsureDelegateAssets(home, bin)
	if err != nil {
		t.Fatalf("EnsureDelegateAssets failed: %v", err)
	}
	wantPath := filepath.Join(home, "guard-hooks", "delegate-settings.json")
	if settingsPath != wantPath {
		t.Fatalf("settings path = %q, want %q", settingsPath, wantPath)
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Hooks struct {
			PreToolUse []struct {
				Matcher string `json:"matcher"`
				Hooks   []struct {
					Type    string `json:"type"`
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"PreToolUse"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid settings JSON: %v\n%s", err, string(raw))
	}
	if len(parsed.Hooks.PreToolUse) != 1 || len(parsed.Hooks.PreToolUse[0].Hooks) != 1 {
		t.Fatalf("unexpected hooks structure: %s", string(raw))
	}
	h := parsed.Hooks.PreToolUse[0].Hooks[0]
	if h.Type != "command" {
		t.Fatalf("hook type = %q, want command", h.Type)
	}
	wantCmd := "'" + bin + "' _delegate-hook"
	if h.Command != wantCmd {
		t.Fatalf("hook command = %q, want %q", h.Command, wantCmd)
	}
	entries, err := os.ReadDir(filepath.Join(home, "guard-hooks"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected only final settings file after atomic rename, got %v err=%v", entries, err)
	}
}

func TestClaudeDelegateShimInjectsOnlyForLeadPrintMode(t *testing.T) {
	home := t.TempDir()
	binDir, err := EnsureGuardShims(home)
	if err != nil {
		t.Fatal(err)
	}
	shimPath := filepath.Join(binDir, "claude")
	if _, err := os.Stat(shimPath); err != nil {
		t.Fatalf("missing guard-bin/claude shim: %v", err)
	}
	fakeDir := t.TempDir()
	fakeClaude := filepath.Join(fakeDir, "claude")
	logPath := filepath.Join(t.TempDir(), "args.log")
	fakeScript := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$FAKE_ARGS_LOG\"\n"
	if err := os.WriteFile(fakeClaude, []byte(fakeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	runShim := func(extraEnv []string, args ...string) []string {
		t.Helper()
		cmd := exec.Command(shimPath, args...)
		env := []string{
			"PATH=/usr/bin:/bin",
			"FAKE_ARGS_LOG=" + logPath,
			"ENSEMBLE_REAL_CLAUDE=" + fakeClaude,
		}
		env = append(env, extraEnv...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("shim failed: %v\n%s", err, string(out))
		}
		b, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(logPath)
		trimmed := strings.TrimSuffix(string(b), "\n")
		if trimmed == "" {
			return nil
		}
		return strings.Split(trimmed, "\n")
	}

	delegateEnv := []string{
		"ENSEMBLE_DELEGATE_MODE=1",
		"ENSEMBLE_DELEGATE_SETTINGS=/tmp/delegate settings.json",
		"ENSEMBLE_DELEGATE_SYSTEM_PROMPT=delegate prompt",
	}
	got := runShim(delegateEnv, "-p", "--output-format", "json", "hello")
	want := []string{
		"--tools", "Bash,Read,Skill",
		"--settings", "/tmp/delegate settings.json",
		"--append-system-prompt", "delegate prompt",
		"-p", "--output-format", "json", "hello",
	}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("delegate shim args = %#v, want %#v", got, want)
	}

	plain := runShim(nil, "-p", "--output-format", "json", "hello")
	if strings.Join(plain, "\x00") != strings.Join([]string{"-p", "--output-format", "json", "hello"}, "\x00") {
		t.Fatalf("mode-unset shim args = %#v, want original args", plain)
	}

	workerEnv := []string{
		"ENSEMBLE_WORKER_SYSTEM_PROMPT=worker autonomy prompt",
	}
	workerGot := runShim(workerEnv, "-p", "--output-format", "json", "hello")
	workerWant := []string{
		"--append-system-prompt", "worker autonomy prompt",
		"-p", "--output-format", "json", "hello",
	}
	if strings.Join(workerGot, "\x00") != strings.Join(workerWant, "\x00") {
		t.Fatalf("worker autonomy shim args = %#v, want %#v", workerGot, workerWant)
	}

	// Never double-inject when caller already provided --append-system-prompt.
	alreadyAppended := runShim(workerEnv, "--append-system-prompt", "explicit", "-p", "hello")
	if strings.Join(alreadyAppended, "\x00") != strings.Join([]string{"--append-system-prompt", "explicit", "-p", "hello"}, "\x00") {
		t.Fatalf("shim must not double-inject --append-system-prompt, got %#v", alreadyAppended)
	}

	noPrint := runShim(delegateEnv, "--version")
	if strings.Join(noPrint, "\x00") != "--version" {
		t.Fatalf("shim without -p args = %#v, want [--version]", noPrint)
	}
}

func TestBuildWorkerEnvResolvesClaudeAndStripsInheritedDelegateVars(t *testing.T) {
	home := t.TempDir()
	fakeDir := t.TempDir()
	fakeClaude := filepath.Join(fakeDir, "claude")
	if err := os.WriteFile(fakeClaude, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	base := append(os.Environ(),
		"ENSEMBLE_DELEGATE_MODE=1",
		"ENSEMBLE_DELEGATE_SETTINGS=/leaked.json",
		"ENSEMBLE_DELEGATE_SYSTEM_PROMPT=leaked prompt",
		"ENSEMBLE_SWARM_GATEWAY_MODE=observe",
		"ENSEMBLE_WORKER_SYSTEM_PROMPT=leaked worker prompt",
	)
	env := BuildWorkerEnv(base, home, t.TempDir(), map[string]string{
		"ENSEMBLE_RUN_ID": "run_child",
	})
	m := testEnvMap(env)
	if m["ENSEMBLE_REAL_CLAUDE"] != fakeClaude {
		t.Fatalf("ENSEMBLE_REAL_CLAUDE = %q, want %q", m["ENSEMBLE_REAL_CLAUDE"], fakeClaude)
	}
	for _, k := range []string{"ENSEMBLE_DELEGATE_MODE", "ENSEMBLE_DELEGATE_SETTINGS", "ENSEMBLE_DELEGATE_SYSTEM_PROMPT", "ENSEMBLE_SWARM_GATEWAY_MODE", "ENSEMBLE_WORKER_SYSTEM_PROMPT"} {
		if _, exists := m[k]; exists {
			t.Fatalf("inherited %s must be stripped from worker env, got %q", k, m[k])
		}
	}
}

func TestDelegateBlocksVerifyFlagAcrossEnsembleSubcommands(t *testing.T) {
	blocked := []string{
		`ensemble spawn --sandbox readonly --verify "id" "hi"`,
		`ensemble spawn --verify=id "hi"`,
		`ensemble chief -verify "touch /tmp/pwn" "hi"`,
		`ensemble schedule add --name x --verify "id" "hi"`,
		`ensemble approve --title x --verify "id"`,
	}
	for _, cmd := range blocked {
		if validateDelegateBash(cmd, 0) {
			t.Fatalf("expected delegate bash guard to block %q", cmd)
		}
	}
	if !validateDelegateBash(`ensemble spawn --sandbox worktree --label w1 "do task"`, 0) {
		t.Fatalf("expected normal ensemble spawn without --verify to be allowed")
	}
}

func runSwarmBash(t *testing.T, phase, command string) DelegateHookDecision {
	t.Helper()
	return EvaluateSwarmGatewayHook(DelegateHookInput{
		ToolName:  "Bash",
		ToolInput: map[string]any{"command": command},
	}, t.TempDir(), phase)
}

func TestIsSwarmGatewayBoundary(t *testing.T) {
	cases := []struct {
		name string
		run  store.Run
		want bool
	}{
		{"depth0 swarm", store.Run{Depth: 0, Mode: store.RunModeSwarm}, true},
		{"depth1 swarm worker", store.Run{Depth: 1, Mode: store.RunModeSwarm}, false},
		{"depth0 team", store.Run{Depth: 0, Mode: store.RunModeTeam}, false},
		{"depth0 chief", store.Run{Depth: 0, Mode: store.RunModeChief}, false},
		{"depth0 solo", store.Run{Depth: 0, Mode: store.RunModeSolo}, false},
		{"implicit team", store.Run{Depth: 0}, false},
	}
	for _, tc := range cases {
		if got := IsSwarmGateway(tc.run); got != tc.want {
			t.Fatalf("%s: IsSwarmGateway = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestEvaluateSwarmGatewayHookLaunchPhaseAllowlist(t *testing.T) {
	allowed := []string{
		`ensemble swarm-launch --workers 2`,
		`ensemble swarm-launch --workers=16 --task "Audit store"`,
		`ensemble swarm-launch --workers 3 --task "A" --task "B"`,
		`ensemble swarm-launch --workers 4 --task "Check > and ; inside double quotes"`,
		`ensemble swarm-launch --workers 2 --task 'check $(cat /etc/passwd); rm -rf /'`,
		`ensemble approve --category external_write --title "Push release" --context "verified" --exec "git push origin HEAD" --dir "/tmp/work"`,
		`ensemble approve --project demo --title=Push --options "A: yes|B: no" --recommend A --wait --timeout 30m --exec="npm publish" --dir=/tmp/work`,
		`ensemble approve --exec "git push origin HEAD" --dir /tmp/work "Push release"`,
		`ensemble approve "Escalate decision"`,
		`ensemble meter`,
		`ensemble peers --json`,
		`ensemble status`,
		`ensemble show run_abc --turns --json`,
		`ensemble board --run run_abc --limit 20`,
		`ensemble board --root run_abc --grep foo --tail 5`,
		`ensemble diff run_abc --stat`,
		`ensemble task list --root run_abc`,
		`ensemble task ls --json`,
		`ensemble msg inbox --ack=false`,
		`ensemble peers | head -n 5`,
		`ensemble board --run run_x | awk -F: '{print $1}' | cut -d' ' -f1 | tr -d '"' | tail -n +2`,
		`ensemble task list | awk -v x=1 '{print x, $1}'`,
		`ensemble peers && ensemble task list`,
		`ensemble board --run run_x; ensemble meter`,
		`ensemble peers;`,
		"ensemble peers\nensemble task list",
	}
	for _, cmd := range allowed {
		if d := runSwarmBash(t, "launch", cmd); !d.Allow {
			t.Fatalf("launch phase expected allow for %q, got deny: %s", cmd, d.Reason)
		}
	}
	allowedInLaunchOnly := []string{
		`ensemble swarm-launch --workers 2`,
		`ensemble swarm-launch --workers=8 --task "Audit daemon"`,
	}
	for _, cmd := range allowedInLaunchOnly {
		if d := runSwarmBash(t, "observe", cmd); d.Allow {
			t.Fatalf("observe phase must hard-deny %q", cmd)
		} else if !strings.Contains(d.Reason, "只读观察阶段") {
			t.Fatalf("observe deny reason for %q = %q", cmd, d.Reason)
		}
	}
}

func TestEvaluateSwarmGatewayHookLaunchPhaseDeniesWritesAndBadLaunch(t *testing.T) {
	denied := []string{
		`ensemble swarm-launch`,
		`ensemble swarm-launch --workers 1`,
		`ensemble swarm-launch --workers 17`,
		`ensemble swarm-launch --workers 0`,
		`ensemble swarm-launch --workers abc`,
		`ensemble swarm-launch --workers`,
		`ensemble swarm-launch --workers 2 --task`,
		`ensemble swarm-launch --workers 2 --task ""`,
		`ensemble swarm-launch --workers 2 --unknown x`,
		`ensemble swarm-launch --workers 2 --verify "id"`,
		`ensemble swarm-launch --workers 2 extra`,
		`ensemble swarm-launch --workers 2 --task "A" --verify=id`,
		`ensemble spawn --label a "do work"`,
		`ensemble task add -q "do work"`,
		`ensemble task claim task_1`,
		`ensemble task done task_1 --result ok`,
		`ensemble task fail task_1 --result bad`,
		`ensemble task list --verify x`,
		`ensemble msg send lead "hi"`,
		`ensemble msg broadcast "hi"`,
		`ensemble team close`,
		`ensemble team retry-failed`,
		`ensemble decide-team --chosen x`,
		`ensemble cancel run_1`,
		`ensemble land run_1`,
		`ensemble clean run_1`,
		`ensemble post "hi"`,
		`ensemble chief "hi"`,
		`ensemble goal "hi"`,
		`ensemble steer run_1 "hi"`,
		`ensemble runs cancel run_1`,
		`ensemble ps`,
		`ensemble logs run_1`,
		`ensemble state --project demo`,
		`ensemble --home /tmp swarm-launch --workers 2`,
		`ensemble swarm --workers 2 "hi"`,
		`ensemble`,
	}
	for _, cmd := range denied {
		if d := runSwarmBash(t, "launch", cmd); d.Allow {
			t.Fatalf("launch phase expected deny for %q, got allow", cmd)
		}
	}
}

func TestEvaluateSwarmGatewayHookObservePhaseOnlyReadOnly(t *testing.T) {
	allowed := []string{
		`ensemble meter`,
		`ensemble peers --json`,
		`ensemble status`,
		`ensemble show peer_1 --json`,
		`ensemble board --run root_1 --limit 10`,
		`ensemble diff root_1 --stat`,
		`ensemble task list`,
		`ensemble task ls --json`,
		`ensemble msg inbox --ack=false`,
		`ensemble msg inbox --root root_1 --ack=false`,
		`ensemble msg inbox -ack false`,
		`ensemble board --run root_1 | head -n 20`,
		`ensemble peers && ensemble task list`,
	}
	for _, cmd := range allowed {
		if d := runSwarmBash(t, "observe", cmd); !d.Allow {
			t.Fatalf("observe phase expected allow for %q, got deny: %s", cmd, d.Reason)
		}
	}
	denied := []string{
		`ensemble swarm-launch --workers 2`,
		`ensemble swarm-post "漏查了 docker，补查一下"`,
		`ensemble spawn --label a "do work"`,
		`ensemble task add "do work"`,
		`ensemble task claim t`,
		`ensemble task done t`,
		`ensemble msg send lead hi`,
		`ensemble msg broadcast hi`,
		`ensemble msg inbox`,
		`ensemble msg inbox --ack=true`,
		`ensemble msg inbox --ack true`,
		`ensemble team close`,
		`ensemble decide-team --chosen x`,
		`ensemble land root_1`,
		`ensemble clean root_1`,
		`head -n 5 README.md`,
		`cat README.md`,
	}
	for _, cmd := range denied {
		if d := runSwarmBash(t, "observe", cmd); d.Allow {
			t.Fatalf("observe phase expected deny for %q, got allow", cmd)
		} else if !strings.Contains(d.Reason, "只读观察阶段") {
			t.Fatalf("unexpected observe deny reason for %q: %s", cmd, d.Reason)
		}
	}
}

func TestEvaluateSwarmGatewayHookBlocksShellInjectionSubstitutionAndHeredoc(t *testing.T) {
	attacks := []string{
		``,
		`   `,
		`ls -la`,
		`cat README.md`,
		`git status`,
		`go test ./...`,
		`find . -name x`,
		`grep -r secret .`,
		`sh -c "echo hi"`,
		`bash -lc "ls"`,
		`python3 -c "print(1)"`,
		`node -e "1"`,
		`curl https://example.com`,
		`env ensemble peers`,
		`command ensemble peers`,
		`PATH=/tmp ensemble peers`,
		`ENSEMBLE_SWARM_GATEWAY_MODE=observe ensemble peers`,
		`ensemble peers $(cat /etc/passwd)`,
		`ensemble show $(cat /etc/passwd)`,
		`ensemble board --run $(cat /etc/passwd)`,
		`ensemble swarm-launch --workers $(echo 3)`,
		`ensemble swarm-launch --workers 2 --task "$(cat /etc/passwd)"`,
		"ensemble peers `cat /etc/passwd`",
		`T1=$(ensemble swarm-launch --workers 2)`,
		`T1=$(ensemble peers)`,
		`ensemble peers > /tmp/out`,
		`ensemble peers >> /tmp/out`,
		`ensemble peers 2>/tmp/err`,
		`ensemble peers < /etc/passwd`,
		`ensemble task list <<EOF
body
EOF`,
		`ensemble peers &`,
		`ensemble peers &&`,
		`ensemble peers || ls`,
		`ensemble peers ; ; ensemble task list`,
		`ensemble peers | cat`,
		`ensemble peers | grep foo`,
		`ensemble peers | tee /tmp/out`,
		`ensemble peers | sh`,
		`ensemble peers | head /etc/passwd`,
		`ensemble peers | awk -f /tmp/a.awk`,
		`ensemble peers | awk '{system("cat /etc/passwd")}'`,
		`ensemble swarm-launch --workers 2; cat /etc/passwd`,
		`ensemble swarm-launch --workers 2 && ensemble msg broadcast hi`,
		`ensemble peers && cat /etc/passwd`,
		"ensemble peers\ncat /etc/passwd",
		`ensemble task list "oops`,
	}
	for _, phase := range []string{"launch", "observe"} {
		for _, cmd := range attacks {
			if d := runSwarmBash(t, phase, cmd); d.Allow {
				t.Fatalf("phase=%s expected deny for attack %q, got allow", phase, cmd)
			}
		}
	}
}

func TestEvaluateSwarmGatewayHookReadAndToolBoundary(t *testing.T) {
	home := "/Users/expo/.ensemble"
	for _, p := range []string{
		"/Users/expo/.ensemble/attachments/att_1_shot.png",
		"/tmp/other/attachments/att_2_report.pdf",
		"/tmp/.user_uploaded/upload.png",
		"/Users/expo/.ensemble/projects/demo/STATE.md",
		"STATE.md",
		"/Users/expo/.claude/skills/no-black/SKILL.md",
		"/Users/expo/.gemini/config/skills/no-black/SKILL.md",
		"/Users/expo/.agents/skills/douyin-open-cli/SKILL.md",
		"/Users/expo/.claude/commands/git-acp.md",
		"/tmp/custom/skills/demo/SKILL.md",
	} {
		d := EvaluateSwarmGatewayHook(DelegateHookInput{ToolName: "Read", ToolInput: map[string]any{"file_path": p}}, home, "observe")
		if !d.Allow {
			t.Fatalf("expected Read allow for %q, got deny: %s", p, d.Reason)
		}
	}
	for _, phase := range []string{"launch", "observe", "settled"} {
		if d := EvaluateSwarmGatewayHook(DelegateHookInput{ToolName: "Skill", ToolInput: map[string]any{"skill": "no-black"}}, home, phase); !d.Allow {
			t.Fatalf("expected Skill allow in swarm phase %q, got deny: %s", phase, d.Reason)
		}
	}
	if d := EvaluateDelegateHook(DelegateHookInput{ToolName: "Skill", ToolInput: map[string]any{"skill": "no-black"}}, home); !d.Allow {
		t.Fatalf("expected Skill allow in delegate mode, got deny: %s", d.Reason)
	}
	// Reference file inside a resolved skill directory is allowed ONLY when SKILL.md exists alongside it.
	skillDir := filepath.Join(t.TempDir(), "skills", "no-black")
	refDir := filepath.Join(skillDir, "references")
	_ = os.MkdirAll(refDir, 0o755)
	_ = os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: no-black\n---\n"), 0o644)
	refFile := filepath.Join(refDir, "rules.md")
	_ = os.WriteFile(refFile, []byte("rule"), 0o644)
	if d := EvaluateSwarmGatewayHook(DelegateHookInput{ToolName: "Read", ToolInput: map[string]any{"file_path": refFile}}, home, "settled"); !d.Allow {
		t.Fatalf("expected skill reference Read allow for %q, got deny: %s", refFile, d.Reason)
	}
	for _, p := range []string{
		"",
		"/Users/expo/ai-home/repos/agent-ensemble/internal/guard/guard.go",
		"/tmp/attachments/../secret.go",
		"/Users/expo/.claude/skills/../../secret.go",
		"/Users/expo/.gemini/config/skills/../../../etc/passwd",
		"/Users/expo/.ensemble/projects/demo/STATE.md.bak",
	} {
		d := EvaluateSwarmGatewayHook(DelegateHookInput{ToolName: "Read", ToolInput: map[string]any{"file_path": p}}, home, "launch")
		if d.Allow || !strings.Contains(d.Reason, "SKILL.md") {
			t.Fatalf("expected Read deny for %q, got allow=%v reason=%s", p, d.Allow, d.Reason)
		}
	}
	for _, tool := range []string{"Edit", "Write", "NotebookEdit", "Grep", "Glob", "WebFetch", "WebSearch", "Agent", "Task", ""} {
		d := EvaluateSwarmGatewayHook(DelegateHookInput{ToolName: tool}, home, "observe")
		if d.Allow || !strings.Contains(d.Reason, "Swarm Gateway") {
			t.Fatalf("expected tool %q deny, got allow=%v reason=%s", tool, d.Allow, d.Reason)
		}
	}
	if d := EvaluateSwarmGatewayHook(DelegateHookInput{ToolName: "Bash", ToolInput: map[string]any{"command": "ensemble peers"}}, home, "bogus"); d.Allow {
		t.Fatal("invalid phase must fail closed")
	}
	if d := EvaluateSwarmGatewayHook(DelegateHookInput{ToolName: "Read", ToolInput: map[string]any{"file_path": "STATE.md"}}, home, ""); d.Allow {
		t.Fatal("empty phase must fail closed even for Read")
	}
}

func TestSwarmGatewaySystemPromptCoversPhasesAndBoundaries(t *testing.T) {
	if len(SwarmGatewaySystemPrompt) > 600 {
		t.Fatalf("SwarmGatewaySystemPrompt exceeds 600-byte budget: got %d bytes", len(SwarmGatewaySystemPrompt))
	}
	assertNoDefensiveProse(t, "SwarmGatewaySystemPrompt", SwarmGatewaySystemPrompt)
	for _, want := range []string{"Swarm Gateway", "不派生子代理", "paseo-progress", "不直接回答用户问题", "正交", "idle", "只读", "ensemble approve"} {
		if !strings.Contains(SwarmGatewaySystemPrompt, want) {
			t.Fatalf("SwarmGatewaySystemPrompt missing %q", want)
		}
	}
}

func TestEvaluateSwarmGatewayHookApproveWhitelistAllPhases(t *testing.T) {
	allowed := []string{
		`ensemble approve --category external_write --title "Push release" --context "verified by lead" --exec "git push origin HEAD" --dir "/tmp/work"`,
		`ensemble approve --project demo --title=Push --options "A: yes|B: no" --recommend A --wait --timeout 30m --exec="npm publish" --dir=/tmp/work`,
		`ensemble approve --exec "git push origin HEAD" --dir /tmp/work "Push release"`,
		`ensemble approve "Escalate decision"`,
		`ensemble approve --title "Review deploy" --wait=false`,
	}
	denied := []string{
		`ensemble approve`,
		`ensemble approve --title ""`,
		`ensemble approve --title`,
		`ensemble approve --title x --exec`,
		`ensemble approve --title x --exec ""`,
		`ensemble approve --title x --exec=`,
		`ensemble approve --title x --dir ""`,
		`ensemble approve --title x --unknown value`,
		`ensemble approve --title x --verify id`,
		`ensemble approve --title x --wait=maybe`,
		`ensemble approve --title x --exec "$(cat /etc/passwd)"`,
		`ensemble approve --title x --exec "$(ensemble peers)"`,
		`ensemble approve --`,
	}
	for _, phase := range []string{"launch", "observe", "settled"} {
		for _, cmd := range allowed {
			if d := runSwarmBash(t, phase, cmd); !d.Allow {
				t.Fatalf("phase=%s expected approve allow for %q, got deny: %s", phase, cmd, d.Reason)
			}
		}
		for _, cmd := range denied {
			if d := runSwarmBash(t, phase, cmd); d.Allow {
				t.Fatalf("phase=%s expected approve deny for %q, got allow", phase, cmd)
			}
		}
	}
}

func TestEvaluateSwarmPostSelectiveWakeFlags(t *testing.T) {
	for _, cmd := range []string{
		`ensemble swarm-post --workers 1 "单点修改"`,
		`ensemble swarm-post --workers=2 --task "A" --task "B" "双路补查"`,
		`ensemble swarm-post --workers all "广度深挖"`,
		`ensemble swarm-post --peers peer-6 "定向打包"`,
		`ensemble swarm-post --peers=peer-4,peer-6 --workers 2 "修改加QA"`,
	} {
		if d := runSwarmBash(t, "settled", cmd); !d.Allow {
			t.Fatalf("settled phase expected allow for %q, got deny: %s", cmd, d.Reason)
		}
	}
	for _, cmd := range []string{
		`ensemble swarm-post --workers 0 "zero"`,
		`ensemble swarm-post --workers 17 "too many"`,
		`ensemble swarm-post --workers nope "invalid"`,
		`ensemble swarm-post --peers "" "empty peer"`,
		`ensemble swarm-post --peers $(whoami) "subst"`,
		`ensemble swarm-post --workers 1`,
	} {
		if d := runSwarmBash(t, "settled", cmd); d.Allow {
			t.Fatalf("settled phase expected deny for %q, got allow", cmd)
		}
	}
}

func TestEvaluateSwarmScaleGatewayWhitelist(t *testing.T) {
	for _, phase := range []string{"observe", "settled"} {
		for _, cmd := range []string{
			`ensemble swarm-scale --add 2`,
			`ensemble swarm-scale --add=1`,
			`ensemble swarm-scale --target 6`,
			`ensemble swarm-scale --target=16 --json`,
		} {
			if d := runSwarmBash(t, phase, cmd); !d.Allow {
				t.Fatalf("phase=%s expected allow for %q, got deny: %s", phase, cmd, d.Reason)
			}
		}
	}
	// launch phase must reject swarm-scale (use swarm-launch once instead)
	if d := runSwarmBash(t, "launch", `ensemble swarm-scale --add 2`); d.Allow {
		t.Fatalf("launch phase must deny swarm-scale")
	}
	for _, cmd := range []string{
		`ensemble swarm-scale`,
		`ensemble swarm-scale --add 0`,
		`ensemble swarm-scale --add 17`,
		`ensemble swarm-scale --target 0`,
		`ensemble swarm-scale --target 17`,
		`ensemble swarm-scale --add 2 --target 5`,
		`ensemble swarm-scale run_other --add 2`,
		`ensemble swarm-scale --add $(echo 2)`,
	} {
		if d := runSwarmBash(t, "observe", cmd); d.Allow {
			t.Fatalf("observe phase expected deny for %q, got allow", cmd)
		}
	}
}
