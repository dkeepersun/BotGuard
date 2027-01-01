package ctl

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/password"
	"github.com/dkeepersun/BotGuard/internal/store"
	"github.com/dkeepersun/BotGuard/internal/testdb"
)

type runner struct {
	t   *testing.T
	app *App
	out *bytes.Buffer
	kek string
	pw  string
}

func newRunner(t *testing.T, db store.Config) *runner {
	r := &runner{t: t, out: &bytes.Buffer{}}
	r.app = New(func(k string) string {
		switch k {
		case DriverEnv:
			return db.Driver
		case DSNEnv:
			return db.DataSource
		case KEKEnv:
			return r.kek
		case AdminPasswordEnv:
			return r.pw
		}
		return ""
	}, r.out, r.out)
	return r
}

func (r *runner) run(want int, args ...string) string {
	r.t.Helper()
	r.out.Reset()
	if code := r.app.Run(context.Background(), args); code != want {
		r.t.Fatalf("%v: exit %d, want %d\n%s", args, code, want, r.out.String())
	}
	return r.out.String()
}

func field(t *testing.T, out, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + `: (\S+)`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no %s in:\n%s", name, out)
	}
	return m[1]
}

func TestUsageErrorsNeedNoDatabase(t *testing.T) {
	r := newRunner(t, store.Config{Driver: "oracle"})
	r.run(2)
	r.run(2, "app")
	r.run(2, "app", "explode")
	r.run(2, "app", "create")
	r.run(2, "origin", "add", "-app", "pk_x")
	r.run(2, "list", "add", "-app", "pk_x", "-ip", "203.0.113.5")
	r.run(2, "list", "remove", "-app", "pk_x")
	r.run(2, "list", "show")
	r.run(2, "app", "risk")
	r.run(2, "policy", "save")
	r.run(2, "policy", "list")
	r.run(2, "policy", "rollback", "-app", "pk_x")
	r.run(2, "policy", "rollback", "-app", "pk_x", "-id", "0")
	r.run(2, "app", "list", "extra")
	r.run(2, "action", "set", "-app", "pk_x", "-action", "login", "-mode", "slider", "-kinds", "click_text")
	if out := r.run(1, "app", "list"); !strings.Contains(out, DriverEnv) {
		t.Fatalf("missing DSN message: %s", out)
	}
	if out := r.run(0, "help"); !strings.Contains(out, "migrate up") {
		t.Fatal("help text")
	}
}

