// Package risk turns browser and server signals into an explainable score.
//
// Every rule has a fixed weight and a reason code; there is no model to train.
// Browser signals can be forged by a determined attacker: their job is to make
// cheap automation visible and expensive automation necessary. Server facts
// (failure history, request rate, header consistency) cannot be forged.
package risk

import (
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Signals is what the widget reports. Unknown fields are ignored on decode;
// a missing struct means the client sent no signals at all.
type Signals struct {
	// Environment, collected once when the widget loads.
	Webdriver          bool `json:"webdriver"`
	HeadlessUA         bool `json:"headless_ua"`
	SoftwareGL         bool `json:"software_gl"`
	ZeroOuter          bool `json:"zero_outer"`
	DesktopNoPlugins   bool `json:"desktop_no_plugins"`
	NoLanguages        bool `json:"no_languages"`
	UAPlatformMismatch bool `json:"ua_platform_mismatch"`
	PermissionMismatch bool `json:"permission_mismatch"`
	// WorkerMismatch: DedicatedWorker WorkerNavigator disagrees with main-thread
	// navigator or still carries webdriver / HeadlessChrome flags.
	WorkerMismatch bool `json:"worker_mismatch"`
	// MediaMismatch: screen geometry or CSS pointer media queries contradict the
	// reported user agent or touch capabilities.
	MediaMismatch bool `json:"media_mismatch"`
	// CanvasTampered: 2D canvas readbacks contain injected anti-detect noise or
	// return an all-zero stub buffer.
	CanvasTampered    bool `json:"canvas_tampered"`
	AutomationGlobals bool `json:"automation_globals"`
	// CDP: the page's console is being read over the DevTools protocol, as
	// Puppeteer, Playwright and an open DevTools window do.
	CDP bool `json:"cdp"`
	// NativeTampered: a native function or property the widget checks has
	// been replaced or redefined (navigator.webdriver spoofing and the like).
	NativeTampered bool   `json:"native_tampered"`
	UserAgent      string `json:"user_agent"`

	// Interaction, up to the click (issue) or the end of the drag (solve).
	MsToClick               int    `json:"ms_to_click"`
	PointerMovesBeforeClick int    `json:"pointer_moves_before_click"`
	UntrustedEvent          bool   `json:"untrusted_event"`
	PointerType             string `json:"pointer_type"`
	// Activation is "auto" when the widget started without a click (inline
	// mode, the auto attribute): the click rules have nothing to judge.
	Activation string `json:"activation"`
}

// AutoStart reports a widget that started without a click. The gateway then
// never lets the attempt pass invisibly, so claiming it gains a bot nothing.
func (s *Signals) AutoStart() bool { return s != nil && s.Activation == ActivationAuto }

// ActivationAuto is Signals.Activation for a start without a click.
const ActivationAuto = "auto"

// Facts are observed by the gateway itself.
type Facts struct {
	RecentFailures int
	// PrefixFailures counts failed solves from the client's whole network
	// prefix (IPv4 /24, IPv6 /48), which rotating addresses does not reset.
	PrefixFailures int
	NearRateLimit  bool
	HeaderUA       string
	Origin         string
	Fallback       bool
	// Trusted-proxy TLS fingerprint (e.g. JA4), ASN network class, and browser request headers.
	TLSFingerprint  string
	ASNClass        string
	SecCHUA         string
	SecCHUAPlatform string
	SecCHUAMobile   string
	SecFetchMode    string
	// UnsealedSignalsScore is added when plain signals arrived without a
	// valid rotating seal from /sdk/v1/signals.js; 0 disables it.
	UnsealedSignalsScore int
	// Grinding is true when the client repeatedly requested interactive
	// challenges without completing them (anti-grinding / puzzle cherry-picking).
	Grinding bool
	// IntentHighRate and IntentFailures track per-bgi1 intent_hash abuse across
	// rotating residential proxy pools.
	IntentHighRate bool
	IntentFailures int
}

// Reason codes. They go to the business server via verify, never to the browser.
const (
	ReasonWebdriver          = "WEBDRIVER"
	ReasonHeadlessUA         = "HEADLESS_UA"
	ReasonAutomationGlobals  = "AUTOMATION_GLOBALS"
	ReasonUntrustedEvent     = "UNTRUSTED_EVENT"
	ReasonSoftwareGL         = "SOFTWARE_GL"
	ReasonZeroOuter          = "ZERO_OUTER"
	ReasonPermissionMismatch = "PERMISSION_MISMATCH"
	ReasonUAPlatformMismatch = "UA_PLATFORM_MISMATCH"
	ReasonNoLanguages        = "NO_LANGUAGES"
	ReasonDesktopNoPlugins   = "DESKTOP_NO_PLUGINS"
	ReasonClickWithoutMove   = "CLICK_WITHOUT_MOVE"
	ReasonFastClick          = "FAST_CLICK"
	ReasonNoSignals          = "NO_SIGNALS"
	ReasonUAHeaderMismatch   = "UA_HEADER_MISMATCH"
	ReasonIPRecentFailures   = "IP_RECENT_FAILURES"
	ReasonIPHighRate         = "IP_HIGH_RATE"
	ReasonFallbackChosen     = "FALLBACK_CHOSEN"
	// The slider was completed with arrow keys. That path skips the drag
	// heuristics for accessibility, so a script can claim it; flag it.
	ReasonKeyboardInput = "KEYBOARD_INPUT"
	// The answer came from touch, which skips the mouse-only heuristics
	// (straight drags, clicks without moves). Informational, like fallback:
	// every relaxed path stays visible to the business server.
	ReasonTouchInput = "TOUCH_INPUT"
	// The action called for an interactive challenge but the gateway had no
	// image capacity for the app (its quota, or every generator busy), so the
	// client got harder PoW alone. Informational: the business server may
	// require another check.
	ReasonCapacityDegraded = "CAPACITY_DEGRADED"
	// Signals came without any interaction telemetry: the widget always
	// reports how long the page was open before activation.
	ReasonNoInteraction = "NO_INTERACTION"
	// A Windows or desktop Linux user agent claimed a touch or pen pointer,
	// which relaxes the mouse-only checks.
	ReasonDesktopTouch = "DESKTOP_TOUCH"
	// Many failed solves from the client's network prefix.
	ReasonPrefixFailures = "PREFIX_RECENT_FAILURES"
	// The rest are observed by the gateway between issue and solve.
	//
	// The solve came from another network prefix than the issue: a relay to a
	// solving farm, or a phone that switched networks.
	ReasonIPChanged = "IP_CHANGED"
	// An image challenge came back sooner after issue than a person can look
	// at it and answer.
	ReasonSolveTooFast = "SOLVE_TOO_FAST"
	// The answer claimed touch or pen although the challenge was requested
	// with another pointer; the mouse rules applied.
	ReasonPointerMismatch = "POINTER_MISMATCH"
	ReasonCDP             = "CDP"
	ReasonNativeTampered  = "NATIVE_TAMPERED"
	ReasonWorkerMismatch  = "WORKER_MISMATCH"
	ReasonMediaMismatch   = "MEDIA_MISMATCH"
	ReasonCanvasTampered  = "CANVAS_TAMPERED"
	// ReasonUnsealedSignals: plain JSON signals were submitted without a valid
	// rotating seal when Risk.UnsealedSignalsScore > 0.
	ReasonUnsealedSignals = "UNSEALED_SIGNALS"
	// ReasonClientHintsMismatch: Sec-CH-UA* or Sec-Fetch-Mode contradicts a
	// real browser request or the User-Agent header.
	ReasonClientHintsMismatch = "CLIENT_HINTS_MISMATCH"
	// ReasonTLSUAMismatch: a trusted proxy's TLS/JA4 fingerprint shows a
	// non-browser TLS stack while User-Agent claims a browser.
	ReasonTLSUAMismatch = "TLS_UA_MISMATCH"
	// ReasonIDCNetwork: a trusted proxy classified the caller's ASN as a
	// hosting, cloud, or datacenter network (X-BG-ASN-Class).
	ReasonIDCNetwork = "IDC_NETWORK"
	// ReasonVerifyIPChanged: verify's optional client_ip belongs to a
	// different network prefix than the solver's IP (informational).
	ReasonVerifyIPChanged = "VERIFY_IP_CHANGED"
	// ReasonTrajectorySmooth: a long drag whose speed never wavers the way a
	// hand's does, the mark of a generated easing curve.
	ReasonTrajectorySmooth = "TRAJECTORY_SMOOTH"
	// ReasonAppUnderAttack: the app's failure rate spiked, so every risk
	// level is raised one step for a while (informational, no weight).
	ReasonAppUnderAttack = "APP_UNDER_ATTACK"
	// ReasonIPAllowlisted: the client matched an app IP/CIDR allow entry and
	// bypassed interactive escalation while still completing verified PoW.
	ReasonIPAllowlisted = "IP_ALLOWLISTED"
	// ReasonClickPathSuspicious: pointer path telemetry on a click or grid
	// challenge violated Fitts's Law or showed synthetic collinearity.
	ReasonClickPathSuspicious = "CLICK_PATH_SUSPICIOUS"
	// ReasonChallengeGrinding: repeated interactive challenge requests without
	// solving (cherry-picking easier puzzles or harvesting samples).
	ReasonChallengeGrinding = "CHALLENGE_GRINDING"
	// ReasonSessionMismatch: /v1/solutions arrived from a different browser/TLS
	// environment or stripped the /v1/challenges signal seal (split-session relay).
	ReasonSessionMismatch = "SESSION_MISMATCH"
	// ReasonIntentHighRate: a single bgi1 business intent_hash exceeded its
	// normal challenge issuance rate across IPs.
	ReasonIntentHighRate = "INTENT_HIGH_RATE"
	// ReasonIntentFailures: failed solves accumulated against a bgi1 intent_hash.
	ReasonIntentFailures = "INTENT_RECENT_FAILURES"
	// ReasonAgentReasoningPause: 1.5–15 s dead pointer silence after opening a
	// challenge followed by a ballistic VLM GUI-agent execution burst.
	ReasonAgentReasoningPause = "AGENT_REASONING_PAUSE"
	// ReasonDwellSuspicious: pointerdown->pointerup press durations were sub-6ms
	// or machine-uniform across multiple taps.
	ReasonDwellSuspicious = "DWELL_SUSPICIOUS"
	// ReasonExactIPChanged: /v1/solutions came from a different exact IP bucket
	// (/32 or /64) than /v1/challenges (proxy pool rotation within one /24).
	ReasonExactIPChanged = "EXACT_IP_CHANGED"
	// ReasonCriticalRisk: informational L4 extreme-risk marker in risk_reasons
	// while keeping risk_level within the 3-value SDK contract (low|medium|high).
	ReasonCriticalRisk = "CRITICAL_RISK"
)

// Pointer types the widget reports. Anything else is treated as a mouse, the
// strictest path, so an invented value never relaxes a check.
const (
	PointerMouse    = "mouse"
	PointerTouch    = "touch"
	PointerPen      = "pen"
	PointerKeyboard = "keyboard"
)

// NormalizePointer maps a client-reported pointer type onto the known set.
func NormalizePointer(pt string) string {
	switch pt {
	case PointerTouch, PointerPen, PointerKeyboard:
		return pt
	default:
		return PointerMouse
	}
}

// Weights are the whole policy; tests pin them so changes are deliberate.
var Weights = map[string]int{
	ReasonWebdriver:           60,
	ReasonHeadlessUA:          60,
	ReasonAutomationGlobals:   50,
	ReasonUntrustedEvent:      50,
	ReasonWorkerMismatch:      45,
	ReasonTLSUAMismatch:       45,
	ReasonIDCNetwork:          25,
	ReasonNoSignals:           40,
	ReasonClientHintsMismatch: 35,
	ReasonUAHeaderMismatch:    30,
	ReasonSoftwareGL:          25,
	ReasonZeroOuter:           25,
	ReasonClickWithoutMove:    20,
	ReasonPermissionMismatch:  20,
	ReasonUAPlatformMismatch:  20,
	ReasonNoLanguages:         15,
	ReasonFastClick:           15,
	ReasonIPHighRate:          15,
	ReasonDesktopNoPlugins:    10,
	ReasonKeyboardInput:       15,
	ReasonNoInteraction:       20,
	ReasonDesktopTouch:        10,
	ReasonPrefixFailures:      15,
	ReasonIPChanged:           15,
	ReasonSolveTooFast:        25,
	ReasonPointerMismatch:     15,
	// Also an open DevTools window: a puzzle for the developer, not a block.
	ReasonCDP:                 25,
	ReasonNativeTampered:      40,
	ReasonMediaMismatch:       25,
	ReasonCanvasTampered:      30,
	ReasonClickPathSuspicious: 25,
	ReasonTrajectorySmooth:    15,
	ReasonChallengeGrinding:   50,
	ReasonSessionMismatch:     35,
	ReasonIntentHighRate:      35,
	ReasonIntentFailures:      0, // dynamic: 25..45 in Assess
	ReasonAgentReasoningPause: 35,
	ReasonDwellSuspicious:     25,
	ReasonExactIPChanged:      20,
	ReasonCriticalRisk:        0, // informational L4 extreme-risk marker
	ReasonUnsealedSignals:     0, // dynamic: configured via Risk.UnsealedSignalsScore
	ReasonVerifyIPChanged:     0, // informational: step-up / Guard.RejectIPChange
	ReasonAppUnderAttack:      0, // informational: the level is raised instead
	ReasonFallbackChosen:      0, // informational: the business server decides
	ReasonTouchInput:          0, // informational
	ReasonCapacityDegraded:    0, // informational
	ReasonIPAllowlisted:       0, // informational: matched app IP allowlist
}

const (
	failureWeight = 10
	failureCap    = 40
	fastClickMs   = 300
	// prefixFailures failed solves from one network prefix within the
	// failure window add ReasonPrefixFailures.
	prefixFailures = 10
)

type Assessment struct {
	Score   int
	Reasons []string
}

// Add merges another assessment, capping at 100 and de-duplicating reasons.
func (a Assessment) Add(b Assessment) Assessment {
	seen := map[string]bool{}
	out := Assessment{Score: min(100, a.Score+b.Score)}
	for _, r := range append(append([]string{}, a.Reasons...), b.Reasons...) {
		if !seen[r] {
			seen[r] = true
			out.Reasons = append(out.Reasons, r)
		}
	}
	return out
}

// Assess scores one request. s is nil when the client sent no signals.
func Assess(s *Signals, f Facts) Assessment {
	var hits []string
	extra := 0
	hit := func(cond bool, reason string) {
		if cond {
			hits = append(hits, reason)
		}
	}
	if s == nil {
		hit(true, ReasonNoSignals)
	} else {
		hit(s.Webdriver, ReasonWebdriver)
		hit(s.HeadlessUA, ReasonHeadlessUA)
		hit(s.AutomationGlobals, ReasonAutomationGlobals)
		hit(s.CDP, ReasonCDP)
		hit(s.NativeTampered, ReasonNativeTampered)
		hit(s.WorkerMismatch, ReasonWorkerMismatch)
		hit(s.MediaMismatch, ReasonMediaMismatch)
		hit(s.CanvasTampered, ReasonCanvasTampered)
		hit(s.UntrustedEvent, ReasonUntrustedEvent)
		hit(s.SoftwareGL, ReasonSoftwareGL)
		hit(s.ZeroOuter, ReasonZeroOuter)
		hit(s.PermissionMismatch, ReasonPermissionMismatch)
		hit(s.UAPlatformMismatch, ReasonUAPlatformMismatch)
		hit(s.NoLanguages, ReasonNoLanguages)
		hit(s.DesktopNoPlugins, ReasonDesktopNoPlugins)
		// Touch taps and keyboard activation legitimately have no prior
		// moves; an automatic start has no click at all.
		click := !s.AutoStart()
		hit(click && NormalizePointer(s.PointerType) == PointerMouse && s.PointerMovesBeforeClick == 0, ReasonClickWithoutMove)
		hit(click && s.MsToClick > 0 && s.MsToClick < fastClickMs, ReasonFastClick)
		hit(s.MsToClick <= 0, ReasonNoInteraction)
		pointer := NormalizePointer(s.PointerType)
		hit((pointer == PointerTouch || pointer == PointerPen) && DesktopUA(f.HeaderUA), ReasonDesktopTouch)
		// Both sides go through CleanUA: the header copy already has.
		ua := CleanUA(s.UserAgent)
		hit(ua != "" && f.HeaderUA != "" && ua != CleanUA(f.HeaderUA), ReasonUAHeaderMismatch)
		if f.UnsealedSignalsScore > 0 {
			hits = append(hits, ReasonUnsealedSignals)
			extra += f.UnsealedSignalsScore
		}
	}
	hit(clientHintsMismatch(f), ReasonClientHintsMismatch)
	hit(tlsUAMismatch(f), ReasonTLSUAMismatch)
	hit(idcNetwork(f), ReasonIDCNetwork)
	if f.RecentFailures > 0 {
		hits = append(hits, ReasonIPRecentFailures)
		extra += min(failureCap, f.RecentFailures*failureWeight)
	}
	hit(f.PrefixFailures >= prefixFailures, ReasonPrefixFailures)
	hit(f.NearRateLimit, ReasonIPHighRate)
	hit(f.Grinding, ReasonChallengeGrinding)
	hit(f.IntentHighRate, ReasonIntentHighRate)
	if f.IntentFailures > 0 {
		hits = append(hits, ReasonIntentFailures)
		extra += min(45, 15+f.IntentFailures*10)
	}
	hit(f.Fallback, ReasonFallbackChosen)

	score := extra
	for _, r := range hits {
		score += Weights[r]
	}
	sort.Strings(hits)
	return Assessment{Score: min(100, score), Reasons: hits}
}

// HeaderMismatches evaluates HTTP/TLS/UA consistency on /v1/solutions so a
// split-session solver script cannot spoof or mismatch headers after /v1/challenges.
func HeaderMismatches(s *Signals, f Facts) []string {
	var out []string
	if clientHintsMismatch(f) {
		out = append(out, ReasonClientHintsMismatch)
	}
	if tlsUAMismatch(f) {
		out = append(out, ReasonTLSUAMismatch)
	}
	if idcNetwork(f) {
		out = append(out, ReasonIDCNetwork)
	}
	if s != nil {
		ua := CleanUA(s.UserAgent)
		if ua != "" && f.HeaderUA != "" && ua != CleanUA(f.HeaderUA) {
			out = append(out, ReasonUAHeaderMismatch)
		}
		pt := NormalizePointer(s.PointerType)
		if (pt == PointerTouch || pt == PointerPen) && DesktopUA(f.HeaderUA) {
			out = append(out, ReasonDesktopTouch)
		}
	}
	return out
}

const (
	LevelLow    = "low"
	LevelMedium = "medium"
	LevelHigh   = "high"
)

// Raise is the level one step above level (high stays high).
func Raise(level string) string {
	if level == LevelLow {
		return LevelMedium
	}
	return LevelHigh
}

func Level(score, medium, high int) string {
	switch {
	case score >= high:
		return LevelHigh
	case score >= medium:
		return LevelMedium
	default:
		return LevelLow
	}
}

// DesktopUA reports a Windows or desktop Linux user agent. Macs are left out:
// iPadOS Safari presents itself as a Mac, and ChromeOS devices often have
// touch screens.
func DesktopUA(ua string) bool {
	if strings.Contains(ua, "Mobile") || strings.Contains(ua, "Android") || strings.Contains(ua, "CrOS") {
		return false
	}
	return strings.Contains(ua, "Windows NT") || strings.Contains(ua, "X11; Linux") || strings.Contains(ua, "X11; Ubuntu")
}

// CleanUA bounds a client-reported user agent before comparison.
func CleanUA(ua string) string {
	if len(ua) > 512 {
		ua = ua[:512]
	}
	return strings.TrimSpace(ua)
}

// Contradictions are combinations of signals that one browser should not
// report together. Each signal on its own already scores; these are counted
// for the console only (docs/sdk-hardening.md §6 step 2): when one of them
// grows on an app, someone is likely editing the widget's report rather than
// running a real browser, and the single-signal rules are being dodged.
const (
	// The page is driven over the DevTools protocol, yet navigator.webdriver
	// reads false: hidden by a stealth plugin, or a person with DevTools open.
	ComboCDPNoWebdriver = "CDP_NO_WEBDRIVER"
	// Native functions were redefined, yet navigator.webdriver reads false:
	// the usual way to fake that flag.
	ComboTamperedNoWebdriver = "TAMPERED_NO_WEBDRIVER"
	// DedicatedWorker WorkerNavigator disagrees with main-thread navigator, yet
	// navigator.webdriver reads false on the main thread.
	ComboWorkerNoWebdriver = "WORKER_NO_WEBDRIVER"
	// 2D canvas readbacks are tampered or randomized, yet navigator.webdriver
	// reads false: anti-detect browser or fingerprint-noise extension.
	ComboCanvasNoWebdriver = "CANVAS_NO_WEBDRIVER"
	// Every environment signal is clean, but the click came with no pointer
	// move before it: a copied environment with a scripted click.
	ComboCleanNoMove = "CLEAN_NO_MOVE"
	// Every environment signal is clean, but the events were dispatched by
	// script.
	ComboCleanUntrusted = "CLEAN_UNTRUSTED"
	// Every environment signal is clean, but the user agent the page reports
	// is not the one in the request header.
	ComboCleanUAMismatch = "CLEAN_UA_MISMATCH"
	// Every environment signal is clean, but there is no interaction
	// telemetry at all: a report put together by hand.
	ComboCleanNoInteraction = "CLEAN_NO_INTERACTION"
)

// Combos lists the contradictions in display order.
var Combos = []string{ComboCDPNoWebdriver, ComboTamperedNoWebdriver, ComboWorkerNoWebdriver, ComboCanvasNoWebdriver,
	ComboCleanNoMove, ComboCleanUntrusted, ComboCleanUAMismatch, ComboCleanNoInteraction}

// EnvFlagged reports whether any environment signal (collected when the
// widget loads) is set.
func (s *Signals) EnvFlagged() bool {
	return s.Webdriver || s.HeadlessUA || s.AutomationGlobals || s.CDP || s.NativeTampered || s.WorkerMismatch ||
		s.MediaMismatch || s.CanvasTampered ||
		s.SoftwareGL || s.ZeroOuter || s.PermissionMismatch || s.UAPlatformMismatch || s.NoLanguages || s.DesktopNoPlugins
}

// Contradictions returns the combos s matches. headerUA is the request's
// User-Agent header, already through CleanUA.
func Contradictions(s *Signals, headerUA string) []string {
	if s == nil {
		return nil
	}
	var out []string
	add := func(cond bool, c string) {
		if cond {
			out = append(out, c)
		}
	}
	add(s.CDP && !s.Webdriver, ComboCDPNoWebdriver)
	add(s.NativeTampered && !s.Webdriver, ComboTamperedNoWebdriver)
	add(s.WorkerMismatch && !s.Webdriver, ComboWorkerNoWebdriver)
	add(s.CanvasTampered && !s.Webdriver, ComboCanvasNoWebdriver)
	if !s.EnvFlagged() {
		add(!s.AutoStart() && NormalizePointer(s.PointerType) == PointerMouse && s.MsToClick > 0 && s.PointerMovesBeforeClick == 0, ComboCleanNoMove)
		add(s.UntrustedEvent, ComboCleanUntrusted)
		ua := CleanUA(s.UserAgent)
		add(ua != "" && headerUA != "" && ua != headerUA, ComboCleanUAMismatch)
		add(s.MsToClick <= 0, ComboCleanNoInteraction)
	}
	return out
}

func clientHintsMismatch(f Facts) bool {
	if ch := strings.ToLower(f.SecCHUA); ch != "" {
		if strings.Contains(ch, "headlesschrome") || strings.Contains(ch, "phantomjs") {
			return true
		}
	}
	if plat := normalizeHintPlatform(f.SecCHUAPlatform); plat != "" {
		if os := uaOS(f.HeaderUA); os != "" && plat != os {
			return true
		}
	}
	if strings.TrimSpace(f.SecCHUAMobile) == "?1" && DesktopUA(f.HeaderUA) {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(f.SecFetchMode), "navigate") {
		return true
	}
	return false
}

func normalizeHintPlatform(raw string) string {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(raw), `"`)) {
	case "windows":
		return "windows"
	case "macos", "mac os x", "mac":
		return "macos"
	case "linux":
		return "linux"
	case "android":
		return "android"
	case "ios":
		return "ios"
	case "chrome os", "chromium os", "cros":
		return "chrome os"
	default:
		return ""
	}
}

