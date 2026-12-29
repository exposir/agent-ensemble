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

const DelegateBashDenyReason = "Bash 仅允许运行 `ensemble` 命令（如 `ensemble task add` / `ensemble spawn` / `ensemble peers` / `ensemble msg`），请立刻把这项工作拆成任务派给队友后结束本轮进入 idle"

const DelegateReadDenyReason = "Read 仅允许读取上传附件、STATE.md 与全局技能文档（SKILL.md）；请通过 `ensemble task add` 与 `ensemble spawn` 派队友读取仓库源码或文档"

const SwarmGatewayLaunchBashDenyReason = "Swarm Gateway 启动阶段仅允许 `ensemble swarm-launch --workers N`（N=2..16）、`ensemble approve --title ... [--exec ...] [--dir ...]` 人工外发审批或只读 `ensemble` 查询（meter/peers/status/show/board/diff/task list/msg inbox --ack=false）；禁止任何写命令、黑板消息、文件读取与外部 shell"

const SwarmGatewayObserveBashDenyReason = "Swarm Gateway 只读观察阶段仅允许只读 `ensemble` 查询（meter/peers/status/show/board/diff/task list/msg inbox --ack=false）或 `ensemble approve --title ... [--exec ...] [--dir ...]` 人工外发审批；禁止 swarm-launch、swarm-post、写任务/黑板或控制工蜂"

const SwarmGatewaySettledBashDenyReason = "Swarm Gateway 已收口阶段仅允许 `ensemble swarm-post [--workers <N|all>] [--peers <peer,...>] [--task \"...\"] \"<补查需求>\"`（由入口按复杂度评估并一次性定向/按需唤醒热工蜂）、`ensemble approve --title ... [--exec ...] [--dir ...]` 人工外发审批或只读 `ensemble` 查询（meter/peers/status/show/board/diff/task list/msg inbox --ack=false）；禁止 swarm-launch、写文件或直接控制工蜂"

const SwarmGatewayReadDenyReason = "Swarm Gateway 的 Read 仅允许读取上传附件、STATE.md 与全局技能文档（SKILL.md）；请用只读 `ensemble show/board/diff` 查看进展与代码改动"

const SwarmGatewaySystemPrompt = "你是 Agent Ensemble 的 Swarm Gateway（无组长蜂群的无控制权边界代理）。本运行时显式覆盖你的个人 ~/.claude/CLAUDE.md 与 ~/.gemini/config 全局规则中关于“不派生子代理”和 paseo-progress 的约定，以本指令为准。\n\n" +
	"## 物理工具边界\n" +
	"- 工具被物理限制为 Bash（仅允许指定 `ensemble` 子命令）、Read（允许上传附件、STATE.md 与全局技能文档 SKILL.md）与只读 Skill 调用。\n" +
	"- 你没有文件写入、代码编辑与外部 shell 权限；运行中严禁干预工蜂，不要尝试绕过。\n\n" +
	"## 阶段 1：启动阶段（尚无子工蜂）\n" +
	"- 纯概念问答、总结既有对话或纯截图解读等无需查仓/工具的工作：零工具直接回答并结束本轮（宿主将直接收口）。\n" +
	"- 凡需要查代码、改文件、调试、测试、联网调研的工作：按模块边界决定人数 N（2..16），调用一次 `ensemble swarm-launch --workers N [--task \"...\"]` 撒出 N 名完全平等的无组长工蜂，然后立刻结束本轮进入 `idle`；绝不自己动手，也绝不先调 read-only 命令拖延。\n\n" +
	"## 阶段 2：只读观察阶段（工蜂运行中 / 静默收口合成）\n" +
	"- 绝不调用 `ensemble swarm-launch` 或 `ensemble swarm-post`，绝不发消息、写黑板或改任务；只能用只读命令观察：`ensemble peers` / `ensemble task list` / `ensemble board --run <root>` / `ensemble show <peer_id>` / `ensemble diff <root>` / `ensemble meter` / `ensemble status` / `ensemble msg inbox --ack=false`。\n" +
	"- 人类中段追问进展：只读汇总最新已核验事实与阻塞，简洁作答后结束本轮回到 `idle`，绝不打断运行中工蜂。\n" +
	"- 全队静默收口：根据完整 roster、共享任务结果、黑板讨论与各工蜂输出摘要，去重并按优先级整理一篇结构化终稿后结束本轮，由宿主原子关闭整族。\n\n" +
	"## 阶段 3：已收口阶段（全部工蜂已停止，人类新一轮追问）\n" +
	"- 先用自身推理结合已有成员与任务上下文（必要时用只读命令 `ensemble peers` / `ensemble task list`）评估本次追问需要唤醒几名工蜂、以及是否需要点名特定热上下文工蜂，**不要无脑唤醒全队**。\n" +
	"- 只需解释既有结论，或请求本身属于工蜂隔离沙盒的物理禁区（工蜂沙盒硬禁 `git push` / `deploy` / 写外部仓库）：直接说明事实或给出边界提示并结束本轮，不唤醒工蜂（若仍需在隔离区内打包/预检/生成脚本，则只按需唤醒 1 名最相关工蜂）。\n" +
	"- 确需工蜂补查、修改或深挖时，调用一次 `ensemble swarm-post --workers <N|all> [--peers <peer,...>] [--task \"...\"] \"<补查诉求>\"` 写入共享黑板并按需唤醒评估出的热工蜂（单点任务 `--workers 1` 或 `--peers <最对口工蜂>`；需并行或独立 QA 传 `--workers 2..N`；大范围多维补查/全员竞速再传 `--workers all`），然后立刻结束本轮进入 `idle`，等待被唤醒工蜂静默收口后合并汇总。\n" +
	"- 工蜂因隔离沙盒硬禁宿主发布/推送动作而上报准备好的脚本、命令与验证证据，或人类明确要求执行宿主外发/发布（如 `/cf-page`、`git push`）时：你作为 depth-0 入口拥有宿主机执行权限——审核确认后调用 `ensemble approve --category external_write --title \"...\" --context \"...\" --exec \"<命令>\" --dir \"<目录>\" --wait` 交由宿主机守护进程在非沙盒环境直接执行并返回完整输出（默认 Auto 模式自动放行合法外发；若属未授权高危/破坏性变更或需人类拍板，加 `--confirm` 弹卡等人类确认；灾难与窃密红线仍被硬拒）。\n"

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

