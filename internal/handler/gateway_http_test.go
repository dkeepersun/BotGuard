package handler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/errx"
	"github.com/dkeepersun/BotGuard/internal/logic"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/challenge"
	"github.com/dkeepersun/BotGuard/internal/service/clientip"
	"github.com/dkeepersun/BotGuard/internal/service/intent"
	"github.com/dkeepersun/BotGuard/internal/service/pow"
	"github.com/dkeepersun/BotGuard/internal/service/risk"
	"github.com/dkeepersun/BotGuard/internal/service/signature"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/rest/router"
)

type apps struct{}

func (apps) AppByKey(_ context.Context, k string) (*domain.App, error) {
	if k != "app_public" {
		return nil, domain.ErrNotFound
	}
	return &domain.App{ID: 1, AppKey: k, Enabled: true, Origins: []string{"https://a.example", "app://com.example.shop"},
		Actions: map[string]domain.ActionPolicy{
			"login": {Enabled: true, Mode: domain.ModeInvisible, Puzzles: 2, Difficulty: 8},
			"pay":   {Enabled: true, Mode: domain.ModeInvisible, Puzzles: 2, Difficulty: 8, RequireIntent: true},
		},
		UI: domain.AppUI{Lang: "en", Theme: "dark", Texts: map[string]string{"idle": "Prove you are human"}}}, nil
}

func (apps) SecretPair(_ context.Context, id string) (*domain.SecretPair, error) {
	if id != "key_public" {
		return nil, domain.ErrNotFound
	}
	return &domain.SecretPair{SecretID: id, AppID: 1, SecretKey: []byte("s3cret"), Enabled: true}, nil
}

type envelope struct {
	Code      string          `json:"code"`
	Message   string          `json:"message"`
	Data      json.RawMessage `json:"data"`
	RequestID string          `json:"request_id"`
}

func newServer(t *testing.T, verifyQuota int) http.Handler {
	return newServerWithProxies(t, verifyQuota, nil, 0)
}

