// Package logic implements the challenge, solve and verify use cases.
package logic

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/errx"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/challenge"
	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/clientip"
	"github.com/dkeepersun/BotGuard/internal/service/grid"
	"github.com/dkeepersun/BotGuard/internal/service/intent"
	"github.com/dkeepersun/BotGuard/internal/service/jigsaw"
	"github.com/dkeepersun/BotGuard/internal/service/pow"
	"github.com/dkeepersun/BotGuard/internal/service/risk"
	"github.com/dkeepersun/BotGuard/internal/service/rotate"
	"github.com/dkeepersun/BotGuard/internal/service/signature"
	"github.com/dkeepersun/BotGuard/internal/service/slider"
	"github.com/dkeepersun/BotGuard/internal/service/sliderorbit"
	"github.com/zeromicro/go-zero/core/logx"
)

const (
	tokenPrefix        = "bgt1"
	maxTokenLen        = 256
	rateWindow         = time.Minute
	dimChallenge       = "challenge"
	dimSolve           = "solve"
	dimVerify          = "verify"
	dimAuthFail        = "authfail"
	dimIntentChallenge = "intentchallenge"
	signedPath         = "/v1/verify"
)

type Settings struct {
	ChallengeTTL  time.Duration
	TokenTTL      time.Duration
	ResultTTL     time.Duration
	ClockSkew     time.Duration
	MaxDifficulty uint64
	// SignatureWindow is how far a signed request's timestamp may be from now.
	SignatureWindow time.Duration

	ChallengePerIPPerMinute int
	SolvePerIPPerMinute     int
	VerifyPerKeyPerMinute   int
	// AuthFailuresPerIPPerMinute bounds failed verify signatures per IP;
	// beyond it the IP gets 429 before any secret lookup.
	AuthFailuresPerIPPerMinute int
	FallbackPerIPPerMinute     int
	// InteractivePerAppPerMinute bounds image challenges per app across all
	// addresses; beyond it the app's challenges degrade to harder PoW. Zero
	// disables it.
	InteractivePerAppPerMinute int
	// InteractivePerPrefixPerMinute bounds image challenges per app and
	// client network prefix (IPv4 /24, IPv6 /48); beyond it issuing an image
	// challenge answers 429. Zero disables it.
	InteractivePerPrefixPerMinute int
	// ChallengePerPrefixPerMinute bounds challenges per client network prefix
	// (IPv4 /24, IPv6 /48) across apps; beyond it issuing answers 429. Zero
	// disables it.
	ChallengePerPrefixPerMinute int
	// IntentChallengePerMinute bounds challenges per bgi1 intent_hash before
	// adding INTENT_HIGH_RATE (+35) and answering 429 above 3x. Zero disables it.
	IntentChallengePerMinute int

	// Risk thresholds and the PoW multipliers they trigger.
	RiskMedium               int
	RiskHigh                 int
	HighDifficultyFactor     uint64
	FallbackDifficultyFactor uint64
	// DegradedDifficultyFactor multiplies PoW work when an interactive
	// challenge degrades for lack of image capacity.
	DegradedDifficultyFactor uint64
	// DegradedMinDifficulty is the least per-puzzle difficulty of a degraded
	// challenge, whatever the action's own.
	DegradedMinDifficulty uint64
	FailureWindow         time.Duration
	// FailureBlockThreshold failed solves from one IP within FailureWindow
	// make issuing answer 429 until they age out. Zero disables it.
	FailureBlockThreshold       int
	PrefixFailureBlockThreshold int
	IntentFailureBlockThreshold int
	GrindingEscalateThreshold   int
	GrindingBlockThreshold      int
	// LadderDowngradePasses passes in a row move a client one rung down the
	// kind ladder a page asked for; LadderWindow is how long the rung lasts
	// after the client's last solve.
	LadderDowngradePasses int
	LadderWindow          time.Duration
	// Attack mode: AttackFailures failed picture challenges for one app within
	// two minutes, at least AttackRatioPercent of those it answered, raise
	// every risk level of that app one step for AttackHold. Zero failures
	// disables it.
	AttackFailures     int
	AttackRatioPercent int
	AttackHold         time.Duration
	// UnsealedSignalsScore adds points and UNSEALED_SIGNALS when plain JSON
	// signals arrive without a valid rotating seal; 0 disables it.
	UnsealedSignalsScore int
	// SignalSealKey is the active challenge signing secret from which hourly
	// public /sdk/v1/signals.js seal keys are derived via HKDF-SHA256.
	SignalSealKey []byte

	SliderTolerance int
	// IPHashKey salts the IP tags in console events; empty disables them.
	IPHashKey []byte
	// RotateToleranceDegrees is how far off the rotate answer may be.
	RotateToleranceDegrees int

	// Argon2id memory-hard PoW policy for high-risk and under-attack challenges.
	Argon2idEnabled       bool
	Argon2idMemoryKiB     int
	Argon2idIterations    int
	Argon2idPuzzles       int
	Argon2idDifficulty    uint64
	Argon2idMaxConcurrent int
	Argon2idMaxMemoryMB   int
}

