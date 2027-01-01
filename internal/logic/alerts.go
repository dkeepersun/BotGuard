package logic

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/alert"
	"github.com/dkeepersun/BotGuard/internal/service/sealer"
	"github.com/zeromicro/go-zero/core/logx"
)

// maxAlertChannels bounds how many destinations one deployment has.
const maxAlertChannels = 10

// GatewayStale: no summary for this long and a gateway is presumed gone.
const GatewayStale = 3 * time.Minute

// anomalyWindow is how recent a gateway's anomaly must be to count as
// happening now: a minute is reported up to 75 seconds after it began, plus
// the length of the minute.
const anomalyWindow = 3 * time.Minute

// Dependency is one thing BotGuard needs, as the system page checks it.
type Dependency struct {
	Name   string
	OK     bool
	Detail string
	// Unknown: it could not be checked because something else is down.
	Unknown bool
}

// Alerts manages the destinations and watches the deployment. It runs in the
// console, not the gateway: when Redis fails a gateway cannot even record
// that it answers 503.
type Alerts struct {
	Channels *repository.AlertChannels
	Store    *repository.AlertStore
	Health   *repository.HealthStore
	State    *repository.State
	Apps     *repository.AppAdmin
	// Sealer is nil without a KEK: no channel can be saved then.
	Sealer *sealer.Sealer
	Sender *alert.Sender
	// AllowPrivateWebhook lets KindWebhook channels target loopback and
	// private networks; link-local / cloud metadata stays blocked.
	AllowPrivateWebhook bool
	// Checks reports the dependencies. RedisName is Redis's name in it.
	Checks    func(ctx context.Context) []Dependency
	RedisName string
	Interval  time.Duration
	// Remind repeats an alert that lasts; 0 never does.
	Remind time.Duration
	Now    func() time.Time

	id    string
	local *alert.State
	// ahead: local holds what Redis does not (it was down, or saving failed).
	ahead  bool
	leader bool
	// base is local as Redis last had it.
	base *alert.State
	// unread counts the failures in a row to read the state on taking over.
	unread int
	// unlogged entries wait for Redis to go into the history.
	unlogged []alert.Notice
	// known are the last channels read, for when the database is down;
	// read is false until that worked once.
	known []repository.AlertChannel
	read  bool
}

// ChannelInput is a channel as an admin enters it.
type ChannelInput struct {
	ID      int64 // 0 creates
	Name    string
	Kind    string // ignored when editing
	URL     string // empty when editing keeps the saved address and secret
	Secret  string
	Rules   []string // wanted
	Enabled bool
}

