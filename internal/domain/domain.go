// Package domain holds storage-independent types shared by logic and repositories.
package domain

import (
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrDuplicate    = errors.New("already exists")
	ErrInvalidState = errors.New("invalid state for this operation")
)

var (
	appKeyPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	actionPattern    = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	secretIDPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
)

func ValidAppKey(s string) bool    { return appKeyPattern.MatchString(s) }
func ValidAction(s string) bool    { return actionPattern.MatchString(s) }
func ValidRequestID(s string) bool { return requestIDPattern.MatchString(s) }
func ValidSecretID(s string) bool  { return secretIDPattern.MatchString(s) }

// Challenge modes (per action) and kinds (per issued challenge).
const (
	ModeInvisible   = "invisible"
	ModeInteractive = "interactive"
	ModeAdaptive    = "adaptive"
	// ModeSlider is the phase-one mode name, kept as an input alias for
	// interactive with only the slider (migration 0004 converts stored rows).
	ModeSlider = "slider"

	KindInvisible     = "invisible"
	KindSlider        = "slider"
	KindRotate        = "rotate"
	KindJigsaw        = "jigsaw"
	KindSliderOrbit   = "slider_orbit"
	KindClickText     = "click_text"
	KindClickOrder    = "click_order"
	KindClickIcon     = "click_icon"
	KindTraceEnd      = "trace_end"
	KindClickShape    = "click_shape"
	KindClock         = "clock"
	KindGridCount     = "grid_count"
	KindMirror        = "mirror"
	KindSpatial       = "spatial"
	KindGestalt       = "gestalt"
	KindShadowAnomaly = "shadow_anomaly"
	KindHybridPop     = "hybrid_pop"
	KindGaborPop      = "gabor_pop"
	KindMotion        = "motion"
	KindSlitScan      = "slit_scan"
	KindSpatial3D     = "spatial_3d"
	KindFallback      = "fallback"

	SecurityStandard = "standard"
	SecurityStrict   = "strict"
	SecurityFortress = "fortress"
)

func ValidMode(m string) bool { return m == ModeInvisible || m == ModeInteractive || m == ModeAdaptive }

func ValidSecurityLevel(s string) bool {
	return s == SecurityStandard || s == SecurityStrict || s == SecurityFortress
}

func NormalizeSecurityLevel(s string) string {
	if ValidSecurityLevel(s) {
		return s
	}
	return SecurityStandard
}

// AllKinds lists every challenge kind (invisible, 20 interactive kinds, and fallback).
var AllKinds = []string{
	KindInvisible,
	KindSlider, KindRotate, KindJigsaw, KindSliderOrbit,
	KindClickText, KindClickOrder, KindClickIcon, KindTraceEnd,
	KindMirror, KindClickShape, KindClock, KindGridCount,
	KindSpatial, KindGestalt,
	KindShadowAnomaly, KindHybridPop, KindGaborPop,
	KindMotion, KindSlitScan, KindSpatial3D,
	KindFallback,
}

// InteractiveKinds lists the 20 interactive kinds an action may offer, easiest
// first: the order is the hardness ranking adaptive mode uses at high risk.
var InteractiveKinds = []string{
	KindSlider, KindRotate, KindJigsaw, KindSliderOrbit,
	KindClickText, KindClickOrder, KindClickIcon, KindTraceEnd,
	KindMirror, KindClickShape, KindClock, KindGridCount,
	KindSpatial, KindGestalt,
	KindShadowAnomaly, KindHybridPop, KindGaborPop,
	KindMotion, KindSlitScan, KindSpatial3D,
}

// WidgetKinds are the kinds added after browser widget 0.2.x (0.3.0 added
// mirror, clock, grid_count; 0.7.0 added slider_orbit, trace_end, gestalt,
// shadow_anomaly, hybrid_pop, gabor_pop, motion, slit_scan, spatial_3d). Older
// widgets (an npm install that was never upgraded) cannot show them and fail
// the challenge. The gateway cannot tell an old widget from a script that
// leaves its version out, so it never lowers the kinds on that basis; new
// actions start without these kinds instead, and the console warns when old
// widgets are still calling an app.
var WidgetKinds = []string{
	KindMirror, KindClock, KindGridCount,
	KindSliderOrbit, KindTraceEnd, KindGestalt,
	KindShadowAnomaly, KindHybridPop, KindGaborPop,
	KindMotion, KindSlitScan, KindSpatial3D,
}

