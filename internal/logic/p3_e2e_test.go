package logic

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/challenge"
	"github.com/dkeepersun/BotGuard/internal/service/intent"
	"github.com/dkeepersun/BotGuard/internal/service/pow"
	"github.com/dkeepersun/BotGuard/internal/service/signature"
	"github.com/dkeepersun/BotGuard/internal/testdb"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

func signedWithIntent(secretID, secretKey string, ts time.Time, appKey, token, action, requestID, intentHash string) VerifyInput {
	var body string
	if intentHash == "" {
		body = fmt.Sprintf(`{"app_key":%q,"token":%q,"action":%q,"request_id":%q}`, appKey, token, action, requestID)
	} else {
		body = fmt.Sprintf(`{"app_key":%q,"token":%q,"action":%q,"request_id":%q,"intent_hash":%q}`, appKey, token, action, requestID, intentHash)
	}
	nonce := fmt.Sprintf("nonce_%s_%d", requestID, ts.UnixNano())
	for len(nonce) < 16 {
		nonce += "_"
	}
	if len(nonce) > 64 {
		nonce = nonce[:64]
	}
	canon := signature.Canonical("POST", signedPath, ts.Unix(), nonce, []byte(body))
	return VerifyInput{
		SecretID:   secretID,
		Timestamp:  fmt.Sprintf("%d", ts.Unix()),
		Nonce:      nonce,
		Signature:  signature.Sign([]byte(secretKey), canon),
		Body:       []byte(body),
		AppKey:     appKey,
		Token:      token,
		Action:     action,
		RequestID:  requestID,
		IntentHash: intentHash,
	}
}

type failingSecretStore struct {
	repository.AppStore
	failID string
}

func (f failingSecretStore) SecretPair(ctx context.Context, secretID string) (*domain.SecretPair, error) {
	if secretID == f.failID {
		return nil, errors.New("simulated db outage")
	}
	return f.AppStore.SecretPair(ctx, secretID)
}