func (a *Alerts) SaveChannel(ctx context.Context, in ChannelInput) error {
	if a.Sealer == nil {
		return invalid("没有配置 BOTGUARD_SECRET_KEK，不能保存告警渠道")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 32 || strings.ContainsAny(name, "\r\n\t") {
		return invalid("名称不能为空，最多 32 个字")
	}
	muted := make([]string, 0, len(alert.Rules))
	for _, r := range alert.Rules {
		if !containsString(in.Rules, r) {
			muted = append(muted, r)
		}
	}
	if len(muted) == len(alert.Rules) {
		return invalid("至少选择一种告警内容；暂时不想收到时可以停用这个渠道")
	}
	c := repository.AlertChannel{Kind: in.Kind}
	op := "alert.create"
	if in.ID != 0 {
		op = "alert.update"
		old, err := a.Channels.Get(ctx, in.ID)
		if err != nil {
			return err
		}
		c = *old
	} else {
		b := make([]byte, 12)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		c.Key = "alert_" + hex.EncodeToString(b)
	}
	t := alert.Target{URL: strings.TrimSpace(in.URL), Secret: strings.TrimSpace(in.Secret)}
	if t.URL == "" && in.ID != 0 {
		if t.Secret != "" {
			return invalid("修改签名密钥时，请把地址也重新填写一遍")
		}
	} else {
		if err := t.CheckWith(c.Kind, a.allowPrivateWebhook()); err != nil {
			return invalid("%s", err.Error())
		}
		raw, err := json.Marshal(t)
		if err != nil {
			return err
		}
		if c.KEKID, c.Ciphertext, err = a.Sealer.Seal(c.Key, raw); err != nil {
			return err
		}
		c.Host, c.Signed = t.Hint(), t.Secret != ""
	}
	c.Name, c.Muted, c.Enabled = name, strings.Join(muted, ","), in.Enabled
	ctx = repository.Audited(ctx, op, name, map[string]any{"name": name, "kind": c.Kind, "host": c.Host, "enabled": c.Enabled, "address_changed": t.URL != ""})
	if in.ID != 0 {
		return a.Channels.Update(ctx, c)
	}
	err := a.Channels.Create(ctx, c, maxAlertChannels)
	if errors.Is(err, repository.ErrTooMany) {
		return invalid("最多 %d 个告警渠道", maxAlertChannels)
	}
	return err
}

func (a *Alerts) SetChannelEnabled(ctx context.Context, id int64, enabled bool) error {
	c, err := a.Channels.Get(ctx, id)
	if err != nil {
		return err
	}
	c.Enabled = enabled
	op := "alert.disable"
	if enabled {
		op = "alert.enable"
	}
	return a.Channels.Update(repository.Audited(ctx, op, c.Name, nil), *c)
}

func (a *Alerts) DeleteChannel(ctx context.Context, id int64) error {
	c, err := a.Channels.Get(ctx, id)
	if err != nil {
		return err
	}
	return a.Channels.Delete(repository.Audited(ctx, "alert.delete", c.Name, nil), *c)
}

// TestChannel sends a test message now, also to a disabled channel.
func (a *Alerts) TestChannel(ctx context.Context, id int64) error {
	c, err := a.Channels.Get(ctx, id)
	if err != nil {
		return err
	}
	t, err := a.open(*c)
	if err == nil {
		err = a.Sender.SendWith(ctx, c.Kind, t, []alert.Notice{{Status: alert.Firing, Rule: "test", Key: "test", Title: "测试消息",
			Detail: "收到这条消息说明告警渠道「" + c.Name + "」可以正常使用，不需要处理。", StartedAt: a.Now().Unix()}}, a.allowPrivateWebhook())
	}
	if err != nil {
		return invalid("测试消息没有发出去：%s", err.Error())
	}
	return nil
}

var errSealed = errors.New("无法解密保存的地址（KEK 已更换），请编辑这个渠道，重新填写地址")

func (a *Alerts) open(c repository.AlertChannel) (alert.Target, error) {
	var t alert.Target
	if a.Sealer == nil {
		return t, errors.New("没有配置 BOTGUARD_SECRET_KEK，无法解密保存的地址")
	}
	raw, err := a.Sealer.Open(c.KEKID, c.Key, c.Ciphertext)
	if err != nil || json.Unmarshal(raw, &t) != nil {
		return t, errSealed
	}
	return t, nil
}

// Run watches until ctx ends.
func (a *Alerts) Run(ctx context.Context) {
	tick := time.NewTicker(a.Interval)
	defer tick.Stop()
	for {
		a.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Tick looks once and sends what is due. Not for concurrent use.
func (a *Alerts) Tick(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			logx.Errorf("alert watcher: %v", r)
		}
	}()
	if a.id == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		a.id = hex.EncodeToString(b)
	}
	if a.local == nil {
		a.local, a.base = &alert.State{}, &alert.State{}
	}
	// With Redis down every console sends: twice is better than never.
	rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	lead, err := a.Store.Lease(rctx, a.id, max(3*a.Interval, 90*time.Second))
	redisUp := err == nil
	ready := true
	if redisUp {
		ready = a.sync(rctx, lead)
	}
	cancel()
	a.leader = lead && redisUp && ready
	if redisUp && !a.leader {
		// Another console sends. Keep the channels at hand, to take over
		// even while the database is down.
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		a.channels(cctx)
		return
	}

	now := a.Now()
	octx, cancel := context.WithTimeout(ctx, 10*time.Second)
	changes := a.local.Observe(now, a.look(octx, now))
	cancel()
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	channels, known := a.channels(cctx)
	cancel()
	for _, n := range changes {
		if n.Status == alert.Resolved {
			logx.Infof("alert over: %s", n.Title)
		} else {
			logx.Alert(fmt.Sprintf("alert: %s: %s", n.Title, n.Detail))
		}
	}
	a.log(changes)
	// Without the channels, who was told what must not be touched.
	if known {
		a.send(ctx, now, channels)
	}

	sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	a.ahead = a.Store.Save(sctx, a.local) != nil
	if a.ahead {
		return
	}
	a.base = a.local.Clone()
	if len(a.unlogged) > 0 {
		if err := a.Store.Append(sctx, a.unlogged); err != nil {
			logx.Errorf("alert history: %v", err)
			return
		}
		a.unlogged = nil
	}
}

