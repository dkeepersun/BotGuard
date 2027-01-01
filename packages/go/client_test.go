package botguard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testSecretID  = "key_test_1"
	testSecretKey = "s3cret-key"
	testApp       = "app_test_1"
)

func TestSignatureFixtures(t *testing.T) {
	raw, err := os.ReadFile("testdata/hmac-signature-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name      string `json:"name"`
		SecretKey string `json:"secret_key"`
		Method    string `json:"method"`
		Path      string `json:"path"`
		Timestamp int64  `json:"timestamp"`
		Nonce     string `json:"nonce"`
		Body      string `json:"body"`
		Canonical string `json:"canonical"`
		Signature string `json:"signature"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("fixtures: %v", err)
	}
	for _, c := range cases {
		got := canonical(c.Method, c.Path, c.Timestamp, c.Nonce, []byte(c.Body))
		if got != c.Canonical {
			t.Errorf("%s: canonical %q, want %q", c.Name, got, c.Canonical)
		}
		if s := sign([]byte(c.SecretKey), got); s != c.Signature {
			t.Errorf("%s: signature %s, want %s", c.Name, s, c.Signature)
		}
	}
}

// The module carries its own copy of the shared fixture (a module zip holds
// nothing outside its directory); inside the monorepo it must not drift.
func TestFixtureMatchesContract(t *testing.T) {
	for _, name := range []string{"hmac-signature-v1.json", "intent-ticket-v1.json"} {
		shared, err := os.ReadFile("../../api/fixtures/" + name)
		if err != nil {
			t.Skip("not inside the BotGuard repository")
		}
		local, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatalf("read testdata/%s: %v", name, err)
		}
		if !bytes.Equal(shared, local) {
			t.Fatalf("testdata/%s differs from api/fixtures; copy it again", name)
		}
	}
}

func TestIntentTicketFixtures(t *testing.T) {
	path := "../../api/fixtures/intent-ticket-v1.json"
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		path = "testdata/intent-ticket-v1.json"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var suite struct {
		Version string `json:"version"`
		Scheme  string `json:"scheme"`
		Prefix  string `json:"prefix"`
		Cases   []struct {
			Name             string `json:"name"`
			Valid            bool   `json:"valid"`
			AppKey           string `json:"app_key"`
			SecretID         string `json:"secret_id"`
			SecretKey        string `json:"secret_key"`
			Action           string `json:"action"`
			Subject          string `json:"subject"`
			SubjectUTF8Bytes int    `json:"subject_utf8_bytes"`
			Now              int64  `json:"now"`
			TTLSeconds       int64  `json:"ttl_seconds"`
			Exp              int64  `json:"exp"`
			IntentHash       string `json:"intent_hash"`
			Canonical        string `json:"canonical"`
			MAC              string `json:"mac"`
			Ticket           string `json:"ticket"`
			ErrorCode        string `json:"error_code"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &suite); err != nil || suite.Version != "v1" || len(suite.Cases) == 0 {
		t.Fatalf("unmarshal intent-ticket-v1.json: %v", err)
	}
	if suite.Scheme != IntentScheme || suite.Prefix != IntentPrefix {
		t.Fatalf("scheme=%q prefix=%q", suite.Scheme, suite.Prefix)
	}

	for _, tc := range suite.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			client, err := New("https://botguard.example.com", tc.SecretID, tc.SecretKey, WithAppKey(tc.AppKey))
			if err != nil {
				t.Fatal(err)
			}
			ttl := time.Duration(tc.TTLSeconds) * time.Second
			now := time.Unix(tc.Now, 0)

			if tc.Valid {
				if len(tc.Subject) != tc.SubjectUTF8Bytes {
					t.Fatalf("subject len=%d, want %d", len(tc.Subject), tc.SubjectUTF8Bytes)
				}
				h, err := HashIntent(tc.Subject)
				if err != nil || h != tc.IntentHash {
					t.Fatalf("HashIntent(%q) = %q, %v; want %q", tc.Subject, h, err, tc.IntentHash)
				}
				expStr := json.Number(strings.Split(tc.Ticket, ".")[2]).String()
				if gotCanon := intentCanonical(tc.AppKey, tc.Action, expStr, h); gotCanon != tc.Canonical {
					t.Fatalf("canonical = %q, want %q", gotCanon, tc.Canonical)
				}
				if gotMAC := sign([]byte(tc.SecretKey), tc.Canonical); gotMAC != tc.MAC {
					t.Fatalf("mac = %q, want %q", gotMAC, tc.MAC)
				}
				ticket, err := client.SignIntentAt(tc.Action, tc.Subject, ttl, now)
				if err != nil || ticket != tc.Ticket {
					t.Fatalf("SignIntentAt = %q, %v; want %q", ticket, err, tc.Ticket)
				}
				client.now = func() time.Time { return now }
				ticketNow, err := client.SignIntent(tc.Action, tc.Subject, ttl)
				if err != nil || ticketNow != tc.Ticket {
					t.Fatalf("SignIntent = %q, %v; want %q", ticketNow, err, tc.Ticket)
				}
			} else {
				_, err := client.SignIntentAt(tc.Action, tc.Subject, ttl, now)
				var ce *CallerError
				if !errors.As(err, &ce) || ce.Status != 0 || ce.Code != tc.ErrorCode {
					t.Fatalf("want CallerError(%s), got %v", tc.ErrorCode, err)
				}
			}
		})
	}
}

