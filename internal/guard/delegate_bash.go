// [INPUT]: 依赖标准库 regexp 与 strings，实现 Delegate Mode 纯 Go shell 词法与命令白名单校验
// [OUTPUT]: 提供 validateDelegateBash、approve --exec/--dir 参数校验器与 ensemble 管道提取器参数校验器
// [POS]: internal/guard 的 Delegate Mode Bash 解析层，仅放行纯 ensemble 编排命令（含组长/入口 approve 宿主外发审批）与无文件参数的安全 stdout 提取管道；Swarm Gateway 白名单在同包 swarm_bash.go
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package guard

import (
	"regexp"
	"strings"
)

type delegateShellToken struct {
	value    string
	op       string
	hasSubst bool
}

type delegateHeredoc struct {
	delimiter string
	stripTabs bool
}

func validateDelegateBash(command string, depth int) bool {
	return validateBashWithPolicy(command, depth, validateDelegateBash, validateDelegateShellTokens, true)
}

func validateBashWithPolicy(
	command string,
	depth int,
	validateSubst func(string, int) bool,
	validateTokens func([]delegateShellToken) bool,
	allowHeredoc bool,
) bool {
	if depth > 8 {
		return false
	}
	if strings.TrimSpace(command) == "" {
		return false
	}
	lines := strings.Split(strings.ReplaceAll(command, "\r\n", "\n"), "\n")
	var pending []delegateHeredoc
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if len(pending) > 0 {
			cmp := line
			if pending[0].stripTabs {
				cmp = strings.TrimLeft(cmp, "\t")
			}
			if cmp == pending[0].delimiter {
				pending = pending[1:]
			}
			continue
		}
		for (hasDelegateLineContinuation(line) || hasUnclosedDelegateQuote(line)) && i+1 < len(lines) {
			if hasUnclosedDelegateQuote(line) {
				line = line + "\n" + lines[i+1]
			} else {
				line = line[:len(line)-1] + lines[i+1]
			}
			i++
		}
		tokens, heredocs, ok := tokenizeDelegateShellLine(line, depth, validateSubst)
		if !ok {
			return false
		}
		if !allowHeredoc && len(heredocs) > 0 {
			return false
		}
		pending = append(pending, heredocs...)
		if !validateTokens(tokens) {
			return false
		}
	}
	return len(pending) == 0
}

func hasUnclosedDelegateQuote(s string) bool {
	inSingle := false
	inDouble := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		switch c {
		case '\\':
			if i+1 < len(s) {
				i++
			}
		case '#':
			if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' || s[i-1] == '\n' {
				for i < len(s) && s[i] != '\n' {
					i++
				}
			}
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		}
	}
	return inSingle || inDouble
}

func hasDelegateLineContinuation(line string) bool {
	count := 0
	for i := len(line) - 1; i >= 0 && line[i] == '\\'; i-- {
		count++
	}
	return count%2 == 1
}

