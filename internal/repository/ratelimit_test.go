package repository

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

func TestRateLimiterWindow(t *testing.T) {
	mr := miniredis.RunT(t)
	l := NewRateLimiter(redis.New(mr.Addr(), redis.WithIdentity()))
	at := time.Unix(1_790_000_010, 0)
	l.now = func() time.Time { return at }
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if ok, _, err := l.Allow(ctx, "solve", "192.0.2.1", 3, time.Minute); err != nil || !ok {
			t.Fatalf("hit %d: %v %v", i, ok, err)
		}
	}
	ok, retry, _ := l.Allow(ctx, "solve", "192.0.2.1", 3, time.Minute)
	if ok || retry != 30 {
		t.Fatalf("over quota: ok=%v retry=%d", ok, retry)
	}
	if ok, _, _ := l.Allow(ctx, "solve", "192.0.2.2", 3, time.Minute); !ok {
		t.Fatal("other subject limited")
	}
	at = at.Add(time.Minute)
	if ok, _, _ := l.Allow(ctx, "solve", "192.0.2.1", 3, time.Minute); !ok {
		t.Fatal("next window still limited")
	}
}

// Once Redis reports a subject over its limit, later hits in the window are
// answered locally: they still fail with Redis gone, while other subjects
// (which need Redis) surface its error.
func TestRateLimiterShadowsOverLimitSubjects(t *testing.T) {
	mr := miniredis.RunT(t)
	l := NewRateLimiter(redis.New(mr.Addr(), redis.WithIdentity()))
	at := time.Unix(1_790_000_010, 0)
	l.now = func() time.Time { return at }
	ctx := context.Background()

	for i := 0; i < 4; i++ {
		_, _, _ = l.Allow(ctx, "solve", "192.0.2.1", 3, time.Minute)
	}
	if n, _, err := l.Count(ctx, "auth", "192.0.2.1", 2, time.Minute); err != nil || n != 0 {
		t.Fatalf("count: %d %v", n, err)
	}
	_, _, _ = l.Take(ctx, "auth", "192.0.2.1", 2, time.Minute)
	_, _, _ = l.Take(ctx, "auth", "192.0.2.1", 2, time.Minute)
	mr.Close()

	if ok, retry, err := l.Allow(ctx, "solve", "192.0.2.1", 3, time.Minute); ok || err != nil || retry != 30 {
		t.Fatalf("shadowed subject: ok=%v retry=%d err=%v", ok, retry, err)
	}
	if n, _, err := l.Count(ctx, "auth", "192.0.2.1", 2, time.Minute); err != nil || n < 2 {
		t.Fatalf("shadowed count: %d %v", n, err)
	}
	if _, _, err := l.Allow(ctx, "solve", "192.0.2.2", 3, time.Minute); err == nil {
		t.Fatal("unshadowed subject did not reach Redis")
	}
	at = at.Add(time.Minute)
	if _, _, err := l.Allow(ctx, "solve", "192.0.2.1", 3, time.Minute); err == nil {
		t.Fatal("shadow outlived its window")
	}
}

// A subject at the limit but not over it must still go to Redis on Take,
// which is what allows a hit after a window rolls over elsewhere.
func TestRateLimiterShadowNeverRefusesWhatRedisAllows(t *testing.T) {
	mr := miniredis.RunT(t)
	rds := redis.New(mr.Addr(), redis.WithIdentity())
	a, b := NewRateLimiter(rds), NewRateLimiter(rds)
	at := time.Unix(1_790_000_010, 0)
	a.now = func() time.Time { return at }
	b.now = a.now
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if ok, _, err := a.Allow(ctx, "solve", "192.0.2.1", 3, time.Minute); !ok || err != nil {
			t.Fatalf("hit %d: %v %v", i, ok, err)
		}
	}
	// Replica b has seen none of them, but Redis has: b refuses the fourth.
	if ok, _, _ := b.Allow(ctx, "solve", "192.0.2.1", 3, time.Minute); ok {
		t.Fatal("replica b allowed over the shared limit")
	}
	at = at.Add(time.Minute)
	if ok, _, _ := a.Allow(ctx, "solve", "192.0.2.1", 3, time.Minute); !ok {
		t.Fatal("next window refused")
	}
}

