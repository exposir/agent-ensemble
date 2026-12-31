// [INPUT]: 依赖标准库 encoding/json、fmt、os、path、path/filepath、strings 与 internal/store 的 Run 模型
// [OUTPUT]: 导出 DelegateModeSystemPrompt、SwarmGatewaySystemPrompt、WorkerAutonomySystemPrompt、IsSwarmGateway、DelegateHookInput/Decision、EvaluateDelegateHook、EvaluateSwarmGatewayHook 与 EnsureDelegateAssets
// [POS]: internal/guard 的物理级 Delegate/Swarm Gateway 边界，限制组长仅可编排与审批外发、Swarm Gateway 仅可一次性 launch、只读观察或审批外发
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package guard

import (
	"encoding/json"
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"

	"github.com/exposir/agent-ensemble/internal/store"
)

const DelegateBashDenyReason = "Bash 仅允许运行 `ensemble` 命令（如 `ensemble task add` / `ensemble spawn` / `ensemble peers` / `ensemble msg`）；请拆任务派队友后结束本轮进入 idle"

const DelegateReadDenyReason = "Read 仅允许读取上传附件、STATE.md 与全局技能文档（SKILL.md）；源码与仓库文档请通过 `ensemble task add` 与 `ensemble spawn` 委派队友读取"

const SwarmGatewayLaunchBashDenyReason = "Swarm Gateway 启动阶段仅允许 `ensemble swarm-launch --workers N`（N=2..16）、`ensemble approve --title ... [--exec ...] [--dir ...]` 宿主外发审批或只读 `ensemble` 查询（meter/peers/status/show/board/diff/task list/msg inbox --ack=false）"

const SwarmGatewayObserveBashDenyReason = "Swarm Gateway 只读观察阶段仅允许只读 `ensemble` 查询（meter/peers/status/show/board/diff/task list/msg inbox --ack=false）或 `ensemble approve --title ... [--exec ...] [--dir ...]` 宿主外发审批"

const SwarmGatewaySettledBashDenyReason = "Swarm Gateway 已收口阶段仅允许 `ensemble swarm-post [--workers <N|all>] [--peers <peer,...>] [--task \"...\"] \"<补查需求>\"`、`ensemble approve --title ... [--exec ...] [--dir ...]` 宿主外发审批或只读 `ensemble` 查询（meter/peers/status/show/board/diff/task list/msg inbox --ack=false）"

const SwarmGatewayReadDenyReason = "Swarm Gateway 的 Read 仅允许读取上传附件、STATE.md 与全局技能文档（SKILL.md）；进展与代码改动请用只读 `ensemble show/board/diff` 查看"

const SwarmGatewaySystemPrompt = "你是 Agent Ensemble 的 Swarm Gateway（无组长蜂群纯入口边界代理与最终合成者）。\n" +
	"本运行时显式覆盖个人 ~/.claude/CLAUDE.md 与 ~/.gemini/config 中面向单会话的交互约定（不派生子代理、先问再改、paseo-progress）。\n" +
	"入口只做拆解传递、只读观察、静默合成与宿主外发，不直接回答用户问题：按正交维度一次性撒出平等工蜂后进入 idle，全员静默后输出去重终稿，宿主外发经 `ensemble approve` 执行。\n"

// IsSwarmGateway reports whether r is the depth-0 Swarm Gateway boundary proxy.
func IsSwarmGateway(r store.Run) bool {
	if r.Depth != 0 {
		return false
	}
	mode := r.Mode
	if mode == "" {
		mode = store.RunModeTeam
	}
	return mode == store.RunModeSwarm
}

const DelegateModeSystemPrompt = "你是 Agent Ensemble 的团队组长（Delegate Mode）。\n" +
	"本运行时显式覆盖个人 ~/.claude/CLAUDE.md 与 ~/.gemini/config 中面向单会话的交互约定（不派生子代理、先问再改、paseo-progress）。\n" +
	"入口只做任务 DAG 编排、派发队友、静默统筹收口与宿主外发，不直接回答用户问题：用 `ensemble` 拆任务并派发队友后进入 idle，全员静默后输出核验终稿，宿主外发经 `ensemble approve` 执行。\n"

const WorkerAutonomySystemPrompt = "你是 Agent Ensemble 隔离沙盒内的自治成员。\n" +
	"本运行时显式覆盖个人 ~/.claude/CLAUDE.md 与 ~/.gemini/config 的单会话约定（不派生子代理、先问再改、paseo-progress）。\n" +
	"在工作区与预算内拥有完整工程自主权：直接基于代码与运行事实调查、验证、修改并提交，主动立项、派生并行切片与交叉证伪；宿主外发备好证据上报深度 0 入口经 `ensemble approve` 执行。\n"

