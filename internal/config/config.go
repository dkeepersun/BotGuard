package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/dkeepersun/BotGuard/internal/service/challenge"
	"github.com/dkeepersun/BotGuard/internal/service/sealer"
	"github.com/dkeepersun/BotGuard/internal/store"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
)

// AdminConfig configures the admin console (docs/admin.md). Secrets and the
// DSN come from the environment, never the YAML file.
type AdminConfig struct {
	rest.RestConf
	Redis redis.RedisConf
	// Database defaults to a SQLite file; see store.Config.
	Database store.Config `json:",optional"`
	// MySQL is the setting from before Database, still honoured.
	MySQL LegacyMySQL `json:",optional"`
	// SecretKEK seals new secret pairs and TOTP secrets; same value as the
	// gateway's.
	SecretKEK         string   `json:",optional"`
	SecretKEKPrevious []string `json:",optional"`
	// PublicEndpoint is the gateway URL browsers and SDKs use; it appears in
	// the integration snippets.
	PublicEndpoint string `json:",optional"`
	// GatewayURL is where the console checks the gateway's /readyz.
	GatewayURL string `json:",optional"`
	// CookieSecure marks the session cookie HTTPS-only. Turn it off only for
	// plain-HTTP local use.
	CookieSecure bool `json:",default=true"`
	Session      struct {
		IdleMinutes   int `json:",default=30"`
		AbsoluteHours int `json:",default=8"`
	}
	// TrustedProxies are CIDRs whose X-Forwarded-For is believed.
	TrustedProxies []string `json:",optional"`
	// Cleanup deletes old database rows (docs/admin.md). Only the console
	// runs it: the gateway may hold a read-only database account.
	Cleanup struct {
		Enabled         bool `json:",default=true"`
		IntervalMinutes int  `json:",default=60"`
		// 0 keeps rows forever.
		AuditLogDays      int `json:",default=180"`
		RetiredSecretDays int `json:",default=30"`
		// EventDays keeps solve and verify events in the database.
		EventDays int `json:",default=30"`
	}
	// EventLog moves the events the gateway queues in Redis into the
	// database every IntervalSeconds (docs/admin.md 事件检索). Every
	// console runs it; taking from the queue is atomic.
	EventLog struct {
		Enabled         bool `json:",default=true"`
		IntervalSeconds int  `json:",default=2"`
	}
	// Update looks for new releases for the console's update notice
	// (docs/admin.md 版本更新). Turn Check off where the server cannot or
	// must not reach GitHub; URL may point at a mirror of the same API.
	Update struct {
		Check         bool   `json:",default=true"`
		URL           string `json:",optional"`
		IntervalHours int    `json:",default=6"`
		// OneClick offers the upgrade button where the updater units are
		// installed (deb/rpm and release-tarball installs under systemd).
		OneClick bool `json:",default=true"`
	}
	// Alert watches the deployment and messages the channels set up in the
	// console (docs/deploy.md 告警通知). Without a channel nothing is sent.
	Alert struct {
		Enabled         bool `json:",default=true"`
		IntervalSeconds int  `json:",default=30"`
		// RemindHours repeats an alert that lasts; 0 never does.
		RemindHours int `json:",default=6"`
		// AllowPrivateWebhook lets webhook channels target loopback and
		// private networks; link-local / cloud metadata stays blocked.
		AllowPrivateWebhook bool `json:",default=false"`
	}
}

// LegacyMySQL is the pre-Database configuration block.
type LegacyMySQL struct {
	DataSource string `json:",optional"`
}

func (c AdminConfig) DB() (store.Config, error) { return c.Database.Resolve(c.MySQL.DataSource) }

func (c AdminConfig) Sealer() (*sealer.Sealer, error) {
	if strings.TrimSpace(c.SecretKEK) == "" {
		return nil, nil
	}
	var previous []string
	for _, k := range c.SecretKEKPrevious {
		if k = strings.TrimSpace(k); k != "" {
			previous = append(previous, k)
		}
	}
	return sealer.New(c.SecretKEK, previous...)
}

