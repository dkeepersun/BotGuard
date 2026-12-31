package alert

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// Rules: what an alert is about. A channel can mute any of them.
const (
	RuleDependency  = "dependency"
	RuleGatewayLost = "gateway_lost"
	RuleUnavailable = "unavailable"
	RuleDegraded    = "degraded"
	RuleRateLimited = "rate_limited"
	RuleAttack      = "attack"
)

// Rules lists every rule in display order.
var Rules = []string{RuleDependency, RuleGatewayLost, RuleUnavailable, RuleDegraded, RuleRateLimited, RuleAttack}

// hold is how long a condition must last before it is an alert: long enough
// for a restart, an upgrade, or gateways to report again after Redis is back.
var hold = map[string]time.Duration{RuleDependency: time.Minute, RuleGatewayLost: 2 * time.Minute}

const (
	// quiet is how long a condition must be gone before it is over, so one
	// that comes and goes stays one alert.
	quiet = 5 * time.Minute
	// gap: a pending condition not looked at for this long starts anew.
	gap = 2 * time.Minute
	// resolveTTL is how long a recovery message is retried.
	resolveTTL = time.Hour
	maxBackoff = 5 * time.Minute
)

// Condition is something wrong right now.
type Condition struct {
	Key    string // stable while the problem lasts, e.g. gateway_lost:gw-1:8090
	Rule   string
	Title  string
	Detail string
}

// Observation is one look at the system.
type Observation struct {
	Conditions []Condition
	// Unknown rules, or single keys, could not be checked: their alerts
	// neither start nor end.
	Unknown map[string]bool
	// Forget drops alerts without a recovery message (a gateway gone so long
	// that it was taken out of service).
	Forget []string
}

// Alert is a condition being tracked. Times are unix seconds.
type Alert struct {
	Key        string `json:"key"`
	Rule       string `json:"rule"`
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	Since      int64  `json:"since"`
	LastSeen   int64  `json:"last_seen"`
	Active     bool   `json:"active"` // held long enough
	ResolvedAt int64  `json:"resolved_at,omitempty"`
	// NotedAt is when it was found to be over: later than ResolvedAt, by
	// hours when no console was running.
	NotedAt int64 `json:"noted_at,omitempty"`
	// Sent is when each channel last got a message about this alert.
	Sent map[int64]int64 `json:"sent,omitempty"`
	// Missed channels should have been told it began but could not be reached.
	Missed map[int64]bool `json:"missed,omitempty"`
}

// Delivery is how sending to a channel has gone.
type Delivery struct {
	// Version of the channel's settings: an edit clears the failures.
	Version int64  `json:"version"`
	OKAt    int64  `json:"ok_at,omitempty"`
	FailAt  int64  `json:"fail_at,omitempty"`
	Err     string `json:"err,omitempty"`
	Fails   int    `json:"fails,omitempty"`
	NextTry int64  `json:"next_try,omitempty"`
}

// State is everything remembered between looks; it round-trips as JSON.
type State struct {
	Alerts     map[string]*Alert   `json:"alerts"`
	Deliveries map[int64]*Delivery `json:"deliveries"`
	CheckedAt  int64               `json:"checked_at"`
}

func (s *State) init() {
	if s.Alerts == nil {
		s.Alerts = map[string]*Alert{}
	}
	if s.Deliveries == nil {
		s.Deliveries = map[int64]*Delivery{}
	}
}

// Observe updates the alerts and returns what began or ended, for the log.
func (s *State) Observe(now time.Time, o Observation) []Notice {
	s.init()
	at := now.Unix()
	s.CheckedAt = at
	var out []Notice
	seen := map[string]bool{}
	for _, c := range o.Conditions {
		seen[c.Key] = true
		a := s.Alerts[c.Key]
		switch {
		case a == nil, !a.Active && at-a.LastSeen > int64(gap/time.Second):
			a = &Alert{Key: c.Key, Rule: c.Rule, Since: at}
			s.Alerts[c.Key] = a
		case a.ResolvedAt != 0:
			// Back while a recovery message is still being retried: a new
			// alert. The old one stays aside until its message is out.
			s.Alerts[aside(a)] = a
			a = &Alert{Key: c.Key, Rule: c.Rule, Since: at}
			s.Alerts[c.Key] = a
		}
		a.Title, a.Detail, a.LastSeen = c.Title, c.Detail, at
		if !a.Active && at-a.Since >= int64(hold[c.Rule]/time.Second) {
			a.Active = true
			out = append(out, a.notice(Firing))
		}
	}
	for _, k := range o.Forget {
		if !seen[k] {
			delete(s.Alerts, k)
		}
	}
	for k, a := range s.Alerts {
		switch {
		case seen[k]:
		case a.ResolvedAt != 0:
			if a.untold() || at-a.NotedAt > int64(resolveTTL/time.Second) {
				delete(s.Alerts, k)
			}
		case o.Unknown[a.Rule], o.Unknown[k]:
			if a.Active {
				a.LastSeen = at
			}
		case !a.Active:
			delete(s.Alerts, k)
		case at-a.LastSeen >= int64(quiet/time.Second):
			a.ResolvedAt, a.NotedAt = max(a.LastSeen, a.Since), at
			out = append(out, a.notice(Resolved))
			// Nobody was to be told, so nobody needs to hear it is over.
			if a.untold() {
				delete(s.Alerts, k)
			}
		}
	}
	sortNotices(out)
	return out
}

