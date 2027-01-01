package logic

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/challenge"
	"github.com/dkeepersun/BotGuard/internal/service/credential"
	"github.com/dkeepersun/BotGuard/internal/service/pow"
	"github.com/dkeepersun/BotGuard/internal/service/risk"
	"github.com/dkeepersun/BotGuard/internal/service/sealer"
	"github.com/dkeepersun/BotGuard/internal/testdb"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// TestEndToEndWithDatabase drives the gateway against apps written by the
// management use case, so the read queries are checked against the real
// schema (SQLite, or MySQL with BOTGUARD_TEST_MYSQL_DSN).
func TestEndToEndWithDatabase(t *testing.T) {
	_, conn := testdb.Open(t)
	ctx := context.Background()
	clock := time.Date(2026, 10, 20, 8, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }

	seal := testSealer(t)
	admin := &AppAdmin{Repo: repository.NewAppAdmin(conn), Sealer: seal, Now: now}
	app, err := admin.CreateApp(ctx, "e2e", "")
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://shop.example"
	if _, err := admin.AddOrigin(ctx, app, origin); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetAction(ctx, app, "login", domain.ActionPolicy{Enabled: true, Mode: domain.ModeInvisible, Kinds: domain.InteractiveKinds, Puzzles: 3, Difficulty: 20}); err != nil {
		t.Fatal(err)
	}
	// Re-saving an identical policy changes nothing: no new policy version
	// (issued challenges stay valid) and no audit noise.
	before, _ := admin.AppDetail(ctx, app)
	if err := admin.SetAction(repository.WithActor(ctx, "cli:test", ""), app, "login", domain.ActionPolicy{Enabled: true, Mode: domain.ModeInvisible, Kinds: domain.InteractiveKinds, Puzzles: 3, Difficulty: 20}); err != nil {
		t.Fatal(err)
	}
	after, _ := admin.AppDetail(ctx, app)
	if before.PolicyVersion != after.PolicyVersion {
		t.Fatalf("unchanged policy bumped the version: %d -> %d", before.PolicyVersion, after.PolicyVersion)
	}
	if _, n, _ := admin.Repo.Audit(ctx, repository.AuditQuery{Operation: "action."}); n != 0 {
		t.Fatalf("unchanged policy audited %d times", n)
	}
	oldKey, _, err := admin.CreateSecret(ctx, app, 0)
	if err != nil {
		t.Fatal(err)
	}

	mr := miniredis.RunT(t)
	rds := redis.New(mr.Addr(), redis.WithIdentity())
	keys, _ := challenge.NewKeyring([]challenge.Key{{ID: "k1", Secret: bytes.Repeat([]byte("e"), 32), Active: true}})
	g := &Gateway{
		Apps: repository.NewSQLApps(conn, seal), State: repository.NewState(rds), Limiter: repository.NewRateLimiter(rds), Keys: keys,
		Settings: Settings{ChallengeTTL: 2 * time.Minute, TokenTTL: time.Minute, ResultTTL: 10 * time.Minute, ClockSkew: 5 * time.Second,
			MaxDifficulty: 1 << 20, SignatureWindow: 5 * time.Minute, ChallengePerIPPerMinute: 1000, SolvePerIPPerMinute: 1000, VerifyPerKeyPerMinute: 1000, AuthFailuresPerIPPerMinute: 60,
			RiskMedium: 30, RiskHigh: 70, HighDifficultyFactor: 4, FallbackDifficultyFactor: 8, FailureWindow: 10 * time.Minute, SliderTolerance: 4},
		Now: now,
	}
	ip := netip.MustParseAddr("198.51.100.4")
	token := func() string {
		t.Helper()
		c, _, err := g.Issue(ctx, IssueInput{AppKey: app, Action: "login", Origin: origin, ClientIP: ip})
		if err != nil {
			t.Fatalf("issue: %v", err)
		}
		if c.Params.Puzzles != 3 {
			t.Fatalf("policy not read from the database: %+v", c.Params)
		}
		nonces, _ := pow.Solve(c.Algorithm, c.ChallengeID, c.Params)
		out, _, err := g.Solve(ctx, SolveInput{AppKey: app, Challenge: c.Challenge, Nonces: nonces, Origin: origin, ClientIP: ip})
		if err != nil {
			t.Fatalf("solve: %v", err)
		}
		return out.Token
	}
	verify := func(p credential.SecretPair, tok, rid string) (*VerifyOutput, error) {
		return g.Verify(ctx, signed(p.SecretID, p.SecretKey, clock, app, tok, "login", rid))
	}

	if out, err := verify(oldKey, token(), "r1"); err != nil || !out.Success {
		t.Fatalf("first verify: %+v %v", out, err)
	}

	// Rotation: both keys work during the grace period, only the new one after.
	newKey, _, err := admin.RotateSecret(ctx, oldKey.SecretID, time.Hour, 0)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := verify(oldKey, token(), "r2"); err != nil || !out.Success {
		t.Fatalf("old key in grace: %+v %v", out, err)
	}
	clock = clock.Add(time.Hour)
	if _, err := verify(oldKey, token(), "r3"); code(err) != "UNAUTHORIZED" {
		t.Fatalf("old key after grace: %v", err)
	}
	if out, err := verify(newKey, token(), "r4"); err != nil || !out.Success {
		t.Fatalf("new key: %+v %v", out, err)
	}

	// Removing the origin rejects tokens already issued for it.
	pending := token()
	if _, err := admin.RemoveOrigin(ctx, app, origin); err != nil {
		t.Fatal(err)
	}
	if out, err := verify(newKey, pending, "r5"); err != nil || out.Reason != "ORIGIN_NOT_ALLOWED" {
		t.Fatalf("removed origin: %+v %v", out, err)
	}
	if _, err := admin.AddOrigin(ctx, app, origin); err != nil {
		t.Fatal(err)
	}

	if err := admin.SetAppEnabled(ctx, app, false); err != nil {
		t.Fatal(err)
	}
	if _, err := verify(newKey, pending, "r6"); code(err) != "APP_FORBIDDEN" {
		t.Fatalf("disabled app: %v", err)
	}
	if err := admin.SetAppEnabled(ctx, app, true); err != nil {
		t.Fatal(err)
	}

	if err := admin.RevokeSecret(ctx, newKey.SecretID); err != nil {
		t.Fatal(err)
	}
	if _, err := verify(newKey, pending, "r7"); code(err) != "UNAUTHORIZED" {
		t.Fatalf("revoked key: %v", err)
	}
}

