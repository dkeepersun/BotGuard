package handler

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/dkeepersun/BotGuard/internal/errx"
	"github.com/dkeepersun/BotGuard/internal/logic"
	"github.com/dkeepersun/BotGuard/internal/response"
	"github.com/dkeepersun/BotGuard/internal/sdkassets"
	"github.com/dkeepersun/BotGuard/internal/service/clientip"
	"github.com/dkeepersun/BotGuard/internal/service/risk"
	"github.com/dkeepersun/BotGuard/internal/service/signature"
	"github.com/zeromicro/go-zero/rest"
)

const (
	maxBody      = 8 << 10
	maxSolveBody = 32 << 10 // slider trajectories
)

func Health(w http.ResponseWriter, r *http.Request) {
	response.JSON(w, http.StatusOK, map[string]string{"status": "alive"})
}

// Readiness is the admin preview's probe: it has no stores to check and must
// never report ready.
func Readiness(w http.ResponseWriter, r *http.Request) {
	response.JSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not_ready", "reason": "preview_only"})
}

// Route names in the health counters.
const (
	routeChallenges = "challenges"
	routeSolutions  = "solutions"
	routeVerify     = "verify"
	routeUI         = "ui"
)

type Gateway struct {
	Logic *logic.Gateway
	IPs   *clientip.Resolver
	// Monitor counts requests and error codes; nil counts nothing.
	Monitor *logic.Monitor
	// Ready returns "" when ready, otherwise a reason code for the probe.
	Ready func(ctx context.Context) string
}

func (g *Gateway) Register(s *rest.Server) {
	s.AddRoutes([]rest.Route{
		{Method: http.MethodGet, Path: "/healthz", Handler: Health},
		{Method: http.MethodGet, Path: "/readyz", Handler: g.readiness},
		{Method: http.MethodPost, Path: "/v1/challenges", Handler: g.challenges},
		{Method: http.MethodOptions, Path: "/v1/challenges", Handler: preflight},
		{Method: http.MethodPost, Path: "/v1/solutions", Handler: g.solutions},
		{Method: http.MethodOptions, Path: "/v1/solutions", Handler: preflight},
		{Method: http.MethodPost, Path: "/v1/verify", Handler: g.verify},
		{Method: http.MethodGet, Path: "/v1/ui", Handler: g.ui},
	})
	var seal func() (string, string, int64)
	if g.Logic != nil {
		seal = g.Logic.SignalSealWithTime
	}
	for _, name := range sdkassets.Files() {
		s.AddRoute(rest.Route{Method: http.MethodGet, Path: "/sdk/v1/" + name, Handler: sdkassets.HandlerWithSealClock(name, seal)})
	}
}

func (g *Gateway) readiness(w http.ResponseWriter, r *http.Request) {
	if reason := g.Ready(r.Context()); reason != "" {
		response.JSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not_ready", "reason": reason})
		return
	}
	response.JSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func newRequestID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// decode accepts application/json and text/plain bodies. text/plain lets the
// browser widget send a CORS "simple request" and skip the preflight.
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	return decodeLimit(w, r, v, maxBody)
}

func decodeLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	body, err := readBodyLimit(w, r, limit)
	if err != nil {
		return err
	}
	return decodeBytes(body, v)
}

// readBody returns the raw bytes, which verify needs for the signature.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	return readBodyLimit(w, r, maxBody)
}

func readBodyLimit(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || (mt != "application/json" && mt != "text/plain") {
		return nil, errx.InvalidRequest("Content-Type 必须为 application/json 或 text/plain")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		return nil, errx.InvalidRequest("请求体过大或读取失败")
	}
	return body, nil
}

func decodeBytes(body []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(v); err != nil {
		return errx.InvalidRequest("请求体不是合法 JSON")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errx.InvalidRequest("请求体只能包含一个 JSON 对象")
	}
	return nil
}

// left: the visitor went away mid-request, which cancels its queries and
// looks like an outage without being one. Not so for verify: a backend that
// hangs up has waited its whole timeout, often shorter than the gateway's.
func left(r *http.Request, route string, e *errx.Error) bool {
	return route != routeVerify && e.Code == errx.ErrUnavailable.Code && errors.Is(r.Context().Err(), context.Canceled)
}