func TestOperatorWorkflow(t *testing.T) {
	dsn, _ := testdb.Open(t)
	r := newRunner(t, dsn)
	r.app.Now = func() time.Time { return time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC) }

	if out := r.run(0, "migrate", "up"); !strings.Contains(out, "没有待执行") {
		t.Fatalf("migrate up on migrated db: %s", out)
	}
	app := field(t, r.run(0, "app", "create", "-name", "测试应用"), "app_key")

	if out := r.run(0, "origin", "add", "-app", app, "-origin", "HTTPS://A.Example:443"); !strings.Contains(out, "https://a.example") {
		t.Fatalf("normalized origin: %s", out)
	}
	r.run(1, "origin", "add", "-app", app, "-origin", "https://a.example")
	r.run(1, "origin", "add", "-app", app, "-origin", "https://a.example/login")
	r.run(1, "origin", "add", "-app", "pk_missing_app", "-origin", "https://b.example")

	if out := r.run(0, "action", "set", "-app", app, "-action", "login", "-difficulty", "3000"); !strings.Contains(out, "模式 adaptive") {
		t.Fatalf("new action defaults to adaptive: %s", out)
	}
	r.run(0, "action", "set", "-app", app, "-action", "login", "-mode", "slider")
	if out := r.run(0, "action", "set", "-app", app, "-action", "login", "-enabled=false"); !strings.Contains(out, "模式 interactive，题型 slider，") {
		t.Fatalf("unspecified mode must be kept: %s", out)
	}
	if out := r.run(0, "action", "set", "-app", app, "-action", "login", "-client-kinds"); !strings.Contains(out, "页面指定题型 允许") {
		t.Fatalf("client-kinds: %s", out)
	}
	if out := r.run(0, "action", "set", "-app", app, "-action", "login", "-difficulty", "3000"); !strings.Contains(out, "页面指定题型 允许") {
		t.Fatalf("unspecified client-kinds must be kept: %s", out)
	}
	r.run(0, "action", "set", "-app", app, "-action", "login", "-client-kinds=false")
	r.run(1, "action", "set", "-app", app, "-action", "login", "-mode", "puzzle")
	r.run(1, "action", "set", "-app", app, "-action", "login", "-kinds", "no_such_kind")
	r.run(1, "action", "set", "-app", app, "-action", "login", "-kinds", "")
	if out := r.run(0, "action", "set", "-app", app, "-action", "post", "-mode", "interactive", "-kinds", "click_text, click_shape"); !strings.Contains(out, "题型 click_text,click_shape") {
		t.Fatalf("kinds: %s", out)
	}
	r.run(1, "action", "set", "-app", app, "-action", "login", "-puzzles", "33")
	r.run(1, "action", "set", "-app", app, "-action", "Bad")

	// Without the KEK, secret pairs cannot be sealed.
	if out := r.run(1, "secret", "create", "-app", app); !strings.Contains(out, "BOTGUARD_SECRET_KEK") {
		t.Fatalf("missing KEK: %s", out)
	}
	r.kek = "k1:" + strings.Repeat("A", 43) + "="
	created := r.run(0, "secret", "create", "-app", app, "-ttl", "720h")
	key := field(t, created, "secret_id")
	secretKey := field(t, created, "secret_key")
	if len(secretKey) != 43 {
		t.Fatalf("secret_key: %s", created)
	}
	rotated := r.run(0, "secret", "rotate", "-secret", key, "-grace", "1h")
	newKey := field(t, rotated, "secret_id")
	if !strings.Contains(rotated, "2026-10-20T01:00:00Z") {
		t.Fatalf("grace end: %s", rotated)
	}
	r.run(0, "secret", "revoke", "-secret", key)
	r.run(1, "secret", "rotate", "-secret", key)
	r.run(1, "secret", "revoke", "-secret", "sid_does_not_exist")

	// Rotation prints when the old pair really stops: a 30m pair stays 30m.
	short := field(t, r.run(0, "secret", "create", "-app", app, "-ttl", "30m"), "secret_id")
	if out := r.run(0, "secret", "rotate", "-secret", short, "-grace", "1h"); !strings.Contains(out, "2026-10-20T00:30:00Z") {
		t.Fatalf("short pair rotation: %s", out)
	}
	// A KEK with the gateway's id but another value would seal secrets the
	// gateway cannot open: refuse before creating anything.
	good := r.kek
	r.kek = "k1:" + strings.Repeat("B", 43) + "="
	if out := r.run(1, "secret", "create", "-app", app); !strings.Contains(out, "不一致") {
		t.Fatalf("KEK mismatch: %s", out)
	}
	r.kek = "k2:" + strings.Repeat("B", 43) + "="
	if out := r.run(0, "secret", "create", "-app", app); !strings.Contains(out, "其他 KEK id") {
		t.Fatalf("other KEK id: %s", out)
	}
	r.kek = good

	r.run(0, "app", "disable", "-app", app)
	show := r.run(0, "app", "show", "-app", app)
	flat := strings.Join(strings.Fields(show), " ")
	for _, want := range []string{"（停用）", "https://a.example", "login 停用 interactive slider 不允许 8 3000", "post 启用 interactive click_text,click_shape",
		// Rotation shortened the old pair's 720h life to the 1h grace.
		key + " 已吊销 2026-10-20T01:00:00Z", newKey + " 启用 永不 " + key} {
		if !strings.Contains(flat, want) {
			t.Errorf("app show missing %q:\n%s", want, show)
		}
	}
	if strings.Contains(show, secretKey) || strings.Contains(show, "secret_key") {
		t.Error("app show must not reveal secret keys")
	}
	// origin add, four action sets and two client-kinds switches (the
	// unchanged re-save is a no-op), rotate does not touch policy: 1 + 1 + 4 + 2.
	if !strings.Contains(show, "策略版本：8") {
		t.Errorf("policy version:\n%s", show)
	}
	if out := r.run(0, "migrate", "status"); !strings.Contains(out, "已执行") {
		t.Fatalf("status: %s", out)
	}
	// Everything above is recent: nothing to purge yet.
	if out := r.run(0, "data", "purge"); !strings.Contains(out, "审计日志 0 条、失效密钥对 0 个") {
		t.Fatalf("purge: %s", out)
	}
	r.run(2, "data", "purge", "-audit-days", "-1")
}

// Scripts capture stdout for app keys and secrets; errors must not vanish into it.
func TestErrorsGoToStderr(t *testing.T) {
	var out, errOut bytes.Buffer
	app := New(func(k string) string { return map[string]string{DriverEnv: "oracle"}[k] }, &out, &errOut)
	if code := app.Run(context.Background(), []string{"app", "list"}); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if out.Len() != 0 || !strings.Contains(errOut.String(), DriverEnv) {
		t.Fatalf("stdout %q, stderr %q", out.String(), errOut.String())
	}
}

