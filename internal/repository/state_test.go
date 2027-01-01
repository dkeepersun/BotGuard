package repository

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/dkeepersun/BotGuard/internal/domain"
	red "github.com/redis/go-redis/v9"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// newState uses miniredis unless BOTGUARD_TEST_REDIS_ADDR names a dedicated
// Redis, which is flushed before each test. Real Redis matters here because
// the verify script's semantics must not rely on miniredis's Lua emulation.
func newState(t *testing.T) (*State, *miniredis.Miniredis) {
	if addr := os.Getenv("BOTGUARD_TEST_REDIS_ADDR"); addr != "" {
		c := red.NewClient(&red.Options{Addr: addr})
		defer c.Close()
		if err := c.FlushDB(context.Background()).Err(); err != nil {
			t.Fatal(err)
		}
		return NewState(redis.New(addr)), nil
	}
	mr := miniredis.RunT(t)
	// miniredis lacks CLIENT SETINFO, which go-zero's breaker would count as failures.
	return NewState(redis.New(mr.Addr(), redis.WithIdentity())), mr
}

const now = int64(1_790_000_000)

func put(t *testing.T, s *State, hash string, exp int64) {
	t.Helper()
	err := s.PutToken(context.Background(), 7, hash, TokenRecord{Action: "login", Origin: "https://a.example", ExpiresAt: exp,
		Kind: "slider", RiskLevel: "medium", Reasons: []string{"NO_SIGNALS", "FAST_CLICK"}}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
}

func consume(s *State, requestID, digest, hash, action string) (string, bool, error) {
	return s.Consume(context.Background(), ConsumeInput{AppID: 7, RequestID: requestID, RequestDigest: digest,
		TokenHash: hash, Action: action, AllowedOrigins: []string{"https://a.example"}, Now: now, ResultTTL: time.Minute})
}

func TestConsumeLifecycle(t *testing.T) {
	s, _ := newState(t)
	put(t, s, "h1", now+60)

	pass := fmt.Sprintf("PASS:%d:slider:medium:NO_SIGNALS,FAST_CLICK:https://a.example", now)
	if out, replay, err := consume(s, "r1", "d1", "h1", "login"); err != nil || replay || out != pass {
		t.Fatalf("first: %q %v %v", out, replay, err)
	}
	if out, replay, err := consume(s, "r1", "d1", "h1", "login"); err != nil || !replay || out != pass {
		t.Fatalf("replay: %q %v %v", out, replay, err)
	}
	if out, _, err := consume(s, "r2", "d2", "h1", "login"); err != nil || out != ReasonConsumed {
		t.Fatalf("second request: %q %v", out, err)
	}
	if _, _, err := consume(s, "r1", "other", "h1", "login"); err != ErrIdempotencyConflict {
		t.Fatalf("conflict: %v", err)
	}
}

func TestConsumeRejections(t *testing.T) {
	s, _ := newState(t)
	put(t, s, "expired", now)
	put(t, s, "ok", now+60)
	if err := s.PutToken(context.Background(), 7, "elsewhere",
		TokenRecord{Action: "login", Origin: "https://removed.example", ExpiresAt: now + 60}, time.Minute); err != nil {
		t.Fatal(err)
	}

	for name, c := range map[string]struct{ hash, action, want string }{
		"unknown":         {"missing", "login", ReasonInvalid},
		"expired":         {"expired", "login", ReasonExpired},
		"action mismatch": {"ok", "signup", ReasonAction},
		"origin removed":  {"elsewhere", "login", ReasonOrigin},
	} {
		if out, _, err := consume(s, "req-"+c.hash+c.action, "d-"+c.hash+c.action, c.hash, c.action); err != nil || out != c.want {
			t.Errorf("%s: %q %v", name, out, err)
		}
	}
	// A mismatched action must not burn the token for the correct action.
	if out, _, _ := consume(s, "fresh", "fresh", "ok", "login"); out[:5] != PassPrefix {
		t.Fatalf("token burned by mismatch: %q", out)
	}
}

func TestConcurrentConsumeSingleWinner(t *testing.T) {
	s, _ := newState(t)
	put(t, s, "h", now+60)
	var wg sync.WaitGroup
	var mu sync.Mutex
	passes := 0
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			out, _, err := consume(s, fmt.Sprintf("r%d", i), fmt.Sprintf("d%d", i), "h", "login")
			if err != nil {
				t.Error(err)
				return
			}
			if out[:5] == PassPrefix {
				mu.Lock()
				passes++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if passes != 1 {
		t.Fatalf("%d passes", passes)
	}
}

func TestMarkChallengeUsed(t *testing.T) {
	mr := miniredis.RunT(t)
	s := NewState(redis.New(mr.Addr(), redis.WithIdentity()))
	ctx := context.Background()
	if ok, err := s.MarkChallengeUsed(ctx, "c1", 90*time.Second); err != nil || !ok {
		t.Fatalf("first mark: %v %v", ok, err)
	}
	if ok, _ := s.MarkChallengeUsed(ctx, "c1", 90*time.Second); ok {
		t.Fatal("second mark succeeded")
	}
	if ttl := mr.TTL("bg:pow:used:c1"); ttl != 90*time.Second {
		t.Fatalf("ttl %s", ttl)
	}
}

func TestFailureCounter(t *testing.T) {
	mr := miniredis.RunT(t)
	s := NewState(redis.New(mr.Addr(), redis.WithIdentity()))
	ctx := context.Background()
	if n, err := s.Failures(ctx, "192.0.2.1"); err != nil || n != 0 {
		t.Fatalf("empty: %d %v", n, err)
	}
	for i := 0; i < 3; i++ {
		if err := s.RecordFailure(ctx, "192.0.2.1", 10*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := s.Failures(ctx, "192.0.2.1"); n != 3 {
		t.Fatalf("count %d", n)
	}
	if ttl := mr.TTL("bg:ipfail:192.0.2.1"); ttl != 10*time.Minute {
		t.Fatalf("ttl %s", ttl)
	}
}

func TestGrindingCounterFixedWindow(t *testing.T) {
	mr := miniredis.RunT(t)
	s := NewState(redis.New(mr.Addr(), redis.WithIdentity()))
	ctx := context.Background()
	if n, err := s.IncrGrinding(ctx, 7, "b1", 10*time.Minute); err != nil || n != 1 {
		t.Fatalf("first incr: %d %v", n, err)
	}
	mr.FastForward(4 * time.Minute)
	if n, err := s.IncrGrinding(ctx, 7, "b1", 10*time.Minute); err != nil || n != 2 {
		t.Fatalf("second incr: %d %v", n, err)
	}
	// Fixed window: second increment after 4m must leave 6m remaining, never reset to 10m.
	if ttl := mr.TTL("bg:{7}:grind:b1"); ttl != 6*time.Minute {
		t.Fatalf("expected fixed-window TTL 6m, got %s", ttl)
	}
	mr.FastForward(6*time.Minute + time.Second)
	if n, err := s.GrindingCount(ctx, 7, "b1"); err != nil || n != 0 {
		t.Fatalf("expected expired fixed window count 0, got %d %v", n, err)
	}
}

// The verify script must match origin patterns exactly as domain.OriginMatches
// does, which the gateway uses on issue and solve.
func TestConsumeMatchesOriginPatternsLikeDomain(t *testing.T) {
	s, _ := newState(t)
	patterns := []string{"*", "https://*.example.com", "https://*.example.com:8443", "https://shop.example.com", "app://com.example.shop"}
	origins := []string{"https://a.example.com", "https://a.b.example.com", "https://example.com", "http://a.example.com",
		"https://a.example.com:8443", "https://aexample.com", "https://a.example.com.evil.test", "https://shop.example.com",
		"app://com.example.shop"}
	n := 0
	for _, p := range patterns {
		for _, o := range origins {
			n++
			hash := fmt.Sprintf("h%d", n)
			if err := s.PutToken(context.Background(), 7, hash, TokenRecord{Action: "login", Origin: o, ExpiresAt: now + 60}, time.Minute); err != nil {
				t.Fatal(err)
			}
			out, _, err := s.Consume(context.Background(), ConsumeInput{AppID: 7, RequestID: hash, RequestDigest: hash,
				TokenHash: hash, Action: "login", AllowedOrigins: []string{p}, Now: now, ResultTTL: time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			if got, want := strings.HasPrefix(out, PassPrefix), domain.OriginMatches(p, o); got != want {
				t.Errorf("%s ~ %s: script %v (%s), domain %v", p, o, got, out, want)
			}
		}
	}
}

func TestHealthStore(t *testing.T) {
	s, _ := newState(t)
	h := NewHealthStore(s.rds)
	h.Minutes, h.MaxAnomalies = 2, 2
	ctx := context.Background()
	base := time.Now().Truncate(time.Minute).Add(-5 * time.Minute)
	for i := range 3 {
		at := base.Add(time.Duration(i) * time.Minute).Unix()
		m := HealthMinute{At: at, Instance: "gw-a:8090", Requests: map[string]int64{"verify": int64(i)}}
		if err := h.Put(ctx, m, []HealthAnomaly{{At: at, Instance: "gw-a:8090", Kind: AnomalyDegraded, Detail: fmt.Sprint(i)}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.Put(ctx, HealthMinute{At: base.Unix(), Instance: "gw-b:8090"}, nil); err != nil {
		t.Fatal(err)
	}
	ins, err := h.Instances(ctx, base.Add(-time.Hour))
	if err != nil || len(ins) != 2 || ins[0].Name != "gw-a:8090" || ins[0].LastSeen.Unix() != base.Add(2*time.Minute).Unix() {
		t.Fatalf("instances: %+v %v", ins, err)
	}
	if ins, _ := h.Instances(ctx, base.Add(time.Minute)); len(ins) != 1 {
		t.Fatalf("since filter: %+v", ins)
	}
	got, err := h.Recent(ctx, "gw-a:8090", 10)
	if err != nil || len(got) != 2 || got[0].Requests["verify"] != 2 || got[1].Requests["verify"] != 1 {
		t.Fatalf("recent (capped at 2, newest first): %+v %v", got, err)
	}
	an, err := h.Anomalies(ctx, 10)
	if err != nil || len(an) != 2 || an[0].Detail != "2" {
		t.Fatalf("anomalies: %+v %v", an, err)
	}
}

func TestConsumeVerifyIPChangedAndIPv6SafeFormat(t *testing.T) {
	s, _ := newState(t)
	ctx := context.Background()

	// Empty reasons + changed IPv4 /24 appends VERIFY_IP_CHANGED without a leading comma.
	if err := s.PutToken(ctx, 7, "ip-v4", TokenRecord{
		Action: "login", Origin: "https://a.example", ExpiresAt: now + 60,
		Kind: "invisible", RiskLevel: "low", Prefix: "192.0.2.0/24",
	}, time.Minute); err != nil {
		t.Fatal(err)
	}
	out, _, err := s.Consume(ctx, ConsumeInput{
		AppID: 7, RequestID: "rv4", RequestDigest: "dv4", TokenHash: "ip-v4",
		Action: "login", UserPrefix: "203.0.113.0/24", AllowedOrigins: []string{"https://a.example"},
		Now: now, ResultTTL: time.Minute,
	})
	wantV4 := fmt.Sprintf("PASS:%d:invisible:low:VERIFY_IP_CHANGED:https://a.example", now)
	if err != nil || out != wantV4 {
		t.Fatalf("ipv4 changed: got %q, want %q (%v)", out, wantV4, err)
	}
	// Replay preserves VERIFY_IP_CHANGED.
	replayOut, replay, err := s.Consume(ctx, ConsumeInput{
		AppID: 7, RequestID: "rv4", RequestDigest: "dv4", TokenHash: "ip-v4",
		Action: "login", UserPrefix: "203.0.113.0/24", AllowedOrigins: []string{"https://a.example"},
		Now: now + 5, ResultTTL: time.Minute,
	})
	if err != nil || !replay || replayOut != wantV4 {
		t.Fatalf("replay: %q %v %v", replayOut, replay, err)
	}

	// Same prefix leaves reasons untouched.
	if err := s.PutToken(ctx, 7, "ip-same", TokenRecord{
		Action: "login", Origin: "https://a.example", ExpiresAt: now + 60,
		Kind: "invisible", RiskLevel: "low", Prefix: "192.0.2.0/24",
	}, time.Minute); err != nil {
		t.Fatal(err)
	}
	outSame, _, err := s.Consume(ctx, ConsumeInput{
		AppID: 7, RequestID: "rsame", RequestDigest: "dsame", TokenHash: "ip-same",
		Action: "login", UserPrefix: "192.0.2.0/24", AllowedOrigins: []string{"https://a.example"},
		Now: now, ResultTTL: time.Minute,
	})
	if err != nil || outSame != fmt.Sprintf("PASS:%d:invisible:low::https://a.example", now) {
		t.Fatalf("same prefix: %q %v", outSame, err)
	}

	// IPv6 prefixes and origins with ports keep the 5-part PASS: string intact.
	if err := s.PutToken(ctx, 7, "ip-v6", TokenRecord{
		Action: "login", Origin: "https://a.example:8443", ExpiresAt: now + 60,
		Kind: "slider", RiskLevel: "medium", Reasons: []string{"FAST_CLICK"}, Prefix: "2001:db8:1::/48",
	}, time.Minute); err != nil {
		t.Fatal(err)
	}
	outV6, _, err := s.Consume(ctx, ConsumeInput{
		AppID: 7, RequestID: "rv6", RequestDigest: "dv6", TokenHash: "ip-v6",
		Action: "login", UserPrefix: "2001:db8:2::/48", AllowedOrigins: []string{"https://a.example:8443"},
		Now: now, ResultTTL: time.Minute,
	})
	wantV6 := fmt.Sprintf("PASS:%d:slider:medium:FAST_CLICK,VERIFY_IP_CHANGED:https://a.example:8443", now)
	if err != nil || outV6 != wantV6 {
		t.Fatalf("ipv6 changed: got %q, want %q (%v)", outV6, wantV6, err)
	}

	// Non-blocking mode (RejectExactIP=false): same /24 prefix but changed exact bucket appends EXACT_IP_CHANGED once.
	if err := s.PutToken(ctx, 7, "exact-obs", TokenRecord{
		Action: "login", Origin: "https://a.example", ExpiresAt: now + 60,
		Kind: "slider_orbit", RiskLevel: "low", Prefix: "192.0.2.0/24", ExactBucket: "bucket_10",
	}, time.Minute); err != nil {
		t.Fatal(err)
	}
	outExactObs, _, err := s.Consume(ctx, ConsumeInput{
		AppID: 7, RequestID: "rexact-obs", RequestDigest: "dexact-obs", TokenHash: "exact-obs",
		Action: "login", UserPrefix: "192.0.2.0/24", UserExactBucket: "bucket_55",
		AllowedOrigins: []string{"https://a.example"}, Now: now, ResultTTL: time.Minute,
	})
	wantExactObs := fmt.Sprintf("PASS:%d:slider_orbit:low:EXACT_IP_CHANGED:https://a.example", now)
	if err != nil || outExactObs != wantExactObs {
		t.Fatalf("same /24 exact drift: got %q, want %q (%v)", outExactObs, wantExactObs, err)
	}

	// When token already carries EXACT_IP_CHANGED from Issue->Solve, Solve->Verify exact drift does not duplicate it.
	if err := s.PutToken(ctx, 7, "exact-nodup", TokenRecord{
		Action: "login", Origin: "https://a.example", ExpiresAt: now + 60,
		Kind: "slider_orbit", RiskLevel: "low", Reasons: []string{"EXACT_IP_CHANGED"},
		Prefix: "192.0.2.0/24", ExactBucket: "bucket_10",
	}, time.Minute); err != nil {
		t.Fatal(err)
	}
	outNoDup, _, err := s.Consume(ctx, ConsumeInput{
		AppID: 7, RequestID: "rexact-nodup", RequestDigest: "dexact-nodup", TokenHash: "exact-nodup",
		Action: "login", UserPrefix: "192.0.2.0/24", UserExactBucket: "bucket_99",
		AllowedOrigins: []string{"https://a.example"}, Now: now, ResultTTL: time.Minute,
	})
	if err != nil || outNoDup != wantExactObs {
		t.Fatalf("no duplicate EXACT_IP_CHANGED: got %q, want %q (%v)", outNoDup, wantExactObs, err)
	}

	// Blocking mode (RejectExactIP=true): omitting client_ip (empty UserExactBucket) fails closed
	// with VERIFY_IP_CHANGED without consuming the token.
	if err := s.PutToken(ctx, 7, "exact-strict", TokenRecord{
		Action: "transfer", Origin: "https://a.example", ExpiresAt: now + 60,
		Kind: "motion", RiskLevel: "low", Prefix: "192.0.2.0/24", ExactBucket: "bucket_10",
	}, time.Minute); err != nil {
		t.Fatal(err)
	}
	outOmitted, _, err := s.Consume(ctx, ConsumeInput{
		AppID: 7, RequestID: "rstrict-no-ip", RequestDigest: "dstrict-no-ip", TokenHash: "exact-strict",
		Action: "transfer", RejectExactIP: true,
		AllowedOrigins: []string{"https://a.example"}, Now: now, ResultTTL: time.Minute,
	})
	if err != nil || outOmitted != ReasonIPChanged {
		t.Fatalf("expected fail-closed %s when client_ip omitted on RejectExactIP=true, got %q (%v)", ReasonIPChanged, outOmitted, err)
	}
	// Token remains unconsumed for a subsequent call supplying the matching exact IP bucket.
	outStrictOK, _, err := s.Consume(ctx, ConsumeInput{
		AppID: 7, RequestID: "rstrict-with-ip", RequestDigest: "dstrict-with-ip", TokenHash: "exact-strict",
		Action: "transfer", UserPrefix: "192.0.2.0/24", UserExactBucket: "bucket_10", RejectExactIP: true,
		AllowedOrigins: []string{"https://a.example"}, Now: now, ResultTTL: time.Minute,
	})
	wantStrictOK := fmt.Sprintf("PASS:%d:motion:low::https://a.example", now)
	if err != nil || outStrictOK != wantStrictOK {
		t.Fatalf("expected unconsumed token to pass with matching exact IP: got %q, want %q (%v)", outStrictOK, wantStrictOK, err)
	}
}
