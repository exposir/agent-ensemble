// [INPUT]: 依赖 internal/store、internal/daemon 与标准库 bytes、encoding/json、flag、fmt、io、net/http、net/url、os、path/filepath、strconv、strings、syscall、time
// [OUTPUT]: 提供 parseFlagsAnywhere 通用后置 flag 重排器，以及经本地 daemon HTTP API 执行 archive/steer/close/cancel 的优先通路
// [POS]: cmd/ensemble 的远程控制客户端层，使 CLI 变更复用 daemon 校验与 SSE 广播并在 daemon 未起时回退直写
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/exposir/agent-ensemble/internal/daemon"
	"github.com/exposir/agent-ensemble/internal/store"
)

// parseFlagsAnywhere reorders interspersed flags and positional arguments so trailing flags
// such as `archive <id> --unarchive` and `show <id> --turns --json` take effect.
func parseFlagsAnywhere(fs *flag.FlagSet, args []string) []string {
	var flagArgs, positionals []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if a == "-" || !strings.HasPrefix(a, "-") {
			positionals = append(positionals, a)
			continue
		}
		flagArgs = append(flagArgs, a)
		name := strings.TrimLeft(a, "-")
		if strings.Contains(name, "=") {
			continue
		}
		f := fs.Lookup(name)
		if f == nil {
			continue
		}
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			continue
		}
		if i+1 < len(args) {
			i++
			flagArgs = append(flagArgs, args[i])
		}
	}
	_ = fs.Parse(append(flagArgs, positionals...))
	return fs.Args()
}

func daemonBaseURL() string {
	if v := strings.TrimSpace(os.Getenv("ENSEMBLE_DAEMON_ADDR")); v != "" {
		if strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") {
			return strings.TrimRight(v, "/")
		}
		return "http://" + strings.TrimRight(v, "/")
	}
	return "http://127.0.0.1:7337"
}

func daemonPIDRunning(homeDir string) bool {
	raw, err := os.ReadFile(filepath.Join(homeDir, "daemon.pid"))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return false
	}
	err = syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func postLocalDaemon(ctx context.Context, homeDir, path string, payload any) (int, []byte, http.Header, error) {
	if !daemonPIDRunning(homeDir) {
		return 0, nil, nil, errors.New("daemon not running")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, daemonBaseURL()+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Ensemble-CSRF", "1")
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	return resp.StatusCode, raw, resp.Header, nil
}

func daemonHTTPError(status int, raw []byte) error {
	var e struct {
		Error string `json:"error"`
	}
	msg := strings.TrimSpace(string(raw))
	if json.Unmarshal(raw, &e) == nil && e.Error != "" {
		msg = e.Error
	}
	return fmt.Errorf("daemon rejected request (%d): %s", status, msg)
}

func tryDaemonArchive(ctx context.Context, st *store.Store, id string, archived bool) (bool, int, error) {
	status, raw, _, err := postLocalDaemon(ctx, st.HomeDir(), "/api/runs/"+url.PathEscape(id)+"/archive", map[string]bool{"archived": archived})
	if err != nil {
		return false, 0, nil
	}
	if status != http.StatusOK {
		return true, 0, daemonHTTPError(status, raw)
	}
	var out struct {
		Affected int `json:"affected"`
	}
	_ = json.Unmarshal(raw, &out)
	return true, out.Affected, nil
}

func tryDaemonRename(ctx context.Context, st *store.Store, id, label string) (bool, store.Run, error) {
	status, raw, _, err := postLocalDaemon(ctx, st.HomeDir(), "/api/runs/"+url.PathEscape(id)+"/rename", map[string]string{"label": label})
	if err != nil {
		return false, store.Run{}, nil
	}
	if status != http.StatusOK {
		return true, store.Run{}, daemonHTTPError(status, raw)
	}
	var out store.Run
	if err := json.Unmarshal(raw, &out); err != nil {
		return true, store.Run{}, fmt.Errorf("decode daemon rename response: %w", err)
	}
	return true, out, nil
}

func tryDaemonScaleSwarm(ctx context.Context, st *store.Store, id string, addCount, targetTotal int) (bool, store.SwarmScaleResult, error) {
	status, raw, _, err := postLocalDaemon(ctx, st.HomeDir(), "/api/runs/"+url.PathEscape(id)+"/scale", map[string]int{
		"add":    addCount,
		"target": targetTotal,
	})
	if err != nil {
		return false, store.SwarmScaleResult{}, nil
	}
	if status != http.StatusOK {
		return true, store.SwarmScaleResult{}, daemonHTTPError(status, raw)
	}
	var out store.SwarmScaleResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return true, store.SwarmScaleResult{}, fmt.Errorf("decode daemon scale response: %w", err)
	}
	return true, out, nil
}

func tryDaemonSteer(ctx context.Context, st *store.Store, id, message string) (bool, store.Run, bool, error) {
	status, raw, hdr, err := postLocalDaemon(ctx, st.HomeDir(), "/api/runs/"+url.PathEscape(id)+"/steer", map[string]string{"message": message})
	if err != nil {
		return false, store.Run{}, false, nil
	}
	if status != http.StatusOK {
		return true, store.Run{}, false, daemonHTTPError(status, raw)
	}
	var out store.Run
	if err := json.Unmarshal(raw, &out); err != nil {
		return true, store.Run{}, false, fmt.Errorf("decode daemon steer response: %w", err)
	}
	return true, out, hdr.Get("X-Ensemble-Queued") == "1", nil
}

func tryDaemonCancelRun(ctx context.Context, st *store.Store, id string) (bool, error) {
	status, raw, _, err := postLocalDaemon(ctx, st.HomeDir(), "/api/runs/"+url.PathEscape(id)+"/cancel", map[string]any{})
	if err != nil {
		return false, nil
	}
	if status != http.StatusOK {
		return true, daemonHTTPError(status, raw)
	}
	return true, nil
}

func tryDaemonCloseTeam(ctx context.Context, st *store.Store, rootID string) (bool, int, error) {
	payload := map[string]any{}
	if caller := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID")); caller != "" {
		payload["caller_run_id"] = caller
	}
	status, raw, _, err := postLocalDaemon(ctx, st.HomeDir(), "/api/runs/"+url.PathEscape(rootID)+"/close", payload)
	if err != nil {
		return false, 0, nil
	}
	if status != http.StatusOK {
		return true, 0, daemonHTTPError(status, raw)
	}
	var out struct {
		Closed int `json:"closed"`
	}
	_ = json.Unmarshal(raw, &out)
	return true, out.Closed, nil
}

// closeTeamViaDaemonOrStore prefers the local daemon HTTP close route so in-flight child
// subprocesses are killed by daemon.CloseTeam, falling back to direct SQLite close only when
// the daemon is not running.
func closeTeamViaDaemonOrStore(ctx context.Context, st *store.Store, rootID string) (int, error) {
	if handled, n, err := tryDaemonCloseTeam(ctx, st, rootID); handled {
		return n, err
	}
	caller := strings.TrimSpace(os.Getenv("ENSEMBLE_RUN_ID"))
	if caller != "" && caller == rootID {
		if r, rerr := st.GetRun(ctx, rootID); rerr == nil && r.Status == store.RunRunning {
			n, err := st.CloseTeamDescendants(ctx, rootID, true)
			if err != nil {
				return 0, err
			}
			daemon.NotifyDaemonSocket(st.HomeDir())
			return n, nil
		}
	}
	n, err := st.CloseTeam(ctx, rootID, true)
	if err != nil {
		return 0, err
	}
	daemon.NotifyDaemonSocket(st.HomeDir())
	return n, nil
}
