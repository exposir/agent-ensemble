// [INPUT]: 依赖 internal/store 领域模型、本机 peer/claude/sh 子进程执行器与标准库 os/exec、encoding/json
// [OUTPUT]: 导出 Runner 接口、Response（含 SessionID）、PeerRunner/ClaudeRunner/ShellRunner、IsRateLimitError 限流分类器、IsDelegateLead 判定器、DefaultEffortForRun 角色分层推理器与 ReadLiveLog
// [POS]: internal/runner 的智能体执行适配器，注入自治契约环境变量、按角色分配推理强度、持久化 Claude stream-json 会话标识并流式落盘日志
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/exposir/agent-ensemble/internal/guard"
	"github.com/exposir/agent-ensemble/internal/sandbox"
	"github.com/exposir/agent-ensemble/internal/store"
)

type Request struct {
	HomeDir         string
	Project         store.Project
	Run             store.Run
	RootRunID       string
	WorkDir         string
	Meter           store.Meter
	SwarmHasWorkers bool
	SwarmPhase      string
}

// ActiveTurnPrompt returns the prompt for the run's latest turn while keeping Run.Goal immutable.
func ActiveTurnPrompt(r store.Run) string {
	if n := len(r.Turns); n > 0 {
		if p := strings.TrimSpace(r.Turns[n-1].Prompt); p != "" {
			return p
		}
	}
	return strings.TrimSpace(r.Goal)
}

type Response struct {
	Output       string
	CostUSD      float64
	InputTokens  int64
	OutputTokens int64
	Duration     time.Duration
	SessionID    string
}

// Runner launches a live autonomous agent inside its sandboxed work directory.
type Runner interface {
	Name() string
	Run(ctx context.Context, req Request) (Response, error)
}

// IsRateLimitError classifies transient upstream LLM / gateway rate-limit and quota throttling errors
// (including peer CLI exit code 4 and HTTP 429 / overloaded responses) so the daemon can suspend and
// warm-retry the run with AIMD backoff instead of failing the turn.
func IsRateLimitError(err error, output string) bool {
	if err == nil {
		return false
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 4 {
		return true
	}
	combined := strings.ToLower(err.Error() + "\n" + output)
	for _, needle := range []string{
		"http 429",
		"status 429",
		"status: 429",
		`"status":429`,
		`"status": 429`,
		"code 429",
		"code: 429",
		`"code":429`,
		`"code": 429`,
		"error 429",
		"429 too many",
		"rate limit",
		"rate_limit",
		"rate-limit",
		"ratelimit",
		"too many requests",
		"overloaded_error",
		"resource_exhausted",
		"throttled",
		"throttling",
	} {
		if strings.Contains(combined, needle) {
			return true
		}
	}
	return false
}

// AdaptModelForAgent resolves the effective model (defaulting to store.DefaultModel = "group/deepseek1214",
// i.e. DeepSeek-V4.1-Flash-1214 via magpie) and formats it for each underlying peer agent CLI.
func AdaptModelForAgent(agent, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = store.DefaultModel
	}
	base, eff := raw, ""
	if idx := strings.IndexByte(raw, '#'); idx >= 0 {
		base = raw[:idx]
		eff = raw[idx+1:]
	}
	prov, core := "", base
	if idx := strings.IndexByte(core, ':'); idx >= 0 {
		prov = core[:idx]
		core = core[idx+1:]
	}
	core = strings.TrimSuffix(core, "[1m]")
	lower := strings.ToLower(core)
	if lower == "deepseek1214" || lower == "group/deepseek1214" || lower == "deepseek-flash-1214" {
		if eff == "" {
			eff = "max"
		}
		switch agent {
		case "dst":
			if prov == "" {
				prov = "magpie"
			}
			return prov + ":group/deepseek1214#" + eff
		case "claude":
			return "group/deepseek1214[1m]#" + eff
		case "codex":
			return "group/deepseek1214#" + eff
		default:
			return "group/deepseek1214"
		}
	}
	return raw
}

