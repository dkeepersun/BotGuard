package botguard

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func form(token string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{"botguard_token": {token}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func serve(g *Guard, r *http.Request) (*httptest.ResponseRecorder, *Result) {
	var seen *Result
	h := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, _ = ResultFrom(r.Context())
		_, _ = w.Write([]byte("handled"))
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w, seen
}

func quietLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, nil)), &buf
}

func TestGuardPass(t *testing.T) {
	gw := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) {
		if b["token"] != "good" || b["action"] != "login" {
			return 200, nil, `{"code":"OK","data":{"success":false,"reason":"TOKEN_INVALID"}}`
		}
		return 200, nil, pass(b)
	})
	g := NewGuard(newClient(t, gw), "login")
	w, res := serve(g, form("good"))
	if w.Code != 200 || w.Body.String() != "handled" || res == nil || !res.Passed {
		t.Fatalf("%d %s %+v", w.Code, w.Body, res)
	}
	// The header works for fetch submissions.
	r := httptest.NewRequest(http.MethodPost, "/login", nil)
	r.Header.Set(TokenHeader, "good")
	if w, _ := serve(g, r); w.Code != 200 {
		t.Fatalf("header token: %d", w.Code)
	}
}

func TestGuardReject(t *testing.T) {
	gw := newGateway(t, fixed(200, `{"code":"OK","data":{"success":false,"reason":"TOKEN_EXPIRED"}}`))
	g := NewGuard(newClient(t, gw), "login")
	w, res := serve(g, form("old"))
	var body map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != 403 || res != nil || body["code"] != "BOTGUARD_REJECTED" || body["reason"] != "TOKEN_EXPIRED" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// A token in the URL query is not read: it would end up in access logs.
	r := httptest.NewRequest(http.MethodPost, "/login?botguard_token=good", nil)
	w, _ = serve(g, r)
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != 403 || body["reason"] != ReasonTokenInvalid || gw.count() != 1 {
		t.Fatalf("query token: %d %s (%d calls)", w.Code, w.Body, gw.count())
	}
}

func TestGuardErrors(t *testing.T) {
	gw := newGateway(t, func(int, map[string]string) (int, http.Header, string) {
		return 503, http.Header{"Retry-After": {"5"}}, `{"code":"UNAVAILABLE"}`
	})
	log, buf := quietLogger()
	g := NewGuard(newClient(t, gw), "login", WithLogger(log))
	w, _ := serve(g, form("tok"))
	if w.Code != 503 || w.Header().Get("Retry-After") != "5" || !strings.Contains(w.Body.String(), "BOTGUARD_UNAVAILABLE") ||
		!strings.Contains(buf.String(), "核验结果未知") {
		t.Fatalf("unknown: %d %s %s", w.Code, w.Body, buf)
	}

	gw = newGateway(t, fixed(401, `{"code":"UNAUTHORIZED"}`))
	log, buf = quietLogger()
	g = NewGuard(newClient(t, gw), "login", WithLogger(log))
	w, _ = serve(g, form("tok"))
	if w.Code != 500 || !strings.Contains(w.Body.String(), "BOTGUARD_MISCONFIGURED") || !strings.Contains(buf.String(), "UNAUTHORIZED") {
		t.Fatalf("caller: %d %s %s", w.Code, w.Body, buf)
	}
}

// orderKey holds an ID an earlier handler loaded from the server's own store.
type orderKey struct{}

func orderID(ctx context.Context) string { s, _ := ctx.Value(orderKey{}).(string); return s }

func TestGuardOptions(t *testing.T) {
	var gotRID string
	gw := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) {
		gotRID = b["request_id"]
		return 200, nil, pass(b)
	})
	c := newClient(t, gw)
	rejected := false
	g := NewGuard(c, "signup",
		WithTokenFrom(func(r *http.Request) string { b, _ := io.ReadAll(r.Body); return string(b) }),
		WithRequestID(func(r *http.Request) string { return orderID(r.Context()) }),
		WithGuardAppKey("app_other_1"),
		OnReject(func(w http.ResponseWriter, r *http.Request, res *Result) { rejected = true; w.WriteHeader(418) }))
	r := httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader("tok"))
	r = r.WithContext(context.WithValue(r.Context(), orderKey{}, "order-42"))
	w, res := serve(g, r)
	if w.Code != 200 || res.AppKey != "app_other_1" || gotRID != "order-42" || rejected {
		t.Fatalf("%d %+v %s", w.Code, res, gotRID)
	}
	// HandlerFunc has go-zero's rest.Middleware shape.
	var mw func(http.HandlerFunc) http.HandlerFunc = g.HandlerFunc
	_ = mw

	field := NewGuard(c, "login", WithTokenField("captcha"))
	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader("captcha=tok"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if w, _ := serve(field, r); w.Code != 200 {
		t.Fatalf("field: %d", w.Code)
	}
}

