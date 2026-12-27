// [INPUT]: 依赖 internal/guard 的 DelegateHookInput/EvaluateDelegateHook/EvaluateSwarmGatewayHook 与标准库 encoding/json、io、os
// [OUTPUT]: 提供 runDelegateHook 承接 `_delegate-hook` 内部子命令，读取 stdin 的 PreToolUse JSON 并按 ENSEMBLE_SWARM_GATEWAY_MODE 输出 allow/deny 裁决
// [POS]: cmd/ensemble 的 Claude PreToolUse hook 极速入口，不打开 SQLite 数据库，毫秒级返回 Delegate Mode / Swarm Gateway 裁决
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"encoding/json"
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

func runDelegateHook(homeDir string) {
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
	role := strings.TrimSpace(os.Getenv("ENSEMBLE_HOOK_ROLE"))
	phase := strings.TrimSpace(os.Getenv("ENSEMBLE_SWARM_GATEWAY_MODE"))
	if role == "swarm-gateway" || phase != "" {
		writeDelegateHookDecision(guard.EvaluateSwarmGatewayHook(input, homeDir, phase))
		return
	}
	writeDelegateHookDecision(guard.EvaluateDelegateHook(input, homeDir))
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
