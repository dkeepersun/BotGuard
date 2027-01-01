package adminweb

import (
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dkeepersun/BotGuard/internal/logic"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/risk"
)

// Event history: the database copy of the events, searchable over the
// retention period (docs/admin.md 事件检索).

const historyPageSize = 50

// localTime is the datetime-local format the history form uses, in CST.
const localTime = "2006-01-02T15:04"

type historyView struct {
	Apps []repository.AppSummary
	// Enabled is false when this console has no event log.
	Enabled bool
	Days    int
	// Form values, echoed back.
	App, Type, Result, Level, Reason, Action, Kind, IP, Request, From, To string
	Rows                                                                  []RecentEvent
	// NextURL continues after the last row; empty on the last page.
	NextURL string
	// Paged is set when this is not the first page; FirstURL is the first
	// page with the same filters.
	Paged    bool
	FirstURL string
	// Dropped counts events that fell off a full queue in the last 24 hours,
	// before any console stored them.
	Dropped int64
	Error   string
	// Option lists for the selects.
	Reasons, Results []Ranked
	Kinds            []string
}

// historyReasons are the risk reason codes offered in the filter.
var historyReasons = []string{risk.ReasonWebdriver, risk.ReasonHeadlessUA, risk.ReasonAutomationGlobals, risk.ReasonCDP,
	risk.ReasonNativeTampered, risk.ReasonWorkerMismatch, risk.ReasonMediaMismatch, risk.ReasonCanvasTampered,
	risk.ReasonUntrustedEvent, risk.ReasonSoftwareGL, risk.ReasonZeroOuter, risk.ReasonPermissionMismatch,
	risk.ReasonUAPlatformMismatch, risk.ReasonNoLanguages, risk.ReasonDesktopNoPlugins, risk.ReasonClickWithoutMove, risk.ReasonFastClick,
	risk.ReasonNoInteraction, risk.ReasonDesktopTouch, risk.ReasonUAHeaderMismatch, risk.ReasonClientHintsMismatch, risk.ReasonTLSUAMismatch,
	risk.ReasonIDCNetwork, risk.ReasonUnsealedSignals, risk.ReasonNoSignals, risk.ReasonChallengeGrinding, risk.ReasonSessionMismatch,
	risk.ReasonIntentHighRate, risk.ReasonIntentFailures, risk.ReasonIPRecentFailures,
	risk.ReasonPrefixFailures, risk.ReasonIPHighRate, risk.ReasonIPChanged, risk.ReasonExactIPChanged, risk.ReasonVerifyIPChanged,
	risk.ReasonSolveTooFast, risk.ReasonPointerMismatch, risk.ReasonTrajectorySmooth, risk.ReasonClickPathSuspicious,
	risk.ReasonAgentReasoningPause, risk.ReasonDwellSuspicious,
	risk.ReasonKeyboardInput, risk.ReasonTouchInput, risk.ReasonFallbackChosen,
	risk.ReasonCapacityDegraded, risk.ReasonAppUnderAttack, risk.ReasonCriticalRisk, risk.ReasonIPAllowlisted}

// historyResults are the result codes offered besides pass / fail.
var historyResults = []string{"ANSWER_INVALID", "PROOF_INVALID", "CHALLENGE_INVALID", "TOKEN_INVALID", "TOKEN_EXPIRED", "TOKEN_CONSUMED",
	"ACTION_MISMATCH", "APP_MISMATCH", "INTENT_MISMATCH", "VERIFY_IP_CHANGED", "UNAVAILABLE"}

// oldResults ended a solve before its answer was judged; gateways since
// v0.8.1 only count those, so just older records carry them.
var oldResults = []string{"CHALLENGE_USED", "CHALLENGE_EXPIRED", "RATE_LIMITED", "ORIGIN_NOT_ALLOWED", "ACTION_FORBIDDEN"}

func resultOptions() []Ranked {
	out := labelled(historyResults)
	for _, r := range labelled(oldResults) {
		r.Label += "（仅 v0.8.0 及更早的记录）"
		out = append(out, r)
	}
	return out
}