type Gateway struct {
	Apps  repository.AppStore
	State *repository.State
	// Ledger persists consumed tokens in SQL for actions with DurableConsume;
	// nil falls back to Redis-only.
	Ledger *repository.TokenLedger
	// Stats feeds the admin console; nil disables it.
	Stats    *repository.Stats
	Limiter  *repository.RateLimiter
	Keys     *challenge.Keyring
	Settings Settings
	Now      func() time.Time
	// Puzzles and Clicks generate challenges; nil uses crypto-seeded generators.
	Puzzles func() (slider.Puzzle, error)
	Orbits  func() (sliderorbit.Puzzle, error)
	Clicks  func(kind string) (click.Puzzle, error)
	Rotates func() (rotate.Puzzle, error)
	Jigsaws func() (jigsaw.Puzzle, error)
	Grids   func(kind string) (grid.Puzzle, error)
	// puzzleSlots bounds concurrent image generation; created lazily.
	puzzleSlots chan struct{}
	slotsOnce   sync.Once
	// pool holds pre-generated puzzles; nil generates every one on demand.
	pool *puzzlePool
	// Monitor counts degraded challenges for the health page; nil is off.
	Monitor *Monitor
	// Backgrounds picks each app's picture source; nil draws procedural
	// pictures only.
	Backgrounds *Backgrounds
	// PowLimiter bounds concurrent Argon2id PoW verifications and scratch RAM;
	// nil initializes a default limiter lazily from Settings.
	PowLimiter     *pow.VerifierLimiter
	defaultLimiter *pow.VerifierLimiter
	limiterOnce    sync.Once
}

func (g *Gateway) limit(ctx context.Context, dim, subject string, quota int) error {
	ok, retry, err := g.Limiter.Allow(ctx, dim, subject, quota, rateWindow)
	if err != nil {
		logx.WithContext(ctx).Errorf("rate limiter %s: %v", dim, err)
		return errx.ErrUnavailable
	}
	if !ok {
		return errx.RateLimited(retry)
	}
	return nil
}

// app returns the enabled app or a contract error; storage failures are 503.
func (g *Gateway) app(ctx context.Context, appKey string) (*domain.App, error) {
	app, err := g.Apps.AppByKey(ctx, appKey)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, errx.ErrAppForbidden
	}
	if err != nil {
		logx.WithContext(ctx).Errorf("app lookup: %v", err)
		return nil, errx.ErrUnavailable
	}
	if !app.Enabled {
		return nil, errx.ErrAppForbidden
	}
	return app, nil
}

// appPeeker is implemented by stores that can answer from cache alone.
type appPeeker interface {
	PeekApp(appKey string) (*domain.App, bool)
}

// cachedOrigin returns origin when an already-cached app allows it, so errors
// raised before the app lookup (rate limits, broken challenges) still carry
// CORS headers. It never queries storage, keeping those paths cheap.
func (g *Gateway) cachedOrigin(appKey, rawOrigin string) string {
	peeker, ok := g.Apps.(appPeeker)
	if !ok {
		return ""
	}
	origin, ok := domain.NormalizeOrigin(rawOrigin)
	if !ok {
		return ""
	}
	if app, ok := peeker.PeekApp(appKey); ok && app.Enabled && app.AllowsOrigin(origin) {
		return origin
	}
	return ""
}

