package botguard

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Reason codes of a rejected token (api/contract-v1.md). The gateway may add
// new ones; any reason, known or not, is still a rejection.
const (
	ReasonTokenInvalid     = "TOKEN_INVALID"
	ReasonTokenExpired     = "TOKEN_EXPIRED"
	ReasonTokenConsumed    = "TOKEN_CONSUMED"
	ReasonAppMismatch      = "APP_MISMATCH"
	ReasonActionMismatch   = "ACTION_MISMATCH"
	ReasonOriginNotAllowed = "ORIGIN_NOT_ALLOWED"
	ReasonIntentMismatch   = "INTENT_MISMATCH"
)

// Step-up reasons. The gateway passed these tokens, but how they were earned
// is cheap for a bot: the accessible fallback and the capacity-degraded path
// are proof of work only, and a high-risk client may be automation that
// solved the hardest picture. Guard rejects them by default with these
// reasons, so the business can ask for something more (an SMS code, say);
// AllowFallback, AllowDegraded and AllowHighRisk opt back in.
const (
	ReasonStepUpFallback = "STEP_UP_FALLBACK"
	ReasonStepUpDegraded = "STEP_UP_DEGRADED"
	ReasonStepUpHighRisk = "STEP_UP_HIGH_RISK"
)

// Gateway values the step-up policy reads.
const (
	KindFallback         = "fallback"
	RiskHigh             = "high"
	RiskCapacityDegraded = "CAPACITY_DEGRADED"
)

// Network-change risk reasons. ReasonIPChanged means the solve came from a
// different network prefix (IPv4 /24, IPv6 /48) than issue;
// ReasonExactIPChanged means the exact IP bucket (IPv4 /32, IPv6 /64) changed
// within the same prefix between issue, solve, or verify;
// ReasonVerifyIPChanged means VerifyRequest.ClientIP is in a different
// network prefix than solve (or the gateway rejected the token directly when
// reject_exact_ip_change is enabled on the action). When RejectIPChange is
// enabled on a Guard, ReasonVerifyIPChanged is also used as Result.Reason on
// rejection.
const (
	ReasonIPChanged       = "IP_CHANGED"
	ReasonExactIPChanged  = "EXACT_IP_CHANGED"
	ReasonVerifyIPChanged = "VERIFY_IP_CHANGED"
)

// VerifyRequest is one verify call. Keep RequestID stable for the whole
// business operation: retries after an unknown result must reuse it, never
// mint a new one.
type VerifyRequest struct {
	AppKey string
	// Token is whatever the browser submitted, e.g. the botguard_token field.
	Token string
	// Action is fixed by the handler, never taken from the browser.
	Action    string
	RequestID string
	// ClientIP is the visitor's IPv4 or IPv6 address (optional, without port).
	// When non-empty, the gateway compares its network prefix (IPv4 /24,
	// IPv6 /48) against the address that solved the challenge and adds
	// ReasonVerifyIPChanged to RiskReasons on mismatch. When empty, the field
	// is omitted from the signed JSON body.
	ClientIP string
	// Intent is the raw UTF-8 business subject (1–512 bytes, optional), such
	// as "user:alice@example.com" or an order+phone tuple. When non-empty, the
	// SDK hashes its exact UTF-8 bytes locally with HashIntent and sends only
	// intent_hash to the gateway, so raw PII never leaves the business server.
	// Mutually exclusive with IntentHash.
	Intent string
	// IntentHash is a pre-computed 64-character lowercase hex SHA-256 subject
	// digest (optional, mutually exclusive with Intent). When both Intent and
	// IntentHash are empty, intent_hash is omitted from the signed JSON body.
	IntentHash string
}

// NewRequestID returns a UUID v4, suitable as a request_id.
func NewRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("botguard: crypto/rand: " + err.Error())
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// Result is Passed or Rejected. Caller errors and unknown outcomes are
// errors instead, so a misconfiguration can never be mistaken for "the user
// failed the check".
type Result struct {
	// Passed is the only outcome that may let the business operation run.
	Passed bool
	// Reason is the contract reason code when rejected, e.g. TOKEN_EXPIRED.
	Reason    string
	AppKey    string
	Action    string
	RequestID string
	// VerifiedAt is set when passed.
	VerifiedAt time.Time
	// How the token was earned: invisible, slider, click_text, fallback ...
	// Empty on older gateways. These risk fields never change the outcome;
	// they let the business ask for more (an SMS code, say) on high risk.
	ChallengeKind string
	// RiskLevel is low, medium or high.
	RiskLevel string
	// RiskReasons are codes such as NO_SIGNALS or CAPACITY_DEGRADED.
	RiskReasons []string
	// Origin is the page origin the token was earned on, such as
	// https://shop.example.com; empty on older gateways. Check it against
	// your own domains when the app allows wildcard or any origin.
	Origin string
}