// DefaultEffortForRun selects a role-appropriate reasoning tier when the model spec
// does not explicitly pin `#<effort>`:
//   - Leaf collector/executor teammates (`depth > 0`) default to `medium` (eliminating 5x-8x `<thinking>` bloat on simple tool/collection turns).
//   - Adversarial verifiers/auditors/reviewers and root Team Leads (`depth == 0`) default to `high` (deep reasoning without runaway 60k-token `#max` monologues, while explicit `#max` is always honored).
func DefaultEffortForRun(r store.Run) string {
	if r.Depth == 0 {
		return "high"
	}
	lbl := strings.ToLower(strings.TrimSpace(r.Label))
	for _, kw := range []string{"verify", "verifier", "audit", "review", "critic", "skeptic", "judge", "arch"} {
		if strings.Contains(lbl, kw) {
			return "high"
		}
	}
	return "medium"
}

// AdaptModelForRequest applies role-aware effort tiering unless an explicit `#effort` was specified.
func AdaptModelForRequest(agent string, req Request) string {
	raw := strings.TrimSpace(req.Run.Model)
	if raw == "" {
		raw = strings.TrimSpace(req.Project.DefaultModel)
	}
	if raw == "" {
		raw = store.DefaultModel
	}
	if !strings.Contains(raw, "#") {
		raw = raw + "#" + DefaultEffortForRun(req.Run)
	}
	return AdaptModelForAgent(agent, raw)
}

func splitModelAndEffort(spec string) (model, effort string) {
	spec = strings.TrimSpace(spec)
	if idx := strings.IndexByte(spec, '#'); idx >= 0 {
		return strings.TrimSpace(spec[:idx]), strings.TrimSpace(spec[idx+1:])
	}
	return spec, ""
}

// IsDelegateLead reports whether the run is a root Session Lead (team/chief at depth 0)
// that must orchestrate teammates rather than inspect code or edit files directly.
func IsDelegateLead(r store.Run) bool {
	if r.Depth != 0 {
		return false
	}
	mode := effectiveMode(r)
	return mode == store.RunModeTeam || mode == store.RunModeChief
}

func resolveEnsembleBin() string {
	if exe, err := os.Executable(); err == nil && exe != "" {
		if strings.Contains(strings.ToLower(filepath.Base(exe)), "ensemble") {
			return exe
		}
	}
	if bin, err := exec.LookPath("ensemble"); err == nil && bin != "" {
		return bin
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		return exe
	}
	return "ensemble"
}

func delegateSettingsFor(req Request) string {
	settingsPath, _ := guard.EnsureDelegateAssets(req.HomeDir, resolveEnsembleBin())
	return settingsPath
}

func delegateClaudeArgs(req Request) []string {
	swarmGateway := guard.IsSwarmGateway(req.Run)
	if !IsDelegateLead(req.Run) && !swarmGateway {
		return nil
	}
	args := []string{"--tools", "Bash,Read"}
	if sp := delegateSettingsFor(req); sp != "" {
		args = append(args, "--settings", sp)
	}
	prompt := guard.DelegateModeSystemPrompt
	if swarmGateway {
		prompt = guard.SwarmGatewaySystemPrompt
	}
	args = append(args, "--append-system-prompt", prompt)
	return args
}

func claudeRoleArgs(req Request) []string {
	if IsDelegateLead(req.Run) || guard.IsSwarmGateway(req.Run) {
		return delegateClaudeArgs(req)
	}
	return []string{"--append-system-prompt", guard.WorkerAutonomySystemPrompt}
}