func TestAdminCommands(t *testing.T) {
	old := password.Iterations
	password.Iterations = 1000
	defer func() { password.Iterations = old }()
	dsn, _ := testdb.Open(t)
	r := newRunner(t, dsn)
	out := r.run(0, "admin", "create", "-username", "Root", "-name", "运维负责人")
	pw := field(t, out, "password")
	if field(t, out, "username") != "root" || len(pw) != 20 {
		t.Fatal(out)
	}
	r.run(1, "admin", "create", "-username", "root")
	r.run(1, "admin", "create", "-username", "x")
	r.run(1, "admin", "create", "-username", "ops", "-role", "god")
	r.run(0, "admin", "create", "-username", "ops", "-role", "viewer")
	// The only enabled owner cannot be disabled, even from the CLI.
	r.run(1, "admin", "disable", "-username", "root")
	r.run(0, "admin", "disable", "-username", "ops")
	reset := r.run(0, "admin", "reset-password", "-username", "root")
	if field(t, reset, "password") == pw {
		t.Fatal("reset kept the password")
	}
	// set-password: from the environment only, policy unless -allow-weak.
	r.run(2, "admin", "set-password", "-username", "root")
	r.pw = "123456"
	if out := r.run(1, "admin", "set-password", "-username", "root"); !strings.Contains(out, "10–128") {
		t.Fatalf("weak password accepted: %s", out)
	}
	if out := r.run(0, "admin", "set-password", "-username", "root", "-allow-weak"); !strings.Contains(out, "警告") {
		t.Fatalf("no warning: %s", out)
	}
	list := strings.Join(strings.Fields(r.run(0, "admin", "list")), " ")
	for _, want := range []string{"root 运维负责人 超级管理员 启用 未开启 从未", "ops 只读 停用"} {
		if !strings.Contains(list, want) {
			t.Errorf("admin list missing %q: %s", want, list)
		}
	}
	if strings.Contains(list, pw) {
		t.Fatal("password listed")
	}
}

func TestBackupAndRestoreCommands(t *testing.T) {
	dir := t.TempDir()
	path, bak := filepath.Join(dir, "bg.db"), filepath.Join(dir, "bak.db")
	r := newRunner(t, store.Config{DataSource: path})
	r.run(3, "data", "backup", "-out", bak)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("backup created an empty database")
	}
	r.run(0, "app", "create", "-name", "before")
	r.run(0, "data", "backup", "-out", bak)
	r.run(1, "data", "backup", "-out", bak)
	r.run(0, "app", "create", "-name", "after")
	// This process still has the database open; services would too.
	if out := r.run(1, "data", "restore", "-in", bak); !strings.Contains(out, "正在使用中") {
		t.Fatal(out)
	}
	moved := filepath.Join(dir, "elsewhere", "bg.db")
	r = newRunner(t, store.Config{DataSource: moved})
	r.run(0, "data", "restore", "-in", bak)
	if out := r.run(0, "app", "list"); !strings.Contains(out, "before") || strings.Contains(out, "after") {
		t.Fatal(out)
	}
	other := filepath.Join(dir, "other.db")
	db, err := store.Open(store.Config{Driver: "sqlite", DataSource: other})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecCtx(context.Background(), "CREATE TABLE t (k TEXT)"); err != nil {
		t.Fatal(err)
	}
	if out := r.run(1, "data", "restore", "-in", other); !strings.Contains(out, "不是 BotGuard") {
		t.Fatal(out)
	}
	my := newRunner(t, store.Config{Driver: "mysql", DataSource: "u:p@tcp(127.0.0.1:1)/x"})
	if out := my.run(3, "data", "backup", "-out", filepath.Join(dir, "x.db")); !strings.Contains(out, "mysqldump") {
		t.Fatal(out)
	}
}

