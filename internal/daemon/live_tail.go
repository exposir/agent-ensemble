// [INPUT]: 依赖标准库 os（ReadAt 文件偏移读取）、encoding/json、sync 与 unix 套接字系统调用
// [OUTPUT]: 导出 LiveTailTracker 增量日志游标追踪器、WakeSocketPath 与 NotifyDaemonSocket 唤醒客户端
// [POS]: internal/daemon 的低开销 I/O 加速层，以 O(Δbytes) 增量解析活跃流日志（优先隔离 peer 目录，回落旧 ~/.peer）并提供跨进程亚毫秒唤醒通道
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// WakeSocketPath returns a Unix domain socket path guaranteed to fit within macOS sun_path (<= 103 bytes).
func WakeSocketPath(homeDir string) string {
	clean := filepath.Clean(strings.TrimSpace(homeDir))
	cand := filepath.Join(clean, "daemon.sock")
	if len(cand) <= 96 {
		return cand
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(clean))
	return filepath.Join(os.TempDir(), fmt.Sprintf("ens-wake-%x.sock", h.Sum64()))
}

// NotifyDaemonSocket pokes the running daemon's local Unix socket (<100µs) so external CLI
// mutations (`ensemble spawn / msg / task / steer`) wake the scheduler without waiting for polling.
func NotifyDaemonSocket(homeDir string) {
	if strings.TrimSpace(homeDir) == "" {
		return
	}
	sock := WakeSocketPath(homeDir)
	conn, err := net.DialTimeout("unix", sock, 20*time.Millisecond)
	if err != nil {
		return
	}
	_, _ = conn.Write([]byte("w"))
	_ = conn.Close()
}

func (d *Daemon) startWakeSocket(ctx context.Context) func() {
	home := d.store.HomeDir()
	if strings.TrimSpace(home) == "" {
		return func() {}
	}
	sock := WakeSocketPath(home)
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return func() {}
	}
	_ = os.Chmod(sock, 0o600)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
			d.Notify()
		}
	}()

	return func() {
		_ = ln.Close()
		_ = os.Remove(sock)
	}
}

// ---------------- Cursor-Incremental Live Log Tailer (O(Δbytes), Zero Full-File Re-Parse) ----------------

type tailCursor struct {
	filePath  string
	offset    int64
	remainder string
	headline  string
}

type LiveTailTracker struct {
	mu       sync.Mutex
	homeDir  string
	peerHome string
	cursors  map[string]*tailCursor
}

func newLiveTailTracker(homeDir string) *LiveTailTracker {
	peerHome := strings.TrimSpace(os.Getenv("PEER_HOME"))
	if peerHome == "" {
		if uh, err := os.UserHomeDir(); err == nil {
			peerHome = filepath.Join(uh, ".peer")
		}
	}
	return &LiveTailTracker{
		homeDir:  homeDir,
		peerHome: peerHome,
		cursors:  make(map[string]*tailCursor),
	}
}

func (lt *LiveTailTracker) Headline(runID string) string {
	lt.mu.Lock()
	defer lt.mu.Unlock()
	if c := lt.cursors[runID]; c != nil {
		return c.headline
	}
	return ""
}

func (lt *LiveTailTracker) Drop(runID string) {
	lt.mu.Lock()
	delete(lt.cursors, runID)
	lt.mu.Unlock()
}

func latestUnfinishedPeerRawLog(peerHome, topic string) string {
	if peerHome == "" || topic == "" {
		return ""
	}
	rawDir := filepath.Join(peerHome, "topics", topic, "raw")
	entries, err := os.ReadDir(rawDir)
	if err != nil {
		return ""
	}
	var logs []string
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() && strings.HasSuffix(name, ".log") {
			logs = append(logs, filepath.Join(rawDir, name))
		}
	}
	if len(logs) == 0 {
		return ""
	}
	sort.Strings(logs)
	latest := logs[len(logs)-1]
	if _, aerr := os.Stat(latest + ".answer"); aerr == nil {
		return ""
	}
	return latest
}