func newServerWithProxies(t *testing.T, verifyQuota int, trustedProxies []string, unsealedScore int) http.Handler {
	mr := miniredis.RunT(t)
	rds := redis.New(mr.Addr(), redis.WithIdentity())
	secret := bytes.Repeat([]byte("s"), 32)
	keys, _ := challenge.NewKeyring([]challenge.Key{{ID: "k1", Secret: secret, Active: true}})
	ips, err := clientip.New(trustedProxies)
	if err != nil {
		t.Fatal(err)
	}
	g := &Gateway{
		Logic: &logic.Gateway{Apps: apps{}, State: repository.NewState(rds), Limiter: repository.NewRateLimiter(rds), Keys: keys,
			Settings: logic.Settings{ChallengeTTL: 2 * time.Minute, TokenTTL: time.Minute, ResultTTL: 10 * time.Minute, SignatureWindow: 5 * time.Minute,
				ClockSkew: 5 * time.Second, MaxDifficulty: 1 << 20, ChallengePerIPPerMinute: 100, SolvePerIPPerMinute: 100,
				VerifyPerKeyPerMinute: verifyQuota, RiskMedium: 30, RiskHigh: 70, HighDifficultyFactor: 4, FallbackDifficultyFactor: 8,
				FallbackPerIPPerMinute: 5, FailureWindow: 10 * time.Minute, SliderTolerance: 4,
				UnsealedSignalsScore: unsealedScore, SignalSealKey: secret},
			Now: time.Now},
		IPs:   ips,
		Ready: func(context.Context) string { return "" },
	}
	srv := rest.MustNewServer(rest.RestConf{Host: "127.0.0.1", Port: 0, Timeout: 3000})
	g.Register(srv)
	// rest.Server does not expose ServeHTTP; route the registered handlers directly.
	r := router.NewRouter()
	for _, route := range srv.Routes() {
		if err := r.Handle(route.Method, route.Path, route.Handler); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func call(t *testing.T, h http.Handler, method, path, contentType, origin, auth, body string) (*httptest.ResponseRecorder, envelope) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "192.0.2.1:5000"
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	// auth is the secret key to sign with, for secret id "key_public".
	if auth != "" {
		ts := time.Now().Unix()
		nonce := fmt.Sprintf("httptest_nonce_%d", time.Now().UnixNano())
		req.Header.Set(signature.HeaderSecretID, "key_public")
		req.Header.Set(signature.HeaderTimestamp, strconv.FormatInt(ts, 10))
		req.Header.Set(signature.HeaderNonce, nonce)
		req.Header.Set(signature.HeaderSignature, signature.Sign([]byte(auth), signature.Canonical("POST", "/v1/verify", ts, nonce, []byte(body))))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var env envelope
	if method != http.MethodOptions {
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatalf("%s %s: %d %q", method, path, w.Code, w.Body.String())
		}
	}
	return w, env
}

func TestBrowserToServerFlow(t *testing.T) {
	h := newServer(t, 100)
	const origin = "https://a.example"

	w, _ := call(t, h, http.MethodOptions, "/v1/challenges", "", origin, "", "")
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Max-Age") != "600" {
		t.Fatalf("preflight: %d %v", w.Code, w.Header())
	}

	w, env := call(t, h, http.MethodPost, "/v1/challenges", "text/plain;charset=UTF-8", origin, "", `{"app_key":"app_public","action":"login"}`)
	if w.Code != 200 || env.Code != "OK" || w.Header().Get("Access-Control-Allow-Origin") != origin || env.RequestID == "" {
		t.Fatalf("challenge: %d %+v %v", w.Code, env, w.Header())
	}
	var ch logic.IssueOutput
	_ = json.Unmarshal(env.Data, &ch)
	nonces, _ := pow.Solve(ch.Algorithm, ch.ChallengeID, ch.Params)
	solveBody, _ := json.Marshal(map[string]any{"app_key": "app_public", "challenge": ch.Challenge, "nonces": nonces})

	w, env = call(t, h, http.MethodPost, "/v1/solutions", "application/json", origin, "", string(solveBody))
	if w.Code != 200 {
		t.Fatalf("solve: %d %+v", w.Code, env)
	}
	var sol logic.SolveOutput
	_ = json.Unmarshal(env.Data, &sol)

	w, env = call(t, h, http.MethodPost, "/v1/solutions", "application/json", origin, "", string(solveBody))
	if w.Code != http.StatusConflict || env.Code != "CHALLENGE_USED" {
		t.Fatalf("resolve: %d %+v", w.Code, env)
	}

	verify := func(token, rid string) (*httptest.ResponseRecorder, envelope) {
		b, _ := json.Marshal(map[string]string{"app_key": "app_public", "token": token, "action": "login", "request_id": rid})
		return call(t, h, http.MethodPost, "/v1/verify", "application/json", "", "s3cret", string(b))
	}
	w, env = verify(sol.Token, "r1")
	if w.Code != 200 || !strings.Contains(string(env.Data), `"success":true`) || env.RequestID != "r1" {
		t.Fatalf("verify: %d %+v", w.Code, env)
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("verify must not send CORS headers")
	}
	w, env = verify(sol.Token, "r2")
	if w.Code != 200 || string(env.Data) != `{"success":false,"reason":"TOKEN_CONSUMED"}` {
		t.Fatalf("consumed: %d %s", w.Code, env.Data)
	}
}