func workerEnv(req Request) []string {
	rootID := strings.TrimSpace(req.RootRunID)
	if rootID == "" {
		rootID = req.Run.ID
		if req.Run.ParentRunID != "" {
			rootID = req.Run.ParentRunID
		}
	}
	extra := map[string]string{
		"ENSEMBLE_HOME":        req.HomeDir,
		"ENSEMBLE_PROJECT":     req.Project.Name,
		"ENSEMBLE_RUN_ID":      req.Run.ID,
		"ENSEMBLE_ROOT_RUN_ID": rootID,
		"ENSEMBLE_DEPTH":       strconv.Itoa(req.Run.Depth),
	}
	if IsDelegateLead(req.Run) {
		extra["ENSEMBLE_DELEGATE_MODE"] = "1"
		extra["ENSEMBLE_HOOK_ROLE"] = "delegate-lead"
		extra["ENSEMBLE_DELEGATE_SETTINGS"] = delegateSettingsFor(req)
		extra["ENSEMBLE_DELEGATE_SYSTEM_PROMPT"] = guard.DelegateModeSystemPrompt
	} else if guard.IsSwarmGateway(req.Run) {
		extra["ENSEMBLE_DELEGATE_MODE"] = "1"
		extra["ENSEMBLE_HOOK_ROLE"] = "swarm-gateway"
		extra["ENSEMBLE_DELEGATE_SETTINGS"] = delegateSettingsFor(req)
		extra["ENSEMBLE_DELEGATE_SYSTEM_PROMPT"] = guard.SwarmGatewaySystemPrompt
		phase := strings.ToLower(strings.TrimSpace(req.SwarmPhase))
		if phase == "" {
			phase = "launch"
			if req.SwarmHasWorkers {
				phase = "observe"
			}
		}
		extra["ENSEMBLE_SWARM_GATEWAY_MODE"] = phase
	} else {
		extra["ENSEMBLE_WORKER_SYSTEM_PROMPT"] = guard.WorkerAutonomySystemPrompt
	}
	// Avoid macOS headless launchd TCC kernel hang on ~/OrbStack Network Volume mounts
	// by letting claude-magpie.sh use its local docker.sock key reader when unset.
	if os.Getenv("CLAUDE_MAGPIE_KEYS_FILE") == "" && os.Getenv("MAGPIE_CLAUDE_KEY") == "" {
		if _, err := exec.LookPath("docker"); err == nil {
			extra["CLAUDE_MAGPIE_KEYS_FILE"] = "/nonexistent"
		}
	}
	return guard.BuildWorkerEnv(os.Environ(), req.HomeDir, req.Project.Path, extra)
}

const defaultCancelGrace = 3500 * time.Millisecond

// bindProcessGroup puts the worker in its own Unix process group and terminates it cleanly on
// context cancellation: SIGTERM first (giving nested supervisors like `peer-bin` time to reap
// their own setsid child sessions such as `claude`), escalating to SIGKILL after grace if needed.
func bindProcessGroup(cmd *exec.Cmd) {
	bindProcessGroupWithGrace(cmd, defaultCancelGrace)
}

func bindProcessGroupWithGrace(cmd *exec.Cmd, grace time.Duration) {
	if grace <= 0 {
		grace = defaultCancelGrace
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil || cmd.Process.Pid <= 0 {
			return nil
		}
		pid := cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		_ = syscall.Kill(pid, syscall.SIGTERM)
		deadline := time.Now().Add(grace)
		for time.Now().Before(deadline) {
			if err := syscall.Kill(-pid, 0); errors.Is(err, syscall.ESRCH) {
				return nil
			}
			time.Sleep(40 * time.Millisecond)
		}
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		return cmd.Process.Kill()
	}
	cmd.WaitDelay = grace + 500*time.Millisecond
}

// ---------------- Live Run Logs & Peer Stream Tail ----------------

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (sw *syncWriter) Write(p []byte) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.w.Write(p)
}

func LogFilePath(homeDir, runID string) string {
	return filepath.Join(homeDir, "logs", runID+".log")
}

func openRunLog(req Request) (io.Writer, func()) {
	if req.HomeDir == "" || req.Run.ID == "" {
		return io.Discard, func() {}
	}
	dir := filepath.Join(req.HomeDir, "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return io.Discard, func() {}
	}
	f, err := os.OpenFile(LogFilePath(req.HomeDir, req.Run.ID), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return io.Discard, func() {}
	}
	turnNum := len(req.Run.Turns)
	if turnNum < 1 {
		turnNum = 1
	}
	_, _ = fmt.Fprintf(f, "\n=== Turn #%d [%s] ===\n", turnNum, time.Now().UTC().Format(time.RFC3339))
	sw := &syncWriter{w: f}
	return sw, func() { _ = f.Close() }
}

