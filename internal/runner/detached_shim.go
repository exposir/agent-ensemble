// [INPUT]: 依赖同包 AttemptSpec/AttemptMeta/AttemptResult、ReadPeerTopicUsage、ParseClaudeStreamJSON 与标准库 os/exec、os/signal、syscall
// [OUTPUT]: 导出 RunWorkerShim，以及进程启动指纹校验（processStartSignature、isMetaProcessAlive）与进程组安全回收（killMetaProcessGroup）
// [POS]: internal/runner 的极薄独立 setsid 宿主机 shim 实现，只负责拉起并看护子进程、流式落盘日志、原子写入 result.json 与唤醒守护进程，绝不直接触碰 SQLite
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package runner

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// RunWorkerShim executes a single detached AttemptSpec inside its own session (`setsid`),
// streams stdout/stderr to the run's live log, atomically writes result.json on exit, and
// pokes the daemon wake socket without ever opening SQLite.
func RunWorkerShim(attemptDir string, notifyWake func(homeDir string)) error {
	signal.Ignore(syscall.SIGHUP)

	var spec AttemptSpec
	if err := readJSONFile(filepath.Join(attemptDir, "spec.json"), &spec); err != nil {
		return fmt.Errorf("read attempt spec: %w", err)
	}
	start := time.Now()
	shimPID := os.Getpid()
	shimPGID, _ := syscall.Getpgid(shimPID)
	if shimPGID <= 0 {
		shimPGID = shimPID
	}
	startSig := processStartSignature(shimPID)

	meta := AttemptMeta{
		AttemptID:      spec.AttemptID,
		RunID:          spec.RunID,
		ShimPID:        shimPID,
		ShimPGID:       shimPGID,
		StartSignature: startSig,
		StartedAt:      start.UTC(),
	}
	_ = writeJSONAtomic(filepath.Join(attemptDir, "meta.json"), meta)

	logW, closeLog := openShimLog(spec.LogPath, spec.TurnSeq)
	defer closeLog()

	cmd := exec.Command(spec.Command, spec.Args...)
	if spec.Dir != "" {
		cmd.Dir = spec.Dir
	}
	if len(spec.Env) > 0 {
		cmd.Env = spec.Env
	}
	if spec.Stdin != "" {
		cmd.Stdin = strings.NewReader(spec.Stdin)
	}

	var stdout, stderr bytes.Buffer
	switch spec.RunnerName {
	case "claude":
		cmd.Stdout = &stdout
		cmd.Stderr = io.MultiWriter(&stderr, logW)
	case "shell":
		mw := io.MultiWriter(&stdout, logW)
		cmd.Stdout = mw
		cmd.Stderr = mw
	default:
		cmd.Stdout = io.MultiWriter(&stdout, logW)
		cmd.Stderr = io.MultiWriter(&stderr, logW)
	}

	if err := cmd.Start(); err != nil {
		res := AttemptResult{
			AttemptID:  spec.AttemptID,
			RunID:      spec.RunID,
			ExitCode:   127,
			Error:      fmt.Sprintf("%s start failed: %v", spec.RunnerName, err),
			DurationMS: time.Since(start).Milliseconds(),
			FinishedAt: time.Now().UTC(),
		}
		_ = writeJSONAtomic(filepath.Join(attemptDir, "result.json"), res)
		if notifyWake != nil && spec.HomeDir != "" {
			notifyWake(spec.HomeDir)
		}
		return nil
	}

	meta.ChildPID = cmd.Process.Pid
	_ = writeJSONAtomic(filepath.Join(attemptDir, "meta.json"), meta)

	// Explicit cancellation signal forwarding: only CancelRun / CloseTeam sends SIGTERM to the shim.
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	var runErr error
	var cancelledBySignal bool
	select {
	case runErr = <-waitDone:
	case <-sigCh:
		cancelledBySignal = true
		if cmd.Process != nil && cmd.Process.Pid > 0 {
			_ = cmd.Process.Signal(syscall.SIGTERM)
		}
		timer := time.NewTimer(defaultCancelGrace)
		select {
		case runErr = <-waitDone:
			timer.Stop()
		case <-timer.C:
			if cmd.Process != nil && cmd.Process.Pid > 0 {
				_ = syscall.Kill(-shimPGID, syscall.SIGKILL)
				_ = cmd.Process.Kill()
			}
			runErr = <-waitDone
		}
	}
	signal.Stop(sigCh)

	res := finalizeShimResult(spec, stdout.String(), stderr.String(), logW, runErr, cancelledBySignal, time.Since(start))
	_ = writeJSONAtomic(filepath.Join(attemptDir, "result.json"), res)
	if notifyWake != nil && spec.HomeDir != "" {
		notifyWake(spec.HomeDir)
	}
	return nil
}