func TestNewGuardPanics(t *testing.T) {
	noApp, _ := New("https://x.example", "id", "k")
	withApp, _ := New("https://x.example", "id", "k", WithAppKey(testApp))
	for name, f := range map[string]func(){
		"nil client":  func() { NewGuard(nil, "login") },
		"no app key":  func() { NewGuard(noApp, "login") },
		"bad action":  func() { NewGuard(withApp, "Login") },
		"bad app key": func() { NewGuard(withApp, "login", WithGuardAppKey("x")) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			f()
		}()
	}
}

// Passes earned cheaply (fallback, capacity-degraded) or at high risk need a
// step-up by default; each can be allowed on its own.
func TestGuardStepUp(t *testing.T) {
	reply := func(extra string) func(int, map[string]string) (int, http.Header, string) {
		return func(_ int, b map[string]string) (int, http.Header, string) {
			return 200, nil, `{"code":"OK","data":{"success":true,"app_key":"` + b["app_key"] + `","action":"login","verified_at":1` + extra + `}}`
		}
	}
	cases := []struct {
		name, extra, reason string
		allow               GuardOption
	}{
		{"fallback", `,"challenge_kind":"fallback","risk_level":"low","risk_reasons":["FALLBACK_CHOSEN"]`, ReasonStepUpFallback, AllowFallback()},
		{"degraded", `,"challenge_kind":"invisible","risk_level":"low","risk_reasons":["CAPACITY_DEGRADED"]`, ReasonStepUpDegraded, AllowDegraded()},
		{"high risk", `,"challenge_kind":"spatial","risk_level":"high","risk_reasons":["WEBDRIVER"]`, ReasonStepUpHighRisk, AllowHighRisk()},
	}
	for _, c := range cases {
		gw := newGateway(t, reply(c.extra))
		w, res := serve(NewGuard(newClient(t, gw), "login"), form("tok"))
		var body map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != 403 || res != nil || body["code"] != "BOTGUARD_STEP_UP" || body["reason"] != c.reason {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
		}
		if w, res := serve(NewGuard(newClient(t, gw), "login", c.allow), form("tok")); w.Code != 200 || res == nil || !res.Passed {
			t.Errorf("%s allowed: %d %s", c.name, w.Code, w.Body)
		}
	}
	// The held result keeps the gateway's fields for OnReject.
	gw := newGateway(t, reply(cases[2].extra))
	res, err := NewGuard(newClient(t, gw), "login").Check(form("tok"))
	if err != nil || res.Passed || res.Reason != ReasonStepUpHighRisk || res.RiskLevel != "high" || res.ChallengeKind != "spatial" {
		t.Fatalf("held result: %+v %v", res, err)
	}
	// An ordinary pass needs nothing more; Client.Verify never applies the policy.
	gw = newGateway(t, reply(`,"challenge_kind":"slider","risk_level":"medium"`))
	if w, _ := serve(NewGuard(newClient(t, gw), "login"), form("tok")); w.Code != 200 {
		t.Fatalf("medium pass: %d", w.Code)
	}
	gw = newGateway(t, reply(cases[0].extra))
	if res, err := newClient(t, gw).Verify(context.Background(), req("tok")); err != nil || !res.Passed || res.StepUp() != ReasonStepUpFallback {
		t.Fatalf("client: %+v %v", res, err)
	}
}