// log keeps entries for the history until Redis takes them.
func (a *Alerts) log(n []alert.Notice) {
	a.unlogged = append(a.unlogged, n...)
	if drop := len(a.unlogged) - 200; drop > 0 {
		a.unlogged = a.unlogged[drop:]
	}
}

// sync brings local in line with Redis, which answers. False: not now.
func (a *Alerts) sync(ctx context.Context, lead bool) bool {
	if lead && a.leader && !a.ahead {
		a.takeOver(ctx)
		return true
	}
	st, err := a.Store.Load(ctx)
	if err != nil {
		// Starting from nothing would repeat messages and lose recoveries;
		// after a few tries that is still better than silence.
		a.unread++
		logx.Errorf("read alert state: %v", err)
		return a.unread > 3
	}
	a.unread = 0
	// Sent alone while Redis was out of reach. If nobody else saved since,
	// local is simply the newer state; otherwise only what this console
	// announced itself is news.
	alone := a.ahead
	if st.CheckedAt < a.base.CheckedAt || alone && lead && st.CheckedAt == a.base.CheckedAt {
		// Older than what was read before: Redis lost its data. Then local
		// is the better copy too.
		if lead {
			a.takeOver(ctx)
		}
		return true
	}
	if alone {
		if own := a.local.NewSince(a.base); lead {
			st.Adopt(own) // already in unlogged
		} else if len(own) > 0 {
			if err := a.Store.HandOver(ctx, own); err != nil {
				logx.Errorf("hand over alerts: %v", err)
				return true
			}
		}
	}
	a.local, a.base, a.ahead = st, st.Clone(), false
	if lead {
		a.takeOver(ctx)
	} else {
		a.unlogged = nil // the console that sends keeps the history
	}
	return true
}

// takeOver adds what other consoles announced while cut off from Redis.
func (a *Alerts) takeOver(ctx context.Context) {
	own, err := a.Store.TakeOver(ctx)
	if err != nil {
		logx.Errorf("take over alerts: %v", err)
		return
	}
	a.log(a.local.Adopt(own))
}

// channels returns the enabled channels, the last known ones when the
// database does not answer, and whether they are known at all.
func (a *Alerts) channels(ctx context.Context) ([]repository.AlertChannel, bool) {
	all, err := a.Channels.List(ctx)
	if err != nil {
		logx.Errorf("read alert channels: %v", err)
		return a.known, a.read
	}
	a.reseal(ctx, all)
	a.known, a.read = nil, true
	for _, c := range all {
		if c.Enabled {
			a.known = append(a.known, c)
		}
	}
	return a.known, true
}

// Reseal moves the saved addresses to the active KEK, so the previous one
// can be removed. The watcher does it too; this is for when it is off.
func (a *Alerts) Reseal(ctx context.Context) error {
	all, err := a.Channels.List(ctx)
	if err == nil {
		a.reseal(ctx, all)
	}
	return err
}

