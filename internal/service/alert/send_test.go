package alert

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const (
	ding   = "https://oapi.dingtalk.com/robot/send?access_token=TOKEN123"
	feishu = "https://open.feishu.cn/open-apis/bot/v2/hook/TOKEN123"
	wecom  = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=TOKEN123"
)

func TestCheck(t *testing.T) {
	for _, c := range []struct {
		kind, url, secret string
		ok                bool
	}{
		{KindDingTalk, ding, "SECx", true},
		{KindFeishu, feishu, "", true},
		{KindFeishu, "https://open.larksuite.com/open-apis/bot/v2/hook/x", "s", true},
		{KindWeCom, wecom, "", true},
		{KindWeCom, wecom, "s", false},
		{KindWebhook, "http://10.0.0.5:9000/hook", "s", true},
		{KindDingTalk, feishu, "", false},
		{KindDingTalk, "http://oapi.dingtalk.com/robot/send?access_token=x", "", false},
		{KindDingTalk, "https://oapi.dingtalk.com.evil.example/robot/send?access_token=x", "", false},
		{KindDingTalk, "https://oapi.dingtalk.com/robot/send", "", false},
		{KindFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/", "", false},
		{KindWebhook, "file:///etc/passwd", "", false},
		{KindWebhook, "https://user:pass@example.com/", "", false},
		{KindWebhook, "", "", false},
		{"sms", "https://example.com/", "", false},
	} {
		if err := (Target{c.url, c.secret}).Check(c.kind); (err == nil) != c.ok {
			t.Errorf("%s %s: %v", c.kind, c.url, err)
		}
	}
}

type rewrite struct{ to string }

// RoundTrip sends robot addresses to the test server.
func (r rewrite) RoundTrip(q *http.Request) (*http.Response, error) {
	u, _ := url.Parse(r.to)
	q = q.Clone(q.Context())
	q.URL.Scheme, q.URL.Host = u.Scheme, u.Host
	return http.DefaultTransport.RoundTrip(q)
}

func TestSend(t *testing.T) {
	var q url.Values
	var h http.Header
	var body []byte
	answer, code := `{"errcode":0,"errmsg":"ok"}`, 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, h = r.URL.Query(), r.Header
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	s := NewSender("https://gw.example", 2*time.Second)
	s.Client.Transport = rewrite{srv.URL}
	s.Now = func() time.Time { return time.UnixMilli(1_800_000_000_123) }
	n := []Notice{{Status: Firing, Rule: RuleAttack, Key: "k", Title: "标题", Detail: "说明", StartedAt: 1_800_000_000}}
	ctx := context.Background()

	if err := s.Send(ctx, KindDingTalk, Target{ding, "SECabc"}, n); err != nil {
		t.Fatal(err)
	}
	if q.Get("access_token") != "TOKEN123" || q.Get("timestamp") != "1800000000123" ||
		q.Get("sign") != base64.StdEncoding.EncodeToString(sign("SECabc", "1800000000123\nSECabc")) {
		t.Fatalf("dingtalk query %v", q)
	}
	if !strings.Contains(string(body), `"msgtype":"text"`) || !strings.Contains(string(body), "BotGuard 告警") {
		t.Fatalf("dingtalk body %s", body)
	}
	answer = `{"code":0,"msg":"success"}`
	if err := s.Send(ctx, KindFeishu, Target{feishu, "sec"}, n); err != nil {
		t.Fatal(err)
	}
	var f struct{ Timestamp, Sign, Msg_type string }
	if json.Unmarshal(body, &f) != nil || f.Timestamp != "1800000000" || f.Msg_type != "text" ||
		f.Sign != base64.StdEncoding.EncodeToString(sign("1800000000\nsec", "")) {
		t.Fatalf("feishu %s", body)
	}
	answer = "" // a webhook may answer anything
	if err := s.Send(ctx, KindWebhook, Target{"https://hook.example/x", "sec"}, n); err != nil {
		t.Fatal(err)
	}
	if h.Get("X-BotGuard-Signature") != hex.EncodeToString(sign("sec", h.Get("X-BotGuard-Timestamp")+"\n"+string(body))) {
		t.Fatal("webhook signature")
	}
	var w struct{ Alerts []Notice }
	if json.Unmarshal(body, &w) != nil || len(w.Alerts) != 1 || w.Alerts[0] != n[0] {
		t.Fatalf("webhook %s", body)
	}

	// Refusals come with HTTP 200, and no error may carry the token.
	for _, c := range []struct {
		code         int
		answer, want string
	}{{200, `{"errcode":310000,"errmsg":"sign not match"}`, "310000"}, {200, `{"code":19021,"msg":"sign match fail"}`, "19021"},
		{200, `<html>`, "无法识别"}, {500, ``, "HTTP 500"}, {302, ``, "HTTP 302"}} {
		code, answer = c.code, c.answer
		err := s.Send(ctx, KindDingTalk, Target{ding, ""}, n)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%d %s: %v", c.code, c.answer, err)
		}
	}
	srv.Close()
	if err := s.Send(ctx, KindDingTalk, Target{ding, ""}, n); err == nil || strings.Contains(err.Error(), "TOKEN") {
		t.Fatalf("transport error: %v", err)
	}
}

func TestTextStaysShort(t *testing.T) {
	var n []Notice
	for range 50 {
		n = append(n, Notice{Status: Firing, Title: strings.Repeat("应用", 100), Detail: strings.Repeat("说明", 500), StartedAt: 1})
	}
	s := Text(strings.Repeat("长", 300), n)
	if len(s) > 2048 || !utf8.ValidString(s) || !strings.Contains(s, "另有") {
		t.Fatalf("%d bytes: %s", len(s), s)
	}
	if r := Text("", []Notice{{Status: Resolved, Title: "x", StartedAt: 0, EndedAt: 5400}}); !strings.HasPrefix(r, "BotGuard 恢复") || !strings.Contains(r, "1 小时 30 分钟") {
		t.Fatal(r)
	}
}