func TestGuardAllowedOrigins(t *testing.T) {
	reply := func(origin string) func(int, map[string]string) (int, http.Header, string) {
		return func(_ int, b map[string]string) (int, http.Header, string) {
			extra := ""
			if origin != "" {
				extra = `,"origin":"` + origin + `"`
			}
			return 200, nil, `{"code":"OK","data":{"success":true,"app_key":"` + b["app_key"] + `","action":"login","verified_at":1,"risk_level":"low"` + extra + `}}`
		}
	}
	opt := WithAllowedOrigins("https://shop.example.com", " HTTPS://*.Example.org/ ")
	cases := map[string]bool{
		"https://shop.example.com":      true,
		"https://a.example.org":         true,
		"https://a.b.example.org":       true,
		"https://example.org":           false, // the wildcard is for subdomains only
		"https://evil-example.org":      false,
		"https://a.example.org.evil.cn": false,
		"http://a.example.org":          false,
		"https://a.example.org:8443":    false,
		"https://other.example.com":     false,
		"":                              false, // an older gateway does not report it
	}
	for origin, want := range cases {
		gw := newGateway(t, reply(origin))
		w, res := serve(NewGuard(newClient(t, gw), "login", opt), form("tok"))
		if got := w.Code == 200 && res != nil && res.Passed; got != want {
			t.Errorf("%q: %d %s", origin, w.Code, w.Body)
		}
		if !want {
			var body map[string]string
			_ = json.Unmarshal(w.Body.Bytes(), &body)
			if w.Code != 403 || body["reason"] != ReasonOriginNotAllowed {
				t.Errorf("%q rejection: %d %s", origin, w.Code, w.Body)
			}
		}
	}
	// Without the option the origin is not checked.
	gw := newGateway(t, reply("https://anything.example"))
	if w, _ := serve(NewGuard(newClient(t, gw), "login"), form("tok")); w.Code != 200 {
		t.Fatalf("no allowlist: %d", w.Code)
	}
	for _, bad := range []string{"shop.example.com", "https://", "https://a.com/path", "https://*.*.a.com", "https://a*.com", "*", "ftp://a.com"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%q accepted", bad)
				}
			}()
			NewGuard(newClient(t, newGateway(t, reply(""))), "login", WithAllowedOrigins(bad))
		}()
	}
}

