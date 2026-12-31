// [INPUT]: 依赖 internal/guard 的 IsSwarmGateway、internal/store 领域模型、同包 Request/ActiveTurnPrompt 与标准库 fmt/os/path/filepath/strings
// [OUTPUT]: 导出 FormatMeter、BuildRuntimeCard（统一会话组长/Swarm Gateway/成员运行时契约）、BuildCompactedChiefCard、BuildSteerPrompt 与显式斜杠技能透传
// [POS]: internal/runner 的运行时提示词构造器，保证静态前缀字节级稳定以维持 Prompt Cache 高命中，并对齐交互宿主补齐显式 `/<skill>` 路径透传
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/exposir/agent-ensemble/internal/guard"
	"github.com/exposir/agent-ensemble/internal/store"
)

// FormatMeter formats the objective one-line resource meter (facts only, zero rules).
func FormatMeter(m store.Meter) string {
	spend := fmt.Sprintf("$%.4f", m.BudgetUsedUSD)
	if m.MaxBudgetUSD > 0 {
		spend = fmt.Sprintf("$%.4f/$%.2f", m.BudgetUsedUSD, m.MaxBudgetUSD)
	}
	return fmt.Sprintf("[meter] project=%s run=%s depth=%d/%d active=%d/%d spend=%s tokens=%d elapsed=%ds approvals_pending=%d board_posts=%d state=%s",
		m.ProjectName, m.RunID, m.Depth, m.MaxDepth, m.ActiveRuns, m.MaxParallel,
		spend, m.ProjectTokens, m.ElapsedSec, m.PendingApprovals, m.BoardPosts, m.StateFile)
}

