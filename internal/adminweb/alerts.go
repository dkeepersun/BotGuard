package adminweb

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/logic"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/alert"
	"github.com/zeromicro/go-zero/rest/pathvar"
)

var alertRules = map[string]string{
	alert.RuleDependency: "依赖故障", alert.RuleGatewayLost: "gateway 失联", alert.RuleUnavailable: "服务不可用（503）",
	alert.RuleDegraded: "容量降级", alert.RuleRateLimited: "限流激增", alert.RuleAttack: "应用被刷",
}

var alertKinds = map[string]string{
	alert.KindDingTalk: "钉钉", alert.KindFeishu: "飞书", alert.KindWeCom: "企业微信", alert.KindWebhook: "通用 Webhook",
}

type alertChannelRow struct {
	repository.AlertChannel
	Rules    []string
	Delivery *alert.Delivery
}

type alertsView struct {
	Now       time.Time
	On, KEK   bool
	Channels  []alertChannelRow
	Current   []alert.Alert
	History   []alert.Notice
	Rules     []string
	Remind    int
	CheckedAt int64
	// Stalled: watching is on, but nobody has looked for a while.
	Stalled bool
}

func (s *Server) alertsPage(w http.ResponseWriter, r *http.Request, p *logic.Principal) {
	ctx := r.Context()
	channels, err := s.Alerts.Channels.List(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	st, err := s.Alerts.Store.Load(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	history, err := s.Alerts.Store.History(ctx, 100)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	now := s.Now()
	v := alertsView{Now: now, On: s.AlertsOn, KEK: s.Alerts.Sealer != nil, Current: st.Current(), History: history, Rules: alert.Rules,
		Remind: int(s.Alerts.Remind / time.Hour), CheckedAt: st.CheckedAt}
	v.Stalled = v.On && st.CheckedAt > 0 && now.Sub(time.Unix(st.CheckedAt, 0)) > 5*time.Minute
	for _, c := range channels {
		row := alertChannelRow{AlertChannel: c, Delivery: st.Deliveries[c.ID]}
		if row.Delivery != nil && row.Delivery.Version != c.Version {
			row.Delivery = nil // about the settings before the last edit
		}
		muted := strings.Split(c.Muted, ",")
		for _, rule := range alert.Rules {
			if !contains(muted, rule) {
				row.Rules = append(row.Rules, rule)
			}
		}
		v.Channels = append(v.Channels, row)
	}
	s.render(w, r, "alerts.html", View{Title: "告警通知", Active: "alerts", Me: p, Data: v})
}

func (s *Server) alertSave(w http.ResponseWriter, r *http.Request, p *logic.Principal) (string, error) {
	in := logic.ChannelInput{Name: r.PostFormValue("name"), Kind: r.PostFormValue("kind"), URL: r.PostFormValue("url"),
		Secret: r.PostFormValue("secret"), Rules: r.PostForm["rules"], Enabled: true}
	if raw := r.PostFormValue("id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return "", domain.ErrNotFound
		}
		in.ID, in.Enabled = id, r.PostFormValue("enabled") == "1"
	}
	if err := s.Alerts.SaveChannel(s.actor(r, p), in); err != nil {
		return "", err
	}
	if in.ID == 0 {
		return "渠道已添加，点“发送测试”确认能收到消息", nil
	}
	return "渠道已保存", nil
}

func alertID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(pathvar.Vars(r)["id"], 10, 64)
	if err != nil {
		return 0, domain.ErrNotFound
	}
	return id, nil
}

func (s *Server) alertStatus(w http.ResponseWriter, r *http.Request, p *logic.Principal) (string, error) {
	id, err := alertID(r)
	if err != nil {
		return "", err
	}
	on := r.PostFormValue("enabled") == "1"
	return map[bool]string{true: "渠道已启用", false: "渠道已停用"}[on], s.Alerts.SetChannelEnabled(s.actor(r, p), id, on)
}

func (s *Server) alertDelete(w http.ResponseWriter, r *http.Request, p *logic.Principal) (string, error) {
	id, err := alertID(r)
	if err != nil {
		return "", err
	}
	return "渠道已删除", s.Alerts.DeleteChannel(s.actor(r, p), id)
}

func (s *Server) alertTest(w http.ResponseWriter, r *http.Request, p *logic.Principal) (string, error) {
	id, err := alertID(r)
	if err != nil {
		return "", err
	}
	// Each test posts to a group; robots block one that posts too often.
	n, _, err := s.Console.Limiter.Take(r.Context(), "alert_test", "all", 5, time.Minute)
	if err != nil {
		return "", err
	}
	if n > 5 {
		return "", fmt.Errorf("%w: 测试太频繁，请一分钟后再试", logic.ErrInvalid)
	}
	return "测试消息已发送，请到群里确认", s.Alerts.TestChannel(r.Context(), id)
}
