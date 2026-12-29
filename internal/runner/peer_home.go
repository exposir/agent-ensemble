// [INPUT]: 依赖标准库 os、io、path/filepath、strings 与环境变量 PEER_HOME、HOME
// [OUTPUT]: 导出 ResolveEnsemblePeerHome、EnsureEnsemblePeerConfig，以及同包私有辅助 resolvePeerHome、resolvePeerHomeForRun、withEnvOverride
// [POS]: internal/runner 的 peer 数据目录解析层，新话题落盘至 <ensembleHome>/peer，旧话题回落 ~/.peer 并继承 config
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package runner

import (
	"io"
	"os"
	"path/filepath"
	"strings"
)

const ensemblePeerDirName = "peer"

// legacyPeerHome returns the global peer CLI home (~/.peer).
func legacyPeerHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".peer"
	}
	return filepath.Join(home, ".peer")
}

// resolvePeerHome returns explicit PEER_HOME when set, otherwise ~/.peer.
func resolvePeerHome() string {
	if v := strings.TrimSpace(os.Getenv("PEER_HOME")); v != "" {
		return v
	}
	return legacyPeerHome()
}

// resolvePeerHomeForRun resolves the peer home for a PeerRunner run: explicit PEER_HOME wins,
// then an explicit PeerRunner.PeerHome override, then per-topic isolation under ensembleHome.
func resolvePeerHomeForRun(configured, ensembleHome, topic string) string {
	if v := strings.TrimSpace(os.Getenv("PEER_HOME")); v != "" {
		return v
	}
	if v := strings.TrimSpace(configured); v != "" {
		return v
	}
	return ResolveEnsemblePeerHome(ensembleHome, topic)
}

// ResolveEnsemblePeerHome resolves the peer data directory for a run topic.
// Explicit PEER_HOME wins; otherwise new topics live in <ensembleHome>/peer, while topics
// that only exist in legacy ~/.peer keep resolving there so warm sessions stay attached.
func ResolveEnsemblePeerHome(ensembleHome, topic string) string {
	if v := strings.TrimSpace(os.Getenv("PEER_HOME")); v != "" {
		return v
	}
	legacy := legacyPeerHome()
	ensembleHome = strings.TrimSpace(ensembleHome)
	if ensembleHome == "" {
		return legacy
	}
	isolated := filepath.Join(ensembleHome, ensemblePeerDirName)
	if topic != "" &&
		!peerPathExists(filepath.Join(isolated, "topics", topic)) &&
		peerPathExists(filepath.Join(legacy, "topics", topic)) {
		return legacy
	}
	_ = EnsureEnsemblePeerConfig(isolated)
	return isolated
}

// EnsureEnsemblePeerConfig inherits ~/.peer/config into the isolated peer home by symlink,
// falling back to a copy when symlink creation fails.
func EnsureEnsemblePeerConfig(ensemblePeerHome string) error {
	ensemblePeerHome = strings.TrimSpace(ensemblePeerHome)
	if ensemblePeerHome == "" {
		return nil
	}
	target := filepath.Join(ensemblePeerHome, "config")
	if _, err := os.Lstat(target); err == nil {
		return nil
	}
	src := filepath.Join(legacyPeerHome(), "config")
	if _, err := os.Stat(src); err != nil {
		return nil
	}
	if err := os.MkdirAll(ensemblePeerHome, 0o755); err != nil {
		return err
	}
	if err := os.Symlink(src, target); err == nil {
		return nil
	}
	return copyPeerConfigPath(src, target)
}

func peerPathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func copyPeerConfigPath(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := copyPeerConfigPath(filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// withEnvOverride replaces any existing key entry and appends key=value.
func withEnvOverride(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, prefix+value)
}
