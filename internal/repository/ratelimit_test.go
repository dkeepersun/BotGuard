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

func TestRateLimiterShadowLimitIsolationAndMultiReplicaRefund(t *testing.T) {
	mr := miniredis.RunT(t)
	rds := redis.New(mr.Addr(), redis.WithIdentity())
	a, b := NewRateLimiter(rds), NewRateLimiter(rds)
	at := time.Unix(1_799_999_999, 0) // last second of bucket 0
	a.now = func() time.Time { return at }
	b.now = a.now
	ctx := context.Background()

	// 1. Different limits on the same (dimension, subject) must not share
	// synthetic rejected counts or unblock timestamps computed for a lower limit.
	for i := 0; i < 3; i++ {
		if ok, _, err := a.Allow(ctx, "shared", "subj1", 3, time.Minute); err != nil || !ok {
			t.Fatalf("seed hit %d: ok=%v err=%v", i, ok, err)
		}
	}
	at = time.Unix(1_800_000_000, 0) // bucket 1 start: cur=0, prev=3
	// Caller with limit=2 rejects (unblock at t=40s) and records synthetic count=4 for limit=2.
	if n, retry, err := a.Take(ctx, "shared", "subj1", 2, time.Minute); err != nil || n <= 2 || retry != 40 {
		t.Fatalf("limit=2 take at t=60s: n=%d retry=%d err=%v", n, retry, err)
	}
	// Higher limit=4 at t=65s must NOT be falsely blocked by limit=2's synthetic count=4!
	at = time.Unix(1_800_000_005, 0)
	if n, _, err := a.Count(ctx, "shared", "subj1", 4, time.Minute); err != nil || n != 3 {
		t.Fatalf("limit=4 count must read true Redis weight 3, got %d (%v)", n, err)
	}
	// Higher limit=3 unblocks at t=80s (20s into bucket 1: ceil(3*40/60) = 2 < 3),
	// even though limit=2's shadow lives until t=100s (40s into bucket 1).
	at = time.Unix(1_800_000_025, 0)
	if n, _, err := a.Count(ctx, "shared", "subj1", 3, time.Minute); err != nil || n != 2 {
		t.Fatalf("limit=3 count at t=85s must be 2 (< 3), got %d (%v)", n, err)
	}
	if ok, _, err := a.Allow(ctx, "shared", "subj1", 3, time.Minute); err != nil || !ok {
		t.Fatalf("limit=3 allow at t=85s must succeed: ok=%v err=%v", ok, err)
	}

	// 2. Multi-replica refundable Reserve + Refund: while replica a holds the 5th
	// slot in flight, replica b sees limit exceeded; once replica a refunds,
	// replica b immediately admits the next legitimate attempt (including across
	// a bucket boundary).
	at = time.Unix(1_800_000_119, 0) // t=59s of bucket 2
	for i := 0; i < 4; i++ {
		if n, _, err := a.Reserve(ctx, "login_ip", "198.51.100.7", 5, time.Minute); err != nil || n != int64(i+1) {
			t.Fatalf("failed login %d: n=%d err=%v", i, n, err)
		}
	}
	// Legitimate login starts on replica a (takes 5th slot).
	if n, _, err := a.Reserve(ctx, "login_ip", "198.51.100.7", 5, time.Minute); err != nil || n != 5 {
		t.Fatalf("in-flight legitimate login on a: n=%d err=%v", n, err)
	}
	// Concurrent probe on replica b across the minute boundary sees 5 >= 5 and is rejected.
	at = time.Unix(1_800_000_120, 0)
	if n, _, err := b.Reserve(ctx, "login_ip", "198.51.100.7", 5, time.Minute); err != nil || n <= 5 {
		t.Fatalf("concurrent probe on b must be rejected while 5th slot held: n=%d err=%v", n, err)
	}
	// Replica a finishes password verification and refunds across the boundary.
	if err := a.Refund(ctx, "login_ip", "198.51.100.7", time.Minute); err != nil {
		t.Fatalf("replica a refund: %v", err)
	}
	// Replica b must immediately allow the next attempt without stale shadow lockout!
	if n, _, err := b.Reserve(ctx, "login_ip", "198.51.100.7", 5, time.Minute); err != nil || n != 5 {
		t.Fatalf("replica b must admit after replica a refund, got n=%d err=%v", n, err)
	}

	// 3. Single-replica stale observe generation check: an in-flight Redis read
	// captured before Refund cannot poison rateShadow after Refund.
	curKey, _, now, end, _, _ := a.window("solve", "198.51.100.99", time.Minute)
	_, _, staleGen := a.shadow.get(curKey, 3, now)
	if err := a.Refund(ctx, "solve", "198.51.100.99", time.Minute); err != nil {
		t.Fatal(err)
	}
	a.shadow.observe(curKey, 4, 3, end, now, staleGen)
	if cached, _, _ := a.shadow.get(curKey, 3, now); cached != 0 {
		t.Fatalf("stale pre-refund observe poisoned shadow with count=%d", cached)
	}
}
