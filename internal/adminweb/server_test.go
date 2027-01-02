package adminweb

import (
	"context"
	"html"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/logic"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/alert"
	"github.com/dkeepersun/BotGuard/internal/service/password"
	"github.com/dkeepersun/BotGuard/internal/service/risk"
	"github.com/dkeepersun/BotGuard/internal/service/sealer"
	"github.com/dkeepersun/BotGuard/internal/store"
	"github.com/dkeepersun/BotGuard/internal/testdb"
	"github.com/dkeepersun/BotGuard/internal/webui"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/rest/router"
)

func TestEmbeddedAssets(t *testing.T) {
	for _, path := range []string{"component/pear/pear.js", "component/layui/layui.js", "admin/css/console.css", "admin/js/console.js", "admin/js/shell.js"} {
		w := httptest.NewRecorder()
		webui.StaticHandler().ServeHTTP(w, httptest.NewRequest("GET", "/static/"+path, nil))
		if w.Code != 200 || w.Body.Len() == 0 {
			t.Fatalf("missing asset %s", path)
		}
	}
}

type env struct {
	t       *testing.T
	srv     *httptest.Server
	console *logic.Console
	stats   *repository.Stats
	health  *repository.HealthStore
	apps    *repository.AppAdmin
	web     *Server
	db      *store.DB
}

func newEnv(t *testing.T) *env {
	t.Helper()
	old := password.Iterations
	password.Iterations = 1000
	t.Cleanup(func() { password.Iterations = old })
	_, conn := testdb.Open(t)
	mr := miniredis.RunT(t)
	rds := redis.New(mr.Addr(), redis.WithIdentity())
	seal, err := sealer.New("k1:" + strings.Repeat("A", 43) + "=")
	if err != nil {
		t.Fatal(err)
	}
	repo := repository.NewAppAdmin(conn)
	console := &logic.Console{Admins: repository.NewAdmins(conn), Audit: repo, Sessions: repository.NewSessions(rds, 30*time.Minute, 8*time.Hour),
		Limiter: repository.NewRateLimiter(rds), Redis: rds, Sealer: seal, Now: time.Now}
	stats := repository.NewStats(rds)
	health := repository.NewHealthStore(rds)
	web := &Server{Console: console, Apps: &logic.AppAdmin{Repo: repo, Sealer: seal, Now: time.Now}, Repo: repo, Stats: stats, Health: health,
		Events: repository.NewEventLog(conn), EventDays: 30,
		Checks:         func(context.Context) []Check { return []Check{{Name: "MySQL", OK: true}, {Name: "Redis", OK: true}} },
		PublicEndpoint: "https://gw.example", SessionTTL: 8 * time.Hour, Info: map[string]string{"KEK": "k1"}}
	web.AlertsOn = true
	web.Alerts = &logic.Alerts{Channels: repository.NewAlertChannels(conn), Store: repository.NewAlertStore(rds), Health: health,
		State: repository.NewState(rds), Apps: repo, Sealer: seal, Sender: alert.NewSender("https://gw.example", 2*time.Second), Now: time.Now,
		Interval: 30 * time.Second, Remind: 6 * time.Hour, RedisName: "Redis",
		Checks: func(context.Context) []logic.Dependency { return []logic.Dependency{{Name: "Redis", OK: true}} }}
	rs := rest.MustNewServer(rest.RestConf{Host: "127.0.0.1", Port: 0})
	if err := web.Register(rs); err != nil {
		t.Fatal(err)
	}
	r := router.NewRouter()
	for _, route := range rs.Routes() {
		if err := r.Handle(route.Method, route.Path, route.Handler); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, console: console, stats: stats, health: health, apps: repo, web: web, db: conn}
}

type browser struct {
	t       *testing.T
	base    string
	client  *http.Client
	referer string
}