// Tokens embed the public app key so a token from another app is rejected
// as APP_MISMATCH without a Redis lookup.
func newToken(appKey string) (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return tokenPrefix + "." + appKey + "." + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func exactBucketDigest(ip netip.Addr) string {
	if !ip.IsValid() {
		return ""
	}
	b := clientip.Bucket(ip)
	if b == "" || b == "unknown" {
		return ""
	}
	sum := sha256.Sum256([]byte("bg-exact-ip-v1\x00" + b))
	return hex.EncodeToString(sum[:8])
}

// tokenApp returns the app key embedded in a well-formed token.
func tokenApp(token string) (string, bool) {
	if len(token) > maxTokenLen {
		return "", false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != tokenPrefix || !domain.ValidAppKey(parts[1]) {
		return "", false
	}
	if b, err := base64.RawURLEncoding.DecodeString(parts[2]); err != nil || len(b) != 32 {
		return "", false
	}
	return parts[1], true
}

// VerifyInput carries the signature headers and the exact body bytes that
// were signed, alongside the decoded fields.
type VerifyInput struct {
	ClientIP  netip.Addr
	SecretID  string
	Timestamp string
	Nonce     string
	Signature string
	Body      []byte

	AppKey    string
	Token     string
	Action    string
	RequestID string
	// UserIP is the optional visitor IP reported by the business server in
	// client_ip. UserIPRaw is the raw string from JSON, parsed after field
	// validation when UserIP is unset.
	UserIP     netip.Addr
	UserIPRaw  string
	IntentHash string
}

type VerifyOutput struct {
	Success    bool   `json:"success"`
	Reason     string `json:"reason,omitempty"`
	AppKey     string `json:"app_key,omitempty"`
	Action     string `json:"action,omitempty"`
	VerifiedAt int64  `json:"verified_at,omitempty"`
	// How the token was earned; additive fields, ignored by older SDKs.
	ChallengeKind string   `json:"challenge_kind,omitempty"`
	RiskLevel     string   `json:"risk_level,omitempty"`
	RiskReasons   []string `json:"risk_reasons,omitempty"`
	// Origin is the page origin the token was earned on. Apps allowing
	// wildcard or any origin can check it against their own list.
	Origin string `json:"origin,omitempty"`
}

// authenticate checks a BG1-HMAC-SHA256 signature. Cheap format and clock
// checks run first; the nonce is recorded only after the signature verifies,
// so unauthenticated callers cannot burn nonces. Unknown secret_id and bad
// signature share one error so secret ids cannot be probed.
func (g *Gateway) authenticate(ctx context.Context, in VerifyInput) (*domain.SecretPair, error) {
	ts, err := strconv.ParseInt(in.Timestamp, 10, 64)
	if !domain.ValidSecretID(in.SecretID) || err != nil || !signature.ValidNonce(in.Nonce) || !signature.ValidSignature(in.Signature) {
		return nil, errx.ErrUnauthorized
	}
	now := g.Now()
	window := int64(g.Settings.SignatureWindow / time.Second)
	if d := now.Unix() - ts; d > window || d < -window {
		return nil, errx.ErrTimestampExpired
	}
	pair, err := g.Apps.SecretPair(ctx, in.SecretID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, errx.ErrUnauthorized
	}
	if err != nil {
		logx.WithContext(ctx).Errorf("secret pair lookup: %v", err)
		return nil, errx.ErrUnavailable
	}
	if !pair.Usable(now) {
		return nil, errx.ErrUnauthorized
	}
	canonical := signature.Canonical("POST", signedPath, ts, in.Nonce, in.Body)
	if !signature.Equal(pair.SecretKey, canonical, in.Signature) {
		return nil, errx.ErrUnauthorized
	}
	// Keep nonces for the whole window on both sides of now, plus the clock
	// skew between replicas.
	fresh, err := g.State.MarkNonce(ctx, in.SecretID, in.Nonce, 2*g.Settings.SignatureWindow+g.Settings.ClockSkew)
	if err != nil {
		logx.WithContext(ctx).Errorf("mark nonce: %v", err)
		return nil, errx.ErrUnavailable
	}
	if !fresh {
		return nil, errx.ErrNonceReused
	}
	return pair, nil
}

// Verify authenticates the caller and checks the app before reading any
// idempotency record, so a revoked secret or disabled app is never masked by a
// cached pass. Token problems are 200 rejections; caller problems are 4xx.
func (g *Gateway) Verify(ctx context.Context, in VerifyInput) (out *VerifyOutput, err error) {
	var appID int64
	defer func() {
		if appID == 0 {
			return
		}
		if err != nil {
			g.record(ctx, appID, []string{"verify_error", "verify_error:" + errCode(err)}, nil)
			return
		}
		ev := &repository.Event{Type: repository.EventVerify, Action: in.Action, RequestID: in.RequestID, IP: g.ipTag(in.ClientIP)}
		fields := []string{"verify"}
		if out.Success {
			ev.Result, ev.Kind, ev.Level, ev.Reasons = "pass", out.ChallengeKind, out.RiskLevel, out.RiskReasons
			fields = append(fields, "verify_pass", "verify_pass:"+out.ChallengeKind)
		} else {
			ev.Result = out.Reason
			fields = append(fields, "verify_reject", "verify_reject:"+out.Reason)
		}
		g.record(ctx, appID, fields, ev)
	}()
	if !domain.ValidAppKey(in.AppKey) || !domain.ValidAction(in.Action) || !domain.ValidRequestID(in.RequestID) {
		return nil, errx.InvalidRequest("app_key、action 或 request_id 格式错误")
	}
	if in.UserIP.IsValid() {
		if in.UserIP.Zone() != "" {
			return nil, errx.InvalidRequest("client_ip 格式错误")
		}
		in.UserIP = in.UserIP.Unmap()
	} else if in.UserIPRaw != "" {
		if len(in.UserIPRaw) > 64 {
			return nil, errx.InvalidRequest("client_ip 格式错误")
		}
		addr, perr := netip.ParseAddr(in.UserIPRaw)
		if perr != nil || addr.Zone() != "" {
			return nil, errx.InvalidRequest("client_ip 格式错误")
		}
		in.UserIP = addr.Unmap()
	}
	if in.IntentHash != "" && !intent.ValidHash(in.IntentHash) {
		return nil, errx.InvalidRequest("intent_hash 格式错误")
	}
	// Unknown secret ids miss every cache, so an IP that keeps failing
	// authentication is cut off before it can turn into MySQL queries.
	// Zero disables the limit (tests and embedded use; config requires >= 1).
	ipBucket, authLimit := clientip.Bucket(in.ClientIP), g.Settings.AuthFailuresPerIPPerMinute
	if authLimit > 0 {
		fails, retry, err := g.Limiter.Count(ctx, dimAuthFail, ipBucket, authLimit, rateWindow)
		if err != nil {
			logx.WithContext(ctx).Errorf("rate limiter %s: %v", dimAuthFail, err)
			return nil, errx.ErrUnavailable
		}
		if fails >= int64(authLimit) {
			return nil, errx.RateLimited(retry)
		}
	}
	pair, err := g.authenticate(ctx, in)
	// Clock errors are rejected before any lookup and must stay visible as
	// TIMESTAMP_EXPIRED, so only signature failures count.
	if authLimit > 0 && errors.Is(err, errx.ErrUnauthorized) {
		if _, _, lerr := g.Limiter.Take(ctx, dimAuthFail, ipBucket, authLimit, rateWindow); lerr != nil {
			logx.WithContext(ctx).Errorf("rate limiter %s: %v", dimAuthFail, lerr)
		}
	}
	if err != nil {
		return nil, err
	}
	app, err := g.app(ctx, in.AppKey)
	if err != nil {
		return nil, err
	}
	if app.ID != pair.AppID {
		return nil, errx.ErrAppForbidden
	}
	appID = app.ID
	if err := g.limit(ctx, dimVerify, pair.SecretID, g.Settings.VerifyPerKeyPerMinute); err != nil {
		return nil, err
	}

	tokenHash := hashToken(in.Token)
	forced := ""
	if owner, ok := tokenApp(in.Token); !ok {
		forced = repository.ReasonInvalid
	} else if owner != app.AppKey {
		forced = repository.ReasonApp
	}
	act, hasAct := app.Actions[in.Action]
	rejectExact := hasAct && act.RejectExactIPChange
	userPrefix := ""
	userExact := ""
	digestInput := strconv.FormatInt(app.ID, 10) + "|" + in.Action + "|" + tokenHash
	if in.UserIP.IsValid() {
		userPrefix = clientip.Prefix(in.UserIP)
		userExact = exactBucketDigest(in.UserIP)
		digestInput += "|" + userPrefix + "|exact:" + userExact
	}
	if in.IntentHash != "" {
		digestInput += "|intent:" + in.IntentHash
	}
	digest := sha256.Sum256([]byte(digestInput))
	reqDigest := hex.EncodeToString(digest[:])
	nowUnix := g.Now().Unix()

	durable := g.Ledger != nil && hasAct && act.DurableConsume
	if durable {
		stored, lerr := g.Ledger.ByRequestID(ctx, app.ID, in.RequestID)
		if lerr != nil && !errors.Is(lerr, domain.ErrNotFound) {
			logx.WithContext(ctx).Errorf("token ledger lookup by request_id: %v", lerr)
			return nil, errx.ErrUnavailable
		}
		if stored != nil {
			if stored.RequestDigest != reqDigest {
				return nil, errx.ErrIdempotency
			}
			return parseVerifyOutcome(app.AppKey, in.Action, stored.Outcome)
		}
		if forced == "" {
			byTok, lerr := g.Ledger.ByTokenHash(ctx, app.ID, tokenHash)
			if lerr != nil && !errors.Is(lerr, domain.ErrNotFound) {
				logx.WithContext(ctx).Errorf("token ledger lookup by token_hash: %v", lerr)
				return nil, errx.ErrUnavailable
			}
			if byTok != nil {
				forced = repository.ReasonConsumed
			}
		}
	}

	outcome, _, err := g.State.Consume(ctx, repository.ConsumeInput{
		AppID:           app.ID,
		RequestID:       in.RequestID,
		RequestDigest:   reqDigest,
		TokenHash:       tokenHash,
		Action:          in.Action,
		UserPrefix:      userPrefix,
		UserExactBucket: userExact,
		RejectExactIP:   rejectExact,
		IntentHash:      in.IntentHash,
		AllowedOrigins:  app.Origins,
		Forced:          forced,
		Now:             nowUnix,
		ResultTTL:       g.Settings.ResultTTL,
	})
	if errors.Is(err, repository.ErrIdempotencyConflict) {
		return nil, errx.ErrIdempotency
	}
	if err != nil {
		logx.WithContext(ctx).Errorf("consume token: %v", err)
		return nil, errx.ErrUnavailable
	}

	if durable && strings.HasPrefix(outcome, repository.PassPrefix) {
		expUnix := nowUnix + int64(max(g.Settings.TokenTTL, g.Settings.ResultTTL)/time.Second) + int64(g.Settings.ClockSkew/time.Second) + 60
		recErr := g.Ledger.Record(ctx, repository.ConsumedToken{
			AppID:         app.ID,
			TokenHash:     tokenHash,
			RequestID:     in.RequestID,
			RequestDigest: reqDigest,
			Outcome:       outcome,
			ConsumedAt:    nowUnix,
			ExpiresAt:     expUnix,
		})
		if errors.Is(recErr, domain.ErrDuplicate) {
			byReq, rerr := g.Ledger.ByRequestID(ctx, app.ID, in.RequestID)
			if rerr != nil && !errors.Is(rerr, domain.ErrNotFound) {
				logx.WithContext(ctx).Errorf("token ledger conflict re-read request_id: %v", rerr)
				return nil, errx.ErrUnavailable
			}
			if byReq != nil {
				if byReq.RequestDigest != reqDigest {
					return nil, errx.ErrIdempotency
				}
				outcome = byReq.Outcome
			} else {
				byTok, terr := g.Ledger.ByTokenHash(ctx, app.ID, tokenHash)
				if terr != nil && !errors.Is(terr, domain.ErrNotFound) {
					logx.WithContext(ctx).Errorf("token ledger conflict re-read token_hash: %v", terr)
					return nil, errx.ErrUnavailable
				}
				if byTok != nil && byTok.RequestID != in.RequestID {
					if serr := g.State.StoreOutcome(ctx, app.ID, in.RequestID, reqDigest, repository.ReasonConsumed, g.Settings.ResultTTL); serr != nil {
						logx.WithContext(ctx).Errorf("overwrite redis outcome after ledger conflict: %v", serr)
						return nil, errx.ErrUnavailable
					}
					outcome = repository.ReasonConsumed
				} else if byTok != nil {
					if byTok.RequestDigest != reqDigest {
						return nil, errx.ErrIdempotency
					}
					outcome = byTok.Outcome
				}
			}
		} else if recErr != nil {
			logx.WithContext(ctx).Errorf("record consumed token: %v", recErr)
			return nil, errx.ErrUnavailable
		}
	}

	return parseVerifyOutcome(app.AppKey, in.Action, outcome)
}

func parseVerifyOutcome(appKey, action, outcome string) (*VerifyOutput, error) {
	if rest, ok := strings.CutPrefix(outcome, repository.PassPrefix); ok {
		// verified_at:kind:level:reasons:origin. Older stored results stop
		// after reasons or verified_at, and kind and later may be empty.
		parts := strings.SplitN(rest, ":", 5)
		at, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			return nil, errx.ErrUnavailable
		}
		out := &VerifyOutput{Success: true, AppKey: appKey, Action: action, VerifiedAt: at}
		if len(parts) >= 4 {
			out.ChallengeKind, out.RiskLevel = parts[1], parts[2]
			if parts[3] != "" {
				out.RiskReasons = strings.Split(parts[3], ",")
			}
		}
		if len(parts) == 5 {
			out.Origin = parts[4]
		}
		return out, nil
	}
	return &VerifyOutput{Success: false, Reason: outcome}, nil
}

const maxSealedSignalsLen = 4096

func (g *Gateway) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *Gateway) sealRootSecret() []byte {
	if len(g.Settings.SignalSealKey) > 0 {
		return g.Settings.SignalSealKey
	}
	if g.Keys == nil {
		return nil
	}
	// Fallback for tests that construct Gateway with Keys alone: deterministic
	// 32-byte PRF output of the active challenge key, never used to sign real
	// challenges (real challenges always have non-empty fields).
	signed, err := g.Keys.Sign(challenge.Payload{}, nil)
	if err != nil {
		return nil
	}
	parts := strings.Split(signed, ".")
	if len(parts) != 4 {
		return nil
	}
	mac, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil || len(mac) != 32 {
		return nil
	}
	return mac
}