func (a *Alerts) reseal(ctx context.Context, all []repository.AlertChannel) {
	if a.Sealer == nil {
		return
	}
	for _, c := range all {
		if c.KEKID == a.Sealer.Active() {
			continue
		}
		raw, err := a.Sealer.Open(c.KEKID, c.Key, c.Ciphertext)
		if err != nil {
			continue // sending says so
		}
		id, ct, err := a.Sealer.Seal(c.Key, raw)
		if err == nil {
			err = a.Channels.Reseal(ctx, c, id, ct)
		}
		if err != nil {
			logx.Errorf("reseal alert channel %d: %v", c.ID, err)
		}
	}
}

func (a *Alerts) allowPrivateWebhook() bool {
	return a.AllowPrivateWebhook || (a.Sender != nil && a.Sender.AllowPrivate)
}

func (a *Alerts) send(ctx context.Context, now time.Time, channels []repository.AlertChannel) {
	allowPrivate := a.allowPrivateWebhook()
	dests := make([]alert.Channel, len(channels))
	for i, c := range channels {
		dests[i] = alert.Channel{ID: c.ID, Version: c.Version, Muted: map[string]bool{}}
		for _, r := range strings.Split(c.Muted, ",") {
			dests[i].Muted[r] = true
		}
	}
	a.local.Keep(dests)
	due := make([][]alert.Notice, len(channels))
	errs := make([]error, len(channels))
	var wg sync.WaitGroup
	for i, c := range channels {
		if due[i] = a.local.Due(now, dests[i], a.Remind); len(due[i]) == 0 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			t, err := a.open(c)
			if err == nil {
				err = a.Sender.SendWith(ctx, c.Kind, t, due[i], allowPrivate)
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	for i, c := range channels {
		if len(due[i]) == 0 {
			continue
		}
		if errs[i] != nil {
			logx.Errorf("send alert to channel %d (%s): %v", c.ID, c.Kind, errs[i])
		}
		a.local.Done(now, c.ID, due[i], errs[i])
	}
}

// look gathers everything that is wrong now.
func (a *Alerts) look(ctx context.Context, now time.Time) alert.Observation {
	o := alert.Observation{Unknown: map[string]bool{}}
	redisUp := true
	for _, d := range a.Checks(ctx) {
		if d.OK {
			continue
		}
		if d.Unknown {
			o.Unknown["dependency:"+d.Name] = true
			continue
		}
		if d.Name == a.RedisName {
			redisUp = false
		}
		o.Conditions = append(o.Conditions, alert.Condition{Key: "dependency:" + d.Name, Rule: alert.RuleDependency, Title: d.Name + " 异常", Detail: d.Detail})
	}
	unknown := func(err error, rules ...string) {
		if err != nil {
			logx.Errorf("alert probe %s: %v", rules[0], err)
		}
		for _, r := range rules {
			o.Unknown[r] = true
		}
	}
	if !redisUp {
		unknown(nil, alert.RuleGatewayLost, alert.RuleUnavailable, alert.RuleDegraded, alert.RuleRateLimited, alert.RuleAttack)
		return o
	}
	if err := a.lost(ctx, now, &o); err != nil {
		unknown(err, alert.RuleGatewayLost)
	}
	if err := a.anomalies(ctx, now, &o); err != nil {
		unknown(err, alert.RuleUnavailable, alert.RuleDegraded, alert.RuleRateLimited)
	}
	if err := a.attacks(ctx, &o); err != nil {
		unknown(err, alert.RuleAttack)
	}
	return o
}

// lost finds gateways that stopped reporting. One that another gateway took
// over from (a recreated container has a new host name) is not lost.
func (a *Alerts) lost(ctx context.Context, now time.Time, o *alert.Observation) error {
	const forget = 24 * time.Hour
	list, err := a.Health.Instances(ctx, now.Add(-2*forget))
	if err != nil {
		return err
	}
	var gone []repository.Instance
	var started []time.Time
	listed := map[string]bool{}
	for _, in := range list {
		listed["gateway_lost:"+in.Name] = true
		age := now.Sub(in.LastSeen)
		switch {
		case age > forget:
			o.Forget = append(o.Forget, "gateway_lost:"+in.Name)
		case age > GatewayStale:
			gone = append(gone, in)
		}
	}
	// Redis lost its data: a gateway that was gone is no less gone.
	for k, x := range a.local.Alerts {
		if x.Rule != alert.RuleGatewayLost || !x.Active || x.ResolvedAt != 0 || listed[k] {
			continue
		}
		if now.Sub(time.Unix(x.Since, 0)) > forget {
			o.Forget = append(o.Forget, k)
		} else {
			o.Unknown[k] = true
		}
	}
	if len(gone) == 0 {
		return nil
	}
	// Also those that have stopped since: what they took over from stays
	// replaced.
	for _, in := range list {
		if now.Sub(in.LastSeen) > forget {
			continue
		}
		first, err := a.Health.FirstMinute(ctx, in.Name)
		if err != nil {
			return err
		}
		started = append(started, first)
	}
	sort.Slice(gone, func(i, j int) bool { return gone[i].LastSeen.Before(gone[j].LastSeen) })
	sort.Slice(started, func(i, j int) bool { return started[i].Before(started[j]) })
	for _, in := range gone {
		replaced := false
		for i, t := range started {
			// LastSeen starts its last full minute, so whatever took over
			// began in a later one; the same minute is a neighbour.
			if d := t.Sub(in.LastSeen); d > 0 && d <= 10*time.Minute {
				started = append(started[:i], started[i+1:]...)
				replaced = true
				break
			}
		}
		if !replaced {
			o.Conditions = append(o.Conditions, alert.Condition{Key: "gateway_lost:" + in.Name, Rule: alert.RuleGatewayLost, Title: "gateway 失联：" + in.Name,
				Detail: "最后一次上报是 " + in.LastSeen.In(time.FixedZone("CST", 8*3600)).Format("01-02 15:04") + "，进程可能已停止，或连不上 Redis"})
		}
	}
	return nil
}

var anomalyTitles = map[string]string{
	repository.AnomalyUnavailable: "验证服务返回 503",
	repository.AnomalyDegraded:    "图片题容量降级",
	repository.AnomalyRateLimited: "限流拒绝激增",
}

// anomalies turns the gateways' recent anomalies into one condition a kind.
func (a *Alerts) anomalies(ctx context.Context, now time.Time, o *alert.Observation) error {
	list, err := a.Health.Anomalies(ctx, 500)
	if err != nil {
		return err
	}
	lines := map[string][]string{}
	seen := map[string]bool{}
	for _, x := range list { // newest first
		if now.Sub(time.Unix(x.At, 0)) > anomalyWindow || anomalyTitles[x.Kind] == "" || seen[x.Kind+" "+x.Instance] {
			continue
		}
		seen[x.Kind+" "+x.Instance] = true
		lines[x.Kind] = append(lines[x.Kind], x.Instance+"："+x.Detail)
	}
	for _, kind := range []string{repository.AnomalyUnavailable, repository.AnomalyDegraded, repository.AnomalyRateLimited} {
		if l := lines[kind]; len(l) > 0 {
			sort.Strings(l)
			// The anomaly kinds are also the rule names.
			o.Conditions = append(o.Conditions, alert.Condition{Key: kind, Rule: kind, Title: anomalyTitles[kind], Detail: strings.Join(l, "\n")})
		}
	}
	return nil
}

func (a *Alerts) attacks(ctx context.Context, o *alert.Observation) error {
	apps, err := a.Apps.ListApps(ctx)
	if err != nil {
		return err
	}
	for _, app := range apps {
		if !app.Enabled {
			continue
		}
		on, err := a.State.UnderAttack(ctx, app.ID)
		if err != nil {
			return err
		}
		if on {
			o.Conditions = append(o.Conditions, alert.Condition{Key: "attack:" + app.AppKey, Rule: alert.RuleAttack, Title: "应用「" + oneLine(app.Name) + "」进入被刷模式",
				Detail: "图片题短时间内大量答错，风险等级已自动上调一级（" + app.AppKey + "）"})
		}
	}
	return nil
}

// oneLine keeps a name from passing for further lines of a message.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
