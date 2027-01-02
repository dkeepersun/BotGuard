// Package ctl implements the botguard-ctl operator commands.
package ctl

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/logic"
	"github.com/dkeepersun/BotGuard/internal/migration"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/credential"
	"github.com/dkeepersun/BotGuard/internal/service/sealer"
	"github.com/dkeepersun/BotGuard/internal/store"
	"github.com/dkeepersun/BotGuard/internal/version"
)

const (
	DriverEnv = "BOTGUARD_DB_DRIVER"
	DSNEnv    = "BOTGUARD_DB_DSN"
	// LegacyDSNEnv still selects MySQL when DriverEnv is unset.
	LegacyDSNEnv = "BOTGUARD_MYSQL_DSN"
	KEKEnv       = "BOTGUARD_SECRET_KEK"
)

const usage = `用法：botguard-ctl <命令> [参数]

环境变量（不接受命令行参数，避免进入 shell 历史）：
  BOTGUARD_DB_DRIVER   数据库类型：sqlite（默认）或 mysql
  BOTGUARD_DB_DSN      SQLite 文件路径（默认 data/botguard.db，相对当前目录）或 MySQL DSN；
                       必须与 gateway、管理后台指向同一个库。旧变量 BOTGUARD_MYSQL_DSN 仍可用
  BOTGUARD_SECRET_KEK  加密 secret_key 的主密钥，格式 id:base64(32 字节)；
                       创建或轮换密钥对时需要，必须与 gateway 配置一致

  migrate up                                        执行未执行的迁移（SQLite 在每次使用时自动迁移）
  migrate status                                    查看迁移状态
  data backup -out 文件                             在线备份 SQLite 数据库到新文件，服务不用停；没有 SQLite 数据库时退出码为 3
  data restore -in 文件                             用备份替换 SQLite 数据库，先停掉 gateway 和管理后台；
                                                    原来的数据库改名保留在同一目录
  data purge [-audit-days 180] [-secret-days 30] [-event-days 30]
                                                    立即清理过期数据：超期审计日志、失效或吊销超期的密钥对、
                                                    超期事件；0 表示不清理。管理后台运行时每小时自动执行
  app create  -name 名称 [-remark 备注]             创建应用，输出 app_key
  app list                                          列出应用
  app show    -app app_key                          查看应用的来源、action 和密钥对
  app enable  -app app_key                          启用应用
  app disable -app app_key                          停用应用
  app risk    -app app_key [-medium 0] [-high 0]    设置应用自定义风险阈值（1 ≤ medium < high ≤ 101；均 0 用网关默认）
  origin add    -app app_key -origin URL            添加允许来源，如 https://example.com；子域名通配 https://*.example.com；全部允许 *；App 用 app://包名
  origin remove -app app_key -origin URL            移除允许来源
  list add    -app app_key -ip IP|CIDR -effect block|allow [-ttl 24h] [-remark 备注]
                                                    添加应用 IP/网段黑白名单（封禁优先于放行；0 或不填 ttl 为永久）
  list remove -app app_key -ip IP|CIDR              移除应用 IP/网段黑白名单规则
  list show   -app app_key                          查看应用的 IP/网段黑白名单
  action set -app app_key -action 名称 [-mode adaptive] [-kinds slider,rotate,click_text,click_shape] [-client-kinds=false]
             [-require-intent=false] [-durable-consume=false] [-security-level standard] [-reject-exact-ip=false]
             [-enabled=true] [-puzzles 8] [-difficulty 2000]
                                                    新增或修改 action；只修改显式给出的参数。
                                                    mode：invisible（无感）、interactive（每次从 kinds 随机出题）、
                                                    adaptive（按风险出题，新建 action 的默认值）；slider 等同
                                                    interactive 且只出滑块。kinds：可出的交互题型，默认为任何版本
                                                    的浏览器组件都能显示的 8 种；mirror、clock、grid_count 需要
                                                    组件 0.3.0 及以上，slider_orbit、trace_end、gestalt、
                                                    shadow_anomaly、hybrid_pop、gabor_pop、motion、slit_scan、
                                                    spatial_3d 需要组件 0.7.0 及以上，要显式加上
                                                    client-kinds：是否采纳页面请求里的 kinds / levels，默认否
                                                    require-intent：是否强制要求服务端预签发 bgi1 业务意图，默认否
                                                    durable-consume：是否开启 SQL 持久化防双花账本，默认否
                                                    security-level：安全等级 standard（默认）| strict | fortress（L4 双轮追问）
                                                    reject-exact-ip：是否禁止单 IP（/32 或 /64）在签发/解题/核验间漂移，默认否
  policy save     -app app_key [-note 备注]         保存当前应用策略快照（保留最近 50 份）
  policy list     -app app_key                      列出应用的策略快照
  policy rollback -app app_key -id 编号             一键回滚应用策略到指定快照（自动保存回滚前快照）
  secret create -app app_key [-ttl 0]               生成密钥对（secret_id + secret_key），secret_key 只显示这一次
  secret revoke -secret secret_id                   吊销密钥对
  secret rotate -secret secret_id [-grace 24h] [-ttl 0]
                                                    生成替换密钥对，旧密钥对在宽限期后失效

  admin create -username 用户名 [-role owner] [-name 显示名]
                                                    创建管理后台账号（owner 超级管理员 / operator 运维 / viewer 只读），
                                                    输出随机初始密码，只显示一次，首次登录必须修改
  admin list                                        列出管理后台账号
  admin reset-password -username 用户名             重新生成密码，并让该账号所有已登录会话失效
  admin set-password -username 用户名 [-allow-weak] 把密码设为环境变量 BOTGUARD_ADMIN_PASSWORD 的值（不经命令行参数）；
                                                    -allow-weak 跳过强度要求，只用于本地测试环境
  admin enable  -username 用户名                    启用账号
  admin disable -username 用户名                    停用账号（不能停用最后一个启用的超级管理员）

  version                                           显示程序版本

应用、来源、action、密钥对的变更会在 gateway 的应用缓存过期后生效（默认 10 秒内）。
`

