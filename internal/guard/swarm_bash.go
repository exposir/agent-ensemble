// [INPUT]: 依赖标准库 strconv、strings 与同包 delegateShellToken、validateBashWithPolicy、validatePipeFilterSegment
// [OUTPUT]: 提供 validateSwarmGatewayBash、validateSwarmGatewaySegment、validateSwarmGatewayEnsembleArgs、validateSwarmApproveArgs 与 validateSwarmLaunchArgs
// [POS]: internal/guard 的 Swarm Gateway 三阶段物理 Bash 白名单校验器，放行阶段内 swarm-launch/swarm-post、严格白名单 approve 宿主审批与只读 ensemble 查询
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package guard

import (
	"strconv"
	"strings"
)

func validateSwarmGatewayBash(command, phase string) bool {
	if phase != "launch" && phase != "observe" && phase != "settled" {
		return false
	}
	denySubst := func(string, int) bool { return false }
	validateTokens := func(tokens []delegateShellToken) bool {
		return validateShellTokensWith(tokens, func(seg []delegateShellToken, pipeStage int) bool {
			return validateSwarmGatewaySegment(seg, pipeStage, phase)
		})
	}
	return validateBashWithPolicy(command, 0, denySubst, validateTokens, false)
}

func validateSwarmGatewaySegment(seg []delegateShellToken, pipeStage int, phase string) bool {
	if len(seg) == 0 {
		return false
	}
	if pipeStage > 0 {
		return validatePipeFilterSegment(seg)
	}
	if seg[0].hasSubst || seg[0].value != "ensemble" {
		return false
	}
	if len(seg) < 2 {
		return false
	}
	return validateSwarmGatewayEnsembleArgs(seg[1:], phase)
}

func validateSwarmGatewayEnsembleArgs(args []delegateShellToken, phase string) bool {
	if len(args) == 0 {
		return false
	}
	for _, a := range args {
		if a.hasSubst {
			return false
		}
		v := a.value
		if v == "--verify" || v == "-verify" ||
			strings.HasPrefix(v, "--verify=") || strings.HasPrefix(v, "-verify=") {
			return false
		}
	}
	sub := args[0].value
	if strings.HasPrefix(sub, "-") {
		return false
	}
	rest := args[1:]
	switch sub {
	case "meter", "peers", "status", "show", "board", "diff":
		return true
	case "task":
		return len(rest) > 0 && (rest[0].value == "list" || rest[0].value == "ls")
	case "msg":
		return validateSwarmMsgInboxArgs(rest)
	case "swarm-launch":
		if phase != "launch" {
			return false
		}
		return validateSwarmLaunchArgs(rest)
	case "swarm-post":
		if phase != "settled" {
			return false
		}
		return validateSwarmPostArgs(rest)
	case "swarm-scale":
		if phase != "observe" && phase != "settled" {
			return false
		}
		return validateSwarmScaleArgs(rest)
	case "approve":
		return validateSwarmApproveArgs(rest)
	default:
		return false
	}
}

func splitSwarmApproveFlag(v string) (name, val string, hasEq, ok bool) {
	if !strings.HasPrefix(v, "-") || v == "-" || v == "--" {
		return "", "", false, false
	}
	trimmed := strings.TrimPrefix(v, "--")
	if trimmed == v {
		trimmed = strings.TrimPrefix(v, "-")
	}
	if trimmed == "" || strings.HasPrefix(trimmed, "-") {
		return "", "", false, false
	}
	if eq := strings.IndexByte(trimmed, '='); eq >= 0 {
		return trimmed[:eq], trimmed[eq+1:], true, true
	}
	return trimmed, "", false, true
}

// validateSwarmApproveArgs strictly allowlists `ensemble approve` in every Swarm Gateway phase:
// only project/category/title/context/options/recommend/exec/dir/wait/timeout flags plus
// positional title are accepted, with non-empty title/value and no command substitution.
func validateSwarmApproveArgs(args []delegateShellToken) bool {
	if len(args) == 0 {
		return false
	}
	valueFlags := map[string]bool{
		"project": true, "category": true, "title": true, "context": true,
		"options": true, "recommend": true, "exec": true, "dir": true, "timeout": true,
	}
	hasTitle := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.hasSubst {
			return false
		}
		v := a.value
		if !strings.HasPrefix(v, "-") {
			if strings.TrimSpace(v) == "" {
				return false
			}
			hasTitle = true
			continue
		}
		name, val, hasEq, ok := splitSwarmApproveFlag(v)
		if !ok {
			return false
		}
		if name == "wait" || name == "confirm" {
			if hasEq && val != "true" && val != "false" {
				return false
			}
			continue
		}
		if !valueFlags[name] {
			return false
		}
		if hasEq {
			if strings.TrimSpace(val) == "" {
				return false
			}
		} else {
			if i+1 >= len(args) || args[i+1].hasSubst || strings.TrimSpace(args[i+1].value) == "" {
				return false
			}
			i++
		}
		if name == "title" {
			hasTitle = true
		}
	}
	return hasTitle
}

// validateSwarmPostWorkersValue checks --workers for `ensemble swarm-post`: "all" or integer 1..16.
func validateSwarmPostWorkersValue(raw string) bool {
	s := strings.TrimSpace(raw)
	if strings.EqualFold(s, "all") {
		return true
	}
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && n <= 16
}

func validateSwarmScaleCount(raw string) bool {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	return err == nil && n >= 1 && n <= 16
}

