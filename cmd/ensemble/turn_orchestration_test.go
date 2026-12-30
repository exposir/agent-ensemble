// [INPUT]: 依赖同包 turn_orchestration.go、cli_remote.go 与 internal/store 测试夹具
// [OUTPUT]: 验证全场景轮次编排事实推导（直答、宿主执行、首波派发、定向唤醒、静默收口含 DAG/质询、组长编排、子成员视角）及 show 纯文本/--turns/--json 输出契约
// [POS]: cmd/ensemble 的轮次编排归因与 show CLI 回归测试套件
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/store"
)

func ptrTime(t time.Time) *time.Time {
	return &t
}

func TestTurnOrchestration_DirectAnswerAndHostExec(t *testing.T) {
	base := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)

	// 1. Swarm Gateway direct Q&A: 0 workers, 0 host exec.
	swarmDirect := store.Run{
		ID:        "run_swarm_direct",
		Depth:     0,
		Mode:      store.RunModeSwarm,
		CreatedAt: base,
		Turns: []store.RunTurn{
			{Seq: 1, CreatedBy: "human", CreatedAt: base, FinishedAt: ptrTime(base.Add(5 * time.Second)), Output: "ok"},
		},
	}
	line := formatTurnOrchestrationLine(swarmDirect, swarmDirect.Turns[0], 0, []store.Run{swarmDirect}, nil, nil, nil)
	if line != "入口直答 · 0 工蜂" {
		t.Fatalf("swarm direct answer mismatch: got %q", line)
	}

	// Team & Solo direct answers.
	teamDirect := swarmDirect
	teamDirect.Mode = store.RunModeTeam
	if got := formatTurnOrchestrationLine(teamDirect, teamDirect.Turns[0], 0, []store.Run{teamDirect}, nil, nil, nil); got != "组长直答 · 0 队友" {
		t.Fatalf("team direct answer mismatch: got %q", got)
	}
	soloDirect := swarmDirect
	soloDirect.Mode = store.RunModeSolo
	if got := formatTurnOrchestrationLine(soloDirect, soloDirect.Turns[0], 0, []store.Run{soloDirect}, nil, nil, nil); got != "单兵直办 · 0 队友" {
		t.Fatalf("solo direct answer mismatch: got %q", got)
	}

	// 2. Steer /cf-page on an existing swarm with 5 idle workers: 0 workers woken + 1 host exec.
	tWave1 := base
	tDeployStart := base.Add(10 * time.Minute)
	tDeployEnd := tDeployStart.Add(30 * time.Second)
	swarmRoot := store.Run{
		ID:        "run_dfbfcb41",
		Depth:     0,
		Mode:      store.RunModeSwarm,
		CreatedAt: tWave1,
		Turns: []store.RunTurn{
			{Seq: 1, CreatedBy: "human", CreatedAt: tWave1, FinishedAt: ptrTime(tWave1.Add(8 * time.Second))},
			{Seq: 2, CreatedBy: "team-quiesced", CreatedAt: tWave1.Add(2 * time.Minute), FinishedAt: ptrTime(tWave1.Add(2*time.Minute + 20*time.Second))},
			{Seq: 3, CreatedBy: "human", Prompt: "/cf-page", CreatedAt: tDeployStart, FinishedAt: ptrTime(tDeployEnd), Output: "deployed"},
		},
	}
	peers := []store.Run{swarmRoot}
	for i := 1; i <= 5; i++ {
		peers = append(peers, store.Run{
			ID:          fmt.Sprintf("run_peer_%d", i),
			ParentRunID: swarmRoot.ID,
			Depth:       1,
			Mode:        store.RunModeSwarm,
			Label:       fmt.Sprintf("peer-%d", i),
			CreatedAt:   tWave1.Add(2 * time.Second),
			UpdatedAt:   tWave1.Add(90 * time.Second),
			Turns: []store.RunTurn{
				{Seq: 1, CreatedBy: "human", CreatedAt: tWave1.Add(2 * time.Second), FinishedAt: ptrTime(tWave1.Add(90 * time.Second))},
			},
		})
	}
	approvals := []store.Approval{
		{
			ID:        "apr_cf_1",
			RunID:     swarmRoot.ID,
			Title:     "Deploy Cloudflare Pages",
			ExecCmd:   "npx wrangler pages deploy dist",
			Status:    store.ApprovalApproved,
			CreatedAt: tDeployStart.Add(5 * time.Second),
		},
		{
			ID:        "apr_rejected",
			RunID:     swarmRoot.ID,
			Title:     "Rejected command",
			ExecCmd:   "rm -rf /",
			Status:    store.ApprovalRejected,
			CreatedAt: tDeployStart.Add(8 * time.Second),
		},
		{
			ID:        "apr_other_run",
			RunID:     "run_someone_else",
			ExecCmd:   "npx wrangler deploy",
			Status:    store.ApprovalApproved,
			CreatedAt: tDeployStart.Add(6 * time.Second),
		},
	}
	s := deriveTurnOrchestrationSummary(swarmRoot, swarmRoot.Turns[2], 2, peers, nil, nil, approvals)
	if s.WorkerCount != 0 || s.HostExecCount != 1 {
		t.Fatalf("expected 0 workers and 1 host exec, got workers=%d hostExec=%d", s.WorkerCount, s.HostExecCount)
	}
	deployLine := formatTurnOrchestrationLine(swarmRoot, swarmRoot.Turns[2], 2, peers, nil, nil, approvals)
	if deployLine != "入口直办 · 0 工蜂 · 宿主执行 1 次（Gateway → Host Exec）" {
		t.Fatalf("unexpected deploy line: %q", deployLine)
	}

	// Team lead direct host exec.
	teamRoot := swarmRoot
	teamRoot.Mode = store.RunModeTeam
	teamDeployLine := formatTurnOrchestrationLine(teamRoot, teamRoot.Turns[2], 2, peers, nil, nil, approvals)
	if teamDeployLine != "组长直办 · 0 队友 · 宿主执行 1 次（Lead → Host Exec）" {
		t.Fatalf("unexpected team deploy line: %q", teamDeployLine)
	}
}

