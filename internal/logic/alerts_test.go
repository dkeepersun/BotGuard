package logic

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/alert"
	"github.com/dkeepersun/BotGuard/internal/service/sealer"
	"github.com/dkeepersun/BotGuard/internal/store"
	"github.com/dkeepersun/BotGuard/internal/testdb"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

type hook struct {
	mu   sync.Mutex
	got  []string
	fail bool
	url  string
}

func newHook(t *testing.T) *hook {
	h := &hook{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.fail {
			w.WriteHeader(500)
			return
		}
		var m struct{ Alerts []alert.Notice }
		_ = json.NewDecoder(r.Body).Decode(&m)
		for _, a := range m.Alerts {
			h.got = append(h.got, a.Status+" "+a.Key)
		}
	}))
	t.Cleanup(srv.Close)
	h.url = srv.URL
	return h
}

func (h *hook) want(t *testing.T, exp ...string) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if strings.Join(h.got, ";") != strings.Join(exp, ";") {
		t.Fatalf("got %q, want %q", h.got, exp)
	}
	h.got = nil
}

func kekOf(id, b string) string { return id + ":" + strings.Repeat(b, 43) + "=" }

type alertEnv struct {
	a    *Alerts
	mr   *miniredis.Miniredis
	rds  *redis.Redis
	now  time.Time
	deps []Dependency
	mk   func() *Alerts
}

func newAlertEnv(t *testing.T) *alertEnv {
	_, db := testdb.Open(t)
	e := &alertEnv{mr: miniredis.RunT(t), now: time.Now().Truncate(time.Minute)}
	e.rds = redis.New(e.mr.Addr(), redis.WithIdentity())
	seal, err := sealer.New(kekOf("k1", "A"))
	if err != nil {
		t.Fatal(err)
	}
	e.mk = func() *Alerts {
		return &Alerts{Channels: repository.NewAlertChannels(db), Store: repository.NewAlertStore(e.rds), Health: repository.NewHealthStore(e.rds),
			State: repository.NewState(e.rds), Apps: repository.NewAppAdmin(db), Sealer: seal,
			Sender:              alert.NewSenderWithOptions("", 2*time.Second, true),
			AllowPrivateWebhook: true,
			Checks:              func(context.Context) []Dependency { return e.deps }, RedisName: "Redis", Interval: 30 * time.Second, Remind: 6 * time.Hour,
			Now: func() time.Time { return e.now }}
	}
	e.a = e.mk()
	return e
}

// run ticks every 30 seconds for d.
func (e *alertEnv) run(d time.Duration, consoles ...*Alerts) {
	if len(consoles) == 0 {
		consoles = []*Alerts{e.a}
	}
	for end := e.now.Add(d); e.now.Before(end); {
		e.now = e.now.Add(30 * time.Second)
		for _, a := range consoles {
			a.Tick(context.Background())
		}
	}
}

func (e *alertEnv) add(t *testing.T, url string, rules ...string) {
	t.Helper()
	if len(rules) == 0 {
		rules = alert.Rules
	}
	if err := e.a.SaveChannel(context.Background(), ChannelInput{Name: "运维群", Kind: alert.KindWebhook, URL: url, Secret: "s", Rules: rules, Enabled: true}); err != nil {
		t.Fatal(err)
	}
}

func (e *alertEnv) report(t *testing.T, instance string, at time.Time, anomalies ...repository.HealthAnomaly) {
	t.Helper()
	if err := e.a.Health.Put(context.Background(), repository.HealthMinute{At: at.Unix(), Instance: instance}, anomalies); err != nil {
		t.Fatal(err)
	}
}