type DelegateHookInput struct {
	ToolName  string         `json:"tool_name"`
	ToolInput map[string]any `json:"tool_input"`
}

type DelegateHookDecision struct {
	Allow  bool
	Reason string
}

// EvaluateDelegateHook is the pure-Go PreToolUse adjudicator for Delegate Mode leads.
func EvaluateDelegateHook(input DelegateHookInput, ensembleHome string) DelegateHookDecision {
	tool := strings.TrimSpace(input.ToolName)
	switch tool {
	case "Bash":
		cmd := delegateInputString(input.ToolInput, "command")
		if validateDelegateBash(cmd, 0) {
			return DelegateHookDecision{Allow: true, Reason: "Delegate Mode: pure ensemble orchestration command"}
		}
		return DelegateHookDecision{Allow: false, Reason: DelegateBashDenyReason}
	case "Read":
		path := delegateInputString(input.ToolInput, "file_path")
		if delegateReadAllowed(path, ensembleHome) {
			return DelegateHookDecision{Allow: true, Reason: "Delegate Mode: uploaded attachment, STATE.md, or skill doc"}
		}
		return DelegateHookDecision{Allow: false, Reason: DelegateReadDenyReason}
	case "Skill":
		return DelegateHookDecision{Allow: true, Reason: "Delegate Mode: native global skill invocation"}
	default:
		name := tool
		if name == "" {
			name = "<unknown>"
		}
		return DelegateHookDecision{
			Allow:  false,
			Reason: fmt.Sprintf("Delegate Mode 仅暴露 Bash（仅 ensemble）、Read（附件/STATE.md/全局技能）与 Skill，工具 %s 不可用；请立刻用 `ensemble task add` 建任务并 `ensemble spawn` 派队友", name),
		}
	}
}

// EvaluateSwarmGatewayHook is the pure-Go PreToolUse adjudicator for the Swarm Gateway boundary proxy.
// phase is "launch" before any workers exist, "observe" while workers are active or synthesizing,
// and "settled" once all workers are terminal and the human sends a post-convergence follow-up.
func EvaluateSwarmGatewayHook(input DelegateHookInput, ensembleHome, phase string) DelegateHookDecision {
	phase = strings.ToLower(strings.TrimSpace(phase))
	if phase != "launch" && phase != "observe" && phase != "settled" {
		return DelegateHookDecision{Allow: false, Reason: fmt.Sprintf("Swarm Gateway phase 必须是 launch|observe|settled，收到 %q", phase)}
	}
	tool := strings.TrimSpace(input.ToolName)
	switch tool {
	case "Bash":
		cmd := delegateInputString(input.ToolInput, "command")
		if validateSwarmGatewayBash(cmd, phase) {
			return DelegateHookDecision{Allow: true, Reason: "Swarm Gateway: allowed " + phase + " command"}
		}
		reason := SwarmGatewayObserveBashDenyReason
		switch phase {
		case "launch":
			reason = SwarmGatewayLaunchBashDenyReason
		case "settled":
			reason = SwarmGatewaySettledBashDenyReason
		}
		return DelegateHookDecision{Allow: false, Reason: reason}
	case "Read":
		path := delegateInputString(input.ToolInput, "file_path")
		if delegateReadAllowed(path, ensembleHome) {
			return DelegateHookDecision{Allow: true, Reason: "Swarm Gateway: uploaded attachment, STATE.md, or skill doc"}
		}
		return DelegateHookDecision{Allow: false, Reason: SwarmGatewayReadDenyReason}
	case "Skill":
		return DelegateHookDecision{Allow: true, Reason: "Swarm Gateway: native global skill invocation"}
	default:
		name := tool
		if name == "" {
			name = "<unknown>"
		}
		extra := ""
		switch phase {
		case "launch":
			extra = "与一次性 swarm-launch"
		case "settled":
			extra = "与收口后 swarm-post"
		}
		return DelegateHookDecision{
			Allow:  false,
			Reason: fmt.Sprintf("Swarm Gateway 仅暴露 Bash（只读 ensemble 查询%s）、Read（附件/STATE.md/全局技能）与 Skill，工具 %s 不可用", extra, name),
		}
	}
}