func TestTurnOrchestration_SwarmDispatchWakeAndQuiesced(t *testing.T) {
	t0 := time.Date(2026, 12, 30, 16, 0, 0, 0, time.UTC)
	tWave1End := t0.Add(10 * time.Second)
	tQuiesce1 := t0.Add(2 * time.Minute)
	tQuiesce1End := tQuiesce1.Add(15 * time.Second)
	tFollowup := t0.Add(5 * time.Minute)
	tFollowupEnd := tFollowup.Add(4 * time.Second)
	tQuiesce2 := t0.Add(7 * time.Minute)
	tQuiesce2End := tQuiesce2.Add(12 * time.Second)

	root := store.Run{
		ID:        "run_swarm_1",
		Depth:     0,
		Mode:      store.RunModeSwarm,
		CreatedAt: t0,
		Turns: []store.RunTurn{
			{Seq: 1, CreatedBy: "human", CreatedAt: t0, FinishedAt: ptrTime(tWave1End)},
			{Seq: 2, CreatedBy: "team-quiesced", CreatedAt: tQuiesce1, FinishedAt: ptrTime(tQuiesce1End)},
			{Seq: 3, CreatedBy: "human", CreatedAt: tFollowup, FinishedAt: ptrTime(tFollowupEnd)},
			{Seq: 4, CreatedBy: "team-quiesced", CreatedAt: tQuiesce2, FinishedAt: ptrTime(tQuiesce2End)},
		},
	}

	peers := []store.Run{root}
	for i := 1; i <= 5; i++ {
		w := store.Run{
			ID:          fmt.Sprintf("run_w%d", i),
			ParentRunID: root.ID,
			Depth:       1,
			Mode:        store.RunModeSwarm,
			Label:       fmt.Sprintf("peer-%d", i),
			CreatedAt:   t0.Add(3 * time.Second),
			UpdatedAt:   t0.Add(90 * time.Second),
			Turns: []store.RunTurn{
				{Seq: 1, CreatedBy: "human", CreatedAt: t0.Add(3 * time.Second), FinishedAt: ptrTime(t0.Add(90 * time.Second))},
			},
		}
		// Only peer-2 and peer-4 wake up for wave 2 (even starting 6s after followup turn ended).
		if i == 2 || i == 4 {
			w.Turns = append(w.Turns, store.RunTurn{
				Seq:        2,
				CreatedBy:  "followup-wave",
				CreatedAt:  tFollowupEnd.Add(6 * time.Second),
				FinishedAt: ptrTime(tFollowup.Add(80 * time.Second)),
			})
			w.UpdatedAt = tFollowup.Add(80 * time.Second)
		}
		peers = append(peers, w)
	}

	tasks := []store.TeamTask{
		{ID: "tsk_1", RootRunID: root.ID, CreatedAt: t0.Add(3 * time.Second), UpdatedAt: t0.Add(50 * time.Second)},
		{ID: "tsk_2", RootRunID: root.ID, BlockedBy: []string{"tsk_1"}, CreatedAt: t0.Add(3 * time.Second), UpdatedAt: t0.Add(60 * time.Second)},
		{ID: "tsk_3", RootRunID: root.ID, BlockedBy: []string{"tsk_1"}, CreatedAt: t0.Add(3 * time.Second), UpdatedAt: t0.Add(70 * time.Second)},
		{ID: "tsk_4", RootRunID: root.ID, CreatedAt: tFollowup.Add(2 * time.Second), UpdatedAt: tFollowup.Add(50 * time.Second)},
	}
	posts := []store.Post{
		{Seq: 1, RootRunID: root.ID, Kind: "critique", CreatedAt: t0.Add(45 * time.Second), Body: "check edge case"},
		{Seq: 2, RootRunID: root.ID, Kind: "rebuttal", CreatedAt: t0.Add(65 * time.Second), Body: "verified safe"},
		{Seq: 3, RootRunID: root.ID, Kind: "post", Tag: "followup", ToRun: "*", CreatedAt: tFollowup.Add(2 * time.Second), Body: "recheck UI"},
	}

	// Turn 1: initial dispatch of 5 swarm workers with 2 DAG edges.
	got1 := formatTurnOrchestrationLine(root, root.Turns[0], 0, peers, tasks, posts, nil)
	want1 := "无组长蜂群 · 本轮派发 5 工蜂（平级并行 · 含 2 条 DAG 依赖） [peer-1, peer-2, peer-3, peer-4, peer-5]"
	if got1 != want1 {
		t.Fatalf("Turn 1 dispatch mismatch:\n got: %s\nwant: %s", got1, want1)
	}

	// Turn 2: team-quiesced with 5/5 active, 2 DAG edges, 2 cross-critiques.
	got2 := formatTurnOrchestrationLine(root, root.Turns[1], 1, peers, tasks, posts, nil)
	want2 := "无组长蜂群 · 5/5 工蜂参与（平级并行 · 含 2 条 DAG 依赖 · 2 次交叉质询）→ Gateway 静默收口 [peer-1, peer-2, peer-3, peer-4, peer-5]"
	if got2 != want2 {
		t.Fatalf("Turn 2 quiesced mismatch:\n got: %s\nwant: %s", got2, want2)
	}

	// Turn 3: targeted followup waking 2/5 warm workers.
	got3 := formatTurnOrchestrationLine(root, root.Turns[2], 2, peers, tasks, posts, nil)
	want3 := "无组长蜂群 · 定向唤醒 2/5 热工蜂（共享黑板续波） [peer-2, peer-4]"
	if got3 != want3 {
		t.Fatalf("Turn 3 followup wake mismatch:\n got: %s\nwant: %s", got3, want3)
	}

	// Turn 4: second wave team-quiesced counts only the 2/5 active peers in wave 2.
	got4 := formatTurnOrchestrationLine(root, root.Turns[3], 3, peers, tasks, posts, nil)
	want4 := "无组长蜂群 · 2/5 工蜂参与（平级并行）→ Gateway 静默收口 [peer-2, peer-4]"
	if got4 != want4 {
		t.Fatalf("Turn 4 second quiesced mismatch:\n got: %s\nwant: %s", got4, want4)
	}
}