func (lt *LiveTailTracker) resolveActiveLogFile(runID string) string {
	topic := "ens-" + runID
	if lt.homeDir != "" {
		if latest := latestUnfinishedPeerRawLog(filepath.Join(lt.homeDir, "peer"), topic); latest != "" {
			return latest
		}
	}
	if latest := latestUnfinishedPeerRawLog(lt.peerHome, topic); latest != "" {
		return latest
	}
	if lt.homeDir != "" {
		p := filepath.Join(lt.homeDir, "logs", runID+".log")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// PollDelta reads ONLY bytes appended since the last offset for runID and returns (headline, changed).
func (lt *LiveTailTracker) PollDelta(runID string) (string, bool) {
	path := lt.resolveActiveLogFile(runID)
	if path == "" {
		return "", false
	}

	lt.mu.Lock()
	cur := lt.cursors[runID]
	if cur == nil || cur.filePath != path {
		cur = &tailCursor{filePath: path}
		lt.cursors[runID] = cur
	}
	prevOffset := cur.offset
	prevRem := cur.remainder
	prevHL := cur.headline
	lt.mu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		return prevHL, false
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || st.Size() <= prevOffset {
		return prevHL, false
	}
	// Bound first catch-up seek to last 32KB so attaching to an already-large log stays O(1).
	readFrom := prevOffset
	if readFrom == 0 && st.Size() > 32*1024 {
		readFrom = st.Size() - 32*1024
	}
	deltaLen := st.Size() - readFrom
	if deltaLen > 64*1024 {
		readFrom = st.Size() - 64*1024
		deltaLen = 64 * 1024
	}
	buf := make([]byte, deltaLen)
	n, err := f.ReadAt(buf, readFrom)
	if n <= 0 && err != nil && err != io.EOF {
		return prevHL, false
	}
	combined := prevRem + string(buf[:n])
	lastNL := strings.LastIndexByte(combined, '\n')
	var completeLines, nextRem string
	if lastNL >= 0 {
		completeLines = combined[:lastNL]
		nextRem = combined[lastNL+1:]
	} else {
		nextRem = combined
	}

	newHL := extractIncrementalHeadline(completeLines)
	if newHL == "" {
		newHL = prevHL
	}

	lt.mu.Lock()
	if c := lt.cursors[runID]; c != nil && c.filePath == path {
		c.offset = readFrom + int64(n)
		c.remainder = nextRem
		c.headline = newHL
	}
	lt.mu.Unlock()

	return newHL, newHL != "" && newHL != prevHL
}

func extractIncrementalHeadline(linesChunk string) string {
	if linesChunk == "" {
		return ""
	}
	var latestTool, latestText string
	for _, rawLine := range strings.Split(linesChunk, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[tool:") {
			latestTool = strings.TrimSuffix(strings.TrimPrefix(line, "[tool:"), "]")
			latestTool = strings.TrimSpace(latestTool)
			continue
		}
		if !strings.HasPrefix(line, "{") {
			if !strings.HasPrefix(line, "=== Turn") && !strings.HasPrefix(line, "[peer live stream]") {
				if len(line) > 88 {
					latestText = line[:88]
				} else {
					latestText = line
				}
			}
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		typ, _ := obj["type"].(string)
		if typ == "assistant" {
			if msg, ok := obj["message"].(map[string]any); ok {
				if items, ok := msg["content"].([]any); ok {
					for _, it := range items {
						cm, _ := it.(map[string]any)
						switch cm["type"] {
						case "tool_use":
							tname, _ := cm["name"].(string)
							desc := ""
							if inp, ok := cm["input"].(map[string]any); ok {
								if d, _ := inp["description"].(string); d != "" {
									desc = " — " + d
								} else if c, _ := inp["command"].(string); c != "" {
									if len(c) > 72 {
										c = c[:72] + "..."
									}
									desc = " — " + c
								}
							}
							if tname != "" {
								latestTool = tname + desc
							}
						case "text":
							if t, _ := cm["text"].(string); strings.TrimSpace(t) != "" {
								s := strings.TrimSpace(t)
								if idx := strings.IndexByte(s, '\n'); idx >= 0 {
									s = s[:idx]
								}
								if len(s) > 88 {
									s = s[:88]
								}
								latestText = s
							}
						}
					}
				}
			}
		} else if typ == "tool_execution_start" || typ == "tool_use" {
			if name, _ := obj["toolName"].(string); name != "" {
				latestTool = name
			} else if name, _ := obj["name"].(string); name != "" {
				latestTool = name
			}
		}
	}
	if latestTool != "" {
		return latestTool
	}
	return latestText
}
