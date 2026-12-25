// [INPUT]: 依赖标准库 fmt、os、path/filepath、strconv 与 strings
// [OUTPUT]: 导出 PIDFilePath 与 WritePIDFile，供 Daemon.Run 原子写入与清理 <home>/daemon.pid
// [POS]: internal/daemon 的常驻进程身份边界，为祖先进程链校验提供权威 PID 文件
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func PIDFilePath(homeDir string) string {
	if strings.TrimSpace(homeDir) == "" {
		return ""
	}
	return filepath.Join(homeDir, "daemon.pid")
}

// WritePIDFile atomically persists the current process PID and returns an idempotent cleanup.
func WritePIDFile(homeDir string) (func(), error) {
	path := PIDFilePath(homeDir)
	if path == "" {
		return func() {}, nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	pid := strconv.Itoa(os.Getpid())
	tmp, err := os.CreateTemp(dir, ".daemon.pid-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	if _, err := fmt.Fprintf(tmp, "%s\n", pid); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return nil, err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return nil, err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return nil, err
	}
	cleanup := func() {
		b, err := os.ReadFile(path)
		if err == nil && strings.TrimSpace(string(b)) != pid {
			return
		}
		_ = os.Remove(path)
	}
	return cleanup, nil
}