// ReadLiveLog returns the tail of the run's live log file, augmented with any in-flight
// streaming tokens/tool calls from ~/.peer/topics/ens-<runID>/raw/ while active.
func ReadLiveLog(homeDir, peerHome, runID string, isActive bool, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = 24 * 1024
	}
	var parts []string
	if homeDir != "" && runID != "" {
		if tail := readTailFile(LogFilePath(homeDir, runID), maxBytes); tail != "" {
			parts = append(parts, tail)
		}
	}
	if isActive {
		if peerHome == "" {
			peerHome = resolvePeerHome()
		}
		if livePeer := ExtractPeerLiveTail(peerHome, "ens-"+runID, 8000); livePeer != "" {
			parts = append(parts, "[peer live stream]\n"+livePeer)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n\n"))
}

func readTailFile(path string, maxBytes int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return ""
	}
	offset := st.Size() - int64(maxBytes)
	if offset < 0 {
		offset = 0
	}
	buf := make([]byte, st.Size()-offset)
	n, _ := f.ReadAt(buf, offset)
	return strings.TrimSpace(string(buf[:n]))
}

// ExtractPeerLiveTail extracts readable in-flight text deltas and tool names from the newest
// raw log in ~/.peer/topics/<topic>/raw/ while a peer turn is running.
func ExtractPeerLiveTail(peerHome, topic string, maxChars int) string {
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
	if _, err := os.Stat(latest + ".answer"); err == nil {
		// Turn already finalized; main run log has or will immediately have the final answer.
		return ""
	}
	chunk := readTailFile(latest, 128*1024)
	if chunk == "" {
		return ""
	}

	var b strings.Builder
	for _, line := range strings.Split(chunk, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "{") {
			b.WriteString(line)
			b.WriteByte('\n')
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		// 1. pi / stream delta format: assistantMessageEvent.delta
		if ame, ok := obj["assistantMessageEvent"].(map[string]any); ok {
			if d, ok := ame["delta"].(string); ok {
				b.WriteString(d)
				continue
			}
		}
		// 2. Claude stream-json format: content_block_delta -> delta.text
		if delta, ok := obj["delta"].(map[string]any); ok {
			if d, ok := delta["text"].(string); ok {
				b.WriteString(d)
				continue
			}
		}
		// 2b. Claude verbose stream-json assistant turn messages: message.content[]
		if typ, _ := obj["type"].(string); typ == "assistant" {
			if msg, ok := obj["message"].(map[string]any); ok {
				if items, ok := msg["content"].([]any); ok {
					for _, it := range items {
						cm, _ := it.(map[string]any)
						switch cm["type"] {
						case "text":
							if t, _ := cm["text"].(string); strings.TrimSpace(t) != "" {
								b.WriteString(strings.TrimSpace(t))
								b.WriteByte('\n')
							}
						case "tool_use":
							tname, _ := cm["name"].(string)
							desc := ""
							if inp, ok := cm["input"].(map[string]any); ok {
								if d, _ := inp["description"].(string); d != "" {
									desc = " — " + d
								} else if c, _ := inp["command"].(string); c != "" {
									desc = " — " + trim(c, 80)
								}
							}
							if tname != "" {
								fmt.Fprintf(&b, "[tool: %s%s]\n", tname, desc)
							}
						}
					}
					continue
				}
			}
		}
		// 3. Tool call announcements
		if typ, _ := obj["type"].(string); typ == "tool_execution_start" || typ == "tool_use" {
			if name, _ := obj["toolName"].(string); name != "" {
				fmt.Fprintf(&b, "\n[tool: %s]\n", name)
			} else if name, _ := obj["name"].(string); name != "" {
				fmt.Fprintf(&b, "\n[tool: %s]\n", name)
			}
		}
	}
	out := strings.TrimSpace(b.String())
	if maxChars > 0 && len(out) > maxChars {
		out = "..." + out[len(out)-maxChars:]
	}
	return out
}

// ---------------- PeerRunner (reuses local `peer` CLI & all 6 adapters) ----------------

type PeerRunner struct {
	PeerBin  string
	PeerHome string
}

func NewPeerRunner() *PeerRunner {
	bin, _ := exec.LookPath("peer")
	if bin == "" {
		bin = "peer"
	}
	return &PeerRunner{PeerBin: bin, PeerHome: resolvePeerHome()}
}

func resolvePeerHome() string {
	if v := strings.TrimSpace(os.Getenv("PEER_HOME")); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".peer"
	}
	return filepath.Join(home, ".peer")
}

