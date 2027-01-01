package botguardgozero

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	botguard "github.com/dkeepersun/BotGuard/packages/go"
	"github.com/zeromicro/go-zero/rest/httpx"
)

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

const passed = `{"code":"OK","data":{"success":true,"app_key":"app_test_1","action":"login","verified_at":1,"challenge_kind":"rotate"}}`

func run(c *botguard.Client, opts ...Option) *httptest.ResponseRecorder {
	guard := botguard.NewGuard(c, "login", botguard.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	h := Middleware(guard, opts...)(func(w http.ResponseWriter, r *http.Request) {
		res, ok := botguard.ResultFrom(r.Context())
		if !ok {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte("ok " + res.ChallengeKind))
	})
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("botguard_token=tok"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h(w, req)
	return w
}

func TestMiddleware(t *testing.T) {
	if w := run(fakeGateway(t, 200, passed)); w.Code != 200 || w.Body.String() != "ok rotate" {
		t.Fatalf("pass: %d %s", w.Code, w.Body)
	}
	w := run(fakeGateway(t, 200, `{"code":"OK","data":{"success":false,"reason":"TOKEN_CONSUMED"}}`))
	if w.Code != 403 || !strings.Contains(w.Body.String(), "TOKEN_CONSUMED") {
		t.Fatalf("reject: %d %s", w.Code, w.Body)
	}
	w = run(fakeGateway(t, 503, `{}`))
	if w.Code != 503 || w.Header().Get("Retry-After") != "3" || !strings.Contains(w.Body.String(), "BOTGUARD_UNAVAILABLE") {
		t.Fatalf("unknown: %d %s", w.Code, w.Body)
	}
}

func TestUseErrorHandler(t *testing.T) {
	httpx.SetErrorHandlerCtx(func(_ context.Context, err error) (int, any) {
		var rejected *RejectedError
		switch {
		case errors.As(err, &rejected):
			return 400, map[string]string{"reason": rejected.Result.Reason}
		case botguard.IsCallerError(err):
			return 501, nil
		default:
			return 502, nil
		}
	})
	defer httpx.SetErrorHandlerCtx(nil)
	if w := run(fakeGateway(t, 200, `{"code":"OK","data":{"success":false,"reason":"TOKEN_EXPIRED"}}`), UseErrorHandler()); w.Code != 400 || !strings.Contains(w.Body.String(), "TOKEN_EXPIRED") {
		t.Fatalf("reject: %d %s", w.Code, w.Body)
	}
	if w := run(fakeGateway(t, 401, `{"code":"UNAUTHORIZED"}`), UseErrorHandler()); w.Code != 501 {
		t.Fatalf("caller: %d", w.Code)
	}
	if w := run(fakeGateway(t, 503, `{}`), UseErrorHandler()); w.Code != 502 {
		t.Fatalf("unknown: %d", w.Code)
	}
}

func TestMiddlewareClientIPAndRejectIPChange(t *testing.T) {
	var sent map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &sent)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"code":"OK","data":{"success":true,"app_key":"app_test_1","action":"login","verified_at":1,"challenge_kind":"slider","risk_level":"low","risk_reasons":["` + botguard.ReasonExactIPChanged + `"]}}`))
	}))
	t.Cleanup(srv.Close)
	c, err := botguard.New(srv.URL, "key_test_1", "secret", botguard.WithAppKey("app_test_1"))
	if err != nil {
		t.Fatal(err)
	}

	guard := botguard.NewGuard(c, "login",
		botguard.WithClientIP(func(r *http.Request) string { return r.RemoteAddr }),
		botguard.RejectIPChange())
	ran := false
	h := Middleware(guard)(func(w http.ResponseWriter, r *http.Request) { ran = true })
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("botguard_token=tok"))
	req.RemoteAddr = "203.0.113.77:51234"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h(w, req)
	if ran || w.Code != 403 || sent["client_ip"] != "203.0.113.77" || !strings.Contains(w.Body.String(), `"reason":"VERIFY_IP_CHANGED"`) {
		t.Fatalf("gozero RejectIPChange: ran=%v %d %s sent=%+v", ran, w.Code, w.Body, sent)
	}

	// UseErrorHandler receives *RejectedError with preserved risk fields.
	var gotRejected *RejectedError
	httpx.SetErrorHandlerCtx(func(_ context.Context, err error) (int, any) {
		_ = errors.As(err, &gotRejected)
		return 403, map[string]string{"reason": gotRejected.Result.Reason}
	})
	defer httpx.SetErrorHandlerCtx(nil)
	req2 := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("botguard_token=tok"))
	req2.RemoteAddr = "[2001:db8::9]:443"
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w2 := httptest.NewRecorder()
	Middleware(guard, UseErrorHandler())(func(http.ResponseWriter, *http.Request) {})(w2, req2)
	if w2.Code != 403 || sent["client_ip"] != "2001:db8::9" || gotRejected == nil ||
		gotRejected.Result.Reason != botguard.ReasonVerifyIPChanged || gotRejected.Result.ChallengeKind != "slider" {
		t.Fatalf("gozero UseErrorHandler RejectIPChange: %d %+v sent=%+v", w2.Code, gotRejected, sent)
	}
}

func TestMiddlewareWithIntentExtractor(t *testing.T) {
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
	guard := botguard.NewGuard(c, "login")

	h := Middleware(guard, WithIntentExtractor(func(r *http.Request) string {
		if u := r.PostFormValue("username"); u != "" {
			return "user:" + u
		}
		return ""
	}))(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})

	reqPass := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("username=alice&botguard_token=tok"))
	reqPass.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wPass := httptest.NewRecorder()
	h(wPass, reqPass)
	if wPass.Code != 200 || sent["intent_hash"] != wantHash {
		t.Fatalf("gozero intent pass: %d %s sent=%+v", wPass.Code, wPass.Body, sent)
	}

	reqFail := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("username=eve&botguard_token=tok"))
	reqFail.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wFail := httptest.NewRecorder()
	h(wFail, reqFail)
	if wFail.Code != 403 || !strings.Contains(wFail.Body.String(), `"reason":"INTENT_MISMATCH"`) {
		t.Fatalf("gozero intent mismatch: %d %s", wFail.Code, wFail.Body)
	}
}