func tokenizeDelegateShellLine(line string, depth int, validateSubst func(string, int) bool) ([]delegateShellToken, []delegateHeredoc, bool) {
	var tokens []delegateShellToken
	var heredocs []delegateHeredoc
	n := len(line)
	i := 0
	for {
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i >= n || line[i] == '#' {
			break
		}
		switch {
		case line[i] == ';':
			tokens = append(tokens, delegateShellToken{op: ";"})
			i++
			continue
		case line[i] == '&':
			if i+1 < n && line[i+1] == '&' {
				tokens = append(tokens, delegateShellToken{op: "&&"})
				i += 2
				continue
			}
			return nil, nil, false
		case line[i] == '|':
			if i+1 < n && line[i+1] == '|' {
				tokens = append(tokens, delegateShellToken{op: "||"})
				i += 2
				continue
			}
			if i+1 < n && line[i+1] == '&' {
				return nil, nil, false
			}
			tokens = append(tokens, delegateShellToken{op: "|"})
			i++
			continue
		case strings.HasPrefix(line[i:], "<<"):
			if strings.HasPrefix(line[i:], "<<<") {
				return nil, nil, false
			}
			i += 2
			stripTabs := false
			if i < n && line[i] == '-' {
				stripTabs = true
				i++
			}
			for i < n && (line[i] == ' ' || line[i] == '\t') {
				i++
			}
			delim, next, ok := parseDelegateHeredocDelimiter(line, i)
			if !ok {
				return nil, nil, false
			}
			i = next
			heredocs = append(heredocs, delegateHeredoc{delimiter: delim, stripTabs: stripTabs})
			continue
		case line[i] == '<' || line[i] == '>':
			return nil, nil, false
		}

		start := i
		var b strings.Builder
		hasSubst := false
		for i < n {
			c := line[i]
			if c == ' ' || c == '\t' || c == ';' || c == '&' || c == '|' || c == '<' || c == '>' {
				break
			}
			switch c {
			case '\\':
				if i+1 >= n {
					return nil, nil, false
				}
				b.WriteByte(line[i+1])
				i += 2
			case '\'':
				i++
				closed := false
				for i < n {
					if line[i] == '\'' {
						i++
						closed = true
						break
					}
					b.WriteByte(line[i])
					i++
				}
				if !closed {
					return nil, nil, false
				}
			case '"':
				i++
				closed := false
				for i < n {
					ch := line[i]
					if ch == '"' {
						i++
						closed = true
						break
					}
					if ch == '\\' && i+1 < n {
						next := line[i+1]
						if next == '$' || next == '`' || next == '"' || next == '\\' {
							b.WriteByte(next)
							i += 2
							continue
						}
						b.WriteByte('\\')
						i++
						continue
					}
					if ch == '`' {
						return nil, nil, false
					}
					if ch == '$' && i+1 < n && line[i+1] == '(' {
						if i+2 < n && line[i+2] == '(' {
							return nil, nil, false
						}
						inner, next, ok := extractDelegateCommandSub(line, i+2)
						if !ok || !validateSubst(inner, depth+1) {
							return nil, nil, false
						}
						hasSubst = true
						b.WriteString(line[i:next])
						i = next
						continue
					}
					b.WriteByte(ch)
					i++
				}
				if !closed {
					return nil, nil, false
				}
			case '`':
				return nil, nil, false
			case '$':
				if i+1 < n && line[i+1] == '(' {
					if i+2 < n && line[i+2] == '(' {
						return nil, nil, false
					}
					inner, next, ok := extractDelegateCommandSub(line, i+2)
					if !ok || !validateSubst(inner, depth+1) {
						return nil, nil, false
					}
					hasSubst = true
					b.WriteString(line[i:next])
					i = next
					continue
				}
				b.WriteByte(c)
				i++
			default:
				b.WriteByte(c)
				i++
			}
		}
		if i == start {
			return nil, nil, false
		}
		tokens = append(tokens, delegateShellToken{value: b.String(), hasSubst: hasSubst})
	}
	return tokens, heredocs, true
}

func parseDelegateHeredocDelimiter(line string, i int) (string, int, bool) {
	n := len(line)
	if i >= n {
		return "", i, false
	}
	var b strings.Builder
	switch line[i] {
	case '\'':
		i++
		for i < n && line[i] != '\'' {
			b.WriteByte(line[i])
			i++
		}
		if i >= n {
			return "", i, false
		}
		i++
	case '"':
		i++
		for i < n && line[i] != '"' {
			if line[i] == '\\' && i+1 < n {
				b.WriteByte(line[i+1])
				i += 2
				continue
			}
			b.WriteByte(line[i])
			i++
		}
		if i >= n {
			return "", i, false
		}
		i++
	default:
		for i < n {
			c := line[i]
			if c == ' ' || c == '\t' || c == ';' || c == '&' || c == '|' || c == '<' || c == '>' {
				break
			}
			if c == '\\' && i+1 < n {
				b.WriteByte(line[i+1])
				i += 2
				continue
			}
			b.WriteByte(c)
			i++
		}
	}
	if b.Len() == 0 {
		return "", i, false
	}
	return b.String(), i, true
}