type peerStateUsage struct {
	Usage *struct {
		Turns        int     `json:"turns"`
		InputTokens  int64   `json:"input_tokens"`
		OutputTokens int64   `json:"output_tokens"`
		CostUSD      float64 `json:"cost_usd"`
	} `json:"usage"`
}

func readPeerTopicStats(peerHome, topic string) (turns int, costUSD float64, inTok, outTok int64) {
	if peerHome == "" || topic == "" {
		return 0, 0, 0, 0
	}
	b, err := os.ReadFile(filepath.Join(peerHome, "topics", topic, "state.json"))
	if err != nil {
		return 0, 0, 0, 0
	}
	var st peerStateUsage
	if err := json.Unmarshal(b, &st); err != nil || st.Usage == nil {
		return 0, 0, 0, 0
	}
	return st.Usage.Turns, st.Usage.CostUSD, st.Usage.InputTokens, st.Usage.OutputTokens
}

const (
	chiefCompactionTurns       = 24
	chiefCompactionInputTokens = 450_000
)

// ShouldCompactChiefTopic returns true when a long-lived Session Lead's warm peer topic has grown
// past the rolling compaction budget and should rotate cleanly onto a compacted session.
func ShouldCompactChiefTopic(mode store.RunMode, prevTurns int, prevInTok int64) bool {
	if (mode != store.RunModeTeam && mode != store.RunModeChief) || prevTurns <= 0 {
		return false
	}
	return prevTurns >= chiefCompactionTurns || prevInTok >= chiefCompactionInputTokens
}

func compactPeerTopic(peerHome, topic string) bool {
	if peerHome == "" || topic == "" {
		return false
	}
	src := filepath.Join(peerHome, "topics", topic)
	if _, err := os.Stat(src); err != nil {
		return false
	}
	dst := fmt.Sprintf("%s.archive-%d", src, time.Now().UTC().Unix())
	return os.Rename(src, dst) == nil
}

// ReadPeerTopicUsage extracts real token and USD spend from ~/.peer/topics/<topic>/state.json.
func ReadPeerTopicUsage(peerHome, topic string) (costUSD float64, inTok, outTok int64) {
	_, costUSD, inTok, outTok = readPeerTopicStats(peerHome, topic)
	return costUSD, inTok, outTok
}

func (r *PeerRunner) Name() string { return "peer" }

func (r *PeerRunner) Run(ctx context.Context, req Request) (Response, error) {
	start := time.Now()
	agent := req.Run.AgentCLI
	if agent == "" {
		agent = req.Project.DefaultAgent
	}
	if agent == "" {
		agent = store.DefaultAgent
	}
	model := AdaptModelForRequest(agent, req)

	peerHome := r.PeerHome
	if peerHome == "" {
		peerHome = resolvePeerHome()
	}
	topic := "ens-" + req.Run.ID
	prevTurns, prevCost, prevIn, prevOut := readPeerTopicStats(peerHome, topic)
	compacted := false
	if ShouldCompactChiefTopic(req.Run.Mode, prevTurns, prevIn) && compactPeerTopic(peerHome, topic) {
		prevTurns, prevCost, prevIn, prevOut = 0, 0, 0, 0
		compacted = true
	}
	isWarmSession := prevTurns > 0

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

	logW, closeLog := openRunLog(req)
	defer closeLog()

	cmd := exec.CommandContext(ctx, r.PeerBin, args...)
	bindProcessGroup(cmd)
	cmd.Env = workerEnv(req)
	cmd.Stdin = strings.NewReader(prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = io.MultiWriter(&stdout, logW)
	cmd.Stderr = io.MultiWriter(&stderr, logW)

	err := cmd.Run()
	out := strings.TrimSpace(stdout.String())
	afterCost, afterIn, afterOut := ReadPeerTopicUsage(peerHome, topic)
	costUSD := max(0.0, afterCost-prevCost)
	inTok := max(int64(0), afterIn-prevIn)
	outTok := max(int64(0), afterOut-prevOut)
	resp := Response{
		Output:       out,
		CostUSD:      costUSD,
		InputTokens:  inTok,
		OutputTokens: outTok,
		Duration:     time.Since(start),
	}
	if err != nil {
		return resp, fmt.Errorf("peer %s failed: %w: %s", agent, err, trim(stderr.String(), 500))
	}
	return resp, nil
}

// ---------------- Direct ClaudeRunner ----------------

type ClaudeRunner struct {
	Bin string
}

func NewClaudeRunner() *ClaudeRunner {
	bin, _ := exec.LookPath("claude")
	if bin == "" {
		bin = "claude"
	}
	return &ClaudeRunner{Bin: bin}
}

func (r *ClaudeRunner) Name() string { return "claude" }

type claudeJSONOutput struct {
	Result       string  `json:"result"`
	TotalCostUSD float64 `json:"total_cost_usd"`
	Usage        struct {
		InputTokens  int64 `json:"input_tokens"`
		OutputTokens int64 `json:"output_tokens"`
	} `json:"usage"`
}

func ParseClaudeJSON(raw string) (text string, costUSD float64, inTok, outTok int64) {
	var parsed claudeJSONOutput
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &parsed); err == nil && (parsed.Result != "" || parsed.TotalCostUSD > 0 || parsed.Usage.InputTokens > 0) {
		return strings.TrimSpace(parsed.Result), parsed.TotalCostUSD, parsed.Usage.InputTokens, parsed.Usage.OutputTokens
	}
	return strings.TrimSpace(raw), 0, 0, 0
}

