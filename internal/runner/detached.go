// [INPUT]: 依赖同包 Runner 实现、internal/sandbox、internal/store 与标准库 context/encoding/json/os/os/exec/syscall
// [OUTPUT]: 导出 ErrDaemonDetaching、ExitCodeError、AttemptLease、AttemptSpec、AttemptMeta、AttemptResult、AttemptState、DetachedCapable 与 DetachedRunner
// [POS]: internal/runner 的脱管执行器适配层，将外部 worker 进程通过独立 setsid shim 启动并经 attempts/<runID>/ 磁盘契约实现重启零中断与 Re-attach
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
)

// ErrDaemonDetaching signals that the daemon received shutdown/restart while leaving the
// detached worker shim alive so the next daemon instance can re-attach without losing work.
var ErrDaemonDetaching = errors.New("daemon detaching while detached worker shim stays alive")

// ExitCodeError preserves numeric subprocess exit codes across detached result envelopes
// (for example peer exit code 4 => 429 rate-limit classification).
type ExitCodeError struct {
	Code int
	Msg  string
}

func (e *ExitCodeError) Error() string {
	if e == nil {
		return ""
	}
	if e.Msg != "" {
		return e.Msg
	}
	return fmt.Sprintf("exit status %d", e.Code)
}

// AttemptLease serializes the exact sandbox lease fields needed for deterministic verification
// and cleanup when a restarted daemon re-attaches to an in-flight worker shim.
type AttemptLease struct {
	Mode          store.SandboxMode `json:"mode"`
	WorkDir       string            `json:"work_dir"`
	BranchName    string            `json:"branch_name,omitempty"`
	RepoRoot      string            `json:"repo_root,omitempty"`
	ProtectedRefs map[string]string `json:"protected_refs,omitempty"`
	RecWorkDir    string            `json:"rec_work_dir,omitempty"`
	RecBranchName string            `json:"rec_branch_name,omitempty"`
	SwarmGateway  bool              `json:"swarm_gateway,omitempty"`
}

// AttemptSpec is the immutable launch contract written atomically before spawning `_worker-shim`.
type AttemptSpec struct {
	AttemptID  string       `json:"attempt_id"`
	RunID      string       `json:"run_id"`
	TurnSeq    int          `json:"turn_seq"`
	RunnerName string       `json:"runner_name"`
	HomeDir    string       `json:"home_dir"`
	Command    string       `json:"command"`
	Args       []string     `json:"args"`
	Dir        string       `json:"dir"`
	Env        []string     `json:"env"`
	Stdin      string       `json:"stdin"`
	LogPath    string       `json:"log_path"`
	PeerHome   string       `json:"peer_home,omitempty"`
	PeerTopic  string       `json:"peer_topic,omitempty"`
	PrevCost   float64      `json:"prev_cost,omitempty"`
	PrevInTok  int64        `json:"prev_in_tok,omitempty"`
	PrevOutTok int64        `json:"prev_out_tok,omitempty"`
	PrevOK     bool         `json:"prev_ok,omitempty"`
	Warm       bool         `json:"warm,omitempty"`
	Agent      string       `json:"agent,omitempty"`
	Lease      AttemptLease `json:"lease"`
	StartedAt  time.Time    `json:"started_at"`
}

// AttemptMeta records the detached shim's PID/PGID and kernel process start fingerprint so
// explicit cancellation never kills an unrelated process after PID reuse.
type AttemptMeta struct {
	AttemptID      string    `json:"attempt_id"`
	RunID          string    `json:"run_id"`
	ShimPID        int       `json:"shim_pid"`
	ShimPGID       int       `json:"shim_pgid"`
	ChildPID       int       `json:"child_pid,omitempty"`
	StartSignature string    `json:"start_signature,omitempty"`
	StartedAt      time.Time `json:"started_at"`
}