// App runs one command. Env and output are injected for tests. Errors and
// warnings go to Err, so scripts that capture Out (app_key, secret pairs)
// still show why a command failed.
type App struct {
	Env func(string) string
	Out io.Writer
	Err io.Writer
	Now func() time.Time
}

func New(env func(string) string, out, errOut io.Writer) *App {
	return &App{Env: env, Out: out, Err: errOut, Now: time.Now}
}

func (a *App) warn(s string) { fmt.Fprintln(a.Err, s) }

type usageError string

func (e usageError) Error() string { return string(e) }

// errNoSQLite is its own exit code: the upgrade script goes on with a backup
// of the configuration only, but must stop when a real backup fails.
type errNoSQLite string

func (e errNoSQLite) Error() string { return string(e) }

// Run returns the process exit code: 0 ok, 1 operation failed, 2 usage
// error, 3 no SQLite database to back up.
func (a *App) Run(ctx context.Context, args []string) int {
	err := a.run(ctx, args)
	if err == nil {
		return 0
	}
	var ue usageError
	if errors.As(err, &ue) {
		fmt.Fprintf(a.Err, "错误：%s\n\n%s", ue, usage)
		return 2
	}
	fmt.Fprintf(a.Err, "错误：%s\n", describe(err))
	var no errNoSQLite
	if errors.As(err, &no) {
		return 3
	}
	return 1
}

func describe(err error) string {
	switch {
	case errors.Is(err, logic.ErrInvalid):
		return strings.TrimPrefix(err.Error(), logic.ErrInvalid.Error()+": ")
	case errors.Is(err, domain.ErrNotFound):
		return "未找到指定的应用、来源、名单规则、策略快照或密钥对"
	case errors.Is(err, domain.ErrDuplicate):
		return "记录已存在"
	case errors.Is(err, domain.ErrInvalidState):
		return "密钥对已吊销，不能轮换"
	case errors.Is(err, logic.ErrKEKMismatch):
		return strings.TrimPrefix(err.Error(), logic.ErrKEKMismatch.Error()+": ") +
			"。BOTGUARD_SECRET_KEK 与 gateway 使用的不一致，用它生成的密钥对在 gateway 上无法解密（verify 返回 503）。请使用与 gateway 完全相同的值"
	default:
		return err.Error()
	}
}

// open connects without migrating, for the migrate commands.
func (a *App) open() (*store.DB, error) {
	cfg, err := store.Config{Driver: a.Env(DriverEnv), DataSource: a.Env(DSNEnv)}.Resolve(a.Env(LegacyDSNEnv))
	if err != nil {
		return nil, fmt.Errorf("%s / %s 无效：%w", DriverEnv, DSNEnv, err)
	}
	db, err := store.Open(cfg)
	if err != nil {
		return nil, err
	}
	if db.Created {
		fmt.Fprintf(a.Err, "已新建 SQLite 数据库 %s（gateway 与管理后台须使用同一文件）\n", db.Name)
	}
	return db, nil
}

// conn connects and, on SQLite, brings the schema up to date first.
func (a *App) conn(ctx context.Context) (*store.DB, error) {
	db, err := a.open()
	if err != nil {
		return nil, err
	}
	if _, err := migration.Prepare(ctx, db, a.warn); err != nil {
		return nil, fmt.Errorf("SQLite 自动迁移失败：%w", err)
	}
	return db, nil
}

func (a *App) admin(ctx context.Context) (*logic.AppAdmin, error) {
	c, err := a.conn(ctx)
	if err != nil {
		return nil, err
	}
	adm := &logic.AppAdmin{Repo: repository.NewAppAdmin(c), Now: a.Now}
	// Only secret create/rotate need the KEK; other commands work without it.
	if raw := a.Env(KEKEnv); raw != "" {
		if adm.Sealer, err = sealer.New(raw); err != nil {
			return nil, fmt.Errorf("%s 无效：%w", KEKEnv, err)
		}
	}
	return adm, nil
}