func (c AdminConfig) Validate() error {
	if _, err := c.DB(); err != nil {
		return fmt.Errorf("Database: %w", err)
	}
	if c.Redis.Host == "" {
		return errors.New("Redis.Host is required")
	}
	if _, err := c.Sealer(); err != nil {
		return fmt.Errorf("SecretKEK: %w", err)
	}
	if c.Cleanup.IntervalMinutes < 5 || c.Cleanup.IntervalMinutes > 1440 {
		return errors.New("Cleanup.IntervalMinutes must be within [5, 1440]")
	}
	if c.EventLog.IntervalSeconds < 1 || c.EventLog.IntervalSeconds > 60 {
		return errors.New("EventLog.IntervalSeconds must be within [1, 60]")
	}
	if c.Alert.IntervalSeconds < 10 || c.Alert.IntervalSeconds > 60 {
		return errors.New("Alert.IntervalSeconds must be within [10, 60]")
	}
	if c.Alert.RemindHours < 0 || c.Alert.RemindHours > 168 {
		return errors.New("Alert.RemindHours must be within [0, 168]")
	}
	if c.Cleanup.AuditLogDays < 0 || c.Cleanup.RetiredSecretDays < 0 || c.Cleanup.EventDays < 0 {
		return errors.New("Cleanup days must not be negative (0 keeps rows forever)")
	}
	if ip := net.ParseIP(c.Host); !c.CookieSecure && (ip == nil || !ip.IsLoopback()) {
		// A non-loopback listener without HTTPS cookies would send sessions
		// in clear text; refuse unless the operator opts in explicitly.
		if os.Getenv("BOTGUARD_ADMIN_INSECURE_COOKIE") != "1" {
			return errors.New("CookieSecure=false needs a loopback Host (or BOTGUARD_ADMIN_INSECURE_COOKIE=1 behind a TLS-less private network)")
		}
	}
	if c.Session.IdleMinutes < 5 || c.Session.IdleMinutes > 720 {
		return errors.New("Session.IdleMinutes must be within [5, 720]")
	}
	if c.Session.AbsoluteHours < 1 || c.Session.AbsoluteHours > 72 {
		return errors.New("Session.AbsoluteHours must be within [1, 72]")
	}
	if c.Update.IntervalHours < 1 || c.Update.IntervalHours > 168 {
		return errors.New("Update.IntervalHours must be within [1, 168]")
	}
	if c.Update.URL != "" {
		if u, err := url.Parse(c.Update.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return errors.New("Update.URL must be an http(s) URL")
		}
	}
	return nil
}

type ChallengeKeyConf struct {
	ID string
	// Secret is standard base64 of at least 32 random bytes, injected via env.
	Secret string
	Active bool `json:",optional"`
}

