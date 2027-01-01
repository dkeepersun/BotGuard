package alert

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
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
		allowPrivate, ok  bool
	}{
		{KindDingTalk, ding, "SECx", false, true},
		{KindFeishu, feishu, "", false, true},
		{KindFeishu, "https://open.larksuite.com/open-apis/bot/v2/hook/x", "s", false, true},
		{KindWeCom, wecom, "", false, true},
		{KindWeCom, wecom, "s", false, false},
		{KindWebhook, "https://hook.example.com/alert", "s", false, true},
		{KindWebhook, "http://93.184.216.34:9000/hook", "s", false, true},
		// Private, loopback, CGNAT, benchmark and localhost are blocked by default.
		{KindWebhook, "http://127.0.0.1:9000/hook", "s", false, false},
		{KindWebhook, "http://localhost:9000/hook", "s", false, false},
		{KindWebhook, "http://hook.localhost:9000/hook", "s", false, false},
		{KindWebhook, "http://localhost./hook", "s", false, false},
		{KindWebhook, "http://10.0.0.5:9000/hook", "s", false, false},
		{KindWebhook, "http://172.16.0.1/hook", "s", false, false},
		{KindWebhook, "http://192.168.1.1/hook", "s", false, false},
		{KindWebhook, "http://100.64.0.1/hook", "s", false, false},
		{KindWebhook, "http://198.18.0.1/hook", "s", false, false},
		{KindWebhook, "http://[::1]:9000/hook", "s", false, false},
		{KindWebhook, "http://[::ffff:127.0.0.1]/hook", "s", false, false},
		{KindWebhook, "http://[fd00::1]/hook", "s", false, false},
		// Non-canonical numeric/hex IPv4 literals are rejected outright.
		{KindWebhook, "http://0177.0.0.1/hook", "", false, false},
		{KindWebhook, "http://0x7f000001/hook", "", false, false},
		{KindWebhook, "http://2130706433/hook", "", false, false},
		{KindWebhook, "http://127.1/hook", "", false, false},
		{KindWebhook, "http://0177.0.0.1/hook", "", true, false},
		// Allowed when allowPrivate is true.
		{KindWebhook, "http://127.0.0.1:9000/hook", "s", true, true},
		{KindWebhook, "http://localhost:9000/hook", "s", true, true},
		{KindWebhook, "http://10.0.0.5:9000/hook", "s", true, true},
		{KindWebhook, "http://192.168.1.1/hook", "s", true, true},
		{KindWebhook, "http://100.64.0.1/hook", "s", true, true},
		{KindWebhook, "http://[::1]:9000/hook", "s", true, true},
		{KindWebhook, "http://[fd00::1]/hook", "s", true, true},
		// Always blocked even when allowPrivate is true (cloud metadata, link-local, unspecified, multicast, broadcast).
		{KindWebhook, "http://169.254.169.254/latest/meta-data/", "", false, false},
		{KindWebhook, "http://169.254.169.254/latest/meta-data/", "", true, false},
		{KindWebhook, "http://[::ffff:169.254.169.254]/", "", true, false},
		{KindWebhook, "http://[64:ff9b::a9fe:a9fe]/", "", true, false},
		{KindWebhook, "http://[fe80::1]/hook", "", false, false},
		{KindWebhook, "http://[fe80::1]/hook", "", true, false},
		{KindWebhook, "http://[fe80::1%25lo0]/hook", "", true, false},
		{KindWebhook, "http://0.0.0.0/hook", "", true, false},
		{KindWebhook, "http://0.1.2.3/hook", "", true, false},
		{KindWebhook, "http://[::]/hook", "", true, false},
		{KindWebhook, "http://255.255.255.255/hook", "", true, false},
		{KindWebhook, "http://224.0.0.1/hook", "", true, false},
		{KindWebhook, "http://[ff02::1]/hook", "", true, false},
		{KindDingTalk, feishu, "", false, false},
		{KindDingTalk, "http://oapi.dingtalk.com/robot/send?access_token=x", "", false, false},
		{KindDingTalk, "https://oapi.dingtalk.com.evil.example/robot/send?access_token=x", "", false, false},
		{KindDingTalk, "https://oapi.dingtalk.com/robot/send", "", false, false},
		{KindFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/", "", false, false},
		{KindWebhook, "file:///etc/passwd", "", false, false},
		{KindWebhook, "https://user:pass@example.com/", "", false, false},
		{KindWebhook, "", "", false, false},
		{"sms", "https://example.com/", "", false, false},
	} {
		err := (Target{c.url, c.secret}).CheckWith(c.kind, c.allowPrivate)
		if (err == nil) != c.ok {
			t.Errorf("%s %s (allowPrivate=%v): %v", c.kind, c.url, c.allowPrivate, err)
		}
		if !c.allowPrivate {
			if err2 := (Target{c.url, c.secret}).Check(c.kind); (err2 == nil) != c.ok {
				t.Errorf("Check %s %s: %v", c.kind, c.url, err2)
			}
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

type fakeResolver struct {
	hosts map[string][]netip.Addr
	calls atomic.Int32
}

func (f *fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	f.calls.Add(1)
	if ips, ok := f.hosts[host]; ok {
		return ips, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

func TestSenderSSRFAndDNSRebinding(t *testing.T) {
	var hits atomic.Int32
	redirect := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if redirect {
			w.Header().Set("Location", "http://169.254.169.254/latest/meta-data/")
			w.WriteHeader(http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port := u.Port()

	res := &fakeResolver{hosts: map[string][]netip.Addr{
		"loop.example":      {netip.MustParseAddr("127.0.0.1")},
		"priv10.example":    {netip.MustParseAddr("10.0.0.1")},
		"priv192.example":   {netip.MustParseAddr("192.168.1.1")},
		"cgnat.example":     {netip.MustParseAddr("100.64.0.1")},
		"v6loop.example":    {netip.MustParseAddr("::1")},
		"meta.example":      {netip.MustParseAddr("169.254.169.254")},
		"v6meta.example":    {netip.MustParseAddr("fe80::1")},
		"mixed.example":     {netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("127.0.0.1")},
		"mixmeta.example":   {netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("169.254.169.254")},
		"oapi.dingtalk.com": {netip.MustParseAddr("127.0.0.1")},
	}}
	s := NewSender("https://gw.example", 2*time.Second)
	s.Resolver = res
	notices := []Notice{{Status: Firing, Rule: RuleAttack, Key: "k", Title: "标题", Detail: "说明", StartedAt: 1_800_000_000}}
	ctx := context.Background()

	// Default (AllowPrivate == false): IP literals and DNS-resolved private/loopback/metadata IPs are all blocked.
	for _, target := range []string{
		srv.URL + "/hook/SECRET",
		"http://localhost:" + port + "/hook/SECRET",
		"http://10.0.0.1:" + port + "/hook/SECRET",
		"http://192.168.1.1:" + port + "/hook/SECRET",
		"http://100.64.0.1:" + port + "/hook/SECRET",
		"http://[::1]:" + port + "/hook/SECRET",
		"http://169.254.169.254/latest/meta-data/SECRET",
		"http://loop.example:" + port + "/hook/SECRET",
		"http://priv10.example:" + port + "/hook/SECRET",
		"http://priv192.example:" + port + "/hook/SECRET",
		"http://cgnat.example:" + port + "/hook/SECRET",
		"http://v6loop.example:" + port + "/hook/SECRET",
		"http://meta.example:" + port + "/hook/SECRET",
		"http://v6meta.example:" + port + "/hook/SECRET",
		"http://mixed.example:" + port + "/hook/SECRET",
	} {
		err := s.Send(ctx, KindWebhook, Target{URL: target}, notices)
		if !errors.Is(err, ErrBlockedAddress) {
			t.Fatalf("default Send(%s): got %v, want ErrBlockedAddress", target, err)
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("error leaked URL secret: %v", err)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("blocked requests reached server: %d hits", hits.Load())
	}

	// Enable AllowPrivate: loopback/private webhooks work via single DNS lookup + direct AddrPort dial.
	s.SetAllowPrivate(true)
	if err := s.Send(ctx, KindWebhook, Target{URL: srv.URL + "/hook"}, notices); err != nil {
		t.Fatalf("AllowPrivate literal loopback: %v", err)
	}
	res.calls.Store(0)
	if err := s.Send(ctx, KindWebhook, Target{URL: "http://loop.example:" + port + "/hook"}, notices); err != nil {
		t.Fatalf("AllowPrivate resolved loopback: %v", err)
	}
	if got := res.calls.Load(); got != 1 {
		t.Fatalf("DNS lookups per dial = %d, want 1 (rebinding-proof direct IP dial)", got)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 2 webhook hits, got %d", hits.Load())
	}

	// Cloud metadata / link-local (169.254.169.254, fe80::/10) and multi-A-record metadata stay blocked even with AllowPrivate!
	for _, target := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://[::ffff:169.254.169.254]/latest/meta-data/",
		"http://meta.example:" + port + "/latest/meta-data/",
		"http://v6meta.example:" + port + "/latest/meta-data/",
		"http://mixmeta.example:" + port + "/latest/meta-data/",
	} {
		if err := s.Send(ctx, KindWebhook, Target{URL: target}, notices); !errors.Is(err, ErrBlockedAddress) {
			t.Fatalf("AllowPrivate metadata Send(%s): got %v, want ErrBlockedAddress", target, err)
		}
	}
	// Chat robot kinds stay restricted to public addresses even when AllowPrivate is true for webhooks.
	if err := s.Send(ctx, KindDingTalk, Target{URL: ding}, notices); !errors.Is(err, ErrBlockedAddress) || strings.Contains(err.Error(), "TOKEN123") {
		t.Fatalf("DingTalk resolved to loopback: %v", err)
	}
	// Redirects to metadata are never followed.
	redirect = true
	if err := s.Send(ctx, KindWebhook, Target{URL: srv.URL + "/hook"}, notices); err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("redirect to metadata: %v", err)
	}
}