func extractDelegateCommandSub(s string, start int) (string, int, bool) {
	depth := 1
	i := start
	for i < len(s) {
		switch s[i] {
		case '\\':
			if i+1 >= len(s) {
				return "", 0, false
			}
			i += 2
		case '\'':
			i++
			for i < len(s) && s[i] != '\'' {
				i++
			}
			if i >= len(s) {
				return "", 0, false
			}
			i++
		case '"':
			i++
			for i < len(s) && s[i] != '"' {
				if s[i] == '\\' {
					if i+1 >= len(s) {
						return "", 0, false
					}
					i += 2
					continue
				}
				i++
			}
			if i >= len(s) {
				return "", 0, false
			}
			i++
		case '(':
			depth++
			i++
		case ')':
			depth--
			if depth == 0 {
				return s[start:i], i + 1, true
			}
			i++
		default:
			i++
		}
	}
	return "", 0, false
}

var delegateAssignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

var blockedDelegateVars = map[string]bool{
	"PATH": true, "IFS": true, "BASH_ENV": true, "ENV": true, "CDPATH": true,
	"SHELLOPTS": true, "BASHOPTS": true, "LD_PRELOAD": true, "LD_LIBRARY_PATH": true,
	"DYLD_INSERT_LIBRARIES": true, "DYLD_LIBRARY_PATH": true, "DYLD_FRAMEWORK_PATH": true,
	"NODE_OPTIONS": true, "PYTHONSTARTUP": true, "PERL5OPT": true, "RUBYOPT": true, "ZDOTDIR": true,
}

func delegateAssignmentAllowed(tok delegateShellToken) bool {
	eq := strings.IndexByte(tok.value, '=')
	if eq <= 0 {
		return false
	}
	name := tok.value[:eq]
	if !delegateAssignRe.MatchString(tok.value) {
		return false
	}
	return !blockedDelegateVars[name]
}

func validateDelegateShellTokens(tokens []delegateShellToken) bool {
	return validateShellTokensWith(tokens, validateDelegateSegment)
}

func validateShellTokensWith(tokens []delegateShellToken, validateSegment func([]delegateShellToken, int) bool) bool {
	if len(tokens) == 0 {
		return true
	}
	segments := make([][]delegateShellToken, 0, 4)
	ops := make([]string, 0, 4)
	var cur []delegateShellToken
	for _, tok := range tokens {
		if tok.op != "" {
			segments = append(segments, cur)
			ops = append(ops, tok.op)
			cur = nil
			continue
		}
		cur = append(cur, tok)
	}
	segments = append(segments, cur)
	pipeStage := 0
	for idx, seg := range segments {
		if len(seg) == 0 {
			trailingSemicolon := idx == len(segments)-1 && idx > 0 && ops[idx-1] == ";"
			blankLine := idx == 0 && len(segments) == 1
			if !trailingSemicolon && !blankLine {
				return false
			}
		} else if !validateSegment(seg, pipeStage) {
			return false
		}
		if idx < len(ops) {
			if ops[idx] == "|" {
				pipeStage++
			} else {
				pipeStage = 0
			}
		}
	}
	return true
}

func validatePipeFilterSegment(seg []delegateShellToken) bool {
	if seg[0].hasSubst {
		return false
	}
	switch seg[0].value {
	case "awk":
		return validateDelegateAwkArgs(seg[1:])
	case "cut":
		return validateDelegateCutArgs(seg[1:])
	case "head":
		return validateDelegateHeadTailArgs(seg[1:], false)
	case "tail":
		return validateDelegateHeadTailArgs(seg[1:], true)
	case "tr":
		return validateDelegateTrArgs(seg[1:])
	default:
		return false
	}
}

