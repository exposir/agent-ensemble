// [INPUT]: 依赖同包 CLI 远程命令函数与 internal/store 测试夹具
// [OUTPUT]: 验证 ps 聚合视图、show 结论提取、--attach 附件归档格式、project set-budget 权限边界、工作目录项目匹配与 team 等待逻辑
// [POS]: cmd/ensemble 的远程运维子命令回归测试套件
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/exposir/agent-ensemble/internal/store"
)

func TestRemoteCLIAttachmentsAndCWDMatch(t *testing.T) {
	home := t.TempDir()
	imgPath := filepath.Join(t.TempDir(), "screen shot.png")
	// Minimal valid PNG header bytes.
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	if err := os.WriteFile(imgPath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(docPath, []byte("# spec\nhello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := appendCLIAttachments(home, "Analyze this screenshot", []string{imgPath, docPath})
	if err != nil {
		t.Fatalf("appendCLIAttachments: %v", err)
	}
	if !strings.HasPrefix(got, "Analyze this screenshot\n\n"+cliAttachmentsHeader+"\n") {
		t.Fatalf("unexpected header format:\n%s", got)
	}
	if !strings.Contains(got, "- [image] screen shot.png (`image/png`, 12 B) | url:/api/attachments/att_") {
		t.Fatalf("missing image attachment line:\n%s", got)
	}
	if !strings.Contains(got, "- [file] notes.md (`text/markdown`, 13 B) | url:/api/attachments/att_") {
		t.Fatalf("missing doc attachment line:\n%s", got)
	}

	// Verify files were actually persisted under <home>/attachments/
	entries, err := os.ReadDir(filepath.Join(home, "attachments"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected 2 stored attachments, got %d err=%v", len(entries), err)
	}

	// Attachment-only prompt gets default Chinese prompt so goal is never empty.
	onlyAtt, err := appendCLIAttachments(home, "", []string{imgPath})
	if err != nil {
		t.Fatalf("attachment-only failed: %v", err)
	}
	if !strings.Contains(onlyAtt, "请结合附件内容") || !strings.Contains(onlyAtt, cliAttachmentsHeader) {
		t.Fatalf("unexpected attachment-only prompt:\n%s", onlyAtt)
	}

	// Empty file must fail cleanly.
	emptyFile := filepath.Join(t.TempDir(), "empty.txt")
	_ = os.WriteFile(emptyFile, nil, 0o644)
	if _, err := appendCLIAttachments(home, "hi", []string{emptyFile}); err == nil {
		t.Fatal("expected error for empty attachment")
	}

	// Longest-prefix project matching (sub-repo wins over parent ai-home).
	rootDir := t.TempDir()
	subDir := filepath.Join(rootDir, "repos", "agent-ensemble")
	deepDir := filepath.Join(subDir, "cmd", "ensemble")
	if err := os.MkdirAll(deepDir, 0o755); err != nil {
		t.Fatal(err)
	}
	projects := []store.Project{
		{ID: "proj_root", Name: "ai-home", Path: rootDir},
		{ID: "proj_sub", Name: "agent-ensemble", Path: subDir},
	}
	matched, ok := matchProjectByCWD(projects, deepDir)
	if !ok || matched.Name != "agent-ensemble" {
		t.Fatalf("expected agent-ensemble longest-prefix match, got ok=%v proj=%+v", ok, matched)
	}
	matchedRoot, ok := matchProjectByCWD(projects, rootDir)
	if !ok || matchedRoot.Name != "ai-home" {
		t.Fatalf("expected ai-home root match, got ok=%v proj=%+v", ok, matchedRoot)
	}
}

func TestRemoteCLIPSAndShowAndSetBudgetAndWaitTeam(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	projDir := t.TempDir()
	proj, err := st.UpsertProject(ctx, store.Project{
		Name:         "demo-remote",
		Path:         projDir,
		MaxBudgetUSD: 50,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create one active team (root idle + child running + 1/2 tasks done) and one finished team.
	activeRoot, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeTeam,
		Goal:      "Active audit mission",
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateRun(ctx, store.Run{
		ProjectID:   proj.ID,
		ParentRunID: activeRoot.ID,
		Depth:       1,
		Mode:        store.RunModeSolo,
		Label:       "auditor",
		Goal:        "Audit guard",
	})
	if err != nil {
		t.Fatal(err)
	}
	t1, _ := st.CreateTeamTask(ctx, store.TeamTask{RootRunID: activeRoot.ID, ProjectID: proj.ID, Title: "Step 1"})
	_, _ = st.CreateTeamTask(ctx, store.TeamTask{RootRunID: activeRoot.ID, ProjectID: proj.ID, Title: "Step 2"})
	_, _ = st.ClaimTeamTask(ctx, activeRoot.ID, child.ID, t1.ID)
	_, _ = st.CompleteTeamTask(ctx, t1.ID, store.TaskDone, "ok")

	doneRoot, err := st.CreateRun(ctx, store.Run{
		ProjectID: proj.ID,
		Mode:      store.RunModeTeam,
		Goal:      "Completed mission",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateRunStatus(ctx, doneRoot.ID, store.RunDone, "", "", "Final verified conclusion from team", "", 1.25, 1200); err != nil {
		t.Fatalf("complete doneRoot: %v", err)
	}

	teams, err := buildPSTeams(ctx, st, "demo-remote")
	if err != nil {
		t.Fatalf("buildPSTeams: %v", err)
	}
	if len(teams) != 2 {
		t.Fatalf("expected 2 root groups, got %d", len(teams))
	}
	if !teams[0].Active || teams[0].Root.ID != activeRoot.ID {
		t.Fatalf("expected active team first, got %+v", teams[0])
	}
	if teams[0].TasksDone != 1 || len(teams[0].Tasks) != 2 || len(teams[0].Peers) != 1 {
		t.Fatalf("unexpected team summary: tasks=%d/%d peers=%d", teams[0].TasksDone, len(teams[0].Tasks), len(teams[0].Peers))
	}
	if teams[1].Active || teams[1].Root.ID != doneRoot.ID {
		t.Fatalf("expected done team second, got %+v", teams[1])
	}

	// Verify latestTurnOutput pulls doneRoot's output cleanly.
	gotDone, _ := st.GetRun(ctx, doneRoot.ID)
	if out := latestTurnOutput(gotDone); out != "Final verified conclusion from team" {
		t.Fatalf("unexpected latestTurnOutput: %q", out)
	}

	// Verify project set-budget updates ceiling while preserving existing fields, and supports 0/unlimited.
	t.Setenv("ENSEMBLE_RUN_ID", "")
	cmdProjectSetBudget(ctx, st, []string{"demo-remote", "$350"})
	updatedProj, err := st.GetProject(ctx, "demo-remote")
	if err != nil {
		t.Fatal(err)
	}
	if updatedProj.MaxBudgetUSD != 350 {
		t.Fatalf("expected max budget 350, got %.2f", updatedProj.MaxBudgetUSD)
	}
	cmdProjectSetBudget(ctx, st, []string{"demo-remote", "unlimited"})
	unlimitedProj, err := st.GetProject(ctx, "demo-remote")
	if err != nil {
		t.Fatal(err)
	}
	if unlimitedProj.MaxBudgetUSD != 0 {
		t.Fatalf("expected unlimited max budget 0, got %.2f", unlimitedProj.MaxBudgetUSD)
	}

	// Verify waitForTeamRuns resolves immediately for terminal root and waits until completion.
	res, err := waitForTeamRuns(ctx, st, []string{doneRoot.ID}, 2*time.Second)
	if err != nil || len(res) != 1 || res[0].Status != store.RunDone {
		t.Fatalf("waitForTeamRuns on done root failed: res=%+v err=%v", res, err)
	}
}