func TestAlertAnomalyAndAttack(t *testing.T) {
	e, h := newAlertEnv(t), newHook(t)
	e.add(t, h.url)
	ctx := context.Background()
	if err := e.a.Apps.CreateApp(ctx, "app_x", "商城", ""); err != nil {
		t.Fatal(err)
	}
	apps, _ := e.a.Apps.ListApps(ctx)
	at := e.now.Add(-time.Minute)
	e.report(t, "gw-1:8090", at, repository.HealthAnomaly{At: at.Unix(), Instance: "gw-1:8090", Kind: repository.AnomalyUnavailable, Detail: "返回 503 共 2 次"})
	for range 3 {
		if _, err := e.a.State.CountSolve(ctx, repository.SolveCount{AppID: apps[0].ID, Network: "n", Failed: true, Now: e.now, MinFailures: 1, MaxPerNetwork: 9, Hold: time.Minute}); err != nil {
			t.Fatal(err)
		}
	}
	e.a.Tick(ctx)
	h.want(t, "firing attack:app_x", "firing unavailable")
	e.mr.FastForward(2 * time.Minute) // the attack flag expires
	for range 9 {
		e.report(t, "gw-1:8090", e.now)
		e.run(time.Minute)
	}
	h.want(t, "resolved attack:app_x", "resolved unavailable")
	hist, err := e.a.Store.History(ctx, 10)
	if err != nil || len(hist) != 4 {
		t.Fatalf("history %v %v", hist, err)
	}
}

func TestAlertGatewayLost(t *testing.T) {
	e, h := newAlertEnv(t), newHook(t)
	e.add(t, h.url)
	e.report(t, "a:8090", e.now)
	e.report(t, "b:8090", e.now)
	for range 7 {
		e.report(t, "a:8090", e.now)
		e.run(time.Minute)
	}
	h.want(t, "firing gateway_lost:b:8090")
	e.report(t, "b:8090", e.now)
	for range 7 {
		e.report(t, "a:8090", e.now)
		e.report(t, "b:8090", e.now)
		e.run(time.Minute)
	}
	h.want(t, "resolved gateway_lost:b:8090")
	// A recreated container reports under a new name: nothing was lost.
	for range 8 {
		e.report(t, "a:8090", e.now)
		e.report(t, "b2:8090", e.now)
		e.run(time.Minute)
	}
	h.want(t)
	// Taken out of service: one alert, and silence once a day has passed.
	e.run(8 * time.Minute)
	h.want(t, "firing gateway_lost:a:8090", "firing gateway_lost:b2:8090")
}

func TestAlertRedisDown(t *testing.T) {
	e, h := newAlertEnv(t), newHook(t)
	e.add(t, h.url)
	other := e.mk()
	e.report(t, "a:8090", e.now)
	e.run(time.Minute, e.a, other)
	h.want(t)
	// go-zero's circuit breaker is shared by address and takes seconds of
	// real time to close, so the outage is a client for a dead address.
	use := func(addr string) {
		rds := redis.New(addr, redis.WithIdentity())
		e.a.Store, e.a.Health, e.a.State = repository.NewAlertStore(rds), repository.NewHealthStore(rds), repository.NewState(rds)
	}
	use("127.0.0.1:1")
	e.deps = []Dependency{{Name: "Redis", Detail: "无法连接"}}
	e.run(2*time.Minute, e.a)
	h.want(t, "firing dependency:Redis")
	// Long enough for every gateway to look stale: only Redis is reported.
	e.run(5*time.Minute, e.a)
	h.want(t)
	use(e.mr.Addr())
	e.deps = nil
	for range 7 {
		e.run(time.Minute, e.a)
		e.report(t, "a:8090", e.now)
	}
	h.want(t, "resolved dependency:Redis")
	hist, err := e.a.Store.History(context.Background(), 10)
	if err != nil || len(hist) != 2 || hist[1].Status != alert.Firing {
		t.Fatalf("history %+v %v", hist, err)
	}
}

// cut disconnects a from Redis; the returned func reconnects it.
func (e *alertEnv) cut(a *Alerts) func() {
	use := func(addr string) {
		rds := redis.New(addr, redis.WithIdentity())
		a.Store, a.Health, a.State = repository.NewAlertStore(rds), repository.NewHealthStore(rds), repository.NewState(rds)
	}
	use("127.0.0.1:1")
	return func() { use(e.mr.Addr()) }
}