// gateway is a fake /v1/verify that checks the signature like the real one
// and answers with reply.
type gateway struct {
	mu     sync.Mutex
	calls  []call
	reply  func(n int, body map[string]string) (status int, header http.Header, resp string)
	server *httptest.Server
}

type call struct {
	body   string
	nonce  string
	signed bool
}

func newGateway(t *testing.T, reply func(n int, body map[string]string) (int, http.Header, string)) *gateway {
	g := &gateway{reply: reply}
	g.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		ts := r.Header.Get(headerTimestamp)
		var tsInt int64
		_ = json.Unmarshal([]byte(ts), &tsInt)
		want := sign([]byte(testSecretKey), canonical("POST", "/v1/verify", tsInt, r.Header.Get(headerNonce), raw))
		ok := r.Method == http.MethodPost && r.URL.Path == "/v1/verify" && r.Header.Get(headerSecretID) == testSecretID &&
			r.Header.Get(headerSignature) == want && len(r.Header.Get(headerNonce)) >= 16
		var body map[string]string
		_ = json.Unmarshal(raw, &body)
		g.mu.Lock()
		g.calls = append(g.calls, call{body: string(raw), nonce: r.Header.Get(headerNonce), signed: ok})
		n := len(g.calls)
		g.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"UNAUTHORIZED","message":"签名错误"}`))
			return
		}
		status, header, resp := g.reply(n, body)
		for k, v := range header {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(g.server.Close)
	return g
}

func (g *gateway) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

func pass(body map[string]string) string {
	return `{"code":"OK","data":{"success":true,"app_key":"` + body["app_key"] + `","action":"` + body["action"] +
		`","verified_at":1790000030,"challenge_kind":"slider","risk_level":"medium","risk_reasons":["NO_SIGNALS",3],"origin":"https://m.shop.example"},"request_id":"x"}`
}

func fixed(status int, resp string) func(int, map[string]string) (int, http.Header, string) {
	return func(int, map[string]string) (int, http.Header, string) { return status, nil, resp }
}

func newClient(t *testing.T, g *gateway, opts ...Option) *Client {
	t.Helper()
	c, err := New(g.server.URL+"/", testSecretID, testSecretKey, append([]Option{WithAppKey(testApp)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func req(token string) VerifyRequest {
	return VerifyRequest{AppKey: testApp, Token: token, Action: "login", RequestID: "r-1"}
}

func TestPassed(t *testing.T) {
	g := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) { return 200, nil, pass(b) })
	res, err := newClient(t, g).Verify(context.Background(), req("bgt1.app.x"))
	if err != nil || !res.Passed || res.Rejected() {
		t.Fatalf("%+v %v", res, err)
	}
	if res.AppKey != testApp || res.Action != "login" || res.RequestID != "r-1" || res.VerifiedAt.Unix() != 1790000030 {
		t.Fatalf("%+v", res)
	}
	// Risk fields are informational; a non-string reason is dropped.
	if res.ChallengeKind != "slider" || res.RiskLevel != "medium" || len(res.RiskReasons) != 1 || res.RiskReasons[0] != "NO_SIGNALS" ||
		res.Origin != "https://m.shop.example" {
		t.Fatalf("risk: %+v", res)
	}
	if !g.calls[0].signed || g.calls[0].body != `{"action":"login","app_key":"app_test_1","request_id":"r-1","token":"bgt1.app.x"}` {
		t.Fatalf("request: %+v", g.calls[0])
	}
}

func TestOlderGatewayWithoutRiskFields(t *testing.T) {
	g := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) {
		return 200, nil, `{"code":"OK","data":{"success":true,"app_key":"` + b["app_key"] + `","action":"login","verified_at":1}}`
	})
	res, err := newClient(t, g).Verify(context.Background(), req("tok"))
	if err != nil || !res.Passed || res.ChallengeKind != "" || len(res.RiskReasons) != 0 || res.Origin != "" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestRejected(t *testing.T) {
	for _, reason := range []string{ReasonTokenExpired, "SOME_FUTURE_REASON"} {
		g := newGateway(t, fixed(200, `{"code":"OK","data":{"success":false,"reason":"`+reason+`"}}`))
		res, err := newClient(t, g).Verify(context.Background(), req("tok"))
		if err != nil || res.Passed || res.Reason != reason {
			t.Fatalf("%s: %+v %v", reason, res, err)
		}
	}
}

func TestLocalChecks(t *testing.T) {
	g := newGateway(t, fixed(200, `{}`))
	c := newClient(t, g)
	for _, tok := range []string{"", "has space", "中文", strings.Repeat("a", 257)} {
		res, err := c.Verify(context.Background(), req(tok))
		if err != nil || res.Passed || res.Reason != ReasonTokenInvalid {
			t.Fatalf("token %q: %+v %v", tok, res, err)
		}
	}
	bad := []VerifyRequest{
		{AppKey: "short", Token: "t", Action: "login", RequestID: "r"},
		{AppKey: testApp, Token: "t", Action: "Login", RequestID: "r"},
		{AppKey: testApp, Token: "t", Action: "login", RequestID: "r 1"},
	}
	for _, r := range bad {
		_, err := c.Verify(context.Background(), r)
		var ce *CallerError
		if !errors.As(err, &ce) || ce.Status != 0 || ce.Code != "INVALID_REQUEST" {
			t.Fatalf("%+v: %v", r, err)
		}
	}
	if g.count() != 0 {
		t.Fatalf("local checks sent %d requests", g.count())
	}
}

func TestCallerErrors(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
		code   string
	}{
		"unauthorized": {401, `{"code":"UNAUTHORIZED","message":"签名错误"}`, "UNAUTHORIZED"},
		"conflict":     {409, `{"code":"IDEMPOTENCY_CONFLICT","message":"x"}`, "IDEMPOTENCY_CONFLICT"},
		"not found":    {404, `<html>nginx</html>`, ""},
		"redirect":     {302, ``, ""},
	}
	for name, tc := range cases {
		g := newGateway(t, func(int, map[string]string) (int, http.Header, string) {
			h := http.Header{}
			if tc.status == 302 {
				h.Set("Location", "https://elsewhere.example/")
			}
			return tc.status, h, tc.body
		})
		_, err := newClient(t, g, WithRetries(3)).Verify(context.Background(), req("tok"))
		var ce *CallerError
		if !errors.As(err, &ce) || ce.Status != tc.status || ce.Code != tc.code || !IsCallerError(err) || IsUnknown(err) {
			t.Fatalf("%s: %v", name, err)
		}
		if g.count() != 1 {
			t.Fatalf("%s: caller errors must not be retried or redirected (%d calls)", name, g.count())
		}
	}
}

func TestUnknownAndRetries(t *testing.T) {
	// 503 twice, then a pass: retried with fresh signatures, same body.
	g := newGateway(t, func(n int, b map[string]string) (int, http.Header, string) {
		if n < 3 {
			return 503, nil, `{"code":"UNAVAILABLE","message":"x"}`
		}
		return 200, nil, pass(b)
	})
	res, err := newClient(t, g, WithRetries(2)).Verify(context.Background(), req("tok"))
	if err != nil || !res.Passed || g.count() != 3 {
		t.Fatalf("%+v %v (%d calls)", res, err, g.count())
	}
	if g.calls[0].nonce == g.calls[1].nonce || g.calls[0].body != g.calls[2].body {
		t.Fatal("each retry needs a new nonce and the same body")
	}

	// Without retries the first 503 is returned as unknown.
	g = newGateway(t, func(int, map[string]string) (int, http.Header, string) {
		return 503, http.Header{"Retry-After": {"7"}}, `{"code":"UNAVAILABLE","message":"x"}`
	})
	_, err = newClient(t, g).Verify(context.Background(), req("tok"))
	var ue *UnknownError
	if !errors.As(err, &ue) || ue.Status != 503 || ue.Code != "UNAVAILABLE" || ue.RetryAfter != 7*time.Second || ue.Protocol || !IsUnknown(err) {
		t.Fatalf("503: %v", err)
	}

	// 429 is never retried here; Retry-After as an HTTP-date.
	g = newGateway(t, func(int, map[string]string) (int, http.Header, string) {
		return 429, http.Header{"Retry-After": {time.Unix(1790000060, 0).UTC().Format(http.TimeFormat)}}, `{"code":"RATE_LIMITED"}`
	})
	c := newClient(t, g, WithRetries(3))
	c.now = func() time.Time { return time.Unix(1790000000, 0) }
	_, err = c.Verify(context.Background(), req("tok"))
	if !errors.As(err, &ue) || ue.Status != 429 || ue.RetryAfter != 60*time.Second || g.count() != 1 {
		t.Fatalf("429: %v (%d calls)", err, g.count())
	}
}

func TestProtocolErrors(t *testing.T) {
	cases := map[string]func(map[string]string) (int, string){
		"not json":    func(map[string]string) (int, string) { return 200, `ok` },
		"no success":  func(map[string]string) (int, string) { return 200, `{"code":"OK","data":{}}` },
		"no reason":   func(map[string]string) (int, string) { return 200, `{"code":"OK","data":{"success":false}}` },
		"not ok code": func(map[string]string) (int, string) { return 200, `{"code":"X","data":{"success":true}}` },
		"other action": func(b map[string]string) (int, string) {
			return 200, strings.Replace(pass(b), `"login"`, `"signup"`, 1)
		},
		"float time":     func(b map[string]string) (int, string) { return 200, strings.Replace(pass(b), "1790000030", "1.5", 1) },
		"oversized":      func(map[string]string) (int, string) { return 200, `{"x":"` + strings.Repeat("a", 70<<10) + `"}` },
		"unexpected 204": func(map[string]string) (int, string) { return 204, `` },
		"string success": func(map[string]string) (int, string) { return 200, `{"code":"OK","data":{"success":"true"}}` },
		"missing app_key": func(map[string]string) (int, string) {
			return 200, `{"code":"OK","data":{"success":true,"action":"login","verified_at":1}}`
		},
	}
	for name, reply := range cases {
		g := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) {
			s, r := reply(b)
			return s, nil, r
		})
		_, err := newClient(t, g, WithRetries(3)).Verify(context.Background(), req("tok"))
		var ue *UnknownError
		if !errors.As(err, &ue) || !ue.Protocol {
			t.Fatalf("%s: %v", name, err)
		}
		if g.count() != 1 {
			t.Fatalf("%s: protocol errors must not be retried", name)
		}
	}
}