func uaOS(ua string) string {
	u := strings.ToLower(ua)
	switch {
	case strings.Contains(u, "android"):
		return "android"
	case strings.Contains(u, "iphone") || strings.Contains(u, "ipad") || strings.Contains(u, "ipod"):
		return "ios"
	case strings.Contains(u, "windows"):
		return "windows"
	case strings.Contains(u, "cros"):
		return "chrome os"
	case strings.Contains(u, "macintosh") || strings.Contains(u, "mac os x"):
		return "macos"
	case strings.Contains(u, "linux") || strings.Contains(u, "ubuntu"):
		return "linux"
	default:
		return ""
	}
}

var ja4Pattern = regexp.MustCompile(`^[tq](10|11|12|13)[di][0-9]{2}[0-9]{2}[A-Za-z0-9]{2}_[0-9a-f]{12}_[0-9a-f]{12}$`)

func claimsBrowserUA(ua string) bool {
	return strings.Contains(ua, "Chrome/") || strings.Contains(ua, "Firefox/") ||
		strings.Contains(ua, "Safari/") || strings.Contains(ua, "Edg/")
}

func isDomainOrigin(origin string) bool {
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	_, err = netip.ParseAddr(host)
	return err != nil
}

func tlsUAMismatch(f Facts) bool {
	fp := strings.TrimSpace(f.TLSFingerprint)
	if fp == "" || !claimsBrowserUA(f.HeaderUA) {
		return false
	}
	for _, tok := range strings.FieldsFunc(strings.ToLower(fp), func(r rune) bool {
		return r == ',' || r == ';' || r == ':' || r == '=' || r == ' ' || r == '\t'
	}) {
		switch tok {
		case "bot", "script", "non-browser":
			return true
		}
	}
	if !ja4Pattern.MatchString(fp) {
		return false
	}
	tlsVer := fp[1:3]
	sni := fp[3]
	ciphers, _ := strconv.Atoi(fp[4:6])
	exts, _ := strconv.Atoi(fp[6:8])
	alpn := fp[8:10]
	return alpn == "00" || ciphers < 5 || exts < 5 || tlsVer == "10" || tlsVer == "11" || (sni == 'i' && isDomainOrigin(f.Origin))
}

func idcNetwork(f Facts) bool {
	cls := strings.TrimSpace(f.ASNClass)
	if cls == "" {
		return false
	}
	for _, tok := range strings.FieldsFunc(strings.ToLower(cls), func(r rune) bool {
		return r == ',' || r == ';' || r == ':' || r == '=' || r == ' ' || r == '\t' || r == '/' || r == '|'
	}) {
		switch tok {
		case "idc", "hosting", "datacenter", "data_center", "data-center", "cloud", "vps", "colocation":
			return true
		}
	}
	return false
}