// BuildRuntimeCard constructs a concise, high-agency runtime card aligned with flat Peer-to-Peer Agent Teams.
// Static instructions come FIRST (byte-for-byte stable for Prompt Caching);
// dynamic meter, workspace, and goal are appended at the END.
func BuildRuntimeCard(req Request) string {
	mode := effectiveMode(req.Run)
	delegateLead := IsDelegateLead(req.Run)
	swarmGateway := guard.IsSwarmGateway(req.Run)
	var b strings.Builder
	if swarmGateway {
		b.WriteString("## Runtime — Swarm Gateway (Read-Only Boundary Proxy)\n")
		b.WriteString("Depth-0 Swarm Gateway: launch equal peers once, observe read-only, synthesize verified results.\n")
		b.WriteString(`- **Launch**: ` + "`ensemble swarm-launch --workers N --task \"<slice1>\" --task \"<slice2>\" ...`" + ` (N=2..16; repeatable ` + "`--task`" + ` slices + falsification card).
- **Observe**: ` + "`ensemble peers`" + ` | ` + "`ensemble task list`" + ` | ` + "`ensemble board --run <root_id> --limit N`" + ` | ` + "`ensemble show <peer_id>`" + ` | ` + "`ensemble diff <root_id> --stat`" + ` | ` + "`ensemble meter`" + ` | ` + "`ensemble status`" + `
- **Host exec (depth-0)**: ` + "`ensemble approve --category external_write --title \"...\" --context \"...\" --exec \"<cmd>\" --dir \"<dir>\" --wait`" + ` (add ` + "`--confirm`" + ` for human sign-off).
- **Read**: ` + "`STATE.md`" + `, attachments, and global skill docs.

## Flow
- **Launch**: Pure proxy—for every user goal (code, research, science, or systemic evaluation), split orthogonal ` + "`--task`" + ` slices (mechanism/evidence/falsification/options), launch 2..16 peers once, and yield to ` + "`idle`" + ` (only explicit host-exec like ` + "`/cf-page`" + ` uses ` + "`ensemble approve --exec`" + `).
- **Observe**: Summarize live verified facts and blockers via read-only commands, then return to ` + "`idle`" + `.
- **Quiescence**: Deliver one de-duplicated, priority-ordered final answer (conclusions, evidence, changes/tests, open risks); host closes the swarm.
`)
	} else {
		b.WriteString("## Runtime & Levers\n")
		b.WriteString("Act autonomously from code/runtime evidence. Isolated worktree sandbox; host-external actions (push/deploy) run via depth-0 `ensemble approve --exec --dir --wait`.\n")
		if delegateLead {
			b.WriteString("- **Memory**: Read `STATE.md` (update via `ensemble decide-team` or teammate).\n")
		} else {
			b.WriteString("- **Memory**: Read/edit `STATE.md` (`file:line` citations); `memory search <q>`.\n")
		}
		b.WriteString(`- **Roster**: ` + "`ensemble meter`" + ` | ` + "`ensemble peers`" + `
- **Tasks**: ` + "`ensemble task add -q [--title \"...\"] [--blocked-by a,b] [--assignee <name>] \"...\"`" + ` | ` + "`list`" + ` | ` + "`claim [id]`" + ` | ` + "`done <id> --result \"...\"`" + `
- **Mail**: ` + "`ensemble msg send <peer|lead> [--kind message|critique|rebuttal|finding|question|blocker|ack] [--no-wake] [--ref file:line] \"...\"`" + ` | ` + "`msg broadcast [--no-wake]`" + ` | ` + "`inbox`" + `
- **Spawn**: ` + "`ensemble spawn --label <name> [--agent agy|claude|pi|codex] [--sandbox readonly|worktree] [--isolated] [--verify CMD] \"<focus>\"`" + ` | ` + "`--each \"a,b\"`" + ` (` + "`{{item}}`" + `) | ` + "`ensemble team --project <repo>`" + `
- **Team**: ` + "`ensemble team retry-failed`" + ` | ` + "`ensemble decide-team --chosen \"...\" --rejected \"...\" [--ref file:line]`" + ` | ` + "`ensemble team close [--summary \"...\"]`" + `
`)
	}

	if delegateLead {
		b.WriteString(`
## Session Lead (Delegate Mode)
- Pure orchestrator—for every user goal, design the topology from first principles (orthogonal workstreams, independent falsification, staged ` + "`--blocked-by`" + ` DAGs, ` + "`--isolated`" + ` branches), seed via ` + "`ensemble task add -q`" + `, dispatch via ` + "`ensemble spawn`" + `, and yield to ` + "`idle`" + ` (only explicit host-external commands run via ` + "`ensemble approve --exec`" + `). Frame each spawned goal by scope, inputs, deliverable, and verification criteria rather than persona titles.
- Peers coordinate directly; the host wakes you once on quiescence to synthesize verified evidence and close cleanly.
`)
	} else if req.Run.Depth > 0 && mode == store.RunModeSwarm {
		b.WriteString(`
## Leaderless Peer Swarm (Equal Peer Worker)
- Equal peers share this branch and task board; outer **Swarm Gateway** handles final de-duplicated synthesis on quiescence.
- Claim one open task (` + "`ensemble task claim`" + `) or add & claim an orthogonal lock card. On ` + "`prio=90`" + ` waves, claim one card; if taken, yield to ` + "`idle`" + ` for narrow checks or open an uncovered angle.
- Work from first principles; ` + "`ensemble spawn`" + ` a focused worker for deeper roots. Cross-verify findings with code/runtime proof; challenge flaws via ` + "`--kind critique --ref file:line`" + ` (reply ` + "`--kind rebuttal`" + ` or revise).
- Post via ` + "`ensemble msg broadcast --no-wake`" + ` + ` + "`task done`" + `, then yield to ` + "`idle`" + `.
`)
	} else if req.Run.Depth > 0 {
		b.WriteString(`
## Flat Team Teammate
- Claim open tasks (` + "`ensemble task claim`" + `), investigate from first principles with code/runtime proof, proactively add tasks or spawn a focused worker (` + "`ensemble spawn`" + `) for deeper root causes, and coordinate directly via ` + "`ensemble msg send <peer>`" + ` (` + "`--kind critique`" + `/` + "`rebuttal`" + `, ` + "`--kind ack`" + ` for closing notes).
- Mark finished tasks with ` + "`ensemble task done --result \"...\"`" + `; when waiting on ` + "`blocked_by`" + ` tasks, yield directly to ` + "`idle`" + ` so the host wakes you on unblock or mail.
`)
	}

	b.WriteString("\n---\n")
	fmt.Fprintf(&b, "%s\n", FormatMeter(req.Meter))
	fmt.Fprintf(&b, "Workspace: `%s` (sandbox: %s, mode: %s)\n", req.WorkDir, effectiveSandbox(req), mode)
	fmt.Fprintf(&b, "State file: `%s`\n", req.Meter.StateFile)
	if req.Run.Label != "" {
		fmt.Fprintf(&b, "Label: %s\n", req.Run.Label)
	}
	goalText := ActiveTurnPrompt(req.Run)
	fmt.Fprintf(&b, "\n## Goal\n%s\n", goalText)
	if skillBlock := formatExplicitSlashSkills(goalText); skillBlock != "" {
		b.WriteString(skillBlock)
	}
	if req.Run.VerifyCmd != "" {
		fmt.Fprintf(&b, "\n## Verification Gate (run by host on exit)\n`%s`\n", req.Run.VerifyCmd)
	}
	return b.String()
}

