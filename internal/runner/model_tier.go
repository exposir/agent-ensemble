// [INPUT]: 依赖 internal/store 的 Run/Project 与默认常量，以及标准库 fmt、strings
// [OUTPUT]: 导出 EffectiveAgentForRequest、AdaptModelForRequest、splitModelAndEffort 与 appendAgyStepUpdateTail
// [POS]: internal/runner 的 Agent/Model 默认解析与 agy stream-json 实时尾解析层，主控与工蜂全员统一默认 agy/gemini-4-neon-high，并兼容历史 claude/codex 热话题
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/exposir/agent-ensemble/internal/store"
)

// readPeerTopicBinding inspects ~/.peer/topics/<topic>/meta (source of truth for agent-peer)
// and state.json to recover a pre-existing topic's bound agent CLI and warm session state.
func readPeerTopicBinding(peerHome, topic string) (boundAgent string, hasSession bool) {
	if peerHome == "" || topic == "" {
		return "", false
	}
	topicDir := filepath.Join(peerHome, "topics", topic)
	if mb, err := os.ReadFile(filepath.Join(topicDir, "meta")); err == nil {
		for _, line := range strings.Split(string(mb), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "agent=") {
				if v := strings.TrimSpace(strings.TrimPrefix(line, "agent=")); v != "" {
					boundAgent = v
				}
			} else if strings.HasPrefix(line, "session=") {
				if strings.TrimSpace(strings.TrimPrefix(line, "session=")) != "" {
					hasSession = true
				}
			}
		}
	}
	if sb, err := os.ReadFile(filepath.Join(topicDir, "state.json")); err == nil {
		var st peerStateUsage
		if json.Unmarshal(sb, &st) == nil {
			if boundAgent == "" && strings.TrimSpace(st.Agent) != "" {
				boundAgent = strings.TrimSpace(st.Agent)
			}
			if strings.TrimSpace(st.Session) != "" || st.Turns > 0 {
				hasSession = true
			}
		}
	}
	return boundAgent, hasSession
}

// inferAgentFromModel derives the compatible agent CLI from an explicit model name when
// Run.AgentCLI is empty (crucial for backward compatibility with pre-tiering sessions whose
// persisted model is group/deepseek1214 and whose peer topic is bound to claude).
func inferAgentFromModel(model string) string {
	low := strings.ToLower(strings.TrimSuffix(strings.Split(strings.TrimSpace(model), "#")[0], "[1m]"))
	switch {
	case low == "":
		return ""
	case strings.HasPrefix(low, "group/deepseek") || low == "deepseek1214" || low == "deepseek-flash-1214" || strings.HasPrefix(low, "claude-"):
		return "claude"
	case strings.HasPrefix(low, "gpt-"):
		return "codex"
	case strings.HasPrefix(low, "gemini-"):
		return store.DefaultRootAgent
	default:
		return ""
	}
}

// EffectiveAgentForRequest resolves the agent CLI for a run: an explicit override wins;
// an explicit model family infers its compatible agent for legacy rows; depth-0 controllers
// default to agy; workers keep the project/global default.
func EffectiveAgentForRequest(req Request) string {
	if agent := strings.TrimSpace(req.Run.AgentCLI); agent != "" {
		return agent
	}
	if inferred := inferAgentFromModel(req.Run.Model); inferred != "" {
		return inferred
	}
	if req.Run.Depth == 0 {
		return store.DefaultRootAgent
	}
	if agent := strings.TrimSpace(req.Project.DefaultAgent); agent != "" {
		return agent
	}
	return store.DefaultAgent
}

const legacyNonAgyDefaultModel = "group/deepseek1214"

// AdaptModelForRequest resolves the effective model:
//   - explicit Run.Model always wins (except deepseek aliases on agy, which fall back to DefaultModel);
//   - agy defaults to project/global DefaultModel (gemini-4-neon-high) without synthetic effort suffix;
//   - non-agy agents (explicit overrides or resumed legacy claude/codex topics) ignore agy's gemini-*
//     project default and fall back to legacyNonAgyDefaultModel with role-aware effort tiering.
func AdaptModelForRequest(agent string, req Request) string {
	raw := strings.TrimSpace(req.Run.Model)
	if agent == store.DefaultAgent {
		if raw == "" {
			projModel := strings.TrimSpace(req.Project.DefaultModel)
			lowProj := strings.ToLower(strings.TrimSuffix(strings.Split(projModel, "#")[0], "[1m]"))
			if projModel != "" && !strings.HasPrefix(lowProj, "group/deepseek") && lowProj != "deepseek1214" && lowProj != "deepseek-flash-1214" && !strings.HasPrefix(lowProj, "claude-") && !strings.HasPrefix(lowProj, "gpt-") {
				raw = projModel
			} else {
				raw = store.DefaultModel
			}
		}
		low := strings.ToLower(strings.TrimSuffix(strings.Split(raw, "#")[0], "[1m]"))
		if low == "group/deepseek1214" || low == "deepseek1214" || low == "deepseek-flash-1214" {
			return store.DefaultModel
		}
		return AdaptModelForAgent(agent, raw)
	}
	if raw == "" {
		projModel := strings.TrimSpace(req.Project.DefaultModel)
		if projModel != "" && !strings.HasPrefix(strings.ToLower(projModel), "gemini-") {
			raw = projModel
		} else {
			raw = legacyNonAgyDefaultModel
		}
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