func (a *App) run(ctx context.Context, args []string) error {
	if len(args) < 2 {
		if len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
			fmt.Fprint(a.Out, usage)
			return nil
		}
		if len(args) == 1 && (args[0] == "version" || args[0] == "-version" || args[0] == "--version") {
			fmt.Fprintln(a.Out, "botguard-ctl", version.String())
			return nil
		}
		return usageError("缺少命令")
	}
	cmd, rest := args[0]+" "+args[1], args[2:]
	// Every change made here is audited as the operating system user.
	who := a.Env("USER")
	if who == "" {
		if u, err := user.Current(); err == nil {
			who = u.Username
		}
	}
	if who == "" {
		who = "unknown"
	}
	ctx = repository.WithActor(ctx, "cli:"+who, "")
	switch cmd {
	case "migrate up", "migrate status":
		return a.migrate(ctx, args[1], rest)
	case "app create":
		return a.appCreate(ctx, rest)
	case "app list":
		return a.appList(ctx, rest)
	case "app show":
		return a.appShow(ctx, rest)
	case "app enable", "app disable":
		return a.appEnable(ctx, args[1] == "enable", rest)
	case "app risk":
		return a.appRisk(ctx, rest)
	case "origin add", "origin remove":
		return a.origin(ctx, args[1] == "add", rest)
	case "list add":
		return a.listAdd(ctx, rest)
	case "list remove":
		return a.listRemove(ctx, rest)
	case "list show":
		return a.listShow(ctx, rest)
	case "action set":
		return a.actionSet(ctx, rest)
	case "policy save":
		return a.policySave(ctx, rest)
	case "policy list":
		return a.policyList(ctx, rest)
	case "policy rollback":
		return a.policyRollback(ctx, rest)
	case "secret create":
		return a.secretCreate(ctx, rest)
	case "secret revoke":
		return a.secretRevoke(ctx, rest)
	case "admin create":
		return a.adminCreate(ctx, rest)
	case "admin list":
		return a.adminList(ctx, rest)
	case "admin reset-password":
		return a.adminReset(ctx, rest)
	case "admin set-password":
		return a.adminSetPassword(ctx, rest)
	case "admin enable", "admin disable":
		return a.adminStatus(ctx, args[1] == "enable", rest)
	case "secret rotate":
		return a.secretRotate(ctx, rest)
	case "data backup":
		return a.dataBackup(ctx, rest)
	case "data restore":
		return a.dataRestore(ctx, rest)
	case "data purge":
		return a.dataPurge(ctx, rest)
	default:
		return usageError("未知命令：" + cmd)
	}
}

func parse(fs *flag.FlagSet, args []string, required ...string) error {
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		return usageError(err.Error())
	}
	if fs.NArg() > 0 {
		return usageError("多余的参数：" + strings.Join(fs.Args(), " "))
	}
	for _, name := range required {
		if fs.Lookup(name).Value.String() == "" {
			return usageError("缺少参数 -" + name)
		}
	}
	return nil
}

