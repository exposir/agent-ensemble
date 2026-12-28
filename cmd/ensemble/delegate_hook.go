// [INPUT]: 依赖 internal/guard 的 DelegateHookInput/EvaluateDelegateHook/EvaluateSwarmGatewayHook/agy 协议转换函数与标准库 flag、io、os
// [OUTPUT]: 提供 runDelegateHook 承接 `_delegate-hook` 内部子命令，支持 --format claude|agy 与 --event pre-tool|session-start，按角色与阶段输出裁决或系统提示注入
// [POS]: cmd/ensemble 的 Claude 与 agy 物理 PreToolUse/SessionStart hook 极速入口，不打开 SQLite 数据库，毫秒级返回 Delegate Mode / Swarm Gateway 边界结果
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/exposir/agent-ensemble/internal/guard"
)

type delegateHookSpecificOutput struct {
	HookEventName            string `json:"hookEventName"`
	PermissionDecision       string `json:"permissionDecision"`
	PermissionDecisionReason string `json:"permissionDecisionReason,omitempty"`
}

type delegateHookResponse struct {
	HookSpecificOutput delegateHookSpecificOutput `json:"hookSpecificOutput"`
}

func parseDelegateHookFlags(args []string) (format, event string) {
	format, event = "claude", "pre-tool"
	fs := flag.NewFlagSet("_delegate-hook", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&format, "format", "claude", "hook protocol: claude|agy")
	fs.StringVar(&event, "event", "pre-tool", "hook event: pre-tool|session-start")
	_ = fs.Parse(args)
	return strings.ToLower(strings.TrimSpace(format)), strings.ToLower(strings.TrimSpace(event))
}

func runDelegateHook(homeDir string, args []string) {
	format, event := parseDelegateHookFlags(args)
	if format == "agy" {
		if event == "session-start" {
			runAgySessionStartHook()
			return
		}
		runAgyPreToolHook(homeDir)
		return
	}
	if event == "session-start" {
		_, _ = fmt.Fprintln(os.Stdout, "{}")
		return
	}
	runClaudePreToolHook(homeDir)
}

func runClaudePreToolHook(homeDir string) {
	raw, err := io.ReadAll(os.Stdin)
	var input guard.DelegateHookInput
	if err != nil || json.Unmarshal(raw, &input) != nil {
		writeDelegateHookDecision(guard.DelegateHookDecision{
			Allow:  false,
			Reason: "Delegate Mode hook 输入无法解析；Bash 仅允许运行 `ensemble` 命令，Read 仅允许附件与 STATE.md",
		})
		return
	}
	if strings.TrimSpace(homeDir) == "" {
		homeDir = strings.TrimSpace(os.Getenv("ENSEMBLE_HOME"))
	}
	writeDelegateHookDecision(evaluateDelegateHookInput(homeDir, input))
}

func runAgySessionStartHook() {
	_, _ = io.Copy(io.Discard, os.Stdin)
	prompt := ""
	if strings.TrimSpace(os.Getenv("ENSEMBLE_DELEGATE_MODE")) == "1" {
		prompt = strings.TrimSpace(os.Getenv("ENSEMBLE_DELEGATE_SYSTEM_PROMPT"))
	} else {
		prompt = strings.TrimSpace(os.Getenv("ENSEMBLE_WORKER_SYSTEM_PROMPT"))
	}
	_, _ = os.Stdout.Write(guard.FormatAgySessionStartInjection(prompt))
	_, _ = fmt.Fprintln(os.Stdout)
}

func runAgyPreToolHook(homeDir string) {
	if strings.TrimSpace(os.Getenv("ENSEMBLE_DELEGATE_MODE")) != "1" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		_, _ = fmt.Fprintln(os.Stdout, "{}")
		return
	}
	raw, err := io.ReadAll(os.Stdin)
	input, ok := guard.TranslateAgyPreToolUse(raw)
	if err != nil || !ok {
		writeAgyPreToolDecision(guard.DelegateHookDecision{
			Allow:  false,
			Reason: "Delegate Mode hook 输入无法解析；Bash 仅允许运行 `ensemble` 命令，Read 仅允许附件与 STATE.md",
		})
		return
	}
	if strings.TrimSpace(homeDir) == "" {
		homeDir = strings.TrimSpace(os.Getenv("ENSEMBLE_HOME"))
	}
	writeAgyPreToolDecision(evaluateDelegateHookInput(homeDir, input))
}

func evaluateDelegateHookInput(homeDir string, input guard.DelegateHookInput) guard.DelegateHookDecision {
	role := strings.TrimSpace(os.Getenv("ENSEMBLE_HOOK_ROLE"))
	phase := strings.TrimSpace(os.Getenv("ENSEMBLE_SWARM_GATEWAY_MODE"))
	if role == "swarm-gateway" || phase != "" {
		return guard.EvaluateSwarmGatewayHook(input, homeDir, phase)
	}
	return guard.EvaluateDelegateHook(input, homeDir)
}

func writeAgyPreToolDecision(decision guard.DelegateHookDecision) {
	_, _ = os.Stdout.Write(guard.FormatAgyPreToolDecision(decision))
	_, _ = fmt.Fprintln(os.Stdout)
}

func writeDelegateHookDecision(decision guard.DelegateHookDecision) {
	var resp delegateHookResponse
	resp.HookSpecificOutput.HookEventName = "PreToolUse"
	if decision.Allow {
		resp.HookSpecificOutput.PermissionDecision = "allow"
	} else {
		resp.HookSpecificOutput.PermissionDecision = "deny"
	}
	resp.HookSpecificOutput.PermissionDecisionReason = decision.Reason
	data, err := json.Marshal(resp)
	if err != nil {
		data = []byte(`{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"Delegate Mode hook 裁决序列化失败"}}`)
	}
	_, _ = fmt.Fprintln(os.Stdout, string(data))
}
