// [INPUT]: 依赖标准库 encoding/json 与 strings
// [OUTPUT]: 导出 ParseClaudeStreamJSON 与 claudeResumeArgs，供 ClaudeRunner 解析 stream-json 会话标识并拼装续轮参数
// [POS]: internal/runner 的 Claude CLI JSONL 流解析层，隔离会话续传参数与会话 ID 提取
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package runner

import (
	"encoding/json"
	"strings"
)

type claudeStreamEvent struct {
	Type         string  `json:"type"`
	Subtype      string  `json:"subtype"`
	SessionID    string  `json:"session_id"`
	Result       string  `json:"result"`
	TotalCostUSD float64 `json:"total_cost_usd"`
	Usage        struct {
		InputTokens  int64 `json:"input_tokens"`
		OutputTokens int64 `json:"output_tokens"`
	} `json:"usage"`
	Message struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"message"`
}

// ParseClaudeStreamJSON parses Claude Code `--output-format stream-json` JSONL.
// The final result event supplies text/cost/tokens; any event may supply session_id.
func ParseClaudeStreamJSON(raw string) (text string, costUSD float64, inTok, outTok int64, sessionID string, ok bool) {
	var assistant strings.Builder
	sawResult := false
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var ev claudeStreamEvent
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		known := ev.Type == "system" || ev.Type == "assistant" || ev.Type == "result" || ev.Type == "user" || ev.Type == "stream_event"
		if !known {
			continue
		}
		ok = true
		if ev.SessionID != "" {
			sessionID = ev.SessionID
		}
		switch ev.Type {
		case "assistant":
			for _, part := range ev.Message.Content {
				if part.Type == "text" && strings.TrimSpace(part.Text) != "" {
					if assistant.Len() > 0 {
						assistant.WriteByte('\n')
					}
					assistant.WriteString(strings.TrimSpace(part.Text))
				}
			}
		case "result":
			sawResult = true
			if ev.Result != "" {
				text = strings.TrimSpace(ev.Result)
			}
			costUSD = ev.TotalCostUSD
			inTok = ev.Usage.InputTokens
			outTok = ev.Usage.OutputTokens
		}
	}
	if !sawResult && text == "" {
		text = strings.TrimSpace(assistant.String())
	}
	return text, costUSD, inTok, outTok, sessionID, ok
}

func claudeResumeArgs(sessionID string, isSteer bool) []string {
	if sid := strings.TrimSpace(sessionID); sid != "" {
		return []string{"--resume", sid}
	}
	if isSteer {
		return []string{"--continue"}
	}
	return nil
}
