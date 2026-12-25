// [INPUT]: 依赖文件系统 .git 元数据（HEAD/commondir/packed-refs）与 git worktree/merge 子进程命令
// [OUTPUT]: 导出 Prepare、Cleanup、InspectDiff、LandWorktree、CleanWorktree、ExecuteApprovedOnHost 与纯 Go ReadRepoHeadSHA
// [POS]: internal/sandbox 的物理隔离层，提供共享团队分支、独立子工作树、只读视图、零子进程 HEAD 传感与本地合并落地能力
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/exposir/agent-ensemble/internal/store"
)

var wtCreateMu sync.Mutex

type Lease struct {
	Mode          store.SandboxMode
	WorkDir       string
	BranchName    string
	RepoRoot      string
	BaseSHA       string
	ManagedWT     bool
	ProtectedRefs map[string]string
}

func isHexSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// resolveGitDirs locates the active gitDir (worktree-specific) and commonDir (shared refs/objects)
// in pure Go (~10µs) without spawning `git rev-parse` subprocesses (~70ms each under macOS EDR).
func resolveGitDirs(dir string) (gitDir, commonDir string, ok bool) {
	if dir == "" {
		return "", "", false
	}
	cur, err := filepath.Abs(dir)
	if err != nil {
		return "", "", false
	}
	for depth := 0; depth < 24; depth++ {
		dotGit := filepath.Join(cur, ".git")
		if st, err := os.Stat(dotGit); err == nil {
			if st.IsDir() {
				gd := dotGit
				cd := dotGit
				if b, cerr := os.ReadFile(filepath.Join(gd, "commondir")); cerr == nil {
					rel := strings.TrimSpace(string(b))
					if rel != "" {
						if !filepath.IsAbs(rel) {
							rel = filepath.Clean(filepath.Join(gd, rel))
						}
						cd = rel
					}
				}
				if _, herr := os.Stat(filepath.Join(gd, "HEAD")); herr == nil {
					return gd, cd, true
				}
			} else {
				b, rerr := os.ReadFile(dotGit)
				if rerr == nil {
					line := strings.TrimSpace(string(b))
					if strings.HasPrefix(line, "gitdir:") {
						gd := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
						if !filepath.IsAbs(gd) {
							gd = filepath.Clean(filepath.Join(cur, gd))
						}
						cd := gd
						if cb, cerr := os.ReadFile(filepath.Join(gd, "commondir")); cerr == nil {
							rel := strings.TrimSpace(string(cb))
							if rel != "" {
								if !filepath.IsAbs(rel) {
									rel = filepath.Clean(filepath.Join(gd, rel))
								}
								cd = rel
							}
						}
						if _, herr := os.Stat(filepath.Join(gd, "HEAD")); herr == nil {
							return gd, cd, true
						}
					}
				}
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "", "", false
}

func readRefSHAPure(commonDir, ref string) string {
	curRef := strings.TrimSpace(ref)
	for hop := 0; hop < 5 && curRef != ""; hop++ {
		if isHexSHA(curRef) {
			return strings.ToLower(curRef)
		}
		loosePath := filepath.Join(commonDir, filepath.FromSlash(curRef))
		if b, err := os.ReadFile(loosePath); err == nil {
			val := strings.TrimSpace(string(b))
			if strings.HasPrefix(val, "ref:") {
				curRef = strings.TrimSpace(strings.TrimPrefix(val, "ref:"))
				continue
			}
			if isHexSHA(val) {
				return strings.ToLower(val)
			}
		}
		if pb, err := os.ReadFile(filepath.Join(commonDir, "packed-refs")); err == nil {
			for _, line := range strings.Split(string(pb), "\n") {
				line = strings.TrimSpace(line)
				if line == "" || line[0] == '#' || line[0] == '^' {
					continue
				}
				sha, name, found := strings.Cut(line, " ")
				if found && strings.TrimSpace(name) == curRef && isHexSHA(sha) {
					return strings.ToLower(sha)
				}
			}
		}
		break
	}
	return ""
}

func readHeadPure(dir string) (symRef, sha, commonDir string, ok bool) {
	gd, cd, found := resolveGitDirs(dir)
	if !found {
		return "", "", "", false
	}
	b, err := os.ReadFile(filepath.Join(gd, "HEAD"))
	if err != nil {
		return "", "", cd, false
	}
	val := strings.TrimSpace(string(b))
	if strings.HasPrefix(val, "ref:") {
		sym := strings.TrimSpace(strings.TrimPrefix(val, "ref:"))
		return sym, readRefSHAPure(cd, sym), cd, true
	}
	if isHexSHA(val) {
		return "", strings.ToLower(val), cd, true
	}
	return "", "", cd, true
}

// ReadRepoHeadSHA resolves a Git repository's current HEAD commit SHA in pure Go
// (zero git subprocesses, <0.05ms) for zero-token git_change autopilot sensors.
func ReadRepoHeadSHA(repoRoot string) string {
	_, sha, _, ok := readHeadPure(repoRoot)
	if !ok {
		return ""
	}
	return sha
}

func snapshotProtectedRefs(_ context.Context, repoRoot string) map[string]string {
	refs := make(map[string]string)
	curRef, _, commonDir, ok := readHeadPure(repoRoot)
	if !ok {
		return refs
	}
	candidates := []string{
		"refs/heads/main",
		"refs/heads/master",
		"refs/heads/prod",
		"refs/heads/production",
	}
	if strings.HasPrefix(curRef, "refs/heads/") && !strings.HasPrefix(curRef, "refs/heads/ensemble/") {
		candidates = append(candidates, curRef)
	}
	for _, ref := range candidates {
		if sha := readRefSHAPure(commonDir, ref); sha != "" {
			refs[ref] = sha
		}
	}
	return refs
}

// VerifyAndRestoreProtectedBranches checks out-of-band in pure Go (~30µs, zero subprocesses on clean runs)
// that the worker did NOT tamper with protected branches (main/master/prod). Only spawns `git update-ref`
// in the rare event tampering actually occurred.
func (l *Lease) VerifyAndRestoreProtectedBranches(ctx context.Context) []string {
	if l == nil || len(l.ProtectedRefs) == 0 || l.RepoRoot == "" {
		return nil
	}
	_, _, repoCommonDir, ok := readHeadPure(l.RepoRoot)
	if !ok {
		return nil
	}
	var violations []string

	var wtHEAD string
	if l.ManagedWT && l.WorkDir != "" {
		if wtRef, headSHA, _, wtOK := readHeadPure(l.WorkDir); wtOK {
			wtHEAD = headSHA
			if wtRef != "" {
				if _, isProtected := l.ProtectedRefs[wtRef]; isProtected {
					violations = append(violations, fmt.Sprintf("worktree switched to protected branch %s", wtRef))
				}
			}
		}
	}

	for ref, origSHA := range l.ProtectedRefs {
		curSHA := readRefSHAPure(repoCommonDir, ref)
		if curSHA == "" {
			_, _ = gitOut(ctx, l.RepoRoot, "update-ref", ref, origSHA)
			violations = append(violations, fmt.Sprintf("%s (deleted -> restored %s)", ref, shortSHA(origSHA)))
			continue
		}
		if curSHA == origSHA {
			continue
		}
		workerCaused := false
		if l.ManagedWT {
			if wtHEAD != "" && wtHEAD != origSHA && wtHEAD == curSHA {
				workerCaused = true
			}
		} else if l.Mode == store.SandboxReadonly {
			workerCaused = false
		}
		if workerCaused {
			_, _ = gitOut(ctx, l.RepoRoot, "update-ref", ref, origSHA)
			violations = append(violations, fmt.Sprintf("%s (expected %s, got %s -> rolled back)", ref, shortSHA(origSHA), shortSHA(curSHA)))
		}
	}
	return violations
}

func shortSHA(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	if s == "" {
		return "deleted"
	}
	return s
}

// Prepare creates an isolated execution directory according to SandboxMode.
// On real Git repositories, SandboxNone is automatically upgraded to SandboxWorktree
// so autonomous agents never mutate the main working tree directly.
func Prepare(ctx context.Context, homeDir, projectPath, runID string, mode store.SandboxMode) (*Lease, error) {
	return PrepareWithBase(ctx, homeDir, projectPath, runID, "HEAD", mode)
}

// PrepareWithBase creates or attaches to a managed git worktree keyed by sandboxID,
// branching from baseRef (falling back to HEAD if baseRef does not exist yet).
// Serialized via wtCreateMu so concurrent teammates sharing a team-scoped sandboxID
// attach cleanly without racing on `git worktree add`.
func PrepareWithBase(ctx context.Context, homeDir, projectPath, sandboxID, baseRef string, mode store.SandboxMode) (*Lease, error) {
	abs, err := filepath.Abs(projectPath)
	if err != nil {
		return nil, err
	}
	gitRepo := isGitRepo(ctx, abs)
	if mode == "" || (mode == store.SandboxNone && gitRepo) {
		mode = store.SandboxWorktree
	}
	if mode == store.SandboxIsolated {
		mode = store.SandboxWorktree
	}
	snaps := snapshotProtectedRefs(ctx, abs)
	if mode == store.SandboxReadonly || mode == store.SandboxNone {
		return &Lease{Mode: mode, WorkDir: abs, RepoRoot: abs, ProtectedRefs: snaps}, nil
	}
	if !gitRepo {
		return &Lease{Mode: mode, WorkDir: abs, RepoRoot: abs}, nil
	}

	wtCreateMu.Lock()
	defer wtCreateMu.Unlock()

	wtRoot := filepath.Join(homeDir, "worktrees")
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		return nil, err
	}
	wtPath := filepath.Join(wtRoot, sandboxID)
	branch := "ensemble/" + sandboxID

	_, headSHA, commonDir, _ := readHeadPure(abs)
	baseSHA := headSHA
	if st, err := os.Stat(wtPath); err == nil && st.IsDir() {
		return &Lease{
			Mode:          mode,
			WorkDir:       wtPath,
			BranchName:    branch,
			RepoRoot:      abs,
			BaseSHA:       baseSHA,
			ManagedWT:     true,
			ProtectedRefs: snaps,
		}, nil
	}

	startPoint := strings.TrimSpace(baseRef)
	if startPoint == "" || startPoint == "HEAD" {
		startPoint = "HEAD"
	} else {
		refCand := startPoint
		if !strings.HasPrefix(refCand, "refs/") {
			refCand = "refs/heads/" + refCand
		}
		if spSHA := readRefSHAPure(commonDir, refCand); spSHA != "" {
			baseSHA = spSHA
		} else if spSHA2, serr := gitOut(ctx, abs, "rev-parse", "--verify", "-q", startPoint); serr == nil && spSHA2 != "" {
			baseSHA = spSHA2
		} else {
			startPoint = "HEAD"
		}
	}

	cmd := gitCmd(ctx, abs, "worktree", "add", "-b", branch, wtPath, startPoint)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// Branch ensemble/<sandboxID> may already exist from a prior cleaned worktree; try attaching it before detaching.
		cmdExisting := gitCmd(ctx, abs, "worktree", "add", wtPath, branch)
		if errEx := cmdExisting.Run(); errEx != nil {
			cmd2 := gitCmd(ctx, abs, "worktree", "add", "--detach", wtPath, startPoint)
			stderr.Reset()
			cmd2.Stderr = &stderr
			if err2 := cmd2.Run(); err2 != nil {
				return nil, fmt.Errorf("git worktree add failed: %w: %s", err2, strings.TrimSpace(stderr.String()))
			}
			branch = ""
		}
	}
	return &Lease{
		Mode:          mode,
		WorkDir:       wtPath,
		BranchName:    branch,
		RepoRoot:      abs,
		BaseSHA:       baseSHA,
		ManagedWT:     true,
		ProtectedRefs: snaps,
	}, nil
}

func (l *Lease) Cleanup(ctx context.Context) error {
	if l == nil || !l.ManagedWT || l.WorkDir == "" {
		return nil
	}
	cmd := gitCmd(ctx, l.RepoRoot, "worktree", "remove", "--force", l.WorkDir)
	return cmd.Run()
}

func (l *Lease) ChangedFiles(ctx context.Context) ([]string, error) {
	if l == nil || !isGitRepo(ctx, l.WorkDir) {
		return nil, nil
	}
	seen := make(map[string]struct{})
	var files []string
	addFile := func(raw string) {
		f := strings.TrimSpace(raw)
		if f == "" {
			return
		}
		if _, ok := seen[f]; !ok {
			seen[f] = struct{}{}
			files = append(files, f)
		}
	}

	cmd := gitCmd(ctx, l.WorkDir, "status", "--porcelain", "-uall")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if len(line) < 4 {
			continue
		}
		f := strings.TrimSpace(line[3:])
		if idx := strings.Index(f, " -> "); idx >= 0 {
			f = f[idx+4:]
		}
		addFile(f)
	}

	if l.ManagedWT && l.BaseSHA != "" {
		_, wtHEAD, _, wtOK := readHeadPure(l.WorkDir)
		if !wtOK || wtHEAD != l.BaseSHA {
			if diffOut, derr := gitOut(ctx, l.WorkDir, "diff", "--name-only", l.BaseSHA+"...HEAD"); derr == nil && diffOut != "" {
				for _, line := range strings.Split(diffOut, "\n") {
					addFile(line)
				}
			}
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

func isGitRepo(_ context.Context, dir string) bool {
	_, _, ok := resolveGitDirs(dir)
	return ok
}

// IsManagedWorktreePath ensures cleanup/land operations strictly touch directories inside
// <homeDir>/worktrees/<runID> and can NEVER delete or mutate a project's root repository.
func IsManagedWorktreePath(homeDir, workDir string) bool {
	if homeDir == "" || workDir == "" {
		return false
	}
	rootAbs, err1 := filepath.Abs(filepath.Join(homeDir, "worktrees"))
	wtAbs, err2 := filepath.Abs(workDir)
	if err1 != nil || err2 != nil {
		return false
	}
	prefix := rootAbs + string(filepath.Separator)
	return strings.HasPrefix(wtAbs, prefix) && wtAbs != rootAbs
}

type DiffReport struct {
	WorkDir      string   `json:"work_dir"`
	BranchName   string   `json:"branch_name,omitempty"`
	BaseRef      string   `json:"base_ref,omitempty"`
	CommitsAhead int      `json:"commits_ahead"`
	Uncommitted  int      `json:"uncommitted"`
	ChangedFiles []string `json:"changed_files"`
	Stat         string   `json:"stat"`
	Patch        string   `json:"patch,omitempty"`
	HasChanges   bool     `json:"has_changes"`
	Exists       bool     `json:"exists"`
}

type LandResult struct {
	CommitSHA       string `json:"commit_sha"`
	FastForward     bool   `json:"fast_forward"`
	AlreadyUpToDate bool   `json:"already_up_to_date"`
	Cleaned         bool   `json:"cleaned"`
}

// gitCmd builds a git subprocess with inherited repository-selection variables stripped.
// Hooks such as pre-commit export GIT_INDEX_FILE=.git/index; passing that into `git -C <other repo>`
// makes git resolve the relative path inside linked worktrees (where .git is a file) and fail with ENOTDIR.
func gitCmd(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	env := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
			"GIT_PREFIX", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES":
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = env
	return cmd
}

func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := gitCmd(ctx, dir, args...)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// InspectDiff inspects both committed branch changes (relative to merge-base with repoRoot HEAD)
// and uncommitted/untracked files inside workDir.
func InspectDiff(ctx context.Context, repoRoot, workDir, branchName string, statOnly bool) (DiffReport, error) {
	rep := DiffReport{
		WorkDir:    workDir,
		BranchName: branchName,
	}
	if workDir == "" {
		return rep, nil
	}
	if st, err := os.Stat(workDir); err != nil || !st.IsDir() {
		return rep, nil
	}
	rep.Exists = true
	_, wtSHA, _, wtOK := readHeadPure(workDir)
	if !wtOK {
		return rep, nil
	}

	porcelain, _ := gitOut(ctx, workDir, "status", "--porcelain", "-uall")
	if porcelain != "" {
		for _, line := range strings.Split(porcelain, "\n") {
			if strings.TrimSpace(line) != "" {
				rep.Uncommitted++
			}
		}
	}

	// Ultra-fast zero-change short-circuit for statOnly / worktree GC checks:
	// When workDir HEAD equals repoRoot HEAD (pure Go ~15µs) and status is clean, 0 more git execs needed!
	if repoRoot != "" {
		if _, repoSHA, _, rOK := readHeadPure(repoRoot); rOK && repoSHA != "" && wtSHA == repoSHA && rep.Uncommitted == 0 {
			rep.BaseRef = repoSHA
			rep.HasChanges = false
			return rep, nil
		}
	}

	baseRef := "HEAD"
	if repoRoot != "" && isGitRepo(ctx, repoRoot) {
		if _, repoSHA, _, rOK := readHeadPure(repoRoot); rOK && repoSHA != "" {
			if mb, err := gitOut(ctx, workDir, "merge-base", "HEAD", repoSHA); err == nil && mb != "" {
				baseRef = mb
			}
		}
	}
	rep.BaseRef = baseRef

	if wtSHA != "" && baseRef != "HEAD" && wtSHA == baseRef {
		rep.CommitsAhead = 0
	} else if cntStr, err := gitOut(ctx, workDir, "rev-list", "--count", baseRef+"..HEAD"); err == nil {
		rep.CommitsAhead, _ = strconv.Atoi(cntStr)
	}

	seenFiles := map[string]bool{}
	var changed []string
	addFile := func(f string) {
		f = strings.TrimSpace(f)
		if f != "" && !seenFiles[f] {
			seenFiles[f] = true
			changed = append(changed, f)
		}
	}

	if names, err := gitOut(ctx, workDir, "diff", "--name-only", baseRef); err == nil && names != "" {
		for _, f := range strings.Split(names, "\n") {
			addFile(f)
		}
	}
	untrackedOut, _ := gitOut(ctx, workDir, "ls-files", "--others", "--exclude-standard")
	var untracked []string
	if untrackedOut != "" {
		for _, f := range strings.Split(untrackedOut, "\n") {
			f = strings.TrimSpace(f)
			if f != "" {
				untracked = append(untracked, f)
				addFile(f)
			}
		}
	}
	rep.ChangedFiles = changed

	statText, _ := gitOut(ctx, workDir, "diff", "--stat", baseRef)
	if len(untracked) > 0 {
		var ub strings.Builder
		if statText != "" {
			ub.WriteString(statText)
			ub.WriteByte('\n')
		}
		for _, f := range untracked {
			fmt.Fprintf(&ub, " %s (untracked new file)\n", f)
		}
		statText = strings.TrimSpace(ub.String())
	}
	rep.Stat = statText
	rep.HasChanges = rep.CommitsAhead > 0 || rep.Uncommitted > 0 || len(rep.ChangedFiles) > 0

	if !statOnly && rep.HasChanges {
		var patchBuf strings.Builder
		if diffText, err := gitOut(ctx, workDir, "diff", baseRef); err == nil && diffText != "" {
			patchBuf.WriteString(diffText)
		}
		// Include preview of untracked files so newly created files are visible before commit.
		for i, f := range untracked {
			if i >= 20 || patchBuf.Len() > 192*1024 {
				fmt.Fprintf(&patchBuf, "\n... (%d more untracked files omitted)\n", len(untracked)-i)
				break
			}
			full := filepath.Join(workDir, f)
			b, err := os.ReadFile(full)
			if err != nil {
				continue
			}
			if bytes.IndexByte(b, 0) >= 0 {
				fmt.Fprintf(&patchBuf, "\ndiff --git a/%s b/%s\nnew binary file (%d bytes)\n", f, f, len(b))
				continue
			}
			if len(b) > 16*1024 {
				b = append(b[:16*1024], []byte("\n... (truncated)")...)
			}
			if patchBuf.Len() > 0 {
				patchBuf.WriteByte('\n')
			}
			fmt.Fprintf(&patchBuf, "diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n", f, f, f)
			for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
				patchBuf.WriteByte('+')
				patchBuf.WriteString(line)
				patchBuf.WriteByte('\n')
			}
		}
		patchStr := strings.TrimSpace(patchBuf.String())
		const maxPatch = 256 * 1024
		if len(patchStr) > maxPatch {
			patchStr = patchStr[:maxPatch] + "\n... (diff truncated at 256KB)"
		}
		rep.Patch = patchStr
	}
	return rep, nil
}

// LandWorktree commits any uncommitted work inside an isolated managed worktree, verifies the
// target repository has a clean working tree, and merges (fast-forward preferred) into repoRoot.
// On merge conflict, it aborts cleanly so repoRoot is never left in a dirty state.
func LandWorktree(ctx context.Context, homeDir, repoRoot, workDir, branchName, commitMsg string, cleanup bool) (LandResult, error) {
	if !IsManagedWorktreePath(homeDir, workDir) {
		return LandResult{}, fmt.Errorf("run does not have an isolated managed worktree (%s)", workDir)
	}
	if st, err := os.Stat(workDir); err != nil || !st.IsDir() {
		return LandResult{}, fmt.Errorf("worktree directory no longer exists: %s", workDir)
	}
	if !isGitRepo(ctx, repoRoot) {
		return LandResult{}, fmt.Errorf("target workspace is not a git repository: %s", repoRoot)
	}

	// Never clobber uncommitted human changes in the target workspace.
	if dirty, err := gitOut(ctx, repoRoot, "status", "--porcelain"); err != nil {
		return LandResult{}, err
	} else if dirty != "" {
		return LandResult{}, fmt.Errorf("target workspace %s has uncommitted changes; commit or stash them before landing", repoRoot)
	}

	if strings.TrimSpace(commitMsg) == "" {
		commitMsg = "feat(ensemble): land changes from " + filepath.Base(workDir)
	}

	// Auto-commit any uncommitted/untracked edits inside the agent's worktree first.
	if wtDirty, _ := gitOut(ctx, workDir, "status", "--porcelain"); wtDirty != "" {
		if _, err := gitOut(ctx, workDir, "add", "-A"); err != nil {
			return LandResult{}, fmt.Errorf("stage worktree changes: %w", err)
		}
		if _, err := gitOut(ctx, workDir, "-c", "user.name=Agent Ensemble", "-c", "user.email=ensemble@local", "commit", "-m", commitMsg); err != nil {
			return LandResult{}, fmt.Errorf("commit worktree changes: %w", err)
		}
	}

	wtSHA, err := gitOut(ctx, workDir, "rev-parse", "HEAD")
	if err != nil {
		return LandResult{}, err
	}
	repoSHA, err := gitOut(ctx, repoRoot, "rev-parse", "HEAD")
	if err != nil {
		return LandResult{}, err
	}

	// Check if wtSHA is already an ancestor of repoSHA (nothing new to merge).
	if wtSHA == repoSHA || gitCmd(ctx, repoRoot, "merge-base", "--is-ancestor", wtSHA, repoSHA).Run() == nil {
		res := LandResult{CommitSHA: repoSHA, AlreadyUpToDate: true}
		if cleanup {
			if err := CleanWorktree(ctx, homeDir, repoRoot, workDir, branchName, true); err == nil {
				res.Cleaned = true
			}
		}
		return res, nil
	}

	mergeRef := branchName
	if mergeRef == "" {
		mergeRef = wtSHA
	}

	ffOK := false
	if _, err := gitOut(ctx, repoRoot, "merge", "--ff-only", mergeRef); err == nil {
		ffOK = true
	} else {
		if _, merr := gitOut(ctx, repoRoot, "-c", "user.name=Agent Ensemble", "-c", "user.email=ensemble@local", "merge", "--no-edit", "-m", commitMsg, mergeRef); merr != nil {
			_, _ = gitOut(ctx, repoRoot, "merge", "--abort")
			return LandResult{}, fmt.Errorf("merge conflict landing %s into %s (aborted cleanly): %w", mergeRef, repoRoot, merr)
		}
	}

	landedSHA, _ := gitOut(ctx, repoRoot, "rev-parse", "HEAD")
	res := LandResult{
		CommitSHA:   landedSHA,
		FastForward: ffOK,
	}
	if cleanup {
		if err := CleanWorktree(ctx, homeDir, repoRoot, workDir, branchName, true); err == nil {
			res.Cleaned = true
		}
	}
	return res, nil
}

// CleanWorktree safely removes a managed worktree (and its local ensemble/<runID> branch).
// Unless force is true, it refuses to delete a worktree that still has uncommitted or unmerged changes.
func CleanWorktree(ctx context.Context, homeDir, repoRoot, workDir, branchName string, force bool) error {
	if !IsManagedWorktreePath(homeDir, workDir) {
		return fmt.Errorf("refusing to clean non-managed path: %s", workDir)
	}
	if st, err := os.Stat(workDir); err == nil && st.IsDir() {
		if !force {
			rep, err := InspectDiff(ctx, repoRoot, workDir, branchName, true)
			if err == nil && (rep.Uncommitted > 0 || rep.CommitsAhead > 0) {
				return fmt.Errorf("worktree %s still has unmerged changes (%d uncommitted, %d commits ahead); land first or pass --force",
					filepath.Base(workDir), rep.Uncommitted, rep.CommitsAhead)
			}
		}
		if repoRoot != "" && isGitRepo(ctx, repoRoot) {
			if _, err := gitOut(ctx, repoRoot, "worktree", "remove", "--force", workDir); err != nil {
				_ = os.RemoveAll(workDir)
				_, _ = gitOut(ctx, repoRoot, "worktree", "prune")
			}
		} else {
			_ = os.RemoveAll(workDir)
		}
	} else if repoRoot != "" && isGitRepo(ctx, repoRoot) {
		_, _ = gitOut(ctx, repoRoot, "worktree", "prune")
	}

	if branchName != "" && strings.HasPrefix(branchName, "ensemble/") && repoRoot != "" && isGitRepo(ctx, repoRoot) {
		flag := "-d"
		if force {
			flag = "-D"
		}
		_, _ = gitOut(ctx, repoRoot, "branch", flag, branchName)
	}
	return nil
}