func (a *App) migrate(ctx context.Context, sub string, args []string) error {
	if err := parse(flag.NewFlagSet("migrate", flag.ContinueOnError), args); err != nil {
		return err
	}
	c, err := a.open()
	if err != nil {
		return err
	}
	db, err := c.Raw()
	if err != nil {
		return err
	}
	r, err := migration.Open(ctx, db, c.Driver)
	if err != nil {
		return err
	}
	defer r.Close()
	if sub == "up" {
		path, err := migration.Snapshot(ctx, c)
		if err != nil {
			return fmt.Errorf("迁移前备份数据库失败，没有迁移（设 %s=1 可跳过备份）：%w", migration.SkipSnapshotEnv, err)
		}
		if path != "" {
			fmt.Fprintf(a.Out, "迁移前已备份数据库到 %s\n", path)
		}
		done, err := r.Up(ctx)
		for _, m := range done {
			fmt.Fprintf(a.Out, "已执行 %04d_%s\n", m.Version, m.Name)
		}
		if err != nil {
			return err
		}
		if len(done) == 0 {
			fmt.Fprintln(a.Out, "没有待执行的迁移")
		}
		return nil
	}
	status, err := r.Status(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(a.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "版本\t名称\t状态")
	for _, s := range status {
		state := "待执行"
		if s.AppliedAt != nil {
			state = "已执行 " + s.AppliedAt.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(w, "%04d\t%s\t%s\n", s.Version, s.Name, state)
	}
	return w.Flush()
}

func (a *App) appCreate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("app create", flag.ContinueOnError)
	name := fs.String("name", "", "")
	remark := fs.String("remark", "", "")
	if err := parse(fs, args, "name"); err != nil {
		return err
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	key, err := adm.CreateApp(ctx, *name, *remark)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "已创建应用 %s\napp_key: %s\n下一步：添加允许来源（origin add）、配置 action（action set）、生成密钥对（secret create）。\n", *name, key)
	return nil
}

func (a *App) appList(ctx context.Context, args []string) error {
	if err := parse(flag.NewFlagSet("app list", flag.ContinueOnError), args); err != nil {
		return err
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	apps, err := adm.ListApps(ctx)
	if err != nil {
		return err
	}
	if len(apps) == 0 {
		fmt.Fprintln(a.Out, "还没有应用")
		return nil
	}
	w := tabwriter.NewWriter(a.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "app_key\t名称\t状态\t策略版本\t创建时间")
	for _, s := range apps {
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\n", s.AppKey, s.Name, enabledText(s.Enabled), s.PolicyVersion, s.CreatedAt.UTC().Format(time.RFC3339))
	}
	return w.Flush()
}

func enabledText(b bool) string {
	if b {
		return "启用"
	}
	return "停用"
}

func allowedText(b bool) string {
	if b {
		return "允许"
	}
	return "不允许"
}

func (a *App) appShow(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("app show", flag.ContinueOnError)
	app := fs.String("app", "", "")
	if err := parse(fs, args, "app"); err != nil {
		return err
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	d, err := adm.AppDetail(ctx, *app)
	if err != nil {
		return err
	}
	riskText := "网关默认"
	if d.RiskMedium > 0 && d.RiskHigh > d.RiskMedium {
		riskText = fmt.Sprintf("medium=%d, high=%d", d.RiskMedium, d.RiskHigh)
	}
	fmt.Fprintf(a.Out, "应用：%s（%s）\napp_key：%s\n策略版本：%d\n风险阈值：%s\n\n允许来源：\n", d.Name, enabledText(d.Enabled), d.AppKey, d.PolicyVersion, riskText)
	if len(d.Origins) == 0 {
		fmt.Fprintln(a.Out, "  （无，浏览器请求会全部被拒绝）")
	}
	for _, o := range d.Origins {
		fmt.Fprintf(a.Out, "  %s\n", o)
	}
	fmt.Fprintln(a.Out, "\naction：")
	if len(d.Actions) == 0 {
		fmt.Fprintln(a.Out, "  （无）")
	} else {
		w := tabwriter.NewWriter(a.Out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "  名称\t状态\t模式\t题型\t页面指定\tpuzzles\tdifficulty\t意图绑定\t防双花账本\t安全等级\t精确IP锁定")
		for _, x := range d.Actions {
			fmt.Fprintf(w, "  %s\t%s\t%s\t%s\t%s\t%d\t%d\t%s\t%s\t%s\t%s\n",
				x.Action, enabledText(x.Enabled), x.Mode, x.Kinds,
				allowedText(x.Client), x.Puzzles, x.Difficulty, enabledText(x.RequireIntent), enabledText(x.DurableConsume),
				domain.NormalizeSecurityLevel(x.SecurityLevel), enabledText(x.RejectExactIPChange))
		}
		_ = w.Flush()
	}
	fmt.Fprintln(a.Out, "\n密钥对：")
	if len(d.Secrets) == 0 {
		fmt.Fprintln(a.Out, "  （无）")
		return nil
	}
	w := tabwriter.NewWriter(a.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "  secret_id\t状态\t过期时间\t替换自\t创建时间")
	now := a.Now()
	for _, k := range d.Secrets {
		state := enabledText(k.Enabled)
		if !k.Enabled {
			state = "已吊销"
		} else if k.ExpiresAt.Valid && !now.Before(k.ExpiresAt.Time) {
			state = "已过期"
		}
		exp := "永不"
		if k.ExpiresAt.Valid {
			exp = k.ExpiresAt.Time.UTC().Format(time.RFC3339)
		}
		from := "-"
		if k.RotatedFrom.Valid {
			from = k.RotatedFrom.String
		}
		fmt.Fprintf(w, "  %s\t%s\t%s\t%s\t%s\n", k.SecretID, state, exp, from, k.CreatedAt.UTC().Format(time.RFC3339))
	}
	return w.Flush()
}

func (a *App) appEnable(ctx context.Context, enable bool, args []string) error {
	fs := flag.NewFlagSet("app enable", flag.ContinueOnError)
	app := fs.String("app", "", "")
	if err := parse(fs, args, "app"); err != nil {
		return err
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	if err := adm.SetAppEnabled(ctx, *app, enable); err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "应用 %s 已%s\n", *app, enabledText(enable))
	return nil
}

func (a *App) appRisk(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("app risk", flag.ContinueOnError)
	app := fs.String("app", "", "")
	medium := fs.Int("medium", 0, "")
	high := fs.Int("high", 0, "")
	if err := parse(fs, args, "app"); err != nil {
		return err
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	med, hi := *medium, *high
	if set["medium"] != set["high"] {
		d, err := adm.AppDetail(ctx, *app)
		if err != nil {
			return err
		}
		if !set["medium"] {
			med = d.RiskMedium
		}
		if !set["high"] {
			hi = d.RiskHigh
		}
	}
	if err := adm.SetAppRisk(ctx, *app, med, hi); err != nil {
		return err
	}
	if med == 0 && hi == 0 {
		fmt.Fprintf(a.Out, "应用 %s 风险阈值：使用网关默认配置\n", *app)
		return nil
	}
	fmt.Fprintf(a.Out, "应用 %s 风险阈值：medium=%d，high=%d\n", *app, med, hi)
	return nil
}

func (a *App) listAdd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("list add", flag.ContinueOnError)
	app := fs.String("app", "", "")
	ip := fs.String("ip", "", "")
	effect := fs.String("effect", "", "")
	ttl := fs.Duration("ttl", 0, "")
	remark := fs.String("remark", "", "")
	if err := parse(fs, args, "app", "ip", "effect"); err != nil {
		return err
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	cidr, exp, err := adm.AddListEntry(ctx, *app, *ip, *effect, *remark, *ttl)
	if err != nil {
		return err
	}
	if exp != nil {
		fmt.Fprintf(a.Out, "已添加名单规则 %s（%s，过期时间 %s）\n", cidr, strings.ToLower(strings.TrimSpace(*effect)), exp.Format(time.RFC3339))
	} else {
		fmt.Fprintf(a.Out, "已添加名单规则 %s（%s，永久生效）\n", cidr, strings.ToLower(strings.TrimSpace(*effect)))
	}
	return nil
}

func (a *App) listRemove(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("list remove", flag.ContinueOnError)
	app := fs.String("app", "", "")
	ip := fs.String("ip", "", "")
	if err := parse(fs, args, "app", "ip"); err != nil {
		return err
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	cidr, err := adm.RemoveListEntry(ctx, *app, *ip)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "已移除名单规则 %s\n", cidr)
	return nil
}

func (a *App) listShow(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("list show", flag.ContinueOnError)
	app := fs.String("app", "", "")
	if err := parse(fs, args, "app"); err != nil {
		return err
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	d, err := adm.AppDetail(ctx, *app)
	if err != nil {
		return err
	}
	if len(d.ListEntries) == 0 {
		fmt.Fprintln(a.Out, "（无名单规则）")
		return nil
	}
	w := tabwriter.NewWriter(a.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "IP/网段\t动作\t状态\t过期时间\t创建时间\t备注")
	now := a.Now()
	for _, e := range d.ListEntries {
		state := "生效"
		exp := "永不"
		if e.ExpiresAt.Valid {
			exp = e.ExpiresAt.Time.UTC().Format(time.RFC3339)
			if !e.ExpiresAt.Time.After(now) {
				state = "已过期"
			}
		}
		rem := "-"
		if e.Remark != "" {
			rem = e.Remark
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", e.CIDR, e.Effect, state, exp, e.CreatedAt.UTC().Format(time.RFC3339), rem)
	}
	return w.Flush()
}

func (a *App) origin(ctx context.Context, add bool, args []string) error {
	fs := flag.NewFlagSet("origin", flag.ContinueOnError)
	app := fs.String("app", "", "")
	origin := fs.String("origin", "", "")
	if err := parse(fs, args, "app", "origin"); err != nil {
		return err
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	if add {
		o, err := adm.AddOrigin(ctx, *app, *origin)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "已添加允许来源 %s\n", o)
		return nil
	}
	o, err := adm.RemoveOrigin(ctx, *app, *origin)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "已移除允许来源 %s（已签发的 challenge 和 token 也会随之失效）\n", o)
	return nil
}

func (a *App) actionSet(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("action set", flag.ContinueOnError)
	app := fs.String("app", "", "")
	action := fs.String("action", "", "")
	enabled := fs.Bool("enabled", true, "")
	puzzles := fs.Int("puzzles", logic.DefaultPuzzles, "")
	difficulty := fs.Uint64("difficulty", logic.DefaultDifficulty, "")
	mode := fs.String("mode", domain.ModeAdaptive, "")
	kinds := fs.String("kinds", strings.Join(domain.DefaultKinds, ","), "")
	clientKinds := fs.Bool("client-kinds", false, "")
	requireIntent := fs.Bool("require-intent", false, "")
	durableConsume := fs.Bool("durable-consume", false, "")
	var secLevelVal string
	var rejectExactVal bool
	fs.StringVar(&secLevelVal, "security-level", domain.SecurityStandard, "")
	fs.StringVar(&secLevelVal, "security", domain.SecurityStandard, "")
	fs.BoolVar(&rejectExactVal, "reject-exact-ip", false, "")
	fs.BoolVar(&rejectExactVal, "reject-exact-ip-change", false, "")
	if err := parse(fs, args, "app", "action"); err != nil {
		return err
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["mode"] && set["kinds"] && *mode == domain.ModeSlider {
		return usageError("-mode slider 只出滑块，不能同时指定 -kinds；请改用 -mode interactive -kinds ...")
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	d, err := adm.AppDetail(ctx, *app)
	if err != nil {
		return err
	}
	// Start from the stored policy so unspecified flags keep their values.
	p := domain.ActionPolicy{Enabled: true, Mode: domain.ModeAdaptive, Kinds: domain.DefaultKinds,
		Puzzles: logic.DefaultPuzzles, Difficulty: logic.DefaultDifficulty, SecurityLevel: domain.SecurityStandard}
	for _, x := range d.Actions {
		if x.Action == *action {
			p = domain.ActionPolicy{Enabled: x.Enabled, Mode: x.Mode, Kinds: repository.ParseKinds(x.Kinds),
				ClientSelect: x.Client, Puzzles: x.Puzzles, Difficulty: x.Difficulty,
				RequireIntent: x.RequireIntent, DurableConsume: x.DurableConsume,
				SecurityLevel: domain.NormalizeSecurityLevel(x.SecurityLevel), RejectExactIPChange: x.RejectExactIPChange}
		}
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "enabled":
			p.Enabled = *enabled
		case "puzzles":
			p.Puzzles = *puzzles
		case "difficulty":
			p.Difficulty = *difficulty
		case "mode":
			p.Mode = *mode
		case "client-kinds":
			p.ClientSelect = *clientKinds
		case "require-intent":
			p.RequireIntent = *requireIntent
		case "durable-consume":
			p.DurableConsume = *durableConsume
		case "security-level", "security":
			p.SecurityLevel = strings.ToLower(strings.TrimSpace(secLevelVal))
		case "reject-exact-ip", "reject-exact-ip-change":
			p.RejectExactIPChange = rejectExactVal
		case "kinds":
			p.Kinds = nil
			for _, k := range strings.Split(*kinds, ",") {
				if k = strings.TrimSpace(k); k != "" {
					p.Kinds = append(p.Kinds, k)
				}
			}
		}
	})
	if err := adm.SetAction(ctx, *app, *action, p); err != nil {
		return err
	}
	if p.Mode == domain.ModeSlider {
		p.Mode, p.Kinds = domain.ModeInteractive, []string{domain.KindSlider}
	}
	fmt.Fprintf(a.Out, "action %s：%s，模式 %s，题型 %s，页面指定题型 %s，意图绑定 %s，防双花账本 %s，安全等级 %s，精确IP锁定 %s，puzzles=%d，difficulty=%d（每次验证期望总尝试次数约 %d）\n",
		*action, enabledText(p.Enabled), p.Mode, strings.Join(p.Kinds, ","), allowedText(p.ClientSelect), enabledText(p.RequireIntent), enabledText(p.DurableConsume), p.SecurityLevel, enabledText(p.RejectExactIPChange), p.Puzzles, p.Difficulty, uint64(p.Puzzles)*p.Difficulty)
	fmt.Fprintln(a.Out, "注意：gateway 的 Challenge.MaxDifficulty 会限制实际难度。")
	return nil
}

func (a *App) policySave(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("policy save", flag.ContinueOnError)
	app := fs.String("app", "", "")
	note := fs.String("note", "", "")
	if err := parse(fs, args, "app"); err != nil {
		return err
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	snap, err := adm.SavePolicySnapshot(ctx, *app, *note)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "已保存策略快照 #%d（策略版本 %d）\n", snap.ID, snap.PolicyVersion)
	return nil
}

func (a *App) policyList(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("policy list", flag.ContinueOnError)
	app := fs.String("app", "", "")
	if err := parse(fs, args, "app"); err != nil {
		return err
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	snaps, err := adm.ListPolicySnapshots(ctx, *app)
	if err != nil {
		return err
	}
	if len(snaps) == 0 {
		fmt.Fprintln(a.Out, "（无策略快照）")
		return nil
	}
	w := tabwriter.NewWriter(a.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "编号\t策略版本\t操作人\t创建时间\t备注")
	for _, s := range snaps {
		actor := "-"
		if s.Actor != "" {
			actor = s.Actor
		}
		rem := "-"
		if s.Note != "" {
			rem = s.Note
		}
		fmt.Fprintf(w, "%d\t%d\t%s\t%s\t%s\n", s.ID, s.PolicyVersion, actor, s.CreatedAt.UTC().Format(time.RFC3339), rem)
	}
	return w.Flush()
}

func (a *App) policyRollback(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("policy rollback", flag.ContinueOnError)
	app := fs.String("app", "", "")
	id := fs.Int64("id", 0, "")
	if err := parse(fs, args, "app"); err != nil {
		return err
	}
	setID := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "id" {
			setID = true
		}
	})
	if !setID {
		return usageError("缺少参数 -id")
	}
	if *id <= 0 {
		return usageError("-id 必须为正整数")
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	if err := adm.RollbackPolicySnapshot(ctx, *app, *id); err != nil {
		return err
	}
	d, err := adm.AppDetail(ctx, *app)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "已回滚应用 %s 到策略快照 #%d（已自动保存回滚前快照，当前策略版本 %d）\n", *app, *id, d.PolicyVersion)
	return nil
}

// checkKEK refuses to seal new secrets with a KEK that cannot open the
// existing ones under the same id.
func (a *App) checkKEK(ctx context.Context, adm *logic.AppAdmin) error {
	others, err := adm.CheckKEK(ctx)
	if err != nil {
		return err
	}
	if others {
		fmt.Fprintf(a.Err, "提示：库中有用其他 KEK id 加密的密钥对。如果不是正在轮换 KEK，请确认 %s 的 id 与 gateway 一致。\n", KEKEnv)
	}
	return nil
}

func printSecret(out io.Writer, p credential.SecretPair) {
	fmt.Fprintf(out, "secret_id: %s\nsecret_key: %s\n\n", p.SecretID, p.SecretKey)
	fmt.Fprintln(out, "这是 secret_key 唯一一次显示，数据库只保存加密后的密文。请立即存入业务服务器的配置，不要提交到代码仓库或放进前端。")
}

func (a *App) secretCreate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("secret create", flag.ContinueOnError)
	app := fs.String("app", "", "")
	ttl := fs.Duration("ttl", 0, "")
	if err := parse(fs, args, "app"); err != nil {
		return err
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	if err := a.checkKEK(ctx, adm); err != nil {
		return err
	}
	p, exp, err := adm.CreateSecret(ctx, *app, *ttl)
	if err != nil {
		return err
	}
	if exp != nil {
		fmt.Fprintf(a.Out, "已生成密钥对，过期时间 %s\n", exp.Format(time.RFC3339))
	} else {
		fmt.Fprintln(a.Out, "已生成密钥对，永不过期（可用 secret revoke 吊销）")
	}
	printSecret(a.Out, p)
	return nil
}

func (a *App) secretRevoke(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("secret revoke", flag.ContinueOnError)
	id := fs.String("secret", "", "")
	if err := parse(fs, args, "secret"); err != nil {
		return err
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	if err := adm.RevokeSecret(ctx, *id); err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "密钥对 %s 已吊销\n", *id)
	return nil
}

func (a *App) secretRotate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("secret rotate", flag.ContinueOnError)
	id := fs.String("secret", "", "")
	grace := fs.Duration("grace", 24*time.Hour, "")
	ttl := fs.Duration("ttl", 0, "")
	if err := parse(fs, args, "secret"); err != nil {
		return err
	}
	adm, err := a.admin(ctx)
	if err != nil {
		return err
	}
	if err := a.checkKEK(ctx, adm); err != nil {
		return err
	}
	p, oldUntil, err := adm.RotateSecret(ctx, *id, *grace, *ttl)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "已生成替换密钥对；旧密钥对 %s 最晚在 %s 失效\n", *id, oldUntil.Format(time.RFC3339))
	printSecret(a.Out, p)
	return nil
}

func (a *App) console(ctx context.Context) (*logic.Console, error) {
	c, err := a.conn(ctx)
	if err != nil {
		return nil, err
	}
	return &logic.Console{Admins: repository.NewAdmins(c), Audit: repository.NewAppAdmin(c), Now: a.Now}, nil
}

func printPassword(out io.Writer, username, pw string) {
	fmt.Fprintf(out, "username: %s\npassword: %s\n\n", username, pw)
	fmt.Fprintln(out, "这是密码唯一一次显示。首次登录后台时必须修改密码。")
}

func (a *App) adminCreate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("admin create", flag.ContinueOnError)
	username := fs.String("username", "", "")
	role := fs.String("role", logic.RoleOwner, "")
	name := fs.String("name", "", "")
	if err := parse(fs, args, "username"); err != nil {
		return err
	}
	c, err := a.console(ctx)
	if err != nil {
		return err
	}
	pw, err := c.CreateAdmin(ctx, nil, "", *username, *name, *role)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "已创建管理员（%s）\n", logic.RoleNames[*role])
	printPassword(a.Out, strings.ToLower(strings.TrimSpace(*username)), pw)
	return nil
}

