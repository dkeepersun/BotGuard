package alert

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

var t0 = time.Unix(1_800_000_000, 0)

func at(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }

func obs(c ...Condition) Observation { return Observation{Conditions: c} }

var (
	redisDown = Condition{Key: "dependency:Redis", Rule: RuleDependency, Title: "Redis 异常", Detail: "无法连接"}
	attacked  = Condition{Key: "attack:app_1", Rule: RuleAttack, Title: "被刷", Detail: "x"}
)

func statuses(n []Notice) string {
	s := ""
	for _, x := range n {
		s += x.Status + " " + x.Key + ";"
	}
	return s
}

func want(t *testing.T, got []Notice, exp string) {
	t.Helper()
	if s := statuses(got); s != exp {
		t.Fatalf("got %q, want %q", s, exp)
	}
}

func TestLifecycle(t *testing.T) {
	s, ch := &State{}, Channel{ID: 1, Version: 1}
	s.Keep([]Channel{ch})
	// A blip shorter than the hold is nothing.
	want(t, s.Observe(at(0), obs(redisDown)), "")
	want(t, s.Observe(at(30), obs()), "")
	// Held for a minute: one message, not one a look.
	want(t, s.Observe(at(60), obs(redisDown)), "")
	want(t, s.Observe(at(90), obs(redisDown)), "")
	want(t, s.Due(at(90), ch, time.Hour), "")
	want(t, s.Observe(at(120), obs(redisDown)), "firing dependency:Redis;")
	n := s.Due(at(120), ch, time.Hour)
	want(t, n, "firing dependency:Redis;")
	s.Done(at(120), 1, n, nil)
	want(t, s.Observe(at(150), obs(redisDown)), "")
	want(t, s.Due(at(150), ch, time.Hour), "")
	// The state survives a restart.
	b, _ := json.Marshal(s)
	s = &State{}
	if err := json.Unmarshal(b, s); err != nil {
		t.Fatal(err)
	}
	// Reminded once an hour.
	s.Observe(at(3720), obs(redisDown))
	n = s.Due(at(3720), ch, time.Hour)
	want(t, n, "reminder dependency:Redis;")
	s.Done(at(3720), 1, n, nil)
	want(t, s.Due(at(3750), ch, 0), "")
	// Gone and back within the quiet time is still the same alert.
	want(t, s.Observe(at(3900), obs()), "")
	want(t, s.Observe(at(3960), obs(redisDown)), "")
	want(t, s.Observe(at(4200), obs()), "")
	n = s.Observe(at(4260), obs())
	want(t, n, "resolved dependency:Redis;")
	if n[0].StartedAt != at(60).Unix() || n[0].EndedAt != at(3960).Unix() {
		t.Fatalf("times: %+v", n[0])
	}
	n = s.Due(at(4260), ch, time.Hour)
	want(t, n, "resolved dependency:Redis;")
	s.Done(at(4260), 1, n, nil)
	if len(s.Alerts) != 0 {
		t.Fatalf("left over: %v", s.Alerts)
	}
}

func TestPendingStartsAnewAfterAGap(t *testing.T) {
	s := &State{}
	s.Observe(at(0), obs(redisDown))
	want(t, s.Observe(at(3600), obs(redisDown)), "")
}

func TestUnknownNeitherStartsNorEnds(t *testing.T) {
	s, ch := &State{}, Channel{ID: 1}
	s.Keep([]Channel{ch})
	s.Observe(at(0), obs(attacked))
	s.Done(at(0), 1, s.Due(at(0), ch, 0), nil)
	for i := 30; i <= 1200; i += 30 {
		want(t, s.Observe(at(i), Observation{Unknown: map[string]bool{RuleAttack: true}}), "")
	}
	want(t, s.Observe(at(1230), obs()), "")
	want(t, s.Observe(at(1500), obs()), "resolved attack:app_1;")
}

func TestForgetSaysNothing(t *testing.T) {
	s, ch := &State{}, Channel{ID: 1}
	s.Keep([]Channel{ch})
	s.Observe(at(0), obs(attacked))
	s.Done(at(0), 1, s.Due(at(0), ch, 0), nil)
	want(t, s.Observe(at(30), Observation{Forget: []string{"attack:app_1"}}), "")
	want(t, s.Due(at(30), ch, 0), "")
}