func TestRateLimiterSlidingWindowEliminatesBoundaryBurstAndDecaysShadow(t *testing.T) {
	mr := miniredis.RunT(t)
	l := NewRateLimiter(redis.New(mr.Addr(), redis.WithIdentity()))
	// Bucket 0 is [1_799_999_940, 1_800_000_000); t = 1_799_999_999 is its last second (t=59s).
	at := time.Unix(1_799_999_999, 0)
	l.now = func() time.Time { return at }
	ctx := context.Background()

	// Consume all 6 hits in the final second of bucket 0, plus 50 rejected flood hits.
	for i := 0; i < 6; i++ {
		if ok, _, err := l.Allow(ctx, "challenge", "192.0.2.9", 6, time.Minute); err != nil || !ok {
			t.Fatalf("t=59s hit %d: ok=%v err=%v", i, ok, err)
		}
	}
	for i := 0; i < 50; i++ {
		if ok, retry, err := l.Allow(ctx, "challenge", "192.0.2.9", 6, time.Minute); err != nil || ok || retry != 1 {
			t.Fatalf("t=59s flood %d: ok=%v retry=%d err=%v", i, ok, retry, err)
		}
	}

	// 1 second later (t = 1_800_000_000, elapsed=0 of bucket 1): a fixed-window
	// limiter would allow another 6 hits (2x burst = 12 in 1s). Sliding window
	// weights prev=6 by 60/60 = 6 >= 6 and blocks immediately, with retryAfter = 10s!
	at = time.Unix(1_800_000_000, 0)
	if n, retry, err := l.Count(ctx, "challenge", "192.0.2.9", 6, time.Minute); err != nil || n != 6 || retry != 10 {
		t.Fatalf("t=60s unshadowed count: n=%d retry=%d err=%v", n, retry, err)
	}
	if ok, retry, err := l.Allow(ctx, "challenge", "192.0.2.9", 6, time.Minute); err != nil || ok || retry != 10 {
		t.Fatalf("t=60s boundary burst must be blocked with retry=10: ok=%v retry=%d err=%v", ok, retry, err)
	}
	if n, retry, err := l.Count(ctx, "challenge", "192.0.2.9", 6, time.Minute); err != nil || n < 6 || retry != 10 {
		t.Fatalf("t=60s shadowed count: n=%d retry=%d err=%v", n, retry, err)
	}
	// At t=69s (elapsed=9, rem=51): ceil(6 * 51 / 60) = 6 -> still shadowed & refused (retry=1).
	at = time.Unix(1_800_000_009, 0)
	if ok, retry, err := l.Allow(ctx, "challenge", "192.0.2.9", 6, time.Minute); err != nil || ok || retry != 1 {
		t.Fatalf("t=69s should still be blocked (retry=1): ok=%v retry=%d err=%v", ok, retry, err)
	}
	// At t=70s (elapsed=10, rem=50): ceil(6 * 50 / 60) = 5 < 6 -> shadow expires at exact
	// unblock timestamp, and despite the 50 rejected flood hits in bucket 0, 1 hit is now admitted!
	at = time.Unix(1_800_000_010, 0)
	if ok, _, err := l.Allow(ctx, "challenge", "192.0.2.9", 6, time.Minute); err != nil || !ok {
		t.Fatalf("t=70s decayed slot should be admitted: ok=%v err=%v", ok, err)
	}
	// Second hit at t=70s is blocked again until t=80s (retry=10).
	if ok, retry, err := l.Allow(ctx, "challenge", "192.0.2.9", 6, time.Minute); err != nil || ok || retry != 10 {
		t.Fatalf("t=70s second hit should block until t=80s: ok=%v retry=%d err=%v", ok, retry, err)
	}

	// Cross-boundary Refund: Take at t=59s of bucket 1, Refund at t=0s of bucket 2.
	at = time.Unix(1_800_000_059, 0)
	if n, _, err := l.Take(ctx, "login_ip", "192.0.2.50", 2, time.Minute); err != nil || n != 1 {
		t.Fatalf("take before boundary: n=%d err=%v", n, err)
	}
	at = time.Unix(1_800_000_060, 0)
	if err := l.Refund(ctx, "login_ip", "192.0.2.50", time.Minute); err != nil {
		t.Fatalf("cross-boundary refund: %v", err)
	}
	if n, _, err := l.Count(ctx, "login_ip", "192.0.2.50", 2, time.Minute); err != nil || n != 0 {
		t.Fatalf("expected 0 after cross-boundary refund, got %d (%v)", n, err)
	}
}