func validateDelegateSegment(seg []delegateShellToken, pipeStage int) bool {
	if pipeStage > 0 {
		return validatePipeFilterSegment(seg)
	}
	i := 0
	assignCount := 0
	for i < len(seg) && delegateAssignRe.MatchString(seg[i].value) {
		if !delegateAssignmentAllowed(seg[i]) {
			return false
		}
		assignCount++
		i++
	}
	if i == len(seg) {
		return assignCount > 0
	}
	if assignCount > 0 {
		return false
	}
	cmd := seg[i]
	if cmd.hasSubst || cmd.value != "ensemble" {
		return false
	}
	return validateDelegateEnsembleArgs(seg[i+1:])
}

func validateDelegateEnsembleArgs(args []delegateShellToken) bool {
	sub := ""
	subIdx := -1
	for i := 0; i < len(args); i++ {
		v := args[i].value
		if v == "--home" {
			i++
			continue
		}
		if strings.HasPrefix(v, "-") && v != "-" {
			continue
		}
		sub = v
		subIdx = i
		break
	}
	for _, a := range args {
		v := a.value
		if v == "--verify" || v == "-verify" ||
			strings.HasPrefix(v, "--verify=") || strings.HasPrefix(v, "-verify=") {
			return false
		}
	}
	if sub == "approve" && subIdx >= 0 {
		return validateDelegateApproveArgs(args[subIdx+1:])
	}
	return true
}

// validateDelegateApproveArgs allows Team Lead / Swarm Gateway `ensemble approve --exec/--dir`
// host-exec cards while requiring non-empty values and banning command substitution.
func validateDelegateApproveArgs(args []delegateShellToken) bool {
	for i := 0; i < len(args); i++ {
		a, v := args[i], args[i].value
		needsValue := v == "--exec" || v == "-exec" || v == "--dir" || v == "-dir"
		eqPrefix := strings.HasPrefix(v, "--exec=") || strings.HasPrefix(v, "-exec=") || strings.HasPrefix(v, "--dir=") || strings.HasPrefix(v, "-dir=")
		if !needsValue && !eqPrefix {
			continue
		}
		if a.hasSubst {
			return false
		}
		if eqPrefix {
			if strings.TrimSpace(v[strings.IndexByte(v, '=')+1:]) == "" {
				return false
			}
			continue
		}
		if i+1 >= len(args) || args[i+1].hasSubst || strings.TrimSpace(args[i+1].value) == "" {
			return false
		}
		i++
	}
	return true
}

func validateDelegateTrArgs(args []delegateShellToken) bool {
	positional := 0
	for _, a := range args {
		if a.hasSubst {
			return false
		}
		if strings.HasPrefix(a.value, "-") && a.value != "-" {
			continue
		}
		positional++
		if positional > 2 {
			return false
		}
	}
	return true
}

func validateDelegateCutArgs(args []delegateShellToken) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.hasSubst {
			return false
		}
		v := a.value
		if !strings.HasPrefix(v, "-") || v == "-" {
			return false
		}
		switch v {
		case "-b", "-c", "-d", "-f", "--bytes", "--characters", "--delimiter", "--fields", "--output-delimiter":
			if i+1 >= len(args) || args[i+1].hasSubst {
				return false
			}
			i++
			continue
		case "-s", "-n", "--complement", "--only-delimited":
			continue
		}
		if strings.HasPrefix(v, "--bytes=") || strings.HasPrefix(v, "--characters=") ||
			strings.HasPrefix(v, "--delimiter=") || strings.HasPrefix(v, "--fields=") ||
			strings.HasPrefix(v, "--output-delimiter=") {
			continue
		}
		if len(v) > 2 && v[0] == '-' && v[1] != '-' {
			ok := true
			j := 1
			for j < len(v) {
				switch v[j] {
				case 's', 'n':
					j++
				case 'b', 'c', 'd', 'f':
					if j == len(v)-1 {
						if i+1 >= len(args) || args[i+1].hasSubst {
							ok = false
						} else {
							i++
						}
					}
					j = len(v)
				default:
					ok = false
				}
				if !ok {
					break
				}
			}
			if !ok {
				return false
			}
			continue
		}
		return false
	}
	return true
}