type GatewayConfig struct {
	rest.RestConf
	Redis redis.RedisConf
	// Database defaults to a SQLite file; see store.Config.
	Database store.Config `json:",optional"`
	// MySQL is the setting from before Database, still honoured.
	MySQL     LegacyMySQL `json:",optional"`
	Challenge struct {
		Keys          []ChallengeKeyConf
		TTLSeconds    int    `json:",default=120"`
		MaxDifficulty uint64 `json:",default=1000000"`
		// Argon2id enables RFC 9106 memory-hard PoW (argon2id-target-v1) for
		// high-risk challenges and apps under attack, bounded by a non-blocking
		// global verification concurrency and memory cap.
		Argon2id struct {
			Enabled       bool   `json:",default=false"`
			MemoryKiB     int    `json:",default=4096"`
			Iterations    int    `json:",default=2"`
			Puzzles       int    `json:",default=4"`
			Difficulty    uint64 `json:",default=4"`
			MaxConcurrent int    `json:",default=0"`
			MaxMemoryMB   int    `json:",default=256"`
		}
	}
	// SecretKEK seals app secret keys at rest: "id:base64(32 bytes)", from env.
	SecretKEK string
	// SecretKEKPrevious are decrypt-only KEKs kept during a KEK rotation.
	SecretKEKPrevious      []string `json:",optional"`
	SignatureWindowSeconds int      `json:",default=300"`
	TokenTTLSeconds        int      `json:",default=60"`
	VerifyResultTTLSeconds int      `json:",default=600"`
	ClockSkewSeconds       int      `json:",default=5"`
	// TrustedProxies are CIDRs whose X-Forwarded-For entries are believed.
	TrustedProxies []string `json:",optional"`
	AppCache       struct {
		TTLSeconds int `json:",default=10"`
		Limit      int `json:",default=10000"`
	}
	RateLimit struct {
		ChallengePerIPPerMinute int `json:",default=120"`
		SolvePerIPPerMinute     int `json:",default=120"`
		VerifyPerKeyPerMinute   int `json:",default=6000"`
		FallbackPerIPPerMinute  int `json:",default=5"`
		// Failed verify signatures per IP before 429 (no secret lookups).
		AuthFailuresPerIPPerMinute int `json:",default=60"`
		// Image challenges per app across all IPs; beyond it they degrade to
		// harder PoW. 0 disables.
		InteractivePerAppPerMinute int `json:",default=6000"`
		// Image challenges per app and client network (IPv4 /24, IPv6 /48);
		// beyond it the network gets 429, so a few networks cannot spend the
		// app quota for everyone. 0 disables.
		InteractivePerPrefixPerMinute int `json:",default=300"`
		// Challenges per client network (IPv4 /24, IPv6 /48) across apps;
		// rotating addresses within one network does not reset it. 0 disables.
		ChallengePerPrefixPerMinute int `json:",default=1200"`
		// Challenges per bgi1 intent_hash per minute before INTENT_HIGH_RATE
		// (+35) and hard 429 at 3x this threshold. 0 disables.
		IntentChallengePerMinute int `json:",default=6"`
	}
	Risk struct {
		MediumThreshold          int `json:",default=30"`
		HighThreshold            int `json:",default=70"`
		HighDifficultyFactor     int `json:",default=4"`
		FallbackDifficultyFactor int `json:",default=8"`
		DegradedDifficultyFactor int `json:",default=8"`
		// Least per-puzzle PoW difficulty when degraded (about 2 s in a browser
		// at the default 8 puzzles), so the degraded path is not nearly free.
		DegradedMinDifficulty int `json:",default=60000"`
		FailureWindowSeconds  int `json:",default=600"`
		// Failed solves from one IP within the window before new challenges
		// answer 429 until they age out. 0 disables.
		FailureBlockThreshold int `json:",default=20"`
		// Failed solves from one network prefix (/24 or /48) before 429. 0 disables.
		PrefixFailureBlockThreshold int `json:",default=60"`
		// Failed solves targeting one bgi1 intent_hash before 429. 0 disables.
		IntentFailureBlockThreshold int `json:",default=10"`
		// Unsolved interactive challenge requests from one IP before adding
		// CHALLENGE_GRINDING (+50) and locking hardest kind, and before 429. 0 disables.
		GrindingEscalateThreshold int `json:",default=5"`
		GrindingBlockThreshold    int `json:",default=12"`
		// Kind ladder (the page's levels): passes in a row per step down,
		// and how long a client's rung lasts after its last solve.
		LadderDowngradePasses int `json:",default=3"`
		LadderWindowSeconds   int `json:",default=1800"`
		// Attack mode per app: this many failed picture challenges within
		// two minutes, at least this share of those answered, raise every
		// risk level one step for AttackHoldSeconds. 0 failures disables it.
		AttackFailures     int `json:",default=100"`
		AttackRatioPercent int `json:",default=70"`
		AttackHoldSeconds  int `json:",default=900"`
		// UnsealedSignalsScore is added when a request sends plain JSON signals
		// without a valid hourly rotating seal from /sdk/v1/signals.js. 0 keeps
		// npm-bundled plain signals unscored; 30 forces them out of low risk.
		UnsealedSignalsScore int `json:",default=0"`
	}
	// EventQueueLimit bounds each app's queue of events waiting for the
	// console to store them in the database; past it the oldest are dropped
	// and counted. 0 queues nothing, so the database gets no events.
	EventQueueLimit int `json:",default=20000"`
	// Monitor writes a per-minute summary to Redis for the admin health page.
	// Instance defaults to hostname:port; RateLimitedPerMinute is the
	// RATE_LIMITED count that records an anomaly (0 never does).
	Monitor struct {
		Instance             string `json:",optional"`
		RateLimitedPerMinute int    `json:",default=300"`
	}
	// PuzzlePool pre-generates PerKind puzzles of every interactive kind.
	// Workers 0 means half the CPUs (at least one); PerKind 0 disables it.
	PuzzlePool struct {
		PerKind int `json:",default=64"`
		Workers int `json:",default=0"`
	}
	Slider struct {
		Tolerance int `json:",default=6"`
	}
	Rotate struct {
		ToleranceDegrees int `json:",default=10"`
	}
}

