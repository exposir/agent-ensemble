// [INPUT]: 依赖 internal/store 的 Run/Project 与默认常量，以及标准库 fmt、strings
// [OUTPUT]: 导出 EffectiveAgentForRequest、AdaptModelForRequest、splitModelAndEffort 与 appendAgyStepUpdateTail
// [POS]: internal/runner 的异构分层解析与 agy stream-json 实时尾解析层，根主控默认 agy/gemini-4-neon-high、工蜂默认 claude/group/deepseek1214
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package runner

import (
	"fmt"
	"strings"

	"github.com/exposir/agent-ensemble/internal/store"
)

// EffectiveAgentForRequest resolves the agent CLI for a run: an explicit override wins;
// depth-0 controllers/entry agents default to agy; workers keep the project/global default.
func EffectiveAgentForRequest(req Request) string {
	if agent := strings.TrimSpace(req.Run.AgentCLI); agent != "" {
		return agent
	}
	if req.Run.Depth == 0 {
		return store.DefaultRootAgent
	}
	if agent := strings.TrimSpace(req.Project.DefaultAgent); agent != "" {
		return agent
	}
	return store.DefaultAgent
}

// AdaptModelForRequest resolves the effective model with heterogeneous tiers:
//   - explicit Run.Model always wins;
//   - agy defaults to store.DefaultRootModel and passes non-DeepSeek models through verbatim
//     (no synthetic #high/#medium effort suffix);
//   - other agents fall back to the project/global model plus role-aware effort tiering.
func AdaptModelForRequest(agent string, req Request) string {
	raw := strings.TrimSpace(req.Run.Model)
	if raw == "" {
		if agent == store.DefaultRootAgent {
			raw = store.DefaultRootModel
		} else {
			raw = strings.TrimSpace(req.Project.DefaultModel)
			if raw == "" {
				raw = store.DefaultModel
			}
		}
	}
	if agent == store.DefaultRootAgent {
		low := strings.ToLower(strings.TrimSuffix(strings.Split(raw, "#")[0], "[1m]"))
		if low == "group/deepseek1214" || low == "deepseek1214" || low == "deepseek-flash-1214" {
			return store.DefaultRootModel
		}
		return AdaptModelForAgent(agent, raw)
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

// appendAgyStepUpdateTail parses agy stream-json step_update events: text_delta deltas are
// appended verbatim and ACTIVE tool steps emit a compact tool line. It reports whether obj
// was an agy step_update event so other stream formats can be skipped.
func appendAgyStepUpdateTail(b *strings.Builder, obj map[string]any) bool {
	if ev, _ := obj["event"].(string); ev != "step_update" {
		return false
	}
	step, _ := obj["step_update"].(map[string]any)
	if step == nil {
		return true
	}
	if delta, _ := step["text_delta"].(string); delta != "" {
		b.WriteString(delta)
	}
	stepType, _ := step["step_type"].(string)
	state, _ := step["state"].(string)
	if stepType != "tool" || state != "ACTIVE" {
		return true
	}
	name, _ := step["tool_name"].(string)
	info, _ := step["tool_info"].(map[string]any)
	if name == "" && info != nil {
		name, _ = info["name"].(string)
	}
	if name == "" {
		return true
	}
	if summary := agyToolStepSummary(step, info); summary != "" {
		fmt.Fprintf(b, "\n[tool: %s — %s]\n", name, summary)
	} else {
		fmt.Fprintf(b, "\n[tool: %s]\n", name)
	}
	return true
}

func agyToolStepSummary(step, info map[string]any) string {
	params, _ := info["parameters"].(map[string]any)
	if params == nil {
		params, _ = step["args"].(map[string]any)
	}
	if v := agyArgString(params, "CommandLine", "command", "command_line"); v != "" {
		return strings.TrimSpace(v)
	}
	return strings.TrimSpace(agyArgString(params, "Path", "AbsolutePath", "file_path", "path", "absolute_path"))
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
