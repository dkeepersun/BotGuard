package config

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/dkeepersun/BotGuard/internal/service/clientip"
	"github.com/dkeepersun/BotGuard/internal/store"
	"github.com/zeromicro/go-zero/core/conf"
)

func TestAdminConfigValidation(t *testing.T) {
	base := func(host string, secure bool) AdminConfig {
		var c AdminConfig
		c.Host, c.CookieSecure = host, secure
		c.Redis.Host = "127.0.0.1:6379"
		c.MySQL.DataSource = "u:p@tcp(127.0.0.1:3306)/botguard"
		c.Session.IdleMinutes, c.Session.AbsoluteHours = 30, 8
		c.Cleanup.IntervalMinutes = 60
		c.EventLog.IntervalSeconds = 2
		c.Update.IntervalHours = 6
		c.Alert.IntervalSeconds, c.Alert.RemindHours = 30, 6
		return c
	}
	if err := base("0.0.0.0", true).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := base("127.0.0.1", false).Validate(); err != nil {
		t.Fatal(err)
	}
	if base("0.0.0.0", false).Validate() == nil {
		t.Fatal("insecure cookies on a public listener accepted")
	}
	t.Setenv("BOTGUARD_ADMIN_INSECURE_COOKIE", "1")
	if err := base("0.0.0.0", false).Validate(); err != nil {
		t.Fatal(err)
	}
	c := base("127.0.0.1", true)
	c.SecretKEK = "k1:not-base64"
	if c.Validate() == nil {
		t.Fatal("bad KEK accepted")
	}
	for _, u := range []string{"ftp://mirror.example/latest", "javascript:alert(1)", "https://"} {
		c := base("127.0.0.1", true)
		c.Update.URL = u
		if c.Validate() == nil {
			t.Fatalf("Update.URL %q accepted", u)
		}
	}
	c = base("127.0.0.1", true)
	c.Update.URL = "https://mirror.example/repos/dkeepersun/BotGuard/releases/latest"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.Update.IntervalHours = 0
	if c.Validate() == nil {
		t.Fatal("Update.IntervalHours 0 accepted")
	}
	c = base("127.0.0.1", true)
	c.Alert.IntervalSeconds = 1
	if c.Validate() == nil {
		t.Fatal("Alert.IntervalSeconds 1 accepted")
	}
	var shipped AdminConfig
	if err := conf.Load("../../configs/admin-web.yaml", &shipped, conf.UseEnv()); err != nil {
		t.Fatal(err)
	}
	if shipped.Alert.AllowPrivateWebhook {
		t.Fatal("AllowPrivateWebhook must default to false in admin-web.yaml")
	}
}

