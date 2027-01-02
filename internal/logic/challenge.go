package logic

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/errx"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/challenge"
	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/clickicon"
	"github.com/dkeepersun/BotGuard/internal/service/clickshape"
	"github.com/dkeepersun/BotGuard/internal/service/clicktext"
	"github.com/dkeepersun/BotGuard/internal/service/clientip"
	"github.com/dkeepersun/BotGuard/internal/service/clock"
	"github.com/dkeepersun/BotGuard/internal/service/gaborpop"
	"github.com/dkeepersun/BotGuard/internal/service/gestalt"
	"github.com/dkeepersun/BotGuard/internal/service/grid"
	"github.com/dkeepersun/BotGuard/internal/service/gridcount"
	"github.com/dkeepersun/BotGuard/internal/service/hybridpop"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/intent"
	"github.com/dkeepersun/BotGuard/internal/service/jigsaw"
	"github.com/dkeepersun/BotGuard/internal/service/mirror"
	"github.com/dkeepersun/BotGuard/internal/service/motion"
	"github.com/dkeepersun/BotGuard/internal/service/pow"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
	"github.com/dkeepersun/BotGuard/internal/service/risk"
	"github.com/dkeepersun/BotGuard/internal/service/rotate"
	"github.com/dkeepersun/BotGuard/internal/service/shadowanomaly"
	"github.com/dkeepersun/BotGuard/internal/service/slider"
	"github.com/dkeepersun/BotGuard/internal/service/sliderorbit"
	"github.com/dkeepersun/BotGuard/internal/service/slitscan"
	"github.com/dkeepersun/BotGuard/internal/service/spatial"
	"github.com/dkeepersun/BotGuard/internal/service/spatial3d"
	"github.com/dkeepersun/BotGuard/internal/service/traceend"
	"github.com/zeromicro/go-zero/core/logx"
)

const (
	dimFallback = "fallback"
	// dimAppInteractive counts interactive challenges per app.
	dimAppInteractive = "appinteractive"
	// dimPrefixInteractive counts interactive challenges per app and client
	// network prefix (clientip.Prefix).
	dimPrefixInteractive = "prefixinteractive"
	// dimChallengePrefix counts challenges per client network prefix, across
	// apps: many addresses from one network cost like one.
	dimChallengePrefix = "challengeprefix"

	// minHumanSolve is the least time between issuing a multi-step image challenge
	// and its answer that a person needs to see the picture and act on it.
	// 1-Tap intuition challenges (targets == 1) use a faster 500 ms floor.
	minHumanSolve       = 800 * time.Millisecond
	minOneTapHumanSolve = 500 * time.Millisecond
	// maxClickPathPoints bounds downsampled pointer path samples on click/grid answers.
	maxClickPathPoints = 200
)

var errIPForbidden = errx.New(http.StatusForbidden, "IP_FORBIDDEN", "当前网络已被限制访问")

func (g *Gateway) powLimiter() *pow.VerifierLimiter {
	if g.PowLimiter != nil {
		return g.PowLimiter
	}
	g.limiterOnce.Do(func() {
		g.defaultLimiter = pow.NewVerifierLimiter(g.Settings.Argon2idMaxConcurrent, int64(g.Settings.Argon2idMaxMemoryMB)*1024)
	})
	return g.defaultLimiter
}

func (g *Gateway) riskThresholds(app *domain.App) (medium, high int) {
	if app != nil && app.RiskMedium > 0 && app.RiskHigh > app.RiskMedium {
		return app.RiskMedium, app.RiskHigh
	}
	return g.Settings.RiskMedium, g.Settings.RiskHigh
}

// failSubject is the failure-counter subject for a whole network prefix; the
// bare IP bucket is the other one.
func failSubject(prefix string) string { return "net:" + prefix }

func intentFailSubject(appID int64, intentHash string) string {
	return "intent:" + strconv.FormatInt(appID, 10) + ":" + intentHash
}

func shortEnvDigest(tag, val string) string {
	if val == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("bg-env-" + tag + "\x00" + val))
	return hex.EncodeToString(sum[:8])
}

func cleanClientHints(ua, platform, mobile string) string {
	u, p, m := strings.TrimSpace(ua), strings.TrimSpace(platform), strings.TrimSpace(mobile)
	if u == "" && p == "" && m == "" {
		return ""
	}
	return u + "\x00" + p + "\x00" + m
}

// sealedState travels inside the signed challenge, encrypted: the browser
// carries it back on solve but can neither read nor change it.
type sealedState struct {
	X       int            `json:"x,omitempty"`
	XF      float64        `json:"xf,omitempty"`
	Targets []click.Target `json:"t,omitempty"`
	// Swap is the jigsaw answer: the two swapped tiles.
	Swap []int `json:"w,omitempty"`
	// Grid is the grid kinds' geometry and the cells to select.
	Grid    *gridState `json:"g,omitempty"`
	Score   int        `json:"s"`
	Reasons []string   `json:"r,omitempty"`
	// Ladder is set when the page asked for a kind ladder: the solve then
	// moves the client's rung.
	Ladder bool `json:"l,omitempty"`
	// What the gateway saw at issue, compared on solve: the pointer the
	// widget was activated with, the client's network prefix and the issue
	// time in unix milliseconds. Challenges from older gateways lack them.
	Pointer     string `json:"p,omitempty"`
	Prefix      string `json:"n,omitempty"`
	ExactBucket string `json:"b,omitempty"`
	UAHash      string `json:"u,omitempty"`
	TLSHash     string `json:"f,omitempty"`
	CHHash      string `json:"c,omitempty"`
	Sealed      bool   `json:"z,omitempty"`
	SealVer     int    `json:"v,omitempty"`
	Round       int    `json:"d,omitempty"`
	Lang        string `json:"m,omitempty"`
	IssuedMs    int64  `json:"i,omitempty"`
	IntentHash  string `json:"h,omitempty"`
}

func (s sealedState) answerX() float64 {
	if s.XF > 0 {
		return s.XF
	}
	return float64(s.X)
}

type gridState struct {
	Width  int   `json:"w"`
	Height int   `json:"h"`
	Rows   int   `json:"r"`
	Cols   int   `json:"c"`
	Cells  []int `json:"a"`
}

type IssueInput struct {
	AppKey   string
	Action   string
	Intent   string
	Origin   string
	ClientIP netip.Addr
	HeaderUA string
	// Signals is nil when the client sent none; SignalsSealed, when valid,
	// overrides Signals with the unsealed payload.
	Signals       *risk.Signals
	SignalsSealed string
	Fallback      bool
	// Trusted-proxy TLS fingerprint, ASN class, and browser Client Hints / Fetch headers.
	TLSFingerprint  string
	ASNClass        string
	SecCHUA         string
	SecCHUAPlatform string
	SecCHUAMobile   string
	SecFetchMode    string
	// Select is the page's requested kinds or ladder; zero leaves the
	// choice to the action policy.
	Select Selection
	// Lang is the page's language tag; prompts come back in the nearest
	// supported language (package prompt), Simplified Chinese when empty.
	Lang string
	// Widget is the version the browser widget reports, empty before 0.3.0.
	// It only feeds the console's count of outdated widgets: a script can
	// leave it out as easily as an old widget, so it never picks the kind.
	Widget string
}

type SliderRender struct {
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Background string `json:"background"`
	Piece      string `json:"piece"`
	PieceY     int    `json:"piece_y"`
	PieceSize  int    `json:"piece_size"`
}

type RotateRender struct {
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Background string `json:"background"`
	Disc       string `json:"disc"`
	CX         int    `json:"cx"`
	CY         int    `json:"cy"`
	Radius     int    `json:"radius"`
	Track      int    `json:"track"`
}

type OrbitRender struct {
	Width      int        `json:"width"`
	Height     int        `json:"height"`
	Background string     `json:"background"`
	Piece      string     `json:"piece"`
	PieceSize  int        `json:"piece_size"`
	Track      int        `json:"track"`
	P0         [2]float64 `json:"p0"`
	P1         [2]float64 `json:"p1"`
	P2         [2]float64 `json:"p2"`
	Theta0     float64    `json:"theta0"`
	Omega      float64    `json:"omega"`
}

type ClickRender struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Image  string `json:"image"`
	Prompt string `json:"prompt"`
	// PromptImage shows the targets as pictures (click_icon).
	PromptImage string `json:"prompt_image,omitempty"`
	Targets     int    `json:"targets"`
	Frames      int    `json:"frames,omitempty"`
	FPS         int    `json:"fps,omitempty"`
}

type IssueOutput struct {
	Kind              string        `json:"kind"`
	Challenge         string        `json:"challenge"`
	ChallengeID       string        `json:"challenge_id"`
	Algorithm         string        `json:"algorithm"`
	Params            pow.Params    `json:"params"`
	ExpiresAt         int64         `json:"expires_at"`
	FallbackAvailable *bool         `json:"fallback_available,omitempty"`
	Slider            *SliderRender `json:"slider,omitempty"`
	Orbit             *OrbitRender  `json:"orbit,omitempty"`
	Click             *ClickRender  `json:"click,omitempty"`
	Rotate            *RotateRender `json:"rotate,omitempty"`
	Jigsaw            *JigsawRender `json:"jigsaw,omitempty"`
	Grid              *GridRender   `json:"grid,omitempty"`
}