// AttemptResult is written atomically by `_worker-shim` when the worker exits.
type AttemptResult struct {
	AttemptID    string    `json:"attempt_id"`
	RunID        string    `json:"run_id"`
	ExitCode     int       `json:"exit_code"`
	Output       string    `json:"output"`
	StderrTail   string    `json:"stderr_tail,omitempty"`
	Error        string    `json:"error,omitempty"`
	CostUSD      float64   `json:"cost_usd,omitempty"`
	InputTokens  int64     `json:"input_tokens,omitempty"`
	OutputTokens int64     `json:"output_tokens,omitempty"`
	SessionID    string    `json:"session_id,omitempty"`
	DurationMS   int64     `json:"duration_ms"`
	FinishedAt   time.Time `json:"finished_at"`
}

type AttemptState int

const (
	AttemptNone AttemptState = iota
	AttemptRunning
	AttemptCompleted
	AttemptDead
)

// DetachedCapable marks runners whose workers outlive daemon restarts via detached shims.
type DetachedCapable interface {
	Runner
	StartDetached(req Request, lease AttemptLease) error
	WaitDetached(daemonCtx, cancelCtx context.Context, homeDir, runID string) (Response, error)
	InspectAttempt(homeDir, runID string) (AttemptState, *AttemptSpec, *AttemptMeta, *AttemptResult)
	CancelAttempt(homeDir, runID string) error
	CleanupAttempt(homeDir, runID string)
}

func AttemptDir(homeDir, runID string) string {
	return filepath.Join(homeDir, "attempts", runID)
}

func writeJSONAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d.%d", path, os.Getpid(), time.Now().UnixNano())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func readJSONFile(path string, dst any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

// DetachedRunner launches peer/claude/shell workers through an independent setsid
// `ensemble _worker-shim` process so daemon restarts never kill in-flight runs.
type DetachedRunner struct {
	Base          Runner
	ShimBin       string
	ShimExtraArgs []string
	PollInterval  time.Duration
}

func NewDetachedRunner(base Runner, shimBin string) *DetachedRunner {
	if strings.TrimSpace(shimBin) == "" {
		shimBin = resolveEnsembleBin()
	}
	return &DetachedRunner{
		Base:         base,
		ShimBin:      shimBin,
		PollInterval: 60 * time.Millisecond,
	}
}

func (r *DetachedRunner) Name() string {
	if r.Base != nil {
		return r.Base.Name()
	}
	return "detached"
}

func (r *DetachedRunner) Run(ctx context.Context, req Request) (Response, error) {
	lease := AttemptLease{Mode: req.Run.SandboxMode, WorkDir: req.WorkDir}
	if err := r.StartDetached(req, lease); err != nil {
		return Response{}, err
	}
	defer r.CleanupAttempt(req.HomeDir, req.Run.ID)
	return r.WaitDetached(context.Background(), ctx, req.HomeDir, req.Run.ID)
}

