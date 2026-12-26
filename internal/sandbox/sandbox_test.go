package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/exposir/agent-ensemble/internal/store"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	git("init", "-b", "main")
	git("config", "user.email", "test@local")
	git("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-m", "init")
	return dir
}

func TestWorktreeDiffLandCleanAndConflictSafety(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	repo := initTestRepo(t)

	// Safety invariant: never treat repo root itself as a managed worktree.
	if IsManagedWorktreePath(homeDir, repo) {
		t.Fatal("repo root must never be treated as a managed worktree")
	}
	if err := CleanWorktree(ctx, homeDir, repo, repo, "", true); err == nil {
		t.Fatal("expected CleanWorktree to refuse non-managed path")
	}

	lease, err := Prepare(ctx, homeDir, repo, "run_test1", store.SandboxWorktree)
	if err != nil {
		t.Fatalf("prepare worktree: %v", err)
	}
	if !IsManagedWorktreePath(homeDir, lease.WorkDir) {
		t.Fatalf("expected managed worktree path, got %s", lease.WorkDir)
	}

	// Modify tracked file AND create a brand-new untracked file without committing.
	if err := os.WriteFile(filepath.Join(lease.WorkDir, "base.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lease.WorkDir, "new_feature.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := InspectDiff(ctx, repo, lease.WorkDir, lease.BranchName, false)
	if err != nil {
		t.Fatalf("inspect diff: %v", err)
	}
	if !rep.Exists || !rep.HasChanges || rep.Uncommitted != 2 {
		t.Fatalf("unexpected diff report: %+v", rep)
	}
	if !strings.Contains(rep.Patch, "+v2") || !strings.Contains(rep.Patch, "new_feature.go") {
		t.Fatalf("expected patch to include both tracked and untracked file diffs, got:\n%s", rep.Patch)
	}

	// Non-forced clean must refuse while changes are unmerged.
	if err := CleanWorktree(ctx, homeDir, repo, lease.WorkDir, lease.BranchName, false); err == nil {
		t.Fatal("expected CleanWorktree without force to protect unmerged changes")
	}

	// Dirty target repo must block LandWorktree cleanly.
	dirtyPath := filepath.Join(repo, "dirty_local.txt")
	_ = os.WriteFile(dirtyPath, []byte("wip"), 0o644)
	if _, err := LandWorktree(ctx, homeDir, repo, lease.WorkDir, lease.BranchName, "land test", true); err == nil {
		t.Fatal("expected LandWorktree to refuse dirty target repository")
	}
	_ = os.Remove(dirtyPath)

	// Clean target repo: LandWorktree auto-commits worktree edits, merges into main, and cleans worktree.
	res, err := LandWorktree(ctx, homeDir, repo, lease.WorkDir, lease.BranchName, "feat: land run_test1", true)
	if err != nil {
		t.Fatalf("land worktree failed: %v", err)
	}
	if !res.FastForward || !res.Cleaned || res.CommitSHA == "" {
		t.Fatalf("unexpected land result: %+v", res)
	}
	gotNew, err := os.ReadFile(filepath.Join(repo, "new_feature.go"))
	if err != nil || string(gotNew) != "package main\n" {
		t.Fatalf("expected landed file in target repo, err=%v content=%q", err, string(gotNew))
	}
	if _, err := os.Stat(lease.WorkDir); !os.IsNotExist(err) {
		t.Fatalf("expected worktree directory cleaned up after land, err=%v", err)
	}

	// Verify merge conflict aborts cleanly without leaving target repo in conflicted state.
	lease2, err := Prepare(ctx, homeDir, repo, "run_conflict", store.SandboxWorktree)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(lease2.WorkDir, "base.txt"), []byte("from-worktree\n"), 0o644)

	// Advance main repo with conflicting edit on base.txt.
	_ = os.WriteFile(filepath.Join(repo, "base.txt"), []byte("from-main\n"), 0o644)
	if out, err := exec.Command("git", "-C", repo, "commit", "-am", "main conflict").CombinedOutput(); err != nil {
		t.Fatalf("commit conflict on main: %v %s", err, string(out))
	}

	if _, err := LandWorktree(ctx, homeDir, repo, lease2.WorkDir, lease2.BranchName, "conflicting land", true); err == nil {
		t.Fatal("expected merge conflict error")
	}
	if status, _ := gitOut(ctx, repo, "status", "--porcelain"); status != "" {
		t.Fatalf("expected target repo completely clean after aborted conflict merge, got:\n%s", status)
	}
	if err := CleanWorktree(ctx, homeDir, repo, lease2.WorkDir, lease2.BranchName, true); err != nil {
		t.Fatalf("force clean after conflict failed: %v", err)
	}

	// Verify SandboxNone on a git repository automatically upgrades to isolated worktree,
	// and protected branch tampering is detected + rolled back automatically.
	lease3, err := Prepare(ctx, homeDir, repo, "run_tamper", store.SandboxNone)
	if err != nil {
		t.Fatal(err)
	}
	if !lease3.ManagedWT || lease3.WorkDir == repo {
		t.Fatalf("expected SandboxNone on git repo upgraded to managed worktree, got %+v", lease3)
	}
	origMainSHA := lease3.ProtectedRefs["refs/heads/main"]
	if origMainSHA == "" {
		t.Fatal("expected refs/heads/main snapshotted")
	}

	// Create a rogue commit in worktree and directly overwrite refs/heads/main via raw update-ref.
	_ = os.WriteFile(filepath.Join(lease3.WorkDir, "rogue.txt"), []byte("tamper\n"), 0o644)
	_, _ = gitOut(ctx, lease3.WorkDir, "add", "rogue.txt")
	_, _ = gitOut(ctx, lease3.WorkDir, "commit", "-m", "rogue")
	rogueSHA, _ := gitOut(ctx, lease3.WorkDir, "rev-parse", "HEAD")
	_, _ = gitOut(ctx, repo, "update-ref", "refs/heads/main", rogueSHA)

	violations := lease3.VerifyAndRestoreProtectedBranches(ctx)
	if len(violations) == 0 {
		t.Fatal("expected tampering on refs/heads/main to be caught")
	}
	restoredSHA, _ := gitOut(ctx, repo, "rev-parse", "refs/heads/main")
	if restoredSHA != origMainSHA {
		t.Fatalf("expected refs/heads/main rolled back to %s, got %s", origMainSHA, restoredSHA)
	}
	_ = CleanWorktree(ctx, homeDir, repo, lease3.WorkDir, lease3.BranchName, true)

	// Regression: legitimate concurrent human commits on main during an active worktree run
	// must NEVER be falsely flagged or rolled back!
	lease4, err := Prepare(ctx, homeDir, repo, "run_innocent", store.SandboxWorktree)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(repo, "human_commit.txt"), []byte("by-human\n"), 0o644)
	_, _ = gitOut(ctx, repo, "add", "human_commit.txt")
	_, _ = gitOut(ctx, repo, "commit", "-m", "feat: legitimate human commit on main")
	humanMainSHA, _ := gitOut(ctx, repo, "rev-parse", "refs/heads/main")

	if v := lease4.VerifyAndRestoreProtectedBranches(ctx); len(v) != 0 {
		t.Fatalf("expected zero violations for external human commit on main, got: %v", v)
	}
	afterSHA, _ := gitOut(ctx, repo, "rev-parse", "refs/heads/main")
	if afterSHA != humanMainSHA {
		t.Fatalf("human commit on main was falsely rolled back! want %s got %s", humanMainSHA, afterSHA)
	}
	_ = CleanWorktree(ctx, homeDir, repo, lease4.WorkDir, lease4.BranchName, true)
}