func (g *Gateway) sealKeyForHour(unixHour int64) ([]byte, bool) {
	secret := g.sealRootSecret()
	if len(secret) == 0 {
		return nil, false
	}
	info := "botguard sdk signal seal v1\x00" + strconv.FormatInt(unixHour, 10)
	key, err := hkdf.Key(sha256.New, secret, nil, info, 32)
	if err != nil {
		return nil, false
	}
	return key, true
}

// SignalSeal returns the current Unix-hour bucket and its one-way HKDF-derived
// public SDK signal sealing key (64 hex chars) for /sdk/v1/signals.js.
func (g *Gateway) SignalSeal() (bucket string, keyHex string) {
	b, k, _ := g.SignalSealWithTime()
	return b, k
}

// SignalSealWithTime returns the current Unix-hour bucket, its HKDF-derived
// public SDK sealing key, and the server Unix timestamp in seconds.
func (g *Gateway) SignalSealWithTime() (bucket string, keyHex string, ts int64) {
	if g == nil {
		return "", "", 0
	}
	nowUnix := g.now().Unix()
	unixHour := nowUnix / 3600
	key, ok := g.sealKeyForHour(unixHour)
	if !ok {
		return "", "", 0
	}
	return strconv.FormatInt(unixHour, 10), hex.EncodeToString(key), nowUnix
}