func TestListAndRiskCommands(t *testing.T) {
	dsn, _ := testdb.Open(t)
	r := newRunner(t, dsn)
	clock := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	r.app.Now = func() time.Time { return clock }

	app := field(t, r.run(0, "app", "create", "-name", "风控测试"), "app_key")

	if out := r.run(0, "list", "show", "-app", app); !strings.Contains(out, "无名单规则") {
		t.Fatalf("empty list show: %s", out)
	}
	if out := r.run(0, "list", "add", "-app", app, "-ip", "203.0.113.5", "-effect", "block", "-ttl", "24h", "-remark", "scanner"); !strings.Contains(out, "203.0.113.5/32") || !strings.Contains(out, "2027-01-01T10:00:00Z") {
		t.Fatalf("list add ip: %s", out)
	}
	if out := r.run(0, "list", "add", "-app", app, "-ip", "2001:DB8::7/48", "-effect", "allow", "-remark", "corp-v6"); !strings.Contains(out, "2001:db8::/48") || !strings.Contains(out, "永久生效") {
		t.Fatalf("list add v6: %s", out)
	}
	r.run(1, "list", "add", "-app", app, "-ip", "203.0.113.5/32", "-effect", "block")
	r.run(1, "list", "add", "-app", app, "-ip", "not-an-ip", "-effect", "block")
	r.run(1, "list", "add", "-app", app, "-ip", "192.0.2.1", "-effect", "invalid")

	shown := strings.Join(strings.Fields(r.run(0, "list", "show", "-app", app)), " ")
	for _, want := range []string{"203.0.113.5/32 block 生效 2027-01-01T10:00:00Z", "scanner", "2001:db8::/48 allow 生效 永不", "corp-v6"} {
		if !strings.Contains(shown, want) {
			t.Fatalf("list show missing %q: %s", want, shown)
		}
	}

	// Advance past expiry: list show marks it expired, and remove by bare IP deletes /32.
	clock = clock.Add(25 * time.Hour)
	if out := strings.Join(strings.Fields(r.run(0, "list", "show", "-app", app)), " "); !strings.Contains(out, "203.0.113.5/32 block 已过期") {
		t.Fatalf("expired list show: %s", out)
	}
	if out := r.run(0, "list", "remove", "-app", app, "-ip", "203.0.113.5"); !strings.Contains(out, "203.0.113.5/32") {
		t.Fatalf("list remove: %s", out)
	}
	r.run(1, "list", "remove", "-app", app, "-ip", "203.0.113.5")

	// Per-app risk threshold overrides via CLI.
	r.run(1, "app", "risk", "-app", app, "-medium", "70", "-high", "30")
	r.run(1, "app", "risk", "-app", app, "-medium", "30")
	if out := r.run(0, "app", "risk", "-app", app, "-medium", "25", "-high", "65"); !strings.Contains(out, "medium=25，high=65") {
		t.Fatalf("app risk set: %s", out)
	}
	if out := r.run(0, "app", "risk", "-app", app, "-high", "80"); !strings.Contains(out, "medium=25，high=80") {
		t.Fatalf("app risk partial update: %s", out)
	}
	if out := r.run(0, "app", "show", "-app", app); !strings.Contains(out, "风险阈值：medium=25, high=80") {
		t.Fatalf("app show risk: %s", out)
	}
	if out := r.run(0, "app", "risk", "-app", app, "-medium", "0", "-high", "0"); !strings.Contains(out, "使用网关默认配置") {
		t.Fatalf("app risk reset: %s", out)
	}
}