func TestErrorEnvelopes(t *testing.T) {
	h := newServer(t, 1)
	w, env := call(t, h, http.MethodPost, "/v1/challenges", "text/plain", "https://evil.example", "", `{"app_key":"app_public","action":"login"}`)
	if w.Code != 403 || env.Code != "ORIGIN_NOT_ALLOWED" || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("disallowed origin: %d %+v %v", w.Code, env, w.Header())
	}
	w, env = call(t, h, http.MethodPost, "/v1/challenges", "application/x-www-form-urlencoded", "https://a.example", "", `app_key=x`)
	if w.Code != 400 || env.Code != "INVALID_REQUEST" {
		t.Fatalf("content type: %d %+v", w.Code, env)
	}
	w, env = call(t, h, http.MethodPost, "/v1/challenges", "application/json", "https://a.example", "", `{"app_key":"app_public"}{}`)
	if w.Code != 400 {
		t.Fatalf("trailing data: %d %+v", w.Code, env)
	}
	// The page's kind selection reaches the logic: kinds and levels together are refused.
	w, env = call(t, h, http.MethodPost, "/v1/challenges", "text/plain", "https://a.example", "",
		`{"app_key":"app_public","action":"login","kinds":["slider"],"levels":[["slider"]]}`)
	if w.Code != 400 || env.Code != "INVALID_REQUEST" || w.Header().Get("Access-Control-Allow-Origin") != "https://a.example" {
		t.Fatalf("kinds and levels: %d %+v", w.Code, env)
	}
	// Oversized bodies get the contract's JSON 400, not a bare 413 (cmd/gateway
	// turns go-zero's MaxBytes middleware off for this).
	big := `{"app_key":"app_public","challenge":"` + strings.Repeat("x", 40<<10) + `"}`
	w, env = call(t, h, http.MethodPost, "/v1/solutions", "text/plain", "https://a.example", "", big)
	if w.Code != 400 || env.Code != "INVALID_REQUEST" {
		t.Fatalf("oversized: %d %+v", w.Code, env)
	}

	body := `{"app_key":"app_public","token":"x","action":"login","request_id":"r1"}`
	w, env = call(t, h, http.MethodPost, "/v1/verify", "application/json", "", "wrong", body)
	if w.Code != 401 || env.Code != "UNAUTHORIZED" || env.RequestID != "r1" {
		t.Fatalf("unauthorized: %d %+v", w.Code, env)
	}
	w, env = call(t, h, http.MethodPost, "/v1/verify", "application/json", "", "s3cret", body)
	if w.Code != 200 || string(env.Data) != `{"success":false,"reason":"TOKEN_INVALID"}` {
		t.Fatalf("invalid token: %d %s", w.Code, env.Data)
	}
	w, env = call(t, h, http.MethodPost, "/v1/verify", "application/json", "", "s3cret", body)
	if w.Code != 429 || env.Code != "RATE_LIMITED" || w.Header().Get("Retry-After") == "" {
		t.Fatalf("rate limited: %d %+v %v", w.Code, env, w.Header())
	}
}