// OpenSealedSignals verifies and decrypts v1.<bucket>.<nonce>.<cipher>.<mac> or
// v2.<bucket>.<ts>.<nonce>.<cipher>.<mac> on /v1/challenges (empty challengeID).
func (g *Gateway) OpenSealedSignals(sealed, appKey, action string) (*risk.Signals, bool) {
	return g.OpenSealedSignalsFor(sealed, appKey, action, "")
}

// OpenSealedSignalsFor verifies and decrypts both v1 and v2 sealed signal
// envelopes. v2 enforces a stateless 60 s client-timestamp replay window (zero
// Redis writes) and binds challengeID in the HMAC tag on /v1/solutions so a
// sealed payload captured on /v1/challenges or another challenge cannot be replayed.
func (g *Gateway) OpenSealedSignalsFor(sealed, appKey, action, challengeID string) (*risk.Signals, bool) {
	sig, _, ok := g.openSealedSignalsFor(sealed, appKey, action, challengeID)
	return sig, ok
}

func (g *Gateway) openSealedSignalsFor(sealed, appKey, action, challengeID string) (*risk.Signals, int, bool) {
	if len(sealed) == 0 || len(sealed) > maxSealedSignalsLen {
		return nil, 0, false
	}
	parts := strings.Split(sealed, ".")
	var (
		ver       = parts[0]
		verNum    int
		bucketStr string
		nonceB64  string
		cipherB64 string
		macB64    string
		header    string
	)
	nowUnix := g.now().Unix()
	switch {
	case ver == "v1" && len(parts) == 5:
		verNum = 1
		bucketStr, nonceB64, cipherB64, macB64 = parts[1], parts[2], parts[3], parts[4]
		header = parts[0] + "." + parts[1] + "." + parts[2] + "." + parts[3]
	case ver == "v2" && len(parts) == 6:
		verNum = 2
		bucketStr = parts[1]
		ts, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil || strconv.FormatInt(ts, 10) != parts[2] {
			return nil, 0, false
		}
		skew := max(int64(5), int64(g.Settings.ClockSkew/time.Second))
		if d := nowUnix - ts; d > 60+skew || d < -(60+skew) {
			return nil, 0, false
		}
		nonceB64, cipherB64, macB64 = parts[3], parts[4], parts[5]
		header = parts[0] + "." + parts[1] + "." + parts[2] + "." + parts[3] + "." + parts[4]
	default:
		return nil, 0, false
	}
	bucketHour, err := strconv.ParseInt(bucketStr, 10, 64)
	if err != nil || strconv.FormatInt(bucketHour, 10) != bucketStr {
		return nil, 0, false
	}
	curHour := nowUnix / 3600
	if bucketHour < curHour-24 || bucketHour > curHour+1 {
		return nil, 0, false
	}
	key, ok := g.sealKeyForHour(bucketHour)
	if !ok {
		return nil, 0, false
	}
	nonce, err := base64.RawURLEncoding.DecodeString(nonceB64)
	if err != nil || len(nonce) != 12 {
		return nil, 0, false
	}
	cipherText, err := base64.RawURLEncoding.DecodeString(cipherB64)
	if err != nil || len(cipherText) == 0 {
		return nil, 0, false
	}
	gotMAC, err := base64.RawURLEncoding.DecodeString(macB64)
	if err != nil || len(gotMAC) != 32 {
		return nil, 0, false
	}
	macH := hmac.New(sha256.New, key)
	if ver == "v2" {
		_, _ = fmt.Fprintf(macH, "bg-seal-mac-v2\x00%s\x00%d:%s\x00%d:%s\x00%d:%s",
			header, len(appKey), appKey, len(action), action, len(challengeID), challengeID)
	} else {
		_, _ = fmt.Fprintf(macH, "bg-seal-mac\x00%s\x00%d:%s\x00%d:%s",
			header, len(appKey), appKey, len(action), action)
	}
	if !hmac.Equal(gotMAC, macH.Sum(nil)) {
		return nil, 0, false
	}
	plain := make([]byte, len(cipherText))
	var blockIn [28]byte
	copy(blockIn[:12], "bg-seal-enc\x00")
	copy(blockIn[12:24], nonce)
	for off, counter := 0, uint32(0); off < len(cipherText); off, counter = off+32, counter+1 {
		binary.BigEndian.PutUint32(blockIn[24:28], counter)
		streamH := hmac.New(sha256.New, key)
		streamH.Write(blockIn[:])
		stream := streamH.Sum(nil)
		end := min(len(cipherText), off+32)
		for i := off; i < end; i++ {
			plain[i] = cipherText[i] ^ stream[i-off]
		}
	}
	var sig risk.Signals
	if err := json.Unmarshal(plain, &sig); err != nil {
		return nil, 0, false
	}
	return &sig, verNum, true
}