func openShimLog(logPath string, turnSeq int) (io.Writer, func()) {
	if strings.TrimSpace(logPath) == "" {
		return io.Discard, func() {}
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return io.Discard, func() {}
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return io.Discard, func() {}
	}
	if turnSeq < 1 {
		turnSeq = 1
	}
	_, _ = fmt.Fprintf(f, "\n=== Turn #%d [%s] ===\n", turnSeq, time.Now().UTC().Format(time.RFC3339))
	return &syncWriter{w: f}, func() { _ = f.Close() }
}

func finalizeShimResult(spec AttemptSpec, rawOut, rawErr string, logW io.Writer, runErr error, cancelled bool, elapsed time.Duration) AttemptResult {
	res := AttemptResult{
		AttemptID:  spec.AttemptID,
		RunID:      spec.RunID,
		StderrTail: trim(rawErr, 500),
		DurationMS: elapsed.Milliseconds(),
		FinishedAt: time.Now().UTC(),
	}
	switch spec.RunnerName {
	case "peer":
		res.Output = strings.TrimSpace(rawOut)
		afterCost, afterIn, afterOut := ReadPeerTopicUsage(spec.PeerHome, spec.PeerTopic)
		if spec.PrevOK || !spec.Warm {
			res.CostUSD = max(0.0, afterCost-spec.PrevCost)
			res.InputTokens = max(int64(0), afterIn-spec.PrevInTok)
			res.OutputTokens = max(int64(0), afterOut-spec.PrevOutTok)
		}
	case "claude":
		text, costUSD, inTok, outTok, sessionID, streamOK := ParseClaudeStreamJSON(rawOut)
		if !streamOK {
			text, costUSD, inTok, outTok = ParseClaudeJSON(rawOut)
		}
		if text != "" {
			_, _ = io.WriteString(logW, text+"\n")
		}
		res.Output = text
		res.CostUSD = costUSD
		res.InputTokens = inTok
		res.OutputTokens = outTok
		res.SessionID = sessionID
	default:
		res.Output = strings.TrimSpace(rawOut)
	}

	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = 1
		}
		switch spec.RunnerName {
		case "peer":
			res.Error = fmt.Sprintf("peer %s failed: %v: %s", spec.Agent, runErr, trim(rawErr, 500))
		case "claude":
			res.Error = fmt.Sprintf("claude failed: %v: %s", runErr, trim(rawErr, 500))
		default:
			res.Error = fmt.Sprintf("shell failed: %v: %s", runErr, trim(res.Output, 500))
		}
		if cancelled && res.ExitCode == 0 {
			res.ExitCode = 143
		}
	}
	return res
}

func processStatAndStart(pid int) (stat, startSig string) {
	if pid <= 0 {
		return "", ""
	}
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "stat=,lstart=").Output()
	if err != nil {
		return "", ""
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) < 2 {
		return "", ""
	}
	return fields[0], strings.Join(fields[1:], " ")
}

func processStartSignature(pid int) string {
	_, sig := processStatAndStart(pid)
	return sig
}

func isMetaProcessAlive(meta AttemptMeta) bool {
	if meta.ShimPID <= 0 {
		return false
	}
	if err := syscall.Kill(meta.ShimPID, 0); err != nil {
		return false
	}
	stat, cur := processStatAndStart(meta.ShimPID)
	if stat == "" || strings.HasPrefix(stat, "Z") {
		return false
	}
	if meta.StartSignature != "" && (cur == "" || cur != meta.StartSignature) {
		return false
	}
	return true
}

func killMetaProcessGroup(meta AttemptMeta, grace time.Duration) error {
	if !isMetaProcessAlive(meta) {
		return nil
	}
	if grace <= 0 {
		grace = defaultCancelGrace
	}
	pid := meta.ShimPID
	pgid := meta.ShimPGID
	if pgid <= 0 {
		pgid = pid
	}
	// Send SIGTERM to the shim first so it can gracefully reap nested supervisors (e.g. peer-bin -> agy/claude).
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		if !isMetaProcessAlive(meta) {
			return nil
		}
		time.Sleep(40 * time.Millisecond)
	}
	// Escalate to SIGKILL on the entire detached process group only after verifying identity.
	if isMetaProcessAlive(meta) {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	return nil
}