func TestNetworkErrorAndTimeout(t *testing.T) {
	g := newGateway(t, fixed(200, `{}`))
	url := g.server.URL
	g.server.Close()
	c, _ := New(url, testSecretID, testSecretKey)
	_, err := c.Verify(context.Background(), req("tok"))
	var ue *UnknownError
	if !errors.As(err, &ue) || ue.Status != 0 || ue.Err == nil || ue.Protocol {
		t.Fatalf("network: %v", err)
	}

	done := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-done }))
	defer slow.Close()
	defer close(done)
	c, _ = New(slow.URL, testSecretID, testSecretKey, WithTimeout(time.Millisecond))
	start := time.Now()
	_, err = c.Verify(context.Background(), req("tok"))
	if !IsUnknown(err) || time.Since(start) > time.Second {
		t.Fatalf("timeout: %v after %s", err, time.Since(start))
	}
}

func TestOptionsAndSecrets(t *testing.T) {
	if _, err := New("https://x.example", "", "k"); err == nil {
		t.Fatal("empty secret_id accepted")
	}
	if _, err := New("x.example", "id", "k"); err == nil {
		t.Fatal("endpoint without scheme accepted")
	}
	c, _ := New("https://x.example", "id", "very-secret", WithTimeout(time.Nanosecond))
	if c.http.Timeout != MinTimeout {
		t.Fatalf("timeout floor: %s", c.http.Timeout)
	}
	// WithHTTPClient keeps a timeout whatever the order.
	c, _ = New("https://x.example", "id", "very-secret", WithTimeout(2*time.Second), WithHTTPClient(&http.Client{}))
	if c.http.Timeout != 2*time.Second || c.http.CheckRedirect == nil {
		t.Fatalf("http client: %+v", c.http)
	}
	c, _ = New("https://x.example", "id", "very-secret", WithHTTPClient(&http.Client{}))
	if c.http.Timeout != DefaultTimeout {
		t.Fatalf("default timeout: %s", c.http.Timeout)
	}
	for _, s := range []string{c.String(), c.GoString()} {
		if strings.Contains(s, "very-secret") || !strings.Contains(s, "[REDACTED]") {
			t.Fatalf("secret leaks: %s", s)
		}
	}
	if _, err := c.VerifyToken(context.Background(), "tok", "login"); !IsCallerError(err) {
		t.Fatalf("VerifyToken without app key: %v", err)
	}
	id := NewRequestID()
	if !requestIDPattern.MatchString(id) || len(id) != 36 || id[14] != '4' {
		t.Fatalf("request id %q", id)
	}
}

