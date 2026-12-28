package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/exposir/agent-ensemble/internal/store"
)

func TestCLISwarmAutoModeSwarmLaunchPermissionAndBoard(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	runMain([]string{"--home", homeDir, "init"})
	runMain([]string{"--home", homeDir, "project", "add", "--name", "gw-cli", "--path", t.TempDir(), "--sandbox", "none"})
	st, err := store.Open(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, _ := st.GetProject(ctx, "gw-cli")

	// `ensemble swarm` defaults to workers=0 -> pending Swarm Gateway with 0 workers.
	out := captureStdout(t, func() {
		runMain([]string{"--home", homeDir, "swarm", "--project", "gw-cli", "--sandbox", "none", "Auto audit the codebase"})
	})
	if !strings.Contains(out, "Swarm Gateway") {
		t.Fatalf("expected auto swarm gateway output, got %q", out)
	}
	runs, _ := st.ListRuns(ctx, proj.ID, store.RunPending, 20)
	var autoRoot *store.Run
	for i := range runs {
		if runs[i].Depth == 0 && runs[i].Mode == store.RunModeSwarm && runs[i].Status == store.RunPending {
			autoRoot = &runs[i]
			break
		}
	}
	if autoRoot == nil {
		t.Fatalf("expected pending auto swarm root, got runs=%+v", runs)
	}
	if peers, _ := st.ListTeamPeers(ctx, autoRoot.ID); len(peers) != 1 {
		t.Fatalf("auto swarm should start with 0 workers, got %d peers", len(peers))
	}

	// Permission validation: ENSEMBLE_RUN_ID must be a depth-0 swarm root.
	t.Setenv("ENSEMBLE_RUN_ID", "")
	if err := runSwarmLaunch(ctx, st, []string{"--workers", "2"}, io.Discard); err == nil || !strings.Contains(err.Error(), "ENSEMBLE_RUN_ID") {
		t.Fatalf("missing ENSEMBLE_RUN_ID error = %v", err)
	}
	teamRoot, _ := st.CreateRun(ctx, store.Run{ProjectID: proj.ID, Depth: 0, Mode: store.RunModeTeam, Goal: "team"})
	t.Setenv("ENSEMBLE_RUN_ID", teamRoot.ID)
	if err := runSwarmLaunch(ctx, st, []string{"--workers", "2"}, io.Discard); err == nil || !strings.Contains(err.Error(), "not a depth-0 swarm root") {
		t.Fatalf("non-swarm caller error = %v", err)
	}
	t.Setenv("ENSEMBLE_RUN_ID", autoRoot.ID)

	var launchOut bytes.Buffer
	if err := runSwarmLaunch(ctx, st, []string{"--workers", "3", "--task", "Audit IPC"}, &launchOut); err != nil {
		t.Fatalf("swarm-launch failed: %v", err)
	}
	peers, _ := st.ListTeamPeers(ctx, autoRoot.ID)
	tasks, _ := st.ListTeamTasks(ctx, autoRoot.ID)
	if len(peers) != 4 || len(tasks) != 1 || tasks[0].Body != "Audit IPC" {
		t.Fatalf("swarm-launch created peers=%d tasks=%d, want 4 peers & 1 seeded task", len(peers), len(tasks))
	}
	for _, p := range peers {
		if p.Depth > 0 && !strings.Contains(launchOut.String(), p.ID) {
			t.Fatalf("swarm-launch output missing new peer %s:\n%s", p.ID, launchOut.String())
		}
	}
	// Worker caller is rejected; replay from root is rejected.
	var workerID string
	for _, p := range peers {
		if p.Depth > 0 {
			workerID = p.ID
			break
		}
	}
	t.Setenv("ENSEMBLE_RUN_ID", workerID)
	if err := runSwarmLaunch(ctx, st, []string{"--workers", "2"}, io.Discard); err == nil || !strings.Contains(err.Error(), "not a depth-0 swarm root") {
		t.Fatalf("worker caller must be rejected, got %v", err)
	}
	t.Setenv("ENSEMBLE_RUN_ID", autoRoot.ID)
	if err := runSwarmLaunch(ctx, st, []string{"--workers", "2"}, io.Discard); err == nil || !strings.Contains(err.Error(), "already launched") {
		t.Fatalf("replay must be rejected, got %v", err)
	}

	// `ensemble board --run <root> --limit N` and env-root board stream are read-only.
	for _, body := range []string{"msg-1", "msg-2", "msg-3", "msg-4", "msg-5"} {
		if _, err := st.PostMessage(ctx, store.Post{
			ProjectID: proj.ID,
			RootRunID: autoRoot.ID,
			Channel:   "team:" + autoRoot.ID,
			FromRun:   autoRoot.ID,
			Body:      body,
		}); err != nil {
			t.Fatal(err)
		}
	}
	boardOut := captureStdout(t, func() {
		cmdBoard(ctx, st, []string{"--run", autoRoot.ID, "--limit", "2"})
	})
	if !strings.Contains(boardOut, "msg-4") || !strings.Contains(boardOut, "msg-5") || strings.Contains(boardOut, "msg-1") {
		t.Fatalf("board --run --limit did not return latest 2 messages:\n%s", boardOut)
	}
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", autoRoot.ID)
	envBoardOut := captureStdout(t, func() {
		cmdBoard(ctx, st, []string{"--limit", "1", "--json"})
	})
	var parsed []store.Post
	if err := json.Unmarshal([]byte(envBoardOut), &parsed); err != nil || len(parsed) != 1 || parsed[0].Body != "msg-5" {
		t.Fatalf("board env-root JSON = %q err=%v", envBoardOut, err)
	}
}

func readDecision(t *testing.T, homeDir, phase, toolJSON string) map[string]any {
	t.Helper()
	t.Setenv("ENSEMBLE_SWARM_GATEWAY_MODE", phase)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString(toolJSON); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	oldStdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = oldStdin; _ = r.Close() }()
	raw := captureStdout(t, func() { runDelegateHook(homeDir, nil) })
	var resp struct {
		HookSpecificOutput struct {
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &resp); err != nil {
		t.Fatalf("invalid hook output %q: %v", raw, err)
	}
	return map[string]any{
		"decision": resp.HookSpecificOutput.PermissionDecision,
		"reason":   resp.HookSpecificOutput.PermissionDecisionReason,
	}
}

func TestDelegateHookCLIDispatchesSwarmGatewayPhase(t *testing.T) {
	home := t.TempDir()
	launchCmd := `{"tool_name":"Bash","tool_input":{"command":"ensemble swarm-launch --workers 2 --task \"Audit store\""}}`
	writeCmd := `{"tool_name":"Bash","tool_input":{"command":"ensemble msg broadcast hi"}}`
	observeCmd := `{"tool_name":"Bash","tool_input":{"command":"ensemble board --run run_root --limit 10"}}`

	d := readDecision(t, home, "launch", launchCmd)
	if d["decision"] != "allow" {
		t.Fatalf("launch phase swarm-launch must be allowed: %+v", d)
	}
	if d := readDecision(t, home, "launch", writeCmd); d["decision"] != "deny" || !strings.Contains(d["reason"].(string), "启动阶段") {
		t.Fatalf("launch phase write must be denied: %+v", d)
	}
	if d := readDecision(t, home, "observe", launchCmd); d["decision"] != "deny" || !strings.Contains(d["reason"].(string), "只读观察阶段") {
		t.Fatalf("observe phase swarm-launch must be denied: %+v", d)
	}
	if d := readDecision(t, home, "observe", observeCmd); d["decision"] != "allow" {
		t.Fatalf("observe phase read-only board must be allowed: %+v", d)
	}
	if d := readDecision(t, home, "observe", `{"tool_name":"Bash","tool_input":{"command":"ensemble peers $(cat /etc/passwd)"}}`); d["decision"] != "deny" {
		t.Fatalf("observe phase command substitution must be denied: %+v", d)
	}
	if d := readDecision(t, home, "observe", `{"tool_name":"Edit","tool_input":{}}`); d["decision"] != "deny" {
		t.Fatalf("observe phase Edit must be denied: %+v", d)
	}
	if d := readDecision(t, home, "observe", `{"tool_name":"Bash","tool_input":{"command":"ensemble msg inbox"}}`); d["decision"] != "deny" {
		t.Fatalf("observe phase bare msg inbox (default ack=true) must be denied: %+v", d)
	}
	if d := readDecision(t, home, "observe", `{"tool_name":"Bash","tool_input":{"command":"ensemble msg inbox --ack=false"}}`); d["decision"] != "allow" {
		t.Fatalf("observe phase read-only msg inbox --ack=false must be allowed: %+v", d)
	}
	// Fail-closed check: ENSEMBLE_HOOK_ROLE=swarm-gateway with empty phase must deny even read-only commands.
	t.Setenv("ENSEMBLE_HOOK_ROLE", "swarm-gateway")
	if d := readDecision(t, home, "", observeCmd); d["decision"] != "deny" {
		t.Fatalf("swarm-gateway role with missing phase must fail closed, got %+v", d)
	}
}

func TestSwarmGatewayMsgInboxForcesNonAckReadOnly(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "gw-inbox", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, _, _, err := st.CreateSwarm(ctx, store.SwarmRequest{ProjectID: proj.ID, Workers: 2, Goal: "inbox test"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.PostMessage(ctx, store.Post{
		ProjectID: proj.ID, RootRunID: root.ID, Channel: "team:" + root.ID,
		FromRun: "human", ToRun: root.ID, Kind: "message", Tag: "human", Body: "still unread?",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENSEMBLE_RUN_ID", root.ID)
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", root.ID)
	t.Setenv("ENSEMBLE_SWARM_GATEWAY_MODE", "observe")
	// Even without passing --ack=false, Gateway env forces non-ack peek so delivered_to stays untouched.
	out := captureStdout(t, func() {
		cmdMsg(ctx, st, []string{"inbox", "--root", root.ID})
	})
	if !strings.Contains(out, "still unread?") {
		t.Fatalf("expected unread human mail in output, got %q", out)
	}
	if !st.HasUnreadHumanOrScheduleMail(ctx, root.ID) {
		t.Fatal("Gateway msg inbox mutated delivered_to_json and swallowed human follow-up!")
	}
}

func TestSwarmPostHookSettledPhaseAndCLIRoundTrip(t *testing.T) {
	home := t.TempDir()
	postCmd := `{"tool_name":"Bash","tool_input":{"command":"ensemble swarm-post --workers 1 --peers peer-2 --task \"补查 Docker\" \"漏查了 Docker，补查一下\""}}`
	postAllCmd := `{"tool_name":"Bash","tool_input":{"command":"ensemble swarm-post --workers all \"全队广度补查\""}}`
	badWorkersCmd := `{"tool_name":"Bash","tool_input":{"command":"ensemble swarm-post --workers 0 \"bad\""}}`
	launchCmd := `{"tool_name":"Bash","tool_input":{"command":"ensemble swarm-launch --workers 2"}}`
	writeCmd := `{"tool_name":"Bash","tool_input":{"command":"ensemble msg send peer-1 hi"}}`

	if d := readDecision(t, home, "settled", postCmd); d["decision"] != "allow" {
		t.Fatalf("settled phase swarm-post must be allowed: %+v", d)
	}
	if d := readDecision(t, home, "settled", postAllCmd); d["decision"] != "allow" {
		t.Fatalf("settled phase swarm-post --workers all must be allowed: %+v", d)
	}
	if d := readDecision(t, home, "settled", badWorkersCmd); d["decision"] != "deny" {
		t.Fatalf("settled phase swarm-post --workers 0 must be denied: %+v", d)
	}
	if d := readDecision(t, home, "observe", postCmd); d["decision"] != "deny" {
		t.Fatalf("observe phase swarm-post must be denied: %+v", d)
	}
	if d := readDecision(t, home, "launch", postCmd); d["decision"] != "deny" {
		t.Fatalf("launch phase swarm-post must be denied: %+v", d)
	}
	if d := readDecision(t, home, "settled", launchCmd); d["decision"] != "deny" {
		t.Fatalf("settled phase swarm-launch must be denied: %+v", d)
	}
	if d := readDecision(t, home, "settled", writeCmd); d["decision"] != "deny" {
		t.Fatalf("settled phase msg send must be denied: %+v", d)
	}

	ctx := context.Background()
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	proj, err := st.UpsertProject(ctx, store.Project{Name: "gw-post-cli", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	root, workers, _, err := st.CreateSwarm(ctx, store.SwarmRequest{ProjectID: proj.ID, Workers: 2, Goal: "initial"})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENSEMBLE_RUN_ID", root.ID)
	t.Setenv("ENSEMBLE_ROOT_RUN_ID", root.ID)
	// Active workers -> CLI rejects!
	var buf bytes.Buffer
	if err := runSwarmPost(ctx, st, []string{"补查 Docker"}, &buf); !errors.Is(err, store.ErrSwarmWorkersActive) {
		t.Fatalf("expected ErrSwarmWorkersActive while workers pending, got %v", err)
	}
	for _, w := range workers {
		_ = st.UpdateRunStatus(ctx, w.ID, store.RunDone, "", "", "done", "", 0, 0)
	}
	_ = st.UpdateRunStatus(ctx, root.ID, store.RunRunning, "", "", "done", "", 0, 0)
	// Single task with --peers peer-1 selectively reopens ONLY peer-1!
	buf.Reset()
	if err := runSwarmPost(ctx, st, []string{"--workers", "1", "--peers", "peer-1", "--task", "补查 Docker", "漏查了 Docker，补查一下"}, &buf); err != nil {
		t.Fatalf("runSwarmPost settled failed: %v", err)
	}
	if !strings.Contains(buf.String(), "reopened 1 warm worker(s)") || !strings.Contains(buf.String(), workers[0].ID) || !strings.Contains(buf.String(), "prio=90") {
		t.Fatalf("unexpected swarm-post output: %s", buf.String())
	}
	if got1, _ := st.GetRun(ctx, workers[1].ID); got1.Status != store.RunDone {
		t.Fatalf("unselected peer-2 must stay done, got %s", got1.Status)
	}
}