func TestTurnOrchestration_TeamLeadAndChildPerspectives(t *testing.T) {
	t0 := time.Date(2026, 12, 30, 16, 10, 0, 0, time.UTC)
	root := store.Run{
		ID:        "run_team_root",
		Depth:     0,
		Mode:      store.RunModeTeam,
		CreatedAt: t0,
		Turns: []store.RunTurn{
			{Seq: 1, CreatedBy: "human", CreatedAt: t0, FinishedAt: ptrTime(t0.Add(15 * time.Second))},
			{Seq: 2, CreatedBy: "team-quiesced", CreatedAt: t0.Add(3 * time.Minute), FinishedAt: ptrTime(t0.Add(3*time.Minute + 10*time.Second))},
		},
	}
	labels := []string{"backend", "frontend", "qa"}
	peers := []store.Run{root}
	for i, lbl := range labels {
		peers = append(peers, store.Run{
			ID:          fmt.Sprintf("run_member_%d", i+1),
			ParentRunID: root.ID,
			Depth:       1,
			Mode:        store.RunModeSolo,
			Label:       lbl,
			CreatedAt:   t0.Add(4 * time.Second),
			Turns: []store.RunTurn{
				{Seq: 1, CreatedBy: root.ID, CreatedAt: t0.Add(4 * time.Second), FinishedAt: ptrTime(t0.Add(2 * time.Minute))},
			},
		})
	}
	tasks := []store.TeamTask{
		{ID: "tsk_a", RootRunID: root.ID, OwnerRunID: "run_member_1", CreatedAt: t0.Add(3 * time.Second), UpdatedAt: t0.Add(time.Minute)},
		{ID: "tsk_b", RootRunID: root.ID, OwnerRunID: "run_member_3", BlockedBy: []string{"tsk_a"}, CreatedAt: t0.Add(4 * time.Second), UpdatedAt: t0.Add(2 * time.Minute)},
	}

	gotDispatch := formatTurnOrchestrationLine(root, root.Turns[0], 0, peers, tasks, nil, nil)
	wantDispatch := "组长编排 · 本轮派发 3 队友（Lead → 队友 · 含 1 条 DAG 依赖） [backend, frontend, qa]"
	if gotDispatch != wantDispatch {
		t.Fatalf("team dispatch mismatch:\n got: %s\nwant: %s", gotDispatch, wantDispatch)
	}

	gotQuiesced := formatTurnOrchestrationLine(root, root.Turns[1], 1, peers, tasks, nil, nil)
	wantQuiesced := "组长编排 · 3/3 队友参与（Lead → 队友 · 含 1 条 DAG 依赖 → Lead 收口） [backend, frontend, qa]"
	if gotQuiesced != wantQuiesced {
		t.Fatalf("team quiesced mismatch:\n got: %s\nwant: %s", gotQuiesced, wantQuiesced)
	}

	// Child team member perspective (qa: 2 siblings, 1 owned task).
	qaRun := peers[3]
	gotMember := formatTurnOrchestrationLine(qaRun, qaRun.Turns[0], 0, peers, tasks, nil, nil)
	wantMember := "团队成员 · qa（直属组长 · 同队 2 名同伴 · 认领 1 任务）"
	if gotMember != wantMember {
		t.Fatalf("team child mismatch:\n got: %s\nwant: %s", gotMember, wantMember)
	}

	// Child swarm worker perspective (peer-2: 4 siblings, 2 owned tasks).
	swarmPeers := []store.Run{{ID: "run_sw", Depth: 0, Mode: store.RunModeSwarm}}
	for i := 1; i <= 5; i++ {
		swarmPeers = append(swarmPeers, store.Run{
			ID:    fmt.Sprintf("run_sp_%d", i),
			Depth: 1,
			Mode:  store.RunModeSwarm,
			Label: fmt.Sprintf("peer-%d", i),
		})
	}
	swarmTasks := []store.TeamTask{
		{ID: "st1", OwnerRunID: "run_sp_2"},
		{ID: "st2", OwnerRunID: "run_sp_2"},
		{ID: "st3", OwnerRunID: "run_sp_1"},
	}
	gotSwarmChild := formatTurnOrchestrationLine(swarmPeers[2], store.RunTurn{Seq: 1}, 0, swarmPeers, swarmTasks, nil, nil)
	wantSwarmChild := "平级工蜂 · peer-2（与 4 名同伴共享黑板 · 认领 2 任务）"
	if gotSwarmChild != wantSwarmChild {
		t.Fatalf("swarm child mismatch:\n got: %s\nwant: %s", gotSwarmChild, wantSwarmChild)
	}

	// Peer label truncation when > 6 workers.
	eightPeers := make([]turnOrchestrationPeer, 0, 8)
	for i := 1; i <= 8; i++ {
		eightPeers = append(eightPeers, turnOrchestrationPeer{ID: fmt.Sprintf("r%d", i), Label: fmt.Sprintf("peer-%d", i)})
	}
	if joined := joinPeerLabels(eightPeers, maxRenderedPeerNames); joined != "peer-1, peer-2, peer-3, peer-4, peer-5, peer-6 +2" {
		t.Fatalf("peer truncation mismatch: got %q", joined)
	}
}