func TestPolicySnapshotsAndActionSwitchesCLI(t *testing.T) {
	dsn, db := testdb.Open(t)
	r := newRunner(t, dsn)
	clock := time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC)
	r.app.Now = func() time.Time { return clock }

	app := field(t, r.run(0, "app", "create", "-name", "快照测试"), "app_key")
	r.run(0, "origin", "add", "-app", app, "-origin", "https://snap.example")
	r.run(0, "app", "risk", "-app", app, "-medium", "20", "-high", "60")
	r.run(0, "list", "add", "-app", app, "-ip", "203.0.113.77", "-effect", "block", "-remark", "bot")
	if out := r.run(0, "action", "set", "-app", app, "-action", "pay", "-mode", "interactive", "-kinds", "rotate,spatial", "-require-intent", "-durable-consume"); !strings.Contains(out, "意图绑定 启用，防双花账本 启用") {
		t.Fatalf("action set switches: %s", out)
	}
	// Unspecified flags preserve require-intent and durable-consume.
	if out := r.run(0, "action", "set", "-app", app, "-action", "pay", "-difficulty", "5000"); !strings.Contains(out, "意图绑定 启用，防双花账本 启用") {
		t.Fatalf("action set did not preserve switches: %s", out)
	}
	show := strings.Join(strings.Fields(r.run(0, "app", "show", "-app", app)), " ")
	if !strings.Contains(show, "pay 启用 interactive rotate,spatial 不允许 8 5000 启用 启用") {
		t.Fatalf("app show missing action switches: %s", show)
	}

	if out := r.run(0, "policy", "list", "-app", app); !strings.Contains(out, "无策略快照") {
		t.Fatalf("empty policy list: %s", out)
	}
	saveOut := r.run(0, "policy", "save", "-app", app, "-note", "v1-baseline")
	if !strings.Contains(saveOut, "已保存策略快照 #1") {
		t.Fatalf("policy save: %s", saveOut)
	}
	listOut := strings.Join(strings.Fields(r.run(0, "policy", "list", "-app", app)), " ")
	if !strings.Contains(listOut, "1 6") || !strings.Contains(listOut, "v1-baseline") {
		t.Fatalf("policy list: %s", listOut)
	}

	// Modify configuration, then roll back to snapshot #1.
	r.run(0, "action", "set", "-app", app, "-action", "pay", "-require-intent=false", "-durable-consume=false")
	r.run(0, "app", "risk", "-app", app, "-medium", "0", "-high", "0")
	r.run(0, "list", "remove", "-app", app, "-ip", "203.0.113.77")

	rbOut := r.run(0, "policy", "rollback", "-app", app, "-id", "1")
	if !strings.Contains(rbOut, "已回滚应用 "+app+" 到策略快照 #1") {
		t.Fatalf("policy rollback: %s", rbOut)
	}
	restoredShow := strings.Join(strings.Fields(r.run(0, "app", "show", "-app", app)), " ")
	if !strings.Contains(restoredShow, "风险阈值：medium=20, high=60") || !strings.Contains(restoredShow, "pay 启用 interactive rotate,spatial 不允许 8 5000 启用 启用") {
		t.Fatalf("restored app show: %s", restoredShow)
	}
	restoredList := r.run(0, "list", "show", "-app", app)
	if !strings.Contains(restoredList, "203.0.113.77/32") {
		t.Fatalf("restored ip list: %s", restoredList)
	}
	// Pre-rollback snapshot was automatically recorded as #2.
	afterList := r.run(0, "policy", "list", "-app", app)
	if !strings.Contains(afterList, "回滚前自动快照") {
		t.Fatalf("missing auto pre-rollback snapshot: %s", afterList)
	}
	r.run(1, "policy", "rollback", "-app", app, "-id", "999")

	// Also verify data purge cleans expired consumed tokens.
	if err := repository.NewTokenLedger(db).Record(context.Background(), repository.ConsumedToken{
		AppID: 1, TokenHash: strings.Repeat("f", 64), RequestID: "cli-r1", RequestDigest: strings.Repeat("e", 64),
		Outcome: "PASS:1", ConsumedAt: clock.Unix() - 120, ExpiresAt: clock.Unix() - 10,
	}); err != nil {
		t.Fatal(err)
	}
	if out := r.run(0, "data", "purge"); !strings.Contains(out, "过期消费记录 1 条") {
		t.Fatalf("data purge consumed tokens: %s", out)
	}

	// Verify L4 security_level (fortress/strict/standard), reject-exact-ip, and 5 new L4 kinds in CLI + snapshot rollback.
	l4Out := r.run(0, "action", "set", "-app", app, "-action", "vault",
		"-mode", "interactive",
		"-kinds", "slider_orbit,motion,trace_end,spatial_3d,gestalt",
		"-security-level", "fortress",
		"-reject-exact-ip")
	if !strings.Contains(l4Out, "安全等级 fortress，精确IP锁定 启用") {
		t.Fatalf("l4 action set output: %s", l4Out)
	}
	r.run(1, "action", "set", "-app", app, "-action", "vault", "-security-level", "ultra")
	snapL4 := r.run(0, "policy", "save", "-app", app, "-note", "l4-fortress")
	if !strings.Contains(snapL4, "已保存策略快照") {
		t.Fatalf("save l4 snapshot: %s", snapL4)
	}
	r.run(0, "action", "set", "-app", app, "-action", "vault", "-security-level", "standard", "-reject-exact-ip=false")
	// Verify flag aliases (-security, -reject-exact-ip-change) also work cleanly.
	aliasOut := r.run(0, "action", "set", "-app", app, "-action", "vault", "-security", "strict", "-reject-exact-ip-change")
	if !strings.Contains(aliasOut, "安全等级 strict，精确IP锁定 启用") {
		t.Fatalf("alias flags output: %s", aliasOut)
	}
	r.run(0, "policy", "rollback", "-app", app, "-id", "3")
	afterL4 := strings.Join(strings.Fields(r.run(0, "app", "show", "-app", app)), " ")
	if !strings.Contains(afterL4, "vault 启用 interactive slider_orbit,motion,trace_end,spatial_3d,gestalt") || !strings.Contains(afterL4, "fortress 启用") {
		t.Fatalf("restored l4 action show: %s", afterL4)
	}
}
