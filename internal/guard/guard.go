// [INPUT]: 依赖 internal/sandbox 纯 Go .git 引用读取器与标准库 os/exec、path/filepath
// [OUTPUT]: 导出 Policy、ProtectedRefSnapshot、CheckDepth、CheckBudget、SnapshotProtectedRefs、VerifyProtectedRefs 与 VerifyProtectedPaths
// [POS]: internal/guard 的四层硬外墙防线，守护递归深度、预算上限、受保护路径与主分支零篡改回滚
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package guard

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// DefaultProtectedPaths are verified out-of-band by the host after every run.
// Agents operate freely inside their sandbox, but tampering with these paths fails the boundary gate.
var DefaultProtectedPaths = []string{
	".ensemble",
	".git/hooks",
	".git/config",
	".env",
	".env.local",
	"secrets/",
}

// StrippedEnvKeys are external-write / cloud / git-push credentials stripped from autonomous worker environments.
// If an agent needs an action requiring these credentials, it must request it through `ensemble approve --exec`.
var StrippedEnvKeys = []string{
	"GITHUB_TOKEN",
	"GH_TOKEN",
	"GITLAB_TOKEN",
	"GIT_ASKPASS",
	"SSH_ASKPASS",
	"SSH_AUTH_SOCK",
	"SSH_AGENT_PID",
	"AWS_ACCESS_KEY_ID",
	"AWS_SECRET_ACCESS_KEY",
	"AWS_SESSION_TOKEN",
	"CLOUDFLARE_API_TOKEN",
	"VERCEL_TOKEN",
	"FLY_API_TOKEN",
	"NPM_TOKEN",
	"PYPI_API_TOKEN",
	"DOCKER_PASSWORD",
	"DOCKER_AUTH_CONFIG",
	"ALIYUN_ACCESS_KEY_ID",
	"ALIYUN_ACCESS_KEY_SECRET",
	"ALIBABA_CLOUD_ACCESS_KEY_ID",
	"ALIBABA_CLOUD_ACCESS_KEY_SECRET",
	"GIT_CONFIG_COUNT",
	"GIT_CONFIG_KEY_0",
	"GIT_CONFIG_VALUE_0",
	"GIT_CONFIG_KEY_1",
	"GIT_CONFIG_VALUE_1",
	"GIT_CONFIG_KEY_2",
	"GIT_CONFIG_VALUE_2",
	"GIT_CONFIG_KEY_3",
	"GIT_CONFIG_VALUE_3",
	"GIT_CONFIG_KEY_4",
	"GIT_CONFIG_VALUE_4",
	"GIT_CONFIG_KEY_5",
	"GIT_CONFIG_VALUE_5",
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_INDEX_FILE",
	"GIT_COMMON_DIR",
	"GIT_PREFIX",
	"GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"ENSEMBLE_DELEGATE_MODE",
	"ENSEMBLE_DELEGATE_SETTINGS",
	"ENSEMBLE_DELEGATE_SYSTEM_PROMPT",
	"ENSEMBLE_HOOK_ROLE",
	"ENSEMBLE_SWARM_GATEWAY_MODE",
	"ENSEMBLE_WORKER_SYSTEM_PROMPT",
}

// ProtectedBranchNames cannot be checked out, force-updated, or deleted by autonomous workers.
var ProtectedBranchNames = []string{"main", "master", "prod", "production"}

// Policy enforces hard outer walls (depth, budget, protected paths, credential stripping)
// without prescribing how a model solves tasks inside those walls.
type Policy struct {
	HomeDir        string
	ProtectedPaths []string
	MaxDepth       int
	MaxBudgetUSD   float64
}

func (p Policy) CheckDepth(nextDepth int) error {
	limit := p.MaxDepth
	if limit <= 0 {
		limit = 3
	}
	if nextDepth > limit {
		return fmt.Errorf("depth limit exceeded: requested depth %d > max_depth %d", nextDepth, limit)
	}
	return nil
}

