package adminweb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/dkeepersun/BotGuard/internal/service/alert"
)

func TestAlertsPage(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	hits := 0
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer hook.Close()
	addr := hook.URL + "/hook/TOKEN123"

	token := b.csrf("/alerts")
	save := func(f url.Values) string {
		f.Set("_csrf", token)
		b.post("/alerts/save", f)
		_, body := b.get("/alerts")
		return body
	}
	if body := save(url.Values{"name": {"运维群"}, "kind": {"dingtalk"}, "url": {addr}, "rules": alert.Rules}); !strings.Contains(body, "oapi.dingtalk.com") {
		t.Fatal("wrong address accepted")
	}
	// Loopback webhook addresses are rejected by default (AllowPrivateWebhook=false).
	if body := save(url.Values{"name": {"运维群"}, "kind": {"webhook"}, "url": {addr}, "secret": {"SIGNKEY"}, "rules": alert.Rules}); !strings.Contains(body, "本机或内网") {
		t.Fatalf("private webhook accepted by default: %.400s", body)
	}
	e.web.Alerts.AllowPrivateWebhook = true
	e.web.Alerts.Sender.SetAllowPrivate(true)
	body := save(url.Values{"name": {"运维群"}, "kind": {"webhook"}, "url": {addr}, "secret": {"SIGNKEY"}, "rules": alert.Rules})
	if !strings.Contains(body, "渠道已添加") || !strings.Contains(body, "运维群") || strings.Contains(body, "TOKEN123") || strings.Contains(body, "SIGNKEY") {
		t.Fatal("channel page")
	}
	b.post("/alerts/1/test", url.Values{"_csrf": {token}})
	if _, body := b.get("/alerts"); hits != 1 || !strings.Contains(body, "测试消息已发送") {
		t.Fatalf("test message: %d", hits)
	}
	for range 5 {
		b.post("/alerts/1/test", url.Values{"_csrf": {token}})
	}
	if _, body := b.get("/alerts"); hits != 5 || !strings.Contains(body, "测试太频繁") {
		t.Fatalf("test limit: %d", hits)
	}
	if body := save(url.Values{"id": {"1"}, "name": {"值班群"}, "rules": {"attack"}, "enabled": {"1"}}); !strings.Contains(body, "值班群") {
		t.Fatal("edit")
	}
	b.post("/alerts/1/status", url.Values{"_csrf": {token}, "enabled": {"0"}})
	if _, body := b.get("/audit"); !strings.Contains(body, "停用告警渠道") || !strings.Contains(body, "通用 Webhook") || strings.Contains(body, "TOKEN123") {
		t.Fatal("audit")
	}
	b.post("/alerts/1/delete", url.Values{"_csrf": {token}})
	if c, err := e.web.Alerts.Channels.List(context.Background()); err != nil || len(c) != 0 {
		t.Fatalf("delete: %v %v", c, err)
	}
	// Addresses are credentials: operators neither see nor change them.
	op := e.signIn("ops", "operator")
	if resp, _ := op.get("/alerts"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("operator page: %d", resp.StatusCode)
	}
	if resp, _ := op.post("/alerts/save", url.Values{"_csrf": {op.csrf("/profile")}, "name": {"x"}, "kind": {"webhook"}, "url": {addr}, "rules": alert.Rules}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("operator save: %d", resp.StatusCode)
	}
}