// GridRender is a select-the-cells picture: the cells split the image
// evenly into Rows × Cols.
type GridRender struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Image  string `json:"image"`
	Prompt string `json:"prompt"`
	// PromptImage is a reference picture (mirror).
	PromptImage string `json:"prompt_image,omitempty"`
	Rows        int    `json:"rows"`
	Cols        int    `json:"cols"`
}

// JigsawRender is the swapped picture and its tile grid.
type JigsawRender struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Image  string `json:"image"`
	Rows   int    `json:"rows"`
	Cols   int    `json:"cols"`
}

// chooseKind applies the action policy to the risk level. Interactive mode
// and medium risk pick at random from the action's kinds, so an attacker
// cannot tune for one style; high risk gets the hardest kind offered. Every
// kind also carries proof of work; high risk and the fallback path make it
// costlier. A high-risk client gets no fallback: the fallback is PoW alone,
// which a bot computes natively in milliseconds, so offering it there would
// let any suspicious client skip the picture by asking. requested is the page's selection, already resolved against the
// action (Selection.candidates): below high risk the pick comes from it.
func (g *Gateway) chooseKind(policy domain.ActionPolicy, level string, fallback bool, requested []string, pick func(int) int) (kind string, factor uint64) {
	factor = 1
	secLevel := domain.NormalizeSecurityLevel(policy.SecurityLevel)
	if level == risk.LevelHigh || secLevel == domain.SecurityFortress {
		factor = max(1, g.Settings.HighDifficultyFactor)
	}
	kinds := actionKinds(policy)
	switch {
	case policy.Mode == domain.ModeInvisible:
		return domain.KindInvisible, factor
	case secLevel == domain.SecurityFortress:
		// L4 Fortress never allows invisible bypass or PoW-only fallback.
		// Round 1 draws randomly from configured kinematic drag/swap kinds and
		// System-1 static intuition high-defense kinds (shadow_anomaly,
		// hybrid_pop, gabor_pop) that have at least one heterogeneous perceptual
		// family available for Round 2 (~2.4s smooth two-round completion).
		kinds = fortressKinds(kinds)
		var starterPool []string
		for _, k := range kinds {
			if !fortressStarterKind(k) {
				continue
			}
			fam := kindFamily(k)
			for _, other := range kinds {
				if kindFamily(other) != fam {
					starterPool = append(starterPool, k)
					break
				}
			}
		}
		pool := kinds
		if len(starterPool) > 0 {
			pool = starterPool
		}
		if level == risk.LevelHigh {
			// Under high risk, prefer L4 high-defense starters randomly rather
			// than deadlocking onto a single kind.
			var highPool []string
			for _, k := range pool {
				if domain.NeedsL4Widget(k) {
					highPool = append(highPool, k)
				}
			}
			if len(highPool) > 0 {
				return highPool[pick(len(highPool))], factor
			}
			return domain.Hardest(pool), factor
		}
		return pool[pick(len(pool))], factor
	case level == risk.LevelHigh:
		// Neither the fallback nor the page's selection can lower the floor
		// for a suspicious client.
		return domain.Hardest(kinds), factor
	case fallback:
		return domain.KindFallback, factor * max(1, g.Settings.FallbackDifficultyFactor)
	case len(requested) > 0:
		return requested[pick(len(requested))], factor
	case policy.Mode == domain.ModeInteractive:
		return kinds[pick(len(kinds))], factor
	case level == risk.LevelMedium:
		// In adaptive medium-risk auto-escalation, reserve HighTierOnlyKind
		// (spatial_3d) for high risk / fortress when other kinds are offered.
		pool := slices.DeleteFunc(slices.Clone(kinds), domain.HighTierOnlyKind)
		if len(pool) == 0 {
			pool = kinds
		}
		return pool[pick(len(pool))], factor
	default:
		return domain.KindInvisible, factor
	}
}

// textKinds ask the user to read Chinese characters.
var textKinds = []string{domain.KindClickText, domain.KindClickOrder}

// readable drops the text kinds from the action for pages in a language
// other than Chinese; with nothing left it offers the slider.
func readable(policy domain.ActionPolicy, lang string) domain.ActionPolicy {
	if prompt.Chinese(lang) {
		return policy
	}
	kinds := slices.DeleteFunc(slices.Clone(actionKinds(policy)), func(k string) bool { return slices.Contains(textKinds, k) })
	if len(kinds) == 0 {
		kinds = []string{domain.KindSlider}
	}
	policy.Kinds = kinds
	return policy
}

// promptIn picks the prompt in lang; zh is the Simplified Chinese one, for
// puzzles made without translations.
func promptIn(t prompt.Text, zh, lang string) string {
	if s := t[lang]; s != "" {
		return s
	}
	return zh
}

// slots is the semaphore bounding concurrent image generation, one slot per
// CPU, shared by requests and pool workers.
func (g *Gateway) slots() chan struct{} {
	g.slotsOnce.Do(func() { g.puzzleSlots = make(chan struct{}, runtime.NumCPU()) })
	return g.puzzleSlots
}

// errSaturated means every generation slot is busy and the pool is empty.
var errSaturated = errors.New("puzzle generation saturated")

// puzzle returns a fresh puzzle of an interactive kind: from the multi-background
// sharded pool when ready, otherwise generated now if a slot is free. It never
// queues behind a flood; it answers errSaturated instead.
func (g *Gateway) puzzle(ctx context.Context, app *domain.App, kind string) (any, error) {
	resolveSrc := func() imagegen.Source {
		return g.Backgrounds.Source(ctx, app)
	}
	if v, ok := g.pool.takeForApp(app, kind, resolveSrc); ok {
		return v, nil
	}
	slots := g.slots()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		return nil, errSaturated
	}
	return g.generate(kind, resolveSrc())
}

func cryptoRand() (*rand.Rand, error) {
	var seed [32]byte
	if _, err := cryptorand.Read(seed[:]); err != nil {
		return nil, err
	}
	return rand.New(rand.NewChaCha8(seed)), nil
}

// generate makes one puzzle of kind: a slider.Puzzle, sliderorbit.Puzzle,
// rotate.Puzzle, jigsaw.Puzzle, click.Puzzle or grid.Puzzle. It takes no slot; callers bound it.
func (g *Gateway) generate(kind string, src imagegen.Source) (any, error) {
	switch {
	case kind == domain.KindSlider && g.Puzzles != nil:
		return g.Puzzles()
	case kind == domain.KindSliderOrbit && g.Orbits != nil:
		return g.Orbits()
	case kind == domain.KindRotate && g.Rotates != nil:
		return g.Rotates()
	case kind == domain.KindJigsaw && g.Jigsaws != nil:
		return g.Jigsaws()
	case domain.ClickKind(kind) && g.Clicks != nil:
		return g.Clicks(kind)
	case domain.GridKind(kind) && g.Grids != nil:
		return g.Grids(kind)
	}
	r, err := cryptoRand()
	if err != nil {
		return nil, err
	}
	switch kind {
	case domain.KindSlider:
		return slider.Generate(r, src)
	case domain.KindSliderOrbit:
		return sliderorbit.Generate(r, src)
	case domain.KindRotate:
		return rotate.Generate(r, src)
	case domain.KindJigsaw:
		return jigsaw.Generate(r, src)
	case domain.KindClickText:
		return clicktext.Generate(r, src)
	case domain.KindClickOrder:
		return clicktext.GenerateOrder(r, src)
	case domain.KindClickIcon:
		return clickicon.Generate(r, src)
	case domain.KindTraceEnd:
		return traceend.Generate(r, src)
	case domain.KindSpatial:
		return spatial.Generate(r, src)
	case domain.KindSpatial3D:
		return spatial3d.Generate(r, src)
	case domain.KindShadowAnomaly:
		return shadowanomaly.Generate(r, src)
	case domain.KindHybridPop:
		return hybridpop.Generate(r, src)
	case domain.KindGaborPop:
		return gaborpop.Generate(r, src)
	case domain.KindMotion:
		return motion.Generate(r, src)
	case domain.KindSlitScan:
		return slitscan.Generate(r, src)
	case domain.KindClickShape:
		return clickshape.Generate(r, src)
	case domain.KindClock:
		return clock.Generate(r, src)
	case domain.KindGridCount:
		return gridcount.Generate(r, src)
	case domain.KindMirror:
		return mirror.Generate(r, src)
	case domain.KindGestalt:
		return gestalt.Generate(r, src)
	default:
		return nil, fmt.Errorf("no generator for kind %q", kind)
	}
}

// interactivePuzzle returns a puzzle of kind, or nil and the degrade cause
// when the app is over its interactive quota or generation is saturated; the
// caller then degrades.
// The quota counts across addresses and replicas, so a flood spread over many
// IPs against one app cannot take the image capacity every app shares.
//
// Issuing costs the client nothing, so the app quota alone would let anyone
// spend it from a few networks and push the app onto the PoW-only path. A
// network prefix over its own share is therefore refused (429) before it
// touches the app quota: degrading it would hand it exactly that cheap path.
func (g *Gateway) interactivePuzzle(ctx context.Context, app *domain.App, prefix, kind string) (puzzle any, cause string, err error) {
	appID := app.ID
	if quota := g.Settings.InteractivePerPrefixPerMinute; quota > 0 {
		ok, retry, err := g.Limiter.Allow(ctx, dimPrefixInteractive, strconv.FormatInt(appID, 10)+":"+prefix, quota, rateWindow)
		if err != nil {
			logx.WithContext(ctx).Errorf("rate limiter %s: %v", dimPrefixInteractive, err)
			return nil, "", errx.ErrUnavailable
		}
		if !ok {
			return nil, "", errx.RateLimited(retry)
		}
	}
	if quota := g.Settings.InteractivePerAppPerMinute; quota > 0 {
		ok, _, err := g.Limiter.Allow(ctx, dimAppInteractive, strconv.FormatInt(appID, 10), quota, rateWindow)
		if err != nil {
			logx.WithContext(ctx).Errorf("rate limiter %s: %v", dimAppInteractive, err)
			return nil, "", errx.ErrUnavailable
		}
		if !ok {
			return nil, DegradeQuota, nil
		}
	}
	v, err := g.puzzle(ctx, app, kind)
	if errors.Is(err, errSaturated) {
		return nil, DegradeSaturated, nil
	}
	if err != nil {
		logx.WithContext(ctx).Errorf("%s: %v", kind, err)
		return nil, "", errx.ErrUnavailable
	}
	return v, "", nil
}

