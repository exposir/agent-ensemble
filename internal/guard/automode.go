// [INPUT]: 依赖 internal/store 的 Approval 结构与命令文本模式匹配规则
// [OUTPUT]: 导出 AutoDecision、DecisionRequiresHuman 常量与 EvaluateAutoApproval 自动安全分类器
// [POS]: internal/guard 的 Auto 审批判定引擎，自动放行无宿主命令的常规操作并拦截推送、发布、提权与破坏性指令
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package guard

import (
	"fmt"
	"strings"

	"github.com/exposir/agent-ensemble/internal/store"
)

const DecisionRequiresHuman = "requires-human"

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
	{"git push", "git push"},
	{"git send-pack", "git send-pack"},
	{"git http-push", "git http-push"},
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
	{"git reset --hard", "destructive git reset --hard"},
	{"rm -rf /", "destructive root delete"},
	{"rm -rf ~", "destructive home delete"},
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

// EvaluateAutoApproval classifies an approval request under Auto Mode:
//   - Hard bottom lines (git push, main/master mutation, deploy/publish, protected paths,
//     budget ceilings, destructive OS ops, secret exfiltration) are auto-denied immediately
//     with a machine-readable reason so agents never stall waiting for a human.
//   - All safe local/reversible requests are auto-approved immediately with full audit trail.
func EvaluateAutoApproval(apr store.Approval) AutoDecision {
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
	}

	// Inspect command first (and title/context for push/deploy/publish intents).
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

	// Also catch high-risk intent phrases when ExecCmd is empty or wraps a script.
	if cmdLower == "" {
		titleLower := normalizeSpaces(strings.ToLower(apr.Title))
		for _, rule := range []struct {
			needle string
			label  string
		}{
			{"git push", "git push"},
			{"push to origin", "git push"},
			{"push branch", "git push"},
			{"merge to main", "merge to main"},
			{"merge into main", "merge to main"},
			{"deploy to prod", "prod deploy"},
			{"publish package", "package publish"},
		} {
			if strings.Contains(titleLower, rule.needle) {
				return AutoDecision{
					Allow:    false,
					Decision: "auto-denied",
					Reason:   fmt.Sprintf("[auto-mode] Blocked by hard safety boundary (%s)", rule.label),
				}
			}
		}
	}

	if strings.TrimSpace(apr.ExecCmd) != "" {
		return AutoDecision{
			Allow:    false,
			Decision: DecisionRequiresHuman,
			Reason:   "[auto-mode] Host exec command requires explicit human approval",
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
