package limiter

import (
	"context"
	"sync"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

type TokenBucket struct {
	mu         sync.Mutex
	tokens     float64
	maxTokens  float64
	refillRate float64 // tokens per second
	lastRefill time.Time
}

var _ domain.RateLimiter = (*TokenBucket)(nil)

func NewTokenBucket(maxTokens float64, refillPerSec float64) *TokenBucket {
	return &TokenBucket{
		tokens:     maxTokens,
		maxTokens:  maxTokens,
		refillRate: refillPerSec,
		lastRefill: time.Now(),
	}
}

func (tb *TokenBucket) Wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	tb.mu.Lock()
	now := time.Now()
	elapsed := now.Sub(tb.lastRefill).Seconds()
	if elapsed > 0 {
		tb.tokens = min(tb.maxTokens, tb.tokens+elapsed*tb.refillRate)
		tb.lastRefill = now
	}

	if tb.tokens >= 1.0 {
		tb.tokens -= 1.0
		tb.mu.Unlock()
		return nil
	}

	deficit := 1.0 - tb.tokens
	tb.tokens -= 1.0 // Reserve slot for this caller to prevent thundering herd
	waitDur := time.Duration((deficit / tb.refillRate) * float64(time.Second))
	tb.mu.Unlock()

	timer := time.NewTimer(waitDur)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		tb.mu.Lock()
		tb.tokens = min(tb.maxTokens, tb.tokens+1.0)
		tb.mu.Unlock()
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