// aside is where an alert that is over waits when its key is in use again.
func aside(a *Alert) string { return fmt.Sprintf("%s@%d", a.Key, a.Since) }

// untold: no channel knows about a, nor should have.
func (a *Alert) untold() bool { return len(a.Sent) == 0 && len(a.Missed) == 0 }

// NewSince returns the alerts that channels were told about since base was
// copied from s, with those channels only.
func (s *State) NewSince(base *State) []*Alert {
	before := map[string]*Alert{}
	for _, a := range base.Alerts {
		before[aside(a)] = a
	}
	var out []*Alert
	for _, a := range s.Alerts {
		c := *a
		c.Sent, c.Missed = map[int64]int64{}, map[int64]bool{}
		b := before[aside(a)]
		if b == nil {
			b = &Alert{}
		}
		for id, at := range a.Sent {
			if b.Sent[id] == 0 {
				c.Sent[id] = at
			}
		}
		for id := range a.Missed {
			if !b.Missed[id] {
				c.Missed[id] = true
			}
		}
		if !c.untold() {
			out = append(out, &c)
		}
	}
	return out
}

// Adopt takes over alerts another console announced, so that their recovery
// is sent, and returns those that were not known here, for the log.
func (s *State) Adopt(alerts []*Alert) []Notice {
	s.init()
	var out []Notice
	for _, a := range alerts {
		if a == nil || a.Key == "" || !a.Active {
			continue
		}
		have, old := s.Alerts[a.Key], s.Alerts[aside(a)]
		switch {
		case old != nil:
			old.merge(a)
			continue
		case have == nil:
			s.Alerts[a.Key] = a
		case have.Active && (have.Since == a.Since || have.ResolvedAt == 0 && a.ResolvedAt == 0):
			// The same problem; whether it is over is for this console.
			have.merge(a)
			continue
		case a.ResolvedAt != 0:
			s.Alerts[aside(a)] = a
		default:
			// Only what is over may be put aside: Observe looks for the
			// rest under their own keys.
			if have.Active {
				s.Alerts[aside(have)] = have
			}
			a.LastSeen = max(a.LastSeen, have.LastSeen)
			s.Alerts[a.Key] = a
		}
		out = append(out, Notice{Status: Firing, Rule: a.Rule, Key: a.Key, Title: a.Title, Detail: a.Detail, StartedAt: a.Since})
	}
	sortNotices(out)
	return out
}

// merge adds what b's console told the channels.
func (a *Alert) merge(b *Alert) {
	if a.ResolvedAt == 0 {
		a.LastSeen = max(a.LastSeen, b.LastSeen)
	}
	if a.Sent == nil {
		a.Sent = map[int64]int64{}
	}
	for id, at := range b.Sent {
		a.Sent[id] = max(a.Sent[id], at)
		delete(a.Missed, id)
	}
	for id := range b.Missed {
		if a.Sent[id] == 0 {
			a.miss(id)
		}
	}
}

func (a *Alert) miss(id int64) {
	if a.Missed == nil {
		a.Missed = map[int64]bool{}
	}
	a.Missed[id] = true
}

// Clone copies s.
func (s *State) Clone() *State {
	c := &State{}
	if b, err := json.Marshal(s); err == nil {
		_ = json.Unmarshal(b, c)
	}
	return c
}

func (a *Alert) notice(status string) Notice {
	return Notice{Status: status, Rule: a.Rule, Key: a.Key, Title: a.Title, Detail: a.Detail, StartedAt: a.Since, EndedAt: a.ResolvedAt}
}