// A console cut off from Redis alerts by itself; back again, the one that
// sends sees to the recovery.
func TestAlertHandover(t *testing.T) {
	e, h := newAlertEnv(t), newHook(t)
	e.add(t, h.url)
	other := e.mk()
	e.run(time.Minute, e.a, other)
	reconnect := e.cut(other)
	other.Checks = func(context.Context) []Dependency { return []Dependency{{Name: "Redis"}} }
	e.run(2*time.Minute, e.a, other)
	h.want(t, "firing dependency:Redis")
	reconnect()
	other.Checks = e.a.Checks
	e.run(8*time.Minute, e.a, other)
	h.want(t, "resolved dependency:Redis")
	if hist, err := e.a.Store.History(context.Background(), 10); err != nil || len(hist) != 2 {
		t.Fatalf("history %+v %v", hist, err)
	}
}

// Taking over while the database is down: the standby knows the channels,
// and a console that never read them leaves what was sent alone.
func TestAlertTakeoverWithoutDatabase(t *testing.T) {
	for _, standby := range []bool{true, false} {
		e, h := newAlertEnv(t), newHook(t)
		e.add(t, h.url)
		other := e.mk()
		e.deps = []Dependency{{Name: "MySQL"}}
		if standby {
			e.run(2*time.Minute, e.a, other)
		} else {
			e.run(2 * time.Minute)
		}
		h.want(t, "firing dependency:MySQL")
		closed, err := store.Open(store.Config{Driver: "sqlite", DataSource: filepath.Join(t.TempDir(), "gone.db")})
		if err != nil {
			t.Fatal(err)
		}
		if raw, err := closed.Raw(); err != nil || raw.Close() != nil {
			t.Fatal(err)
		}
		good := other.Channels
		other.Channels = repository.NewAlertChannels(closed)
		e.mr.FastForward(2 * time.Minute)
		e.deps = append(e.deps, Dependency{Name: "gateway"})
		e.run(2*time.Minute, other)
		if standby {
			h.want(t, "firing dependency:gateway")
		} else {
			h.want(t)
		}
		other.Channels, e.deps = good, nil
		e.run(7*time.Minute, other)
		if standby {
			h.want(t, "resolved dependency:MySQL", "resolved dependency:gateway")
		} else {
			h.want(t, "firing dependency:gateway", "resolved dependency:MySQL", "resolved dependency:gateway")
		}
	}
}

// Redis coming back empty does not bring a dead gateway back.
func TestAlertLostSurvivesFlush(t *testing.T) {
	e, h := newAlertEnv(t), newHook(t)
	e.add(t, h.url)
	e.report(t, "b:8090", e.now)
	for range 7 {
		e.report(t, "a:8090", e.now)
		e.run(time.Minute)
	}
	h.want(t, "firing gateway_lost:b:8090")
	e.mr.FlushAll()
	for range 8 {
		e.report(t, "a:8090", e.now)
		e.run(time.Minute)
	}
	h.want(t)
}

func TestAlertOneConsoleSends(t *testing.T) {
	e, h := newAlertEnv(t), newHook(t)
	e.add(t, h.url)
	other := e.mk()
	e.deps = []Dependency{{Name: "SQLite", Detail: "无法连接"}}
	e.run(3*time.Minute, e.a, other)
	h.want(t, "firing dependency:SQLite")
	// The first console stops; the other takes over knowing what was sent.
	e.mr.FastForward(2 * time.Minute)
	e.run(3*time.Minute, other)
	h.want(t)
	e.deps = nil
	e.run(6*time.Minute, other)
	h.want(t, "resolved dependency:SQLite")
}

func TestAlertRetriesAndReseals(t *testing.T) {
	e, h := newAlertEnv(t), newHook(t)
	h.fail = true
	e.add(t, h.url)
	e.deps = []Dependency{{Name: "SQLite", Detail: "无法连接"}}
	e.run(3 * time.Minute)
	h.want(t)
	st, err := e.a.Store.Load(context.Background())
	if err != nil || len(st.Deliveries) != 1 {
		t.Fatalf("%+v %v", st, err)
	}
	for _, d := range st.Deliveries {
		if d.Fails < 2 || !strings.Contains(d.Err, "HTTP 500") {
			t.Fatalf("%+v", d)
		}
	}
	h.mu.Lock()
	h.fail = false
	h.mu.Unlock()
	e.run(5 * time.Minute)
	h.want(t, "firing dependency:SQLite")

	// A new KEK takes over the saved address by itself.
	both, err := sealer.New(kekOf("k2", "B"), kekOf("k1", "A"))
	if err != nil {
		t.Fatal(err)
	}
	e.a.Sealer = both
	if err := e.a.Reseal(context.Background()); err != nil {
		t.Fatal(err)
	}
	only, _ := sealer.New(kekOf("k2", "B"))
	e.a.Sealer = only
	list, _ := e.a.Channels.List(context.Background())
	if err := e.a.TestChannel(context.Background(), list[0].ID); err != nil || list[0].KEKID != "k2" {
		t.Fatalf("%v %s", err, list[0].KEKID)
	}
	h.want(t, "firing test")
}