func labelled(codes []string) []Ranked {
	out := make([]Ranked, len(codes))
	for i, c := range codes {
		out[i] = Ranked{Code: c, Label: reasonText(c)}
	}
	return out
}

// cleanParam keeps a free-text filter short and printable.
func cleanParam(v string, n int) string {
	v = strings.TrimSpace(v)
	if len(v) > n {
		v = v[:n]
	}
	return v
}

func (s *Server) historyPage(w http.ResponseWriter, r *http.Request, p *logic.Principal) {
	ctx := r.Context()
	apps, err := s.Repo.ListApps(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	q := r.URL.Query()
	v := historyView{Apps: apps, Enabled: s.Events != nil, Days: s.EventDays,
		App: q.Get("app"), Type: q.Get("type"), Result: cleanParam(q.Get("result"), 32), Level: q.Get("level"),
		Reason: cleanParam(q.Get("reason"), 32), Action: cleanParam(q.Get("action"), 64), Kind: q.Get("kind"),
		IP: cleanParam(q.Get("ip"), 12), Request: cleanParam(q.Get("request"), 64), From: q.Get("from"), To: q.Get("to"),
		Reasons: labelled(historyReasons), Results: resultOptions(), Kinds: kindOrder}
	now := s.Now()
	if _, ok := q["from"]; !ok {
		v.From = now.Add(-24 * time.Hour).In(cst).Format(localTime)
	}
	query := repository.EventQuery{Type: v.Type, Result: v.Result, Level: v.Level, Reason: v.Reason, Action: v.Action,
		Kind: v.Kind, IP: v.IP, RequestID: v.Request, Limit: historyPageSize + 1}
	if t, err := time.ParseInLocation(localTime, v.From, cst); err == nil {
		query.From = t.UnixMilli()
	} else {
		v.From = ""
	}
	if t, err := time.ParseInLocation(localTime, v.To, cst); err == nil {
		query.To = t.UnixMilli()
	} else {
		v.To = ""
	}
	byID := map[int64]repository.AppSummary{}
	for _, a := range apps {
		byID[a.ID] = a
		if v.App != "" && a.AppKey == v.App {
			query.AppIDs = []int64{a.ID}
		}
	}
	// An app key that matches nothing finds nothing, not everything.
	if v.App != "" && len(query.AppIDs) == 0 {
		query.AppIDs = []int64{-1}
	}
	if at, id, ok := strings.Cut(q.Get("after"), "-"); ok {
		a, err1 := strconv.ParseInt(at, 10, 64)
		i, err2 := strconv.ParseInt(id, 10, 64)
		if err1 == nil && err2 == nil {
			query.After = &repository.EventCursor{At: a, ID: i}
			v.Paged = true
		}
	}
	// The drop counter is per hour: this reads the current hour and the 24
	// before it.
	if _, all, _, err := s.collect(ctx, apps, now.Add(-24*time.Hour), now, false); err == nil {
		v.Dropped = all[repository.FieldEventsDropped]
	}
	first := url.Values{}
	for k, vals := range q {
		if k != "after" {
			first[k] = vals
		}
	}
	v.FirstURL = "/events/history?" + first.Encode()
	if v.Enabled {
		rows, err := s.Events.Search(ctx, query)
		switch {
		case err != nil && s.Events.MissingTable(err):
			v.Error = "数据库还没有事件表：请执行 botguard-ctl migrate up。在此之前事件留在 Redis 队列里，迁移后会自动写入。"
		case err != nil:
			s.serverError(w, r, err)
			return
		}
		if len(rows) > historyPageSize {
			last := rows[historyPageSize-1]
			rows = rows[:historyPageSize]
			next := url.Values{}
			for k, vals := range first {
				next[k] = vals
			}
			next.Set("from", v.From)
			next.Set("after", strconv.FormatInt(last.At, 10)+"-"+strconv.FormatInt(last.ID, 10))
			v.NextURL = "/events/history?" + next.Encode()
		}
		for _, e := range rows {
			a := byID[e.AppID]
			name := a.Name
			if name == "" {
				name = "已删除的应用 #" + strconv.FormatInt(e.AppID, 10)
			}
			v.Rows = append(v.Rows, RecentEvent{Event: e.Event, AppKey: a.AppKey, AppName: name})
		}
	}
	s.render(w, r, "history.html", View{Title: "事件检索", Active: "events", Me: p, Data: v})
}

// Signals: how often each browser signal fires and which contradictory
// combinations appear (docs/sdk-hardening.md §6 step 2).

// comboText names and explains each risk.Combos entry.
var comboText = map[string][2]string{
	risk.ComboCDPNoWebdriver:      {"调试协议控制，webdriver 却为 false", "隐身插件抹掉了 webdriver 标记；开着开发者工具的真人也会出现"},
	risk.ComboTamperedNoWebdriver: {"原生函数被改写，webdriver 却为 false", "伪造 webdriver 的常见做法"},
	risk.ComboCleanNoMove:         {"环境信号全部正常，点击前却没有鼠标移动", "复制了真实浏览器的环境信号，再用脚本点击"},
	risk.ComboCleanUntrusted:      {"环境信号全部正常，事件却由脚本派发", "在真实浏览器里注入脚本模拟点击"},
	risk.ComboCleanUAMismatch:     {"环境信号全部正常，页面上报的 UA 与请求头不一致", "只改了 navigator.userAgent 或请求头中的一边"},
	risk.ComboCleanNoInteraction:  {"环境信号全部正常，却没有任何交互记录", "手工拼出的信号报告，没有经过组件采集"},
}

var (
	envSignals = []string{risk.ReasonWebdriver, risk.ReasonHeadlessUA, risk.ReasonAutomationGlobals, risk.ReasonCDP,
		risk.ReasonNativeTampered, risk.ReasonSoftwareGL, risk.ReasonZeroOuter, risk.ReasonPermissionMismatch,
		risk.ReasonUAPlatformMismatch, risk.ReasonNoLanguages, risk.ReasonDesktopNoPlugins}
	interactionSignals = []string{risk.ReasonUntrustedEvent, risk.ReasonClickWithoutMove, risk.ReasonFastClick,
		risk.ReasonNoInteraction, risk.ReasonDesktopTouch, risk.ReasonUAHeaderMismatch}
	// solveSignals are added while answering; TRAJECTORY_SMOOTH is judged
	// on drag kinds only and gets that denominator.
	solveSignals = []string{risk.ReasonTrajectorySmooth, risk.ReasonClickPathSuspicious, risk.ReasonAgentReasoningPause,
		risk.ReasonDwellSuspicious, risk.ReasonSessionMismatch, risk.ReasonExactIPChanged, risk.ReasonSolveTooFast, risk.ReasonIPChanged,
		risk.ReasonPointerMismatch, risk.ReasonKeyboardInput, risk.ReasonTouchInput, risk.ReasonUntrustedEvent}
)

// SignalRow is one signal or combination with its rate.
type SignalRow struct {
	Code, Label, Note string
	Count, Of         int64
	Rate              string
	Bar               float64
}

func signalRows(c Counts, prefix string, codes []string, of func(code string) int64) []SignalRow {
	rows := make([]SignalRow, 0, len(codes))
	var top int64 = 1
	for _, code := range codes {
		n, d := c[prefix+code], of(code)
		row := SignalRow{Code: code, Label: reasonText(code), Count: n, Of: d, Rate: formatPct(n, d)}
		if t, ok := comboText[code]; ok {
			row.Label, row.Note = t[0], t[1]
		}
		rows = append(rows, row)
		top = max(top, n)
	}
	for i := range rows {
		rows[i].Bar = float64(rows[i].Count) * 100 / float64(top)
	}
	return rows
}

// Signals is the number of issues that carried browser signals.
func (c Counts) Signals() int64 { return c[logic.FieldWidgetCurrent] + c[logic.FieldWidgetOutdated] }

// Combos counts issues that matched at least one contradiction.
func (c Counts) Combos() int64 { return c[logic.FieldComboAny] }

// SignalApp is one app's row in the per-app table.
type SignalApp struct {
	App     repository.AppSummary
	Signals int64
	Flagged string
	Rates   []string // keySignals in order
	Combos  int64
	Rate    string
}

// keySignals are the per-app table's columns, with short headings.
var (
	keySignals = []string{risk.ReasonWebdriver, risk.ReasonCDP, risk.ReasonNativeTampered, risk.ReasonClickWithoutMove}
	keyLabels  = []string{"webdriver", "调试协议", "原生函数被改写", "点击前无移动"}
)

type signalsView struct {
	Apps                         []repository.AppSummary
	App, Range                   string
	Counts                       Counts
	Env, Interaction, Solve      []SignalRow
	Combos                       []SignalRow
	Pointers                     []Ranked
	PerApp                       []SignalApp
	KeyLabels                    []string
	NoSignals, Flagged, ComboAll string
}

// statsRange reads the range parameter shared by the statistics pages.
func statsRange(v string, now time.Time) (name string, from time.Time, daily bool) {
	switch v {
	case "7d":
		return v, now.Add(-7*24*time.Hour + time.Hour), true
	case "30d":
		return v, now.Add(-30*24*time.Hour + time.Hour), true
	default:
		return "24h", now.Add(-23 * time.Hour), false
	}
}

func selectApps(apps []repository.AppSummary, key string) []repository.AppSummary {
	if key == "" {
		return apps
	}
	var out []repository.AppSummary
	for _, a := range apps {
		if a.AppKey == key {
			out = append(out, a)
		}
	}
	return out
}

func (s *Server) signalsPage(w http.ResponseWriter, r *http.Request, p *logic.Principal) {
	ctx := r.Context()
	apps, err := s.Repo.ListApps(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v := signalsView{Apps: apps, App: r.URL.Query().Get("app")}
	now := s.Now()
	var from time.Time
	var daily bool
	v.Range, from, daily = statsRange(r.URL.Query().Get("range"), now)
	selected := selectApps(apps, v.App)
	perApp, all, _, err := s.collect(ctx, selected, from, now, daily)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v.Counts = all
	signals := all.Signals()
	ofSignals := func(string) int64 { return signals }
	v.Env = signalRows(all, "reason:", envSignals, ofSignals)
	v.Interaction = signalRows(all, "reason:", interactionSignals, ofSignals)
	v.Combos = signalRows(all, logic.FieldCombo+":", risk.Combos, ofSignals)
	v.Solve = signalRows(all, logic.FieldSolveReason, solveSignals, func(code string) int64 {
		if code == risk.ReasonTrajectorySmooth {
			return all[logic.FieldSolveDrag]
		}
		return all["solve_ok"]
	})
	v.Pointers = all.Prefixed(logic.FieldPointer, 0)
	for i := range v.Pointers {
		if n, ok := pointerNames[v.Pointers[i].Code]; ok {
			v.Pointers[i].Label = n
		}
	}
	v.NoSignals = formatPct(all["reason:"+risk.ReasonNoSignals], all["issue"])
	v.Flagged = formatPct(all[logic.FieldSignalsFlagged], signals)
	v.ComboAll = formatPct(all.Combos(), signals)
	v.KeyLabels = keyLabels
	for _, a := range selected {
		c := perApp[a.ID]
		n := c.Signals()
		if n == 0 && c["issue"] == 0 {
			continue
		}
		row := SignalApp{App: a, Signals: n, Flagged: formatPct(c[logic.FieldSignalsFlagged], n), Combos: c.Combos(), Rate: formatPct(c.Combos(), n)}
		for _, k := range keySignals {
			row.Rates = append(row.Rates, formatPct(c["reason:"+k], n))
		}
		v.PerApp = append(v.PerApp, row)
	}
	sort.SliceStable(v.PerApp, func(i, j int) bool { return v.PerApp[i].Combos > v.PerApp[j].Combos })
	s.render(w, r, "signals.html", View{Title: "风险信号", Active: "signals", Me: p, Data: v})
}
