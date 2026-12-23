package guard

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// DefaultProtectedPaths are never writable by autonomous workers.
var DefaultProtectedPaths = []string{
	".ensemble",
	".git/hooks",
	".git/config",
	".env",
	".env.local",
	"secrets/",
}

// HighRiskPattern matches shell commands or intents that require human approval.
type HighRiskPattern struct {
	Category string
	Label    string
	Re       *regexp.Regexp
}

var HighRiskPatterns = []HighRiskPattern{
	{Category: "external_write", Label: "git push", Re: regexp.MustCompile(`(?i)\bgit\s+push\b`)},
	{Category: "destructive_op", Label: "git reset --hard", Re: regexp.MustCompile(`(?i)\bgit\s+reset\s+--hard\b`)},
	{Category: "destructive_op", Label: "recursive force delete", Re: regexp.MustCompile(`(?i)\brm\s+-[a-z]*r[a-z]*f\b|\brm\s+-[a-z]*f[a-z]*r\b`)},
	{Category: "destructive_op", Label: "SQL drop/truncate", Re: regexp.MustCompile(`(?i)\b(drop\s+table|drop\s+database|truncate\s+table)\b`)},
	{Category: "external_write", Label: "production deploy", Re: regexp.MustCompile(`(?i)\b(kubectl\s+apply|helm\s+upgrade|terraform\s+apply|gh\s+pr\s+merge)\b`)},
	{Category: "security_bypass", Label: "chmod 777 or sudo", Re: regexp.MustCompile(`(?i)\b(sudo\s+|chmod\s+777)\b`)},
}

// Policy enforces out-of-band circuit breakers outside any agent's writable boundary.
type Policy struct {
	HomeDir        string
	ProtectedPaths []string
	MaxDepth       int
	MaxBudgetUSD   float64
}

// CheckDepth verifies spawning/delegation stays within the bounded recursion limit.
func (p Policy) CheckDepth(nextDepth int) error {
	limit := p.MaxDepth
	if limit <= 0 {
		limit = 2
	}
	if nextDepth > limit {
		return fmt.Errorf("depth limit exceeded: requested depth %d > max_depth %d", nextDepth, limit)
	}
	return nil
}

// CheckBudget verifies cumulative spend has not crossed the project ceiling.
func (p Policy) CheckBudget(usedUSD float64) error {
	if p.MaxBudgetUSD > 0 && usedUSD >= p.MaxBudgetUSD {
		return fmt.Errorf("budget ceiling reached: $%.4f >= max $%.4f", usedUSD, p.MaxBudgetUSD)
	}
	return nil
}

// CheckChangedFiles returns any modified file paths that violate protected path rules.
func (p Policy) CheckChangedFiles(changedFiles []string) []string {
	rules := append([]string{}, DefaultProtectedPaths...)
	rules = append(rules, p.ProtectedPaths...)

	var violations []string
	for _, f := range changedFiles {
		clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(f)))
		if clean == "" || clean == "." {
			continue
		}
		if p.HomeDir != "" && strings.HasPrefix(clean, filepath.ToSlash(filepath.Clean(p.HomeDir))) {
			violations = append(violations, clean)
			continue
		}
		for _, r := range rules {
			rc := filepath.ToSlash(strings.TrimSpace(r))
			if rc == "" {
				continue
			}
			if strings.HasSuffix(rc, "/") {
				if strings.HasPrefix(clean, rc) || strings.Contains(clean, "/"+rc) {
					violations = append(violations, clean)
					break
				}
			} else if clean == rc || strings.HasPrefix(clean, rc+"/") || strings.HasSuffix(clean, "/"+rc) {
				violations = append(violations, clean)
				break
			}
		}
	}
	return violations
}

// DetectHighRisk scans text/commands for actions requiring human approval.
func DetectHighRisk(text string) (category, label string, hit bool) {
	for _, pat := range HighRiskPatterns {
		if pat.Re.MatchString(text) {
			return pat.Category, pat.Label, true
		}
	}
	return "", "", false
}