func TestSaveChannel(t *testing.T) {
	e, h := newAlertEnv(t), newHook(t)
	ctx := context.Background()
	for name, in := range map[string]ChannelInput{
		"no name":    {Kind: alert.KindWebhook, URL: h.url, Rules: alert.Rules},
		"no rules":   {Name: "x", Kind: alert.KindWebhook, URL: h.url},
		"line break": {Name: "x\ny", Kind: alert.KindWebhook, URL: h.url, Rules: alert.Rules},
		"bad url":    {Name: "x", Kind: alert.KindDingTalk, URL: h.url, Rules: alert.Rules},
	} {
		if err := e.a.SaveChannel(ctx, in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	e.add(t, h.url, alert.RuleAttack)
	c, err := e.a.Channels.List(ctx)
	if err != nil || len(c) != 1 || strings.Contains(string(c[0].Ciphertext), "http") || !c[0].Signed {
		t.Fatalf("%+v %v", c, err)
	}
	// Leaving the address empty keeps it.
	if err := e.a.SaveChannel(ctx, ChannelInput{ID: c[0].ID, Name: "改名", Rules: alert.Rules, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.a.TestChannel(ctx, c[0].ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.a.Channels.Get(ctx, c[0].ID); got.Name != "改名" || got.Muted != "" || got.Version != 2 {
		t.Fatalf("%+v", got)
	}
	// An edit based on an older read is refused.
	if err := e.a.Channels.Update(ctx, c[0]); err == nil {
		t.Fatal("stale update accepted")
	}
	for range maxAlertChannels - 1 {
		e.add(t, h.url)
	}
	if err := e.a.SaveChannel(ctx, ChannelInput{Name: "x", Kind: alert.KindWebhook, URL: h.url, Rules: alert.Rules}); err == nil {
		t.Fatal("over the limit")
	}
}

// Operators can rename apps: a name must not add lines to a message.
func TestAppNameIsOneLine(t *testing.T) {
	if validAppText("商城\n\n[异常] 数据库", "") == nil {
		t.Fatal("line break accepted")
	}
	if err := validAppText("商城 Shop 🛒", ""); err != nil {
		t.Fatal(err)
	}
	if got := oneLine("a\r\nb\u2028c"); got != "a  b c" {
		t.Fatalf("%q", got)
	}
}

// Redis restarts empty between two looks and the standby looks first: it
// knows as much as the console that sent.
func TestAlertFlushStandbyFirst(t *testing.T) {
	e, h := newAlertEnv(t), newHook(t)
	e.add(t, h.url)
	other := e.mk()
	e.deps = []Dependency{{Name: "MySQL"}}
	e.run(3*time.Minute, e.a, other)
	h.want(t, "firing dependency:MySQL")
	e.mr.FlushAll()
	e.run(time.Minute, other, e.a)
	e.deps = nil
	e.run(7*time.Minute, other, e.a)
	h.want(t, "resolved dependency:MySQL")
}

// One failed read on taking over must not replace the saved state.
func TestAlertFailedReadKeepsState(t *testing.T) {
	e, h := newAlertEnv(t), newHook(t)
	e.add(t, h.url)
	e.deps = []Dependency{{Name: "MySQL"}}
	e.run(2 * time.Minute)
	h.want(t, "firing dependency:MySQL")
	const key = "bg:{alert}:state"
	saved, err := e.mr.Get(key)
	if err != nil {
		t.Fatal(err)
	}
	e.mr.FastForward(2 * time.Minute)
	e.mr.Del(key)
	if _, err := e.mr.Lpush(key, "x"); err != nil { // GET fails on a list
		t.Fatal(err)
	}
	other := e.mk()
	e.run(time.Minute, other)
	e.mr.Del(key)
	_ = e.mr.Set(key, saved)
	e.deps = nil
	e.run(7*time.Minute, other)
	h.want(t, "resolved dependency:MySQL")
}

type staticResolver map[string][]netip.Addr

func (r staticResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	return r[host], nil
}

func TestAlertWebhookSSRF(t *testing.T) {
	e, h := newAlertEnv(t), newHook(t)
	e.a.AllowPrivateWebhook = false
	e.a.Sender = alert.NewSender("", 2*time.Second)
	e.a.Sender.Resolver = staticResolver{
		"private.example": {netip.MustParseAddr("10.0.0.1")},
		"loop.example":    {netip.MustParseAddr("127.0.0.1")},
		"meta.example":    {netip.MustParseAddr("169.254.169.254")},
	}
	ctx := context.Background()

	// Blocked by default at SaveChannel time.
	for _, bad := range []string{
		h.url,
		"http://127.0.0.1:9000/hook",
		"http://localhost:9000/hook",
		"http://api.localhost/hook",
		"http://10.0.0.1/hook",
		"http://192.168.1.1/hook",
		"http://100.64.0.1/hook",
		"http://[::1]:9000/hook",
		"http://169.254.169.254/latest/meta-data/",
	} {
		err := e.a.SaveChannel(ctx, ChannelInput{Name: "运维群", Kind: alert.KindWebhook, URL: bad, Rules: alert.Rules, Enabled: true})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("SaveChannel(%s) with AllowPrivateWebhook=false: got %v, want ErrInvalid", bad, err)
		}
	}

	// A hostname passes SaveChannel syntax validation, but DNS resolution to private/metadata IPs is blocked at send time.
	for _, host := range []string{"private.example", "loop.example", "meta.example"} {
		if err := e.a.SaveChannel(ctx, ChannelInput{Name: host, Kind: alert.KindWebhook, URL: "http://" + host + "/hook", Rules: alert.Rules, Enabled: true}); err != nil {
			t.Fatalf("SaveChannel(%s): %v", host, err)
		}
	}
	list, err := e.a.Channels.List(ctx)
	if err != nil || len(list) != 3 {
		t.Fatalf("channels: %v %v", list, err)
	}
	for _, ch := range list {
		if err := e.a.TestChannel(ctx, ch.ID); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "本机或内网") && !strings.Contains(err.Error(), "云元数据") {
			t.Fatalf("TestChannel(%s) should be blocked: %v", ch.Name, err)
		}
	}

	// With AllowPrivateWebhook enabled, loopback works, while 169.254.169.254 stays blocked at both save and send time.
	e.a.AllowPrivateWebhook = true
	e.a.Sender.SetAllowPrivate(true)
	if err := e.a.SaveChannel(ctx, ChannelInput{Name: "metadata", Kind: alert.KindWebhook, URL: "http://169.254.169.254/latest/meta-data/", Rules: alert.Rules, Enabled: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("SaveChannel(169.254.169.254) with AllowPrivateWebhook=true: got %v, want ErrInvalid", err)
	}
	for _, ch := range list {
		if ch.Name == "meta.example" {
			if err := e.a.TestChannel(ctx, ch.ID); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "云元数据") {
				t.Fatalf("TestChannel(meta.example) with AllowPrivateWebhook=true: got %v", err)
			}
		}
	}
	if err := e.a.SaveChannel(ctx, ChannelInput{Name: "本地接收端", Kind: alert.KindWebhook, URL: h.url, Rules: alert.Rules, Enabled: true}); err != nil {
		t.Fatalf("SaveChannel(local) with AllowPrivateWebhook=true: %v", err)
	}
	list, _ = e.a.Channels.List(ctx)
	if err := e.a.TestChannel(ctx, list[len(list)-1].ID); err != nil {
		t.Fatalf("TestChannel(local) with AllowPrivateWebhook=true: %v", err)
	}
	h.want(t, "firing test")
}