func TestVerifyToken(t *testing.T) {
	g := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) { return 200, nil, pass(b) })
	res, err := newClient(t, g).VerifyToken(context.Background(), "tok", "login")
	if err != nil || !res.Passed || len(res.RequestID) != 36 {
		t.Fatalf("%+v %v", res, err)
	}
	if strings.Contains(g.calls[0].body, "client_ip") {
		t.Fatalf("empty client_ip must be omitted: %s", g.calls[0].body)
	}
}

func TestClientIPAndIPChanged(t *testing.T) {
	for _, ip := range []string{"203.0.113.5", "2001:db8::1", "::ffff:203.0.113.5"} {
		var gotIP string
		g := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) {
			gotIP = b["client_ip"]
			return 200, nil, `{"code":"OK","data":{"success":true,"app_key":"` + b["app_key"] + `","action":"login","verified_at":1,"risk_level":"low","risk_reasons":["VERIFY_IP_CHANGED"]}}`
		})
		res, err := newClient(t, g).VerifyTokenWithIP(context.Background(), "tok", "login", ip)
		if err != nil || !res.Passed || gotIP != ip || !g.calls[0].signed {
			t.Fatalf("%s: res=%+v err=%v gotIP=%q call=%+v", ip, res, err, gotIP, g.calls[0])
		}
		if !res.IPChanged() || res.StepUp() != "" {
			t.Fatalf("%s: IPChanged=%v StepUp=%q", ip, res.IPChanged(), res.StepUp())
		}
	}

	// Empty ClientIP on VerifyTokenWithIP and Verify omits "client_ip" completely.
	g := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) { return 200, nil, pass(b) })
	if _, err := newClient(t, g).VerifyTokenWithIP(context.Background(), "tok", "login", ""); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(g.calls[0].body, "client_ip") {
		t.Fatalf("empty client_ip must be omitted: %s", g.calls[0].body)
	}

	// VerifyTokenWithIP without WithAppKey returns NOT_CONFIGURED.
	noApp, _ := New("https://x.example", "id", "k")
	if _, err := noApp.VerifyTokenWithIP(context.Background(), "tok", "login", "203.0.113.5"); !IsCallerError(err) {
		t.Fatalf("VerifyTokenWithIP without app key: %v", err)
	}

	// Malformed non-empty ClientIP fails locally as CallerError (INVALID_REQUEST) before sending.
	g = newGateway(t, fixed(200, `{}`))
	c := newClient(t, g)
	for _, badIP := range []string{
		"not-an-ip",
		"203.0.113.5:8080",
		"[2001:db8::1]",
		"[2001:db8::1]:443",
		"203.0.113.0/24",
		" 203.0.113.5",
		"203.0.113.5 ",
		"fe80::1%en0",
		strings.Repeat("1", 65),
	} {
		r := req("bad token too")
		r.ClientIP = badIP
		_, err := c.Verify(context.Background(), r)
		var ce *CallerError
		if !errors.As(err, &ce) || ce.Status != 0 || ce.Code != "INVALID_REQUEST" || ce.RequestID != "r-1" {
			t.Fatalf("bad client_ip %q: %v", badIP, err)
		}
	}
	if g.count() != 0 {
		t.Fatalf("malformed client_ip sent %d requests", g.count())
	}

	// Result.IPChanged checks both VERIFY_IP_CHANGED and IP_CHANGED on passed results only,
	// without altering the 3-rule StepUp behavior.
	cases := []struct {
		res         Result
		wantChanged bool
		wantStepUp  string
	}{
		{Result{Passed: true, RiskReasons: []string{ReasonVerifyIPChanged}}, true, ""},
		{Result{Passed: true, RiskReasons: []string{ReasonIPChanged}}, true, ""},
		{Result{Passed: true, RiskReasons: []string{"NO_SIGNALS", ReasonVerifyIPChanged}}, true, ""},
		{Result{Passed: true, RiskReasons: []string{"NO_SIGNALS"}}, false, ""},
		{Result{Passed: true}, false, ""},
		{Result{Passed: false, Reason: ReasonTokenExpired, RiskReasons: []string{ReasonVerifyIPChanged}}, false, ""},
		{Result{Passed: true, RiskLevel: RiskHigh, RiskReasons: []string{ReasonVerifyIPChanged}}, true, ReasonStepUpHighRisk},
	}
	for i, tc := range cases {
		if tc.res.IPChanged() != tc.wantChanged || tc.res.StepUp() != tc.wantStepUp {
			t.Errorf("case %d: IPChanged=%v (want %v), StepUp=%q (want %q)", i, tc.res.IPChanged(), tc.wantChanged, tc.res.StepUp(), tc.wantStepUp)
		}
	}
}

