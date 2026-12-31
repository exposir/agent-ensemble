// [INPUT]: 依赖 macOS launchctl 子进程、HTTP 健康探针与标准库 os、path/filepath
// [OUTPUT]: 导出 Config、ServiceStatus、NormalizeConfig、BuildLaunchdPlist、Install、Uninstall 与 Status
// [POS]: internal/service 的 macOS LaunchAgent 常驻服务安装与状态巡检模块
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package service

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const ServiceLabel = "io.github.exposir.agent-ensemble"

type Config struct {
	BinaryPath string
	HomeDir    string
	Addr       string
	Runner     string
	PlistPath  string
}

func DefaultPlistPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ServiceLabel + ".plist"
	}
	return filepath.Join(home, "Library", "LaunchAgents", ServiceLabel+".plist")
}

func NormalizeConfig(cfg Config) (Config, error) {
	if cfg.BinaryPath == "" {
		exe, err := os.Executable()
		if err != nil {
			return cfg, fmt.Errorf("resolve executable: %w", err)
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		cfg.BinaryPath = exe
	}
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:7337"
	}
	if cfg.Runner == "" {
		cfg.Runner = "peer"
	}
	if cfg.PlistPath == "" {
		cfg.PlistPath = DefaultPlistPath()
	}
	return cfg, nil
}

func BuildLaunchdPlist(cfg Config) string {
	userHome, _ := os.UserHomeDir()
	logDir := filepath.Join(cfg.HomeDir, "logs")
	logFile := filepath.Join(logDir, "daemon.log")

	pathParts := []string{
		filepath.Join(userHome, ".local", "bin"),
		"/opt/homebrew/bin",
		"/usr/local/bin",
		"/usr/bin",
		"/bin",
		"/usr/sbin",
		"/sbin",
	}
	pathEnv := strings.Join(pathParts, ":")

	var args []string
	args = append(args, cfg.BinaryPath)
	if cfg.HomeDir != "" {
		args = append(args, "--home", cfg.HomeDir)
	}
	args = append(args, "daemon", "--addr", cfg.Addr, "--runner", cfg.Runner)

	var argXML strings.Builder
	for _, a := range args {
		fmt.Fprintf(&argXML, "    <string>%s</string>\n", xmlEscape(a))
	}

	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
%s  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>HOME</key>
    <string>%s</string>
    <key>PATH</key>
    <string>%s</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>AbandonProcessGroup</key>
  <true/>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, xmlEscape(ServiceLabel), argXML.String(), xmlEscape(userHome), xmlEscape(pathEnv), xmlEscape(logFile), xmlEscape(logFile))
}

func Install(cfg Config) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", fmt.Errorf("launchd service install is only supported on macOS (got %s)", runtime.GOOS)
	}
	var err error
	cfg, err = NormalizeConfig(cfg)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(cfg.HomeDir, "logs"), 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(cfg.PlistPath), 0o755); err != nil {
		return "", err
	}
	content := BuildLaunchdPlist(cfg)
	if err := os.WriteFile(cfg.PlistPath, []byte(content), 0o644); err != nil {
		return "", err
	}

	domain := fmt.Sprintf("gui/%d", os.Getuid())
	_ = exec.Command("launchctl", "bootout", domain, cfg.PlistPath).Run()
	var stderr bytes.Buffer
	cmd := exec.Command("launchctl", "bootstrap", domain, cfg.PlistPath)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// Fallback for older launchctl semantics
		cmd2 := exec.Command("launchctl", "load", "-w", cfg.PlistPath)
		stderr.Reset()
		cmd2.Stderr = &stderr
		if err2 := cmd2.Run(); err2 != nil {
			return cfg.PlistPath, fmt.Errorf("launchctl load failed: %w (%s)", err2, strings.TrimSpace(stderr.String()))
		}
	}
	return cfg.PlistPath, nil
}

func Uninstall(plistPath string) error {
	if plistPath == "" {
		plistPath = DefaultPlistPath()
	}
	if runtime.GOOS == "darwin" {
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		_ = exec.Command("launchctl", "bootout", domain, plistPath).Run()
	}
	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

type StatusInfo struct {
	Label         string `json:"label"`
	PlistPath     string `json:"plist_path"`
	PlistInstalled bool  `json:"plist_installed"`
	LaunchdLoaded bool   `json:"launchd_loaded"`
	HTTPReachable bool   `json:"http_reachable"`
	Addr          string `json:"addr"`
}

func Status(plistPath, addr string) StatusInfo {
	if plistPath == "" {
		plistPath = DefaultPlistPath()
	}
	if addr == "" {
		addr = "127.0.0.1:7337"
	}
	info := StatusInfo{
		Label:     ServiceLabel,
		PlistPath: plistPath,
		Addr:      addr,
	}
	if _, err := os.Stat(plistPath); err == nil {
		info.PlistInstalled = true
	}
	if runtime.GOOS == "darwin" {
		target := fmt.Sprintf("gui/%d/%s", os.Getuid(), ServiceLabel)
		if exec.Command("launchctl", "print", target).Run() == nil {
			info.LaunchdLoaded = true
		}
	}
	client := &http.Client{Timeout: 1200 * time.Millisecond}
	if resp, err := client.Get("http://" + addr + "/api/overview"); err == nil {
		_ = resp.Body.Close()
		info.HTTPReachable = resp.StatusCode == http.StatusOK
	}
	return info
}

func xmlEscape(s string) string {
	return strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	).Replace(s)
}