func (p Policy) CheckBudget(usedUSD float64) error {
	if p.MaxBudgetUSD > 0 && usedUSD >= p.MaxBudgetUSD {
		return fmt.Errorf("budget ceiling reached: $%.4f >= max $%.4f", usedUSD, p.MaxBudgetUSD)
	}
	return nil
}

func (p Policy) CheckChangedFiles(changedFiles []string) []string {
	rules := append([]string{}, DefaultProtectedPaths...)
	rules = append(rules, p.ProtectedPaths...)

	var violations []string
	for _, f := range changedFiles {
		clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(f)))
		if clean == "" || clean == "." {
			continue
		}
		if p.HomeDir != "" && strings.HasPrefix(clean, filepath.ToSlash(filepath.Clean(p.HomeDir))) {
			violations = append(violations, clean)
			continue
		}
		for _, r := range rules {
			rc := filepath.ToSlash(strings.TrimSpace(r))
			if rc == "" {
				continue
			}
			rcTrim := strings.TrimSuffix(rc, "/")
			if rcTrim == "" {
				continue
			}
			if strings.HasSuffix(rc, "/") {
				if clean == rcTrim || strings.HasPrefix(clean, rcTrim+"/") || strings.Contains(clean, "/"+rcTrim+"/") {
					violations = append(violations, clean)
					break
				}
			} else if clean == rcTrim || strings.HasPrefix(clean, rcTrim+"/") || strings.HasSuffix(clean, "/"+rcTrim) {
				violations = append(violations, clean)
				break
			}
		}
	}
	return violations
}