func TestIntentVerifyAndValidation(t *testing.T) {
	const subj = "订单:2026-手机-13800138000"
	wantHash, err := HashIntent(subj)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Raw Intent is locally hashed into intent_hash; raw PII never leaves the server.
	var rawBody string
	var gotBody map[string]string
	g := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) {
		gotBody = b
		return 200, nil, pass(b)
	})
	c := newClient(t, g)
	res, err := c.VerifyTokenWithIntent(context.Background(), "tok", "login", subj)
	if err != nil || !res.Passed {
		t.Fatalf("VerifyTokenWithIntent: %+v %v", res, err)
	}
	rawBody = g.calls[0].body
	if gotBody["intent_hash"] != wantHash || !g.calls[0].signed {
		t.Fatalf("intent_hash=%q (want %q), signed=%v", gotBody["intent_hash"], wantHash, g.calls[0].signed)
	}
	if strings.Contains(rawBody, "13800138000") || strings.Contains(rawBody, `"intent"`) {
		t.Fatalf("raw intent leaked into request body: %s", rawBody)
	}

	// 2. Pre-hashed IntentHash works directly and is covered by HMAC signature.
	g2 := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) {
		gotBody = b
		return 200, nil, pass(b)
	})
	r := req("tok")
	r.IntentHash = wantHash
	res, err = newClient(t, g2).Verify(context.Background(), r)
	if err != nil || !res.Passed || gotBody["intent_hash"] != wantHash || !g2.calls[0].signed {
		t.Fatalf("Verify with IntentHash: %+v %v body=%+v", res, err, gotBody)
	}

	// 3. When unset (empty Intent & IntentHash), intent_hash MUST be omitted completely.
	g3 := newGateway(t, func(_ int, b map[string]string) (int, http.Header, string) { return 200, nil, pass(b) })
	if _, err := newClient(t, g3).VerifyTokenWithIntent(context.Background(), "tok", "login", ""); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(g3.calls[0].body, "intent_hash") || strings.Contains(g3.calls[0].body, "intent") {
		t.Fatalf("unset intent must omit intent_hash: %s", g3.calls[0].body)
	}

	// 4. INTENT_MISMATCH rejection maps to Passed=false, Reason=ReasonIntentMismatch.
	gMismatch := newGateway(t, fixed(200, `{"code":"OK","data":{"success":false,"reason":"INTENT_MISMATCH"},"request_id":"gw_im"}`))
	res, err = newClient(t, gMismatch).VerifyTokenWithIntent(context.Background(), "tok", "login", subj)
	if err != nil || res.Passed || res.Reason != ReasonIntentMismatch || res.StepUp() != "" {
		t.Fatalf("INTENT_MISMATCH: %+v %v", res, err)
	}

	// 5. Local CallerError(INVALID_REQUEST) checks before any network call.
	gUnused := newGateway(t, fixed(200, `{}`))
	strict := newClient(t, gUnused)
	badReqs := []VerifyRequest{
		{AppKey: testApp, Token: "bad token", Action: "login", RequestID: "r-1", Intent: "alice", IntentHash: wantHash},
		{AppKey: testApp, Token: "bad token", Action: "login", RequestID: "r-1", Intent: strings.Repeat("a", 513)},
		{AppKey: testApp, Token: "bad token", Action: "login", RequestID: "r-1", Intent: strings.Repeat("意", 171)},
		{AppKey: testApp, Token: "bad token", Action: "login", RequestID: "r-1", Intent: string([]byte{0xff, 0xfe})},
		{AppKey: testApp, Token: "bad token", Action: "login", RequestID: "r-1", IntentHash: strings.ToUpper(wantHash)},
		{AppKey: testApp, Token: "bad token", Action: "login", RequestID: "r-1", IntentHash: "abc123"},
		{AppKey: testApp, Token: "bad token", Action: "login", RequestID: "r-1", IntentHash: " " + wantHash},
		{AppKey: testApp, Token: "bad token", Action: "login", RequestID: "r-1", IntentHash: strings.Repeat("g", 64)},
	}
	for i, br := range badReqs {
		_, err := strict.Verify(context.Background(), br)
		var ce *CallerError
		if !errors.As(err, &ce) || ce.Status != 0 || ce.Code != "INVALID_REQUEST" || ce.RequestID != "r-1" {
			t.Fatalf("bad intent req #%d: %v", i, err)
		}
	}
	if gUnused.count() != 0 {
		t.Fatalf("invalid intent requests sent %d HTTP calls", gUnused.count())
	}

	// Invalid HashIntent and SignIntent edge cases (invalid UTF-8, fractional TTL, bad secret_id, missing app_key).
	for _, badSubj := range []string{"", strings.Repeat("x", 513), string([]byte{0xff})} {
		if _, err := HashIntent(badSubj); !IsCallerError(err) {
			t.Fatalf("HashIntent(%q) expected CallerError, got %v", badSubj, err)
		}
	}
	if _, err := strict.SignIntentAt("login", "alice", 1500*time.Millisecond, time.Unix(1790000000, 0)); !IsCallerError(err) {
		t.Fatalf("fractional TTL expected CallerError, got %v", err)
	}
	noApp, _ := New("https://x.example", "key_test_1", "secret")
	if _, err := noApp.SignIntent("login", "alice", DefaultIntentTTL); !IsCallerError(err) {
		t.Fatalf("SignIntent without appKey expected CallerError, got %v", err)
	}
	if _, err := noApp.VerifyTokenWithIntent(context.Background(), "tok", "login", "alice"); !IsCallerError(err) {
		t.Fatalf("VerifyTokenWithIntent without appKey expected CallerError, got %v", err)
	}
	badSID, _ := New("https://x.example", "short", "secret", WithAppKey(testApp))
	if _, err := badSID.SignIntent("login", "alice", DefaultIntentTTL); !IsCallerError(err) {
		t.Fatalf("SignIntent with short secretID expected CallerError, got %v", err)
	}
}