func (e *env) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: e.t, base: e.srv.URL, client: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (b *browser) do(method, path string, form url.Values, origin string) (*http.Response, string) {
	b.t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req, _ := http.NewRequest(method, b.base+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if b.referer != "" {
		req.Header.Set("Referer", b.base+b.referer)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp, sb.String()
}

func (b *browser) get(path string) (*http.Response, string) { return b.do("GET", path, nil, "") }

func (b *browser) post(path string, form url.Values) (*http.Response, string) {
	return b.do("POST", path, form, b.base)
}

var csrfRe = regexp.MustCompile(`name="_csrf" value="([^"]+)"`)

func (b *browser) csrf(page string) string {
	_, body := b.get(page)
	b.referer = page
	m := csrfRe.FindStringSubmatch(body)
	if m == nil {
		b.t.Fatalf("no csrf on %s", page)
	}
	return m[1]
}

func (b *browser) login(user, pw string) {
	b.t.Helper()
	resp, body := b.post("/login", url.Values{"username": {user}, "password": {pw}, "next": {"/"}})
	if resp.StatusCode != http.StatusSeeOther {
		b.t.Fatalf("login %s: %d %s", user, resp.StatusCode, body)
	}
}

func TestConsoleEndToEnd(t *testing.T) {
	e := newEnv(t)
	ctx := repository.WithActor(context.Background(), "cli:test", "")
	pw, err := e.console.CreateAdmin(ctx, nil, "", "root", "根", logic.RoleOwner)
	if err != nil {
		t.Fatal(err)
	}
	b := e.browser()

	// Signed out: pages redirect to the login form with a safe next.
	if resp, _ := b.get("/console"); resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/login?next=%2Fconsole") {
		t.Fatalf("signed out: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, body := b.get("/login")
	if resp.StatusCode != 200 || !strings.Contains(body, "登录管理后台") || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'self'") ||
		strings.Contains(resp.Header.Get("Content-Security-Policy"), "unsafe-eval") {
		t.Fatalf("login page: %d", resp.StatusCode)
	}
	if resp, body := b.post("/login", url.Values{"username": {"root"}, "password": {"wrong"}}); resp.StatusCode != 401 || !strings.Contains(body, "用户名或密码错误") {
		t.Fatalf("bad password: %d", resp.StatusCode)
	}
	// A cross-site login post is refused outright.
	if resp, _ := b.do("POST", "/login", url.Values{"username": {"root"}, "password": {pw}}, "https://evil.example"); resp.StatusCode != 403 {
		t.Fatalf("cross-site login: %d", resp.StatusCode)
	}
	b.login("root", pw)

	// A generated password must be changed before anything else.
	if resp, _ := b.get("/apps"); resp.Header.Get("Location") != "/profile?force=1" {
		t.Fatalf("forced change: %s", resp.Header.Get("Location"))
	}
	token := b.csrf("/profile?force=1")
	if resp, _ := b.post("/profile/password", url.Values{"_csrf": {token}, "current": {pw}, "new": {"Strong-Pass-2026"}, "confirm": {"Strong-Pass-2026"}}); resp.Header.Get("Location") != "/login" {
		t.Fatalf("password change: %s", resp.Header.Get("Location"))
	}
	b.login("root", "Strong-Pass-2026")

	// Every page renders for the owner.
	for _, page := range []string{"/", "/console", "/apps", "/stats", "/stats?range=7d", "/stats?range=30d", "/events", "/events/history", "/events/history?from=&level=high&reason=CDP&after=1-2",
		"/signals", "/signals?range=7d", "/health", "/preview", "/audit", "/admins", "/profile", "/system", "/alerts", "/menus", "/pear-config"} {
		if resp, body := b.get(page); resp.StatusCode != 200 || strings.Contains(body, "页面渲染失败") {
			t.Fatalf("%s: %d %.300s", page, resp.StatusCode, body)
		}
	}
	// The health page shows a gateway's minute and its anomaly.
	minute := time.Now().Truncate(time.Minute).Add(-time.Minute).Unix()
	if err := e.health.Put(context.Background(), repository.HealthMinute{At: minute, Instance: "gw-1:8090",
		Requests: map[string]int64{"challenges": 40}, Codes: map[string]int64{"UNAVAILABLE": 2}, Goroutines: 30, HeapMB: 12},
		[]repository.HealthAnomaly{{At: minute, Instance: "gw-1:8090", Kind: repository.AnomalyUnavailable, Detail: "返回 503 共 2 次"}}); err != nil {
		t.Fatal(err)
	}
	if _, body := b.get("/health"); !strings.Contains(body, "gw-1:8090") || !strings.Contains(body, "返回 503 共 2 次") || !strings.Contains(body, "服务不可用") {
		t.Fatalf("health page: %.500s", body)
	}

	// Create an app; it starts with the login action. The list comes back
	// and opens the new app in a tab of its own.
	token = b.csrf("/apps")
	resp, _ = b.post("/apps/create", url.Values{"_csrf": {token}, "name": {"商城"}, "remark": {"主站"}})
	loc := resp.Header.Get("Location")
	if !strings.HasPrefix(loc, "/apps?open=app_") {
		t.Fatalf("create: %d %s", resp.StatusCode, loc)
	}
	key := strings.TrimPrefix(loc, "/apps?open=")
	if _, body := b.get(loc); !strings.Contains(body, `data-auto-open href="/apps/`+key+`" data-tab-open="app-`+key+`"`) {
		t.Fatal("new app not opened")
	}
	b.post("/apps/create", url.Values{"_csrf": {token}, "name": {"论坛"}})
	_, body = b.get("/apps/" + key)
	for _, want := range []string{
		"商城", key, "https://gw.example/sdk/v1/load.js", "还没有允许来源", "login", "data-app-switch", "论坛",
		"@botguard/node", "{ appKey: '" + key + "' }", "!res.passed", "res.stepUp()",
		`pip install "botguard @ git+https://github.com/dkeepersun/BotGuard.git@v0.10.0#subdirectory=packages/python"`, "from botguard import Client", "app_key='" + key + "'", "if not res.passed:", "res.step_up()",
		`id="sn-java"`, "后端 · Java SDK",
		`BotGuardClient.builder("https://gw.example", System.getenv("BOTGUARD_SECRET_ID"), System.getenv("BOTGUARD_SECRET_KEY")).appKey("` + key + `").build()`,
		`VerifyResult res = client.verifyToken(token, "login");`, "!res.isPassed()", "res.stepUp() != null",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("app page missing %q", want)
		}
	}
	// A failed action returns to the page it came from, with the message.
	b.referer = "/apps/" + key + "?tab=origins"
	if resp, _ := b.post("/apps/"+key+"/origins/add", url.Values{"_csrf": {token}, "origin": {"https://shop.example/path"}}); resp.Header.Get("Location") != "/apps/"+key+"?tab=origins" {
		t.Fatalf("failed action went to %q", resp.Header.Get("Location"))
	}
	if _, body := b.get("/apps/" + key + "?tab=origins"); !strings.Contains(body, "不能带路径") {
		t.Fatal("error flash missing")
	}
	// Forms without the CSRF token are refused.
	if resp, _ := b.post("/apps/"+key+"/origins/add", url.Values{"origin": {"https://shop.example"}}); resp.StatusCode != 403 {
		t.Fatalf("no csrf: %d", resp.StatusCode)
	}
	b.post("/apps/"+key+"/origins/add", url.Values{"_csrf": {token}, "origin": {"https://shop.example"}})
	b.post("/apps/"+key+"/actions/save", url.Values{"_csrf": {token}, "action": {"pay"}, "enabled": {"1"}, "mode": {"interactive"},
		"kinds": {"rotate", "click_shape"}, "puzzles": {"8"}, "difficulty": {"4000"}})
	_, body = b.get("/apps/" + key + "?tab=actions")
	if !strings.Contains(body, "https://shop.example") || !strings.Contains(body, "旋转对齐") || !strings.Contains(body, "4,000") {
		t.Fatalf("origin/action not shown")
	}
	if strings.Contains(body, "页面可指定题型") || !strings.Contains(body, `data-fill-client-select="0"`) {
		t.Fatal("page selection must default to off")
	}
	b.post("/apps/"+key+"/actions/save", url.Values{"_csrf": {token}, "action": {"pay"}, "enabled": {"1"}, "mode": {"interactive"},
		"kinds": {"rotate", "click_shape"}, "client_select": {"1"}, "require_intent": {"1"}, "durable_consume": {"1"}, "puzzles": {"8"}, "difficulty": {"4000"}})
	if _, body = b.get("/apps/" + key + "?tab=actions"); !strings.Contains(body, "页面可指定题型") || !strings.Contains(body, `data-fill-client-select="1"`) ||
		!strings.Contains(body, "强制业务意图绑定") || !strings.Contains(body, "持久化防双花账本") ||
		!strings.Contains(body, `data-fill-require-intent="1"`) || !strings.Contains(body, `data-fill-durable-consume="1"`) {
		t.Fatal("action switches not saved or badges missing")
	}
	// The secret key is shown once, in a dialog over the app's secrets tab.
	resp, body = b.post("/apps/"+key+"/secrets/create", url.Values{"_csrf": {token}, "ttl_days": {"0"}})
	m := regexp.MustCompile(`id="skey">([A-Za-z0-9_-]{20,})<`).FindStringSubmatch(body)
	if resp.StatusCode != 200 || m == nil || !strings.Contains(body, `id="dlg-reveal" data-autoshow data-locked`) || !strings.Contains(body, "密钥对已创建") {
		t.Fatalf("secret dialog: %d", resp.StatusCode)
	}
	_, detail := b.get("/apps/" + key + "?tab=secrets")
	if strings.Contains(detail, m[1]) {
		t.Fatal("secret key shown again")
	}

	// Statistics written by the gateway show up.
	app, _ := e.apps.AppDetail(context.Background(), key)
	_ = e.stats.Record(context.Background(), app.ID, time.Now(), []string{"issue", "issue:rotate", "solve", "solve_ok", "solve_ok:rotate"},
		&repository.Event{Type: "solve", Action: "pay", Kind: "rotate", Result: "pass", At: time.Now().UnixMilli()})
	if _, body := b.get("/api/events"); !strings.Contains(body, `"kind":"旋转对齐"`) {
		t.Fatalf("events api: %s", body)
	}
	if _, body := b.get("/console"); !strings.Contains(body, "100.0%") {
		t.Fatal("dashboard pass rate missing")
	}
	// The queued event reaches the database and the history search; the
	// signal page shows the combinations.
	sync := &repository.EventSync{Stats: e.stats, Log: e.web.Events, Batch: 10, PassLimit: 10,
		Apps: func(context.Context) ([]int64, error) { return []int64{app.ID}, nil }}
	if n, err := sync.Once(context.Background()); err != nil || n != 1 {
		t.Fatalf("sync %d %v", n, err)
	}
	if _, body := b.get("/events/history?app=" + key + "&result=pass&kind=rotate"); !strings.Contains(body, "旋转对齐") || !strings.Contains(body, "保留 30 天") {
		t.Fatalf("history: %.300s", body)
	}
	if _, body := b.get("/events/history?result=ANSWER_INVALID"); !strings.Contains(body, "没有匹配的事件") {
		t.Fatal("history filter")
	}
	if _, body := b.get("/api/preview?kind=rotate"); !strings.Contains(body, `"disc":"data:image/png;base64,`) {
		t.Fatal("rotate preview")
	}

	// New actions start without the kinds that need widget 0.3.0; once an
	// outdated widget calls the app, the actions tab warns, and flags an
	// action offering those kinds.
	_, body = b.get("/apps/" + key + "?tab=actions")
	if !strings.Contains(body, `data-fill-kinds="`+strings.Join(domain.DefaultKinds, ",")+`"`) || strings.Contains(body, "仍有旧版浏览器组件") {
		t.Fatal("new action defaults or premature warning")
	}
	b.post("/apps/"+key+"/actions/save", url.Values{"_csrf": {token}, "action": {"pay"}, "enabled": {"1"}, "mode": {"interactive"},
		"kinds": {"rotate", "clock"}, "puzzles": {"8"}, "difficulty": {"4000"}})
	_ = e.stats.Record(context.Background(), app.ID, time.Now(), []string{logic.FieldWidgetOutdated, logic.FieldWidgetCurrent, logic.FieldWidgetCurrent, logic.FieldWidgetCurrent}, nil)
	_, body = b.get("/apps/" + key + "?tab=actions")
	if !strings.Contains(body, "仍有旧版浏览器组件") || !strings.Contains(body, "25.0%") || strings.Count(body, "含新题型，旧版组件会失败") != 1 {
		t.Fatalf("outdated widget warning: %.300s", body)
	}
	// The signal page rates against every issue that carried signals: the
	// four counted above and two more here.
	_ = e.stats.Record(context.Background(), app.ID, time.Now(), []string{logic.FieldWidgetCurrent, logic.FieldWidgetCurrent,
		logic.FieldCombo + ":" + risk.ComboTamperedNoWebdriver, logic.FieldCombo + ":" + risk.ComboCanvasNoWebdriver,
		logic.FieldComboAny, "reason:" + risk.ReasonNativeTampered, "reason:" + risk.ReasonMediaMismatch, "reason:" + risk.ReasonCanvasTampered, repository.FieldEventsDropped}, nil)
	_, signalsBody := b.get("/signals")
	for _, want := range []string{
		"原生函数被改写，webdriver 却为 false",
		"Canvas 被改写但无 WebDriver",
		"媒体与屏幕特征矛盾",
		"Canvas 读数被篡改",
		"16.7%",
	} {
		if !strings.Contains(signalsBody, want) {
			t.Fatalf("signals page missing %q: %.500s", want, signalsBody)
		}
	}
	if _, body := b.get("/events/history"); !strings.Contains(body, "有 1 条事件没能写入数据库") {
		t.Fatal("dropped events not shown")
	}

	// Policy tab: custom risk thresholds and IP/CIDR allow/block list management.
	token = b.csrf("/apps/" + key + "?tab=policy")
	if resp, _ := b.post("/apps/"+key+"/risk", url.Values{"_csrf": {token}, "risk_medium": {"80"}, "risk_high": {"40"}}); resp.Header.Get("Location") != "/apps/"+key+"?tab=policy" {
		t.Fatalf("invalid risk redirect: %s", resp.Header.Get("Location"))
	}
	if resp, _ := b.post("/apps/"+key+"/risk", url.Values{"_csrf": {token}, "risk_medium": {"25"}, "risk_high": {"65"}}); resp.Header.Get("Location") != "/apps/"+key+"?tab=policy" {
		t.Fatalf("save risk redirect: %s", resp.Header.Get("Location"))
	}
	if resp, _ := b.post("/apps/"+key+"/lists/add", url.Values{"_csrf": {token}, "ip": {"203.0.113.9"}, "effect": {"block"}, "ttl_hours": {"24"}, "remark": {"恶意节点"}}); resp.Header.Get("Location") != "/apps/"+key+"?tab=policy" {
		t.Fatalf("add list redirect: %s", resp.Header.Get("Location"))
	}
	if resp, _ := b.post("/apps/"+key+"/lists/add", url.Values{"_csrf": {token}, "ip": {"198.51.100.7/24"}, "effect": {"allow"}, "remark": {"办公网"}}); resp.Header.Get("Location") != "/apps/"+key+"?tab=policy" {
		t.Fatalf("add allow list redirect: %s", resp.Header.Get("Location"))
	}
	// Missing CSRF on policy routes must be refused with 403.
	if resp, _ := b.post("/apps/"+key+"/lists/add", url.Values{"ip": {"192.0.2.1"}, "effect": {"block"}}); resp.StatusCode != 403 {
		t.Fatalf("list add without csrf: %d", resp.StatusCode)
	}
	if resp, _ := b.post("/apps/"+key+"/risk", url.Values{"risk_medium": {"20"}, "risk_high": {"60"}}); resp.StatusCode != 403 {
		t.Fatalf("risk save without csrf: %d", resp.StatusCode)
	}
	_, policyBody := b.get("/apps/" + key + "?tab=policy")
	for _, want := range []string{"名单与风控", `value="25"`, `value="65"`, "203.0.113.9/32", "198.51.100.0/24", "恶意节点", "办公网"} {
		if !strings.Contains(policyBody, want) {
			t.Fatalf("policy tab missing %q", want)
		}
	}
	b.post("/apps/"+key+"/lists/remove", url.Values{"_csrf": {token}, "cidr": {"203.0.113.9/32"}})
	_, policyBody = b.get("/apps/" + key + "?tab=policy")
	if !strings.Contains(policyBody, "已移除名单规则 203.0.113.9/32") || strings.Contains(policyBody, `value="203.0.113.9/32"`) {
		t.Fatal("removed cidr still shown in policy table")
	}

	// Policy snapshots & one-click rollback on /apps/:key?tab=policy.
	if resp, _ := b.post("/apps/"+key+"/policy/snapshots/save", url.Values{"note": {"无CSRF"}}); resp.StatusCode != 403 {
		t.Fatalf("snapshot save without csrf: %d", resp.StatusCode)
	}
	if resp, _ := b.do("POST", "/apps/"+key+"/policy/snapshots/save", url.Values{"_csrf": {token}, "note": {"跨站"}}, "https://evil.example"); resp.StatusCode != 403 {
		t.Fatalf("cross-origin snapshot save: %d", resp.StatusCode)
	}
	if resp, _ := b.post("/apps/"+key+"/policy/snapshots/save", url.Values{"_csrf": {token}, "note": {"大促前基线"}}); resp.Header.Get("Location") != "/apps/"+key+"?tab=policy" {
		t.Fatalf("snapshot save redirect: %s", resp.Header.Get("Location"))
	}
	_, policyBody = b.get("/apps/" + key + "?tab=policy")
	for _, want := range []string{"策略版本快照与回滚", "大促前基线", "#1", "一键回滚"} {
		if !strings.Contains(policyBody, want) {
			t.Fatalf("snapshot table missing %q", want)
		}
	}
	// Mutate risk thresholds, then one-click rollback to snapshot #1.
	b.post("/apps/"+key+"/risk", url.Values{"_csrf": {token}, "risk_medium": {"0"}, "risk_high": {"0"}})
	if resp, _ := b.post("/apps/"+key+"/policy/snapshots/rollback", url.Values{"snapshot_id": {"1"}}); resp.StatusCode != 403 {
		t.Fatalf("snapshot rollback without csrf: %d", resp.StatusCode)
	}
	if resp, _ := b.post("/apps/"+key+"/policy/snapshots/rollback", url.Values{"_csrf": {token}, "snapshot_id": {"1"}}); resp.Header.Get("Location") != "/apps/"+key+"?tab=policy" {
		t.Fatalf("snapshot rollback redirect: %s", resp.Header.Get("Location"))
	}
	_, policyBody = b.get("/apps/" + key + "?tab=policy")
	for _, want := range []string{"已回滚到快照 #1", `value="25"`, `value="65"`, "回滚前自动快照"} {
		if !strings.Contains(policyBody, want) {
			t.Fatalf("after rollback policy tab missing %q", want)
		}
	}

	// The audit log has the whole story, and no secret.
	_, body = b.get("/audit")
	for _, want := range []string{"创建应用", "添加来源", "保存策略", "修改风险阈值", "添加名单规则", "移除名单规则", "保存策略快照", "回滚策略快照", "创建密钥对", "修改密码", "登录失败"} {
		if !strings.Contains(body, want) {
			t.Errorf("audit missing %s", want)
		}
	}
	if strings.Contains(body, m[1]) || strings.Contains(body, "Strong-Pass") {
		t.Fatal("secret in audit page")
	}

	// A viewer can look but not touch.
	token = b.csrf("/admins")
	resp, body = b.post("/admins/create", url.Values{"_csrf": {token}, "username": {"viewer1"}, "role": {"viewer"}})
	vp := regexp.MustCompile(`id="pw">([^<]+)<`).FindStringSubmatch(body)
	if resp.StatusCode != 200 || vp == nil || !strings.Contains(body, `id="dlg-reveal"`) || !strings.Contains(body, `data-form-action="/admins/`) {
		t.Fatalf("create viewer: %d", resp.StatusCode)
	}
	vp[1] = html.UnescapeString(vp[1])
	v := e.browser()
	v.login("viewer1", vp[1])
	vt := v.csrf("/profile?force=1")
	v.post("/profile/password", url.Values{"_csrf": {vt}, "current": {vp[1]}, "new": {"Viewer-Pass-2026"}, "confirm": {"Viewer-Pass-2026"}})
	v.login("viewer1", "Viewer-Pass-2026")
	if resp, _ := v.get("/apps/" + key); resp.StatusCode != 200 {
		t.Fatalf("viewer view: %d", resp.StatusCode)
	}
	if resp, _ := v.get("/admins"); resp.StatusCode != 403 {
		t.Fatalf("viewer admins: %d", resp.StatusCode)
	}
	if resp, _ := v.get("/audit"); resp.StatusCode != 403 {
		t.Fatalf("viewer audit: %d", resp.StatusCode)
	}
	vt = v.csrf("/profile")
	if resp, _ := v.post("/apps/"+key+"/secrets/create", url.Values{"_csrf": {vt}}); resp.StatusCode != 403 {
		t.Fatalf("viewer secret create: %d", resp.StatusCode)
	}
	if resp, _ := v.post("/apps/"+key+"/risk", url.Values{"_csrf": {vt}, "risk_medium": {"20"}, "risk_high": {"60"}}); resp.StatusCode != 403 {
		t.Fatalf("viewer risk save: %d", resp.StatusCode)
	}
	if resp, _ := v.post("/apps/"+key+"/lists/add", url.Values{"_csrf": {vt}, "ip": {"203.0.113.1"}, "effect": {"block"}}); resp.StatusCode != 403 {
		t.Fatalf("viewer list add: %d", resp.StatusCode)
	}
	if resp, _ := v.post("/apps/"+key+"/lists/remove", url.Values{"_csrf": {vt}, "cidr": {"198.51.100.0/24"}}); resp.StatusCode != 403 {
		t.Fatalf("viewer list remove: %d", resp.StatusCode)
	}
	if resp, _ := v.post("/apps/"+key+"/policy/snapshots/save", url.Values{"_csrf": {vt}, "note": {"viewer"}}); resp.StatusCode != 403 {
		t.Fatalf("viewer snapshot save: %d", resp.StatusCode)
	}
	if resp, _ := v.post("/apps/"+key+"/policy/snapshots/rollback", url.Values{"_csrf": {vt}, "snapshot_id": {"1"}}); resp.StatusCode != 403 {
		t.Fatalf("viewer snapshot rollback: %d", resp.StatusCode)
	}
	if _, body := v.get("/menus"); strings.Contains(body, "/admins") || strings.Contains(body, "/audit") {
		t.Fatal("viewer menu shows admin pages")
	}

	// Logging out ends the session.
	token = b.csrf("/profile")
	b.post("/logout", url.Values{"_csrf": {token}})
	if resp, _ := b.get("/console"); resp.StatusCode != http.StatusSeeOther {
		t.Fatal("still signed in after logout")
	}
}

// Only paths on this site survive; browsers read "\" as "/" and drop tabs
// and newlines, so those count as leaving the site.
func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{
		"/apps":               "/apps",
		"/apps?open=x#y":      "/apps?open=x#y",
		"/":                   "/",
		"":                    "/",
		"https://evil.com":    "/",
		"//evil.com":          "/",
		"/\\evil.com":         "/",
		"/\t/evil.com":        "/",
		"/\n/evil.com":        "/",
		"\\\\evil.com":        "/",
		"/login?next=/apps":   "/",
		"javascript:alert(1)": "/",
	} {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSameOriginPolicy(t *testing.T) {
	e := newEnv(t)
	ctx := repository.WithActor(context.Background(), "cli:test", "")
	pw, err := e.console.CreateAdmin(ctx, nil, "", "root", "根", logic.RoleOwner)
	if err != nil {
		t.Fatal(err)
	}
	b := e.browser()

	// Headerless POST to /login (no Origin and no Sec-Fetch-Site) must be rejected with 403.
	if resp, _ := b.do("POST", "/login", url.Values{"username": {"root"}, "password": {pw}}, ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("headerless login POST: got %d, want 403", resp.StatusCode)
	}
	// Origin: null (e.g. sandboxed iframe) must also be rejected with 403.
	if resp, _ := b.do("POST", "/login", url.Values{"username": {"root"}, "password": {pw}}, "null"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("null Origin login POST: got %d, want 403", resp.StatusCode)
	}
	// Sec-Fetch-Site other than same-origin (without Origin) must be rejected with 403.
	for _, site := range []string{"cross-site", "same-site", "none"} {
		req, _ := http.NewRequest("POST", b.base+"/login", strings.NewReader(url.Values{"username": {"root"}, "password": {pw}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", site)
		resp, err := b.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("Sec-Fetch-Site=%s login POST: got %d, want 403", site, resp.StatusCode)
		}
	}
	// Sec-Fetch-Site: same-origin (without Origin) succeeds.
	req, _ := http.NewRequest("POST", b.base+"/login", strings.NewReader(url.Values{"username": {"root"}, "password": {pw}, "next": {"/"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err := b.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("Sec-Fetch-Site=same-origin login POST: got %d, want 303", resp.StatusCode)
	}

	// Headerless POST to an authenticated action is also rejected with 403.
	token := b.csrf("/profile?force=1")
	if resp, _ := b.do("POST", "/profile/password", url.Values{"_csrf": {token}, "current": {pw}, "new": {"Strong-Pass-2026"}, "confirm": {"Strong-Pass-2026"}}, ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("headerless form POST: got %d, want 403", resp.StatusCode)
	}
}

func TestMustChangePasswordBlocksWriteActions(t *testing.T) {
	e := newEnv(t)
	ctx := repository.WithActor(context.Background(), "cli:test", "")
	appKey, err := e.web.Apps.CreateApp(ctx, "现有应用", "")
	if err != nil {
		t.Fatal(err)
	}
	pw, err := e.console.CreateAdmin(ctx, nil, "", "freshroot", "新管理员", logic.RoleOwner)
	if err != nil {
		t.Fatal(err)
	}

	b := e.browser()
	b.login("freshroot", pw)
	token := b.csrf("/profile?force=1")

	// All write POST actions other than /profile/password and /logout must fail with 403.
	blocked := []struct {
		path string
		form url.Values
	}{
		{"/apps/create", url.Values{"_csrf": {token}, "name": {"绕过应用"}}},
		{"/apps/" + appKey + "/update", url.Values{"_csrf": {token}, "name": {"篡改"}}},
		{"/apps/" + appKey + "/risk", url.Values{"_csrf": {token}, "risk_medium": {"20"}, "risk_high": {"60"}}},
		{"/apps/" + appKey + "/lists/add", url.Values{"_csrf": {token}, "ip": {"203.0.113.1"}, "effect": {"block"}}},
		{"/apps/" + appKey + "/lists/remove", url.Values{"_csrf": {token}, "cidr": {"203.0.113.1/32"}}},
		{"/apps/" + appKey + "/policy/snapshots/save", url.Values{"_csrf": {token}, "note": {"bypass"}}},
		{"/apps/" + appKey + "/policy/snapshots/rollback", url.Values{"_csrf": {token}, "snapshot_id": {"1"}}},
		{"/apps/" + appKey + "/secrets/create", url.Values{"_csrf": {token}, "ttl_days": {"0"}}},
		{"/admins/create", url.Values{"_csrf": {token}, "username": {"rogue"}, "role": {"owner"}}},
		{"/alerts/save", url.Values{"_csrf": {token}, "name": {"告警"}, "kind": {"webhook"}, "url": {"https://hook.example/x"}, "rules": alert.Rules}},
		{"/profile/name", url.Values{"_csrf": {token}, "display_name": {"改名"}}},
		{"/profile/totp/begin", url.Values{"_csrf": {token}}},
		{"/system/update-check", url.Values{"_csrf": {token}}},
	}
	for _, tc := range blocked {
		resp, body := b.post(tc.path, tc.form)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "请先修改初始密码") {
			t.Fatalf("POST %s with MustChangePassword: got %d %q, want 403", tc.path, resp.StatusCode, body)
		}
	}
	// Multipart upload (s.upload -> s.form) must also fail with 403.
	if resp := b.upload("/apps/"+appKey+"/backgrounds/upload", token, map[string][]byte{"a.png": testPNG(t, 1, 800, 500)}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("upload with MustChangePassword: got %d, want 403", resp.StatusCode)
	}

	// Verify none of the blocked mutations took effect.
	if apps, err := e.apps.ListApps(ctx); err != nil || len(apps) != 1 || apps[0].Name != "现有应用" {
		t.Fatalf("apps mutated: %+v %v", apps, err)
	}
	if admins, err := e.console.Admins.List(ctx); err != nil || len(admins) != 1 {
		t.Fatalf("admins mutated: %+v %v", admins, err)
	}
	if channels, err := e.web.Alerts.Channels.List(ctx); err != nil || len(channels) != 0 {
		t.Fatalf("alert channels mutated: %+v %v", channels, err)
	}

	// POST /logout is permitted while MustChangePassword is true.
	if resp, _ := b.post("/logout", url.Values{"_csrf": {token}}); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("logout with MustChangePassword: got %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	// Log back in; POST /profile/password is permitted and clears MustChangePassword.
	b.login("freshroot", pw)
	token = b.csrf("/profile?force=1")
	if resp, _ := b.post("/profile/password", url.Values{"_csrf": {token}, "current": {pw}, "new": {"Changed-Pass-2026"}, "confirm": {"Changed-Pass-2026"}}); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("password change: got %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	b.login("freshroot", "Changed-Pass-2026")
	token = b.csrf("/apps")
	if resp, _ := b.post("/apps/create", url.Values{"_csrf": {token}, "name": {"正常应用"}}); resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/apps?open=app_") {
		t.Fatalf("create app after password change: got %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestReasonTextLabels(t *testing.T) {
	for code, want := range map[string]string{
		"WORKER_MISMATCH":        "Worker 环境不一致",
		"MEDIA_MISMATCH":         "媒体与屏幕特征矛盾",
		"CANVAS_TAMPERED":        "Canvas 读数被篡改",
		"CANVAS_NO_WEBDRIVER":    "Canvas 被改写但无 WebDriver",
		"CLIENT_HINTS_MISMATCH":  "请求头特征矛盾",
		"TLS_UA_MISMATCH":        "TLS 指纹与浏览器不符",
		"IDC_NETWORK":            "机房 / 云服务器网络",
		"UNSEALED_SIGNALS":       "信号未封装",
		"VERIFY_IP_CHANGED":      "核验网段变化",
		"IP_ALLOWLISTED":         "IP 白名单放行",
		"IP_FORBIDDEN":           "IP 已被封禁",
		"CLICK_PATH_SUSPICIOUS":  "点击轨迹异常",
		"INTENT_MISMATCH":        "业务意图不符",
		"INTENT_REQUIRED":        "缺少业务意图凭证",
		"INTENT_INVALID":         "业务意图凭证无效",
		"CHALLENGE_GRINDING":     "高频放弃重抽（挑题）",
		"SESSION_MISMATCH":       "签发与提交会话特征不符",
		"INTENT_HIGH_RATE":       "同一业务意图请求频繁",
		"INTENT_RECENT_FAILURES": "同一业务意图近期多次失败",
		"AGENT_REASONING_PAUSE":  "多模态 Agent 推理停顿",
		"DWELL_SUSPICIOUS":       "触屏按压驻留时间异常",
		"EXACT_IP_CHANGED":       "同网段内精确出口 IP 变化",
		"CRITICAL_RISK":          "极高风险（L4 临界标记）",
	} {
		if got := reasonText(code); got != want {
			t.Errorf("reasonText(%q) = %q, want %q", code, got, want)
		}
	}
}

func TestL4FortressPolicyAndPreviewAPI(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	ctx := repository.WithActor(context.Background(), "cli:test", "")
	key, err := e.web.Apps.CreateApp(ctx, "堡垒应用", "")
	if err != nil {
		t.Fatal(err)
	}
	token := b.csrf("/apps/" + key + "?tab=actions")
	resp, _ := b.post("/apps/"+key+"/actions/save", url.Values{
		"_csrf":                  {token},
		"action":                 {"transfer"},
		"enabled":                {"1"},
		"mode":                   {"adaptive"},
		"security_level":         {"fortress"},
		"kinds":                  {"slider_orbit", "trace_end", "gestalt", "shadow_anomaly", "hybrid_pop", "gabor_pop", "motion", "slit_scan", "spatial_3d"},
		"require_intent":         {"1"},
		"durable_consume":        {"1"},
		"reject_exact_ip_change": {"1"},
		"puzzles":                {"12"},
		"difficulty":             {"6000"},
	})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save fortress action: %d", resp.StatusCode)
	}
	_, body := b.get("/apps/" + key + "?tab=actions")
	for _, want := range []string{
		"堡垒模式（L4 双轮异构）",
		"精确 IP 锁定",
		`data-fill-security-level="fortress"`,
		`data-fill-reject-exact-ip-change="1"`,
		"20 种交互题",
		"曲线轨道滑块",
		"穿插丝带追踪",
		"格式塔与拓扑选格",
		"3D假影子立辨",
		"背景巨像跃出",
		"波纹圆环跃出",
		"动态迷彩跃出",
		"百叶窗狭缝透视",
		"三维空间推理",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("actions tab missing %q", want)
		}
	}
	_, auditBody := b.get("/audit?op=action.")
	for _, want := range []string{"安全等级", "堡垒（L4 双轮异构）", "精确 IP 锁定"} {
		if !strings.Contains(auditBody, want) {
			t.Fatalf("audit detail missing %q", want)
		}
	}

	// Verify /api/preview for all 9 L4 challenge kinds (including 5 Moravec 1-Tap kinds).
	for kind, expectSub := range map[string]string{
		"slider_orbit":   `"orbit":{`,
		"trace_end":      `"click":{`,
		"gestalt":        `"grid":{`,
		"shadow_anomaly": `"click":{`,
		"hybrid_pop":     `"prompt_image":"data:image/png;base64,`,
		"gabor_pop":      `"click":{`,
		"motion":         `"frames":10`,
		"slit_scan":      `"frames":12`,
		"spatial_3d":     `"click":{`,
	} {
		pr, pbody := b.get("/api/preview?kind=" + kind)
		if pr.StatusCode != 200 || !strings.Contains(pbody, expectSub) {
			t.Fatalf("preview %s: status=%d body=%.200s", kind, pr.StatusCode, pbody)
		}
	}
}