func (r *DetachedRunner) BuildAttemptSpec(req Request, lease AttemptLease) (AttemptSpec, error) {
	turnSeq := len(req.Run.Turns)
	if turnSeq < 1 {
		turnSeq = 1
	}
	spec := AttemptSpec{
		AttemptID:  store.NewID("att"),
		RunID:      req.Run.ID,
		TurnSeq:    turnSeq,
		RunnerName: r.Name(),
		HomeDir:    req.HomeDir,
		Dir:        req.WorkDir,
		LogPath:    LogFilePath(req.HomeDir, req.Run.ID),
		Lease:      lease,
		StartedAt:  time.Now().UTC(),
	}

	switch b := r.Base.(type) {
	case *PeerRunner:
		topic := "ens-" + req.Run.ID
		peerHome := resolvePeerHomeForRun(b.PeerHome, req.HomeDir, topic)
		prevTurns, prevCost, prevIn, prevOut, prevStatsOK := readPeerTopicStats(peerHome, topic)
		compacted := false
		if ShouldCompactChiefTopic(req.Run.Mode, prevTurns, prevIn) && compactPeerTopic(peerHome, topic) {
			prevTurns, prevCost, prevIn, prevOut, prevStatsOK = 0, 0, 0, 0, false
			compacted = true
		}
		boundAgent, hasSession := readPeerTopicBinding(peerHome, topic)
		agent := EffectiveAgentForRequest(req)
		if boundAgent != "" && !compacted {
			agent = boundAgent
		}
		model := AdaptModelForRequest(agent, req)
		isWarmSession := prevTurns > 0 || hasSession
		args := []string{"ask", topic, "--agent", agent, "--cwd", req.WorkDir, "--scope", "ensemble-" + req.Run.ID}
		if model != "" {
			args = append(args, "--model", model)
		}
		if effectiveSandbox(req) == store.SandboxReadonly {
			args = append(args, "--readonly")
		}
		var prompt string
		switch {
		case isWarmSession:
			prompt = BuildSteerPrompt(req)
		case compacted:
			prompt = BuildCompactedChiefCard(req, readTailFile(req.Meter.StateFile, 2400), req.Run.Turns)
		default:
			prompt = BuildRuntimeCard(req)
		}
		spec.Command = b.PeerBin
		spec.Args = args
		spec.Env = withEnvOverride(workerEnv(req), "PEER_HOME", peerHome)
		spec.Stdin = prompt
		spec.PeerHome = peerHome
		spec.PeerTopic = topic
		spec.PrevCost = prevCost
		spec.PrevInTok = prevIn
		spec.PrevOutTok = prevOut
		spec.PrevOK = prevStatsOK
		spec.Warm = isWarmSession
		spec.Agent = agent
		return spec, nil

	case *ClaudeRunner:
		args := claudeRoleArgs(req)
		args = append(args, "-p", "--output-format", "stream-json", "--verbose", "--permission-mode", "auto")
		isSteer := len(req.Run.Turns) > 1
		args = append(args, claudeResumeArgs(req.Run.ClaudeSessionID, isSteer)...)
		m, eff := splitModelAndEffort(AdaptModelForRequest("claude", req))
		if m != "" {
			args = append(args, "--model", m)
		}
		if eff != "" {
			args = append(args, "--effort", eff)
		}
		prompt := BuildRuntimeCard(req)
		if isSteer {
			prompt = BuildSteerPrompt(req)
		}
		spec.Command = b.Bin
		spec.Args = args
		spec.Env = workerEnv(req)
		spec.Stdin = prompt
		return spec, nil

	case *ShellRunner:
		goalCmd := ActiveTurnPrompt(req.Run)
		if effectiveSandbox(req) == store.SandboxOrbStack {
			if _, err := exec.LookPath("docker"); err != nil {
				return AttemptSpec{}, fmt.Errorf("orbstack sandbox requires docker/orbstack CLI in PATH: %w", err)
			}
			spec.Command = "docker"
			spec.Args = sandbox.BuildOrbStackArgs(req.WorkDir, "", goalCmd)
		} else {
			spec.Command = "sh"
			spec.Args = []string{"-c", goalCmd}
		}
		spec.Env = workerEnv(req)
		return spec, nil

	default:
		return AttemptSpec{}, fmt.Errorf("detached runner does not support base runner %T", r.Base)
	}
}

func (r *DetachedRunner) StartDetached(req Request, lease AttemptLease) error {
	spec, err := r.BuildAttemptSpec(req, lease)
	if err != nil {
		return err
	}
	dir := AttemptDir(req.HomeDir, req.Run.ID)
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := writeJSONAtomic(filepath.Join(dir, "spec.json"), spec); err != nil {
		return err
	}

	args := make([]string, 0, len(r.ShimExtraArgs)+3)
	args = append(args, r.ShimExtraArgs...)
	args = append(args, "_worker-shim", "--attempt-dir", dir)

	cmd := exec.Command(r.ShimBin, args...)
	cmd.Dir = req.WorkDir
	cmd.Env = os.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err == nil {
		cmd.Stdin = devNull
		cmd.Stdout = devNull
		cmd.Stderr = devNull
		defer devNull.Close()
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start detached worker shim: %w", err)
	}
	shimPID := cmd.Process.Pid
	// Reap the setsid shim when it exits while this daemon is still alive (preventing zombies);
	// if this daemon exits first on restart, the kernel reparents the live shim to PID 1.
	go func(c *exec.Cmd) { _ = c.Wait() }(cmd)

	// Seed meta.json immediately with the spawned shim PID so rapid cancellations or restarts
	// always have a valid handle even before the shim overwrites it with ChildPID.
	seedMeta := AttemptMeta{
		AttemptID:      spec.AttemptID,
		RunID:          spec.RunID,
		ShimPID:        shimPID,
		ShimPGID:       shimPID,
		StartSignature: processStartSignature(shimPID),
		StartedAt:      time.Now().UTC(),
	}
	metaPath := filepath.Join(dir, "meta.json")
	if _, serr := os.Stat(metaPath); errors.Is(serr, os.ErrNotExist) {
		_ = writeJSONAtomic(metaPath, seedMeta)
	}
	return nil
}