func TestChannels(t *testing.T) {
	a, muted, broken := Channel{ID: 1}, Channel{ID: 2, Muted: map[string]bool{RuleAttack: true}}, Channel{ID: 3, Version: 1}
	s := &State{}
	s.Keep([]Channel{a, muted, broken})
	s.Observe(at(0), obs(attacked))
	want(t, s.Due(at(0), muted, 0), "")
	n := s.Due(at(0), broken, 0)
	s.Done(at(0), 3, n, errors.New("refused"))
	s.Done(at(0), 1, s.Due(at(0), a, 0), nil)
	// A failing channel backs off on its own; the others are not repeated.
	want(t, s.Due(at(29), broken, 0), "")
	want(t, s.Due(at(30), broken, 0), "firing attack:app_1;")
	want(t, s.Due(at(30), a, 0), "")
	for range 40 {
		s.Done(at(30), 3, n, errors.New("refused"))
	}
	if d := s.Deliveries[3]; d.NextTry != at(30).Unix()+300 {
		t.Fatalf("backoff %d", d.NextTry-at(30).Unix())
	}
	// An edit clears the wait.
	broken.Version = 2
	s.Keep([]Channel{a, muted, broken})
	want(t, s.Due(at(30), broken, 0), "firing attack:app_1;")
	// Those told that it began hear that it is over, and so does a channel
	// that could not be reached until now.
	want(t, s.Observe(at(400), obs()), "resolved attack:app_1;")
	want(t, s.Due(at(400), muted, 0), "")
	want(t, s.Due(at(400), broken, 0), "resolved attack:app_1;")
	want(t, s.Due(at(400), a, 0), "resolved attack:app_1;")
	// It comes back before that was delivered: first the end, then the new
	// beginning.
	want(t, s.Observe(at(430), obs(attacked)), "firing attack:app_1;")
	n = s.Due(at(430), a, 0)
	want(t, n, "resolved attack:app_1;")
	s.Done(at(430), 1, n, nil)
	n = s.Due(at(460), a, 0)
	want(t, n, "firing attack:app_1;")
	if n[0].StartedAt != at(430).Unix() {
		t.Fatalf("%+v", n[0])
	}
	// A removed channel is forgotten.
	s.Keep([]Channel{muted})
	s.Observe(at(460), obs(attacked))
	if len(s.Alerts) != 1 || len(s.Alerts["attack:app_1"].Sent) != 0 || len(s.Deliveries) != 1 {
		t.Fatalf("%+v %+v", s.Alerts["attack:app_1"], s.Deliveries)
	}
	// Added later, a channel hears about what is still going on.
	s.Keep([]Channel{{ID: 9}})
	want(t, s.Due(at(460), Channel{ID: 9}, 0), "firing attack:app_1;")
}

// A dependency that fails once while a recovery is still being retried must
// last a minute again.
func TestReturnHoldsAgain(t *testing.T) {
	s, ch := &State{}, Channel{ID: 1}
	s.Keep([]Channel{ch})
	s.Observe(at(0), obs(redisDown))
	s.Observe(at(60), obs(redisDown))
	s.Done(at(60), 1, s.Due(at(60), ch, 0), nil)
	want(t, s.Observe(at(400), obs()), "resolved dependency:Redis;")
	want(t, s.Observe(at(430), obs(redisDown)), "")
	want(t, s.Due(at(430), ch, 0), "resolved dependency:Redis;")
	want(t, s.Observe(at(460), obs()), "")
	want(t, s.Due(at(460), ch, 0), "resolved dependency:Redis;")
}

func TestUnknownKey(t *testing.T) {
	s := &State{}
	s.Observe(at(0), obs(redisDown))
	s.Observe(at(60), obs(redisDown))
	want(t, s.Observe(at(1000), Observation{Unknown: map[string]bool{redisDown.Key: true}}), "")
	want(t, s.Observe(at(1100), obs()), "")
	want(t, s.Observe(at(1300), obs()), "resolved dependency:Redis;")
}

