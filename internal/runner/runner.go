package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/exposir/agent-ensemble/internal/store"
)

// Directives are structured side-effects emitted by a worker in a fenced ```ensemble-actions``` JSON block.
type Directives struct {
	Summary     string             `json:"summary"`
	EvidenceRef string             `json:"evidence_ref,omitempty"`
	Posts       []PostAction       `json:"posts,omitempty"`
	Subtasks    []SubtaskAction    `json:"subtasks,omitempty"`
	Memories    []MemoryAction     `json:"memories,omitempty"`
	Escalations []EscalationAction `json:"escalations,omitempty"`
}

type PostAction struct {
	Channel     string   `json:"channel,omitempty"`
	Kind        string   `json:"kind"`
	Mentions    []string `json:"mentions,omitempty"`
	EvidenceRef string   `json:"evidence_ref,omitempty"`
	Body        string   `json:"body"`
}

type SubtaskAction struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	RoleHint    string `json:"role_hint,omitempty"`
	VerifyCmd   string `json:"verify_cmd,omitempty"`
	Priority    int    `json:"priority,omitempty"`
}

type MemoryAction struct {
	Category  string `json:"category"`
	Content   string `json:"content"`
	SourceRef string `json:"source_ref"`
}

type EscalationAction struct {
	Category    string   `json:"category"`
	Title       string   `json:"title"`
	Context     string   `json:"context"`
	Options     []string `json:"options,omitempty"`
	Recommended string   `json:"recommended,omitempty"`
}

type Request struct {
	Project     store.Project
	Task        store.Task
	Ensemble    store.Ensemble
	WorkDir     string
	HotMemory   string
	RecentPosts []store.Post
	ColdMemory  string
}

type Response struct {
	RawOutput   string
	Directives  Directives
	CostUSD     float64
	Duration    time.Duration
	PeerTopic   string
}

// Runner executes a single worker turn in a sandboxed working directory.
type Runner interface {
	Name() string
	Run(ctx context.Context, req Request) (Response, error)
}

var actionBlockRe = regexp.MustCompile("(?s)```ensemble-actions\\s*\\n(.*?)\\n```")

// ParseDirectives extracts the structured ```ensemble-actions``` JSON block from worker output.
// If absent, falls back cleanly to using a compact summary of the raw text.
func ParseDirectives(raw string) Directives {
	m := actionBlockRe.FindStringSubmatch(raw)
	if len(m) > 1 {
		var d Directives
		if err := json.Unmarshal([]byte(strings.TrimSpace(m[1])), &d); err == nil {
			if d.Summary == "" {
				d.Summary = firstParagraph(raw, 280)
			}
			return d
		}
	}
	return Directives{Summary: firstParagraph(raw, 280)}
}

func firstParagraph(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, "\n\n"); idx > 0 && idx < maxLen {
		s = s[:idx]
	}
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > maxLen {
		return s[:maxLen] + "..."
	}
	return s
}

// AssemblePrompt builds a compact, high-signal prompt combining hot memory, recent board posts,
// optional cold memory hits, and the strict structured action protocol.
func AssemblePrompt(req Request) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are an autonomous worker inside a local Agent Ensemble system.\n")
	fmt.Fprintf(&b, "- Project: %s (`%s`)\n", req.Project.Name, req.WorkDir)
	fmt.Fprintf(&b, "- Role: %s | Ensemble ID: %s | Depth: %d/%d\n", req.Ensemble.Role, req.Ensemble.ID, req.Task.Depth, req.Project.MaxDepth)
	fmt.Fprintf(&b, "- Task ID: %s (Attempt %d/%d)\n\n", req.Task.ID, req.Task.Attempts, req.Task.MaxAttempts)

	fmt.Fprintf(&b, "## Task\n**%s**\n\n%s\n\n", req.Task.Title, req.Task.Description)
	if req.Task.VerifyCmd != "" {
		fmt.Fprintf(&b, "## Deterministic Verification Gate\nAfter your changes, the orchestrator will run:\n`%s`\n\n", req.Task.VerifyCmd)
	}
	if req.Task.LastError != "" {
		fmt.Fprintf(&b, "## Previous Attempt Failure\n```\n%s\n```\nFix the root cause before finishing.\n\n", req.Task.LastError)
	}
	if strings.TrimSpace(req.HotMemory) != "" {
		fmt.Fprintf(&b, "## Project Hot Memory (STATE.md)\n%s\n\n", trimTo(req.HotMemory, 3000))
	}
	if len(req.RecentPosts) > 0 {
		b.WriteString("## Recent Global Board Posts\n")
		for _, p := range req.RecentPosts {
			fmt.Fprintf(&b, "- #%d [%s/%s] from %s: %s (ref: %s)\n", p.Seq, p.Channel, p.Kind, p.FromEnsemble, trimTo(p.Body, 240), p.EvidenceRef)
		}
		b.WriteString("\n")
	}
	if strings.TrimSpace(req.ColdMemory) != "" {
		fmt.Fprintf(&b, "## Cold Memory Recall (agent-memory)\n%s\n\n", trimTo(req.ColdMemory, 1500))
	}

	b.WriteString(`## Guardrails & Output Contract
1. NEVER perform destructive or external write actions (git push, PR merge, delete prod data, send external messages). Emit an escalation instead with ONE clearly recommended option.
2. NEVER modify protected paths (.ensemble, .git/hooks, .env, secrets/).
3. Every memory item MUST include a concrete source_ref (file:line, commit hash, or board #seq).
4. At the end of your response, emit ONE fenced JSON block:

` + "```ensemble-actions" + `
{
  "summary": "concise outcome of what you verified/changed",
  "evidence_ref": "file path, commit, or command output reference",
  "posts": [{"channel": "global", "kind": "finding|handoff|question|blocker", "mentions": ["reviewer"], "evidence_ref": "...", "body": "..."}],
  "subtasks": [{"title": "...", "description": "...", "role_hint": "engineer|researcher|verifier", "verify_cmd": "..."}],
  "memories": [{"category": "fact|decision|pitfall|open_question", "content": "...", "source_ref": "file:line"}],
  "escalations": [{"category": "external_write|arch_choice|destructive_op", "title": "...", "context": "...", "options": ["A (Recommended): ...", "B: ..."], "recommended": "A"}]
}
` + "```" + "\n")
	return b.String()
}