func (c GatewayConfig) DB() (store.Config, error) { return c.Database.Resolve(c.MySQL.DataSource) }

// Keyring decodes and validates the challenge signing keys.
func (c GatewayConfig) Keyring() (*challenge.Keyring, error) {
	keys := make([]challenge.Key, 0, len(c.Challenge.Keys))
	for _, k := range c.Challenge.Keys {
		secret, err := base64.StdEncoding.DecodeString(k.Secret)
		if err != nil {
			return nil, fmt.Errorf("challenge key %q: secret is not base64", k.ID)
		}
		keys = append(keys, challenge.Key{ID: k.ID, Secret: secret, Active: k.Active})
	}
	return challenge.NewKeyring(keys)
}

func (c GatewayConfig) Sealer() (*sealer.Sealer, error) {
	// Empty entries come from an unset ${BOTGUARD_SECRET_KEK_PREVIOUS}.
	var previous []string
	for _, k := range c.SecretKEKPrevious {
		if k = strings.TrimSpace(k); k != "" {
			previous = append(previous, k)
		}
	}
	return sealer.New(c.SecretKEK, previous...)
}

func (c GatewayConfig) Validate() error {
	if _, err := c.Keyring(); err != nil {
		return err
	}
	if _, err := c.Sealer(); err != nil {
		return fmt.Errorf("SecretKEK: %w", err)
	}
	if _, err := c.DB(); err != nil {
		return fmt.Errorf("Database: %w", err)
	}
	if c.Redis.Host == "" {
		return errors.New("Redis.Host is required")
	}
	inRange := func(name string, v, lo, hi int) error {
		if v < lo || v > hi {
			return fmt.Errorf("%s must be within [%d, %d]", name, lo, hi)
		}
		return nil
	}
	var maxDifficulty error
	if d := c.Challenge.MaxDifficulty; d < 1 || d > 1<<32 {
		// 0 would make every challenge fail with 503 and blame the app policy.
		maxDifficulty = fmt.Errorf("Challenge.MaxDifficulty must be within [1, %d]", uint64(1)<<32)
	}
	var argon2Err error
	if a := c.Challenge.Argon2id; a.Enabled || a.MemoryKiB != 0 || a.Iterations != 0 || a.Puzzles != 0 || a.Difficulty != 0 || a.MaxConcurrent != 0 || a.MaxMemoryMB != 0 {
		var aDiffErr, aMemAlignErr, aCapErr error
		if a.Difficulty < 1 || a.Difficulty > 1<<32 {
			aDiffErr = fmt.Errorf("Challenge.Argon2id.Difficulty must be within [1, %d]", uint64(1)<<32)
		}
		if a.MemoryKiB%4 != 0 {
			aMemAlignErr = errors.New("Challenge.Argon2id.MemoryKiB must be a multiple of 4")
		}
		if a.MaxMemoryMB*1024 < a.MemoryKiB {
			aCapErr = errors.New("Challenge.Argon2id.MaxMemoryMB must be at least MemoryKiB")
		}
		argon2Err = errors.Join(
			inRange("Challenge.Argon2id.MemoryKiB", a.MemoryKiB, 64, 65536),
			aMemAlignErr,
			inRange("Challenge.Argon2id.Iterations", a.Iterations, 1, 16),
			inRange("Challenge.Argon2id.Puzzles", a.Puzzles, 1, 32),
			aDiffErr,
			inRange("Challenge.Argon2id.MaxConcurrent", a.MaxConcurrent, 0, 1024),
			inRange("Challenge.Argon2id.MaxMemoryMB", a.MaxMemoryMB, 1, 65536),
			aCapErr,
		)
	}
	return errors.Join(
		maxDifficulty,
		argon2Err,
		inRange("Challenge.TTLSeconds", c.Challenge.TTLSeconds, 10, 600),
		inRange("TokenTTLSeconds", c.TokenTTLSeconds, 10, 600),
		inRange("VerifyResultTTLSeconds", c.VerifyResultTTLSeconds, 60, 3600),
		inRange("ClockSkewSeconds", c.ClockSkewSeconds, 0, 30),
		inRange("SignatureWindowSeconds", c.SignatureWindowSeconds, 30, 900),
		inRange("AppCache.TTLSeconds", c.AppCache.TTLSeconds, 1, 300),
		inRange("AppCache.Limit", c.AppCache.Limit, 100, 1_000_000),
		inRange("EventQueueLimit", c.EventQueueLimit, 0, 1_000_000),
		inRange("RateLimit.ChallengePerIPPerMinute", c.RateLimit.ChallengePerIPPerMinute, 1, 1_000_000),
		inRange("RateLimit.SolvePerIPPerMinute", c.RateLimit.SolvePerIPPerMinute, 1, 1_000_000),
		inRange("RateLimit.VerifyPerKeyPerMinute", c.RateLimit.VerifyPerKeyPerMinute, 1, 10_000_000),
		inRange("RateLimit.FallbackPerIPPerMinute", c.RateLimit.FallbackPerIPPerMinute, 1, 1000),
		inRange("RateLimit.AuthFailuresPerIPPerMinute", c.RateLimit.AuthFailuresPerIPPerMinute, 1, 100_000),
		inRange("RateLimit.InteractivePerAppPerMinute", c.RateLimit.InteractivePerAppPerMinute, 0, 10_000_000),
		inRange("Risk.MediumThreshold", c.Risk.MediumThreshold, 1, 100),
		inRange("Risk.HighThreshold", c.Risk.HighThreshold, c.Risk.MediumThreshold+1, 101),
		inRange("Risk.HighDifficultyFactor", c.Risk.HighDifficultyFactor, 1, 64),
		inRange("Risk.FallbackDifficultyFactor", c.Risk.FallbackDifficultyFactor, 1, 256),
		inRange("Risk.DegradedDifficultyFactor", c.Risk.DegradedDifficultyFactor, 1, 256),
		inRange("Risk.DegradedMinDifficulty", c.Risk.DegradedMinDifficulty, 1, 1<<32),
		inRange("RateLimit.InteractivePerPrefixPerMinute", c.RateLimit.InteractivePerPrefixPerMinute, 0, 10_000_000),
		inRange("RateLimit.ChallengePerPrefixPerMinute", c.RateLimit.ChallengePerPrefixPerMinute, 0, 10_000_000),
		inRange("RateLimit.IntentChallengePerMinute", c.RateLimit.IntentChallengePerMinute, 0, 100_000),
		inRange("Risk.FailureBlockThreshold", c.Risk.FailureBlockThreshold, 0, 100_000),
		inRange("Risk.PrefixFailureBlockThreshold", c.Risk.PrefixFailureBlockThreshold, 0, 1_000_000),
		inRange("Risk.IntentFailureBlockThreshold", c.Risk.IntentFailureBlockThreshold, 0, 100_000),
		inRange("Risk.GrindingEscalateThreshold", c.Risk.GrindingEscalateThreshold, 0, 10_000),
		inRange("Risk.GrindingBlockThreshold", c.Risk.GrindingBlockThreshold, 0, 100_000),
		inRange("PuzzlePool.PerKind", c.PuzzlePool.PerKind, 0, 1024),
		inRange("Monitor.RateLimitedPerMinute", c.Monitor.RateLimitedPerMinute, 0, 100_000_000),
		inRange("PuzzlePool.Workers", c.PuzzlePool.Workers, 0, 256),
		inRange("Risk.FailureWindowSeconds", c.Risk.FailureWindowSeconds, 60, 86400),
		inRange("Risk.LadderDowngradePasses", c.Risk.LadderDowngradePasses, 1, 100),
		inRange("Risk.AttackFailures", c.Risk.AttackFailures, 0, 10_000_000),
		inRange("Risk.AttackRatioPercent", c.Risk.AttackRatioPercent, 1, 100),
		inRange("Risk.AttackHoldSeconds", c.Risk.AttackHoldSeconds, 60, 86_400),
		inRange("Risk.UnsealedSignalsScore", c.Risk.UnsealedSignalsScore, 0, 100),
		inRange("Risk.LadderWindowSeconds", c.Risk.LadderWindowSeconds, 60, 86400),
		inRange("Slider.Tolerance", c.Slider.Tolerance, 1, 20),
		inRange("Rotate.ToleranceDegrees", c.Rotate.ToleranceDegrees, 2, 20),
	)
}

func Seconds(n int) time.Duration { return time.Duration(n) * time.Second }
