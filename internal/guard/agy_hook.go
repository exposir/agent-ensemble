// [INPUT]: 依赖标准库 encoding/json、strings 与同包 DelegateHookInput/DelegateHookDecision
// [OUTPUT]: 导出 AgyHookInput、TranslateAgyPreToolUse、FormatAgyPreToolDecision 与 FormatAgySessionStartInjection
// [POS]: internal/guard 的 Antigravity CLI hook 协议转换层，将 agy protojson 工具调用映射为同构 DelegateHookInput 并严格回写 protojson 裁决
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package guard

import (
	"encoding/json"
	"strings"
)

type AgyToolCall struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

type AgyHookInput struct {
	HookEventName string      `json:"hookEventName"`
	ToolCall      AgyToolCall `json:"toolCall"`
}

// TranslateAgyPreToolUse converts an agy PreToolUse protojson payload into the Claude-shaped
// DelegateHookInput. Only run_command and read_file/view_file map to allowlisted tools; every
// other agy tool keeps its raw name so EvaluateDelegateHook/EvaluateSwarmGatewayHook deny it.
func TranslateAgyPreToolUse(raw []byte) (DelegateHookInput, bool) {
	var in AgyHookInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return DelegateHookInput{}, false
	}
	name := strings.TrimSpace(in.ToolCall.Name)
	switch name {
	case "run_command":
		cmd := agyArgString(in.ToolCall.Args, "CommandLine", "command", "command_line")
		return DelegateHookInput{
			ToolName:  "Bash",
			ToolInput: map[string]any{"command": cmd},
		}, true
	case "read_file", "view_file":
		path := agyArgString(in.ToolCall.Args, "Path", "AbsolutePath", "file_path", "path", "absolute_path")
		return DelegateHookInput{
			ToolName:  "Read",
			ToolInput: map[string]any{"file_path": path},
		}, true
	default:
		return DelegateHookInput{
			ToolName:  name,
			ToolInput: in.ToolCall.Args,
		}, true
	}
}

func agyArgString(args map[string]any, keys ...string) string {
	if len(args) == 0 {
		return ""
	}
	for _, k := range keys {
		if s, ok := args[k].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	norm := make(map[string]string, len(args))
	for k, v := range args {
		if s, ok := v.(string); ok {
			norm[agyNormKey(k)] = s
		}
	}
	for _, k := range keys {
		if s := norm[agyNormKey(k)]; strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func agyNormKey(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	return strings.NewReplacer("_", "", "-", "").Replace(k)
}

type agyPreToolDecision struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
}

// FormatAgyPreToolDecision emits the strict protojson decision shape accepted by agy:
// {"decision":"allow"} or {"decision":"deny","reason":"..."} with no extra keys.
func FormatAgyPreToolDecision(d DelegateHookDecision) []byte {
	out := agyPreToolDecision{Decision: "deny"}
	if d.Allow {
		out.Decision = "allow"
	} else if strings.TrimSpace(d.Reason) != "" {
		out.Reason = d.Reason
	}
	b, err := json.Marshal(out)
	if err != nil {
		return []byte(`{"decision":"deny","reason":"agy hook decision marshal failed"}`)
	}
	return b
}

type agySystemMessage struct {
	SystemMessage string `json:"systemMessage"`
}

type agyInjectStep struct {
	SystemMessage agySystemMessage `json:"systemMessage"`
}

type agySessionStartResult struct {
	InjectSteps []agyInjectStep `json:"injectSteps"`
}

// FormatAgySessionStartInjection emits agy's strict SessionStart payload, or {} when no prompt.
func FormatAgySessionStartInjection(prompt string) []byte {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return []byte("{}")
	}
	b, err := json.Marshal(agySessionStartResult{
		InjectSteps: []agyInjectStep{{SystemMessage: agySystemMessage{SystemMessage: prompt}}},
	})
	if err != nil {
		return []byte("{}")
	}
	return b
}