func (a *App) adminList(ctx context.Context, args []string) error {
	if err := parse(flag.NewFlagSet("admin list", flag.ContinueOnError), args); err != nil {
		return err
	}
	c, err := a.console(ctx)
	if err != nil {
		return err
	}
	list, err := c.Admins.List(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(a.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "用户名\t显示名\t角色\t状态\t动态码\t最近登录")
	for _, ad := range list {
		last := "从未"
		if ad.LastLoginAt.Valid {
			last = ad.LastLoginAt.Time.UTC().Format(time.RFC3339)
		}
		totpText := "未开启"
		if ad.TOTPEnabled() {
			totpText = "已开启"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", ad.Username, ad.DisplayName, logic.RoleNames[ad.Role], enabledText(ad.Enabled()), totpText, last)
	}
	return w.Flush()
}

func (a *App) adminByName(ctx context.Context, c *logic.Console, username string) (*repository.Admin, error) {
	ad, err := c.Admins.ByUsername(ctx, strings.ToLower(strings.TrimSpace(username)))
	if errors.Is(err, domain.ErrNotFound) {
		return nil, fmt.Errorf("管理员 %s 不存在", username)
	}
	return ad, err
}

func (a *App) adminReset(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("admin reset-password", flag.ContinueOnError)
	username := fs.String("username", "", "")
	if err := parse(fs, args, "username"); err != nil {
		return err
	}
	c, err := a.console(ctx)
	if err != nil {
		return err
	}
	ad, err := a.adminByName(ctx, c, *username)
	if err != nil {
		return err
	}
	pw, err := c.ResetPassword(ctx, nil, "", ad.ID)
	if err != nil {
		return err
	}
	fmt.Fprintln(a.Out, "已重置密码，该账号所有已登录的会话已失效")
	printPassword(a.Out, ad.Username, pw)
	return nil
}

func (a *App) adminStatus(ctx context.Context, enable bool, args []string) error {
	fs := flag.NewFlagSet("admin status", flag.ContinueOnError)
	username := fs.String("username", "", "")
	if err := parse(fs, args, "username"); err != nil {
		return err
	}
	c, err := a.console(ctx)
	if err != nil {
		return err
	}
	ad, err := a.adminByName(ctx, c, *username)
	if err != nil {
		return err
	}
	// The CLI is the recovery path, so it acts without a console principal;
	// the last-owner guard still applies.
	if !enable && ad.Role == logic.RoleOwner && ad.Enabled() {
		n, err := c.Admins.CountEnabledOwners(ctx)
		if err != nil {
			return err
		}
		if n <= 1 {
			return errors.New("这是唯一启用的超级管理员，不能停用")
		}
	}
	op := "admin.disable"
	if enable {
		op = "admin.enable"
	}
	if err := c.Admins.SetStatus(repository.Audited(ctx, op, "", nil), ad.ID, enable); err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "管理员 %s 已%s\n", ad.Username, enabledText(enable))
	return nil
}

const AdminPasswordEnv = "BOTGUARD_ADMIN_PASSWORD"

func (a *App) adminSetPassword(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("admin set-password", flag.ContinueOnError)
	username := fs.String("username", "", "")
	weak := fs.Bool("allow-weak", false, "")
	if err := parse(fs, args, "username"); err != nil {
		return err
	}
	pw := a.Env(AdminPasswordEnv)
	if pw == "" {
		return usageError("请通过环境变量 " + AdminPasswordEnv + " 提供新密码")
	}
	c, err := a.console(ctx)
	if err != nil {
		return err
	}
	ad, err := a.adminByName(ctx, c, *username)
	if err != nil {
		return err
	}
	if err := c.SetPassword(ctx, ad.ID, pw, *weak); err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "管理员 %s 的密码已设置，该账号所有已登录的会话已失效\n", ad.Username)
	if *weak {
		fmt.Fprintln(a.Err, "警告：已跳过密码强度要求。弱密码只能用于本地测试环境，不要用于对外开放的管理后台。")
	}
	return nil
}

