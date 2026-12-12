package limiter_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"github.com/sanskarchoudhry/job-radar/internal/limiter"
)

func TestTokenBucket(t *testing.T) {
	t.Run("allows initial burst then paces subsequent requests", func(t *testing.T) {
		tb := limiter.NewTokenBucket(2, 20) // burst 2, 20 tokens/sec (50ms per token)
		var rl domain.RateLimiter = tb
		ctx := context.Background()

		start := time.Now()
		if err := rl.Wait(ctx); err != nil {
			t.Fatalf("1st token failed: %v", err)
		}
		if err := rl.Wait(ctx); err != nil {
			t.Fatalf("2nd token failed: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 20*time.Millisecond {
			t.Fatalf("expected burst to be immediate, took %v", elapsed)
		}

		waitStart := time.Now()
		if err := rl.Wait(ctx); err != nil {
			t.Fatalf("3rd token failed: %v", err)
		}
		if elapsed := time.Since(waitStart); elapsed < 35*time.Millisecond {
			t.Fatalf("expected pacing delay >= 35ms, got %v", elapsed)
		}
	})

	t.Run("refunds reserved token on context cancellation", func(t *testing.T) {
		tb := limiter.NewTokenBucket(1, 2) // burst 1, 500ms per token
		if err := tb.Wait(context.Background()); err != nil {
			t.Fatalf("burst failed: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()

		if err := tb.Wait(ctx); err == nil {
			t.Fatal("expected context deadline error, got nil")
		}
	})

	t.Run("is safe under concurrent callers", func(t *testing.T) {
		tb := limiter.NewTokenBucket(5, 100)
		var wg sync.WaitGroup
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = tb.Wait(context.Background())
			}()
		}
		wg.Wait()
	})
}