// TestCachedRevocationTakesEffectWithinTTL checks the staleness bound the docs promise.
func TestCachedRevocationTakesEffectWithinTTL(t *testing.T) {
	_, conn := testdb.Open(t)
	ctx := context.Background()
	seal := testSealer(t)
	admin := &AppAdmin{Repo: repository.NewAppAdmin(conn), Sealer: seal, Now: time.Now}
	app, _ := admin.CreateApp(ctx, "cache", "")
	key, _, err := admin.CreateSecret(ctx, app, 0)
	if err != nil {
		t.Fatal(err)
	}
	cached, err := repository.NewCachedApps(repository.NewSQLApps(conn, seal), time.Second, 100)
	if err != nil {
		t.Fatal(err)
	}
	if k, err := cached.SecretPair(ctx, key.SecretID); err != nil || !k.Usable(time.Now()) || string(k.SecretKey) != key.SecretKey {
		t.Fatalf("before revoke: %v", err)
	}
	if err := admin.RevokeSecret(ctx, key.SecretID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if k, err := cached.SecretPair(ctx, key.SecretID); err != nil || k.Usable(time.Now()) {
		t.Fatalf("after TTL the key must be unusable: %+v %v", k, err)
	}
}

// TestKnownKeysListsAppsAndSecrets checks the query behind CachedApps' index,
// revoked secrets included.
func TestKnownKeysListsAppsAndSecrets(t *testing.T) {
	_, conn := testdb.Open(t)
	ctx := context.Background()
	seal := testSealer(t)
	admin := &AppAdmin{Repo: repository.NewAppAdmin(conn), Sealer: seal, Now: time.Now}
	app, _ := admin.CreateApp(ctx, "index", "")
	key, _, err := admin.CreateSecret(ctx, app, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := admin.RevokeSecret(ctx, key.SecretID); err != nil {
		t.Fatal(err)
	}
	appKeys, secretIDs, err := repository.NewSQLApps(conn, seal).KnownKeys(ctx)
	if err != nil || !slices.Contains(appKeys, app) || !slices.Contains(secretIDs, key.SecretID) {
		t.Fatalf("known keys: %v %v %v", appKeys, secretIDs, err)
	}
}

func testSealer(t *testing.T) *sealer.Sealer {
	t.Helper()
	s, err := sealer.New("t1:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestWrongKEKFailsClosed: a secret sealed under a KEK the gateway does not
// have must surface as 503, not as an authentication failure.
func TestWrongKEKFailsClosed(t *testing.T) {
	_, conn := testdb.Open(t)
	ctx := context.Background()
	admin := &AppAdmin{Repo: repository.NewAppAdmin(conn), Sealer: testSealer(t), Now: time.Now}
	app, _ := admin.CreateApp(ctx, "kek", "")
	key, _, err := admin.CreateSecret(ctx, app, 0)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := sealer.New("t2:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)))
	if _, err := repository.NewSQLApps(conn, other).SecretPair(ctx, key.SecretID); !errors.Is(err, sealer.ErrUnknownKEK) {
		t.Fatalf("unknown KEK: %v", err)
	}
	db, err := conn.RawDB()
	if err != nil {
		t.Fatal(err)
	}
	var stored []byte
	if err := db.QueryRowContext(ctx, "SELECT secret_ciphertext FROM botguard_app_secret WHERE secret_id = ?", key.SecretID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored, []byte(key.SecretKey)) {
		t.Fatal("secret key stored in plaintext")
	}
}

// App names end up in console markup (tabs, the app switcher); markup in
// them is refused outright, on top of the escaping at render time.
func TestAppTextRejectsMarkup(t *testing.T) {
	_, conn := testdb.Open(t)
	ctx := context.Background()
	admin := &AppAdmin{Repo: repository.NewAppAdmin(conn), Sealer: testSealer(t), Now: time.Now}
	for _, name := range []string{"Shop<script>x</script>", "a > b"} {
		if _, err := admin.CreateApp(ctx, name, ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("name %q: %v", name, err)
		}
	}
	if _, err := admin.CreateApp(ctx, "Shop", "<img src=x>"); !errors.Is(err, ErrInvalid) {
		t.Errorf("remark: %v", err)
	}
	key, err := admin.CreateApp(ctx, "商城 & 积分", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := admin.UpdateApp(ctx, key, "x<y", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("update: %v", err)
	}
}

// The page-selection switch is stored per action and read back by the
// gateway's app loader; saving it again is a no-op.
func TestActionClientSelectRoundTrip(t *testing.T) {
	_, conn := testdb.Open(t)
	ctx := context.Background()
	seal := testSealer(t)
	admin := &AppAdmin{Repo: repository.NewAppAdmin(conn), Sealer: seal, Now: time.Now}
	key, err := admin.CreateApp(ctx, "select", "")
	if err != nil {
		t.Fatal(err)
	}
	p := domain.ActionPolicy{Enabled: true, Mode: domain.ModeAdaptive, Kinds: []string{domain.KindSlider, domain.KindSpatial}, Puzzles: 2, Difficulty: 10}
	if err := admin.SetAction(ctx, key, "login", p); err != nil {
		t.Fatal(err)
	}
	apps := repository.NewSQLApps(conn, seal)
	app, err := apps.AppByKey(ctx, key)
	if err != nil || app.Actions["login"].ClientSelect {
		t.Fatalf("default must be off: %+v %v", app, err)
	}
	p.ClientSelect = true
	if err := admin.SetAction(ctx, key, "login", p); err != nil {
		t.Fatal(err)
	}
	app, _ = apps.AppByKey(ctx, key)
	if !app.Actions["login"].ClientSelect || app.PolicyVersion < 3 {
		t.Fatalf("switch not stored: %+v", app)
	}
	d, _ := admin.AppDetail(ctx, key)
	if len(d.Actions) != 1 || !d.Actions[0].Client {
		t.Fatalf("detail: %+v", d.Actions)
	}
}

func TestIPListsAndPerAppRiskOverridesEndToEnd(t *testing.T) {
	_, conn := testdb.Open(t)
	ctx := repository.WithActor(context.Background(), "cli:test", "127.0.0.1")
	clock := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }

	seal := testSealer(t)
	admin := &AppAdmin{Repo: repository.NewAppAdmin(conn), Sealer: seal, Now: now}
	appKey, err := admin.CreateApp(ctx, "policy-e2e", "")
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://policy.example"
	if _, err := admin.AddOrigin(ctx, appKey, origin); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetAction(ctx, appKey, "login", domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeAdaptive, Kinds: []string{domain.KindSlider, domain.KindSpatial}, Puzzles: 2, Difficulty: 8,
	}); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetAction(ctx, appKey, "strict", domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInteractive, Kinds: []string{domain.KindSlider}, Puzzles: 2, Difficulty: 8,
	}); err != nil {
		t.Fatal(err)
	}
	sec, _, err := admin.CreateSecret(ctx, appKey, 0)
	if err != nil {
		t.Fatal(err)
	}

	// Validation checks for SetAppRisk and AddListEntry.
	for _, bad := range [][2]int{{-1, 50}, {50, 50}, {70, 30}, {0, 70}, {30, 0}, {10, 102}} {
		if err := admin.SetAppRisk(ctx, appKey, bad[0], bad[1]); !errors.Is(err, ErrInvalid) {
			t.Fatalf("bad risk %v accepted: %v", bad, err)
		}
	}
	if _, _, err := admin.AddListEntry(ctx, appKey, "bad-ip", "block", "", 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad ip accepted: %v", err)
	}
	if _, _, err := admin.AddListEntry(ctx, appKey, "203.0.113.5", "audit", "", 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad effect accepted: %v", err)
	}

	// Broad allow on 198.51.100.0/24, narrow block on 198.51.100.66 (with 1h TTL).
	if cidr, _, err := admin.AddListEntry(ctx, appKey, "198.51.100.9/24", "allow", "office nat", 0); err != nil || cidr != "198.51.100.0/24" {
		t.Fatalf("add allow cidr: %s %v", cidr, err)
	}
	if cidr, _, err := admin.AddListEntry(ctx, appKey, "198.51.100.66", "block", "compromised host", time.Hour); err != nil || cidr != "198.51.100.66/32" {
		t.Fatalf("add block ip: %s %v", cidr, err)
	}
	// Duplicate active CIDR fails with ErrDuplicate.
	if _, _, err := admin.AddListEntry(ctx, appKey, "198.51.100.66/32", "allow", "", 0); !errors.Is(err, domain.ErrDuplicate) {
		t.Fatalf("duplicate active cidr: %v", err)
	}

	mr := miniredis.RunT(t)
	rds := redis.New(mr.Addr(), redis.WithIdentity())
	keys, _ := challenge.NewKeyring([]challenge.Key{{ID: "k1", Secret: bytes.Repeat([]byte("p"), 32), Active: true}})
	sqlApps := repository.NewSQLApps(conn, seal)
	sqlApps.Now = now
	stats := repository.NewStats(rds)
	g := &Gateway{
		Apps: sqlApps, State: repository.NewState(rds), Stats: stats, Limiter: repository.NewRateLimiter(rds), Keys: keys,
		Settings: Settings{
			ChallengeTTL: 2 * time.Minute, TokenTTL: time.Minute, ResultTTL: 10 * time.Minute, ClockSkew: 5 * time.Second,
			MaxDifficulty: 1 << 20, SignatureWindow: 5 * time.Minute,
			ChallengePerIPPerMinute: 1000, SolvePerIPPerMinute: 1000, VerifyPerKeyPerMinute: 1000, AuthFailuresPerIPPerMinute: 60,
			RiskMedium: 30, RiskHigh: 70, HighDifficultyFactor: 4, FallbackDifficultyFactor: 8, FailureWindow: 10 * time.Minute,
			FailureBlockThreshold: 2, AttackFailures: 2, AttackRatioPercent: 50, AttackHold: 10 * time.Minute, SliderTolerance: 4,
		},
		Now: now,
	}
	withPuzzle(&harness{g: g})

	// 1. Blocked IP (even inside allowed /24) gets 403 IP_FORBIDDEN on Issue and Solve, recording stats.
	blockedIP := netip.MustParseAddr("198.51.100.66")
	_, corsOrigin, err := g.Issue(ctx, IssueInput{AppKey: appKey, Action: "login", Origin: origin, ClientIP: blockedIP})
	if code(err) != "IP_FORBIDDEN" || corsOrigin != origin {
		t.Fatalf("blocked issue: code=%s origin=%s err=%v", code(err), corsOrigin, err)
	}

	// Issue a challenge to a normal IP, then block that IP before Solve -> Solve refuses 403 IP_FORBIDDEN.
	laterBlocked := netip.MustParseAddr("203.0.113.88")
	chBeforeBlock, _, err := g.Issue(ctx, IssueInput{AppKey: appKey, Action: "login", Origin: origin, ClientIP: laterBlocked, Signals: clean()})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := admin.AddListEntry(ctx, appKey, "203.0.113.88", "block", "", 0); err != nil {
		t.Fatal(err)
	}
	noncesBefore, _ := pow.Solve(chBeforeBlock.Algorithm, chBeforeBlock.ChallengeID, chBeforeBlock.Params)
	if _, _, err := g.Solve(ctx, SolveInput{AppKey: appKey, Challenge: chBeforeBlock.Challenge, Nonces: noncesBefore, Origin: origin, ClientIP: laterBlocked}); code(err) != "IP_FORBIDDEN" {
		t.Fatalf("blocked solve: %v", err)
	}

	// Check stats for issue_fail:IP_FORBIDDEN and solve_fail:IP_FORBIDDEN.
	detail, _ := admin.AppDetail(ctx, appKey)
	hours, err := stats.Hours(ctx, detail.ID, clock, clock)
	if err != nil || len(hours) == 0 {
		t.Fatalf("stats hours: %v %v", hours, err)
	}
	if hours[0].Counts["issue_fail:IP_FORBIDDEN"] != 1 || hours[0].Counts["solve_fail:IP_FORBIDDEN"] != 1 {
		t.Fatalf("IP_FORBIDDEN stats missing: %+v", hours[0].Counts)
	}

	// 2. Allowlisted IP bypasses ModeInteractive, Webdriver high risk, and underAttack,
	// forcing invisible + factor=1 + low risk, while still issuing a single-use verified token with IP_ALLOWLISTED!
	// Trigger underAttack on the app first.
	for i := 0; i < 2; i++ {
		attacker := netip.AddrFrom4([4]byte{192, 0, byte(10 + i), 5})
		c, _, err := g.Issue(ctx, IssueInput{AppKey: appKey, Action: "strict", Origin: origin, ClientIP: attacker, Signals: clean()})
		if err != nil {
			t.Fatal(err)
		}
		ns, _ := pow.Solve(c.Algorithm, c.ChallengeID, c.Params)
		_, _, _ = g.Solve(ctx, SolveInput{AppKey: appKey, Challenge: c.Challenge, Nonces: ns, Origin: origin, ClientIP: attacker,
			Answer: &SliderAnswer{X: 1, Trajectory: humanDrag(1)}, Signals: clean()})
	}
	if on, _ := g.State.UnderAttack(ctx, detail.ID); !on {
		t.Fatal("expected app to be under attack")
	}

	allowIP := netip.MustParseAddr("198.51.100.10")
	botSig := clean()
	botSig.Webdriver = true // normally score 60 + underAttack -> high risk
	baseParams, _ := pow.NewParams(2, 8)
	cAllow, _, err := g.Issue(ctx, IssueInput{AppKey: appKey, Action: "strict", Origin: origin, ClientIP: allowIP, Signals: botSig})
	if err != nil {
		t.Fatalf("allowlisted issue: %v", err)
	}
	if cAllow.Kind != domain.KindInvisible || cAllow.Params.Target != baseParams.Target {
		t.Fatalf("allowlisted challenge not base invisible: kind=%s params=%+v want=%+v", cAllow.Kind, cAllow.Params, baseParams)
	}
	nsAllow, _ := pow.Solve(cAllow.Algorithm, cAllow.ChallengeID, cAllow.Params)
	solAllow, _, err := g.Solve(ctx, SolveInput{AppKey: appKey, Challenge: cAllow.Challenge, Nonces: nsAllow, Origin: origin, ClientIP: allowIP, Signals: botSig})
	if err != nil {
		t.Fatalf("allowlisted solve: %v", err)
	}
	vAllow, err := g.Verify(ctx, signed(sec.SecretID, sec.SecretKey, clock, appKey, solAllow.Token, "strict", "req-allow-1"))
	if err != nil || !vAllow.Success || vAllow.RiskLevel != risk.LevelLow || vAllow.ChallengeKind != domain.KindInvisible || !slices.Contains(vAllow.RiskReasons, risk.ReasonIPAllowlisted) {
		t.Fatalf("allowlisted verify: %+v %v", vAllow, err)
	}
	// Single-use token is still enforced on second verify!
	vAllow2, err := g.Verify(ctx, signed(sec.SecretID, sec.SecretKey, clock, appKey, solAllow.Token, "strict", "req-allow-2"))
	if err != nil || vAllow2.Success || vAllow2.Reason != "TOKEN_CONSUMED" {
		t.Fatalf("allowlisted token reuse must fail: %+v %v", vAllow2, err)
	}

	// 3. After the 1h block on 198.51.100.66 expires, the underlying /24 allow rule takes effect,
	// and re-adding 198.51.100.66 succeeds by replacing the expired row!
	clock = clock.Add(61 * time.Minute)
	cAfterExp, _, err := g.Issue(ctx, IssueInput{AppKey: appKey, Action: "strict", Origin: origin, ClientIP: blockedIP, Signals: clean()})
	if err != nil || cAfterExp.Kind != domain.KindInvisible {
		t.Fatalf("after block expiry should fall back to /24 allow: %+v %v", cAfterExp, err)
	}
	if _, _, err := admin.AddListEntry(ctx, appKey, "198.51.100.66", "block", "renewed", 2*time.Hour); err != nil {
		t.Fatalf("re-adding expired cidr failed: %v", err)
	}
	if _, err := admin.RemoveListEntry(ctx, appKey, "198.51.100.66"); err != nil {
		t.Fatalf("remove list entry: %v", err)
	}

	// 4. Per-app custom risk thresholds override gateway defaults (30/70).
	// Wait out underAttack hold first.
	mr.FastForward(15 * time.Minute)
	clock = clock.Add(15 * time.Minute)
	normalIP := netip.MustParseAddr("192.0.2.55")
	// Score 40 (NO_SIGNALS): under default 30/70 -> medium (random puzzle);
	// with custom 50/80 -> low (invisible); with custom 15/35 -> high (hardest kind = spatial, factor = 4)!
	if err := admin.SetAppRisk(ctx, appKey, 50, 80); err != nil {
		t.Fatal(err)
	}
	cLowOverride, _, err := g.Issue(ctx, IssueInput{AppKey: appKey, Action: "login", Origin: origin, ClientIP: normalIP})
	if err != nil || cLowOverride.Kind != domain.KindInvisible {
		t.Fatalf("score 40 with 50/80 thresholds should be low/invisible: %+v %v", cLowOverride, err)
	}
	nsLow, _ := pow.Solve(cLowOverride.Algorithm, cLowOverride.ChallengeID, cLowOverride.Params)
	solLow, _, err := g.Solve(ctx, SolveInput{AppKey: appKey, Challenge: cLowOverride.Challenge, Nonces: nsLow, Origin: origin, ClientIP: normalIP})
	if err != nil {
		t.Fatal(err)
	}
	vLow, err := g.Verify(ctx, signed(sec.SecretID, sec.SecretKey, clock, appKey, solLow.Token, "login", "req-risk-low"))
	if err != nil || !vLow.Success || vLow.RiskLevel != risk.LevelLow {
		t.Fatalf("verify with 50/80 thresholds: %+v %v", vLow, err)
	}

	if err := admin.SetAppRisk(ctx, appKey, 15, 35); err != nil {
		t.Fatal(err)
	}
	cHighOverride, _, err := g.Issue(ctx, IssueInput{AppKey: appKey, Action: "login", Origin: origin, ClientIP: normalIP})
	highParams, _ := pow.NewParams(2, 8*4)
	if err != nil || cHighOverride.Kind != domain.KindSpatial || cHighOverride.Params.Target != highParams.Target {
		t.Fatalf("score 40 with 15/35 thresholds should be high/spatial x4: %+v %v", cHighOverride, err)
	}

	// Resetting 0/0 restores gateway defaults (score 40 -> medium).
	if err := admin.SetAppRisk(ctx, appKey, 0, 0); err != nil {
		t.Fatal(err)
	}
	// Audit log recorded list.add, list.remove, and app.risk.
	for _, op := range []string{"list.add", "list.remove", "app.risk"} {
		if _, total, err := admin.Repo.Audit(ctx, repository.AuditQuery{Operation: op, Target: appKey, Limit: 10}); err != nil || total == 0 {
			t.Fatalf("missing audit log for %s: total=%d err=%v", op, total, err)
		}
	}

	// 5. Enforce MaxListEntries (200) cap per app.
	capApp, err := admin.CreateApp(ctx, "cap-e2e", "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < domain.MaxListEntries; i++ {
		ip := netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i & 0xff)}).String()
		if _, _, err := admin.AddListEntry(ctx, capApp, ip, "block", "", 0); err != nil {
			t.Fatalf("entry %d: %v", i, err)
		}
	}
	if _, _, err := admin.AddListEntry(ctx, capApp, "10.9.9.9", "block", "", 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("201st list entry should fail with ErrInvalid: %v", err)
	}
}