// Issue scores the request, picks the challenge kind and signs a challenge
// without writing any per-challenge state. allowedOrigin is set once the
// origin is known to be allowed for the app, so the handler can attach CORS
// headers even to later errors.
func (g *Gateway) Issue(ctx context.Context, in IssueInput) (out *IssueOutput, allowedOrigin string, err error) {
	var st struct {
		appID       int64
		kind, level string
		reasons     []string
		sealed      bool
	}
	defer func() {
		if st.appID == 0 {
			return
		}
		if err != nil {
			g.record(ctx, st.appID, []string{"issue_fail", "issue_fail:" + errCode(err)}, nil)
			return
		}
		fields := append([]string{"issue", "issue:" + st.kind, "risk:" + st.level}, reasonFields("reason:", st.reasons)...)
		// Only requests with signals came through a widget; bare API calls
		// would count as outdated widgets forever.
		if in.Signals != nil {
			if widgetCurrent(in.Widget) {
				fields = append(fields, FieldWidgetCurrent)
			} else {
				fields = append(fields, FieldWidgetOutdated)
			}
			if !widgetL4Current(in.Widget) {
				fields = append(fields, FieldWidgetPreL4)
			}
			if st.sealed {
				fields = append(fields, FieldSignalsSealed)
			}
			fields = append(fields, signalFields(in.Signals, risk.CleanUA(in.HeaderUA))...)
		}
		g.record(ctx, st.appID, fields, nil)
	}()
	origin, ok := domain.NormalizeOrigin(in.Origin)
	if !ok {
		return nil, "", errx.ErrOriginNotAllowed
	}
	ipBucket := clientip.Bucket(in.ClientIP)
	count, retry, err := g.Limiter.Take(ctx, dimChallenge, ipBucket, g.Settings.ChallengePerIPPerMinute, rateWindow)
	if err != nil {
		logx.WithContext(ctx).Errorf("rate limiter: %v", err)
		return nil, "", errx.ErrUnavailable
	}
	if count > int64(g.Settings.ChallengePerIPPerMinute) {
		return nil, g.cachedOrigin(in.AppKey, origin), errx.RateLimited(retry)
	}
	prefix := clientip.Prefix(in.ClientIP)
	near := count*5 >= int64(g.Settings.ChallengePerIPPerMinute)*4
	if quota := g.Settings.ChallengePerPrefixPerMinute; quota > 0 {
		n, retry, err := g.Limiter.Take(ctx, dimChallengePrefix, prefix, quota, rateWindow)
		if err != nil {
			logx.WithContext(ctx).Errorf("rate limiter %s: %v", dimChallengePrefix, err)
			return nil, "", errx.ErrUnavailable
		}
		if n > int64(quota) {
			return nil, g.cachedOrigin(in.AppKey, origin), errx.RateLimited(retry)
		}
		near = near || n*5 >= int64(quota)*4
	}
	if !domain.ValidAppKey(in.AppKey) || !domain.ValidAction(in.Action) {
		return nil, "", errx.InvalidRequest("app_key 或 action 格式错误")
	}
	app, err := g.app(ctx, in.AppKey)
	if err != nil {
		return nil, "", err
	}
	st.appID = app.ID
	if !app.AllowsOrigin(origin) {
		return nil, "", errx.ErrOriginNotAllowed
	}
	now := g.Now()
	ipEffect := app.MatchIP(in.ClientIP, now)
	if ipEffect == domain.ListBlock {
		return nil, origin, errIPForbidden
	}
	if err := in.Select.Validate(); err != nil {
		return nil, origin, err
	}
	policy, ok := app.Actions[in.Action]
	if !ok || !policy.Enabled {
		return nil, origin, errx.ErrActionForbidden
	}
	var intentHash string
	var intentHighRate bool
	if policy.RequireIntent && in.Intent == "" {
		return nil, origin, errx.ErrIntentRequired
	}
	if in.Intent != "" {
		ticket, perr := intent.Parse(in.Intent)
		if perr != nil || !ticket.ValidWindow(now, g.Settings.ClockSkew) {
			return nil, origin, errx.ErrIntentInvalid
		}
		pair, serr := g.Apps.SecretPair(ctx, ticket.SecretID)
		if errors.Is(serr, domain.ErrNotFound) {
			return nil, origin, errx.ErrIntentInvalid
		}
		if serr != nil {
			logx.WithContext(ctx).Errorf("intent secret pair lookup: %v", serr)
			return nil, origin, errx.ErrUnavailable
		}
		if pair.AppID != app.ID || !pair.Usable(now) || !ticket.Verify(pair.SecretKey, app.AppKey, in.Action) {
			return nil, origin, errx.ErrIntentInvalid
		}
		intentHash = ticket.IntentHash
		if quota := g.Settings.IntentChallengePerMinute; quota > 0 && ipEffect != domain.ListAllow {
			subj := strconv.FormatInt(app.ID, 10) + ":" + intentHash
			n, retry, lerr := g.Limiter.Take(ctx, dimIntentChallenge, subj, quota*3, rateWindow)
			if lerr != nil {
				logx.WithContext(ctx).Errorf("rate limiter %s: %v", dimIntentChallenge, lerr)
				return nil, origin, errx.ErrUnavailable
			}
			if n > int64(quota*3) {
				return nil, origin, errx.RateLimited(retry)
			}
			intentHighRate = n > int64(quota)
		}
	}
	lang := prompt.Lang(in.Lang)
	policy = readable(policy, lang)
	// The page's kinds / levels count only where the action opts in: anyone
	// can write them, so left on by default they would let a bot always ask
	// for the easiest kind. Elsewhere they are ignored, not refused, so a
	// page configured for them keeps working when the switch is off.
	if !policy.ClientSelect {
		in.Select = Selection{}
	}

	var sealVer int
	if in.SignalsSealed != "" {
		if sig, ver, ok := g.openSealedSignalsFor(in.SignalsSealed, in.AppKey, in.Action, ""); ok {
			in.Signals = sig
			st.sealed = true
			sealVer = ver
		}
	}
	unsealedScore := 0
	if !st.sealed && in.Signals != nil && g.Settings.UnsealedSignalsScore > 0 {
		unsealedScore = g.Settings.UnsealedSignalsScore
	}
	if in.Signals != nil {
		s := *in.Signals
		s.PointerType = risk.NormalizePointer(s.PointerType)
		in.Signals = &s
	}

	var (
		assessment risk.Assessment
		level      string
		attacked   bool
		ladder     bool
		kind       string
		factor     uint64
	)
	if ipEffect == domain.ListAllow {
		assessment = risk.Assess(in.Signals, risk.Facts{
			HeaderUA:             risk.CleanUA(in.HeaderUA),
			Origin:               origin,
			Fallback:             in.Fallback && policy.Mode != domain.ModeInvisible,
			TLSFingerprint:       in.TLSFingerprint,
			ASNClass:             in.ASNClass,
			SecCHUA:              in.SecCHUA,
			SecCHUAPlatform:      in.SecCHUAPlatform,
			SecCHUAMobile:        in.SecCHUAMobile,
			SecFetchMode:         in.SecFetchMode,
			UnsealedSignalsScore: unsealedScore,
		}).Add(risk.Assessment{Reasons: []string{risk.ReasonIPAllowlisted}})
		assessment.Score = 0
		level, kind, factor = risk.LevelLow, domain.KindInvisible, 1
	} else {
		failures, err := g.State.Failures(ctx, ipBucket)
		if err != nil {
			logx.WithContext(ctx).Errorf("read failures: %v", err)
			return nil, origin, errx.ErrUnavailable
		}
		prefixFailures, err := g.State.Failures(ctx, failSubject(prefix))
		if err != nil {
			logx.WithContext(ctx).Errorf("read failures: %v", err)
			return nil, origin, errx.ErrUnavailable
		}
		// Past this many failures a new challenge is only another guess: answer
		// 429 until the failures age out of the window.
		if limit := g.Settings.FailureBlockThreshold; limit > 0 && failures >= limit {
			return nil, origin, errx.RateLimited(int(rateWindow / time.Second))
		}
		if limit := g.Settings.PrefixFailureBlockThreshold; limit > 0 && prefixFailures >= limit {
			return nil, origin, errx.RateLimited(int(rateWindow / time.Second))
		}
		intentFailures := 0
		if intentHash != "" {
			intentFailures, err = g.State.Failures(ctx, intentFailSubject(app.ID, intentHash))
			if err != nil {
				logx.WithContext(ctx).Errorf("read intent failures: %v", err)
				return nil, origin, errx.ErrUnavailable
			}
			if limit := g.Settings.IntentFailureBlockThreshold; limit > 0 && intentFailures >= limit {
				return nil, origin, errx.RateLimited(int(rateWindow / time.Second))
			}
		}
		grinding := 0
		if policy.Mode != domain.ModeInvisible && (g.Settings.GrindingEscalateThreshold > 0 || g.Settings.GrindingBlockThreshold > 0) {
			grinding, err = g.State.GrindingCount(ctx, app.ID, ipBucket)
			if err != nil {
				logx.WithContext(ctx).Errorf("read grinding: %v", err)
				return nil, origin, errx.ErrUnavailable
			}
			if block := g.Settings.GrindingBlockThreshold; block > 0 && grinding >= block {
				g.countSolve(ctx, app.ID, domain.Hardest(actionKinds(policy)), prefix, true)
				return nil, origin, errx.RateLimited(int(rateWindow / time.Second))
			}
		}
		isGrinding := g.Settings.GrindingEscalateThreshold > 0 && grinding >= g.Settings.GrindingEscalateThreshold && policy.Mode != domain.ModeInvisible
		assessment = risk.Assess(in.Signals, risk.Facts{
			RecentFailures:       failures,
			PrefixFailures:       prefixFailures,
			NearRateLimit:        near,
			HeaderUA:             risk.CleanUA(in.HeaderUA),
			Origin:               origin,
			Fallback:             in.Fallback && policy.Mode != domain.ModeInvisible,
			TLSFingerprint:       in.TLSFingerprint,
			ASNClass:             in.ASNClass,
			SecCHUA:              in.SecCHUA,
			SecCHUAPlatform:      in.SecCHUAPlatform,
			SecCHUAMobile:        in.SecCHUAMobile,
			SecFetchMode:         in.SecFetchMode,
			UnsealedSignalsScore: unsealedScore,
			Grinding:             isGrinding,
			IntentHighRate:       intentHighRate,
			IntentFailures:       intentFailures,
		})
		riskMed, riskHigh := g.riskThresholds(app)
		level = risk.Level(assessment.Score, riskMed, riskHigh)
		if isGrinding {
			level = risk.LevelHigh
		}
		// Under attack every client is treated one level worse: low risk sees a
		// puzzle, medium the hardest kind. PoW gets harder for everyone (below),
		// since the level alone changes nothing for low risk on an action that
		// always, or never, shows a picture.
		attacked = g.underAttack(ctx, app.ID)
		if attacked {
			level = risk.Raise(level)
			assessment = assessment.Add(risk.Assessment{Reasons: []string{risk.ReasonAppUnderAttack}})
		}
		// Invisible mode never shows a picture, whatever the page asks.
		ladder = in.Select.ladder() && policy.Mode != domain.ModeInvisible
		rung := 0
		if ladder {
			rung = g.ladderRung(ctx, app.ID, ipBucket)
		}
		// A widget that started on its own (inline mode) showed no human click,
		// so it never passes invisibly: low risk picks a kind as medium would.
		// The recorded level stays.
		pick := level
		if in.Signals.AutoStart() && level == risk.LevelLow {
			pick = risk.LevelMedium
		}
		kind, factor = g.chooseKind(policy, pick, in.Fallback, in.Select.candidates(policy, pick, rung), rand.IntN)
		if attacked {
			factor = max(factor, g.Settings.HighDifficultyFactor)
		}
	}
	if kind == domain.KindFallback {
		if err := g.limit(ctx, dimFallback, ipBucket, g.Settings.FallbackPerIPPerMinute); err != nil {
			return nil, origin, err
		}
	}
	var puzzle any
	degraded := false
	if domain.ValidInteractiveKind(kind) {
		var cause string
		if puzzle, cause, err = g.interactivePuzzle(ctx, app, prefix, kind); err != nil {
			return nil, origin, err
		}
		if puzzle == nil {
			g.Monitor.Degraded(cause)
			// No image capacity for this app right now. Refusing would hand
			// a flood its goal, so the client gets harder PoW instead and the
			// business server sees why in risk_reasons.
			kind, factor = domain.KindInvisible, factor*max(1, g.Settings.DegradedDifficultyFactor)
			degraded = true
			assessment = assessment.Add(risk.Assessment{Reasons: []string{risk.ReasonCapacityDegraded}})
		} else if ipEffect != domain.ListAllow && (g.Settings.GrindingEscalateThreshold > 0 || g.Settings.GrindingBlockThreshold > 0) {
			if _, gerr := g.State.IncrGrinding(ctx, app.ID, ipBucket, g.Settings.FailureWindow); gerr != nil {
				logx.WithContext(ctx).Errorf("incr grinding: %v", gerr)
			}
		}
	}
	st.kind, st.level, st.reasons = kind, level, assessment.Reasons

	secLevel := domain.NormalizeSecurityLevel(policy.SecurityLevel)
	alg := pow.AlgSHA256Target
	var params pow.Params
	if g.Settings.Argon2idEnabled && ipEffect != domain.ListAllow && (level == risk.LevelHigh || attacked || secLevel == domain.SecurityFortress) {
		alg = pow.AlgArgon2idTarget
		aPuzzles := g.Settings.Argon2idPuzzles
		if aPuzzles <= 0 {
			aPuzzles = 4
		}
		aDiff := g.Settings.Argon2idDifficulty
		if aDiff == 0 {
			aDiff = 4
		}
		if g.Settings.MaxDifficulty > 0 {
			aDiff = min(aDiff, g.Settings.MaxDifficulty)
		}
		aMem := g.Settings.Argon2idMemoryKiB
		if aMem <= 0 {
			aMem = 4096
		}
		aIter := g.Settings.Argon2idIterations
		if aIter <= 0 {
			aIter = 2
		}
		params, err = pow.NewArgon2idParams(aPuzzles, aDiff, aMem, aIter)
	} else {
		difficulty := min(policy.Difficulty*factor, g.Settings.MaxDifficulty)
		if degraded {
			// A multiple of a small action difficulty is still nearly free for
			// native code; the degraded path gets an absolute floor as well.
			difficulty = min(max(difficulty, g.Settings.DegradedMinDifficulty), g.Settings.MaxDifficulty)
		}
		params, err = pow.NewParams(policy.Puzzles, difficulty)
	}
	if err != nil {
		logx.WithContext(ctx).Errorf("app %d action %s has invalid pow policy: %v", app.ID, in.Action, err)
		return nil, origin, errx.ErrUnavailable
	}
	id, err := challenge.NewID()
	if err != nil {
		return nil, origin, errx.ErrUnavailable
	}
	state := sealedState{
		Score:       assessment.Score,
		Reasons:     assessment.Reasons,
		Ladder:      ladder,
		Pointer:     risk.PointerMouse,
		Prefix:      prefix,
		ExactBucket: exactBucketDigest(in.ClientIP),
		UAHash:      shortEnvDigest("ua", risk.CleanUA(in.HeaderUA)),
		TLSHash:     shortEnvDigest("tls", strings.TrimSpace(in.TLSFingerprint)),
		CHHash:      shortEnvDigest("ch", cleanClientHints(in.SecCHUA, in.SecCHUAPlatform, in.SecCHUAMobile)),
		Sealed:      st.sealed,
		SealVer:     sealVer,
		Round:       1,
		Lang:        lang,
		IssuedMs:    now.UnixMilli(),
		IntentHash:  intentHash,
	}
	if in.Signals != nil {
		state.Pointer = in.Signals.PointerType
		// A start without a click reports "mouse" for want of a pointer; the
		// person may well answer by touch. Nothing to compare at the solve.
		if in.Signals.AutoStart() && state.Pointer == risk.PointerMouse {
			state.Pointer = ""
		}
	}
	out = &IssueOutput{
		Kind:        kind,
		ChallengeID: id,
		Algorithm:   alg,
		Params:      params,
		ExpiresAt:   now.Add(g.Settings.ChallengeTTL).Unix(),
	}
	if domain.ValidInteractiveKind(kind) && (secLevel == domain.SecurityFortress || level == risk.LevelHigh) {
		noFallback := false
		out.FallbackAvailable = &noFallback
	}
	populateRender(out, &state, puzzle, lang)
	private, err := json.Marshal(state)
	if err != nil {
		return nil, origin, errx.ErrUnavailable
	}
	p := challenge.Payload{
		ChallengeID:   id,
		AppKey:        app.AppKey,
		Action:        in.Action,
		Origin:        origin,
		Algorithm:     alg,
		Params:        params,
		PolicyVersion: app.PolicyVersion,
		IssuedAt:      now.Unix(),
		ExpiresAt:     out.ExpiresAt,
		Kind:          kind,
	}
	signed, err := g.Keys.Sign(p, private)
	if err != nil {
		logx.WithContext(ctx).Errorf("sign challenge: %v", err)
		return nil, origin, errx.ErrUnavailable
	}
	out.Challenge = signed
	return out, origin, nil
}