func delegateCountValue(s string) bool {
	if s == "" {
		return false
	}
	if s[0] == '+' || s[0] == '-' {
		s = s[1:]
	}
	return isDelegateDigits(s)
}

func isDelegateDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func validateDelegateHeadTailArgs(args []delegateShellToken, isTail bool) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.hasSubst {
			return false
		}
		v := a.value
		if !strings.HasPrefix(v, "-") || v == "-" {
			return false
		}
		if isTail && (v == "-f" || v == "-F" || v == "--follow" || strings.HasPrefix(v, "--follow=")) {
			return false
		}
		switch v {
		case "-q", "-v", "--quiet", "--silent", "--verbose":
			continue
		case "-n", "-c", "--lines", "--bytes":
			if i+1 >= len(args) || args[i+1].hasSubst || !delegateCountValue(args[i+1].value) {
				return false
			}
			i++
			continue
		}
		if strings.HasPrefix(v, "--lines=") {
			if !delegateCountValue(strings.TrimPrefix(v, "--lines=")) {
				return false
			}
			continue
		}
		if strings.HasPrefix(v, "--bytes=") {
			if !delegateCountValue(strings.TrimPrefix(v, "--bytes=")) {
				return false
			}
			continue
		}
		if (strings.HasPrefix(v, "-n") || strings.HasPrefix(v, "-c")) && len(v) > 2 {
			if !delegateCountValue(v[2:]) {
				return false
			}
			continue
		}
		if delegateCountValue(v) {
			continue
		}
		return false
	}
	return true
}

func delegateAwkProgramSafe(prog string) bool {
	if strings.TrimSpace(prog) == "" {
		return false
	}
	lower := strings.ToLower(prog)
	for _, bad := range []string{"system", "getline", "@load", "|", ">", "<"} {
		if strings.Contains(lower, bad) {
			return false
		}
	}
	return true
}

func delegateAwkVarAssignment(s string) bool {
	eq := strings.IndexByte(s, '=')
	if eq <= 0 {
		return false
	}
	name := s[:eq]
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || (i > 0 && c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func validateDelegateAwkArgs(args []delegateShellToken) bool {
	programs := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.hasSubst {
			return false
		}
		v := a.value
		switch {
		case v == "--":
			if i+2 != len(args) || args[i+1].hasSubst || !delegateAwkProgramSafe(args[i+1].value) {
				return false
			}
			return true
		case v == "-f" || v == "--file" || strings.HasPrefix(v, "--file=") || (strings.HasPrefix(v, "-f") && len(v) > 2):
			return false
		case v == "-F" || v == "--field-separator":
			if i+1 >= len(args) || args[i+1].hasSubst {
				return false
			}
			i++
		case strings.HasPrefix(v, "-F") && len(v) > 2:
		case v == "-v" || v == "--assign":
			if i+1 >= len(args) || args[i+1].hasSubst || !delegateAwkVarAssignment(args[i+1].value) {
				return false
			}
			i++
		case strings.HasPrefix(v, "-v") && len(v) > 2:
			if !delegateAwkVarAssignment(v[2:]) {
				return false
			}
		case strings.HasPrefix(v, "--assign="):
			if !delegateAwkVarAssignment(strings.TrimPrefix(v, "--assign=")) {
				return false
			}
		case strings.HasPrefix(v, "--field-separator="):
		case v == "-e" || v == "--source":
			if i+1 >= len(args) || args[i+1].hasSubst || !delegateAwkProgramSafe(args[i+1].value) {
				return false
			}
			programs++
			i++
		case strings.HasPrefix(v, "--source="):
			if !delegateAwkProgramSafe(strings.TrimPrefix(v, "--source=")) {
				return false
			}
			programs++
		case strings.HasPrefix(v, "-e") && len(v) > 2:
			if !delegateAwkProgramSafe(v[2:]) {
				return false
			}
			programs++
		case strings.HasPrefix(v, "-") && v != "-":
			return false
		default:
			if programs > 0 {
				return false
			}
			if !delegateAwkProgramSafe(v) {
				return false
			}
			programs++
		}
	}
	return programs > 0
}