func TestGuardClientIPAndRejectIPChange(t *testing.T) {
	// WithClientIP normalizes host:port, bracketed IPv6, and zones; omits empty or malformed values.
	ipCases := []struct {
		raw  string
		want string
	}{
		{"203.0.113.9", "203.0.113.9"},
		{"203.0.113.9:54321", "203.0.113.9"},
		{"2001:db8::7", "2001:db8::7"},
		{"[2001:db8::7]:8443", "2001:db8::7"},
		{"[2001:db8::7]", "2001:db8::7"},
		{"[fe80::1%lo0]:1234", "fe80::1"},
		{"", ""},
		{"   ", ""},
		{"unknown", ""},
		{"203.0.113.1, 198.51.100.2", ""},
		{"bad.host.example:80", ""},
	}
	for _, tc := range ipCases {
		var seenBody map[string]string
		gw := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) {
			seenBody = b
			return 200, nil, pass(b)
		})
		g := NewGuard(newClient(t, gw), "login", WithClientIP(func(*http.Request) string { return tc.raw }))
		w, res := serve(g, form("tok"))
		if w.Code != 200 || res == nil || !res.Passed {
			t.Fatalf("raw %q: %d %s", tc.raw, w.Code, w.Body)
		}
		_, hasKey := seenBody["client_ip"]
		if tc.want == "" && hasKey {
			t.Errorf("raw %q: expected client_ip omitted, got %q (%s)", tc.raw, seenBody["client_ip"], gw.calls[0].body)
		}
		if tc.want != "" && seenBody["client_ip"] != tc.want {
			t.Errorf("raw %q: client_ip=%q, want %q", tc.raw, seenBody["client_ip"], tc.want)
		}
	}

	// WithClientIP(nil) is safe and omits client_ip.
	gw := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) { return 200, nil, pass(b) })
	if w, _ := serve(NewGuard(newClient(t, gw), "login", WithClientIP(nil)), form("tok")); w.Code != 200 || strings.Contains(gw.calls[0].body, "client_ip") {
		t.Fatalf("nil clientIP: %d %s", w.Code, gw.calls[0].body)
	}

	// By default IP changes are allowed through (mobile Wi-Fi/cellular switch),
	// while RejectIPChange holds VERIFY_IP_CHANGED, IP_CHANGED, and EXACT_IP_CHANGED
	// with ReasonVerifyIPChanged and preserves risk fields for OnReject.
	for _, reason := range []string{ReasonVerifyIPChanged, ReasonIPChanged, ReasonExactIPChanged} {
		reply := func(_ int, b map[string]string) (int, http.Header, string) {
			return 200, nil, `{"code":"OK","data":{"success":true,"app_key":"` + b["app_key"] +
				`","action":"login","verified_at":1,"challenge_kind":"slider","risk_level":"medium","risk_reasons":["` + reason + `"],"origin":"https://shop.example.com"}}`
		}
		gw := newGateway(t, reply)
		w, res := serve(NewGuard(newClient(t, gw), "login"), form("tok"))
		if w.Code != 200 || res == nil || !res.Passed || !res.IPChanged() {
			t.Fatalf("%s default: %d %+v", reason, w.Code, res)
		}

		var held *Result
		gw = newGateway(t, reply)
		strict := NewGuard(newClient(t, gw), "login", RejectIPChange(),
			OnReject(func(w http.ResponseWriter, r *http.Request, res *Result) {
				held = res
				defaultReject(w, r, res)
			}))
		w, res = serve(strict, form("tok"))
		var body map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != 403 || res != nil || body["code"] != "BOTGUARD_REJECTED" || body["reason"] != ReasonVerifyIPChanged {
			t.Fatalf("%s RejectIPChange: %d %s", reason, w.Code, w.Body)
		}
		if held == nil || held.Passed || held.Reason != ReasonVerifyIPChanged || held.ChallengeKind != "slider" ||
			held.RiskLevel != "medium" || held.Origin != "https://shop.example.com" || len(held.RiskReasons) != 1 || held.RiskReasons[0] != reason {
			t.Fatalf("%s held result lost risk fields: %+v", reason, held)
		}
	}

	// RejectIPChange lets passes without IP change through.
	gw = newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) { return 200, nil, pass(b) })
	if w, res := serve(NewGuard(newClient(t, gw), "login", RejectIPChange()), form("tok")); w.Code != 200 || res == nil || !res.Passed {
		t.Fatalf("RejectIPChange clean pass: %d %+v", w.Code, res)
	}
}

func TestGuardIntentExtractor(t *testing.T) {
	wantHash, _ := HashIntent("user:alice@example.com")
	var seen map[string]string
	gw := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) {
		seen = b
		if b["intent_hash"] != wantHash {
			return 200, nil, `{"code":"OK","data":{"success":false,"reason":"INTENT_MISMATCH"}}`
		}
		return 200, nil, pass(b)
	})
	g := NewGuard(newClient(t, gw), "login", WithIntentExtractor(func(r *http.Request) string {
		if u := r.PostFormValue("username"); u != "" {
			return "user:" + u
		}
		return ""
	}))

	// Matching subject passes and sends intent_hash without raw PII.
	r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"username":       {"alice@example.com"},
		"botguard_token": {"tok"},
	}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w, res := serve(g, r)
	if w.Code != 200 || res == nil || !res.Passed || seen["intent_hash"] != wantHash {
		t.Fatalf("intent pass: %d %s seen=%+v", w.Code, w.Body, seen)
	}

	// Wrong subject triggers INTENT_MISMATCH -> 403 BOTGUARD_REJECTED.
	rWrong := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"username":       {"bob@example.com"},
		"botguard_token": {"tok"},
	}.Encode()))
	rWrong.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wWrong, resWrong := serve(g, rWrong)
	if wWrong.Code != 403 || resWrong != nil || !strings.Contains(wWrong.Body.String(), `"reason":"INTENT_MISMATCH"`) {
		t.Fatalf("intent mismatch: %d %s", wWrong.Code, wWrong.Body)
	}

	// Empty extractor result omits intent_hash from JSON body.
	rEmpty := form("tok")
	wEmpty, _ := serve(g, rEmpty)
	if wEmpty.Code != 403 || strings.Contains(gw.calls[2].body, "intent_hash") {
		t.Fatalf("empty extractor must omit intent_hash: %d %s", wEmpty.Code, gw.calls[2].body)
	}
}