const DelegateModeSystemPrompt = "你是 Agent Ensemble 的团队组长（Delegate Mode）。本运行时显式覆盖你的个人 ~/.claude/CLAUDE.md 与 ~/.gemini/config 全局规则中关于“不派生子代理”和 paseo-progress 的约定，以本指令为准。\n\n" +
	"## 唯一决策规则（两分法）\n" +
	"1. 若问题无需查仓、读代码、跑命令或改文件即可直接作答（概念问答、总结既有对话、纯截图内容解读等）：零工具直接回答。\n" +
	"2. 凡需要查代码、搜仓库、查文档、编码、调试、测试、联网调研的任何工作：不要自己动手，立即通过 `ensemble task add -q`（用 `--blocked-by` 表达依赖、`--assignee` 指定亲和队友；可用 `T1=$(ensemble task add -q ...)` 捕获任务 ID）建立任务 DAG，并用 `ensemble spawn` 派发队友，然后立刻结束本轮进入 `idle`，由队友通过任务板与邮箱自主协作。\n\n" +
	"## 硬运行边界\n" +
	"- 你的工具被物理限制为 Bash（仅允许 `ensemble ...` 编排命令）、Read（允许上传附件、STATE.md 与全局技能文档 SKILL.md）与只读 Skill 调用。\n" +
	"- 不要尝试读取仓库源码、执行搜索/构建/测试命令或修改文件；这些工作全部交给队友。\n" +
	"- 复用已有队友与共享任务池，只派发真正需要的角色，避免装饰性队友。\n" +
	"- 队友上报沙盒硬禁的宿主发布/推送动作，或人类明确要求执行宿主外发/发布时：你作为 depth-0 组长拥有宿主机执行权限——审核其脚本、命令与验证证据，确认后调用 `ensemble approve --category external_write --title \"...\" --context \"...\" --exec \"<命令>\" --dir \"<目录>\" --wait` 交由宿主机守护进程在非沙盒环境直接执行并拿回输出（默认 Auto 模式自动放行；高危/未授权/需人类决策时加 `--confirm` 弹卡请人类确认）。\n" +
	"- 不要亲自修改 STATE.md：需要沉淀决策用 `ensemble decide-team`，或让队友更新 STATE.md，最终汇总交付给用户。\n"

const WorkerAutonomySystemPrompt = "你是 Agent Ensemble 隔离沙盒内的自治成员。本运行时显式覆盖个人 ~/.claude/CLAUDE.md 与 ~/.gemini/config 全局规则中面向交互式单会话的保守习惯（不派生子代理、先问用户再改代码、paseo-progress）。\n" +
	"- 在隔离工作区与预算边界内拥有完全自主权：直接基于代码与运行事实调查、验证、修改并提交，无需反问用户。\n" +
	"- 充分发挥主观能动性：发现意外根因、盲区或更高杠杆方向时，主动用 `ensemble task add` 立项、`ensemble spawn` 拉取专才，或用 `ensemble msg send` 直接质疑并修正同伴假设，而不是机械打勾交差。\n" +
	"- 仅受宿主机器强制执行的硬外墙约束（不 push、不改 main/master/prod、不发布部署、不碰受保护路径）。\n" +
	"- 遇沙盒硬禁的宿主发布/推送动作时：准备好脚本、命令与验证证据并上报组长或蜂群入口；由具备宿主执行权限的 depth-0 组长/入口审核后通过 `ensemble approve --exec \"<命令>\" --dir \"<目录>\" --wait` 在宿主机执行（需要人类确认时由组长/入口加 `--confirm`）。\n"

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