func (r *DetachedRunner) InspectAttempt(homeDir, runID string) (AttemptState, *AttemptSpec, *AttemptMeta, *AttemptResult) {
	dir := AttemptDir(homeDir, runID)
	var spec AttemptSpec
	if err := readJSONFile(filepath.Join(dir, "spec.json"), &spec); err != nil {
		return AttemptNone, nil, nil, nil
	}
	var res AttemptResult
	if err := readJSONFile(filepath.Join(dir, "result.json"), &res); err == nil && res.AttemptID == spec.AttemptID {
		return AttemptCompleted, &spec, nil, &res
	}
	var meta AttemptMeta
	if err := readJSONFile(filepath.Join(dir, "meta.json"), &meta); err == nil && meta.AttemptID == spec.AttemptID {
		if isMetaProcessAlive(meta) {
			return AttemptRunning, &spec, &meta, nil
		}
		// Re-check result.json once after discovering the shim exited to eliminate a race window.
		if err := readJSONFile(filepath.Join(dir, "result.json"), &res); err == nil && res.AttemptID == spec.AttemptID {
			return AttemptCompleted, &spec, &meta, &res
		}
		return AttemptDead, &spec, &meta, nil
	}
	return AttemptDead, &spec, nil, nil
}

func (r *DetachedRunner) CancelAttempt(homeDir, runID string) error {
	dir := AttemptDir(homeDir, runID)
	var meta AttemptMeta
	if err := readJSONFile(filepath.Join(dir, "meta.json"), &meta); err == nil && meta.ShimPID > 0 {
		_ = killMetaProcessGroup(meta, defaultCancelGrace)
	}
	return nil
}

func (r *DetachedRunner) CleanupAttempt(homeDir, runID string) {
	if homeDir == "" || runID == "" {
		return
	}
	_ = os.RemoveAll(AttemptDir(homeDir, runID))
}

func (r *DetachedRunner) WaitDetached(daemonCtx, cancelCtx context.Context, homeDir, runID string) (Response, error) {
	poll := r.PollInterval
	if poll <= 0 {
		poll = 60 * time.Millisecond
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	deadMisses := 0
	for {
		state, _, _, res := r.InspectAttempt(homeDir, runID)
		switch state {
		case AttemptCompleted:
			return responseFromAttemptResult(res)
		case AttemptRunning:
			deadMisses = 0
		case AttemptDead, AttemptNone:
			deadMisses++
			if deadMisses >= 3 {
				return Response{}, fmt.Errorf("detached worker shim exited unexpectedly without result")
			}
		}

		select {
		case <-cancelCtx.Done():
			_ = r.CancelAttempt(homeDir, runID)
			// If result.json was written during graceful shutdown, collect partial usage cleanly.
			if st, _, _, r2 := r.InspectAttempt(homeDir, runID); st == AttemptCompleted && r2 != nil {
				resp, _ := responseFromAttemptResult(r2)
				return resp, cancelCtx.Err()
			}
			return Response{}, cancelCtx.Err()
		case <-daemonCtx.Done():
			// Leave the detached shim and its worker process group untouched for re-attach!
			return Response{}, ErrDaemonDetaching
		case <-ticker.C:
		}
	}
}

func responseFromAttemptResult(res *AttemptResult) (Response, error) {
	if res == nil {
		return Response{}, fmt.Errorf("missing attempt result")
	}
	resp := Response{
		Output:       res.Output,
		CostUSD:      res.CostUSD,
		InputTokens:  res.InputTokens,
		OutputTokens: res.OutputTokens,
		Duration:     time.Duration(res.DurationMS) * time.Millisecond,
		SessionID:    res.SessionID,
	}
	if res.ExitCode != 0 || res.Error != "" {
		return resp, &ExitCodeError{Code: res.ExitCode, Msg: res.Error}
	}
	return resp, nil
}
