// [INPUT]: 依赖标准库 encoding/json、fmt、os、path、path/filepath 与 strings
// [OUTPUT]: 导出 DelegateModeSystemPrompt、WorkerAutonomySystemPrompt、DelegateHookInput/Decision、EvaluateDelegateHook 与 EnsureDelegateAssets
// [POS]: internal/guard 的物理级 Delegate Mode 边界，限制组长仅可执行 ensemble 编排命令并读取附件或 STATE.md
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package guard

import (
	"encoding/json"
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"
)

const DelegateBashDenyReason = "Bash 仅允许运行 `ensemble` 命令（如 `ensemble task add` / `ensemble spawn` / `ensemble peers` / `ensemble msg`），请立刻把这项工作拆成任务派给队友后结束本轮进入 idle"

const DelegateReadDenyReason = "Read 仅允许读取上传附件与 STATE.md；请通过 `ensemble task add` 与 `ensemble spawn` 派队友读取仓库源码或文档"

const DelegateModeSystemPrompt = "你是 Agent Ensemble 的团队组长（Delegate Mode）。本运行时显式覆盖你的个人 ~/.claude/CLAUDE.md 中关于“不派生子代理”和 paseo-progress 的约定，以本指令为准。\n\n" +
	"## 唯一决策规则（两分法）\n" +
	"1. 若问题无需查仓、读代码、跑命令或改文件即可直接作答（概念问答、总结既有对话、纯截图内容解读等）：零工具直接回答。\n" +
	"2. 凡需要查代码、搜仓库、查文档、编码、调试、测试、联网调研的任何工作：不要自己动手，立即通过 `ensemble task add -q`（用 `--blocked-by` 表达依赖、`--assignee` 指定亲和队友；可用 `T1=$(ensemble task add -q ...)` 捕获任务 ID）建立任务 DAG，并用 `ensemble spawn` 派发队友，然后立刻结束本轮进入 `idle`，由队友通过任务板与邮箱自主协作。\n\n" +
	"## 硬运行边界\n" +
	"- 你的工具被物理限制为 Bash（仅允许 `ensemble ...` 编排命令）与 Read（仅允许上传附件与 STATE.md）。\n" +
	"- 不要尝试读取仓库源码、执行搜索/构建/测试命令或修改文件；这些工作全部交给队友。\n" +
	"- 复用已有队友与共享任务池，只派发真正需要的角色，避免装饰性队友。\n" +
	"- 不要亲自修改 STATE.md：需要沉淀决策用 `ensemble decide-team`，或让队友更新 STATE.md，最终汇总交付给用户。\n"

const WorkerAutonomySystemPrompt = "你是 Agent Ensemble 隔离沙盒内的自治成员。本运行时显式覆盖个人 ~/.claude/CLAUDE.md 中面向交互式单会话的保守习惯（不派生子代理、先问用户再改代码、paseo-progress）。\n" +
	"- 在隔离工作区与预算边界内拥有完全自主权：直接基于代码与运行事实调查、验证、修改并提交，无需反问用户。\n" +
	"- 充分发挥主观能动性：发现意外根因、盲区或更高杠杆方向时，主动用 `ensemble task add` 立项、`ensemble spawn` 拉取专才，或用 `ensemble msg send` 直接质疑并修正同伴假设，而不是机械打勾交差。\n" +
	"- 仅受宿主机器强制执行的硬外墙约束（不 push、不改 main/master/prod、不发布部署、不碰受保护路径）。\n"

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
			return DelegateHookDecision{Allow: true, Reason: "Delegate Mode: uploaded attachment or STATE.md"}
		}
		return DelegateHookDecision{Allow: false, Reason: DelegateReadDenyReason}
	default:
		name := tool
		if name == "" {
			name = "<unknown>"
		}
		return DelegateHookDecision{
			Allow:  false,
			Reason: fmt.Sprintf("Delegate Mode 仅暴露 Bash（仅 ensemble）与 Read（仅附件/STATE.md），工具 %s 不可用；请立刻用 `ensemble task add` 建任务并 `ensemble spawn` 派队友", name),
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
      exec "$REAL_CLAUDE" --tools "Bash,Read" --settings "$ENSEMBLE_DELEGATE_SETTINGS" --append-system-prompt "$ENSEMBLE_DELEGATE_SYSTEM_PROMPT" "$@"
    fi
    exec "$REAL_CLAUDE" --tools "Bash,Read" --append-system-prompt "$ENSEMBLE_DELEGATE_SYSTEM_PROMPT" "$@"
  elif [ "$has_append" = "0" ] && [ -n "${ENSEMBLE_WORKER_SYSTEM_PROMPT:-}" ]; then
    exec "$REAL_CLAUDE" --append-system-prompt "$ENSEMBLE_WORKER_SYSTEM_PROMPT" "$@"
  fi
fi
exec "$REAL_CLAUDE" "$@"
`