// L4WidgetKinds are the kinds introduced in browser widget 0.7.0.
var L4WidgetKinds = []string{
	KindSliderOrbit, KindTraceEnd, KindGestalt,
	KindShadowAnomaly, KindHybridPop, KindGaborPop,
	KindMotion, KindSlitScan, KindSpatial3D,
}

// MinWidget is the widget version baseline tracked by widget:current;
// MinL4Widget is the widget version that renders all L4 kinds natively.
const (
	MinWidget   = "0.3.0"
	MinL4Widget = "0.7.0"
)

// NeedsNewWidget reports whether k is one of WidgetKinds.
func NeedsNewWidget(k string) bool { return slices.Contains(WidgetKinds, k) }

// NeedsL4Widget reports whether k requires browser widget 0.7.0+.
func NeedsL4Widget(k string) bool { return slices.Contains(L4WidgetKinds, k) }

// HighTierOnlyKind reports high-cognitive 3D kinds reserved for high-risk or
// fortress traffic during automatic medium-risk random selection.
func HighTierOnlyKind(k string) bool { return k == KindSpatial3D }

// DefaultKinds are the kinds a new action offers: every kind any widget
// version can show.
var DefaultKinds = slices.DeleteFunc(slices.Clone(InteractiveKinds), NeedsNewWidget)

// DragKind kinds are answered with a one-dimensional drag (end position plus
// trajectory); the jigsaw drag is two-dimensional and checked on its own.
func DragKind(k string) bool { return k == KindSlider || k == KindRotate || k == KindSliderOrbit }

// ClickKind kinds are answered with ordered clicks (including 1-Tap challenges).
func ClickKind(k string) bool {
	return k == KindClickText || k == KindClickOrder || k == KindClickIcon || k == KindClickShape ||
		k == KindClock || k == KindSpatial || k == KindTraceEnd || k == KindSpatial3D ||
		k == KindMotion || k == KindSlitScan || k == KindShadowAnomaly || k == KindHybridPop || k == KindGaborPop
}

// GridKind kinds are answered by selecting cells of a grid.
func GridKind(k string) bool { return k == KindGridCount || k == KindMirror || k == KindGestalt }

func ValidInteractiveKind(k string) bool {
	for _, v := range InteractiveKinds {
		if v == k {
			return true
		}
	}
	return false
}

// Hardest returns the hardest kind in kinds by the InteractiveKinds ranking.
func Hardest(kinds []string) string {
	best, rank := KindSlider, -1
	for _, k := range kinds {
		for i, v := range InteractiveKinds {
			if v == k && i > rank {
				best, rank = k, i
			}
		}
	}
	return best
}

// ActionPolicy is the per-action challenge configuration.
type ActionPolicy struct {
	Enabled bool
	Mode    string
	// Kinds are the interactive kinds this action may show; never empty.
	Kinds      []string
	Puzzles    int
	Difficulty uint64
	// ClientSelect lets the page choose among Kinds (kinds / levels in the
	// challenge request). Off by default: a bot would always ask for the
	// easiest kind.
	ClientSelect bool
	// RequireIntent requires POST /v1/challenges to carry a valid server-signed
	// bgi1 business intent ticket.
	RequireIntent bool
	// DurableConsume enforces SQL durable token consumption on POST /v1/verify
	// against Redis failover double-spend.
	DurableConsume bool
	// SecurityLevel selects standard, strict, or fortress L4 multi-round defense.
	SecurityLevel string
	// RejectExactIPChange rejects tokens whose exact IP bucket (IPv4 /32,
	// IPv6 /64) changed between issue, solve, and verify.
	RejectExactIPChange bool
}