func TestCmdShowIntegration_TextTurnsAndJSONUnchanged(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	proj, err := st.UpsertProject(ctx, store.Project{Name: "show-orch", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	root, workers, seedTasks, err := st.CreateSwarm(ctx, store.SwarmRequest{
		ProjectID:   proj.ID,
		Goal:        "Audit architecture and publish report",
		Workers:     2,
		SandboxMode: store.SandboxNone,
		Tasks:       []string{"Inspect backend", "Inspect frontend"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Claim and complete all seed + DAG tasks so WakeLeadQuiesced genuinely converges.
	if _, err := st.ClaimTeamTask(ctx, root.ID, workers[0].ID, seedTasks[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompleteTeamTask(ctx, seedTasks[0].ID, store.TaskDone, "backend ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimTeamTask(ctx, root.ID, workers[1].ID, seedTasks[1].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompleteTeamTask(ctx, seedTasks[1].ID, store.TaskDone, "frontend ok"); err != nil {
		t.Fatal(err)
	}
	// Add a DAG-dependent task and complete it, plus a critique post.
	dagTask, err := st.CreateTeamTask(ctx, store.TeamTask{
		RootRunID: root.ID,
		ProjectID: proj.ID,
		Title:     "Synthesize final findings",
		BlockedBy: []string{seedTasks[0].ID},
		CreatedBy: workers[0].ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimTeamTask(ctx, root.ID, workers[1].ID, dagTask.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompleteTeamTask(ctx, dagTask.ID, store.TaskDone, "synthesized"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PostMessage(ctx, store.Post{
		ProjectID: proj.ID,
		RootRunID: root.ID,
		Channel:   "team:" + root.ID,
		FromRun:   workers[1].ID,
		ToRun:     workers[0].ID,
		Kind:      "critique",
		Body:      "Missing concurrency proof",
	}); err != nil {
		t.Fatal(err)
	}

	// Finish turn 1 on root, finish workers, then trigger a team-quiesced turn 2 and a direct host-exec turn 3.
	if err := st.UpdateRunStatus(ctx, root.ID, store.RunIdle, "", "", "Dispatched 2 peers.", "", 0.1, 100); err != nil {
		t.Fatal(err)
	}
	for _, w := range workers {
		if err := st.UpdateRunStatus(ctx, w.ID, store.RunDone, "", "", "worker done", "", 0.2, 200); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.WakeLeadQuiesced(ctx, root.ID, 20, 20, func(_ []store.Post) string {
		return "All peers quiesced; synthesize final report."
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateRunStatus(ctx, root.ID, store.RunIdle, "", "", "Final synthesized report from swarm.", "", 0.3, 300); err != nil {
		t.Fatal(err)
	}

	// Wait a brief moment so turn 3 has a distinct window, then steer with a host-exec approval.
	time.Sleep(15 * time.Millisecond)
	if _, err := st.SteerRun(ctx, root.ID, "/cf-page"); err != nil {
		t.Fatal(err)
	}
	apr, err := st.CreateApproval(ctx, store.Approval{
		ProjectID: proj.ID,
		RunID:     root.ID,
		Title:     "Deploy report",
		ExecCmd:   "npx wrangler pages deploy dist",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DecideApproval(ctx, apr.ID, store.ApprovalApproved, "auto", "ok", "https://demo.pages.dev"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateRunStatus(ctx, root.ID, store.RunDone, "", "", "Deployed to https://demo.pages.dev", "", 0.05, 50); err != nil {
		t.Fatal(err)
	}

	// 1. Default single-output mode shows [编排] for latest turn (Turn 3 host exec) right before output.
	var defaultBuf bytes.Buffer
	if err := renderShowTo(ctx, st, root.ID, false, false, &defaultBuf); err != nil {
		t.Fatalf("renderShowTo default: %v", err)
	}
	defaultOut := defaultBuf.String()
	wantLatestLine := "[编排] 入口直办 · 0 工蜂 · 宿主执行 1 次（Gateway → Host Exec）\nDeployed to https://demo.pages.dev"
	if !strings.Contains(defaultOut, wantLatestLine) {
		t.Fatalf("default show missing latest orchestration banner before output:\n%s", defaultOut)
	}

	// 2. --turns mode prints [编排] directly under each turn header.
	var turnsBuf bytes.Buffer
	if err := renderShowTo(ctx, st, root.ID, true, false, &turnsBuf); err != nil {
		t.Fatalf("renderShowTo --turns: %v", err)
	}
	turnsOut := turnsBuf.String()
	for _, want := range []string{
		"--- Turn #1 (",
		"[编排] 无组长蜂群 · 本轮派发 2 工蜂（平级并行 · 含 1 条 DAG 依赖",
		"--- Turn #2 (team-quiesced) ---\n[编排] 无组长蜂群 · 2/2 工蜂参与（平级并行 · 含 1 条 DAG 依赖 · 1 次交叉质询）→ Gateway 静默收口 [peer-1, peer-2]",
		"--- Turn #3 (human) ---\n[编排] 入口直办 · 0 工蜂 · 宿主执行 1 次（Gateway → Host Exec）",
	} {
		if !strings.Contains(turnsOut, want) {
			t.Fatalf("--turns output missing %q:\n%s", want, turnsOut)
		}
	}

	// 3. Child worker show prints worker orchestration perspective.
	var childBuf bytes.Buffer
	if err := renderShowTo(ctx, st, workers[0].ID, false, false, &childBuf); err != nil {
		t.Fatalf("renderShowTo child: %v", err)
	}
	if !strings.Contains(childBuf.String(), "[编排] 平级工蜂 · peer-1（与 1 名同伴共享黑板 · 认领 1 任务）") {
		t.Fatalf("child show missing worker orchestration line:\n%s", childBuf.String())
	}

	// 4. --json mode stays 100% unchanged: exact 4 top-level keys and valid JSON.
	var jsonBuf bytes.Buffer
	if err := renderShowTo(ctx, st, root.ID, false, true, &jsonBuf); err != nil {
		t.Fatalf("renderShowTo --json: %v", err)
	}
	if strings.Contains(jsonBuf.String(), "[编排]") {
		t.Fatalf("--json output must never contain text banner:\n%s", jsonBuf.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(jsonBuf.Bytes(), &payload); err != nil {
		t.Fatalf("--json invalid JSON: %v\n%s", err, jsonBuf.String())
	}
	if len(payload) != 4 {
		t.Fatalf("--json expected exact 4 top-level keys (run, project, peers, tasks), got %d: %v", len(payload), payload)
	}
	for _, k := range []string{"run", "project", "peers", "tasks"} {
		if _, ok := payload[k]; !ok {
			t.Fatalf("--json missing expected key %q", k)
		}
	}
}