// validateSwarmScaleArgs strictly allowlists `ensemble swarm-scale --add <1..16> | --target <1..16>`
// for Swarm Gateway in `observe` and `settled` phases (no positional run_id so Gateway can only
// ever scale its own ENSEMBLE_RUN_ID swarm).
func validateSwarmScaleArgs(args []delegateShellToken) bool {
	if len(args) == 0 {
		return false
	}
	addSeen := false
	targetSeen := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.hasSubst {
			return false
		}
		v := a.value
		switch {
		case v == "--add" || v == "-add":
			if i+1 >= len(args) || args[i+1].hasSubst || !validateSwarmScaleCount(args[i+1].value) {
				return false
			}
			i++
			addSeen = true
		case strings.HasPrefix(v, "--add=") || strings.HasPrefix(v, "-add="):
			if !validateSwarmScaleCount(v[strings.IndexByte(v, '=')+1:]) {
				return false
			}
			addSeen = true
		case v == "--target" || v == "-target":
			if i+1 >= len(args) || args[i+1].hasSubst || !validateSwarmScaleCount(args[i+1].value) {
				return false
			}
			i++
			targetSeen = true
		case strings.HasPrefix(v, "--target=") || strings.HasPrefix(v, "-target="):
			if !validateSwarmScaleCount(v[strings.IndexByte(v, '=')+1:]) {
				return false
			}
			targetSeen = true
		case v == "--json" || v == "-json":
			continue
		default:
			return false
		}
	}
	return addSeen != targetSeen
}

// validateSwarmPostArgs validates `ensemble swarm-post [--workers <N|all>] [--peers <list>] [--task "..."] "<follow-up>"`
// allowed ONLY in the `settled` phase when all workers are terminal.
func validateSwarmPostArgs(args []delegateShellToken) bool {
	if len(args) == 0 {
		return false
	}
	hasContent := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.hasSubst {
			return false
		}
		v := a.value
		switch {
		case v == "--workers" || v == "-workers":
			if i+1 >= len(args) || args[i+1].hasSubst || !validateSwarmPostWorkersValue(args[i+1].value) {
				return false
			}
			i++
		case strings.HasPrefix(v, "--workers=") || strings.HasPrefix(v, "-workers="):
			raw := v[strings.IndexByte(v, '=')+1:]
			if !validateSwarmPostWorkersValue(raw) {
				return false
			}
		case v == "--peers" || v == "-peers":
			if i+1 >= len(args) || args[i+1].hasSubst || strings.TrimSpace(args[i+1].value) == "" {
				return false
			}
			i++
		case strings.HasPrefix(v, "--peers=") || strings.HasPrefix(v, "-peers="):
			raw := v[strings.IndexByte(v, '=')+1:]
			if strings.TrimSpace(raw) == "" {
				return false
			}
		case v == "--task" || v == "-task":
			if i+1 >= len(args) || args[i+1].hasSubst {
				return false
			}
			i++
			if strings.TrimSpace(args[i].value) == "" {
				return false
			}
			hasContent = true
		case strings.HasPrefix(v, "--task=") || strings.HasPrefix(v, "-task="):
			raw := v[strings.IndexByte(v, '=')+1:]
			if strings.TrimSpace(raw) == "" {
				return false
			}
			hasContent = true
		case strings.HasPrefix(v, "-"):
			return false
		default:
			if strings.TrimSpace(v) != "" {
				hasContent = true
			}
		}
	}
	return hasContent
}

// validateSwarmMsgInboxArgs allows `ensemble msg inbox` ONLY in explicit read-only peek mode
// (`--ack=false` / `-ack=false` / `--ack false` / `-ack false`) so the Gateway can never mutate
// SQLite `delivered_to_json` or swallow queued human follow-ups.
func validateSwarmMsgInboxArgs(args []delegateShellToken) bool {
	if len(args) == 0 || args[0].value != "inbox" {
		return false
	}
	ackFalse := false
	for i := 1; i < len(args); i++ {
		v := args[i].value
		switch {
		case v == "--ack=false" || v == "-ack=false":
			ackFalse = true
		case v == "--ack" || v == "-ack":
			if i+1 >= len(args) || args[i+1].value != "false" {
				return false
			}
			i++
			ackFalse = true
		case strings.HasPrefix(v, "--ack=") || strings.HasPrefix(v, "-ack="):
			return false
		case v == "--root" || v == "-root":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1].value) == "" {
				return false
			}
			i++
		case strings.HasPrefix(v, "--root=") || strings.HasPrefix(v, "-root="):
			raw := v[strings.IndexByte(v, '=')+1:]
			if strings.TrimSpace(raw) == "" {
				return false
			}
		default:
			return false
		}
	}
	return ackFalse
}

func validateSwarmLaunchArgs(args []delegateShellToken) bool {
	if len(args) == 0 {
		return false
	}
	workersSeen := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.hasSubst {
			return false
		}
		v := a.value
		switch {
		case v == "--workers" || v == "-workers":
			if i+1 >= len(args) || args[i+1].hasSubst {
				return false
			}
			i++
			n, err := strconv.Atoi(args[i].value)
			if err != nil || n < 2 || n > 16 {
				return false
			}
			workersSeen = true
		case strings.HasPrefix(v, "--workers=") || strings.HasPrefix(v, "-workers="):
			raw := v[strings.IndexByte(v, '=')+1:]
			n, err := strconv.Atoi(raw)
			if err != nil || n < 2 || n > 16 {
				return false
			}
			workersSeen = true
		case v == "--task" || v == "-task":
			if i+1 >= len(args) || args[i+1].hasSubst {
				return false
			}
			i++
			if strings.TrimSpace(args[i].value) == "" {
				return false
			}
		case strings.HasPrefix(v, "--task=") || strings.HasPrefix(v, "-task="):
			raw := v[strings.IndexByte(v, '=')+1:]
			if strings.TrimSpace(raw) == "" {
				return false
			}
		default:
			return false
		}
	}
	return workersSeen
}