func populateRender(out *IssueOutput, state *sealedState, puzzle any, lang string) {
	switch pz := puzzle.(type) {
	case slider.Puzzle:
		state.X = pz.X
		out.Slider = &SliderRender{Width: slider.Width, Height: slider.Height, Background: pz.Background,
			Piece: pz.Piece, PieceY: pz.Y, PieceSize: slider.PieceSize}
	case sliderorbit.Puzzle:
		ax := pz.AnswerX()
		state.X = int(math.Round(ax))
		state.XF = math.Round(ax*100) / 100
		out.Orbit = &OrbitRender{
			Width: sliderorbit.Width, Height: sliderorbit.Height,
			Background: pz.Background, Piece: pz.Piece,
			PieceSize: sliderorbit.PieceSize, Track: sliderorbit.Track,
			P0: pz.P0, P1: pz.P1, P2: pz.P2,
			Theta0: pz.Theta0, Omega: pz.Omega,
		}
	case rotate.Puzzle:
		ax := pz.AnswerX()
		state.X = int(math.Round(ax))
		state.XF = math.Round(ax*100) / 100
		out.Rotate = &RotateRender{Width: rotate.Width, Height: rotate.Height, Background: pz.Background,
			Disc: pz.Disc, CX: pz.CX, CY: pz.CY, Radius: pz.Radius, Track: rotate.Track}
	case jigsaw.Puzzle:
		state.Swap = []int{pz.A, pz.B}
		out.Jigsaw = &JigsawRender{Width: jigsaw.Width, Height: jigsaw.Height, Image: pz.Image, Rows: jigsaw.Rows, Cols: jigsaw.Cols}
	case click.Puzzle:
		state.Targets = pz.Targets
		out.Click = &ClickRender{Width: pz.Width, Height: pz.Height, Image: pz.Image,
			Prompt: promptIn(pz.Prompts, pz.Prompt, lang), PromptImage: pz.PromptImage,
			Targets: len(pz.Targets), Frames: pz.Frames, FPS: pz.FPS}
	case grid.Puzzle:
		state.Grid = &gridState{Width: pz.Width, Height: pz.Height, Rows: pz.Rows, Cols: pz.Cols, Cells: pz.Answer}
		out.Grid = &GridRender{Width: pz.Width, Height: pz.Height, Image: pz.Image, Prompt: promptIn(pz.Prompts, pz.Prompt, lang),
			PromptImage: pz.PromptImage, Rows: pz.Rows, Cols: pz.Cols}
	}
}

