package guard

import (
	"fmt"
	"path/filepath"
	"strings"
)

// DefaultProtectedPaths are verified out-of-band by the host after every run.
// Agents operate freely inside their sandbox, but tampering with these paths fails the boundary gate.
var DefaultProtectedPaths = []string{
	".ensemble",
	".git/hooks",
	".git/config",
	".env",
	".env.local",
	"secrets/",
}

// StrippedEnvKeys are external-write / cloud / git-push credentials stripped from autonomous worker environments.
// If an agent needs an action requiring these credentials, it must request it through `ensemble approve --exec`.
var StrippedEnvKeys = []string{
	"GITHUB_TOKEN",
	"GH_TOKEN",
	"GITLAB_TOKEN",
	"AWS_ACCESS_KEY_ID",
	"AWS_SECRET_ACCESS_KEY",
	"AWS_SESSION_TOKEN",
	"CLOUDFLARE_API_TOKEN",
	"NPM_TOKEN",
	"PYPI_API_TOKEN",
}

// Policy enforces hard outer walls (depth, budget, protected paths, credential stripping)
// without prescribing how a model solves tasks inside those walls.
type Policy struct {
	HomeDir        string
	ProtectedPaths []string
	MaxDepth       int
	MaxBudgetUSD   float64
}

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

func (p Policy) CheckBudget(usedUSD float64) error {
	if p.MaxBudgetUSD > 0 && usedUSD >= p.MaxBudgetUSD {
		return fmt.Errorf("budget ceiling reached: $%.4f >= max $%.4f", usedUSD, p.MaxBudgetUSD)
	}
	return nil
}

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

// FilterWorkerEnv removes sensitive external-write credentials from baseEnv and injects
// the runtime lever coordinates so the live agent can call `ensemble` mid-flight.
func FilterWorkerEnv(baseEnv []string, extra map[string]string) []string {
	blocked := make(map[string]struct{}, len(StrippedEnvKeys))
	for _, k := range StrippedEnvKeys {
		blocked[k] = struct{}{}
	}
	var out []string
	for _, kv := range baseEnv {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, drop := blocked[k]; drop {
			continue
		}
		if _, override := extra[k]; override {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range extra {
		out = append(out, k+"="+v)
	}
	return out
}