type App struct {
	ID            int64
	AppKey        string
	Enabled       bool
	PolicyVersion int64
	// Origins are patterns normalized with NormalizeOriginPattern.
	Origins    []string
	Actions    map[string]ActionPolicy
	Background Background
	UI         AppUI
	// RiskMedium and RiskHigh override the gateway's global risk thresholds
	// when 0 < RiskMedium < RiskHigh; 0 uses the gateway defaults.
	RiskMedium int
	RiskHigh   int
	// IPList holds the app's IP/CIDR allow and block entries.
	IPList []ListEntry
}

// IP/CIDR list entry effects and per-app capacity bound.
const (
	ListBlock = "block"
	ListAllow = "allow"

	MaxListEntries = 200
)

func ValidListEffect(e string) bool { return e == ListBlock || e == ListAllow }

// ListEntry is one IP or CIDR allow/block rule attached to an app.
type ListEntry struct {
	Prefix    netip.Prefix
	Effect    string
	ExpiresAt *time.Time
}

// NormalizeCIDR parses a bare IPv4/IPv6 address or CIDR prefix and returns its
// canonical masked prefix (e.g. "203.0.113.5" -> "203.0.113.5/32",
// "198.51.100.9/24" -> "198.51.100.0/24", "2001:DB8::1/48" -> "2001:db8::/48").
func NormalizeCIDR(raw string) (netip.Prefix, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 64 {
		return netip.Prefix{}, false
	}
	if strings.Contains(raw, "/") {
		p, err := netip.ParsePrefix(raw)
		if err != nil || !p.IsValid() || p.Addr().Zone() != "" || p.Addr().Is4In6() {
			return netip.Prefix{}, false
		}
		return p.Masked(), true
	}
	a, err := netip.ParseAddr(raw)
	if err != nil || !a.IsValid() || a.Zone() != "" {
		return netip.Prefix{}, false
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), true
}

// MatchIP evaluates the app's IP/CIDR rules for addr at now, returning
// ListBlock, ListAllow, or "" when no active rule matches. Entries whose
// ExpiresAt is not after now are ignored, and ListBlock always beats ListAllow
// when overlapping CIDRs match.
func (s *App) MatchIP(addr netip.Addr, now time.Time) string {
	if s == nil || !addr.IsValid() || len(s.IPList) == 0 {
		return ""
	}
	addr = addr.Unmap()
	allowed := false
	for _, e := range s.IPList {
		if e.ExpiresAt != nil && !e.ExpiresAt.After(now) {
			continue
		}
		if !e.Prefix.Contains(addr) {
			continue
		}
		if e.Effect == ListBlock {
			return ListBlock
		}
		if e.Effect == ListAllow {
			allowed = true
		}
	}
	if allowed {
		return ListAllow
	}
	return ""
}

// Background modes: where an app's challenge pictures come from.
const (
	BackgroundMixed      = "mixed"      // photos and procedural pictures, half each
	BackgroundPhoto      = "photo"      // photos only
	BackgroundProcedural = "procedural" // procedural pictures only
)

func ValidBackgroundMode(m string) bool {
	return m == BackgroundMixed || m == BackgroundPhoto || m == BackgroundProcedural
}

// MaxBackgroundUploads bounds an app's uploaded photos; each is about
// 50–120 KB and the gateway keeps them in memory.
const MaxBackgroundUploads = 50

// Background is an app's picture setting. Photos come from the built-in
// library (unless NoBuiltin) and the app's uploads; with none, every picture
// is procedural whatever the mode. The zero value is the default setting.
type Background struct {
	Mode      string // "" is BackgroundMixed
	NoBuiltin bool
	// Uploads counts the app's photos; Version changes whenever they do.
	Uploads int
	Version int64
}

// Default reports whether b is the setting a new app starts with, so its
// challenges can come from the shared pre-generated pool.
func (b Background) Default() bool {
	return (b.Mode == "" || b.Mode == BackgroundMixed) && !b.NoBuiltin && b.Uploads == 0
}

// BuiltinShard returns the shared built-in pool shard name ("mixed", "photo",
// or "procedural") when b uses no private uploads, or "" when b depends on
// per-app uploaded photos.
func (b Background) BuiltinShard() string {
	if b.Mode == BackgroundProcedural || (b.NoBuiltin && b.Uploads == 0) {
		return BackgroundProcedural
	}
	if b.Uploads > 0 || b.NoBuiltin {
		return ""
	}
	if b.Mode == BackgroundPhoto {
		return BackgroundPhoto
	}
	return BackgroundMixed
}