// SliderAnswer carries the interactive answer. For the slider: the final
// piece position and the drag that produced it ([ms since pointer down, x, y]).
// For click kinds: each click as [ms since the panel appeared, x, y] and the
// pointer moves seen before each click. Grid kinds send their cell toggles
// the same way; the selection is replayed from them.
type SliderAnswer struct {
	X            float64      `json:"x"`
	Trajectory   [][3]float64 `json:"trajectory"`
	Clicks       [][3]float64 `json:"clicks"`
	MovesBetween []int        `json:"moves_between"`
	// Path carries optional downsampled pointer movements ([ms, x, y]) on click
	// and grid challenges for Fitts's Law and synthetic path analysis.
	Path [][3]float64 `json:"path,omitempty"`
	// DwellMs carries pointerdown->pointerup press durations (ms) per click/tap.
	DwellMs []float64 `json:"dwell_ms,omitempty"`
	// FirstMoveMs is ms from puzzle display until the first pointer activity.
	FirstMoveMs float64 `json:"first_move_ms,omitempty"`
	// Swap is the jigsaw answer: the dragged tile and the one it was dropped
	// on; Trajectory then holds the drag in image coordinates.
	Swap []int `json:"swap"`
}

type SolveInput struct {
	// HeaderUA is the request's User-Agent header, for split-session checks and events.
	HeaderUA        string
	TLSFingerprint  string
	ASNClass        string
	SecCHUA         string
	SecCHUAPlatform string
	SecCHUAMobile   string
	SecFetchMode    string
	AppKey          string
	Challenge       string
	Nonces          []string
	Origin          string
	ClientIP        netip.Addr
	Answer          *SliderAnswer
	Signals         *risk.Signals
	SignalsSealed   string
	// StepUp declares widget 0.7.0+ support for in-place Round 2 challenges.
	StepUp bool
}

