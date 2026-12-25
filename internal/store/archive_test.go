package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestArchiveRunFamilyTerminalFamilyAndRestore(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "archive-demo", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	root, err := st.CreateRun(ctx, Run{
		ProjectID:    proj.ID,
		Depth:        0,
		Mode:         RunModeTeam,
		Goal:         "root mission",
		Status:       RunDone,
		WorktreePath: "/tmp/wt/run_root_archive",
		BranchName:   "ensemble/run_root_archive",
		CostUSD:      1.5,
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateRun(ctx, Run{
		ProjectID:    proj.ID,
		ParentRunID:  root.ID,
		Depth:        1,
		Mode:         RunModeSolo,
		Goal:         "child mission",
		Status:       RunFailed,
		WorktreePath: "/tmp/wt/run_root_archive",
		BranchName:   "ensemble/run_root_archive",
	})
	if err != nil {
		t.Fatal(err)
	}
	grandchild, err := st.CreateRun(ctx, Run{
		ProjectID:   proj.ID,
		ParentRunID: child.ID,
		Depth:       2,
		Mode:        RunModeSolo,
		Goal:        "grandchild mission",
		Status:      RunCancelled,
	})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTeamTask(ctx, TeamTask{
		RootRunID: root.ID,
		ProjectID: proj.ID,
		Title:     "deferred task",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := st.ArchiveRunFamily(ctx, child.ID, true); !errors.Is(err, ErrRunNotRoot) {
		t.Fatalf("expected ErrRunNotRoot for child archive, got %v", err)
	}
	if _, err := st.ArchiveRunFamily(ctx, child.ID, false); !errors.Is(err, ErrRunNotRoot) {
		t.Fatalf("expected ErrRunNotRoot for child restore, got %v", err)
	}

	affected, err := st.ArchiveRunFamily(ctx, root.ID, true)
	if err != nil || affected != 3 {
		t.Fatalf("ArchiveRunFamily = (%d, %v), want (3, nil)", affected, err)
	}
	for _, id := range []string{root.ID, child.ID, grandchild.ID} {
		got, gerr := st.GetRun(ctx, id)
		if gerr != nil || got.ArchivedAt == nil {
			t.Fatalf("expected run %s archived, got archived_at=%v err=%v", id, got.ArchivedAt, gerr)
		}
	}
	gotRoot, _ := st.GetRun(ctx, root.ID)
	if gotRoot.WorktreePath != root.WorktreePath || gotRoot.BranchName != root.BranchName {
		t.Fatalf("archive must preserve worktree/branch, got %q %q", gotRoot.WorktreePath, gotRoot.BranchName)
	}
	if gotRoot.CostUSD != 1.5 {
		t.Fatalf("archive must preserve spend, got %v", gotRoot.CostUSD)
	}
	gotTask, _ := st.GetTeamTask(ctx, task.ID)
	if gotTask.Status != TaskOpen {
		t.Fatalf("archive must not touch task board, got status=%s", gotTask.Status)
	}

	active, err := st.ListRuns(ctx, proj.ID, "", 20)
	if err != nil || len(active) != 0 {
		t.Fatalf("default ListRuns must hide archived family, got %+v err=%v", active, err)
	}
	archived, err := st.ListArchivedRuns(ctx, proj.ID, 20)
	if err != nil || len(archived) != 1 || archived[0].ID != root.ID || archived[0].ArchivedAt == nil {
		t.Fatalf("ListArchivedRuns must return root summary only, got %+v err=%v", archived, err)
	}
	stats, err := st.Stats(ctx)
	if err != nil || stats.ArchivedRuns != 1 {
		t.Fatalf("Stats.ArchivedRuns = %d err=%v, want 1", stats.ArchivedRuns, err)
	}
	if _, err := st.GetRun(ctx, root.ID); err != nil {
		t.Fatalf("direct archived detail lookup must keep working: %v", err)
	}

	affected, err = st.ArchiveRunFamily(ctx, root.ID, false)
	if err != nil || affected != 3 {
		t.Fatalf("restore = (%d, %v), want (3, nil)", affected, err)
	}
	for _, id := range []string{root.ID, child.ID, grandchild.ID} {
		got, gerr := st.GetRun(ctx, id)
		if gerr != nil || got.ArchivedAt != nil {
			t.Fatalf("expected run %s restored, got archived_at=%v err=%v", id, got.ArchivedAt, gerr)
		}
	}
	active, _ = st.ListRuns(ctx, proj.ID, "", 20)
	if len(active) != 3 {
		t.Fatalf("restored family should return to ListRuns, got %d", len(active))
	}
	archived, _ = st.ListArchivedRuns(ctx, proj.ID, 20)
	if len(archived) != 0 {
		t.Fatalf("restored family should leave archived list, got %+v", archived)
	}
}

func TestArchiveRunFamilyRejectsActiveMembers(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "archive-active", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	for _, status := range []RunStatus{
		RunPending, RunClaimed, RunRunning, RunIdle, RunWaitingApproval, RunVerifying,
	} {
		root, err := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeTeam, Goal: "active " + string(status), Status: status})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ArchiveRunFamily(ctx, root.ID, true); !errors.Is(err, ErrRunFamilyActive) {
			t.Fatalf("status %s must be rejected with ErrRunFamilyActive, got %v", status, err)
		}
		got, _ := st.GetRun(ctx, root.ID)
		if got.ArchivedAt != nil {
			t.Fatalf("status %s must remain unarchived after rejection", status)
		}
	}

	rootDone, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, Depth: 0, Mode: RunModeTeam, Goal: "terminal root", Status: RunDone})
	childActive, _ := st.CreateRun(ctx, Run{ProjectID: proj.ID, ParentRunID: rootDone.ID, Depth: 1, Mode: RunModeSolo, Goal: "active child", Status: RunIdle})
	if _, err := st.ArchiveRunFamily(ctx, rootDone.ID, true); !errors.Is(err, ErrRunFamilyActive) {
		t.Fatalf("family with active child must be rejected, got %v", err)
	}
	gotChild, _ := st.GetRun(ctx, childActive.ID)
	if gotChild.ArchivedAt != nil {
		t.Fatal("active child must remain unarchived")
	}
	if _, err := st.ArchiveRunFamily(ctx, "run_missing", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing root must return ErrNotFound, got %v", err)
	}
}

