package runner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/exposir/agent-ensemble/internal/guard"
	"github.com/exposir/agent-ensemble/internal/store"
)

type Request struct {
	HomeDir string
	Project store.Project
	Run     store.Run
	WorkDir string
	Meter   store.Meter
}

type Response struct {
	Output   string
	CostUSD  float64
	Duration time.Duration
}

// Runner launches a live autonomous agent inside its sandboxed work directory.
type Runner interface {
	Name() string
	Run(ctx context.Context, req Request) (Response, error)
}

// FormatMeter formats the objective one-line resource meter (facts only, zero rules).
func FormatMeter(m store.Meter) string {
	return fmt.Sprintf("[meter] project=%s run=%s depth=%d/%d active=%d/%d spend=$%.2f/$%.2f elapsed=%ds approvals_pending=%d board_posts=%d state=%s",
		m.ProjectName, m.RunID, m.Depth, m.MaxDepth, m.ActiveRuns, m.MaxParallel,
		m.BudgetUsedUSD, m.MaxBudgetUSD, m.ElapsedSec, m.PendingApprovals, m.BoardPosts, m.StateFile)
}

// BuildRuntimeCard constructs a concise (~200-word) purely descriptive Freehand runtime card.
// It tells the model its goal, live meter, native filesystem memory, runtime CLI levers, and hard outer walls.
// It prescribes ZERO workflows, ZERO roles, and ZERO output schemas — leaving strategy, context, and parallelism to the model.
func BuildRuntimeCard(req Request) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", FormatMeter(req.Meter))
	fmt.Fprintf(&b, "Workspace: `%s` (sandbox: %s)\n", req.WorkDir, effectiveSandbox(req))
	if req.Run.Label != "" {
		fmt.Fprintf(&b, "Label: %s\n", req.Run.Label)
	}
	fmt.Fprintf(&b, "\n## Goal\n%s\n", strings.TrimSpace(req.Run.Goal))
	if req.Run.VerifyCmd != "" {
		fmt.Fprintf(&b, "\n## Verification Gate (run by host on exit)\n`%s`\n", req.Run.VerifyCmd)
	}
	b.WriteString(`
## Runtime Environment & Levers
Nothing about how you approach this goal is prescribed for you. Solve it directly in one coherent session, or pull any of these levers from your shell only when genuinely useful:

- **Shared memory (native file)**: Read or update ` + "`" + req.Meter.StateFile + "`" + ` directly with your shell tools; cite file:line or commit for durable facts. If ` + "`memory`" + ` CLI is installed, query cold history on demand (` + "`memory search <query>`" + `).
- **Live meter**: ` + "`ensemble meter`" + ` — check current spend, depth, active siblings, and elapsed time.
- **On-demand parallelism / fresh eyes**: ` + "`ensemble spawn --goal \"...\" [--project P] [--label L] [--sandbox readonly|worktree] [--verify CMD] [--wait]`" + ` and ` + "`ensemble wait <run_id...>`" + ` — spawn parallel children or an independent blind verifier only when real parallelism or cognitive isolation pays off.
- **Shared blackboard (pull/push on demand)**: ` + "`ensemble board [--project P] [--grep Q] [--tail N]`" + ` and ` + "`ensemble post --tag T --ref R \"...\"`" + `.
- **Human approval gateway**: External-write credentials are stripped from your environment. For irreversible/external actions (push, deploy, external APIs, ambiguous trade-offs), call:
  ` + "`ensemble approve --title \"...\" --context \"...\" --recommend A [--exec \"<cmd>\"] --wait`" + `
  If ` + "`--exec`" + ` is given, the host executes it out-of-band upon human approval and returns the output to you.

## Outer Boundaries (enforced by host)
- Protected paths (.ensemble, .git/hooks, .git/config, .env, secrets/, project protected paths) must remain untouched.
- Total project budget and max_depth are enforced out-of-band.
`)
	return b.String()
}

func effectiveSandbox(req Request) store.SandboxMode {
	if req.Run.SandboxMode != "" {
		return req.Run.SandboxMode
	}
	if req.Project.SandboxMode != "" {
		return req.Project.SandboxMode
	}
	return store.SandboxWorktree
}

func workerEnv(req Request) []string {
	return guard.FilterWorkerEnv(os.Environ(), map[string]string{
		"ENSEMBLE_HOME":    req.HomeDir,
		"ENSEMBLE_PROJECT": req.Project.Name,
		"ENSEMBLE_RUN_ID":  req.Run.ID,
		"ENSEMBLE_DEPTH":   strconv.Itoa(req.Run.Depth),
	})
}

// ---------------- PeerRunner (reuses local `peer` CLI & all 6 adapters) ----------------

type PeerRunner struct {
	PeerBin string
}

func NewPeerRunner() *PeerRunner {
	bin, _ := exec.LookPath("peer")
	if bin == "" {
		bin = "peer"
	}
	return &PeerRunner{PeerBin: bin}
}

func (r *PeerRunner) Name() string { return "peer" }

func (r *PeerRunner) Run(ctx context.Context, req Request) (Response, error) {
	start := time.Now()
	agent := req.Run.AgentCLI
	if agent == "" {
		agent = req.Project.DefaultAgent
	}
	if agent == "" {
		agent = "claude"
	}
	model := req.Run.Model
	if model == "" {
		model = req.Project.DefaultModel
	}

	args := []string{"new", agent, "--cwd", req.WorkDir, "--scope", "ensemble-" + req.Run.ID}
	if model != "" {
		args = append(args, "--model", model)
	}
	if effectiveSandbox(req) == store.SandboxReadonly {
		args = append(args, "--readonly")
	}

	cmd := exec.CommandContext(ctx, r.PeerBin, args...)
	cmd.Env = workerEnv(req)
	cmd.Stdin = strings.NewReader(BuildRuntimeCard(req))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	out := strings.TrimSpace(stdout.String())
	if err != nil {
		return Response{Output: out, Duration: time.Since(start)}, fmt.Errorf("peer %s failed: %w: %s", agent, err, trim(stderr.String(), 500))
	}
	return Response{Output: out, Duration: time.Since(start)}, nil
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

func (r *ClaudeRunner) Run(ctx context.Context, req Request) (Response, error) {
	start := time.Now()
	args := []string{"-p", "--output-format", "text"}
	model := req.Run.Model
	if model == "" {
		model = req.Project.DefaultModel
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	cmd := exec.CommandContext(ctx, r.Bin, args...)
	cmd.Dir = req.WorkDir
	cmd.Env = workerEnv(req)
	cmd.Stdin = strings.NewReader(BuildRuntimeCard(req))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	out := strings.TrimSpace(stdout.String())
	if err != nil {
		return Response{Output: out, Duration: time.Since(start)}, fmt.Errorf("claude failed: %w: %s", err, trim(stderr.String(), 500))
	}
	return Response{Output: out, Duration: time.Since(start)}, nil
}

// ---------------- ShellRunner (deterministic shell execution & testing) ----------------

type ShellRunner struct{}

func NewShellRunner() *ShellRunner { return &ShellRunner{} }

func (r *ShellRunner) Name() string { return "shell" }

func (r *ShellRunner) Run(ctx context.Context, req Request) (Response, error) {
	start := time.Now()
	cmd := exec.CommandContext(ctx, "sh", "-lc", req.Run.Goal)
	cmd.Dir = req.WorkDir
	cmd.Env = workerEnv(req)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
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
