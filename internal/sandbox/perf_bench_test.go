package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/exposir/agent-ensemble/internal/store"
)

func TestPureGoGitPackedRefsAndWorktreeResolution(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	repo := initTestRepo(t)

	// Force refs into .git/packed-refs (`git pack-refs --all`) to verify pure-Go packed-refs parser!
	if _, err := gitOut(ctx, repo, "pack-refs", "--all"); err != nil {
		t.Fatalf("git pack-refs failed: %v", err)
	}

	snaps := snapshotProtectedRefs(ctx, repo)
	if snaps["refs/heads/main"] == "" {
		t.Fatalf("expected pure-Go snapshotProtectedRefs to resolve packed refs/heads/main, got %+v", snaps)
	}

	lease, err := Prepare(ctx, homeDir, repo, "run_packed_check", store.SandboxWorktree)
	if err != nil {
		t.Fatalf("prepare worktree on packed-refs repo: %v", err)
	}
	defer func() { _ = CleanWorktree(ctx, homeDir, repo, lease.WorkDir, lease.BranchName, true) }()

	// Linked worktree (.git file + commondir) must resolve cleanly in pure Go with zero violations.
	if v := lease.VerifyAndRestoreProtectedBranches(ctx); len(v) != 0 {
		t.Fatalf("expected zero violations on linked worktree, got %v", v)
	}

	// Fast zero-change InspectDiff short-circuit on untouched worktree.
	rep, err := InspectDiff(ctx, repo, lease.WorkDir, lease.BranchName, true)
	if err != nil || !rep.Exists || rep.HasChanges {
		t.Fatalf("expected clean zero-change short-circuit report, got %+v err=%v", rep, err)
	}
}

func BenchmarkPureGoProtectedRefSnapshotAndVerify(b *testing.B) {
	ctx := context.Background()
	dir := b.TempDir()
	dotGit := filepath.Join(dir, ".git")
	_ = os.MkdirAll(filepath.Join(dotGit, "refs", "heads"), 0o755)
	const fakeSHA = "0123456789abcdef0123456789abcdef01234567"
	_ = os.WriteFile(filepath.Join(dotGit, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dotGit, "refs", "heads", "main"), []byte(fakeSHA+"\n"), 0o644)

	lease := &Lease{
		Mode:          store.SandboxReadonly,
		WorkDir:       dir,
		RepoRoot:      dir,
		ProtectedRefs: snapshotProtectedRefs(ctx, dir),
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snaps := snapshotProtectedRefs(ctx, dir)
		if snaps["refs/heads/main"] != fakeSHA {
			b.Fatal("bad sha")
		}
		if v := lease.VerifyAndRestoreProtectedBranches(ctx); len(v) != 0 {
			b.Fatal("unexpected violation")
		}
	}
}

func BenchmarkProbePhysicalFiveStateViaPeerCore(b *testing.B) {
	dir := b.TempDir()
	dotGit := filepath.Join(dir, ".git")
	_ = os.MkdirAll(filepath.Join(dotGit, "refs", "heads"), 0o755)
	const fakeSHA = "0123456789abcdef0123456789abcdef01234567"
	_ = os.WriteFile(filepath.Join(dotGit, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dotGit, "packed-refs"), []byte(fakeSHA+" refs/heads/ensemble/bench\n"), 0o644)
	missingWT := filepath.Join(b.TempDir(), "gone-wt")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p := ProbePhysical(dir, missingWT, "ensemble/bench", false)
		if p.State != "branch_only" {
			b.Fatalf("unexpected probe state: %+v", p)
		}
	}
}