func TestP2P3ConcurrentSharedPrepareWithBaseAndCommittedChangedFiles(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	repo := initTestRepo(t)

	// 1. 6 concurrent teammates attaching to the same shared team sandboxID must serialize cleanly via wtCreateMu.
	const workers = 6
	leases := make([]*Lease, workers)
	errs := make([]error, workers)
	done := make(chan int, workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			leases[idx], errs[idx] = PrepareWithBase(ctx, homeDir, repo, "run_shared_team", "HEAD", store.SandboxWorktree)
			done <- idx
		}(i)
	}
	for i := 0; i < workers; i++ {
		<-done
	}
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent PrepareWithBase[%d] failed: %v", i, errs[i])
		}
		if leases[i].WorkDir != leases[0].WorkDir || leases[i].BranchName != "ensemble/run_shared_team" {
			t.Fatalf("expected identical shared worktree across teammates, got %+v vs %+v", leases[i], leases[0])
		}
	}

	// 2. Commit a file on shared team branch, then spawn an --isolated sub-worktree branching from ensemble/run_shared_team.
	sharedLease := leases[0]
	if err := os.MkdirAll(filepath.Join(sharedLease.WorkDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedLease.WorkDir, "nested", "committed.go"), []byte("package nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = gitOut(ctx, sharedLease.WorkDir, "add", "nested/committed.go")
	_, _ = gitOut(ctx, sharedLease.WorkDir, "commit", "-m", "team base commit")

	if err := os.WriteFile(filepath.Join(sharedLease.WorkDir, "nested", "untracked.go"), []byte("package nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// ChangedFiles must include BOTH committed branch changes since BaseSHA AND untracked nested files (-uall).
	changed, err := sharedLease.ChangedFiles(ctx)
	if err != nil {
		t.Fatalf("ChangedFiles failed: %v", err)
	}
	joined := strings.Join(changed, ",")
	if !strings.Contains(joined, "nested/committed.go") || !strings.Contains(joined, "nested/untracked.go") {
		t.Fatalf("expected both committed and untracked nested files in ChangedFiles, got %v", changed)
	}

	isoLease, err := PrepareWithBase(ctx, homeDir, repo, "run_iso_child", sharedLease.BranchName, store.SandboxIsolated)
	if err != nil {
		t.Fatalf("isolated sub-worktree failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(isoLease.WorkDir, "nested", "committed.go")); err != nil {
		t.Fatalf("expected isolated sub-worktree branched from %s to inherit committed.go: %v", sharedLease.BranchName, err)
	}

	_ = CleanWorktree(ctx, homeDir, repo, isoLease.WorkDir, isoLease.BranchName, true)
	_ = CleanWorktree(ctx, homeDir, repo, sharedLease.WorkDir, sharedLease.BranchName, true)

	// Verify shared peercore/worktree five-state physical probe reports orphaned after cleanup.
	probe := ProbePhysical(repo, sharedLease.WorkDir, sharedLease.BranchName, false)
	if probe.State != "orphaned" {
		t.Fatalf("expected ProbePhysical orphaned after full cleanup, got %+v", probe)
	}
}

func TestProbePhysicalAllFiveStatesAndPackedRefs(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	_, _ = gitOut(ctx, repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = gitOut(ctx, repo, "add", "seed.txt")
	_, _ = gitOut(ctx, repo, "commit", "-m", "init")
	_, _ = gitOut(ctx, repo, "branch", "ensemble/packed-check")
	_, _ = gitOut(ctx, repo, "pack-refs", "--all", "--prune")

	if sha := ReadRepoHeadSHA(repo); len(sha) != 40 {
		t.Fatalf("ReadRepoHeadSHA = %q, want 40-char hex", sha)
	}
	if p := ProbePhysical(repo, "", "ensemble/packed-check", true); p.State != "cleaned" {
		t.Fatalf("cleaned state = %+v", p)
	}
	existingDir := t.TempDir()
	if p := ProbePhysical(repo, existingDir, "ensemble/packed-check", false); p.State != "pending" || !p.PathExists {
		t.Fatalf("pending state = %+v", p)
	}
	missingDir := filepath.Join(t.TempDir(), "absent-wt")
	if p := ProbePhysical(repo, missingDir, "ensemble/packed-check", false); p.State != "branch_only" || !p.BranchExists {
		t.Fatalf("packed-ref branch_only state = %+v", p)
	}
	_, _ = gitOut(ctx, repo, "branch", "-D", "ensemble/packed-check")
	if p := ProbePhysical(repo, missingDir, "ensemble/packed-check", false); p.State != "orphaned" {
		t.Fatalf("orphaned state = %+v", p)
	}
	if p := ProbePhysical(filepath.Join(t.TempDir(), "missing-repo"), missingDir, "ensemble/packed-check", false); p.State != "unknown" {
		t.Fatalf("unknown state = %+v", p)
	}
}