func TestSteerArchivedRunAutoUnarchivesFamily(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	proj, err := st.UpsertProject(ctx, Project{Name: "archive-steer", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	newFamily := func(goal string) (Run, Run) {
		root, err := st.CreateRun(ctx, Run{
			ProjectID: proj.ID, Depth: 0, Mode: RunModeTeam, Goal: goal, Status: RunDone,
			WorktreePath: "/tmp/wt/" + goal, BranchName: "ensemble/" + goal,
		})
		if err != nil {
			t.Fatal(err)
		}
		child, err := st.CreateRun(ctx, Run{
			ProjectID: proj.ID, ParentRunID: root.ID, Depth: 1, Mode: RunModeSolo,
			Goal: goal + " child", Status: RunDone,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ArchiveRunFamily(ctx, root.ID, true); err != nil {
			t.Fatal(err)
		}
		return root, child
	}

	root1, child1 := newFamily("steer-direct")
	out, err := st.SteerRun(ctx, root1.ID, "continue archived work")
	if err != nil {
		t.Fatalf("SteerRun archived root: %v", err)
	}
	if out.Status != RunPending || out.ArchivedAt != nil || len(out.Turns) != 2 {
		t.Fatalf("unexpected steered archived root: %+v", out)
	}
	for _, id := range []string{root1.ID, child1.ID} {
		got, _ := st.GetRun(ctx, id)
		if got.ArchivedAt != nil {
			t.Fatalf("family member %s must be auto-unarchived on steer", id)
		}
	}
	gotRoot1, _ := st.GetRun(ctx, root1.ID)
	if gotRoot1.WorktreePath != "/tmp/wt/steer-direct" || gotRoot1.BranchName != "ensemble/steer-direct" {
		t.Fatalf("steer must preserve worktree/branch, got %q %q", gotRoot1.WorktreePath, gotRoot1.BranchName)
	}

	root2, child2 := newFamily("steer-queue")
	out2, queued, err := st.SteerOrQueueRun(ctx, root2.ID, "human", "resume archived work")
	if err != nil || queued {
		t.Fatalf("SteerOrQueueRun archived root = queued=%v err=%v", queued, err)
	}
	if out2.Status != RunPending || out2.ArchivedAt != nil {
		t.Fatalf("unexpected SteerOrQueueRun output: %+v", out2)
	}
	for _, id := range []string{root2.ID, child2.ID} {
		got, _ := st.GetRun(ctx, id)
		if got.ArchivedAt != nil {
			t.Fatalf("family member %s must be auto-unarchived on SteerOrQueueRun", id)
		}
	}
}

func TestOpenMigratesLegacyDBWithoutArchivedAtColumn(t *testing.T) {
	home := t.TempDir()
	dbPath := filepath.Join(home, "ensemble.db")
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an existing pre-archive production runs table without the archived_at column.
	if _, err := rawDB.Exec(`
		CREATE TABLE runs (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			parent_run_id TEXT NOT NULL DEFAULT '',
			depth INTEGER NOT NULL DEFAULT 0,
			label TEXT NOT NULL DEFAULT '',
			goal TEXT NOT NULL,
			sandbox_mode TEXT NOT NULL DEFAULT '',
			agent_cli TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'done',
			priority INTEGER NOT NULL DEFAULT 50,
			claimed_by TEXT NOT NULL DEFAULT '',
			worktree_path TEXT NOT NULL DEFAULT '',
			branch_name TEXT NOT NULL DEFAULT '',
			verify_cmd TEXT NOT NULL DEFAULT '',
			depends_on_json TEXT NOT NULL DEFAULT '[]',
			output TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			cost_usd REAL NOT NULL DEFAULT 0.0,
			duration_ms INTEGER NOT NULL DEFAULT 0,
			created_by TEXT NOT NULL DEFAULT 'human',
			started_at TEXT NOT NULL DEFAULT '',
			finished_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	rawDB.Close()

	st, err := Open(home)
	if err != nil {
		t.Fatalf("Open on legacy DB without archived_at failed: %v", err)
	}
	defer st.Close()
	if _, err := st.ListArchivedRuns(context.Background(), "", 10); err != nil {
		t.Fatalf("ListArchivedRuns after migration failed: %v", err)
	}
}