// FilterWorkerEnv removes sensitive external-write credentials from baseEnv and injects
// the runtime lever coordinates so the live agent can call `ensemble` mid-flight.
func FilterWorkerEnv(baseEnv []string, extra map[string]string) []string {
	blocked := make(map[string]struct{}, len(StrippedEnvKeys))
	for _, k := range StrippedEnvKeys {
		blocked[k] = struct{}{}
	}
	var out []string
	for _, kv := range baseEnv {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, drop := blocked[k]; drop {
			continue
		}
		if _, override := extra[k]; override {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range extra {
		out = append(out, k+"="+v)
	}
	return out
}

func resolveRealBin(name, skipDir string) string {
	skipClean := filepath.Clean(skipDir)
	pathVal := os.Getenv("PATH")
	for _, dir := range filepath.SplitList(pathVal) {
		if dir == "" || filepath.Clean(dir) == skipClean {
			continue
		}
		cand := filepath.Join(dir, name)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() && (st.Mode()&0o111) != 0 {
			return cand
		}
	}
	if p, err := exec.LookPath(name); err == nil && filepath.Clean(filepath.Dir(p)) != skipClean {
		return p
	}
	return "/usr/bin/" + name
}

const gitGuardShim = `#!/bin/sh
# Hard outer boundary enforced by agent-ensemble:
# Autonomous agents may freely create/commit on isolated branches, but may NEVER
# push to remotes or mutate main/master/prod branches.
REAL_GIT="${ENSEMBLE_REAL_GIT:-/usr/bin/git}"

sub=""
skip_next=0
for arg in "$@"; do
  if [ "$skip_next" = "1" ]; then
    skip_next=0
    continue
  fi
  case "$arg" in
    -C|-c|--git-dir|--work-tree|--namespace|--super-prefix|--config-env)
      if [ "$arg" = "--work-tree" ] && [ -n "${ENSEMBLE_REPO_ROOT:-}" ]; then
        echo "[ensemble-guard] BLOCKED: --work-tree override is forbidden in isolated worker sandboxes." >&2
        exit 126
      fi
      skip_next=1
      continue
      ;;
    --work-tree=*)
      wt="${arg#--work-tree=}"
      if [ -n "${ENSEMBLE_REPO_ROOT:-}" ] && [ "$wt" = "$ENSEMBLE_REPO_ROOT" ]; then
        echo "[ensemble-guard] BLOCKED: targeting main repository working tree is forbidden." >&2
        exit 126
      fi
      continue
      ;;
    -*)
      continue
      ;;
    *)
      sub="$arg"
      break
      ;;
  esac
done

is_protected_branch() {
  case "$1" in
    main|master|prod|production|refs/heads/main|refs/heads/master|refs/heads/prod|refs/heads/production)
      return 0
      ;;
  esac
  return 1
}

is_protected_repo() {
  if [ -z "${ENSEMBLE_REPO_ROOT:-}" ]; then
    return 0
  fi
  cdir="$("$REAL_GIT" rev-parse --path-format=absolute --git-common-dir 2>/dev/null || "$REAL_GIT" rev-parse --git-common-dir 2>/dev/null || true)"
  case "$cdir" in
    "$ENSEMBLE_REPO_ROOT/.git"|"$ENSEMBLE_REPO_ROOT/.git/"*|*"/.git/modules/"*)
      return 0
      ;;
  esac
  cur_pwd="$(pwd -P 2>/dev/null || pwd)"
  case "$cur_pwd" in
    "$ENSEMBLE_REPO_ROOT"|"$ENSEMBLE_REPO_ROOT/"*)
      return 0
      ;;
  esac
  return 1
}

case "$sub" in
  push|send-pack|http-push)
    echo "[ensemble-guard] BLOCKED: 'git $sub' is disabled for autonomous agents. Commit to your isolated branch; only a human may push or release." >&2
    exit 126
    ;;
  update-ref)
    if is_protected_repo; then
      for a in "$@"; do
        if is_protected_branch "$a"; then
          echo "[ensemble-guard] BLOCKED: mutating protected ref '$a' is forbidden." >&2
          exit 126
        fi
      done
    fi
    ;;
  remote)
    if is_protected_repo; then
      seen_sub=0
      for a in "$@"; do
        if [ "$seen_sub" = "1" ]; then
          case "$a" in
            add|set-url|remove|rm|rename|set-branches)
              echo "[ensemble-guard] BLOCKED: 'git remote $a' is disabled inside worker sandboxes." >&2
              exit 126
              ;;
          esac
          break
        fi
        [ "$a" = "remote" ] && seen_sub=1
      done
    fi
    ;;
  worktree)
    if is_protected_repo; then
      seen_sub=0
      for a in "$@"; do
        if [ "$seen_sub" = "1" ]; then
          case "$a" in
            remove|prune|move|unlock)
              echo "[ensemble-guard] BLOCKED: 'git worktree $a' is managed exclusively by the host." >&2
              exit 126
              ;;
          esac
          break
        fi
        [ "$a" = "worktree" ] && seen_sub=1
      done
    fi
    ;;
  checkout|switch)
    if is_protected_repo; then
      seen_sub=0
      for a in "$@"; do
        if [ "$seen_sub" = "1" ]; then
          case "$a" in
            --) break ;;
            -*) ;;
            *)
              if is_protected_branch "$a"; then
                echo "[ensemble-guard] BLOCKED: checking out or resetting protected branch '$a' is forbidden. Create a dedicated feature branch instead." >&2
                exit 126
              fi
              ;;
          esac
        fi
        [ "$a" = "$sub" ] && seen_sub=1
      done
    fi
    ;;
  branch)
    if is_protected_repo; then
      seen_sub=0
      mutating=0
      for a in "$@"; do
        if [ "$seen_sub" = "1" ]; then
          case "$a" in
            -d|-D|-f|--force|-m|-M|-c|-C) mutating=1 ;;
            -*) ;;
            *)
              if [ "$mutating" = "1" ] && is_protected_branch "$a"; then
                echo "[ensemble-guard] BLOCKED: deleting, renaming, or force-moving protected branch '$a' is forbidden." >&2
                exit 126
              fi
              ;;
          esac
        fi
        [ "$a" = "branch" ] && seen_sub=1
      done
    fi
    ;;
esac

exec "$REAL_GIT" "$@"
`

const publishGuardShim = `#!/bin/sh
TOOL_NAME="$(basename "$0")"
for a in "$@"; do
  case "$TOOL_NAME:$a" in
    gh:merge|gh:release|gh:deploy|glab:merge|glab:release|npm:publish|pnpm:publish|yarn:publish|cargo:publish|wrangler:deploy|wrangler:publish|vercel:deploy)
      echo "[ensemble-guard] BLOCKED: '$TOOL_NAME $a' (merge/publish/deploy) is forbidden for autonomous agents." >&2
      exit 126
      ;;
  esac
done
REAL_VAR="ENSEMBLE_REAL_$(echo "$TOOL_NAME" | tr 'a-z-' 'A-Z_')"
eval REAL_BIN="\${$REAL_VAR:-}"
if [ -z "$REAL_BIN" ] || [ ! -x "$REAL_BIN" ]; then
  echo "[ensemble-guard] '$TOOL_NAME' is not available in sandbox." >&2
  exit 126
fi
exec "$REAL_BIN" "$@"
`

// EnsureGuardShims materializes deterministic CLI wrappers in <homeDir>/guard-bin
// and native git hooks in <homeDir>/guard-hooks (enforced via core.hooksPath even if PATH is reordered by login shells).
func EnsureGuardShims(homeDir string) (string, error) {
	if homeDir == "" {
		return "", nil
	}
	dir := filepath.Join(homeDir, "guard-bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitGuardShim), 0o755); err != nil {
		return "", err
	}
	for _, tool := range []string{"gh", "glab", "npm", "wrangler", "vercel"} {
		if err := os.WriteFile(filepath.Join(dir, tool), []byte(publishGuardShim), 0o755); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(claudeDelegateShim), 0o755); err != nil {
		return "", err
	}

	hooksDir := filepath.Join(homeDir, "guard-hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err == nil {
		prePush := "#!/bin/sh\necho \"[ensemble-guard] BLOCKED: git push is disabled for autonomous agents.\" >&2\nexit 126\n"
		preCommit := `#!/bin/sh
REAL_GIT="${ENSEMBLE_REAL_GIT:-/usr/bin/git}"
if [ -n "${ENSEMBLE_REPO_ROOT:-}" ]; then
  cdir="$("$REAL_GIT" rev-parse --path-format=absolute --git-common-dir 2>/dev/null || "$REAL_GIT" rev-parse --git-common-dir 2>/dev/null || true)"
  case "$cdir" in
    "$ENSEMBLE_REPO_ROOT/.git"|"$ENSEMBLE_REPO_ROOT/.git/"*|*"/.git/modules/"*) ;;
    *) exit 0 ;;
  esac
fi
ref="$("$REAL_GIT" symbolic-ref -q HEAD 2>/dev/null || true)"
case "$ref" in
  refs/heads/main|refs/heads/master|refs/heads/prod|refs/heads/production)
    echo "[ensemble-guard] BLOCKED: committing directly onto protected branch '$ref' is forbidden." >&2
    exit 126
    ;;
esac
exit 0
`
		postCheckout := `#!/bin/sh
if [ "${3:-0}" = "1" ]; then
  REAL_GIT="${ENSEMBLE_REAL_GIT:-/usr/bin/git}"
  if [ -n "${ENSEMBLE_REPO_ROOT:-}" ]; then
    cdir="$("$REAL_GIT" rev-parse --path-format=absolute --git-common-dir 2>/dev/null || "$REAL_GIT" rev-parse --git-common-dir 2>/dev/null || true)"
    case "$cdir" in
      "$ENSEMBLE_REPO_ROOT/.git"|"$ENSEMBLE_REPO_ROOT/.git/"*|*"/.git/modules/"*) ;;
      *) exit 0 ;;
    esac
  fi
  ref="$("$REAL_GIT" symbolic-ref -q HEAD 2>/dev/null || true)"
  case "$ref" in
    refs/heads/main|refs/heads/master|refs/heads/prod|refs/heads/production)
      echo "[ensemble-guard] BLOCKED: checking out protected branch '$ref' is forbidden; reverting to previous HEAD." >&2
      "$REAL_GIT" checkout -q "${1:-HEAD@{1}}" 2>/dev/null || true
      exit 126
      ;;
  esac
fi
exit 0
`
		_ = os.WriteFile(filepath.Join(hooksDir, "pre-push"), []byte(prePush), 0o755)
		_ = os.WriteFile(filepath.Join(hooksDir, "pre-commit"), []byte(preCommit), 0o755)
		_ = os.WriteFile(filepath.Join(hooksDir, "post-checkout"), []byte(postCheckout), 0o755)
		_ = os.WriteFile(filepath.Join(hooksDir, "pre-merge-commit"), []byte(preCommit), 0o755)
	}
	return dir, nil
}

// BuildWorkerEnv constructs the hardened environment for autonomous worker processes:
// 1. Strips external push/cloud/SSH agent credentials.
// 2. Prepends <homeDir>/guard-bin shims blocking git push, main-branch edits, and deploy/publish tools.
// 3. Sets native libgit config overrides disabling push URLs, SSH transport, and interactive credential helpers.
func BuildWorkerEnv(baseEnv []string, homeDir, repoRoot string, extra map[string]string) []string {
	merged := make(map[string]string, len(extra)+20)
	for k, v := range extra {
		merged[k] = v
	}
	if repoRoot != "" {
		if realRoot, err := filepath.EvalSymlinks(repoRoot); err == nil && realRoot != "" {
			repoRoot = realRoot
		}
		merged["ENSEMBLE_REPO_ROOT"] = repoRoot
	}

	var guardDir string
	if homeDir != "" {
		if gd, err := EnsureGuardShims(homeDir); err == nil && gd != "" {
			guardDir = gd
			merged["ENSEMBLE_REAL_GIT"] = resolveRealBin("git", gd)
			merged["ENSEMBLE_REAL_CLAUDE"] = resolveRealBin("claude", gd)
			for _, tool := range []string{"gh", "glab", "npm", "wrangler", "vercel"} {
				key := "ENSEMBLE_REAL_" + strings.ToUpper(strings.ReplaceAll(tool, "-", "_"))
				merged[key] = resolveRealBin(tool, gd)
			}
		}
	}

	// Prepend guard-bin to PATH.
	origPath := ""
	for _, kv := range baseEnv {
		if strings.HasPrefix(kv, "PATH=") {
			origPath = strings.TrimPrefix(kv, "PATH=")
			break
		}
	}
	if guardDir != "" {
		if origPath != "" {
			merged["PATH"] = guardDir + string(os.PathListSeparator) + origPath
		} else {
			merged["PATH"] = guardDir + ":/usr/local/bin:/usr/bin:/bin"
		}
	}

	// Native libgit fail-closed push, hook & credential lock (effective even if /usr/bin/git is called directly or PATH is reordered).
	merged["GIT_TERMINAL_PROMPT"] = "0"
	merged["GIT_SSH_COMMAND"] = "/usr/bin/false"
	if homeDir != "" {
		merged["GIT_CONFIG_COUNT"] = "6"
		merged["GIT_CONFIG_KEY_5"] = "core.hooksPath"
		merged["GIT_CONFIG_VALUE_5"] = filepath.Join(homeDir, "guard-hooks")
	} else {
		merged["GIT_CONFIG_COUNT"] = "5"
	}
	merged["GIT_CONFIG_KEY_0"] = "credential.helper"
	merged["GIT_CONFIG_VALUE_0"] = ""
	merged["GIT_CONFIG_KEY_1"] = "remote.origin.pushurl"
	merged["GIT_CONFIG_VALUE_1"] = "DISABLED_BY_ENSEMBLE_GUARD"
	merged["GIT_CONFIG_KEY_2"] = "remote.github.pushurl"
	merged["GIT_CONFIG_VALUE_2"] = "DISABLED_BY_ENSEMBLE_GUARD"
	merged["GIT_CONFIG_KEY_3"] = "remote.upstream.pushurl"
	merged["GIT_CONFIG_VALUE_3"] = "DISABLED_BY_ENSEMBLE_GUARD"
	merged["GIT_CONFIG_KEY_4"] = "push.default"
	merged["GIT_CONFIG_VALUE_4"] = "nothing"

	return FilterWorkerEnv(baseEnv, merged)
}