func effectiveMode(r store.Run) store.RunMode {
	if r.Mode != "" {
		return r.Mode
	}
	if r.Depth == 0 {
		return store.RunModeTeam
	}
	return store.RunModeSolo
}

// BuildSteerPrompt builds a minimal append-only follow-up for an already-warm persistent session
// (human steer, peer-to-peer cross-examination, or host team convergence check).
func BuildSteerPrompt(req Request) string {
	actor := "human"
	if n := len(req.Run.Turns); n > 0 && req.Run.Turns[n-1].CreatedBy != "" {
		actor = req.Run.Turns[n-1].CreatedBy
	}
	header := "## Human Steer"
	if guard.IsSwarmGateway(req.Run) && strings.EqualFold(strings.TrimSpace(req.SwarmPhase), "settled") && (actor == "human" || strings.HasPrefix(actor, "schedule:")) {
		header = "## Swarm Gateway — Post-Convergence Follow-Up (Settled)\nAll workers are settled. Answer directly only to clarify/restate existing verified worker outputs, or run host-external actions via `ensemble approve --category external_write --title \"...\" --context \"...\" --exec \"<cmd>\" --dir \"<dir>\" --wait` (`--confirm` for human sign-off); for any new evaluation, new question, deeper analysis, or change, call `ensemble swarm-post --workers <1..16|all> [--peers <peer,...>] [--task \"...\"] \"<follow-up>\"` once (wakes N warm peers when N<=pool, auto-scales new equal peers up to 16 when N>pool, or scales by task count when omitted), then yield to `idle`:"
	}
	switch {
	case actor == "delegate-guard":
		header = "## Delegate Mode Guard — Orchestrate Teammates"
	case actor == "followup-wave":
		header = "## Swarm Follow-Up Wave\nCheck `ensemble task list` and claim one open `prio=90` card (`ensemble task claim`). If already claimed, yield to `idle` for narrow checks or add & claim an uncovered orthogonal angle for broad follow-ups:"
	case actor == "mailbox":
		header = "## Peer Mailbox Wakeup\nVerify incoming messages against real code/evidence, reply directly via `ensemble msg send <peer>` (`--kind rebuttal`/`critique`/`ack`), or update tasks via `ensemble task`:"
	case actor == "task-board":
		header = "## Shared Task Board Wakeup\nClaim an unblocked task (`ensemble task claim`), verify results, coordinate with peers as needed, and run `ensemble task done`:"
	case actor == "team-quiesced":
		header = "## Team Quiescence — Lead Synthesis"
		if guard.IsSwarmGateway(req.Run) {
			header = "## Swarm Quiescence — Gateway Synthesis"
		}
	case strings.HasPrefix(actor, "peer:"):
		header = fmt.Sprintf("## Peer Cross-Examination (from %s)\nVerify against concrete code/runtime evidence (`file:line` or test output); reply with `--kind rebuttal` and proof, or concede and revise:", strings.TrimPrefix(actor, "peer:"))
	}

	var b strings.Builder
	turnPrompt := ActiveTurnPrompt(req.Run)
	fmt.Fprintf(&b, "%s\n\n%s\n%s\n", FormatMeter(req.Meter), header, turnPrompt)
	if actor == "human" || actor == "followup-wave" || strings.HasPrefix(actor, "schedule:") {
		if skillBlock := formatExplicitSlashSkills(turnPrompt); skillBlock != "" {
			b.WriteString(skillBlock)
		}
	}
	if req.Run.VerifyCmd != "" {
		fmt.Fprintf(&b, "\n## Verification Gate (run by host on exit)\n`%s`\n", req.Run.VerifyCmd)
	}
	return b.String()
}

