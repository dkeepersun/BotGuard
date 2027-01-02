package botguardgin

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	botguard "github.com/dkeepersun/BotGuard/packages/go"
	"github.com/gin-gonic/gin"
)

// fakeGateway answers every verify with resp; signatures are covered by the
// core module's tests.
func fakeGateway(t *testing.T, status int, resp string) *botguard.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(srv.Close)
	c, err := botguard.New(srv.URL, "key_test_1", "secret", botguard.WithAppKey("app_test_1"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const passed = `{"code":"OK","data":{"success":true,"app_key":"app_test_1","action":"login","verified_at":1,"risk_level":"medium"}}`

func run(c *botguard.Client, opts ...Option) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	guard := botguard.NewGuard(c, "login", botguard.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	r.POST("/login", Protect(guard, opts...), func(c *gin.Context) {
		res, ok := Result(c)
		fromCtx, ok2 := botguard.ResultFrom(c.Request.Context())
		if !ok || !ok2 || res != fromCtx {
			c.String(500, "result missing")
			return
		}
		c.String(200, "ok "+res.RiskLevel)
	})
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("botguard_token=tok"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestProtect(t *testing.T) {
	if w := run(fakeGateway(t, 200, passed)); w.Code != 200 || w.Body.String() != "ok medium" {
		t.Fatalf("pass: %d %s", w.Code, w.Body)
	}
	w := run(fakeGateway(t, 200, `{"code":"OK","data":{"success":false,"reason":"TOKEN_EXPIRED"}}`))
	if w.Code != 403 || !strings.Contains(w.Body.String(), `"reason":"TOKEN_EXPIRED"`) {
		t.Fatalf("reject: %d %s", w.Code, w.Body)
	}
	w = run(fakeGateway(t, 503, `{"code":"UNAVAILABLE"}`))
	if w.Code != 503 || w.Header().Get("Retry-After") != "3" || !strings.Contains(w.Body.String(), "BOTGUARD_UNAVAILABLE") {
		t.Fatalf("unknown: %d %s", w.Code, w.Body)
	}
	w = run(fakeGateway(t, 401, `{"code":"UNAUTHORIZED"}`))
	if w.Code != 500 || !strings.Contains(w.Body.String(), "BOTGUARD_MISCONFIGURED") {
		t.Fatalf("caller: %d %s", w.Code, w.Body)
	}
}

func TestCustomResponses(t *testing.T) {
	w := run(fakeGateway(t, 200, `{"code":"OK","data":{"success":false,"reason":"TOKEN_EXPIRED"}}`),
		OnReject(func(c *gin.Context, res *botguard.Result) { c.AbortWithStatusJSON(400, gin.H{"err": res.Reason}) }))
	if w.Code != 400 || w.Body.String() != `{"err":"TOKEN_EXPIRED"}` {
		t.Fatalf("reject: %d %s", w.Code, w.Body)
	}
	w = run(fakeGateway(t, 503, `{}`), OnError(func(c *gin.Context, err error) {
		c.AbortWithStatus(map[bool]int{true: 502, false: 500}[botguard.IsUnknown(err)])
	}))
	if w.Code != 502 {
		t.Fatalf("error: %d", w.Code)
	}
}

// gin code usually answers with c.JSON, which does not abort; the protected
// handler must still not run.
func TestCustomResponsesWithoutAbort(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := map[string]struct {
		status int
		resp   string
		opt    Option
		want   int
	}{
		"reject writes":  {200, `{"code":"OK","data":{"success":false,"reason":"TOKEN_INVALID"}}`, OnReject(func(c *gin.Context, _ *botguard.Result) { c.JSON(400, gin.H{"err": "captcha"}) }), 400},
		"reject silent":  {200, `{"code":"OK","data":{"success":false,"reason":"TOKEN_INVALID"}}`, OnReject(func(*gin.Context, *botguard.Result) {}), 403},
		"error writes":   {503, `{}`, OnError(func(c *gin.Context, _ error) { c.String(502, "later") }), 502},
		"error silent":   {401, `{"code":"UNAUTHORIZED"}`, OnError(func(*gin.Context, error) {}), 500},
		"unknown silent": {503, `{}`, OnError(func(*gin.Context, error) {}), 503},
	}
	for name, tc := range cases {
		ran := false
		r := gin.New()
		guard := botguard.NewGuard(fakeGateway(t, tc.status, tc.resp), "login", botguard.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
		r.POST("/login", Protect(guard, tc.opt), func(c *gin.Context) { ran = true; c.String(200, "side effect") })
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("botguard_token=tok"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if ran || w.Code != tc.want {
			t.Errorf("%s: handler ran=%v, status %d (want %d)", name, ran, w.Code, tc.want)
		}
	}
}

// The guard's step-up default reaches gin: a high-risk pass is held back
// unless the guard allows it.
func TestProtectStepUp(t *testing.T) {
	gin.SetMode(gin.TestMode)
	high := strings.Replace(passed, `"medium"`, `"high"`, 1)
	for _, allow := range []bool{false, true} {
		var opts []botguard.GuardOption
		if allow {
			opts = append(opts, botguard.AllowHighRisk())
		}
		ran := false
		r := gin.New()
		r.POST("/login", Protect(botguard.NewGuard(fakeGateway(t, 200, high), "login", opts...)), func(c *gin.Context) { ran = true })
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("botguard_token=tok"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if allow != ran || (!allow && (w.Code != 403 || !strings.Contains(w.Body.String(), "BOTGUARD_STEP_UP"))) {
			t.Errorf("allow=%v: ran=%v %d %s", allow, ran, w.Code, w.Body)
		}
	}
}

func TestProtectClientIPAndRejectIPChange(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var sent map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &sent)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"code":"OK","data":{"success":true,"app_key":"app_test_1","action":"login","verified_at":1,"risk_level":"low","risk_reasons":["` + botguard.ReasonExactIPChanged + `"]}}`))
	}))
	t.Cleanup(srv.Close)
	c, err := botguard.New(srv.URL, "key_test_1", "secret", botguard.WithAppKey("app_test_1"))
	if err != nil {
		t.Fatal(err)
	}

	// ClientIP() forwards Gin's trusted-proxy-resolved c.ClientIP(); without RejectIPChange it passes.
	r := gin.New()
	_ = r.SetTrustedProxies([]string{"10.0.0.0/8"})
	r.POST("/login", Protect(botguard.NewGuard(c, "login"), ClientIP()), func(c *gin.Context) {
		res, _ := Result(c)
		if !res.IPChanged() {
			c.String(500, "expected IPChanged")
			return
		}
		c.String(200, "ok")
	})
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("botguard_token=tok"))
	req.RemoteAddr = "10.1.2.3:4321"
	req.Header.Set("X-Forwarded-For", "198.51.100.42")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 || sent["client_ip"] != "198.51.100.42" {
		t.Fatalf("gin ClientIP pass: %d %s sent=%+v", w.Code, w.Body, sent)
	}

	// With RejectIPChange() on the Guard, Gin rejects with 403 VERIFY_IP_CHANGED.
	ran := false
	r2 := gin.New()
	_ = r2.SetTrustedProxies([]string{"10.0.0.0/8"})
	r2.POST("/login", Protect(botguard.NewGuard(c, "login", botguard.RejectIPChange()), ClientIP()), func(c *gin.Context) {
		ran = true
	})
	req2 := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("botguard_token=tok"))
	req2.RemoteAddr = "10.1.2.3:4321"
	req2.Header.Set("X-Forwarded-For", "198.51.100.42")
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w2 := httptest.NewRecorder()
	r2.ServeHTTP(w2, req2)
	if ran || w2.Code != 403 || !strings.Contains(w2.Body.String(), `"reason":"VERIFY_IP_CHANGED"`) || !strings.Contains(w2.Body.String(), `"code":"BOTGUARD_REJECTED"`) {
		t.Fatalf("gin RejectIPChange: ran=%v %d %s", ran, w2.Code, w2.Body)
	}
}

func TestProtectWithIntentExtractor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	wantHash, err := botguard.HashIntent("user:alice")
	if err != nil {
		t.Fatal(err)
	}
	var sent map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &sent)
		w.WriteHeader(200)
		if sent["intent_hash"] != wantHash {
			_, _ = w.Write([]byte(`{"code":"OK","data":{"success":false,"reason":"INTENT_MISMATCH"}}`))
			return
		}
		_, _ = w.Write([]byte(passed))
	}))
	t.Cleanup(srv.Close)
	c, _ := botguard.New(srv.URL, "key_test_1", "secret", botguard.WithAppKey("app_test_1"))

	r := gin.New()
	r.POST("/login", Protect(botguard.NewGuard(c, "login"), WithIntentExtractor(func(c *gin.Context) string {
		if u := c.PostForm("username"); u != "" {
			return "user:" + u
		}
		return ""
	})), func(c *gin.Context) {
		c.String(200, "ok")
	})

	reqPass := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("username=alice&botguard_token=tok"))
	reqPass.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wPass := httptest.NewRecorder()
	r.ServeHTTP(wPass, reqPass)
	if wPass.Code != 200 || sent["intent_hash"] != wantHash {
		t.Fatalf("gin intent pass: %d %s sent=%+v", wPass.Code, wPass.Body, sent)
	}

	reqFail := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("username=eve&botguard_token=tok"))
	reqFail.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wFail := httptest.NewRecorder()
	r.ServeHTTP(wFail, reqFail)
	if wFail.Code != 403 || !strings.Contains(wFail.Body.String(), `"reason":"INTENT_MISMATCH"`) {
		t.Fatalf("gin intent mismatch: %d %s", wFail.Code, wFail.Body)
	}
}