// Rejected reports whether the token was refused; ask the user to verify again.
func (r *Result) Rejected() bool { return !r.Passed }

// StepUp names the step-up reason a passed token carries, or "" for none:
// ReasonStepUpFallback, ReasonStepUpDegraded or ReasonStepUpHighRisk, in
// that order. Client.Verify leaves the decision to the caller; Guard applies
// it.
func (r *Result) StepUp() string {
	switch {
	case !r.Passed:
		return ""
	case r.ChallengeKind == KindFallback:
		return ReasonStepUpFallback
	case slices.Contains(r.RiskReasons, RiskCapacityDegraded):
		return ReasonStepUpDegraded
	case r.RiskLevel == RiskHigh:
		return ReasonStepUpHighRisk
	default:
		return ""
	}
}

// IsStepUp reports whether reason is one of the step-up reasons.
func IsStepUp(reason string) bool {
	return reason == ReasonStepUpFallback || reason == ReasonStepUpDegraded || reason == ReasonStepUpHighRisk
}

// IPChanged reports whether a passed token switched network prefixes
// (IPv4 /24, IPv6 /48) or exact IP buckets (IPv4 /32, IPv6 /64) between issue,
// solve, and verify (ReasonIPChanged, ReasonExactIPChanged, or
// ReasonVerifyIPChanged). StepUp leaves this off by default because mobile
// visitors may switch between Wi-Fi and cellular; check it explicitly or enable
// RejectIPChange on Guard.
func (r *Result) IPChanged() bool {
	return r.Passed && (slices.Contains(r.RiskReasons, ReasonVerifyIPChanged) ||
		slices.Contains(r.RiskReasons, ReasonIPChanged) ||
		slices.Contains(r.RiskReasons, ReasonExactIPChanged))
}

// CallerError is a mistake the caller has to fix in code or configuration:
// a malformed app_key, action or request_id (Status 0, nothing sent), or any
// 3xx/4xx but 429 (bad secret, clock skew, disabled app, wrong endpoint ...).
// Retrying the same request cannot succeed.
type CallerError struct {
	// Status is the HTTP status, 0 when the request was not sent.
	Status int
	// Code is the contract error code, e.g. UNAUTHORIZED; empty when the
	// response carried none.
	Code      string
	Message   string
	RequestID string
}

func (e *CallerError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("botguard: caller error %s (HTTP %d): %s", e.Code, e.Status, e.Message)
	}
	return fmt.Sprintf("botguard: caller error (HTTP %d): %s", e.Status, e.Message)
}

// UnknownError means the outcome is unknown: 429, 5xx, a network error, a
// timeout, or a response outside the contract. The gateway may already have
// consumed the token, so do not let the operation run; retry later with the
// same RequestID, or ask the user to try again.
type UnknownError struct {
	// Status is the HTTP status, 0 when no response arrived.
	Status    int
	Code      string
	Message   string
	RequestID string
	// RetryAfter comes from a 429 or 503 Retry-After header; zero if absent.
	RetryAfter time.Duration
	// Protocol is set when the response broke the contract (malformed body,
	// oversized body, a pass for another app or action, an unexpected
	// status). Worth logging separately; retrying will not help.
	Protocol bool
	// Err is the underlying network error, if any.
	Err error
}

func (e *UnknownError) Error() string {
	switch {
	case e.Err != nil:
		return "botguard: unknown result: " + e.Message + ": " + e.Err.Error()
	case e.Code != "":
		return fmt.Sprintf("botguard: unknown result %s (HTTP %d): %s", e.Code, e.Status, e.Message)
	default:
		return fmt.Sprintf("botguard: unknown result (HTTP %d): %s", e.Status, e.Message)
	}
}

func (e *UnknownError) Unwrap() error { return e.Err }

// IsCallerError reports whether err is (or wraps) a *CallerError.
func IsCallerError(err error) bool {
	var e *CallerError
	return errors.As(err, &e)
}

// IsUnknown reports whether err is (or wraps) an *UnknownError.
func IsUnknown(err error) bool {
	var e *UnknownError
	return errors.As(err, &e)
}