func TestIntentBindingEndToEnd(t *testing.T) {
	_, conn := testdb.Open(t)
	ctx := context.Background()
	clock := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }

	seal := testSealer(t)
	admin := &AppAdmin{Repo: repository.NewAppAdmin(conn), Sealer: seal, Now: now}
	appKey, err := admin.CreateApp(ctx, "intent-app", "")
	if err != nil {
		t.Fatal(err)
	}
	otherApp, err := admin.CreateApp(ctx, "other-app", "")
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://pay.example"
	if _, err := admin.AddOrigin(ctx, appKey, origin); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetAction(ctx, appKey, "pay", domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInvisible, Kinds: domain.DefaultKinds,
		Puzzles: 2, Difficulty: 8, RequireIntent: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetAction(ctx, appKey, "login", domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInvisible, Kinds: domain.DefaultKinds,
		Puzzles: 2, Difficulty: 8, RequireIntent: false,
	}); err != nil {
		t.Fatal(err)
	}
	sec, _, err := admin.CreateSecret(ctx, appKey, 0)
	if err != nil {
		t.Fatal(err)
	}
	otherSec, _, err := admin.CreateSecret(ctx, otherApp, 0)
	if err != nil {
		t.Fatal(err)
	}
	revokedSec, _, err := admin.CreateSecret(ctx, appKey, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := admin.RevokeSecret(ctx, revokedSec.SecretID); err != nil {
		t.Fatal(err)
	}

	mr := miniredis.RunT(t)
	rds := redis.New(mr.Addr(), redis.WithIdentity())
	keys, _ := challenge.NewKeyring([]challenge.Key{{ID: "k1", Secret: bytes.Repeat([]byte("i"), 32), Active: true}})
	stats := repository.NewStats(rds)
	sqlApps := repository.NewSQLApps(conn, seal)
	g := &Gateway{
		Apps:  failingSecretStore{AppStore: sqlApps, failID: "sid_db_broken"},
		State: repository.NewState(rds), Stats: stats, Limiter: repository.NewRateLimiter(rds), Keys: keys,
		Settings: Settings{
			ChallengeTTL: 2 * time.Minute, TokenTTL: time.Minute, ResultTTL: 10 * time.Minute, ClockSkew: 5 * time.Second,
			MaxDifficulty: 1 << 20, SignatureWindow: 5 * time.Minute,
			ChallengePerIPPerMinute: 1000, SolvePerIPPerMinute: 1000, VerifyPerKeyPerMinute: 1000, AuthFailuresPerIPPerMinute: 60,
			RiskMedium: 30, RiskHigh: 70, HighDifficultyFactor: 4, FallbackDifficultyFactor: 8, FailureWindow: 10 * time.Minute, SliderTolerance: 4,
		},
		Now: now,
	}
	ip := netip.MustParseAddr("198.51.100.21")

	// 1. Missing intent on RequireIntent action -> 403 INTENT_REQUIRED (with CORS origin).
	if _, corsOrigin, err := g.Issue(ctx, IssueInput{AppKey: appKey, Action: "pay", Origin: origin, ClientIP: ip}); code(err) != "INTENT_REQUIRED" || corsOrigin != origin {
		t.Fatalf("missing intent: code=%s origin=%s err=%v", code(err), corsOrigin, err)
	}

	// 2. Invalid tickets -> 400 INTENT_INVALID; DB error -> 503 UNAVAILABLE.
	wrongAppTicket, _ := intent.Sign(otherApp, sec.SecretID, []byte(sec.SecretKey), "pay", "order:1", 5*time.Minute, clock)
	wrongActionTicket, _ := intent.Sign(appKey, sec.SecretID, []byte(sec.SecretKey), "login", "order:1", 5*time.Minute, clock)
	otherAppSecretTicket, _ := intent.Sign(appKey, otherSec.SecretID, []byte(otherSec.SecretKey), "pay", "order:1", 5*time.Minute, clock)
	revokedSecretTicket, _ := intent.Sign(appKey, revokedSec.SecretID, []byte(revokedSec.SecretKey), "pay", "order:1", 5*time.Minute, clock)
	unknownSecretTicket, _ := intent.Sign(appKey, "sid_unknown_1", []byte("any"), "pay", "order:1", 5*time.Minute, clock)
	expiredTicket, _ := intent.Sign(appKey, sec.SecretID, []byte(sec.SecretKey), "pay", "order:1", time.Minute, clock.Add(-2*time.Minute))
	beyondMaxHorizon := fmt.Sprintf("bgi1.%s.%d.%s.%s", sec.SecretID, clock.Unix()+86400+10, strings.Repeat("a", 64), strings.Repeat("b", 64))

	for name, badTicket := range map[string]string{
		"malformed":        "not-a-ticket",
		"wrong app":        wrongAppTicket,
		"wrong action":     wrongActionTicket,
		"other app secret": otherAppSecretTicket,
		"revoked secret":   revokedSecretTicket,
		"unknown secret":   unknownSecretTicket,
		"expired":          expiredTicket,
		"beyond horizon":   beyondMaxHorizon,
	} {
		_, corsOrigin, err := g.Issue(ctx, IssueInput{AppKey: appKey, Action: "pay", Intent: badTicket, Origin: origin, ClientIP: ip})
		if code(err) != "INTENT_INVALID" || corsOrigin != origin {
			t.Errorf("%s: got code=%s origin=%s err=%v", name, code(err), corsOrigin, err)
		}
	}

	dbErrTicket, _ := intent.Sign(appKey, "sid_db_broken", []byte("any"), "pay", "order:1", 5*time.Minute, clock)
	if _, _, err := g.Issue(ctx, IssueInput{AppKey: appKey, Action: "pay", Intent: dbErrTicket, Origin: origin, ClientIP: ip}); code(err) != "UNAVAILABLE" {
		t.Fatalf("db error during secret lookup must fail closed with 503: %v", err)
	}

	// Verify issue_fail stats recorded INTENT_REQUIRED and INTENT_INVALID.
	detail, _ := admin.AppDetail(ctx, appKey)
	hours, err := stats.Hours(ctx, detail.ID, clock, clock)
	if err != nil || len(hours) == 0 {
		t.Fatalf("stats hours: %v %v", hours, err)
	}
	if hours[0].Counts["issue_fail:INTENT_REQUIRED"] != 1 || hours[0].Counts["issue_fail:INTENT_INVALID"] != 8 {
		t.Fatalf("unexpected intent issue_fail stats: %+v", hours[0].Counts)
	}

	// 3. Valid bgi1 ticket -> solve -> bidirectional verify check.
	const subject = "order:2026-9988:amount:19900"
	subjectHash, _ := intent.HashSubject(subject)
	otherHash, _ := intent.HashSubject("order:2026-9988:amount:100")
	validTicket, err := intent.Sign(appKey, sec.SecretID, []byte(sec.SecretKey), "pay", subject, 5*time.Minute, clock)
	if err != nil {
		t.Fatal(err)
	}
	ch, _, err := g.Issue(ctx, IssueInput{AppKey: appKey, Action: "pay", Intent: validTicket, Origin: origin, ClientIP: ip})
	if err != nil {
		t.Fatalf("valid intent issue: %v", err)
	}
	nonces, _ := pow.Solve(ch.Algorithm, ch.ChallengeID, ch.Params)
	sol, _, err := g.Solve(ctx, SolveInput{AppKey: appKey, Challenge: ch.Challenge, Nonces: nonces, Origin: origin, ClientIP: ip})
	if err != nil {
		t.Fatalf("solve: %v", err)
	}

	// Malformed intent_hash on verify -> 400 INVALID_REQUEST.
	if _, err := g.Verify(ctx, signedWithIntent(sec.SecretID, sec.SecretKey, clock, appKey, sol.Token, "pay", "req-bad-fmt", "NOT_LOWER_HEX")); code(err) != "INVALID_REQUEST" {
		t.Fatalf("malformed intent_hash: %v", err)
	}
	// Missing intent_hash when token has intent -> 200 INTENT_MISMATCH (does NOT consume token!).
	outNoIntent, err := g.Verify(ctx, signedWithIntent(sec.SecretID, sec.SecretKey, clock, appKey, sol.Token, "pay", "req-missing-intent", ""))
	if err != nil || outNoIntent.Success || outNoIntent.Reason != "INTENT_MISMATCH" {
		t.Fatalf("missing intent_hash on verify: %+v %v", outNoIntent, err)
	}
	// Wrong intent_hash -> 200 INTENT_MISMATCH (still does NOT consume token!).
	outWrongIntent, err := g.Verify(ctx, signedWithIntent(sec.SecretID, sec.SecretKey, clock, appKey, sol.Token, "pay", "req-wrong-intent", otherHash))
	if err != nil || outWrongIntent.Success || outWrongIntent.Reason != "INTENT_MISMATCH" {
		t.Fatalf("wrong intent_hash on verify: %+v %v", outWrongIntent, err)
	}
	// Matching intent_hash -> 200 PASS!
	clock = clock.Add(time.Second)
	outPass, err := g.Verify(ctx, signedWithIntent(sec.SecretID, sec.SecretKey, clock, appKey, sol.Token, "pay", "req-ok-intent", subjectHash))
	if err != nil || !outPass.Success || outPass.Action != "pay" {
		t.Fatalf("matching intent_hash verify: %+v %v", outPass, err)
	}
	// Idempotent replay with identical request_id + intent_hash -> PASS.
	clock = clock.Add(time.Second)
	outReplay, err := g.Verify(ctx, signedWithIntent(sec.SecretID, sec.SecretKey, clock, appKey, sol.Token, "pay", "req-ok-intent", subjectHash))
	if err != nil || !outReplay.Success || outReplay.VerifiedAt != outPass.VerifiedAt {
		t.Fatalf("idempotent replay: %+v %v", outReplay, err)
	}
	// Reusing request_id with changed intent_hash -> 409 IDEMPOTENCY_CONFLICT!
	clock = clock.Add(time.Second)
	if _, err := g.Verify(ctx, signedWithIntent(sec.SecretID, sec.SecretKey, clock, appKey, sol.Token, "pay", "req-ok-intent", otherHash)); code(err) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("changed intent_hash with same request_id must be 409: %v", err)
	}
	// Reusing request_id with omitted intent_hash -> 409 IDEMPOTENCY_CONFLICT!
	clock = clock.Add(time.Second)
	if _, err := g.Verify(ctx, signedWithIntent(sec.SecretID, sec.SecretKey, clock, appKey, sol.Token, "pay", "req-ok-intent", "")); code(err) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("omitted intent_hash with same request_id must be 409: %v", err)
	}
	// New request_id with same token -> 200 TOKEN_CONSUMED.
	clock = clock.Add(time.Second)
	outConsumed, err := g.Verify(ctx, signedWithIntent(sec.SecretID, sec.SecretKey, clock, appKey, sol.Token, "pay", "req-second-spend", subjectHash))
	if err != nil || outConsumed.Success || outConsumed.Reason != "TOKEN_CONSUMED" {
		t.Fatalf("second spend: %+v %v", outConsumed, err)
	}

	// 4. Reverse bidirectional check: token issued WITHOUT intent cannot be verified WITH an intent_hash.
	chPlain, _, err := g.Issue(ctx, IssueInput{AppKey: appKey, Action: "login", Origin: origin, ClientIP: ip})
	if err != nil {
		t.Fatal(err)
	}
	nsPlain, _ := pow.Solve(chPlain.Algorithm, chPlain.ChallengeID, chPlain.Params)
	solPlain, _, err := g.Solve(ctx, SolveInput{AppKey: appKey, Challenge: chPlain.Challenge, Nonces: nsPlain, Origin: origin, ClientIP: ip})
	if err != nil {
		t.Fatal(err)
	}
	outPlainMismatch, err := g.Verify(ctx, signedWithIntent(sec.SecretID, sec.SecretKey, clock, appKey, solPlain.Token, "login", "req-plain-mismatch", subjectHash))
	if err != nil || outPlainMismatch.Success || outPlainMismatch.Reason != "INTENT_MISMATCH" {
		t.Fatalf("plain token verified with intent_hash must be INTENT_MISMATCH: %+v %v", outPlainMismatch, err)
	}
	// Token was not burned by INTENT_MISMATCH, so verifying without intent_hash succeeds.
	outPlainOK, err := g.Verify(ctx, signedWithIntent(sec.SecretID, sec.SecretKey, clock, appKey, solPlain.Token, "login", "req-plain-ok", ""))
	if err != nil || !outPlainOK.Success {
		t.Fatalf("plain token verify without intent_hash: %+v %v", outPlainOK, err)
	}
}

