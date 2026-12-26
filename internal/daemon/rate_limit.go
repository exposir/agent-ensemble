// [INPUT]: 依赖标准库 time、pkg/peercore/ratelimit 与 Config 限流配置项
// [OUTPUT]: 提供 aimdLimiter 适配器，委托 pkg/peercore/ratelimit 驱动错峰冷启动与 429 AIMD 自适应并发/指数退避状态机
// [POS]: internal/daemon 的流控与拥塞保护组件，与 agent-peer 共用同一套 peercore/ratelimit 内核
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package daemon

import (
	"time"

	"github.com/exposir/agent-peer/pkg/peercore/ratelimit"
)

type aimdLimiter struct {
	inner *ratelimit.Limiter
}

func newAIMDLimiter(cfg Config) *aimdLimiter {
	return &aimdLimiter{
		inner: ratelimit.New(ratelimit.Config{
			MaxGlobal:        cfg.MaxGlobal,
			BurstLimit:       cfg.BurstLimit,
			LaunchSpacing:    cfg.LaunchSpacing,
			BaseBackoff:      cfg.RateLimitBaseBackoff,
			RecoveryInterval: cfg.RateLimitRecoveryInterval,
			MaxRetries:       cfg.MaxRateLimitRetries,
		}),
	}
}

func (l *aimdLimiter) EffectiveLimit(now time.Time) int {
	return l.inner.EffectiveLimit(now)
}

func (l *aimdLimiter) ReserveLaunchDelay(now time.Time, activeCount int) time.Duration {
	return l.inner.ReserveLaunchDelay(now, activeCount)
}

func (l *aimdLimiter) CoolingRunIDs(now time.Time) []string {
	return l.inner.CoolingIDs(now)
}

func (l *aimdLimiter) OnRateLimit(now time.Time, runID string, currentActive int) (bool, int, time.Duration, int) {
	return l.inner.OnRateLimit(now, runID, currentActive)
}

func (l *aimdLimiter) ClearRun(runID string) {
	l.inner.Clear(runID)
}