// fail answers with the contract error and counts it for route.
func (g *Gateway) fail(w http.ResponseWriter, r *http.Request, route string, err error, requestID string) {
	var e *errx.Error
	if !errors.As(err, &e) {
		e = errx.ErrUnavailable
	}
	if !left(r, route, e) {
		g.Monitor.Fail(route, e.Code)
	}
	response.Fail(w, e.Status, e.Code, e.Message, requestID, e.RetryAfter)
}

// HeaderAppOrigin carries the app://<package name> origin of a native
// client (e.g. a uni-app App sending through its logic layer), which has no
// Origin header of its own.
const HeaderAppOrigin = "X-BotGuard-Origin"

// HeaderTLSFingerprint carries the caller's TLS fingerprint (such as JA4 or a
// proxy classification token) injected by a reverse proxy; it is ignored
// unless the immediate peer is in TrustedProxies.
const HeaderTLSFingerprint = "X-BG-TLS-Fingerprint"

// HeaderASNClass carries the caller's ASN network classification (such as
// idc, hosting, datacenter, cloud, residential, mobile) injected by a reverse
// proxy; it is ignored unless the immediate peer is in TrustedProxies.
const HeaderASNClass = "X-BG-ASN-Class"

func (g *Gateway) tlsFingerprint(r *http.Request) string {
	if g.IPs == nil || !g.IPs.IsTrustedPeer(r) {
		return ""
	}
	fp := strings.TrimSpace(r.Header.Get(HeaderTLSFingerprint))
	if len(fp) > 256 {
		fp = fp[:256]
	}
	return fp
}

func (g *Gateway) asnClass(r *http.Request) string {
	if g.IPs == nil || !g.IPs.IsTrustedPeer(r) {
		return ""
	}
	cls := strings.TrimSpace(r.Header.Get(HeaderASNClass))
	if len(cls) > 256 {
		cls = cls[:256]
	}
	return cls
}

// requestOrigin is the browser's Origin. Only when there is none, i.e. the
// caller is not a browser (browsers send Origin with every POST, "null"
// included), does the app origin header count, so a web page cannot claim
// an app's origin.
func requestOrigin(r *http.Request) string {
	if origin := r.Header.Get("Origin"); origin != "" {
		return origin
	}
	return r.Header.Get(HeaderAppOrigin)
}

// cors is only ever called with an origin already allowed for the app.
// App origins come from native clients, which do not use CORS.
func cors(w http.ResponseWriter, origin string) {
	w.Header().Add("Vary", "Origin")
	if origin != "" && !strings.HasPrefix(origin, "app://") {
		w.Header().Set("Access-Control-Allow-Origin", origin)
	}
}

// preflight cannot know the app (no body), so it answers any origin. The
// real request is still checked against the app's allowlist, and its
// response only carries CORS headers for allowed origins.
func preflight(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Vary", "Origin")
	if origin := r.Header.Get("Origin"); origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "POST")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Max-Age", "600")
	}
	w.WriteHeader(http.StatusNoContent)
}

func (g *Gateway) challenges(w http.ResponseWriter, r *http.Request) {
	g.Monitor.Request(routeChallenges)
	rid := newRequestID()
	var body struct {
		AppKey        string        `json:"app_key"`
		Action        string        `json:"action"`
		Intent        string        `json:"intent"`
		Signals       *risk.Signals `json:"signals"`
		SignalsSealed string        `json:"signals_sealed"`
		Fallback      bool          `json:"fallback"`
		// Kinds or Levels: the page's requested kinds, see logic.Selection.
		Kinds  []string   `json:"kinds"`
		Levels [][]string `json:"levels"`
		// Widget is the browser widget's version, for the console's count
		// of outdated widgets; it changes nothing about the challenge.
		Widget string `json:"widget"`
		// Lang is the page's language tag for the prompt text.
		Lang string `json:"lang"`
	}
	if err := decode(w, r, &body); err != nil {
		g.fail(w, r, routeChallenges, err, rid)
		return
	}
	out, origin, err := g.Logic.Issue(r.Context(), logic.IssueInput{
		AppKey: body.AppKey, Action: body.Action, Intent: body.Intent, Origin: requestOrigin(r), ClientIP: g.IPs.Resolve(r),
		HeaderUA: r.UserAgent(), Signals: body.Signals, SignalsSealed: body.SignalsSealed, Fallback: body.Fallback,
		TLSFingerprint: g.tlsFingerprint(r), ASNClass: g.asnClass(r), SecCHUA: r.Header.Get("Sec-CH-UA"),
		SecCHUAPlatform: r.Header.Get("Sec-CH-UA-Platform"), SecCHUAMobile: r.Header.Get("Sec-CH-UA-Mobile"),
		SecFetchMode: r.Header.Get("Sec-Fetch-Mode"),
		Select:       logic.Selection{Kinds: body.Kinds, Levels: body.Levels}, Widget: body.Widget, Lang: body.Lang,
	})
	cors(w, origin)
	if err != nil {
		g.fail(w, r, routeChallenges, err, rid)
		return
	}
	response.OK(w, out, rid)
}