// Channel is what the engine needs to know about a destination.
type Channel struct {
	ID      int64
	Version int64
	Muted   map[string]bool
}

// Keep drops what is remembered about channels that are gone or disabled.
func (s *State) Keep(channels []Channel) {
	s.init()
	live := map[int64]bool{}
	for _, c := range channels {
		live[c.ID] = true
		if d := s.Deliveries[c.ID]; d == nil || d.Version != c.Version {
			s.Deliveries[c.ID] = &Delivery{Version: c.Version}
		}
	}
	for id := range s.Deliveries {
		if !live[id] {
			delete(s.Deliveries, id)
		}
	}
	for _, a := range s.Alerts {
		for id := range a.Sent {
			if !live[id] {
				delete(a.Sent, id)
			}
		}
		for id := range a.Missed {
			if !live[id] {
				delete(a.Missed, id)
			}
		}
	}
}

// Due is what c should be told now: new alerts, those it was last told
// about remind ago (0 never repeats), and recoveries of those it knows.
func (s *State) Due(now time.Time, c Channel, remind time.Duration) []Notice {
	at := now.Unix()
	if d := s.Deliveries[c.ID]; d != nil && at < d.NextTry {
		return nil
	}
	var out []Notice
	ending := map[string]bool{}
	for _, a := range s.Alerts {
		sent, told := a.Sent[c.ID]
		switch {
		case !a.Active:
		case a.ResolvedAt != 0:
			// Even when the rule was muted since: it was told it began, or
			// should have been and hears about all of it now.
			if told || a.Missed[c.ID] {
				ending[a.Key] = true
				out = append(out, a.notice(Resolved))
			}
		case c.Muted[a.Rule]:
		case !told:
			out = append(out, a.notice(Firing))
		case remind > 0 && at-sent >= int64(remind/time.Second):
			out = append(out, a.notice(Reminder))
		}
	}
	// When something ended and began again, the end goes first and the new
	// beginning in the next message.
	kept := out[:0]
	for _, n := range out {
		if n.Status != Resolved && ending[n.Key] {
			// Held back is not told: if this one ends too, that is sent.
			if _, a := s.find(n); a != nil && n.Status == Firing {
				a.miss(c.ID)
			}
			continue
		}
		kept = append(kept, n)
	}
	sortNotices(kept)
	return kept
}

// Done records how sending notices to channel id went.
func (s *State) Done(now time.Time, id int64, notices []Notice, err error) {
	at := now.Unix()
	d := s.Deliveries[id]
	if d == nil {
		d = &Delivery{}
		s.Deliveries[id] = d
	}
	if err != nil {
		d.FailAt, d.Err, d.Fails = at, err.Error(), d.Fails+1
		wait := min(30*time.Second<<min(d.Fails-1, 10), maxBackoff)
		d.NextTry = at + int64(wait/time.Second)
		for _, n := range notices {
			if _, a := s.find(n); a != nil && n.Status == Firing {
				a.miss(id)
			}
		}
		return
	}
	d.OKAt, d.Err, d.Fails, d.NextTry = at, "", 0, 0
	for _, n := range notices {
		key, a := s.find(n)
		if a == nil {
			continue
		}
		delete(a.Missed, id)
		if n.Status == Resolved {
			delete(a.Sent, id)
			if a.untold() {
				delete(s.Alerts, key)
			}
			continue
		}
		if a.Sent == nil {
			a.Sent = map[int64]int64{}
		}
		a.Sent[id] = at
	}
}

// find returns the alert n is about and where it is.
func (s *State) find(n Notice) (string, *Alert) {
	for k, a := range s.Alerts {
		if a.Key == n.Key && a.Since == n.StartedAt {
			return k, a
		}
	}
	return "", nil
}

// Current lists the alerts in progress, oldest first.
func (s *State) Current() []Alert {
	var out []Alert
	for _, a := range s.Alerts {
		if a.Active && a.ResolvedAt == 0 {
			out = append(out, *a)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Since != out[j].Since {
			return out[i].Since < out[j].Since
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func sortNotices(n []Notice) {
	rank := func(x Notice) int {
		if x.Status == Resolved {
			return 1
		}
		return 0
	}
	sort.Slice(n, func(i, j int) bool {
		if ri, rj := rank(n[i]), rank(n[j]); ri != rj {
			return ri < rj
		}
		if n[i].StartedAt != n[j].StartedAt {
			return n[i].StartedAt < n[j].StartedAt
		}
		return n[i].Key < n[j].Key
	})
}