func TestDurableConsumeLedgerFailoverAndRace(t *testing.T) {
	_, conn := testdb.Open(t)
	ctx := context.Background()
	clock := time.Date(2026, 12, 31, 14, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }

	seal := testSealer(t)
	admin := &AppAdmin{Repo: repository.NewAppAdmin(conn), Sealer: seal, Now: now}
	appKey, err := admin.CreateApp(ctx, "durable-app", "")
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://bank.example"
	if _, err := admin.AddOrigin(ctx, appKey, origin); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetAction(ctx, appKey, "withdraw", domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInvisible, Kinds: domain.DefaultKinds,
		Puzzles: 2, Difficulty: 8, DurableConsume: true,
	}); err != nil {
		t.Fatal(err)
	}
	sec, _, err := admin.CreateSecret(ctx, appKey, 0)
	if err != nil {
		t.Fatal(err)
	}

	mr := miniredis.RunT(t)
	rds := redis.New(mr.Addr(), redis.WithIdentity())
	keys, _ := challenge.NewKeyring([]challenge.Key{{ID: "k1", Secret: bytes.Repeat([]byte("d"), 32), Active: true}})
	ledger := repository.NewTokenLedger(conn)
	settings := Settings{
		ChallengeTTL: 2 * time.Minute, TokenTTL: time.Minute, ResultTTL: 10 * time.Minute, ClockSkew: 5 * time.Second,
		MaxDifficulty: 1 << 20, SignatureWindow: 5 * time.Minute,
		ChallengePerIPPerMinute: 1000, SolvePerIPPerMinute: 1000, VerifyPerKeyPerMinute: 1000, AuthFailuresPerIPPerMinute: 60,
		RiskMedium: 30, RiskHigh: 70, HighDifficultyFactor: 4, FallbackDifficultyFactor: 8, FailureWindow: 10 * time.Minute, SliderTolerance: 4,
	}
	g := &Gateway{
		Apps: repository.NewSQLApps(conn, seal), State: repository.NewState(rds), Ledger: ledger,
		Limiter: repository.NewRateLimiter(rds), Keys: keys, Settings: settings, Now: now,
	}
	ip := netip.MustParseAddr("198.51.100.77")

	issueAndSolve := func() string {
		t.Helper()
		ch, _, err := g.Issue(ctx, IssueInput{AppKey: appKey, Action: "withdraw", Origin: origin, ClientIP: ip})
		if err != nil {
			t.Fatal(err)
		}
		ns, _ := pow.Solve(ch.Algorithm, ch.ChallengeID, ch.Params)
		sol, _, err := g.Solve(ctx, SolveInput{AppKey: appKey, Challenge: ch.Challenge, Nonces: ns, Origin: origin, ClientIP: ip})
		if err != nil {
			t.Fatal(err)
		}
		return sol.Token
	}

	tok := issueAndSolve()
	first, err := g.Verify(ctx, signed(sec.SecretID, sec.SecretKey, clock, appKey, tok, "withdraw", "withdraw-req-1"))
	if err != nil || !first.Success || first.VerifiedAt != clock.Unix() || first.Origin != origin {
		t.Fatalf("initial verify: %+v %v", first, err)
	}

	// Simulate catastrophic Redis master failover / full Redis data loss!
	mr.FlushAll()
	clock = clock.Add(15 * time.Second)

	// 1. Retrying the SAME request_id + token replays the exact original PASS from SQL ledger!
	replayed, err := g.Verify(ctx, signed(sec.SecretID, sec.SecretKey, clock, appKey, tok, "withdraw", "withdraw-req-1"))
	if err != nil || !replayed.Success || replayed.VerifiedAt != first.VerifiedAt || replayed.Origin != origin {
		t.Fatalf("post-flush idempotent replay failed: %+v %v", replayed, err)
	}

	// 2. Reusing the SAME request_id with a different token after Redis flush returns 409 IDEMPOTENCY_CONFLICT!
	otherTok := issueAndSolve()
	if _, err := g.Verify(ctx, signed(sec.SecretID, sec.SecretKey, clock, appKey, otherTok, "withdraw", "withdraw-req-1")); code(err) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("post-flush idempotency conflict not detected: %v", err)
	}

	// 3. Attempting to double-spend the SAME token with a NEW request_id after Redis flush returns 200 TOKEN_CONSUMED!
	doubleSpend, err := g.Verify(ctx, signed(sec.SecretID, sec.SecretKey, clock, appKey, tok, "withdraw", "withdraw-req-2"))
	if err != nil || doubleSpend.Success || doubleSpend.Reason != "TOKEN_CONSUMED" {
		t.Fatalf("post-flush double-spend must return TOKEN_CONSUMED: %+v %v", doubleSpend, err)
	}

	// 4. Simulate split-brain Redis race across two replicas sharing the SQL ledger:
	// Both Redis instances hold the unconsumed token record; replica 1 verifies req-A,
	// then replica 2 (whose Redis still thinks the token is unconsumed!) verifies req-B.
	mr2 := miniredis.RunT(t)
	rds2 := redis.New(mr2.Addr(), redis.WithIdentity())
	g2 := &Gateway{
		Apps: repository.NewSQLApps(conn, seal), State: repository.NewState(rds2), Ledger: ledger,
		Limiter: repository.NewRateLimiter(rds2), Keys: keys, Settings: settings, Now: now,
	}
	raceTok := issueAndSolve()
	// Replicate unconsumed token hash into mr2 before consumption, then pre-insert another winner into SQL after Step 2,
	// OR seed mr2 with the unconsumed token and test conflict handling directly:
	detail, _ := admin.AppDetail(ctx, appKey)
	if err := g2.State.PutToken(ctx, detail.ID, hashToken(raceTok), repository.TokenRecord{
		Action: "withdraw", Origin: origin, ExpiresAt: clock.Add(time.Minute).Unix(), Kind: domain.KindInvisible, RiskLevel: "low",
	}, 11*time.Minute); err != nil {
		t.Fatal(err)
	}
	// Suppose replica 1 won the SQL insert just as replica 2 ran State.Consume:
	// Test both normal Step-2 block on g2 AND direct conflict resolution when SQL row already exists!
	winOut, err := g.Verify(ctx, signed(sec.SecretID, sec.SecretKey, clock, appKey, raceTok, "withdraw", "race-req-A"))
	if err != nil || !winOut.Success {
		t.Fatalf("replica 1 verify: %+v %v", winOut, err)
	}
	loseOut, err := g2.Verify(ctx, signed(sec.SecretID, sec.SecretKey, clock, appKey, raceTok, "withdraw", "race-req-B"))
	if err != nil || loseOut.Success || loseOut.Reason != "TOKEN_CONSUMED" {
		t.Fatalf("replica 2 split-brain verify must return TOKEN_CONSUMED: %+v %v", loseOut, err)
	}

	// 4b. Direct unique-constraint race during Step 4 (Ledger.Record conflict):
	// Inject a wrapper or pre-seed via a racing goroutine? Even simpler: test
	// repository.TokenLedger duplicate detection on both (app_id, token_hash) PK
	// and (app_id, request_id) UK directly!
	if err := ledger.Record(ctx, repository.ConsumedToken{
		AppID: detail.ID, TokenHash: hashToken(raceTok), RequestID: "other-req", RequestDigest: strings.Repeat("1", 64),
		Outcome: "PASS:1", ConsumedAt: clock.Unix(), ExpiresAt: clock.Unix() + 600,
	}); !errors.Is(err, domain.ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate on duplicate token_hash, got %v", err)
	}
	if err := ledger.Record(ctx, repository.ConsumedToken{
		AppID: detail.ID, TokenHash: strings.Repeat("2", 64), RequestID: "race-req-A", RequestDigest: strings.Repeat("1", 64),
		Outcome: "PASS:1", ConsumedAt: clock.Unix(), ExpiresAt: clock.Unix() + 600,
	}); !errors.Is(err, domain.ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate on duplicate request_id, got %v", err)
	}

	// 5. DeleteExpired cleans up expired ledger rows while keeping active ones.
	// Current rows expire at clock + 10m + 5s + 60s = clock + 665s.
	if n, err := ledger.DeleteExpired(ctx, clock.Unix()+600); err != nil || n != 0 {
		t.Fatalf("premature DeleteExpired: n=%d err=%v", n, err)
	}
	if n, err := ledger.DeleteExpired(ctx, clock.Unix()+700); err != nil || n != 2 {
		t.Fatalf("expected 2 expired ledger rows deleted, got n=%d err=%v", n, err)
	}
}