// AllowsOrigin reports whether a normalized request origin matches one of
// the app's origin patterns (see NormalizeOriginPattern).
func (s *App) AllowsOrigin(origin string) bool {
	for _, p := range s.Origins {
		if OriginMatches(p, origin) {
			return true
		}
	}
	return false
}

// SecretPair is an app's server credential, like Yidun's secretId/secretKey.
// SecretKey is the decrypted HMAC key; it never leaves the gateway process.
type SecretPair struct {
	SecretID  string
	AppID     int64
	SecretKey []byte
	Enabled   bool
	ExpiresAt *time.Time
}

func (k *SecretPair) Usable(now time.Time) bool {
	return k.Enabled && len(k.SecretKey) > 0 && (k.ExpiresAt == nil || now.Before(*k.ExpiresAt))
}

// appID is an app's package name or bundle id: dot, dash or underscore
// separated lower-case words, e.g. com.example.shop.
var appID = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*$`)

// NormalizeOrigin returns scheme://host[:port] in lower case with default
// ports removed. Anything that is not a bare http(s) origin is rejected,
// except app://<package name>: the origin a native app (or the logic layer
// of a uni-app App) claims, since its WebView has no usable origin of its
// own. Browsers never send such an Origin, so web pages cannot claim it.
func NormalizeOrigin(raw string) (string, bool) {
	if raw == "" || raw == "null" || len(raw) > 255 {
		return "", false
	}
	if id, ok := strings.CutPrefix(strings.ToLower(raw), "app://"); ok {
		id = strings.TrimSuffix(id, "/")
		if !appID.MatchString(id) {
			return "", false
		}
		return "app://" + id, true
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", false
	}
	if u.Path != "" && u.Path != "/" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", false
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		return scheme + "://" + host + ":" + port, true
	}
	return scheme + "://" + host, true
}

// AnyOrigin is the pattern allowing every origin, including app:// ones.
const AnyOrigin = "*"

// wildcardHost marks a subdomain wildcard: scheme://*.example.com[:port].
const wildcardHost = "://*."

// NormalizeOriginPattern accepts an exact origin (see NormalizeOrigin), the
// subdomain wildcard scheme://*.domain[:port], or AnyOrigin. The wildcard
// matches any depth of subdomain but not the domain itself, with the same
// scheme and port, like a wildcard TLS certificate covering more levels. The
// domain must have at least two labels, so *.com is refused.
func NormalizeOriginPattern(raw string) (string, bool) {
	if raw == AnyOrigin {
		return AnyOrigin, true
	}
	if !strings.Contains(raw, "*") {
		return NormalizeOrigin(raw)
	}
	scheme, rest, ok := strings.Cut(strings.ToLower(raw), wildcardHost)
	if !ok || strings.Contains(rest, "*") {
		return "", false
	}
	// Normalize with a stand-in label, then put the wildcard back.
	const stand = "wildcard."
	n, ok := NormalizeOrigin(scheme + "://" + stand + rest)
	if !ok || strings.HasPrefix(n, "app://") || !strings.HasPrefix(n, scheme+"://"+stand) {
		return "", false
	}
	domain := n[len(scheme+"://"+stand):]
	host, _, _ := strings.Cut(domain, ":")
	if !strings.Contains(host, ".") || strings.HasPrefix(host, "[") || strings.HasPrefix(host, ".") {
		return "", false
	}
	return scheme + wildcardHost + domain, true
}

// OriginMatches reports whether a normalized origin matches a normalized
// pattern. verifyScript in the repository package mirrors this in Lua; keep
// them in step.
func OriginMatches(pattern, origin string) bool {
	if pattern == AnyOrigin {
		return true
	}
	i := strings.Index(pattern, wildcardHost)
	if i < 0 {
		return pattern == origin
	}
	prefix, suffix := pattern[:i+len("://")], pattern[i+len(wildcardHost)-1:]
	return len(origin) > len(prefix)+len(suffix) && strings.HasPrefix(origin, prefix) && strings.HasSuffix(origin, suffix)
}