// The shipped configuration must validate, and MaxDifficulty 0 must not:
// it would turn every challenge into a 503 blamed on the app policy.
func TestShippedGatewayConfigValidates(t *testing.T) {
	t.Setenv("BOTGUARD_MYSQL_DSN", "u:p@tcp(127.0.0.1:3306)/botguard")
	t.Setenv("BOTGUARD_CHALLENGE_KEY_K1", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("BOTGUARD_SECRET_KEK", "k1:"+base64.StdEncoding.EncodeToString(make([]byte, 32)))
	var c GatewayConfig
	if err := conf.Load("../../configs/gateway.yaml", &c, conf.UseEnv()); err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(c.SecretKEKPrevious) != 1 || c.SecretKEKPrevious[0] != "" {
		t.Fatalf("unset previous KEK: %q", c.SecretKEKPrevious)
	}
	t.Setenv("BOTGUARD_SECRET_KEK_PREVIOUS", "k0:"+base64.StdEncoding.EncodeToString(make([]byte, 32)))
	var rotating GatewayConfig
	if err := conf.Load("../../configs/gateway.yaml", &rotating, conf.UseEnv()); err != nil {
		t.Fatal(err)
	}
	if err := rotating.Validate(); err != nil || rotating.SecretKEKPrevious[0] == "" {
		t.Fatalf("previous KEK from env: %v %q", err, rotating.SecretKEKPrevious)
	}
	t.Setenv("BOTGUARD_TRUSTED_PROXIES", "127.0.0.1/32,::1/128")
	var proxied GatewayConfig
	if err := conf.Load("../../configs/gateway.yaml", &proxied, conf.UseEnv()); err != nil {
		t.Fatal(err)
	}
	if _, err := clientip.New(proxied.TrustedProxies); err != nil || proxied.TrustedProxies[0] != "127.0.0.1/32,::1/128" {
		t.Fatalf("trusted proxies from env: %v %q", err, proxied.TrustedProxies)
	}
	if _, err := clientip.New(c.TrustedProxies); err != nil {
		t.Fatalf("unset trusted proxies: %v", err)
	}
	c.Challenge.MaxDifficulty = 0
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "MaxDifficulty") {
		t.Fatalf("MaxDifficulty 0: %v", err)
	}
	c.Challenge.MaxDifficulty = 1000000
	if c.Challenge.Argon2id.Enabled || c.Challenge.Argon2id.MemoryKiB != 4096 || c.Challenge.Argon2id.Iterations != 2 ||
		c.Challenge.Argon2id.Puzzles != 4 || c.Challenge.Argon2id.Difficulty != 4 || c.Challenge.Argon2id.MaxMemoryMB != 256 {
		t.Fatalf("unexpected Argon2id defaults: %+v", c.Challenge.Argon2id)
	}
	if c.Slider.Tolerance != 7 || c.Risk.GrindingEscalateThreshold != 8 || c.Risk.GrindingBlockThreshold != 20 {
		t.Fatalf("unexpected slider/grinding defaults: slider=%d escalate=%d block=%d",
			c.Slider.Tolerance, c.Risk.GrindingEscalateThreshold, c.Risk.GrindingBlockThreshold)
	}
	badArgon := c
	badArgon.Challenge.Argon2id.MemoryKiB = 66
	if err := badArgon.Validate(); err == nil || !strings.Contains(err.Error(), "Argon2id.MemoryKiB") {
		t.Fatalf("unaligned Argon2id.MemoryKiB accepted: %v", err)
	}
}

// Old deployments set only BOTGUARD_MYSQL_DSN and must stay on MySQL; new
// ones set nothing and get the SQLite file.
func TestShippedConfigsChooseDatabase(t *testing.T) {
	for _, k := range []string{"BOTGUARD_DB_DRIVER", "BOTGUARD_DB_DSN", "BOTGUARD_MYSQL_DSN"} {
		t.Setenv(k, "")
	}
	t.Setenv("BOTGUARD_CHALLENGE_KEY_K1", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("BOTGUARD_SECRET_KEK", "k1:"+base64.StdEncoding.EncodeToString(make([]byte, 32)))
	load := func() (gw, admin store.Config) {
		t.Helper()
		var g GatewayConfig
		var a AdminConfig
		if err := conf.Load("../../configs/gateway.yaml", &g, conf.UseEnv()); err != nil {
			t.Fatal(err)
		}
		if err := conf.Load("../../configs/admin-web.yaml", &a, conf.UseEnv()); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(g.Validate(), a.Validate()); err != nil {
			t.Fatal(err)
		}
		if !a.Cleanup.Enabled || a.Cleanup.AuditLogDays != 180 || a.Cleanup.RetiredSecretDays != 30 {
			t.Fatalf("cleanup defaults: %+v", a.Cleanup)
		}
		gw, _ = g.DB()
		admin, _ = a.DB()
		return gw, admin
	}
	gw, admin := load()
	if gw.Driver != "sqlite" || gw.DataSource != store.DefaultSQLitePath || admin != gw {
		t.Fatalf("default database: %+v %+v", gw, admin)
	}

	t.Setenv("BOTGUARD_MYSQL_DSN", "u:p@tcp(127.0.0.1:3306)/botguard")
	if gw, admin = load(); gw.Driver != "mysql" || admin != gw {
		t.Fatalf("legacy DSN: %+v %+v", gw, admin)
	}

	t.Setenv("BOTGUARD_DB_DRIVER", "sqlite")
	t.Setenv("BOTGUARD_DB_DSN", "/var/lib/botguard/bg.db")
	if gw, admin = load(); gw.Driver != "sqlite" || gw.DataSource != "/var/lib/botguard/bg.db" || admin != gw {
		t.Fatalf("explicit SQLite: %+v %+v", gw, admin)
	}
}