func (r *ClaudeRunner) Run(ctx context.Context, req Request) (Response, error) {
	start := time.Now()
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

	logW, closeLog := openRunLog(req)
	defer closeLog()

	cmd := exec.CommandContext(ctx, r.Bin, args...)
	bindProcessGroup(cmd)
	cmd.Dir = req.WorkDir
	cmd.Env = workerEnv(req)
	cmd.Stdin = strings.NewReader(prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.MultiWriter(&stderr, logW)

	err := cmd.Run()
	raw := stdout.String()
	text, costUSD, inTok, outTok, sessionID, streamOK := ParseClaudeStreamJSON(raw)
	if !streamOK {
		text, costUSD, inTok, outTok = ParseClaudeJSON(raw)
	}
	if text != "" {
		_, _ = io.WriteString(logW, text+"\n")
	}
	resp := Response{
		Output:       text,
		CostUSD:      costUSD,
		InputTokens:  inTok,
		OutputTokens: outTok,
		Duration:     time.Since(start),
		SessionID:    sessionID,
	}
	if err != nil {
		return resp, fmt.Errorf("claude failed: %w: %s", err, trim(stderr.String(), 500))
	}
	return resp, nil
}

// ---------------- ShellRunner (deterministic shell execution & testing) ----------------

type ShellRunner struct{}

func NewShellRunner() *ShellRunner { return &ShellRunner{} }

func (r *ShellRunner) Name() string { return "shell" }

func (r *ShellRunner) Run(ctx context.Context, req Request) (Response, error) {
	start := time.Now()
	logW, closeLog := openRunLog(req)
	defer closeLog()

	goalCmd := ActiveTurnPrompt(req.Run)
	var cmd *exec.Cmd
	if effectiveSandbox(req) == store.SandboxOrbStack {
		if _, err := exec.LookPath("docker"); err != nil {
			return Response{Duration: time.Since(start)}, fmt.Errorf("orbstack sandbox requires docker/orbstack CLI in PATH: %w", err)
		}
		cmd = exec.CommandContext(ctx, "docker", sandbox.BuildOrbStackArgs(req.WorkDir, "", goalCmd)...)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", goalCmd)
		cmd.Dir = req.WorkDir
	}
	bindProcessGroup(cmd)
	cmd.Env = workerEnv(req)
	var buf bytes.Buffer
	mw := io.MultiWriter(&buf, logW)
	cmd.Stdout = mw
	cmd.Stderr = mw
	err := cmd.Run()
	out := strings.TrimSpace(buf.String())
	if err != nil {
		return Response{Output: out, Duration: time.Since(start)}, fmt.Errorf("shell failed: %w: %s", err, trim(out, 500))
	}
	return Response{Output: out, Duration: time.Since(start)}, nil
}

func trim(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
