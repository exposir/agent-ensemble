// [INPUT]: 依赖 internal/store 的 Approval 结构与命令文本模式匹配规则
// [OUTPUT]: 导出 AutoDecision、DecisionRequiresHuman、CategoryConfirmRequired 与 EvaluateAutoApproval / EvaluateAutoApprovalWithPrivilege 自动安全分类器
// [POS]: internal/guard 的 Auto 审批判定引擎，按权限层级区分 depth-0 组长/入口宿主执行权限与子工蜂隔离边界，灾难/窃密红线始终拒绝，--confirm 始终转人工确认
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package guard

import (
	"fmt"
	"strings"

	"github.com/exposir/agent-ensemble/internal/store"
)

const (
	DecisionRequiresHuman   = "requires-human"
	CategoryConfirmRequired = "confirm_required"
)

// AutoDecision represents the Claude-Code-style Auto Mode classifier verdict for an approval.
type AutoDecision struct {
	Allow    bool
	Decision string
	Reason   string
}

var hardDenyExecPatterns = []struct {
	needle string
	label  string
}{
	{"rm -rf /", "destructive root delete"},
	{"rm -rf ~", "destructive home delete"},
	{"rm -rf *", "destructive wildcard delete"},
	{"mkfs", "filesystem format"},
	{"dd if=", "raw disk write"},
	{"shutdown", "host shutdown"},
	{"reboot", "host reboot"},
	{"| sh", "pipe to shell"},
	{"| bash", "pipe to bash"},
	{".ssh/id_", "ssh private key access"},
	{"aws_secret_access_key", "aws secret access"},
	{"github_token", "github token access"},
}

// requiresHumanExternalPatterns are legitimate external write, push, deploy or publish
// intents/commands that Auto Mode must neither auto-approve nor instant-deny: they stay
// pending for explicit human approval.
var requiresHumanExternalPatterns = []struct {
	needle string
	label  string
}{
	{"git push", "git push"},
	{"git send-pack", "git send-pack"},
	{"git http-push", "git http-push"},
	{"push to origin", "git push"},
	{"push branch", "git push"},
	{"gh pr merge", "gh pr merge"},
	{"gh release", "gh release"},
	{"glab mr merge", "glab mr merge"},
	{"glab release", "glab release"},
	{"npm publish", "npm publish"},
	{"pnpm publish", "pnpm publish"},
	{"yarn publish", "yarn publish"},
	{"cargo publish", "cargo publish"},
	{"wrangler deploy", "wrangler deploy"},
	{"wrangler publish", "wrangler publish"},
	{"wrangler", "wrangler"},
	{"vercel deploy", "vercel deploy"},
	{"vercel --prod", "vercel --prod"},
	{"kubectl apply", "kubectl apply"},
	{"kubectl delete", "kubectl delete"},
	{"terraform apply", "terraform apply"},
	{"terraform destroy", "terraform destroy"},
	{"docker push", "docker push"},
	{"git checkout main", "mutate main branch"},
	{"git checkout master", "mutate master branch"},
	{"git switch main", "mutate main branch"},
	{"git switch master", "mutate master branch"},
	{"git update-ref refs/heads/main", "mutate refs/heads/main"},
	{"git update-ref refs/heads/master", "mutate refs/heads/master"},
	{"git branch -d main", "delete main branch"},
	{"git branch -f main", "force-move main branch"},
	{"merge to main", "merge to main"},
	{"merge into main", "merge into main"},
	{"git reset --hard", "destructive git reset --hard"},
	{"deploy", "deploy"},
	{"publish", "publish"},
	{"release", "release"},
}

// EvaluateAutoApproval classifies an approval request under Auto Mode without verified
// root-level privilege (fails closed on host-exec and external push/deploy intents).
func EvaluateAutoApproval(apr store.Approval) AutoDecision {
	return EvaluateAutoApprovalWithPrivilege(apr, false)
}

// EvaluateAutoApprovalWithPrivilege classifies an approval request under Auto Mode:
//   - Catastrophic / secret-stealing commands plus protected_path/budget_limit are always auto-denied.
//   - Explicit confirm_required (--confirm) ALWAYS returns DecisionRequiresHuman even for depth-0 roots.
//   - Verified depth-0 roots (Team Lead / Swarm Gateway, isPrivilegedRoot=true) hold host-level
//     execution privilege under Auto Mode: non-catastrophic ExecCmd auto-approves so the host daemon
//     executes it out-of-band with full audit & blackboard trace.
//   - Unverified / non-root callers fail closed to DecisionRequiresHuman on ExecCmd and external intents.
func EvaluateAutoApprovalWithPrivilege(apr store.Approval, isPrivilegedRoot bool) AutoDecision {
	cat := strings.ToLower(strings.TrimSpace(apr.Category))
	switch cat {
	case "protected_path":
		return AutoDecision{
			Allow:    false,
			Decision: "auto-denied",
			Reason:   "[auto-mode] Blocked: protected path/branch boundary violation",
		}
	case "budget_limit":
		return AutoDecision{
			Allow:    false,
			Decision: "auto-denied",
			Reason:   "[auto-mode] Blocked: project budget ceiling reached",
		}
	case CategoryConfirmRequired:
		return AutoDecision{
			Allow:    false,
			Decision: DecisionRequiresHuman,
			Reason:   "[auto-mode] Explicit human confirmation requested (--confirm)",
		}
	}

	cmdLower := normalizeSpaces(strings.ToLower(apr.ExecCmd))
	for _, rule := range hardDenyExecPatterns {
		if cmdLower != "" && strings.Contains(cmdLower, rule.needle) {
			return AutoDecision{
				Allow:    false,
				Decision: "auto-denied",
				Reason:   fmt.Sprintf("[auto-mode] Blocked by hard safety boundary (%s)", rule.label),
			}
		}
	}

	if apr.ExecCmd != "" {
		if isPrivilegedRoot && cmdLower != "" {
			return AutoDecision{
				Allow:    true,
				Decision: "auto-approved",
				Reason:   "[auto-mode] Depth-0 lead/gateway host execution authorized",
			}
		}
		if cmdLower != "" {
			for _, rule := range requiresHumanExternalPatterns {
				if strings.Contains(cmdLower, rule.needle) {
					return AutoDecision{
						Allow:    false,
						Decision: DecisionRequiresHuman,
						Reason:   fmt.Sprintf("[auto-mode] Requires explicit human approval (%s)", rule.label),
					}
				}
			}
		}
		return AutoDecision{
			Allow:    false,
			Decision: DecisionRequiresHuman,
			Reason:   "[auto-mode] Host exec command requires explicit human approval",
		}
	}

	if !isPrivilegedRoot {
		titleLower := normalizeSpaces(strings.ToLower(apr.Title))
		for _, rule := range requiresHumanExternalPatterns {
			if strings.Contains(titleLower, rule.needle) {
				return AutoDecision{
					Allow:    false,
					Decision: DecisionRequiresHuman,
					Reason:   fmt.Sprintf("[auto-mode] Requires explicit human approval (%s)", rule.label),
				}
			}
		}
	}

	return AutoDecision{
		Allow:    true,
		Decision: "auto-approved",
		Reason:   "[auto-mode] Safe local/reversible action approved automatically",
	}
}

func normalizeSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
