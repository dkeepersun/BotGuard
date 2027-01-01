package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/dkeepersun/BotGuard/internal/adminweb"
	"github.com/dkeepersun/BotGuard/internal/config"
	"github.com/dkeepersun/BotGuard/internal/logic"
	"github.com/dkeepersun/BotGuard/internal/migration"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/alert"
	"github.com/dkeepersun/BotGuard/internal/service/clientip"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen/photos"
	"github.com/dkeepersun/BotGuard/internal/service/sealer"
	"github.com/dkeepersun/BotGuard/internal/service/update"
	"github.com/dkeepersun/BotGuard/internal/store"
	"github.com/dkeepersun/BotGuard/internal/version"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/core/stores/sqlx"
	"github.com/zeromicro/go-zero/rest"
)

func main() {
	path := flag.String("f", "configs/admin-web.yaml", "configuration file")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("admin-web", version.String())
		return
	}
	var c config.AdminConfig
	// Secrets and DSNs come from the environment, never the YAML file.
	conf.MustLoad(*path, &c, conf.UseEnv())
	if err := c.Validate(); err != nil {
		log.Fatal(err)
	}
	// Request bodies carry passwords and CSRF tokens: never log them.
	c.Middlewares.Log = false
	c.Middlewares.Trace = false
	c.Middlewares.Breaker = false
	// Statements carry password hashes and TOTP ciphertexts.
	sqlx.DisableStmtLog()
	// Before anything logs, so file logging and its retention cover startup.
	if c.Log.ServiceName == "" {
		c.Log.ServiceName = c.Name
	}
	logx.MustSetup(c.Log)

	dbc, err := c.DB()
	if err != nil {
		log.Fatal(err)
	}
	db, err := store.Open(dbc)
	if err != nil {
		log.Fatal(err)
	}
	if _, err := migration.Prepare(context.Background(), db, func(s string) { logx.Info(s) }); err != nil {
		log.Fatal(err)
	}
	logx.Infof("database: %s %s", db.Driver, db.Name)
	rds, err := redis.NewRedis(c.Redis)
	if err != nil {
		log.Fatal(err)
	}
	seal, err := c.Sealer()
	if err != nil {
		log.Fatal(err)
	}
	ips, err := clientip.New(c.TrustedProxies)
	if err != nil {
		log.Fatal(err)
	}
	repo := repository.NewAppAdmin(db)
	idle, absolute := time.Duration(c.Session.IdleMinutes)*time.Minute, time.Duration(c.Session.AbsoluteHours)*time.Hour
	sessions := repository.NewSessions(rds, idle, absolute)
	if seal != nil {
		_, kek, err := sealer.ParseKEK(c.SecretKEK)
		if err != nil {
			log.Fatal(err)
		}
		sessions.Key = repository.SessionKey(kek)
	} else {
		logx.Alert("SecretKEK 未配置：管理后台会话记录不签名，能写 Redis 的人可以伪造登录")
	}
	console := &logic.Console{Admins: repository.NewAdmins(db), Audit: repo, Sessions: sessions,
		Limiter: repository.NewRateLimiter(rds), Redis: rds, Sealer: seal, Now: time.Now}
	latest, err := migration.Latest(db.Driver)
	if err != nil {
		log.Fatal(err)
	}

	kek := "未配置（不能创建密钥对、不能开启动态码）"
	if seal != nil {
		kek = seal.Active()
	}
	dbName := map[store.Driver]string{store.SQLite: "SQLite", store.MySQL: "MySQL"}[db.Driver]
	info := map[string]string{
		"数据库":          dbName + "（" + db.Name + "）",
		"数据清理":         cleanupInfo(c),
		"gateway 公开地址": orDash(c.PublicEndpoint),
		"程序内置库结构版本":    fmt.Sprintf("%04d", latest),
		"KEK":          kek,
		"会话时长":         fmt.Sprintf("空闲 %d 分钟 / 最长 %d 小时", c.Session.IdleMinutes, c.Session.AbsoluteHours),
		"Cookie":       map[bool]string{true: "仅 HTTPS（Secure）", false: "允许 HTTP（仅限本机或内网）"}[c.CookieSecure],
		"启动时间":         time.Now().Format("2006-01-02 15:04:05"),
		"程序版本":         version.String(),
	}
	httpClient := &http.Client{Timeout: 2 * time.Second}
	// Shown, and sent in alerts: without any user name and password.
	gatewayShown := "地址无效"
	if u, err := url.Parse(c.GatewayURL); err == nil {
		u.User = nil
		gatewayShown = u.String()
	}
	checks := func(ctx context.Context) []adminweb.Check {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		// Side by side: one that hangs must not use up the others' time and
		// make them look broken too.
		var wg sync.WaitGroup
		var stores, cache, gateway []adminweb.Check
		wg.Add(3)
		go func() {
			defer wg.Done()
			raw, err := db.Raw()
			dbOK := err == nil && raw.PingContext(ctx) == nil
			stores = append(stores, adminweb.Check{Name: dbName, OK: dbOK, Detail: map[bool]string{true: "连接正常", false: "无法连接"}[dbOK]})
			if !dbOK {
				stores = append(stores, adminweb.Check{Name: "库结构", Detail: "未检查（数据库无法连接）", Unknown: true})
				return
			}
			applied, err := migration.Applied(ctx, raw, db.Driver)
			ok := err == nil && applied >= latest
			detail := fmt.Sprintf("已执行 %04d，程序需要 %04d", applied, latest)
			if !ok {
				detail += "：请执行 botguard-ctl migrate up"
			}
			stores = append(stores, adminweb.Check{Name: "库结构", OK: ok, Detail: detail})
		}()
		go func() {
			defer wg.Done()
			ok := rds.PingCtx(ctx)
			cache = append(cache, adminweb.Check{Name: "Redis", OK: ok, Detail: map[bool]string{true: "连接正常", false: "无法连接（会话与统计不可用）"}[ok]})
		}()
		go func() {
			defer wg.Done()
			if c.GatewayURL == "" {
				return
			}
			gw := adminweb.Check{Name: "gateway", Detail: gatewayShown}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.GatewayURL, "/")+"/readyz", nil)
			if err == nil {
				var resp *http.Response
				if resp, err = httpClient.Do(req); err == nil {
					resp.Body.Close()
					gw.OK = resp.StatusCode == http.StatusOK
					gw.Detail += fmt.Sprintf("（/readyz %d）", resp.StatusCode)
				}
			}
			if err != nil {
				gw.Detail += "（无法访问）"
			}
			gateway = append(gateway, gw)
		}()
		wg.Wait()
		out := append(stores[:1:1], cache...)
		out = append(out, stores[1:]...)
		out = append(out, adminweb.Check{Name: "KEK", OK: seal != nil, Detail: kek})
		return append(out, gateway...)
	}

	app := &logic.AppAdmin{Repo: repo, Sealer: seal, Now: time.Now}
	server := rest.MustNewServer(c.RestConf)
	defer server.Stop()
	stats := repository.NewStats(rds)
	eventLog := repository.NewEventLog(db)
	web := &adminweb.Server{Console: console, Apps: app, Repo: repo, Photos: photos.Library(), Stats: stats, Events: eventLog,
		EventDays: c.Cleanup.EventDays, Health: repository.NewHealthStore(rds), IPs: ips, Checks: checks,
		PublicEndpoint: strings.TrimRight(c.PublicEndpoint, "/"), CookieSecure: c.CookieSecure, SessionTTL: absolute, Info: info,
		Version: version.String(), Started: time.Now()}
	if c.Update.Check {
		u := c.Update.URL
		if u == "" {
			u = update.DefaultURL
		}
		web.Updates = &update.Checker{URL: u, Current: version.Version, Interval: time.Duration(c.Update.IntervalHours) * time.Hour,
			Client: &http.Client{Timeout: 15 * time.Second}}
		go web.Updates.Run(context.Background())
		if c.Update.OneClick {
			web.Upgrader = &update.Upgrader{RequestFile: update.DefaultRequestFile, Dir: update.DefaultDir}
		}
	}
	web.AlertsOn = c.Alert.Enabled
	web.Alerts = &logic.Alerts{Channels: repository.NewAlertChannels(db), Store: repository.NewAlertStore(rds), Health: web.Health,
		State: repository.NewState(rds), Apps: repo, Sealer: seal,
		Sender:              alert.NewSenderWithOptions(web.PublicEndpoint, 8*time.Second, c.Alert.AllowPrivateWebhook),
		AllowPrivateWebhook: c.Alert.AllowPrivateWebhook,
		Interval:            time.Duration(c.Alert.IntervalSeconds) * time.Second, Remind: time.Duration(c.Alert.RemindHours) * time.Hour,
		Now: time.Now, RedisName: "Redis", Checks: func(ctx context.Context) []logic.Dependency {
			var out []logic.Dependency
			for _, k := range checks(ctx) {
				// A missing KEK is how the console was set up, not a failure.
				if k.Name != "KEK" {
					out = append(out, logic.Dependency(k))
				}
			}
			return out
		}}
	if err := web.Register(server); err != nil {
		log.Fatal(err)
	}
	rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := web.Alerts.Reseal(rctx); err != nil {
		logx.Errorf("reseal alert channels: %v", err)
	}
	cancel()
	if c.Alert.Enabled {
		go web.Alerts.Run(context.Background())
	}
	if c.EventLog.Enabled {
		sync := &repository.EventSync{Stats: stats, Log: eventLog, Batch: 1000, PassLimit: 20000, Apps: func(ctx context.Context) ([]int64, error) {
			apps, err := repo.ListApps(ctx)
			ids := make([]int64, len(apps))
			for i, a := range apps {
				ids[i] = a.ID
			}
			return ids, err
		}}
		go sync.Run(context.Background(), time.Duration(c.EventLog.IntervalSeconds)*time.Second)
	}
	if c.Cleanup.Enabled {
		days := func(n int) time.Duration { return time.Duration(n) * 24 * time.Hour }
		retention := repository.NewRetention(db, days(c.Cleanup.AuditLogDays), days(c.Cleanup.RetiredSecretDays), days(c.Cleanup.EventDays))
		retention.Ledger = repository.NewTokenLedger(db)
		go retention.Run(context.Background(), time.Duration(c.Cleanup.IntervalMinutes)*time.Minute, time.Now)
	}
	log.Printf("BotGuard admin console on %s:%d", c.Host, c.Port)
	server.StartWithOpts(config.ServerLimits(c.Timeout))
}

func cleanupInfo(c config.AdminConfig) string {
	if !c.Cleanup.Enabled {
		return "已关闭"
	}
	keep := func(n int) string {
		if n == 0 {
			return "永久"
		}
		return fmt.Sprintf("%d 天", n)
	}
	return fmt.Sprintf("每 %d 分钟；审计日志保留 %s，失效密钥对保留 %s，事件保留 %s", c.Cleanup.IntervalMinutes,
		keep(c.Cleanup.AuditLogDays), keep(c.Cleanup.RetiredSecretDays), keep(c.Cleanup.EventDays))
}

func orDash(s string) string {
	if s == "" {
		return "未配置（接入代码中会显示占位地址）"
	}
	return s
}