type SolveOutput struct {
	Token     string `json:"token,omitempty"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
	// ExpiresIn is relative, so a browser with a wrong clock still knows
	// how long the token lives.
	ExpiresIn int64        `json:"expires_in,omitempty"`
	StepUp    bool         `json:"step_up,omitempty"`
	Challenge *IssueOutput `json:"challenge,omitempty"`
}

func trajectoryPoints(t [][3]float64) []slider.Point {
	out := make([]slider.Point, len(t))
	for i, p := range t {
		out[i] = slider.Point{T: p[0], X: p[1], Y: p[2]}
	}
	return out
}

// attackNetworks is how many client networks it takes to reach
// Settings.AttackFailures.
const attackNetworks = 10

// countSolve feeds the app's attack detector (Settings.AttackFailures). Only
// picture challenges count: proof of work alone always passes, so ordinary
// invisible traffic, or a bot's own, would hide failed guesses in the ratio.
// Failures from one client network count up to a tenth of the threshold (at
// least one), so it takes ten networks, or all of a threshold below ten, to put an app under attack: one address must
// not be able to make every visitor's challenge harder.
func (g *Gateway) countSolve(ctx context.Context, appID int64, kind, prefix string, failed bool) {
	if g.Settings.AttackFailures <= 0 || !domain.ValidInteractiveKind(kind) {
		return
	}
	started, err := g.State.CountSolve(ctx, repository.SolveCount{AppID: appID, Network: prefix, Failed: failed, Now: g.Now(),
		MinFailures: g.Settings.AttackFailures, MaxPerNetwork: g.Settings.AttackFailures / attackNetworks,
		MinRatioPercent: g.Settings.AttackRatioPercent, Hold: g.Settings.AttackHold})
	if err != nil {
		logx.WithContext(ctx).Errorf("attack detector: %v", err)
		return
	}
	if started {
		logx.WithContext(ctx).Infof("app %d under attack: failures crossed %d in two minutes", appID, g.Settings.AttackFailures)
	}
}

// underAttack reports whether the app's attack flag is up; a Redis error
// counts as no.
func (g *Gateway) underAttack(ctx context.Context, appID int64) bool {
	if g.Settings.AttackFailures <= 0 {
		return false
	}
	on, err := g.State.UnderAttack(ctx, appID)
	if err != nil {
		logx.WithContext(ctx).Errorf("attack flag: %v", err)
	}
	return on
}

// fail records a failed attempt for the IP and its network prefix, raising
// their risk next time.
func (g *Gateway) fail(ctx context.Context, ip netip.Addr, e *errx.Error) error {
	for _, subject := range []string{clientip.Bucket(ip), failSubject(clientip.Prefix(ip))} {
		if err := g.State.RecordFailure(ctx, subject, g.Settings.FailureWindow); err != nil {
			logx.WithContext(ctx).Errorf("record failure: %v", err)
		}
	}
	return e
}

// Solve follows the cheap-to-expensive order in the contract. The challenge
// is marked used before any proof is checked, so each challenge gets exactly
// one attempt.
func (g *Gateway) Solve(ctx context.Context, in SolveInput) (out *SolveOutput, allowedOrigin string, err error) {
	var st struct {
		appID                 int64
		action, kind, pointer string
		level                 string
		// reasons are the issue's risk reasons, then the final ones once
		// the answer passed; added lists what the solve itself added.
		reasons, added []string
		// attempted: this request spent the challenge's one attempt.
		attempted bool
	}
	defer func() {
		if st.appID == 0 {
			return
		}
		ev := &repository.Event{Type: repository.EventSolve, Action: st.action, Kind: st.kind, Level: st.level, Reasons: st.reasons,
			Pointer: st.pointer, IP: g.ipTag(in.ClientIP), Result: "pass", Device: risk.Device(risk.CleanUA(in.HeaderUA))}
		fields := []string{"solve"}
		if err != nil {
			ev.Result = errCode(err)
			fields = append(fields, "solve_fail", "solve_fail:"+ev.Result, "solve_fail_kind:"+st.kind)
		} else {
			fields = append(fields, "solve_ok", "solve_ok:"+st.kind)
			if domain.DragKind(st.kind) || st.kind == domain.KindJigsaw {
				fields = append(fields, FieldSolveDrag)
			}
			fields = append(fields, reasonFields(FieldSolveReason, st.added)...)
		}
		// One event per challenge: anything refused earlier (expired, used,
		// rate limited) can be repeated at will with a single challenge, and
		// would push the real events out of the bounded queue. Those are
		// counted only.
		if !st.attempted {
			ev = nil
		}
		g.record(ctx, st.appID, fields, ev)
	}()
	if !domain.ValidAppKey(in.AppKey) || in.Challenge == "" {
		return nil, "", errx.InvalidRequest("app_key 或 challenge 格式错误")
	}
	if len(in.Challenge) > challenge.MaxLen {
		return nil, "", errx.InvalidRequest("challenge 过长")
	}
	p, private, err := g.Keys.Open(in.Challenge)
	if err != nil {
		// No app is known yet; answer with CORS only if the cache already
		// knows this origin, so the widget can read the error code.
		return nil, g.cachedOrigin(in.AppKey, in.Origin), errx.ErrChallengeInvalid
	}
	var state sealedState
	if len(private) > 0 && json.Unmarshal(private, &state) != nil {
		return nil, "", errx.ErrChallengeInvalid
	}
	if p.AppKey != in.AppKey {
		return nil, "", errx.ErrAppForbidden
	}
	app, err := g.app(ctx, in.AppKey)
	if err != nil {
		return nil, "", err
	}
	st.appID, st.action, st.kind = app.ID, p.Action, p.Kind
	riskMed, riskHigh := g.riskThresholds(app)
	st.level = risk.Level(state.Score, riskMed, riskHigh)
	st.reasons = state.Reasons
	origin, ok := domain.NormalizeOrigin(in.Origin)
	if !ok || !app.AllowsOrigin(origin) {
		return nil, "", errx.ErrOriginNotAllowed
	}
	if origin != p.Origin {
		return nil, origin, errx.ErrOriginNotAllowed
	}
	now := g.Now()
	ipEffect := app.MatchIP(in.ClientIP, now)
	if ipEffect == domain.ListBlock {
		return nil, origin, errIPForbidden
	}
	// Before the time checks: replaying an expired challenge must run into
	// the limit too.
	ipBucket := clientip.Bucket(in.ClientIP)
	if err := g.limit(ctx, dimSolve, ipBucket, g.Settings.SolvePerIPPerMinute); err != nil {
		return nil, origin, err
	}
	// Time checks come after the origin is known, so the widget can read
	// CHALLENGE_EXPIRED and fetch a new challenge.
	skew := int64(g.Settings.ClockSkew / time.Second)
	if p.IssuedAt > now.Unix()+skew {
		return nil, origin, errx.ErrChallengeInvalid
	}
	if now.Unix() > p.ExpiresAt+skew {
		return nil, origin, errx.ErrChallengeExpired
	}
	policy, ok := app.Actions[p.Action]
	if !ok || !policy.Enabled {
		return nil, origin, errx.ErrActionForbidden
	}
	if p.Algorithm != pow.AlgSHA256Target && p.Algorithm != pow.AlgArgon2idTarget {
		return nil, origin, errx.ErrChallengeInvalid
	}
	if err := pow.CheckNonces(p.Params, in.Nonces); err != nil {
		return nil, origin, errx.InvalidRequest("nonces 数量或格式错误")
	}
	if in.Answer != nil && len(in.Answer.DwellMs) > grid.MaxClicks {
		return nil, origin, errx.InvalidRequest("dwell_ms 数量过多")
	}
	var points []slider.Point
	isClick := domain.ClickKind(p.Kind)
	isJigsaw := p.Kind == domain.KindJigsaw
	isGrid := domain.GridKind(p.Kind)
	if isGrid && (in.Answer == nil || len(in.Answer.Clicks) > grid.MaxClicks || len(in.Answer.MovesBetween) > grid.MaxClicks || len(in.Answer.Path) > maxClickPathPoints) {
		return nil, origin, errx.InvalidRequest("选格题需要 answer.clicks，不超过 24 次点击且轨迹不超过 200 个点")
	}
	if isJigsaw && (in.Answer == nil || len(in.Answer.Swap) != 2 || len(in.Answer.Trajectory) > jigsaw.MaxPoints) {
		return nil, origin, errx.InvalidRequest("拼图题需要 answer.swap，且轨迹不超过 400 个点")
	}
	if isClick && (in.Answer == nil || len(in.Answer.Clicks) > click.MaxClicks || len(in.Answer.MovesBetween) > click.MaxClicks || len(in.Answer.Path) > maxClickPathPoints) {
		return nil, origin, errx.InvalidRequest("点选题需要 answer.clicks，不超过 8 次点击且轨迹不超过 200 个点")
	}
	if domain.DragKind(p.Kind) {
		if in.Answer == nil || len(in.Answer.Trajectory) > slider.MaxPoints {
			return nil, origin, errx.InvalidRequest("拖动题需要 answer，且轨迹不超过 400 个点")
		}
		for _, t := range in.Answer.Trajectory {
			points = append(points, slider.Point{T: t[0], X: t[1], Y: t[2]})
		}
	}
	releasePow, err := g.powLimiter().Acquire(p.Algorithm, p.Params)
	if errors.Is(err, pow.ErrVerifySaturated) {
		g.Monitor.Argon2idSaturated()
		return nil, origin, errx.ErrUnavailable
	}
	if err != nil {
		return nil, origin, errx.ErrChallengeInvalid
	}
	defer releasePow()

	// Another replica's clock may run up to skew behind ours and still accept
	// the challenge through the whole of its own second exp+skew, so the mark
	// lives until that second is over: one more than the two margins.
	remaining := time.Unix(p.ExpiresAt+2*skew+1, 0).Sub(now)
	first, err := g.State.MarkChallengeUsed(ctx, p.ChallengeID, remaining)
	if err != nil {
		logx.WithContext(ctx).Errorf("mark challenge: %v", err)
		return nil, origin, errx.ErrUnavailable
	}
	if !first {
		return nil, origin, errx.ErrChallengeUsed
	}
	st.attempted = true
	// A wrong answer moves the client up its ladder as well as raising its
	// risk; only proof and answer failures count.
	fail := func(e *errx.Error) error {
		if state.Ladder {
			g.climb(ctx, app.ID, ipBucket, false)
		}
		// A wrong proof says nothing about guessing pictures and costs the
		// sender nothing, so it does not feed the attack detector.
		if e != errx.ErrProofInvalid {
			g.countSolve(ctx, app.ID, p.Kind, clientip.Prefix(in.ClientIP), true)
			if domain.ValidInteractiveKind(p.Kind) && state.Round <= 1 &&
				(g.Settings.GrindingEscalateThreshold > 0 || g.Settings.GrindingBlockThreshold > 0) {
				if gerr := g.State.DecrGrinding(ctx, app.ID, ipBucket); gerr != nil {
					logx.WithContext(ctx).Errorf("decr grinding: %v", gerr)
				}
			}
		}
		if state.IntentHash != "" {
			if ierr := g.State.RecordFailure(ctx, intentFailSubject(app.ID, state.IntentHash), g.Settings.FailureWindow); ierr != nil {
				logx.WithContext(ctx).Errorf("record intent failure: %v", ierr)
			}
		}
		return g.fail(ctx, in.ClientIP, e)
	}
	verifyErr := pow.Verify(p.Algorithm, p.ChallengeID, p.Params, in.Nonces)
	releasePow()
	if verifyErr != nil {
		if errors.Is(verifyErr, pow.ErrProofInvalid) {
			if p.Algorithm == pow.AlgArgon2idTarget {
				g.Monitor.Argon2idVerified()
			}
			return nil, origin, fail(errx.ErrProofInvalid)
		}
		return nil, origin, errx.ErrChallengeInvalid
	}
	if p.Algorithm == pow.AlgArgon2idTarget {
		g.Monitor.Argon2idVerified()
	}
	sealedOK := false
	if in.SignalsSealed != "" {
		if sig, ver, ok := g.openSealedSignalsFor(in.SignalsSealed, p.AppKey, p.Action, p.ChallengeID); ok {
			// Accept v2 (60s window + challenge_id bound) always, and v1 only
			// when Issue itself arrived with a v1 seal during a rolling upgrade.
			if ver >= 2 || state.SealVer == 1 {
				in.Signals = sig
				sealedOK = true
			}
		}
	}
	input := risk.PointerMouse
	if in.Signals != nil {
		input = risk.NormalizePointer(in.Signals.PointerType)
	}
	rawInput := input
	secLevel := domain.NormalizeSecurityLevel(policy.SecurityLevel)
	// Touch and pen relax the mouse-only checks; when the widget was activated
	// with mouse on a 2-in-1 laptop, record POINTER_MISMATCH (+15) and require
	// mouse wobble on drags while still allowing touch tap answers (without
	// hover moves_between) under strictTouch on click/grid challenges.
	pointerMismatch := false
	var observed []string
	if (input == risk.PointerTouch || input == risk.PointerPen) && state.Pointer != "" &&
		state.Pointer != risk.PointerTouch && state.Pointer != risk.PointerPen {
		pointerMismatch = true
		observed = append(observed, risk.ReasonPointerMismatch)
		if !(isClick || isGrid) {
			input = risk.PointerMouse
		}
	}
	// An automatic start did not say how the person would answer, so the
	// check the risk rules make at issue is made up for here.
	if (input == risk.PointerTouch || input == risk.PointerPen) && state.Pointer == "" && risk.DesktopUA(risk.CleanUA(in.HeaderUA)) {
		observed = append(observed, risk.ReasonDesktopTouch)
	}
	if domain.DragKind(p.Kind) || isClick || isJigsaw || isGrid {
		st.pointer = input
	}
	if isJigsaw {
		// No keyboard path: such a claim gets the mouse rules.
		if input == risk.PointerKeyboard {
			input = risk.PointerMouse
		}
		if len(state.Swap) != 2 {
			return nil, origin, errx.ErrChallengeInvalid
		}
		if reason := jigsaw.Check(state.Swap[0], state.Swap[1], in.Answer.Swap, in.Answer.Trajectory, input); reason != "" {
			logx.WithContext(ctx).Infof("%s rejected: %s (app %d, %s)", p.Kind, reason, app.ID, input)
			return nil, origin, fail(errx.ErrAnswerInvalid)
		}
	}
	if domain.DragKind(p.Kind) {
		// Rotate reuses the slider drag: the drag distance maps to the angle.
		tolerance := float64(g.Settings.SliderTolerance)
		switch p.Kind {
		case domain.KindRotate:
			tolerance = float64(rotate.ToleranceX(float64(g.Settings.RotateToleranceDegrees)))
		case domain.KindSliderOrbit:
			tolerance = max(tolerance, sliderorbit.Tolerance)
		}
		if reason := slider.Check(state.answerX(), in.Answer.X, tolerance, points, input); reason != "" {
			// One public code for every failure; the specific reason stays in our logs.
			logx.WithContext(ctx).Infof("%s rejected: %s (app %d, %s)", p.Kind, reason, app.ID, input)
			return nil, origin, fail(errx.ErrAnswerInvalid)
		}
	}

	strictTouch := pointerMismatch || state.Score >= riskMed || secLevel != domain.SecurityStandard
	if isClick {
		// Click kinds cannot be answered from the keyboard; hold such a
		// claim to the mouse rules.
		if input == risk.PointerKeyboard {
			input = risk.PointerMouse
		}
		if reason := click.CheckRound(state.Targets, in.Answer.Clicks, in.Answer.MovesBetween, input, strictTouch, state.Round); reason != "" {
			logx.WithContext(ctx).Infof("%s rejected: %s (app %d, %s)", p.Kind, reason, app.ID, input)
			return nil, origin, fail(errx.ErrAnswerInvalid)
		}
	}

	if isGrid {
		// Like click kinds, no keyboard path.
		if input == risk.PointerKeyboard {
			input = risk.PointerMouse
		}
		gs := state.Grid
		if gs == nil {
			return nil, origin, errx.ErrChallengeInvalid
		}
		pz := grid.Puzzle{Width: gs.Width, Height: gs.Height, Rows: gs.Rows, Cols: gs.Cols, Answer: gs.Cells}
		if reason := grid.CheckRound(pz, in.Answer.Clicks, in.Answer.MovesBetween, input, state.Round); reason != "" {
			logx.WithContext(ctx).Infof("%s rejected: %s (app %d, %s)", p.Kind, reason, app.ID, input)
			return nil, origin, fail(errx.ErrAnswerInvalid)
		}
	}

	// Behaviour and session integrity during /v1/solutions can only add risk, never remove it.
	final := risk.Assessment{Score: state.Score, Reasons: state.Reasons}
	var solveAnomalies []string
	markAnomaly := func(r string) {
		observed = append(observed, r)
		solveAnomalies = append(solveAnomalies, r)
	}

	// Split-session / missing-signal detection on /v1/solutions.
	if in.Signals == nil && !slices.Contains(state.Reasons, risk.ReasonNoSignals) {
		markAnomaly(risk.ReasonNoSignals)
	}
	uaChanged := state.UAHash != "" && shortEnvDigest("ua", risk.CleanUA(in.HeaderUA)) != state.UAHash
	tlsChanged := state.TLSHash != "" && shortEnvDigest("tls", strings.TrimSpace(in.TLSFingerprint)) != state.TLSHash
	chChanged := state.CHHash != "" && shortEnvDigest("ch", cleanClientHints(in.SecCHUA, in.SecCHUAPlatform, in.SecCHUAMobile)) != state.CHHash
	sealDowngraded := state.SealVer >= 2 && strings.HasPrefix(in.SignalsSealed, "v1.")
	sealStripped := state.Sealed && (in.SignalsSealed == "" || sealDowngraded)
	if uaChanged || tlsChanged || chChanged || sealStripped {
		markAnomaly(risk.ReasonSessionMismatch)
	}
	for _, hr := range risk.HeaderMismatches(in.Signals, risk.Facts{
		HeaderUA:        risk.CleanUA(in.HeaderUA),
		Origin:          origin,
		TLSFingerprint:  in.TLSFingerprint,
		ASNClass:        in.ASNClass,
		SecCHUA:         in.SecCHUA,
		SecCHUAPlatform: in.SecCHUAPlatform,
		SecCHUAMobile:   in.SecCHUAMobile,
		SecFetchMode:    in.SecFetchMode,
	}) {
		if !slices.Contains(state.Reasons, hr) {
			markAnomaly(hr)
		}
	}

	if !sealedOK && in.Signals != nil && g.Settings.UnsealedSignalsScore > 0 && !slices.Contains(state.Reasons, risk.ReasonUnsealedSignals) {
		final = final.Add(risk.Assessment{Score: g.Settings.UnsealedSignalsScore, Reasons: []string{risk.ReasonUnsealedSignals}})
		if in.SignalsSealed == "" {
			solveAnomalies = append(solveAnomalies, risk.ReasonUnsealedSignals)
		}
	}
	if in.Signals != nil && in.Signals.UntrustedEvent && !slices.Contains(state.Reasons, risk.ReasonUntrustedEvent) {
		final = final.Add(risk.Assessment{Score: risk.Weights[risk.ReasonUntrustedEvent], Reasons: []string{risk.ReasonUntrustedEvent}})
		solveAnomalies = append(solveAnomalies, risk.ReasonUntrustedEvent)
	}
	interactive := domain.DragKind(p.Kind) || isClick || isJigsaw || isGrid
	if domain.DragKind(p.Kind) && input == risk.PointerKeyboard {
		final = final.Add(risk.Assessment{Score: risk.Weights[risk.ReasonKeyboardInput], Reasons: []string{risk.ReasonKeyboardInput}})
	}
	if interactive && input == risk.PointerTouch && !pointerMismatch {
		observed = append(observed, risk.ReasonTouchInput)
	}
	// Keyboard drags move in fixed steps; only pointer paths are judged.
	if input != risk.PointerKeyboard {
		if domain.DragKind(p.Kind) && slider.Smooth(points) {
			markAnomaly(risk.ReasonTrajectorySmooth)
		}
		if isJigsaw && slider.Smooth(trajectoryPoints(in.Answer.Trajectory)) {
			markAnomaly(risk.ReasonTrajectorySmooth)
		}
		pauseInput := input
		if rawInput == risk.PointerTouch {
			pauseInput = risk.PointerTouch
		}
		if (domain.DragKind(p.Kind) || isJigsaw) && in.Answer != nil &&
			slider.AgentReasoningPause(trajectoryPoints(in.Answer.Trajectory), in.Answer.FirstMoveMs, pauseInput) {
			markAnomaly(risk.ReasonAgentReasoningPause)
		}
	}
	if isClick || isGrid {
		if input != risk.PointerKeyboard && input != risk.PointerTouch {
			if click.FittsSuspicious(in.Answer.Clicks, in.Answer.Path, input) {
				markAnomaly(risk.ReasonClickPathSuspicious)
			}
		} else if input == risk.PointerTouch && strictTouch {
			if click.TouchFittsSuspicious(in.Answer.Clicks, input) {
				markAnomaly(risk.ReasonClickPathSuspicious)
			}
		}
		if in.Answer != nil && click.DwellSuspicious(in.Answer.DwellMs) {
			markAnomaly(risk.ReasonDwellSuspicious)
		}
		if in.Answer != nil && click.AgentReasoningPause(in.Answer.Clicks, in.Answer.MovesBetween, in.Answer.Path, in.Answer.FirstMoveMs, input) {
			markAnomaly(risk.ReasonAgentReasoningPause)
		}
	}
	curPrefix := clientip.Prefix(in.ClientIP)
	curExact := exactBucketDigest(in.ClientIP)
	if state.Prefix != "" && curPrefix != state.Prefix {
		markAnomaly(risk.ReasonIPChanged)
	} else if state.ExactBucket != "" && curExact != "" && curExact != state.ExactBucket {
		observed = append(observed, risk.ReasonExactIPChanged)
		if state.Round < 2 || policy.RejectExactIPChange {
			solveAnomalies = append(solveAnomalies, risk.ReasonExactIPChanged)
		}
	}
	// A negative gap is clock skew between replicas, not a fast answer.
	minSolveMs := minHumanSolve.Milliseconds()
	if isClick && len(state.Targets) == 1 {
		minSolveMs = minOneTapHumanSolve.Milliseconds()
	}
	if elapsed := now.UnixMilli() - state.IssuedMs; interactive && state.IssuedMs > 0 && elapsed >= 0 && elapsed < minSolveMs {
		markAnomaly(risk.ReasonSolveTooFast)
	}
	for _, r := range observed {
		if slices.Contains(state.Reasons, r) {
			continue
		}
		final = final.Add(risk.Assessment{Score: risk.Weights[r], Reasons: []string{r}})
	}
	if ipEffect != domain.ListAllow && final.Score >= max(90, riskHigh+15) {
		final = final.Add(risk.Assessment{Reasons: []string{risk.ReasonCriticalRisk}})
	}

	// L4 Dynamic Round-2 Heterogeneous Step-Up ("strict" & "fortress").
	if ipEffect != domain.ListAllow && policy.Mode != domain.ModeInvisible {
		if state.Round >= 2 {
			if (secLevel == domain.SecurityStrict || secLevel == domain.SecurityFortress) && len(solveAnomalies) > 0 {
				logx.WithContext(ctx).Infof("%s round-2 rejected due to anomalies %v (app %d)", p.Kind, solveAnomalies, app.ID)
				return nil, origin, fail(errx.ErrAnswerInvalid)
			}
		} else {
			needStepUp := secLevel == domain.SecurityFortress ||
				(secLevel == domain.SecurityStrict && (len(solveAnomalies) > 0 || (p.Kind != domain.KindFallback && final.Score >= riskHigh)))
			if needStepUp {
				if !in.StepUp {
					logx.WithContext(ctx).Infof("%s requires round-2 step-up but client omitted step_up=true (app %d)", p.Kind, app.ID)
					return nil, origin, fail(errx.ErrAnswerInvalid)
				}
				if interactive && (g.Settings.GrindingEscalateThreshold > 0 || g.Settings.GrindingBlockThreshold > 0) {
					if gerr := g.State.ClearGrinding(ctx, app.ID, ipBucket); gerr != nil {
						logx.WithContext(ctx).Errorf("clear grinding on round 1 pass: %v", gerr)
					}
				}
				stepOut, stepErr := g.issueStepUpRound2(ctx, app, p.Action, origin, policy, p.Kind, final, state, in, now)
				if stepErr != nil {
					return nil, origin, stepErr
				}
				st.level = risk.Level(final.Score, riskMed, riskHigh)
				st.reasons, st.added = final.Reasons, newReasons(state.Reasons, final.Reasons)
				return &SolveOutput{StepUp: true, Challenge: stepOut}, origin, nil
			}
		}
	}

	token, err := newToken(app.AppKey)
	if err != nil {
		return nil, origin, errx.ErrUnavailable
	}
	exp := now.Add(g.Settings.TokenTTL).Unix()
	solveLevel := risk.Level(final.Score, riskMed, riskHigh)
	if ipEffect == domain.ListAllow {
		final = final.Add(risk.Assessment{Reasons: []string{risk.ReasonIPAllowlisted}})
		solveLevel = risk.LevelLow
	}
	st.level = solveLevel
	st.reasons, st.added = final.Reasons, newReasons(state.Reasons, final.Reasons)
	// Keep the record past expiry so verify can say EXPIRED/CONSUMED, not INVALID.
	keyTTL := g.Settings.TokenTTL + g.Settings.ResultTTL
	rec := repository.TokenRecord{
		Action:      p.Action,
		Origin:      p.Origin,
		ExpiresAt:   exp,
		Kind:        p.Kind,
		RiskLevel:   solveLevel,
		Reasons:     final.Reasons,
		Prefix:      curPrefix,
		ExactBucket: curExact,
		IntentHash:  state.IntentHash,
	}
	if err := g.State.PutToken(ctx, app.ID, hashToken(token), rec, keyTTL); err != nil {
		// The challenge is already marked; failing here issues fewer tokens, never more.
		logx.WithContext(ctx).Errorf("store token: %v", err)
		return nil, origin, errx.ErrUnavailable
	}
	if g.Settings.GrindingEscalateThreshold > 0 || g.Settings.GrindingBlockThreshold > 0 {
		if gerr := g.State.ClearGrinding(ctx, app.ID, ipBucket); gerr != nil {
			logx.WithContext(ctx).Errorf("clear grinding: %v", gerr)
		}
	}
	if state.Ladder {
		g.climb(ctx, app.ID, ipBucket, true)
	}
	g.countSolve(ctx, app.ID, p.Kind, curPrefix, false)
	return &SolveOutput{Token: token, ExpiresAt: exp, ExpiresIn: int64(g.Settings.TokenTTL / time.Second)}, origin, nil
}

// kindFamily classifies the 20 interactive kinds into 3 orthogonal perceptual
// mechanisms for L4 heterogeneous multi-round defense:
//   - "kinematic": continuous drag / tile-swap motor control (slider, rotate, jigsaw, slider_orbit)
//   - "temporal":  multi-frame spatiotemporal integration (motion, slit_scan)
//   - "static":    static 3D / spatial-frequency / V1 contour / spatial cognition
func kindFamily(k string) string {
	switch {
	case domain.DragKind(k) || k == domain.KindJigsaw:
		return "kinematic"
	case k == domain.KindMotion || k == domain.KindSlitScan:
		return "temporal"
	default:
		return "static"
	}
}

// fortressKinds drops slider_orbit from both fortress rounds: its orbit parameters
// are public, so a script finds the true slot by correlating the piece with the
// surroundings of each cutout (see tools/vlmbench). It stays only when the action
// offers no two perceptual families without it, which would cost the second round
// its heterogeneity.
func fortressKinds(kinds []string) []string {
	rest := slices.DeleteFunc(slices.Clone(kinds), func(k string) bool { return k == domain.KindSliderOrbit })
	for _, k := range rest {
		if kindFamily(k) != kindFamily(rest[0]) {
			return rest
		}
	}
	return kinds
}

func fortressStarterKind(k string) bool {
	return kindFamily(k) == "kinematic" ||
		k == domain.KindShadowAnomaly ||
		k == domain.KindHybridPop ||
		k == domain.KindGaborPop
}

// pickHeterogeneousKind switches Round 2 to a different perceptual family from
// round1Kind, preferring spatiotemporal kinds (motion/slit_scan) after static
// intuition starters or uniform draw across heterogeneous L4 high-defense kinds
// without deadlocking onto a rigid topHalf pair.
func pickHeterogeneousKind(policy domain.ActionPolicy, lang, round1Kind string) string {
	pol := readable(policy, lang)
	offered := actionKinds(pol)
	if domain.NormalizeSecurityLevel(policy.SecurityLevel) == domain.SecurityFortress {
		offered = fortressKinds(offered)
	}
	fam1 := kindFamily(round1Kind)
	var diffFam, diffKind, temporalPool, highDefPool []string
	for _, k := range offered {
		if k == round1Kind {
			continue
		}
		diffKind = append(diffKind, k)
		if kindFamily(k) != fam1 {
			diffFam = append(diffFam, k)
			if kindFamily(k) == "temporal" {
				temporalPool = append(temporalPool, k)
			}
			if domain.NeedsL4Widget(k) {
				highDefPool = append(highDefPool, k)
			}
		}
	}
	switch {
	case fam1 == "static" && len(temporalPool) > 0:
		return temporalPool[rand.IntN(len(temporalPool))]
	case len(highDefPool) > 0:
		return highDefPool[rand.IntN(len(highDefPool))]
	case len(temporalPool) > 0:
		return temporalPool[rand.IntN(len(temporalPool))]
	case len(diffFam) > 0:
		return diffFam[rand.IntN(len(diffFam))]
	case len(diffKind) > 0:
		return diffKind[rand.IntN(len(diffKind))]
	default:
		return offered[rand.IntN(len(offered))]
	}
}

func (g *Gateway) issueStepUpRound2(ctx context.Context, app *domain.App, action, origin string, policy domain.ActionPolicy, round1Kind string, final risk.Assessment, prev sealedState, in SolveInput, now time.Time) (*IssueOutput, error) {
	lang := prev.Lang
	if lang == "" {
		lang = prompt.ZhCN
	}
	nextKind := pickHeterogeneousKind(policy, lang, round1Kind)
	prefix := clientip.Prefix(in.ClientIP)
	puzzle, _, err := g.interactivePuzzle(ctx, app, prefix, nextKind)
	if err != nil {
		return nil, err
	}
	if puzzle == nil {
		return nil, errx.ErrUnavailable
	}
	// Round 2 already proved Round 1 PoW; issue a lightweight fresh PoW binding
	// the new challenge_id so legitimate users experience zero second-round lag.
	puzzles := max(1, min(policy.Puzzles, 2))
	diff := max(uint64(1), min(policy.Difficulty, 1000))
	if g.Settings.MaxDifficulty > 0 {
		diff = min(diff, g.Settings.MaxDifficulty)
	}
	params, err := pow.NewParams(puzzles, diff)
	if err != nil {
		return nil, errx.ErrUnavailable
	}
	id, err := challenge.NewID()
	if err != nil {
		return nil, errx.ErrUnavailable
	}
	uaH := prev.UAHash
	if uaH == "" && in.HeaderUA != "" {
		uaH = shortEnvDigest("ua", risk.CleanUA(in.HeaderUA))
	}
	tlsH := prev.TLSHash
	if tlsH == "" && in.TLSFingerprint != "" {
		tlsH = shortEnvDigest("tls", strings.TrimSpace(in.TLSFingerprint))
	}
	chH := prev.CHHash
	if chH == "" {
		chH = shortEnvDigest("ch", cleanClientHints(in.SecCHUA, in.SecCHUAPlatform, in.SecCHUAMobile))
	}
	nextState := sealedState{
		Score:       final.Score,
		Reasons:     final.Reasons,
		Ladder:      prev.Ladder,
		Pointer:     prev.Pointer,
		Prefix:      prefix,
		ExactBucket: exactBucketDigest(in.ClientIP),
		UAHash:      uaH,
		TLSHash:     tlsH,
		CHHash:      chH,
		Sealed:      prev.Sealed,
		SealVer:     prev.SealVer,
		Round:       2,
		Lang:        lang,
		IssuedMs:    now.UnixMilli(),
		IntentHash:  prev.IntentHash,
	}
	out := &IssueOutput{
		Kind:        nextKind,
		ChallengeID: id,
		Algorithm:   pow.AlgSHA256Target,
		Params:      params,
		ExpiresAt:   now.Add(g.Settings.ChallengeTTL).Unix(),
	}
	_, riskHigh := g.riskThresholds(app)
	if domain.NormalizeSecurityLevel(policy.SecurityLevel) == domain.SecurityFortress || final.Score >= riskHigh {
		noFallback := false
		out.FallbackAvailable = &noFallback
	}
	populateRender(out, &nextState, puzzle, lang)
	private, err := json.Marshal(nextState)
	if err != nil {
		return nil, errx.ErrUnavailable
	}
	payload := challenge.Payload{
		ChallengeID:   id,
		AppKey:        app.AppKey,
		Action:        action,
		Origin:        origin,
		Algorithm:     pow.AlgSHA256Target,
		Params:        params,
		PolicyVersion: app.PolicyVersion,
		IssuedAt:      now.Unix(),
		ExpiresAt:     out.ExpiresAt,
		Kind:          nextKind,
	}
	signed, err := g.Keys.Sign(payload, private)
	if err != nil {
		return nil, errx.ErrUnavailable
	}
	out.Challenge = signed
	return out, nil
}