func (a *App) dataPurge(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("data purge", flag.ContinueOnError)
	auditDays := fs.Int("audit-days", 180, "")
	secretDays := fs.Int("secret-days", 30, "")
	eventDays := fs.Int("event-days", 30, "")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *auditDays < 0 || *secretDays < 0 || *eventDays < 0 {
		return usageError("天数不能为负数")
	}
	db, err := a.conn(ctx)
	if err != nil {
		return err
	}
	day := 24 * time.Hour
	p, err := repository.NewRetention(db, time.Duration(*auditDays)*day, time.Duration(*secretDays)*day, time.Duration(*eventDays)*day).Purge(ctx, a.Now())
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "已删除审计日志 %d 条、失效密钥对 %d 个、事件 %d 条、过期名单 %d 条、过期消费记录 %d 条\n", p.AuditLog, p.Secrets, p.Events, p.ListEntries, p.ConsumedTokens)
	return nil
}

// sqlitePath is the configured SQLite file. Unlike open it never creates one.
func (a *App) sqlitePath() (string, store.Config, error) {
	cfg, err := store.Config{Driver: a.Env(DriverEnv), DataSource: a.Env(DSNEnv)}.Resolve(a.Env(LegacyDSNEnv))
	if err != nil {
		return "", cfg, fmt.Errorf("%s / %s 无效：%w", DriverEnv, DSNEnv, err)
	}
	if store.Driver(cfg.Driver) != store.SQLite {
		return "", cfg, errNoSQLite("使用的是 MySQL，请用 mysqldump 和 mysql 命令备份、恢复，见 docs/deploy.md「备份」")
	}
	path, err := filepath.Abs(cfg.DataSource)
	return path, cfg, err
}