// A native client (a uni-app App sending through its logic layer) has no
// Origin header and names its app origin in X-BotGuard-Origin instead.
func TestAppOriginFlow(t *testing.T) {
	h := newServer(t, 100)
	const app = "app://com.example.shop"
	post := func(path, origin, appOrigin, body string) (*httptest.ResponseRecorder, envelope) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.RemoteAddr = "192.0.2.1:5000"
		req.Header.Set("Content-Type", "text/plain")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if appOrigin != "" {
			req.Header.Set(HeaderAppOrigin, appOrigin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var env envelope
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatalf("%s: %d %q", path, w.Code, w.Body.String())
		}
		return w, env
	}
	const issue = `{"app_key":"app_public","action":"login"}`

	// Browsers always send Origin, "null" included: they cannot claim an app.
	for _, origin := range []string{"null", "https://evil.example"} {
		if w, env := post("/v1/challenges", origin, app, issue); w.Code != 403 || env.Code != "ORIGIN_NOT_ALLOWED" {
			t.Fatalf("Origin %s with app header: %d %+v", origin, w.Code, env)
		}
	}
	for _, other := range []string{"app://com.example.other", "app://bad..id", ""} {
		if w, env := post("/v1/challenges", "", other, issue); w.Code != 403 || env.Code != "ORIGIN_NOT_ALLOWED" {
			t.Fatalf("app origin %q: %d %+v", other, w.Code, env)
		}
	}

	w, env := post("/v1/challenges", "", app, issue)
	if w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("app challenge: %d %+v %v", w.Code, env, w.Header())
	}
	var ch logic.IssueOutput
	_ = json.Unmarshal(env.Data, &ch)
	nonces, _ := pow.Solve(ch.Algorithm, ch.ChallengeID, ch.Params)
	solveBody, _ := json.Marshal(map[string]any{"app_key": "app_public", "challenge": ch.Challenge, "nonces": nonces})

	// The challenge stays bound to the origin it was issued to.
	if w, env := post("/v1/solutions", "https://a.example", "", string(solveBody)); w.Code != 403 || env.Code != "ORIGIN_NOT_ALLOWED" {
		t.Fatalf("solve from the web origin: %d %+v", w.Code, env)
	}
	w, env = post("/v1/solutions", "", app, string(solveBody))
	if w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("app solve: %d %+v %v", w.Code, env, w.Header())
	}
	var sol logic.SolveOutput
	_ = json.Unmarshal(env.Data, &sol)
	b, _ := json.Marshal(map[string]string{"app_key": "app_public", "token": sol.Token, "action": "login", "request_id": "app1"})
	if w, env := call(t, h, http.MethodPost, "/v1/verify", "application/json", "", "s3cret", string(b)); w.Code != 200 || !strings.Contains(string(env.Data), `"success":true`) {
		t.Fatalf("verify app token: %d %+v", w.Code, env)
	}
}

// GET /v1/ui serves the app's widget appearance to its own origins only.
func TestUIEndpoint(t *testing.T) {
	h := newServer(t, 10)
	w, env := call(t, h, http.MethodGet, "/v1/ui?app_key=app_public", "", "https://a.example", "", "")
	if w.Code != 200 || string(env.Data) != `{"lang":"en","theme":"dark","texts":{"idle":"Prove you are human"}}` ||
		w.Header().Get("Access-Control-Allow-Origin") != "https://a.example" || w.Header().Get("Cache-Control") != "public, max-age=60" {
		t.Fatalf("ui: %d %s %v", w.Code, env.Data, w.Header())
	}
	if w, env := call(t, h, http.MethodGet, "/v1/ui?app_key=app_public", "", "https://evil.example", "", ""); w.Code != 403 || env.Code != "ORIGIN_NOT_ALLOWED" {
		t.Fatalf("other origin: %d %+v", w.Code, env)
	}
	if w, env := call(t, h, http.MethodGet, "/v1/ui?app_key=nope", "", "https://a.example", "", ""); w.Code != 403 || env.Code != "APP_FORBIDDEN" {
		t.Fatalf("unknown app: %d %+v", w.Code, env)
	}
}