func active(since int, sent ...int64) *Alert {
	a := &Alert{Key: "k", Rule: RuleAttack, Active: true, Since: at(since).Unix(), LastSeen: at(since).Unix(), Sent: map[int64]int64{}}
	for _, id := range sent {
		a.Sent[id] = at(since).Unix()
	}
	return a
}

func over(a *Alert, sec int) *Alert {
	a.ResolvedAt, a.NotedAt = at(sec).Unix(), at(sec).Unix()
	return a
}

func TestAdopt(t *testing.T) {
	ch := Channel{ID: 1}
	k := Condition{Key: "k", Rule: RuleAttack}
	// Over here, open there, the same alert: it stays over.
	s := &State{Alerts: map[string]*Alert{"k": over(active(0, 2), 100)}}
	s.Adopt([]*Alert{active(0, 1)})
	if len(s.Alerts) != 1 || len(s.Current()) != 0 {
		t.Fatalf("%+v", s.Alerts)
	}
	want(t, s.Due(at(130), ch, 0), "resolved k;")
	// Open here, over there, the same alert: it goes on.
	s = &State{Alerts: map[string]*Alert{"k": active(0, 2)}}
	s.Adopt([]*Alert{over(active(0, 1), 100)})
	want(t, s.Observe(at(130), obs(k)), "")
	want(t, s.Due(at(130), ch, 0), "")
	// Another, later one: both are kept, the open one under its own key.
	s = &State{Alerts: map[string]*Alert{"k": over(active(0, 1), 100)}}
	want(t, s.Adopt([]*Alert{active(200, 1)}), "firing k;")
	if len(s.Alerts) != 2 || s.Alerts["k"].ResolvedAt != 0 {
		t.Fatalf("%+v", s.Alerts)
	}
	// Seen elsewhere just now: not over at once.
	s = &State{Alerts: map[string]*Alert{"k": active(0, 2)}}
	s.Adopt([]*Alert{active(600, 1)})
	want(t, s.Observe(at(630), obs()), "")
	want(t, s.Observe(at(900), obs()), "resolved k;")
}

func TestNewSinceKeepsMissed(t *testing.T) {
	s := &State{Alerts: map[string]*Alert{"k": active(0, 1)}}
	base := s.Clone()
	if n := s.NewSince(base); len(n) != 0 {
		t.Fatalf("%+v", n)
	}
	s.Alerts["k"].miss(2)
	n := s.NewSince(base)
	if len(n) != 1 || len(n[0].Sent) != 0 || !n[0].Missed[2] {
		t.Fatalf("%+v", n)
	}
	base.Adopt(n)
	base.Observe(at(400), obs())
	want(t, base.Due(at(400), Channel{ID: 2}, 0), "resolved k;")
}

// A second alert that comes and goes while the first one's recovery is
// still being retried is not lost.
func TestSecondAlertBehindARecovery(t *testing.T) {
	s, ch := &State{}, Channel{ID: 1}
	s.Keep([]Channel{ch})
	down := errors.New("down")
	s.Observe(at(0), obs(attacked))
	s.Done(at(0), 1, s.Due(at(0), ch, 0), nil)
	s.Observe(at(400), obs())
	s.Done(at(400), 1, s.Due(at(400), ch, 0), down)
	s.Observe(at(430), obs(attacked))
	s.Done(at(430), 1, s.Due(at(430), ch, 0), down)
	want(t, s.Observe(at(800), obs()), "resolved attack:app_1;")
	want(t, s.Due(at(800), ch, 0), "resolved attack:app_1;resolved attack:app_1;")
}

// Nobody looked for hours: the recovery is still retried for its full time.
func TestRecoveryAfterALongBreak(t *testing.T) {
	s, ch := &State{}, Channel{ID: 1}
	s.Keep([]Channel{ch})
	s.Observe(at(0), obs(attacked))
	s.Done(at(0), 1, s.Due(at(0), ch, 0), nil)
	want(t, s.Observe(at(7200), obs()), "resolved attack:app_1;")
	s.Done(at(7200), 1, s.Due(at(7200), ch, 0), errors.New("down"))
	s.Observe(at(7300), obs())
	want(t, s.Due(at(7300), ch, 0), "resolved attack:app_1;")
	s.Observe(at(7200+3700), obs())
	want(t, s.Due(at(7200+3700), ch, 0), "")
}
