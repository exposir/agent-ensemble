// [INPUT]: 依赖 internal/store 的 Approval 结构、标准库 regexp/strings 与内置 Shell 命令段切分器
// [OUTPUT]: 导出 AutoDecision、DecisionRequiresHuman、CategoryConfirmRequired 与 EvaluateAutoApproval / EvaluateAutoApprovalWithPrivilege 自动安全分类器
// [POS]: internal/guard 的 Auto 审批判定引擎，按权限层级区分 depth-0 组长/入口宿主执行权限与子工蜂隔离边界，基于词法分段与词边界正则裁决灾难/窃密红线与外发转人工
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package guard

import (
	"fmt"
	"regexp"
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

type secretRedlineRule struct {
	needle string
	label  string
}

// secretRedlinePatterns guard against credential exfiltration across the full command string.
var secretRedlinePatterns = []secretRedlineRule{
	{".ssh/id_", "ssh private key access"},
	{"aws_secret_access_key", "aws secret access"},
	{"github_token", "github token access"},
}

type externalHumanRule struct {
	re    *regexp.Regexp
	label string
}

// requiresHumanExternalPatterns are legitimate external write, push, deploy or publish
// intents/commands that Auto Mode must neither auto-approve nor instant-deny: they stay
// pending for explicit human approval. Word-boundary regexes prevent substring false positives
// such as "git checkout main-fix", "release_notes.md", or "unpublished".
var requiresHumanExternalPatterns = []externalHumanRule{
	{regexp.MustCompile(`(?i)\bgit\s+push\b`), "git push"},
	{regexp.MustCompile(`(?i)\bgit\s+send-pack\b`), "git send-pack"},
	{regexp.MustCompile(`(?i)\bgit\s+http-push\b`), "git http-push"},
	{regexp.MustCompile(`(?i)\bpush\s+to\s+origin\b`), "git push"},
	{regexp.MustCompile(`(?i)\bpush\s+branch\b`), "git push"},
	{regexp.MustCompile(`(?i)\bgh\s+pr\s+merge\b`), "gh pr merge"},
	{regexp.MustCompile(`(?i)\bgh\s+release\b`), "gh release"},
	{regexp.MustCompile(`(?i)\bglab\s+mr\s+merge\b`), "glab mr merge"},
	{regexp.MustCompile(`(?i)\bglab\s+release\b`), "glab release"},
	{regexp.MustCompile(`(?i)\bnpm\s+publish\b`), "npm publish"},
	{regexp.MustCompile(`(?i)\bpnpm\s+publish\b`), "pnpm publish"},
	{regexp.MustCompile(`(?i)\byarn\s+publish\b`), "yarn publish"},
	{regexp.MustCompile(`(?i)\bcargo\s+publish\b`), "cargo publish"},
	{regexp.MustCompile(`(?i)\bwrangler\s+deploy\b`), "wrangler deploy"},
	{regexp.MustCompile(`(?i)\bwrangler\s+publish\b`), "wrangler publish"},
	{regexp.MustCompile(`(?i)(?:^|[\s"'(\[,;:|&])wrangler(?:$|[\s"',;!?)\]:|&]|\.(?:$|\s))`), "wrangler"},
	{regexp.MustCompile(`(?i)\bvercel\s+deploy\b`), "vercel deploy"},
	{regexp.MustCompile(`(?i)\bvercel\s+--prod\b`), "vercel --prod"},
	{regexp.MustCompile(`(?i)\bkubectl\s+apply\b`), "kubectl apply"},
	{regexp.MustCompile(`(?i)\bkubectl\s+delete\b`), "kubectl delete"},
	{regexp.MustCompile(`(?i)\bterraform\s+apply\b`), "terraform apply"},
	{regexp.MustCompile(`(?i)\bterraform\s+destroy\b`), "terraform destroy"},
	{regexp.MustCompile(`(?i)\bdocker\s+push\b`), "docker push"},
	{regexp.MustCompile(`(?i)(?:^|[\s;&|(])git\s+(?:checkout|switch)\s+main(?:$|[\s;&|)])`), "mutate main branch"},
	{regexp.MustCompile(`(?i)(?:^|[\s;&|(])git\s+(?:checkout|switch)\s+master(?:$|[\s;&|)])`), "mutate master branch"},
	{regexp.MustCompile(`(?i)(?:^|[\s;&|(])git\s+update-ref\s+refs/heads/main(?:$|[\s;&|)])`), "mutate refs/heads/main"},
	{regexp.MustCompile(`(?i)(?:^|[\s;&|(])git\s+update-ref\s+refs/heads/master(?:$|[\s;&|)])`), "mutate refs/heads/master"},
	{regexp.MustCompile(`(?i)(?:^|[\s;&|(])git\s+branch\s+-[dD]\s+main(?:$|[\s;&|)])`), "delete main branch"},
	{regexp.MustCompile(`(?i)(?:^|[\s;&|(])git\s+branch\s+-f\s+main(?:$|[\s;&|)])`), "force-move main branch"},
	{regexp.MustCompile(`(?i)(?:^|[\s;&|(])git\s+branch\s+-[dD]\s+master(?:$|[\s;&|)])`), "delete master branch"},
	{regexp.MustCompile(`(?i)(?:^|[\s;&|(])git\s+branch\s+-f\s+master(?:$|[\s;&|)])`), "force-move master branch"},
	{regexp.MustCompile(`(?i)\bmerge\s+(?:to|into)\s+main(?:$|[\s.,;:!?)\]])`), "merge to main"},
	{regexp.MustCompile(`(?i)\bgit\s+reset\s+--hard\b`), "destructive git reset --hard"},
	{regexp.MustCompile(`(?i)(?:^|[\s"'(\[,;:])deploy(?:$|[\s"',;!?)\]:]|\.(?:$|\s))`), "deploy"},
	{regexp.MustCompile(`(?i)(?:^|[\s"'(\[,;:])publish(?:$|[\s"',;!?)\]:]|\.(?:$|\s))`), "publish"},
	{regexp.MustCompile(`(?i)(?:^|[\s"'(\[,;:])release(?:$|[\s"',;!?)\]:]|\.(?:$|\s))`), "release"},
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

	cmdTrimmed := strings.TrimSpace(apr.ExecCmd)
	if cmdTrimmed != "" {
		if label, blocked := matchHardDenyExec(apr.ExecCmd, 0); blocked {
			return AutoDecision{
				Allow:    false,
				Decision: "auto-denied",
				Reason:   fmt.Sprintf("[auto-mode] Blocked by hard safety boundary (%s)", label),
			}
		}
	}

	if apr.ExecCmd != "" {
		if isPrivilegedRoot && cmdTrimmed != "" {
			return AutoDecision{
				Allow:    true,
				Decision: "auto-approved",
				Reason:   "[auto-mode] Depth-0 lead/gateway host execution authorized",
			}
		}
		if cmdTrimmed != "" {
			if label, matched := matchRequiresHumanExternal(cmdTrimmed); matched {
				return AutoDecision{
					Allow:    false,
					Decision: DecisionRequiresHuman,
					Reason:   fmt.Sprintf("[auto-mode] Requires explicit human approval (%s)", label),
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
		if label, matched := matchRequiresHumanExternal(apr.Title); matched {
			return AutoDecision{
				Allow:    false,
				Decision: DecisionRequiresHuman,
				Reason:   fmt.Sprintf("[auto-mode] Requires explicit human approval (%s)", label),
			}
		}
	}

	return AutoDecision{
		Allow:    true,
		Decision: "auto-approved",
		Reason:   "[auto-mode] Safe local/reversible action approved automatically",
	}
}

func matchRequiresHumanExternal(text string) (string, bool) {
	if strings.TrimSpace(text) == "" {
		return "", false
	}
	for _, rule := range requiresHumanExternalPatterns {
		if rule.re.MatchString(text) {
			return rule.label, true
		}
	}
	return "", false
}

type shellSegment struct {
	afterPipe bool
	tokens    []string
}

func matchHardDenyExec(cmd string, depth int) (string, bool) {
	cmdLower := strings.ToLower(cmd)
	for _, rule := range secretRedlinePatterns {
		if strings.Contains(cmdLower, rule.needle) {
			return rule.label, true
		}
	}

	for _, seg := range splitShellSegments(cmd) {
		head, args := unwrapCommand(seg.tokens)
		if head == "" {
			continue
		}

		if seg.afterPipe && isShellInterpreter(head) {
			return "pipe to shell", true
		}

		if label, blocked := matchDangerousHeadCommand(head, args); blocked {
			return label, true
		}

		if depth < 2 && isShellInterpreter(head) {
			if inlineScript, ok := extractShellInlineScript(args); ok {
				if label, blocked := matchHardDenyExec(inlineScript, depth+1); blocked {
					return label, true
				}
			}
		}
	}

	return "", false
}

func matchDangerousHeadCommand(head string, args []string) (string, bool) {
	switch {
	case head == "shutdown" || head == "poweroff" || head == "halt":
		return "host shutdown", true
	case head == "reboot":
		return "host reboot", true
	case head == "mkfs" || strings.HasPrefix(head, "mkfs."):
		return "filesystem format", true
	case head == "dd":
		for _, arg := range args {
			low := strings.ToLower(arg)
			if strings.HasPrefix(low, "if=") || strings.HasPrefix(low, "of=/dev/") {
				return "raw disk write", true
			}
		}
	case head == "rm":
		if label, blocked := matchDestructiveRm(args); blocked {
			return label, true
		}
	}
	return "", false
}

func matchDestructiveRm(args []string) (string, bool) {
	hasRecursive := false
	hasForce := false
	endOfFlags := false
	var targets []string

	for _, arg := range args {
		if !endOfFlags && arg == "--" {
			endOfFlags = true
			continue
		}
		if !endOfFlags && strings.HasPrefix(arg, "--") {
			switch arg {
			case "--recursive":
				hasRecursive = true
			case "--force":
				hasForce = true
			}
			continue
		}
		if !endOfFlags && len(arg) > 1 && arg[0] == '-' {
			for i := 1; i < len(arg); i++ {
				switch arg[i] {
				case 'r', 'R':
					hasRecursive = true
				case 'f':
					hasForce = true
				}
			}
			continue
		}
		targets = append(targets, arg)
	}

	if !hasRecursive || !hasForce {
		return "", false
	}
	for _, target := range targets {
		if label := classifyDestructiveRmTarget(target); label != "" {
			return label, true
		}
	}
	return "", false
}

func classifyDestructiveRmTarget(target string) string {
	t := strings.TrimSpace(target)
	if t == "" {
		return ""
	}
	if t == "*" {
		return "destructive wildcard delete"
	}

	collapsed := collapseSlashes(t)
	if collapsed == "/" || collapsed == "/*" || collapsed == "/." {
		return "destructive root delete"
	}

	for _, homePrefix := range []string{"~", "$HOME", "${HOME}"} {
		if collapsed == homePrefix || collapsed == homePrefix+"/" || collapsed == homePrefix+"/*" {
			return "destructive home delete"
		}
	}
	return ""
}

func collapseSlashes(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSlash := false
	for i := 0; i < len(s); i++ {
		if s[i] == '/' {
			if prevSlash {
				continue
			}
			prevSlash = true
		} else {
			prevSlash = false
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isShellInterpreter(cmd string) bool {
	switch cmd {
	case "sh", "bash", "zsh", "dash", "ksh":
		return true
	default:
		return false
	}
}

func extractShellInlineScript(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return "", false
		}
		if arg == "-c" {
			if i+1 < len(args) {
				return args[i+1], true
			}
			return "", false
		}
		if len(arg) > 2 && arg[0] == '-' && arg[1] != '-' && strings.ContainsRune(arg[1:], 'c') {
			if i+1 < len(args) {
				return args[i+1], true
			}
			return "", false
		}
		if !strings.HasPrefix(arg, "-") {
			return "", false
		}
	}
	return "", false
}

// splitShellSegments splits a shell command line by unquoted control operators
// (;, &&, ||, |, |&, \n, and background &) while preserving single/double-quoted text
// and backslash escapes.
func splitShellSegments(cmd string) []shellSegment {
	var segments []shellSegment
	var curTokens []string
	var buf strings.Builder
	inToken := false
	inSingle := false
	inDouble := false
	arrayParenDepth := 0
	afterPipe := false

	flushToken := func() {
		if inToken {
			curTokens = append(curTokens, buf.String())
			buf.Reset()
			inToken = false
		}
	}
	flushSegment := func(nextAfterPipe bool) {
		flushToken()
		if len(curTokens) > 0 {
			segments = append(segments, shellSegment{
				afterPipe: afterPipe,
				tokens:    curTokens,
			})
			curTokens = nil
		}
		afterPipe = nextAfterPipe
	}

	n := len(cmd)
	for i := 0; i < n; i++ {
		c := cmd[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				buf.WriteByte(c)
			}
			continue
		}
		if inDouble {
			if c == '\\' && i+1 < n {
				next := cmd[i+1]
				if next == '\n' {
					i++
					continue
				}
				if next == '"' || next == '\\' || next == '$' || next == '`' {
					buf.WriteByte(next)
					i++
					continue
				}
			}
			if c == '"' {
				inDouble = false
			} else {
				buf.WriteByte(c)
			}
			continue
		}

		switch c {
		case '\\':
			if i+1 < n {
				if cmd[i+1] == '\n' {
					i++
					continue
				}
				if cmd[i+1] == '\r' && i+2 < n && cmd[i+2] == '\n' {
					i += 2
					continue
				}
				inToken = true
				buf.WriteByte(cmd[i+1])
				i++
			}
		case '\'':
			inSingle = true
			inToken = true
		case '"':
			inDouble = true
			inToken = true
		case ' ', '\t', '\r':
			if arrayParenDepth > 0 {
				buf.WriteByte(c)
			} else {
				flushToken()
			}
		case '#':
			if !inToken {
				for i+1 < n && cmd[i+1] != '\n' {
					i++
				}
			} else {
				buf.WriteByte(c)
			}
		case ';', '\n':
			if arrayParenDepth > 0 && c == '\n' {
				buf.WriteByte(c)
			} else {
				arrayParenDepth = 0
				flushSegment(false)
			}
		case '|':
			if i+1 < n && cmd[i+1] == '|' {
				flushSegment(false)
				i++
			} else if i+1 < n && cmd[i+1] == '&' {
				flushSegment(true)
				i++
			} else {
				flushSegment(true)
			}
		case '&':
			if i+1 < n && cmd[i+1] == '&' {
				flushSegment(false)
				i++
			} else if (inToken && strings.HasSuffix(buf.String(), ">")) || (i+1 < n && cmd[i+1] == '>') {
				inToken = true
				buf.WriteByte(c)
			} else {
				flushSegment(false)
			}
		case '(':
			if !inToken {
				continue
			}
			if arrayParenDepth > 0 {
				arrayParenDepth++
			} else if strings.HasSuffix(buf.String(), "=") && isEnvAssignment(buf.String()) {
				arrayParenDepth = 1
			}
			buf.WriteByte(c)
		case ')':
			if arrayParenDepth > 0 {
				arrayParenDepth--
				buf.WriteByte(c)
				continue
			}
			if !inToken {
				flushSegment(false)
				continue
			}
			if !strings.ContainsRune(buf.String(), '(') {
				flushSegment(false)
				continue
			}
			buf.WriteByte(c)
		default:
			inToken = true
			buf.WriteByte(c)
		}
	}
	flushSegment(false)
	return segments
}

// unwrapCommand strips leading VAR=val assignments, wrapper commands (env, sudo, command),
// and directory path prefixes to extract the lowercase executable basename and its arguments.
func unwrapCommand(tokens []string) (string, []string) {
	i := 0
	for i < len(tokens) {
		tok := tokens[i]
		if isEnvAssignment(tok) {
			i++
			continue
		}

		base := strings.ToLower(shellPathBase(tok))
		switch base {
		case "env":
			i = skipEnvFlags(tokens, i+1)
			continue
		case "sudo":
			i = skipSudoFlags(tokens, i+1)
			continue
		case "command":
			next, isQuery := skipCommandFlags(tokens, i+1)
			if isQuery {
				return "command", tokens[i+1:]
			}
			i = next
			continue
		}

		return base, tokens[i+1:]
	}
	return "", nil
}

func isEnvAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := tok[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func shellPathBase(tok string) string {
	if idx := strings.LastIndexByte(tok, '/'); idx >= 0 && idx+1 < len(tok) {
		return tok[idx+1:]
	}
	return tok
}

func skipEnvFlags(tokens []string, i int) int {
	for i < len(tokens) {
		tok := tokens[i]
		if tok == "--" {
			return i + 1
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			return i
		}
		if tok == "-u" || tok == "-C" || tok == "--unset" || tok == "--chdir" {
			i += 2
			continue
		}
		i++
	}
	return i
}

func skipSudoFlags(tokens []string, i int) int {
	for i < len(tokens) {
		tok := tokens[i]
		if tok == "--" {
			return i + 1
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			return i
		}
		switch tok {
		case "-u", "-g", "-C", "-D", "-h", "-p", "-r", "-t", "-T", "-U", "--user", "--group", "--chdir", "--prompt":
			i += 2
		default:
			i++
		}
	}
	return i
}

func skipCommandFlags(tokens []string, i int) (int, bool) {
	for i < len(tokens) {
		tok := tokens[i]
		if tok == "--" {
			return i + 1, false
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			return i, false
		}
		if strings.ContainsAny(tok[1:], "vV") {
			return i, true
		}
		i++
	}
	return i, false
}