func (a *App) dataBackup(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("data backup", flag.ContinueOnError)
	out := fs.String("out", "", "")
	if err := parse(fs, args, "out"); err != nil {
		return err
	}
	path, cfg, err := a.sqlitePath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return errNoSQLite("数据库还不存在：" + path)
	} else if err != nil {
		return err
	}
	db, err := store.Open(cfg)
	if err != nil {
		return err
	}
	if err := store.Snapshot(ctx, db, *out); err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "已备份数据库 %s 到 %s\n", path, *out)
	return nil
}

func (a *App) dataRestore(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("data restore", flag.ContinueOnError)
	in := fs.String("in", "", "")
	if err := parse(fs, args, "in"); err != nil {
		return err
	}
	path, _, err := a.sqlitePath()
	if err != nil {
		return err
	}
	latest, err := migration.Latest(store.SQLite)
	if err != nil {
		return err
	}
	keep := path + ".before-restore-" + a.Now().UTC().Format("20060102T150405Z")
	old, err := store.Restore(ctx, path, *in, keep, func(db *sql.DB) error {
		v, err := migration.Applied(ctx, db, store.SQLite)
		if err != nil {
			return err
		}
		if v == 0 {
			return errors.New("这不是 BotGuard 的数据库")
		}
		if v > latest {
			return fmt.Errorf("备份的库结构版本 %d 比当前程序（%d）新，请先升级程序", v, latest)
		}
		return nil
	})
	if errors.Is(err, store.ErrInUse) {
		return errors.New("数据库正在使用中，先停掉 gateway 和管理后台")
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "已恢复数据库 %s\n", path)
	if old != "" {
		fmt.Fprintf(a.Out, "原来的数据库保留在 %s\n", old)
	}
	return nil
}