// ui serves the app's widget appearance (logic.Gateway.UI). Widgets fetch it
// on every page load, so browsers may keep it for a minute.
func (g *Gateway) ui(w http.ResponseWriter, r *http.Request) {
	rid := newRequestID()
	out, origin, err := g.Logic.UI(r.Context(), r.URL.Query().Get("app_key"), requestOrigin(r))
	cors(w, origin)
	if err != nil {
		g.fail(w, r, routeUI, err, rid)
		return
	}
	response.OKCached(w, out, rid, 60)
}

func (g *Gateway) solutions(w http.ResponseWriter, r *http.Request) {
	g.Monitor.Request(routeSolutions)
	rid := newRequestID()
	var body struct {
		AppKey        string              `json:"app_key"`
		Challenge     string              `json:"challenge"`
		Nonces        []string            `json:"nonces"`
		Answer        *logic.SliderAnswer `json:"answer"`
		Signals       *risk.Signals       `json:"signals"`
		SignalsSealed string              `json:"signals_sealed"`
		StepUp        bool                `json:"step_up"`
	}
	if err := decodeLimit(w, r, &body, maxSolveBody); err != nil {
		g.fail(w, r, routeSolutions, err, rid)
		return
	}
	out, origin, err := g.Logic.Solve(r.Context(), logic.SolveInput{
		AppKey: body.AppKey, Challenge: body.Challenge, Nonces: body.Nonces,
		Origin: requestOrigin(r), ClientIP: g.IPs.Resolve(r), Answer: body.Answer,
		Signals: body.Signals, SignalsSealed: body.SignalsSealed,
		HeaderUA:        r.UserAgent(),
		TLSFingerprint:  g.tlsFingerprint(r),
		ASNClass:        g.asnClass(r),
		SecCHUA:         r.Header.Get("Sec-CH-UA"),
		SecCHUAPlatform: r.Header.Get("Sec-CH-UA-Platform"),
		SecCHUAMobile:   r.Header.Get("Sec-CH-UA-Mobile"),
		SecFetchMode:    r.Header.Get("Sec-Fetch-Mode"),
		StepUp:          body.StepUp,
	})
	cors(w, origin)
	if err != nil {
		g.fail(w, r, routeSolutions, err, rid)
		return
	}
	response.OK(w, out, rid)
}

func (g *Gateway) verify(w http.ResponseWriter, r *http.Request) {
	g.Monitor.Request(routeVerify)
	var body struct {
		AppKey     string `json:"app_key"`
		Token      string `json:"token"`
		Action     string `json:"action"`
		RequestID  string `json:"request_id"`
		ClientIP   string `json:"client_ip"`
		IntentHash string `json:"intent_hash"`
	}
	raw, err := readBody(w, r)
	if err == nil {
		err = decodeBytes(raw, &body)
	}
	if err != nil {
		g.fail(w, r, routeVerify, err, "")
		return
	}
	out, err := g.Logic.Verify(r.Context(), logic.VerifyInput{
		ClientIP:   g.IPs.Resolve(r),
		SecretID:   r.Header.Get(signature.HeaderSecretID),
		Timestamp:  r.Header.Get(signature.HeaderTimestamp),
		Nonce:      r.Header.Get(signature.HeaderNonce),
		Signature:  r.Header.Get(signature.HeaderSignature),
		Body:       raw,
		AppKey:     body.AppKey,
		Token:      body.Token,
		Action:     body.Action,
		RequestID:  body.RequestID,
		UserIPRaw:  body.ClientIP,
		IntentHash: body.IntentHash,
	})
	if err != nil {
		g.fail(w, r, routeVerify, err, body.RequestID)
		return
	}
	response.OK(w, out, body.RequestID)
}