func trimTo(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n...[truncated]"
}

// RecallColdMemory optionally queries local `memory` CLI (agent-memory) for relevant past context.
func RecallColdMemory(ctx context.Context, query string) string {
	bin, err := exec.LookPath("memory")
	if err != nil || strings.TrimSpace(query) == "" {
		return ""
	}
	qctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(qctx, bin, "search", query, "--limit", "3")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ---------------- PeerRunner (reuses local `peer` CLI & all 6 adapters) ----------------

type PeerRunner struct {
	PeerBin string
	Timeout time.Duration
}

func NewPeerRunner() *PeerRunner {
	bin, _ := exec.LookPath("peer")
	if bin == "" {
		bin = "peer"
	}
	return &PeerRunner{PeerBin: bin, Timeout: 20 * time.Minute}
}

func (r *PeerRunner) Name() string { return "peer" }

func (r *PeerRunner) Run(ctx context.Context, req Request) (Response, error) {
	start := time.Now()
	tctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()

	agent := req.Ensemble.AgentCLI
	if agent == "" {
		agent = req.Project.DefaultAgent
	}
	if agent == "" {
		agent = "claude"
	}

	args := []string{"new", agent, "--cwd", req.WorkDir, "--scope", "ensemble-" + req.Project.Name}
	if req.Ensemble.Model != "" {
		args = append(args, "--model", req.Ensemble.Model)
	}
	if req.Task.SandboxMode == store.SandboxReadonly || req.Ensemble.Role == store.RoleResearcher || req.Ensemble.Role == store.RoleReviewer {
		args = append(args, "--readonly")
	}

	prompt := AssemblePrompt(req)
	cmd := exec.CommandContext(tctx, r.PeerBin, args...)
	cmd.Stdin = strings.NewReader(prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	raw := strings.TrimSpace(stdout.String())
	if err != nil {
		return Response{RawOutput: raw, Duration: time.Since(start)}, fmt.Errorf("peer %s failed: %w: %s", agent, err, trimTo(stderr.String(), 400))
	}
	return Response{
		RawOutput:  raw,
		Directives: ParseDirectives(raw),
		Duration:   time.Since(start),
	}, nil
}

// ---------------- Direct ClaudeRunner ----------------

type ClaudeRunner struct {
	Bin     string
	Timeout time.Duration
}

func NewClaudeRunner() *ClaudeRunner {
	bin, _ := exec.LookPath("claude")
	if bin == "" {
		bin = "claude"
	}
	return &ClaudeRunner{Bin: bin, Timeout: 20 * time.Minute}
}

func (r *ClaudeRunner) Name() string { return "claude" }

func (r *ClaudeRunner) Run(ctx context.Context, req Request) (Response, error) {
	start := time.Now()
	tctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()

	args := []string{"-p", "--output-format", "text"}
	if req.Ensemble.Model != "" {
		args = append(args, "--model", req.Ensemble.Model)
	}
	cmd := exec.CommandContext(tctx, r.Bin, args...)
	cmd.Dir = req.WorkDir
	cmd.Stdin = strings.NewReader(AssemblePrompt(req))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	raw := strings.TrimSpace(stdout.String())
	if err != nil {
		return Response{RawOutput: raw, Duration: time.Since(start)}, fmt.Errorf("claude failed: %w: %s", err, trimTo(stderr.String(), 400))
	}
	return Response{
		RawOutput:  raw,
		Directives: ParseDirectives(raw),
		Duration:   time.Since(start),
	}, nil
}

// ---------------- ShellRunner (deterministic local automation / testing) ----------------

type ShellRunner struct {
	Timeout time.Duration
}

func NewShellRunner() *ShellRunner {
	return &ShellRunner{Timeout: 5 * time.Minute}
}

func (r *ShellRunner) Name() string { return "shell" }

func (r *ShellRunner) Run(ctx context.Context, req Request) (Response, error) {
	start := time.Now()
	tctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()

	cmd := exec.CommandContext(tctx, "sh", "-lc", req.Task.Description)
	cmd.Dir = req.WorkDir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	raw := strings.TrimSpace(buf.String())
	if err != nil {
		return Response{RawOutput: raw, Duration: time.Since(start)}, fmt.Errorf("shell task failed: %w: %s", err, trimTo(raw, 400))
	}
	return Response{
		RawOutput:  raw,
		Directives: ParseDirectives(raw),
		Duration:   time.Since(start),
	}, nil
}