func TestIntentHTTPFlowAndCORSHeaders(t *testing.T) {
	h := newServer(t, 100)
	const origin = "https://a.example"

	// Missing intent on pay -> 403 INTENT_REQUIRED with CORS header for allowed origin.
	w, env := call(t, h, http.MethodPost, "/v1/challenges", "text/plain", origin, "", `{"app_key":"app_public","action":"pay"}`)
	if w.Code != http.StatusForbidden || env.Code != "INTENT_REQUIRED" || w.Header().Get("Access-Control-Allow-Origin") != origin {
		t.Fatalf("INTENT_REQUIRED: %d %+v %v", w.Code, env, w.Header())
	}

	// Bad intent on pay -> 400 INTENT_INVALID with CORS header for allowed origin.
	w, env = call(t, h, http.MethodPost, "/v1/challenges", "text/plain", origin, "", `{"app_key":"app_public","action":"pay","intent":"bgi1.bad"}`)
	if w.Code != http.StatusBadRequest || env.Code != "INTENT_INVALID" || w.Header().Get("Access-Control-Allow-Origin") != origin {
		t.Fatalf("INTENT_INVALID: %d %+v %v", w.Code, env, w.Header())
	}

	// Disallowed origin gets 403 ORIGIN_NOT_ALLOWED without CORS header even when intent is missing.
	w, env = call(t, h, http.MethodPost, "/v1/challenges", "text/plain", "https://evil.example", "", `{"app_key":"app_public","action":"pay"}`)
	if w.Code != http.StatusForbidden || env.Code != "ORIGIN_NOT_ALLOWED" || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("disallowed origin: %d %+v %v", w.Code, env, w.Header())
	}

	// Full HTTP round-trip with valid bgi1 ticket and verify intent_hash.
	const subject = "order:42:user:alice"
	ticket, err := intent.Sign("app_public", "key_public", []byte("s3cret"), "pay", subject, 5*time.Minute, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	issueBody, _ := json.Marshal(map[string]string{"app_key": "app_public", "action": "pay", "intent": ticket})
	w, env = call(t, h, http.MethodPost, "/v1/challenges", "text/plain", origin, "", string(issueBody))
	if w.Code != http.StatusOK || env.Code != "OK" || w.Header().Get("Access-Control-Allow-Origin") != origin {
		t.Fatalf("valid intent challenge: %d %+v", w.Code, env)
	}
	var ch logic.IssueOutput
	_ = json.Unmarshal(env.Data, &ch)
	nonces, _ := pow.Solve(ch.Algorithm, ch.ChallengeID, ch.Params)
	solveBody, _ := json.Marshal(map[string]any{"app_key": "app_public", "challenge": ch.Challenge, "nonces": nonces})
	w, env = call(t, h, http.MethodPost, "/v1/solutions", "application/json", origin, "", string(solveBody))
	if w.Code != http.StatusOK {
		t.Fatalf("solve: %d %+v", w.Code, env)
	}
	var sol logic.SolveOutput
	_ = json.Unmarshal(env.Data, &sol)

	// Verify without intent_hash -> 200 INTENT_MISMATCH.
	vMissing, _ := json.Marshal(map[string]string{"app_key": "app_public", "token": sol.Token, "action": "pay", "request_id": "http-intent-1"})
	w, env = call(t, h, http.MethodPost, "/v1/verify", "application/json", "", "s3cret", string(vMissing))
	if w.Code != http.StatusOK || string(env.Data) != `{"success":false,"reason":"INTENT_MISMATCH"}` {
		t.Fatalf("verify missing intent_hash: %d %s", w.Code, env.Data)
	}

	// Verify with matching intent_hash -> 200 PASS.
	ih, _ := intent.HashSubject(subject)
	vOK, _ := json.Marshal(map[string]string{"app_key": "app_public", "token": sol.Token, "action": "pay", "request_id": "http-intent-2", "intent_hash": ih})
	w, env = call(t, h, http.MethodPost, "/v1/verify", "application/json", "", "s3cret", string(vOK))
	if w.Code != http.StatusOK || !strings.Contains(string(env.Data), `"success":true`) {
		t.Fatalf("verify matching intent_hash: %d %s", w.Code, env.Data)
	}
}

// A visitor who closes the page is no reason to alert; a deadline that ran
// out is, and so are the visitor's own errors counted as before.
func TestLeft(t *testing.T) {
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	late, cancel2 := context.WithTimeout(context.Background(), -time.Second)
	defer cancel2()
	at := func(ctx context.Context) *http.Request {
		return httptest.NewRequest("POST", "/v1/solutions", nil).WithContext(ctx)
	}
	if !left(at(gone), routeSolutions, errx.ErrUnavailable) || left(at(late), routeSolutions, errx.ErrUnavailable) ||
		left(at(context.Background()), routeSolutions, errx.ErrUnavailable) || left(at(gone), routeSolutions, errx.InvalidRequest("x")) ||
		left(at(gone), routeVerify, errx.ErrUnavailable) {
		t.Fatal("wrong requests counted")
	}
}