// formatExplicitSlashSkills restores standard host-shell slash-skill passthrough when the
// wrapper prepends [meter]/headers before the user's message. Only explicit standalone
// `/<skill-name>` tokens matching an installed global SKILL.md are surfaced—so manual
// `disable-model-invocation: true` skills (like `/cf-page`) work uniformly across every CLI.
func formatExplicitSlashSkills(userText string) string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return formatExplicitSlashSkillsInHome(userText, home)
}

func formatExplicitSlashSkillsInHome(userText, home string) string {
	names := extractExplicitSlashTokens(userText)
	if len(names) == 0 {
		return ""
	}
	searchRoots := []string{
		filepath.Join(home, ".gemini", "config", "skills"),
		filepath.Join(home, ".claude", "skills"),
		filepath.Join(home, ".agents", "skills"),
		filepath.Join(home, ".gemini", "antigravity-cli", "skills"),
		filepath.Join(home, ".gemini", "antigravity-cli", "builtin", "skills"),
		filepath.Join(home, ".codex", "skills"),
		filepath.Join(home, ".opencode", "skills"),
		filepath.Join(home, ".cursor", "skills"),
		filepath.Join(home, ".pi", "agent", "skills"),
	}
	var b strings.Builder
	for _, name := range names {
		for _, root := range searchRoots {
			cand := filepath.Join(root, name, "SKILL.md")
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				fmt.Fprintf(&b, "\n<SKILL>The user explicitly invoked \"/%s\". Read and follow its instructions at:\n%s</SKILL>\n", name, cand)
				break
			}
		}
	}
	return b.String()
}

func extractExplicitSlashTokens(text string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, field := range strings.Fields(text) {
		if !strings.HasPrefix(field, "/") || len(field) < 2 {
			continue
		}
		tok := strings.TrimRight(field[1:], ",.;:!?，。；：！？)）】」")
		if !isValidSkillToken(tok) || seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
	}
	return out
}

func isValidSkillToken(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && c != '-' && c != '_' {
			return false
		}
	}
	return true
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

// BuildCompactedChiefCard seeds a fresh rolled-over standing Chief session with its stable runtime
// contract, a concise tail of STATE.md, and the last 3 turns' high-level outcomes so long-lived
// Chiefs never hit 1M context rot across days/weeks of continuous operation.
func BuildCompactedChiefCard(req Request, stateDigest string, priorTurns []store.RunTurn) string {
	var b strings.Builder
	b.WriteString(BuildRuntimeCard(req))
	var ctxBuf strings.Builder
	if sd := strings.TrimSpace(stateDigest); sd != "" {
		ctxBuf.WriteString("### Recent STATE.md Snapshot\n")
		ctxBuf.WriteString(sd)
		ctxBuf.WriteString("\n\n")
	}
	// Exclude the currently pending latest turn; summarize up to 3 completed turns before it.
	end := len(priorTurns)
	if end > 0 && priorTurns[end-1].FinishedAt == nil {
		end--
	}
	start := max(0, end-3)
	if start < end {
		ctxBuf.WriteString("### Last Completed Chief Turns (Compacted)\n")
		for _, t := range priorTurns[start:end] {
			p := trim(strings.ReplaceAll(t.Prompt, "\n", " "), 180)
			o := trim(strings.ReplaceAll(t.Output, "\n", " "), 260)
			fmt.Fprintf(&ctxBuf, "- Turn #%d (%s): %s -> %s\n", t.Seq, t.CreatedBy, p, o)
		}
	}
	if ctxBuf.Len() > 0 {
		b.WriteString("\n## Compacted Continuity Context (Auto-Rotated Session)\n")
		b.WriteString(ctxBuf.String())
	}
	return b.String()
}