func TestPolicySnapshotsAndRollbackViaConsole(t *testing.T) {
	_, conn := testdb.Open(t)
	ctx := repository.WithActor(context.Background(), "admin:ops", "10.0.0.8")
	clock := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }

	seal := testSealer(t)
	repo := repository.NewAppAdmin(conn)
	admin := &AppAdmin{Repo: repo, Sealer: seal, Now: now}
	console := &Console{Admins: repository.NewAdmins(conn), Audit: repo, Now: now}

	appKey, err := admin.CreateApp(ctx, "snapshot-app", "")
	if err != nil {
		t.Fatal(err)
	}
	otherApp, err := admin.CreateApp(ctx, "other-snap-app", "")
	if err != nil {
		t.Fatal(err)
	}

	// Configure baseline policy across all dimensions.
	if _, err := admin.AddOrigin(ctx, appKey, "https://v1.example"); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetAppRisk(ctx, appKey, 25, 65); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetBackground(ctx, appKey, domain.BackgroundProcedural, false); err != nil {
		t.Fatal(err)
	}
	r8 := 12
	if err := admin.SetUI(ctx, appKey, domain.AppUI{Lang: "en", Theme: "dark", Accent: "#112233", Radius: &r8, Texts: map[string]string{"idle": "Verify"}}); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetAction(ctx, appKey, "pay", domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInteractive, Kinds: []string{domain.KindRotate, domain.KindSpatial},
		ClientSelect: true, RequireIntent: true, DurableConsume: true, Puzzles: 6, Difficulty: 4000,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := admin.AddListEntry(ctx, appKey, "203.0.113.10", "block", "baseline-block", 24*time.Hour); err != nil {
		t.Fatal(err)
	}

	// Save baseline snapshot via Console.
	baseSnap, err := console.SavePolicySnapshot(ctx, appKey, "大促基线", "admin:ops", "10.0.0.8", "req-snap-1")
	if err != nil {
		t.Fatalf("SavePolicySnapshot: %v", err)
	}
	if baseSnap.Note != "大促基线" || baseSnap.Actor != "admin:ops" {
		t.Fatalf("unexpected snapshot metadata: %+v", baseSnap)
	}

	// Mutate every single policy dimension drastically.
	if _, err := admin.RemoveOrigin(ctx, appKey, "https://v1.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.AddOrigin(ctx, appKey, "https://v2-broken.example"); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetAppRisk(ctx, appKey, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetBackground(ctx, appKey, domain.BackgroundPhoto, true); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetUI(ctx, appKey, domain.AppUI{}); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetAction(ctx, appKey, "pay", domain.ActionPolicy{
		Enabled: false, Mode: domain.ModeInvisible, Kinds: []string{domain.KindSlider},
		ClientSelect: false, RequireIntent: false, DurableConsume: false, Puzzles: 2, Difficulty: 100,
	}); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetAction(ctx, appKey, "temp_action", domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInvisible, Kinds: []string{domain.KindSlider}, Puzzles: 1, Difficulty: 10,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.RemoveListEntry(ctx, appKey, "203.0.113.10"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := admin.AddListEntry(ctx, appKey, "198.51.100.0/24", "allow", "bad-allow", 0); err != nil {
		t.Fatal(err)
	}

	beforeRB, _ := admin.AppDetail(ctx, appKey)

	// Cross-app rollback must fail with ErrNotFound and leave otherApp untouched.
	if err := console.RollbackPolicySnapshot(ctx, otherApp, baseSnap.ID, "admin:ops", "10.0.0.8", "req-cross"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-app rollback must fail with ErrNotFound: %v", err)
	}

	// Roll back appKey to baseSnap!
	if err := console.RollbackPolicySnapshot(ctx, appKey, baseSnap.ID, "admin:ops", "10.0.0.8", "req-rb-1"); err != nil {
		t.Fatalf("RollbackPolicySnapshot: %v", err)
	}

	restored, err := admin.AppDetail(ctx, appKey)
	if err != nil {
		t.Fatal(err)
	}
	if restored.PolicyVersion != beforeRB.PolicyVersion+1 {
		t.Fatalf("policy version did not increment: got %d, want %d", restored.PolicyVersion, beforeRB.PolicyVersion+1)
	}
	if restored.RiskMedium != 25 || restored.RiskHigh != 65 {
		t.Fatalf("risk thresholds not restored: %d/%d", restored.RiskMedium, restored.RiskHigh)
	}
	if restored.Background.Mode != domain.BackgroundProcedural || restored.Background.Builtin {
		t.Fatalf("background not restored: %+v", restored.Background)
	}
	if restored.UI.Lang != "en" || restored.UI.Theme != "dark" || restored.UI.Accent != "#112233" || restored.UI.Radius == nil || *restored.UI.Radius != 12 || restored.UI.Texts["idle"] != "Verify" {
		t.Fatalf("ui_config not restored: %+v", restored.UI)
	}
	if len(restored.Origins) != 1 || restored.Origins[0] != "https://v1.example" {
		t.Fatalf("origins not restored: %v", restored.Origins)
	}
	if len(restored.Actions) != 1 {
		t.Fatalf("expected 1 restored action (temp_action removed), got %+v", restored.Actions)
	}
	act := restored.Actions[0]
	if act.Action != "pay" || !act.Enabled || act.Mode != domain.ModeInteractive || act.Kinds != "rotate,spatial" ||
		!act.Client || !act.RequireIntent || !act.DurableConsume || act.Puzzles != 6 || act.Difficulty != 4000 {
		t.Fatalf("action not restored completely: %+v", act)
	}
	if len(restored.ListEntries) != 1 || restored.ListEntries[0].CIDR != "203.0.113.10/32" || restored.ListEntries[0].Effect != "block" || restored.ListEntries[0].Remark != "baseline-block" {
		t.Fatalf("ip_list not restored: %+v", restored.ListEntries)
	}

	// Verify automatic pre-rollback snapshot was saved.
	snaps, err := console.ListPolicySnapshots(ctx, appKey)
	if err != nil || len(snaps) != 2 {
		t.Fatalf("expected 2 snapshots (pre-rollback + baseline), got %d %v", len(snaps), err)
	}
	if snaps[0].Note != repository.AutoPreRollbackNote || snaps[0].PolicyVersion != beforeRB.PolicyVersion {
		t.Fatalf("pre-rollback snapshot mismatch: %+v", snaps[0])
	}

	// Verify audit entries for policy.snapshot and policy.rollback.
	for _, op := range []string{"policy.snapshot", "policy.rollback"} {
		recs, total, err := repo.Audit(ctx, repository.AuditQuery{Operation: op, Target: appKey, Limit: 10})
		if err != nil || total != 1 || len(recs) != 1 {
			t.Fatalf("audit %s: total=%d err=%v", op, total, err)
		}
	}

	// Verify pruning cap of 50 snapshots per app.
	for i := 0; i < 55; i++ {
		if _, err := console.SavePolicySnapshot(ctx, appKey, fmt.Sprintf("snap-%d", i), "admin:ops", "10.0.0.8", ""); err != nil {
			t.Fatal(err)
		}
	}
	capped, err := console.ListPolicySnapshots(ctx, appKey)
	if err != nil || len(capped) != repository.MaxPolicySnapshots {
		t.Fatalf("expected %d snapshots after pruning, got %d (%v)", repository.MaxPolicySnapshots, len(capped), err)
	}
	if capped[0].Note != "snap-54" || capped[len(capped)-1].Note != "snap-5" {
		t.Fatalf("unexpected retained range: newest=%q oldest=%q", capped[0].Note, capped[len(capped)-1].Note)
	}
}