func sealSignalsHTTP(t *testing.T, bucket, keyHex, appKey, action string, sig risk.Signals) string {
	t.Helper()
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := json.Marshal(sig)
	nonce := []byte("abcdefghijkl")
	cipherText := make([]byte, len(plain))
	var blockIn [28]byte
	copy(blockIn[:12], "bg-seal-enc\x00")
	copy(blockIn[12:24], nonce)
	for off, counter := 0, uint32(0); off < len(plain); off, counter = off+32, counter+1 {
		binary.BigEndian.PutUint32(blockIn[24:28], counter)
		m := hmac.New(sha256.New, key)
		m.Write(blockIn[:])
		stream := m.Sum(nil)
		for i := off; i < min(len(plain), off+32); i++ {
			cipherText[i] = plain[i] ^ stream[i-off]
		}
	}
	header := "v1." + bucket + "." + base64.RawURLEncoding.EncodeToString(nonce) + "." + base64.RawURLEncoding.EncodeToString(cipherText)
	m := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(m, "bg-seal-mac\x00%s\x00%d:%s\x00%d:%s", header, len(appKey), appKey, len(action), action)
	return header + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func TestHostedSDKSealingTrustedTLSAndVerifyClientIP(t *testing.T) {
	h := newServerWithProxies(t, 100, []string{"10.0.0.0/8"}, 30)
	const origin = "https://a.example"
	const chromeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/140.0.0.0 Safari/537.36"

	// 1. GET /sdk/v1/signals.js injects hourly rotating SEAL_CONFIG.
	sdkReq := httptest.NewRequest(http.MethodGet, "/sdk/v1/signals.js", nil)
	sdkW := httptest.NewRecorder()
	h.ServeHTTP(sdkW, sdkReq)
	if sdkW.Code != 200 || sdkW.Header().Get("Cache-Control") != "public, max-age=300" {
		t.Fatalf("signals.js: %d %v", sdkW.Code, sdkW.Header())
	}
	re := regexp.MustCompile(`const SEAL_CONFIG = \{"bucket":"(\d+)","key":"([0-9a-f]{64})","ts":(\d+)\};`)
	m := re.FindStringSubmatch(sdkW.Body.String())
	if m == nil {
		t.Fatalf("SEAL_CONFIG not injected in /sdk/v1/signals.js")
	}
	bucket, keyHex := m[1], m[2]

	cleanSig := risk.Signals{UserAgent: chromeUA, MsToClick: 1800, PointerMovesBeforeClick: 20, PointerType: "mouse"}
	sealed := sealSignalsHTTP(t, bucket, keyHex, "app_public", "login", cleanSig)

	// 2. Untrusted peer sending X-BG-TLS-Fingerprint=bot and X-BG-ASN-Class=idc is IGNORED.
	issueAndVerifyReasons := func(remote, xff, tlsFP, asnClass, secCHUA, verifyClientIP, reqID string) ([]string, int, string) {
		t.Helper()
		issueBody, _ := json.Marshal(map[string]any{"app_key": "app_public", "action": "login", "signals_sealed": sealed})
		req := httptest.NewRequest(http.MethodPost, "/v1/challenges", bytes.NewReader(issueBody))
		req.RemoteAddr = remote
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		req.Header.Set("User-Agent", chromeUA)
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		if tlsFP != "" {
			req.Header.Set(HeaderTLSFingerprint, tlsFP)
		}
		if asnClass != "" {
			req.Header.Set(HeaderASNClass, asnClass)
		}
		if secCHUA != "" {
			req.Header.Set("Sec-CH-UA", secCHUA)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var env envelope
		_ = json.Unmarshal(w.Body.Bytes(), &env)
		var ch logic.IssueOutput
		_ = json.Unmarshal(env.Data, &ch)

		nonces, _ := pow.Solve(ch.Algorithm, ch.ChallengeID, ch.Params)
		solveBody, _ := json.Marshal(map[string]any{"app_key": "app_public", "challenge": ch.Challenge, "nonces": nonces, "signals_sealed": sealed})
		sreq := httptest.NewRequest(http.MethodPost, "/v1/solutions", bytes.NewReader(solveBody))
		sreq.RemoteAddr = remote
		if xff != "" {
			sreq.Header.Set("X-Forwarded-For", xff)
		}
		if asnClass != "" {
			sreq.Header.Set(HeaderASNClass, asnClass)
		}
		sreq.Header.Set("Content-Type", "application/json")
		sreq.Header.Set("Origin", origin)
		sreq.Header.Set("User-Agent", chromeUA)
		sw := httptest.NewRecorder()
		h.ServeHTTP(sw, sreq)
		_ = json.Unmarshal(sw.Body.Bytes(), &env)
		var sol logic.SolveOutput
		_ = json.Unmarshal(env.Data, &sol)

		vmap := map[string]string{"app_key": "app_public", "token": sol.Token, "action": "login", "request_id": reqID}
		if verifyClientIP != "" {
			vmap["client_ip"] = verifyClientIP
		}
		vb, _ := json.Marshal(vmap)
		vw, venv := call(t, h, http.MethodPost, "/v1/verify", "application/json", "", "s3cret", string(vb))
		if vw.Code != 200 {
			return nil, vw.Code, venv.Code
		}
		var vout logic.VerifyOutput
		_ = json.Unmarshal(venv.Data, &vout)
		return vout.RiskReasons, vw.Code, venv.Code
	}

	// Untrusted peer (192.0.2.10 not in 10.0.0.0/8) sends X-BG-TLS-Fingerprint: bot and X-BG-ASN-Class: idc -> both ignored!
	reasons, status, _ := issueAndVerifyReasons("192.0.2.10:5000", "", "bot", "idc", "", "192.0.2.10", "r-untrusted-fp")
	if status != 200 || len(reasons) != 0 {
		t.Fatalf("untrusted peer TLS/ASN headers must be ignored and same /32 clean: %d %v", status, reasons)
	}
	// Same /24 but different /32 on verify reports EXACT_IP_CHANGED (not VERIFY_IP_CHANGED), still ignoring untrusted proxy headers.
	reasons, status, _ = issueAndVerifyReasons("192.0.2.10:5000", "", "bot", "hosting", "", "192.0.2.55", "r-untrusted-same24")
	if status != 200 || !slices.Equal(reasons, []string{risk.ReasonExactIPChanged}) {
		t.Fatalf("expected only EXACT_IP_CHANGED on same-/24 /32 drift from untrusted peer: %d %v", status, reasons)
	}

	// Trusted proxy (10.0.0.2) forwards JA4 without ALPN + structured X-BG-ASN-Class (>64 bytes) + HeadlessChrome Sec-CH-UA, and verify reports different /24!
	reasons, status, _ = issueAndVerifyReasons("10.0.0.2:5000", "192.0.2.10", "t13d151600_8daaf6152771_b0da82dd1658", "asn=14061;org=DigitalOcean, LLC (New York Region 3);class=datacenter", `"HeadlessChrome";v="140"`, "203.0.113.9", "r-trusted-fp")
	if status != 200 || !slices.Contains(reasons, risk.ReasonTLSUAMismatch) ||
		!slices.Contains(reasons, risk.ReasonIDCNetwork) ||
		!slices.Contains(reasons, risk.ReasonClientHintsMismatch) ||
		!slices.Contains(reasons, risk.ReasonVerifyIPChanged) {
		t.Fatalf("expected TLS_UA_MISMATCH, IDC_NETWORK, CLIENT_HINTS_MISMATCH, VERIFY_IP_CHANGED: %d %v", status, reasons)
	}

	// Malformed client_ip on /v1/verify returns 400 INVALID_REQUEST.
	_, badStatus, badCode := issueAndVerifyReasons("192.0.2.10:5000", "", "", "", "", "192.0.2.10:8080", "r-bad-client-ip")
	if badStatus != 400 || badCode != "INVALID_REQUEST" {
		t.Fatalf("malformed client_ip: %d %s", badStatus, badCode)
	}

	// Cross-language round-trip: execute the actual served /sdk/v1/signals.js
	// in Node WebCrypto and verify Go opens the sealed output.
	if node, err := exec.LookPath("node"); err == nil {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "signals.mjs"), sdkW.Body.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		// Stub spawn.js so signals.mjs loads standalone without spinning up a worker.
		if err := os.WriteFile(filepath.Join(dir, "spawn.js"), []byte("export const spawnWorker = () => null;\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		patched := strings.Replace(sdkW.Body.String(), "'./spawn.js'", "'./spawn.js'", 1)
		_ = os.WriteFile(filepath.Join(dir, "signals.mjs"), []byte(patched), 0o600)
		script := `import { sealSignals } from './signals.mjs';
const sig = { user_agent: ` + strconv.Quote(chromeUA) + `, ms_to_click: 1900, pointer_moves_before_click: 24, pointer_type: 'mouse', worker_mismatch: true };
const s1 = await sealSignals(sig, 'app_public', 'login', undefined, { ts: Math.floor(Date.now() / 1000) });
process.stdout.write(s1 || '');`
		cmd := exec.Command(node, "--input-type=module", "-e", script)
		cmd.Dir = dir
		jsOut, err := cmd.CombinedOutput()
		if err != nil || !strings.HasPrefix(string(jsOut), "v2."+bucket+".") {
			t.Fatalf("node sealSignals v2 failed: %v %q", err, string(jsOut))
		}
		jsSealedIssue := string(jsOut)
		issueBody, _ := json.Marshal(map[string]any{"app_key": "app_public", "action": "login", "signals_sealed": jsSealedIssue})
		_, env := call(t, h, http.MethodPost, "/v1/challenges", "application/json", origin, "", string(issueBody))
		var ch logic.IssueOutput
		_ = json.Unmarshal(env.Data, &ch)

		// Seal Solve payload with v2 bound to ch.ChallengeID.
		solveScript := `import { sealSignals } from './signals.mjs';
const sig = { user_agent: ` + strconv.Quote(chromeUA) + `, ms_to_click: 1900, pointer_moves_before_click: 24, pointer_type: 'mouse', worker_mismatch: true };
const s2 = await sealSignals(sig, 'app_public', 'login', undefined, { ts: Math.floor(Date.now() / 1000), challengeId: ` + strconv.Quote(ch.ChallengeID) + ` });
process.stdout.write(s2 || '');`
		cmd2 := exec.Command(node, "--input-type=module", "-e", solveScript)
		cmd2.Dir = dir
		jsOut2, err := cmd2.CombinedOutput()
		if err != nil || !strings.HasPrefix(string(jsOut2), "v2."+bucket+".") {
			t.Fatalf("node sealSignals v2 solve failed: %v %q", err, string(jsOut2))
		}
		nonces, _ := pow.Solve(ch.Algorithm, ch.ChallengeID, ch.Params)
		solveBody, _ := json.Marshal(map[string]any{"app_key": "app_public", "challenge": ch.Challenge, "nonces": nonces, "signals_sealed": string(jsOut2), "step_up": true})
		_, env = call(t, h, http.MethodPost, "/v1/solutions", "application/json", origin, "", string(solveBody))
		var sol logic.SolveOutput
		_ = json.Unmarshal(env.Data, &sol)
		vb, _ := json.Marshal(map[string]string{"app_key": "app_public", "token": sol.Token, "action": "login", "request_id": "r-js-go"})
		_, venv := call(t, h, http.MethodPost, "/v1/verify", "application/json", "", "s3cret", string(vb))
		var vout logic.VerifyOutput
		_ = json.Unmarshal(venv.Data, &vout)
		if !vout.Success || !slices.Contains(vout.RiskReasons, risk.ReasonWorkerMismatch) || slices.Contains(vout.RiskReasons, risk.ReasonUnsealedSignals) {
			t.Fatalf("js->go sealed round-trip: %+v", vout)
		}
	}
}
