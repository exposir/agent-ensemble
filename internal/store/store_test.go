package store

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestAtomicClaimRespectsDepsAndMaxParallel(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{
		Name:        "demo",
		Path:        t.TempDir(),
		MaxParallel: 2,
		MaxDepth:    2,
	})
	if err != nil {
		t.Fatalf("upsert project: %v", err)
	}

	t1, err := st.CreateTask(ctx, Task{ProjectID: proj.ID, Title: "base-1", Description: "d1", Priority: 80})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := st.CreateTask(ctx, Task{ProjectID: proj.ID, Title: "base-2", Description: "d2", Priority: 60})
	if err != nil {
		t.Fatal(err)
	}
	t3, err := st.CreateTask(ctx, Task{ProjectID: proj.ID, Title: "base-3", Description: "d3", Priority: 40})
	if err != nil {
		t.Fatal(err)
	}
	tDep, err := st.CreateTask(ctx, Task{ProjectID: proj.ID, Title: "after-1", Description: "d4", Priority: 99, DependsOn: []string{t1.ID}})
	if err != nil {
		t.Fatal(err)
	}

	// Concurrent claims should honor max_parallel=2 and never double-claim the same task or claim tDep early.
	var wg sync.WaitGroup
	claimed := make(chan string, 10)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			got, err := st.ClaimNextTask(ctx, NewID("w"))
			if err != nil {
				t.Errorf("claim err: %v", err)
				return
			}
			if got != nil {
				claimed <- got.ID
			}
		}(i)
	}
	wg.Wait()
	close(claimed)

	seen := map[string]bool{}
	for id := range claimed {
		if seen[id] {
			t.Fatalf("double claimed task %s", id)
		}
		if id == tDep.ID {
			t.Fatalf("claimed dependent task %s before dependency finished", tDep.ID)
		}
		seen[id] = true
	}
	if len(seen) != 2 {
		t.Fatalf("expected 2 claimed tasks due to max_parallel=2, got %d (%v)", len(seen), seen)
	}
	if !seen[t1.ID] || !seen[t2.ID] {
		t.Fatalf("expected highest priority ready tasks %s and %s, got %v", t1.ID, t2.ID, seen)
	}

	// Complete t1 -> now tDep (priority 99) should be claimed ahead of t3 (priority 40).
	if err := st.UpdateTaskState(ctx, t1.ID, TaskDone, "ok", "ref", "", ""); err != nil {
		t.Fatal(err)
	}
	next, err := st.ClaimNextTask(ctx, "w-next")
	if err != nil || next == nil {
		t.Fatalf("expected dependent task to become claimable, got %v err=%v", next, err)
	}
	if next.ID != tDep.ID {
		t.Fatalf("expected tDep (%s), got %s (t3=%s)", tDep.ID, next.ID, t3.ID)
	}
}

func TestMemoryProvenanceAndStateMarkdown(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{Name: "alpha", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	// Missing source_ref must fail.
	if _, err := st.AddMemory(ctx, MemoryItem{ProjectID: proj.ID, Category: MemoryFact, Content: "unverified"}); err == nil {
		t.Fatal("expected error when source_ref is empty")
	}

	if _, err := st.AddMemory(ctx, MemoryItem{
		ProjectID: proj.ID,
		Category:  MemoryPitfall,
		Content:   "Always run go test -race before merge",
		SourceRef: "Makefile:16",
		CreatedBy: "ens_test",
	}); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(st.StateFilePath(proj.Name))
	if err != nil {
		t.Fatalf("expected STATE.md to be materialized: %v", err)
	}
	md := string(b)
	if !strings.Contains(md, "Always run go test -race before merge") || !strings.Contains(md, "Makefile:16") {
		t.Fatalf("STATE.md missing content or provenance:\n%s", md)
	}
}

func TestEscalationDecisionUnblocksTaskAndPostsDecision(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{Name: "beta", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(ctx, Task{ProjectID: proj.ID, Title: "deploy step", Description: "wait", Status: TaskBlocked})
	if err != nil {
		t.Fatal(err)
	}
	esc, err := st.CreateEscalation(ctx, Escalation{
		ProjectID:   proj.ID,
		TaskID:      task.ID,
		Category:    "external_write",
		Title:       "Approve git push?",
		Context:     "Ready to push branch",
		Recommended: "A",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := st.DecideEscalation(ctx, esc.ID, EscalationApproved, "A", "go ahead"); err != nil {
		t.Fatal(err)
	}

	updated, err := st.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != TaskPending {
		t.Fatalf("expected task to return to pending after approval, got %s", updated.Status)
	}
	if !strings.Contains(updated.Description, "[HUMAN DECISION") {
		t.Fatalf("expected human decision appended to task description, got %q", updated.Description)
	}

	posts, err := st.ListPosts(ctx, proj.ID, "decisions", PostDecision, 0, 10)
	if err != nil || len(posts) != 1 {
		t.Fatalf("expected 1 decision post on board, got %d err=%v", len(posts), err)
	}
}

func TestPostMentionsAndSchedules(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	proj, err := st.UpsertProject(ctx, Project{Name: "gamma", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PostMessage(ctx, Post{ProjectID: proj.ID, Kind: "chatter", Body: "hi"}); err == nil {
		t.Fatal("expected invalid post kind to be rejected")
	}
	p, err := st.PostMessage(ctx, Post{
		ProjectID: proj.ID,
		Kind:      PostHandoff,
		Body:      "Please audit @reviewer and notify @gamma:verifier",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Mentions) != 2 {
		t.Fatalf("expected 2 mentions, got %v", p.Mentions)
	}

	sc, err := st.CreateSchedule(ctx, Schedule{
		ProjectID:   proj.ID,
		Name:        "hourly",
		IntervalSec: 3600,
		Prompt:      "check status",
		NextRunAt:   time.Now().UTC().Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	due, err := st.PopDueSchedules(ctx, time.Now().UTC())
	if err != nil || len(due) != 1 || due[0].ID != sc.ID {
		t.Fatalf("expected 1 due schedule, got %v err=%v", due, err)
	}
	dueAgain, _ := st.PopDueSchedules(ctx, time.Now().UTC())
	if len(dueAgain) != 0 {
		t.Fatalf("expected 0 due schedules after advancing next_run_at, got %d", len(dueAgain))
	}
}