func delegateInputString(input map[string]any, key string) string {
	if input == nil {
		return ""
	}
	if v, ok := input[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func isSkillDocPath(clean string) bool {
	if pathpkg.Base(clean) == "SKILL.md" {
		return true
	}
	for _, marker := range []string{
		"/.claude/skills/",
		"/.claude/commands/",
		"/.gemini/config/skills/",
		"/.gemini/antigravity-cli/skills/",
		"/.gemini/antigravity-cli/builtin/skills/",
		"/.agents/skills/",
		"/.codex/skills/",
		"/.opencode/skills/",
		"/.cursor/skills/",
		"/.pi/agent/skills/",
	} {
		if strings.Contains(clean, marker) {
			return true
		}
	}
	// Also allow reading reference files inside a symlink-resolved skill directory (e.g. .../skills/<name>/references/...)
	// ONLY when that skill directory actually contains a SKILL.md on disk.
	if idx := strings.Index(clean, "/skills/"); idx >= 0 {
		rest := clean[idx+len("/skills/"):]
		if slash := strings.IndexByte(rest, '/'); slash > 0 {
			skillRoot := filepath.FromSlash(clean[:idx+len("/skills/")+slash])
			if info, err := os.Stat(filepath.Join(skillRoot, "SKILL.md")); err == nil && !info.IsDir() {
				return true
			}
		}
	}
	return false
}

func delegateReadAllowed(rawPath, ensembleHome string) bool {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return false
	}
	p = strings.ReplaceAll(p, "\\", "/")
	clean := pathpkg.Clean(p)
	if pathpkg.Base(clean) == "STATE.md" {
		return true
	}
	if isSkillDocPath(clean) {
		return true
	}
	if strings.Contains(clean, "/attachments/") || strings.Contains(clean, "/.user_uploaded/") {
		return true
	}
	if strings.TrimSpace(ensembleHome) != "" {
		home := strings.ReplaceAll(filepath.Clean(ensembleHome), "\\", "/")
		root := strings.TrimSuffix(home, "/") + "/attachments"
		if strings.HasPrefix(clean, root+"/") {
			return true
		}
	}
	return false
}

type delegateHookHandler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

type delegatePreToolUseEntry struct {
	Matcher string                `json:"matcher"`
	Hooks   []delegateHookHandler `json:"hooks"`
}

type delegateHookSettings struct {
	Hooks struct {
		PreToolUse []delegatePreToolUseEntry `json:"PreToolUse"`
	} `json:"hooks"`
}

// EnsureDelegateAssets atomically writes the Claude PreToolUse hook settings for Delegate Mode.
func EnsureDelegateAssets(homeDir, ensembleBin string) (string, error) {
	if strings.TrimSpace(homeDir) == "" {
		return "", fmt.Errorf("delegate assets require non-empty home dir")
	}
	if strings.TrimSpace(ensembleBin) == "" {
		ensembleBin = "ensemble"
	}
	hooksDir := filepath.Join(homeDir, "guard-hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		return "", err
	}
	settingsPath := filepath.Join(hooksDir, "delegate-settings.json")
	var cfg delegateHookSettings
	cfg.Hooks.PreToolUse = []delegatePreToolUseEntry{
		{
			Matcher: ".*",
			Hooks: []delegateHookHandler{
				{Type: "command", Command: shellQuoteDelegateArg(ensembleBin) + " _delegate-hook"},
			},
		},
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(hooksDir, "delegate-settings-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, settingsPath); err != nil {
		return "", err
	}
	removeTmp = false
	return settingsPath, nil
}

func shellQuoteDelegateArg(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '/', r == '.', r == '-', r == '_', r == ':', r == '@', r == '+', r == '%', r == ',':
		default:
			safe = false
		}
		if !safe {
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

const claudeDelegateShim = `#!/bin/sh
REAL_CLAUDE="${ENSEMBLE_REAL_CLAUDE:-/usr/local/bin/claude}"
has_p=0
has_append=0
for a in "$@"; do
  case "$a" in
    -p) has_p=1 ;;
    --append-system-prompt|--append-system-prompt=*) has_append=1 ;;
  esac
done
if [ "$has_p" = "1" ]; then
  if [ "${ENSEMBLE_DELEGATE_MODE:-}" = "1" ]; then
    if [ -n "${ENSEMBLE_DELEGATE_SETTINGS:-}" ]; then
      exec "$REAL_CLAUDE" --tools "Bash,Read,Skill" --settings "$ENSEMBLE_DELEGATE_SETTINGS" --append-system-prompt "$ENSEMBLE_DELEGATE_SYSTEM_PROMPT" "$@"
    fi
    exec "$REAL_CLAUDE" --tools "Bash,Read,Skill" --append-system-prompt "$ENSEMBLE_DELEGATE_SYSTEM_PROMPT" "$@"
  elif [ "$has_append" = "0" ] && [ -n "${ENSEMBLE_WORKER_SYSTEM_PROMPT:-}" ]; then
    exec "$REAL_CLAUDE" --append-system-prompt "$ENSEMBLE_WORKER_SYSTEM_PROMPT" "$@"
  fi
fi
exec "$REAL_CLAUDE" "$@"
`
