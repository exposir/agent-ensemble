// [INPUT]: 依赖标准库 sync、time 与 Config 限流配置项
// [OUTPUT]: 提供 aimdLimiter 错峰冷启动与 429 AIMD 自适应并发/指数退避状态机
// [POS]: internal/daemon 的流控与拥塞保护组件，防止高并发派生惊群打爆网关并在 429 时驱动原热会话退避续跑
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package daemon

import (
	"sync"
	"time"
)

const (
	defaultBurstLimit                = 4
	defaultLaunchSpacing             = 600 * time.Millisecond
	defaultRateLimitBaseBackoff      = 2 * time.Second
	defaultRateLimitMaxBackoff       = 60 * time.Second
	defaultRateLimitShrinkDebounce   = 1 * time.Second
	defaultRateLimitRecoveryInterval = 90 * time.Second
	defaultMaxRateLimitRetries       = 5
)

type aimdLimiter struct {
	mu               sync.Mutex
	maxGlobal        int
	effectiveLimit   int
	burstLimit       int
	launchSpacing    time.Duration
	baseBackoff      time.Duration
	maxBackoff       time.Duration
	recoveryInterval time.Duration
	maxRetries       int

	burstTokensUsed  int
	lastLaunchAt     time.Time
	nextLaunchAt     time.Time
	lastRateLimitAt  time.Time
	lastShrinkAt     time.Time
	lastRecoveryAt   time.Time
	coolingUntilByID map[string]time.Time
	retriesByID      map[string]int
}

func newAIMDLimiter(cfg Config) *aimdLimiter {
	maxG := cfg.MaxGlobal
	if maxG <= 0 {
		maxG = 24
	}
	burst := cfg.BurstLimit
	if burst <= 0 {
		burst = defaultBurstLimit
	}
	spacing := cfg.LaunchSpacing
	if spacing == 0 {
		spacing = defaultLaunchSpacing
	} else if spacing < 0 {
		spacing = 0
	}
	base := cfg.RateLimitBaseBackoff
	if base <= 0 {
		base = defaultRateLimitBaseBackoff
	}
	rec := cfg.RateLimitRecoveryInterval
	if rec <= 0 {
		rec = defaultRateLimitRecoveryInterval
	}
	maxRet := cfg.MaxRateLimitRetries
	if maxRet <= 0 {
		maxRet = defaultMaxRateLimitRetries
	}
	return &aimdLimiter{
		maxGlobal:        maxG,
		effectiveLimit:   maxG,
		burstLimit:       burst,
		launchSpacing:    spacing,
		baseBackoff:      base,
		maxBackoff:       max(base, defaultRateLimitMaxBackoff),
		recoveryInterval: rec,
		maxRetries:       maxRet,
		coolingUntilByID: make(map[string]time.Time),
		retriesByID:      make(map[string]int),
	}
}

// EffectiveLimit returns the current AIMD-adjusted concurrency ceiling (recovering +1 after quiet intervals).
func (l *aimdLimiter) EffectiveLimit(now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.maybeRecoverLocked(now)
	return l.effectiveLimit
}

func (l *aimdLimiter) maybeRecoverLocked(now time.Time) {
	if l.effectiveLimit >= l.maxGlobal || l.lastRateLimitAt.IsZero() {
		return
	}
	anchor := l.lastRateLimitAt
	if l.lastRecoveryAt.After(anchor) {
		anchor = l.lastRecoveryAt
	}
	if now.Sub(anchor) >= l.recoveryInterval {
		l.effectiveLimit = min(l.maxGlobal, l.effectiveLimit+1)
		l.lastRecoveryAt = now
	}
}

// ReserveLaunchDelay computes the pacing delay before launching a newly claimed run:
// the first burstLimit launches in a quiet window start at 0ms; subsequent launches pace at launchSpacing.
func (l *aimdLimiter) ReserveLaunchDelay(now time.Time, activeCount int) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.lastLaunchAt.IsZero() && now.Sub(l.lastLaunchAt) > max(2*time.Second, l.launchSpacing*4) && activeCount == 0 {
		l.burstTokensUsed = 0
	}
	l.burstTokensUsed++
	l.lastLaunchAt = now

	var target time.Time
	if !l.nextLaunchAt.IsZero() && l.nextLaunchAt.After(now) {
		target = l.nextLaunchAt
	}
	if l.launchSpacing > 0 && l.burstTokensUsed > l.burstLimit {
		base := now
		if !target.IsZero() && target.After(base) {
			base = target
		}
		target = base.Add(l.launchSpacing)
	}
	if target.After(now) {
		l.nextLaunchAt = target
		return target.Sub(now)
	}
	return 0
}

// CoolingRunIDs returns run IDs currently waiting out a 429 exponential backoff window.
func (l *aimdLimiter) CoolingRunIDs(now time.Time) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.coolingUntilByID) == 0 {
		return nil
	}
	var out []string
	for id, until := range l.coolingUntilByID {
		if until.After(now) {
			out = append(out, id)
		} else {
			delete(l.coolingUntilByID, id)
		}
	}
	return out
}

// OnRateLimit records a 429 event for runID, shrinks effective concurrency (AIMD decrease),
// and returns (shouldRetry, attemptNumber, backoffDuration, newEffectiveLimit).
func (l *aimdLimiter) OnRateLimit(now time.Time, runID string, currentActive int) (bool, int, time.Duration, int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	attempt := l.retriesByID[runID] + 1
	if attempt > l.maxRetries {
		delete(l.coolingUntilByID, runID)
		return false, attempt, 0, l.effectiveLimit
	}
	l.retriesByID[runID] = attempt
	l.lastRateLimitAt = now

	if l.lastShrinkAt.IsZero() || now.Sub(l.lastShrinkAt) >= min(defaultRateLimitShrinkDebounce, l.baseBackoff) {
		observed := l.effectiveLimit
		if currentActive > 0 && currentActive < observed {
			observed = currentActive
		}
		l.effectiveLimit = max(1, observed-1)
		l.lastShrinkAt = now
	}

	delay := l.baseBackoff
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= l.maxBackoff {
			delay = l.maxBackoff
			break
		}
	}
	until := now.Add(delay)
	l.coolingUntilByID[runID] = until
	if until.After(l.nextLaunchAt) {
		l.nextLaunchAt = until
	}
	return true, attempt, delay, l.effectiveLimit
}

// ClearRun resets retry & cooldown state once a run turn succeeds or terminates.
func (l *aimdLimiter) ClearRun(runID string) {
	l.mu.Lock()
	delete(l.coolingUntilByID, runID)
	delete(l.retriesByID, runID)
	l.mu.Unlock()
}
