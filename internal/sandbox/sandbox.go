package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/exposir/agent-ensemble/internal/store"
)

type Lease struct {
	Mode       store.SandboxMode
	WorkDir    string
	BranchName string
	RepoRoot   string
	ManagedWT  bool
}

// Prepare creates an isolated execution directory according to SandboxMode.
func Prepare(ctx context.Context, homeDir, projectPath, runID string, mode store.SandboxMode) (*Lease, error) {
	abs, err := filepath.Abs(projectPath)
	if err != nil {
		return nil, err
	}
	if mode == "" {
		mode = store.SandboxWorktree
	}
	if mode == store.SandboxReadonly || mode == store.SandboxNone {
		return &Lease{Mode: mode, WorkDir: abs, RepoRoot: abs}, nil
	}
	if !isGitRepo(ctx, abs) {
		return &Lease{Mode: mode, WorkDir: abs, RepoRoot: abs}, nil
	}

	wtRoot := filepath.Join(homeDir, "worktrees")
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		return nil, err
	}
	wtPath := filepath.Join(wtRoot, runID)
	branch := "ensemble/" + runID

	if st, err := os.Stat(wtPath); err == nil && st.IsDir() {
		return &Lease{
			Mode:       mode,
			WorkDir:    wtPath,
			BranchName: branch,
			RepoRoot:   abs,
			ManagedWT:  true,
		}, nil
	}

	cmd := exec.CommandContext(ctx, "git", "-C", abs, "worktree", "add", "-b", branch, wtPath, "HEAD")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		cmd2 := exec.CommandContext(ctx, "git", "-C", abs, "worktree", "add", "--detach", wtPath, "HEAD")
		stderr.Reset()
		cmd2.Stderr = &stderr
		if err2 := cmd2.Run(); err2 != nil {
			return nil, fmt.Errorf("git worktree add failed: %w: %s", err2, strings.TrimSpace(stderr.String()))
		}
		branch = ""
	}
	return &Lease{
		Mode:       mode,
		WorkDir:    wtPath,
		BranchName: branch,
		RepoRoot:   abs,
		ManagedWT:  true,
	}, nil
}

func (l *Lease) Cleanup(ctx context.Context) error {
	if l == nil || !l.ManagedWT || l.WorkDir == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, "git", "-C", l.RepoRoot, "worktree", "remove", "--force", l.WorkDir)
	return cmd.Run()
}

func (l *Lease) ChangedFiles(ctx context.Context) ([]string, error) {
	if l == nil || !isGitRepo(ctx, l.WorkDir) {
		return nil, nil
	}
	cmd := exec.CommandContext(ctx, "git", "-C", l.WorkDir, "status", "--porcelain")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var files []string
	for _, line := range strings.Split(string(out), "\n") {
		if len(line) < 4 {
			continue
		}
		f := strings.TrimSpace(line[3:])
		if idx := strings.Index(f, " -> "); idx >= 0 {
			f = f[idx+4:]
		}
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// BuildOrbStackArgs constructs hardened L2 container arguments mounting ONLY the worktree (zero host creds).
func BuildOrbStackArgs(workDir, image, shellCmd string) []string {
	if image == "" {
		image = "alpine:3.20"
	}
	return []string{
		"run", "--rm",
		"--network=none",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"-v", workDir + ":/workspace",
		"-w", "/workspace",
		image,
		"sh", "-lc", shellCmd,
	}
}

// ExecuteApprovedOnHost runs a human-approved command out-of-band on the host (with real host credentials)
// so sandboxes never need direct access to push/deploy secrets.
func ExecuteApprovedOnHost(ctx context.Context, dir, shellCmd string) (string, error) {
	if strings.TrimSpace(shellCmd) == "" {
		return "", nil
	}
	ectx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ectx, "sh", "-lc", shellCmd)
	if dir != "" {
		cmd.Dir = dir
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return strings.TrimSpace(buf.String()), err
}

func isGitRepo(ctx context.Context, dir string) bool {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--is-inside-work-tree")
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}
