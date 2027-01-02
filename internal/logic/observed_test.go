package logic

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/pow"
	"github.com/dkeepersun/BotGuard/internal/service/risk"
)

// solveFrom answers c from ip without advancing the clock.
func (h *harness) solveFrom(c *IssueOutput, ip netip.Addr, ans *SliderAnswer, s *risk.Signals) (*SolveOutput, error) {
	nonces, _ := pow.Solve(c.Algorithm, c.ChallengeID, c.Params)
	out, _, err := h.g.Solve(context.Background(), SolveInput{AppKey: appA, Challenge: c.Challenge, Nonces: nonces,
		Origin: originA, ClientIP: ip, Answer: ans, Signals: s})
	return out, err
}

func touch() *risk.Signals {
	s := clean()
	s.PointerType, s.PointerMovesBeforeClick = risk.PointerTouch, 0
	return s
}

// What the gateway sees between issue and solve is reported on verify.
func TestSolveObservations(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	n := 0
	reasons := func(out *SolveOutput, err error) []string {
		t.Helper()
		n++
		id := "r-observed-" + strconv.Itoa(n)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		v, err := h.verify(out.Token, "slide", id)
		if err != nil || !v.Success {
			t.Fatalf("%s verify: %+v %v", id, v, err)
		}
		return v.RiskReasons
	}
	drag := &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX)}

	// Same network, a person's pace, the same pointer: nothing to report.
	c := h.issueFor(t, "slide", clean(), false)
	h.clock = h.clock.Add(3 * time.Second)
	if r := reasons(h.solveFrom(c, h.ip, drag, clean())); len(r) != 0 {
		t.Fatalf("human: %v", r)
	}
	// Answered from another /24 the instant it was issued.
	c = h.issueFor(t, "slide", clean(), false)
	r := reasons(h.solveFrom(c, netip.MustParseAddr("203.0.113.5"), drag, clean()))
	if !slices.Contains(r, risk.ReasonIPChanged) || !slices.Contains(r, risk.ReasonSolveTooFast) {
		t.Fatalf("relayed: %v", r)
	}
	// Another address in the same /24 is the same network.
	c = h.issueFor(t, "slide", clean(), false)
	h.clock = h.clock.Add(3 * time.Second)
	if r := reasons(h.solveFrom(c, netip.MustParseAddr("192.0.2.200"), drag, clean())); slices.Contains(r, risk.ReasonIPChanged) {
		t.Fatalf("same /24: %v", r)
	}

	// A touch tap then a touch drag is a phone.
	c = h.issueFor(t, "slide", touch(), false)
	h.clock = h.clock.Add(3 * time.Second)
	if r := reasons(h.solveFrom(c, h.ip, drag, touch())); !slices.Equal(r, []string{risk.ReasonTouchInput}) {
		t.Fatalf("phone: %v", r)
	}
	// Activated with a mouse, answered "by touch": the touch claim does not
	// relax anything. A perfectly level drag passes the touch rules, not the
	// mouse ones.
	level := humanDrag(answerX)
	for i := range level {
		level[i][2] = 0
	}
	c = h.issueFor(t, "slide", touch(), false)
	h.clock = h.clock.Add(3 * time.Second)
	if _, err := h.solveFrom(c, h.ip, &SliderAnswer{X: answerX, Trajectory: level}, touch()); err != nil {
		t.Fatalf("level touch drag: %v", err)
	}
	c = h.issueFor(t, "slide", clean(), false)
	h.clock = h.clock.Add(3 * time.Second)
	if _, err := h.solveFrom(c, h.ip, &SliderAnswer{X: answerX, Trajectory: level}, touch()); code(err) != "ANSWER_INVALID" {
		t.Fatalf("mouse then touch, level drag: %v", err)
	}
	c = h.issueFor(t, "slide", clean(), false)
	h.clock = h.clock.Add(3 * time.Second)
	r = reasons(h.solveFrom(c, h.ip, drag, touch()))
	if !slices.Contains(r, risk.ReasonPointerMismatch) || slices.Contains(r, risk.ReasonTouchInput) {
		t.Fatalf("mouse then touch: %v", r)
	}

	// A replica whose clock runs behind the issuer's sees a negative gap:
	// skew, not speed.
	c = h.issueFor(t, "slide", clean(), false)
	h.clock = h.clock.Add(-2 * time.Second)
	if r := reasons(h.solveFrom(c, h.ip, drag, clean())); slices.Contains(r, risk.ReasonSolveTooFast) {
		t.Fatalf("clock behind: %v", r)
	}
	h.clock = h.clock.Add(2 * time.Second)

	// Invisible challenges are PoW only: no reading time to check.
	inv := h.issueFor(t, "adaptive", clean(), false)
	if inv.Kind != domain.KindInvisible {
		t.Fatalf("adaptive clean: %s", inv.Kind)
	}
	out, err := h.solveFrom(inv, h.ip, nil, clean())
	if err != nil {
		t.Fatal(err)
	}
	v, _ := h.verify(out.Token, "adaptive", "r-invisible")
	if slices.Contains(v.RiskReasons, risk.ReasonSolveTooFast) {
		t.Fatalf("invisible: %v", v.RiskReasons)
	}
}

func TestFailureBlock(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	h.g.Settings.FailureBlockThreshold = 3
	for i := 0; i < 3; i++ {
		c := h.issueFor(t, "slide", clean(), false)
		if _, err := h.solveWith(c, &SliderAnswer{X: 10, Trajectory: humanDrag(10)}, clean()); code(err) != "ANSWER_INVALID" {
			t.Fatalf("wrong answer %d: %v", i, err)
		}
	}
	_, _, err := h.g.Issue(context.Background(), IssueInput{AppKey: appA, Action: "slide", Origin: originA, ClientIP: h.ip, Signals: clean()})
	if code(err) != "RATE_LIMITED" {
		t.Fatalf("after failures: %v", err)
	}
	// The failures age out with the window.
	h.redis.FastForward(h.g.Settings.FailureWindow + time.Second)
	h.issueFor(t, "slide", clean(), false)
}

// Rotating addresses within one network neither resets the issue limit nor
// hides its failures.
func TestNetworkPrefix(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	h.g.Settings.ChallengePerPrefixPerMinute = 30
	ip := func(i int) netip.Addr { return netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}) }
	for i := 1; i <= 10; i++ {
		h.ip = ip(i)
		c := h.issueFor(t, "slide", clean(), false)
		if _, err := h.solveWith(c, &SliderAnswer{X: 10, Trajectory: humanDrag(10)}, clean()); code(err) != "ANSWER_INVALID" {
			t.Fatalf("wrong answer %d: %v", i, err)
		}
	}
	h.ip = ip(50)
	c := h.issueFor(t, "slide", clean(), false)
	out, err := h.solveWith(c, &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX)}, clean())
	if err != nil {
		t.Fatal(err)
	}
	v, _ := h.verify(out.Token, "slide", "r-prefix")
	if !slices.Contains(v.RiskReasons, risk.ReasonPrefixFailures) || slices.Contains(v.RiskReasons, risk.ReasonIPRecentFailures) {
		t.Fatalf("fresh address in a failing /24: %v", v.RiskReasons)
	}
	// 11 challenges so far; the rest of the 30 from yet more addresses.
	for i := 12; i <= 30; i++ {
		h.ip = ip(100 + i)
		h.issueFor(t, "login", nil, false)
	}
	h.ip = ip(200)
	if _, _, err := h.g.Issue(context.Background(), IssueInput{AppKey: appA, Action: "login", Origin: originA, ClientIP: h.ip}); code(err) != "RATE_LIMITED" {
		t.Fatalf("31st challenge from the /24: %v", err)
	}
	// Another network is not affected.
	h.ip = netip.MustParseAddr("203.0.113.9")
	h.issueFor(t, "login", nil, false)
}

// A burst of failures against one app raises every client of that app one
// risk level: a clean client of an adaptive action, normally let through
// invisibly, gets a puzzle, and verify says why.
func TestAttackMode(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	h.g.Settings.AttackFailures, h.g.Settings.AttackRatioPercent, h.g.Settings.AttackHold = 3, 50, 15*time.Minute
	if c := h.issueFor(t, "adaptive", clean(), false); c.Kind != domain.KindInvisible {
		t.Fatalf("before: %s", c.Kind)
	}
	target := func(action string) string { return h.issueFor(t, action, clean(), false).Params.Target }
	quiet := map[string]string{"login": target("login"), "slide": target("slide")}
	for i := 0; i < 3; i++ {
		h.ip = netip.AddrFrom4([4]byte{203, 0, byte(113 + i), 7})
		c := h.issueFor(t, "slide", clean(), false)
		if _, err := h.solveWith(c, &SliderAnswer{X: 10, Trajectory: humanDrag(10)}, clean()); code(err) != "ANSWER_INVALID" {
			t.Fatalf("wrong answer %d: %v", i, err)
		}
	}
	h.ip = netip.AddrFrom4([4]byte{192, 0, 2, 99})
	c := h.issueFor(t, "adaptive", clean(), false)
	if c.Kind != domain.KindSlider {
		t.Fatalf("under attack: %s", c.Kind)
	}
	out, err := h.solveWith(c, &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX)}, clean())
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := h.verify(out.Token, "adaptive", "r-attack"); !slices.Contains(v.RiskReasons, risk.ReasonAppUnderAttack) {
		t.Fatalf("reasons: %v", v.RiskReasons)
	}
	// Always and never showing a picture leave no step to raise for low risk:
	// the proof of work gets harder instead.
	for action, before := range quiet {
		if now := target(action); now >= before {
			t.Errorf("%s: PoW target %s under attack, %s before", action, now, before)
		}
	}
	// Other apps are unaffected; the flag lapses after the hold.
	if out, _, err := h.g.Issue(context.Background(), IssueInput{AppKey: appB, Action: "adaptive", Origin: "https://b.example", ClientIP: h.ip, Signals: clean()}); err != nil || out.Kind != domain.KindInvisible {
		t.Fatalf("other app: %v %v", out, err)
	}
	h.redis.FastForward(16 * time.Minute)
	if c := h.issueFor(t, "adaptive", clean(), false); c.Kind != domain.KindInvisible {
		t.Fatalf("after the hold: %s", c.Kind)
	}
}

// Passes without a picture (invisible or fallback) must not hide a burst of
// wrong picture answers, and wrong proofs without a picture are no burst.
func TestAttackModeCountsPicturesOnly(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	h.g.Settings.AttackFailures, h.g.Settings.AttackRatioPercent, h.g.Settings.AttackHold = 3, 70, 15*time.Minute
	from := func(i int) { h.ip = netip.AddrFrom4([4]byte{203, 0, byte(i), 7}) }
	next := func() string {
		h.ip = netip.AddrFrom4([4]byte{192, 0, 2, 99})
		return h.issueFor(t, "adaptive", clean(), false).Kind
	}
	for i := range 4 {
		from(i)
		c := h.issueFor(t, "login", clean(), false)
		bad := make([]string, c.Params.Puzzles)
		for n := 0; ; n++ {
			for j := range bad {
				bad[j] = strconv.Itoa(n)
			}
			if pow.Verify(c.Algorithm, c.ChallengeID, c.Params, bad) != nil {
				break
			}
		}
		if _, err := h.solve(c, bad); code(err) != "PROOF_INVALID" {
			t.Fatalf("wrong proof: %v", err)
		}
	}
	if k := next(); k != domain.KindInvisible {
		t.Fatalf("after wrong proofs without a picture: %s", k)
	}
	for i := range 10 {
		from(10 + i)
		for _, fallback := range []bool{false, true} {
			if _, err := h.solveFrom(h.issueFor(t, "adaptive", clean(), fallback), h.ip, nil, clean()); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := range 3 {
		from(30 + i)
		if _, err := h.solveFrom(h.issueFor(t, "slide", clean(), false), h.ip, &SliderAnswer{X: 10, Trajectory: humanDrag(10)}, clean()); code(err) != "ANSWER_INVALID" {
			t.Fatalf("wrong answer: %v", err)
		}
	}
	if k := next(); k != domain.KindSlider {
		t.Fatalf("wrong pictures among many quiet passes: %s", k)
	}
}

// A generated easing curve passes the drag checks but adds risk.
func TestSmoothTrajectory(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	var eased [][3]float64
	for i := 0; i <= 40; i++ {
		p := float64(i) / 40
		// Random-looking timing does not hide the curve.
		eased = append(eased, [3]float64{float64(i)*16 + float64(i*7%5), p * p * (3 - 2*p) * answerX, math.Sin(p*3) * 2})
	}
	c := h.issueFor(t, "slide", clean(), false)
	out, err := h.solveWith(c, &SliderAnswer{X: answerX, Trajectory: eased}, clean())
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := h.verify(out.Token, "slide", "r-smooth"); !slices.Contains(v.RiskReasons, risk.ReasonTrajectorySmooth) {
		t.Fatalf("eased drag: %v", v.RiskReasons)
	}
	// A hand's steps are uneven.
	hand := slices.Clone(eased)
	for i := 1; i < len(hand)-1; i++ {
		hand[i][1] += float64(i*7%5-2) * 0.9
	}
	c = h.issueFor(t, "slide", clean(), false)
	out, err = h.solveWith(c, &SliderAnswer{X: answerX, Trajectory: hand}, clean())
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := h.verify(out.Token, "slide", "r-hand"); slices.Contains(v.RiskReasons, risk.ReasonTrajectorySmooth) {
		t.Fatalf("hand drag: %v", v.RiskReasons)
	}
}

// The signal page's counters: contradictions and pointers at issue, and
// what a passing solve added, against drag solves for the trajectory rule.
// The solve event carries the final reasons.
func TestSignalCounters(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	stealth := clean()
	stealth.CDP = true
	h.issueFor(t, "slide", stealth, false)
	scripted := clean()
	scripted.PointerMovesBeforeClick = 0
	h.issueFor(t, "slide", scripted, false)
	h.issueFor(t, "slide", touch(), false)

	drag := &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX)}
	c := h.issueFor(t, "slide", clean(), false)
	if _, err := h.solveFrom(c, netip.MustParseAddr("203.0.113.5"), drag, clean()); err != nil {
		t.Fatal(err)
	}

	hours, err := h.g.Stats.Hours(context.Background(), 1, h.clock, h.clock)
	if err != nil {
		t.Fatal(err)
	}
	got := hours[0].Counts
	for field, want := range map[string]int64{
		FieldCombo + ":" + risk.ComboCDPNoWebdriver: 1, FieldCombo + ":" + risk.ComboCleanNoMove: 1,
		FieldComboAny: 2, FieldSignalsFlagged: 1, FieldPointer + ":mouse": 3, FieldPointer + ":touch": 1,
		FieldSolveDrag: 1, FieldSolveReason + risk.ReasonIPChanged: 1, FieldSolveReason + risk.ReasonSolveTooFast: 1,
		"reason:" + risk.ReasonCDP: 1, "reason:" + risk.ReasonClickWithoutMove: 1,
	} {
		if got[field] != want {
			t.Errorf("%s = %d, want %d", field, got[field], want)
		}
	}
	evs, _ := h.g.Stats.Events(context.Background(), 1, 1)
	if len(evs) != 1 || !slices.Contains(evs[0].Reasons, risk.ReasonIPChanged) {
		t.Fatalf("solve event: %+v", evs)
	}
}

// One client network cannot put an app under attack however many wrong
// answers it sends, and wrong proofs do not count at all.
func TestAttackModeNeedsManyNetworks(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	h.g.Settings.AttackFailures, h.g.Settings.AttackRatioPercent, h.g.Settings.AttackHold = 20, 50, 15*time.Minute
	h.g.Settings.FailureBlockThreshold = 0
	wrong := func(ip netip.Addr, badProof bool) {
		t.Helper()
		h.ip = ip
		c := h.issueFor(t, "slide", clean(), false)
		want := "ANSWER_INVALID"
		nonces, _ := pow.Solve(c.Algorithm, c.ChallengeID, c.Params)
		if badProof {
			want = "PROOF_INVALID"
			for n := 0; pow.Verify(c.Algorithm, c.ChallengeID, c.Params, nonces) == nil; n++ {
				for j := range nonces {
					nonces[j] = strconv.Itoa(n)
				}
			}
		}
		_, _, err := h.g.Solve(context.Background(), SolveInput{AppKey: appA, Challenge: c.Challenge, Nonces: nonces,
			Origin: originA, ClientIP: ip, Answer: &SliderAnswer{X: 10, Trajectory: humanDrag(10)}, Signals: clean()})
		if code(err) != want {
			t.Fatalf("got %v, want %s", err, want)
		}
	}
	attacked := func() bool {
		on, err := h.g.State.UnderAttack(context.Background(), 1)
		if err != nil {
			t.Fatal(err)
		}
		return on
	}
	for i := range 40 {
		wrong(netip.AddrFrom4([4]byte{203, 0, 113, byte(i)}), false)
	}
	if attacked() {
		t.Fatal("one network put the app under attack")
	}
	for i := range 40 {
		wrong(netip.AddrFrom4([4]byte{198, 51, byte(i), 1}), true)
	}
	if attacked() {
		t.Fatal("wrong proofs put the app under attack")
	}
	// Nine more networks at the cap of two each reach twenty.
	for i := range 9 {
		wrong(netip.AddrFrom4([4]byte{192, 0, byte(i), 1}), false)
		if attacked() {
			t.Fatalf("under attack after %d networks", i+1)
		}
		wrong(netip.AddrFrom4([4]byte{192, 0, byte(i), 1}), false)
	}
	if !attacked() {
		t.Fatal("ten networks did not put the app under attack")
	}
}

// Only the request that spends a challenge's one attempt is listed as an
// event; replaying an expired or used challenge is counted, rate limited and
// leaves the real events in the queue.
func TestReplaysLeaveNoEvents(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	h.g.Settings.SolvePerIPPerMinute = 5
	events := func() int {
		evs, err := h.g.Stats.Events(context.Background(), 1, 100)
		if err != nil {
			t.Fatal(err)
		}
		return len(evs)
	}
	replay := func(c *IssueOutput, ip string, want string) {
		t.Helper()
		limited := 0
		for range 20 {
			_, _, err := h.g.Solve(context.Background(), SolveInput{AppKey: appA, Challenge: c.Challenge,
				Nonces: make([]string, c.Params.Puzzles), Origin: originA, ClientIP: netip.MustParseAddr(ip), Signals: clean()})
			switch code(err) {
			case "RATE_LIMITED":
				limited++
			case want:
			default:
				t.Fatalf("replay: %v, want %s", err, want)
			}
		}
		if limited != 15 {
			t.Fatalf("%s: %d of 20 rate limited, want 15", want, limited)
		}
	}
	c := h.issueFor(t, "login", clean(), false)
	if _, err := h.solveFrom(c, h.ip, nil, clean()); err != nil {
		t.Fatal(err)
	}
	if n := events(); n != 1 {
		t.Fatalf("%d events after one solve", n)
	}
	replayUsed := func(ip string) {
		nonces, _ := pow.Solve(c.Algorithm, c.ChallengeID, c.Params)
		_, _, err := h.g.Solve(context.Background(), SolveInput{AppKey: appA, Challenge: c.Challenge, Nonces: nonces,
			Origin: originA, ClientIP: netip.MustParseAddr(ip), Signals: clean()})
		if code(err) != "CHALLENGE_USED" {
			t.Fatalf("used: %v", err)
		}
	}
	replayUsed("203.0.113.1")
	h.clock = h.clock.Add(10 * time.Minute)
	replay(c, "203.0.113.2", "CHALLENGE_EXPIRED")
	if n := events(); n != 1 {
		t.Fatalf("%d events after replays, want the real one only", n)
	}
	hours, err := h.g.Stats.Hours(context.Background(), 1, h.clock.Add(-time.Hour), h.clock)
	if err != nil {
		t.Fatal(err)
	}
	var expired int64
	for _, hr := range hours {
		expired += hr.Counts["solve_fail:CHALLENGE_EXPIRED"]
	}
	if expired != 5 {
		t.Fatalf("expired replays counted %d times, want 5", expired)
	}
}

// A challenge that started without a click carries no pointer to compare, so
// a touch answer gets the touch rules; one requested with a mouse click
// still holds a touch claim to the mouse rules.
func TestAutoStartTouchAnswer(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	auto := clean()
	auto.Activation, auto.PointerMovesBeforeClick = risk.ActivationAuto, 0
	drag := &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX)}
	for name, c := range map[string]struct {
		issue    *risk.Signals
		mismatch bool
	}{"auto start": {auto, false}, "mouse click": {clean(), true}} {
		out, err := h.solveFrom(h.issueFor(t, "slide", c.issue, false), h.ip, drag, touch())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		v, _ := h.verify(out.Token, "slide", "r-"+strconv.FormatBool(c.mismatch))
		if got := slices.Contains(v.RiskReasons, risk.ReasonPointerMismatch); got != c.mismatch {
			t.Errorf("%s: %v", name, v.RiskReasons)
		}
		if got := slices.Contains(v.RiskReasons, risk.ReasonTouchInput); got == c.mismatch {
			t.Errorf("%s: %v", name, v.RiskReasons)
		}
	}
}

// Ordinary passes do not hide a large attack from a few networks, and one
// network cannot tip an app whose visitors make enough ordinary mistakes.
func TestAttackRatio(t *testing.T) {
	type src struct{ networks, failures, passes int }
	for name, c := range map[string]struct {
		traffic []src
		want    bool
	}{
		"ten networks among normal traffic": {[]src{{100, 0, 1}, {10, 60, 0}}, true},
		"one network in a busy app":         {[]src{{100, 1, 4}, {1, 2000, 0}}, false},
		"ordinary mistakes":                 {[]src{{100, 1, 4}}, false},
	} {
		h := newHarness(t)
		count := func(network string, failed bool) {
			if _, err := h.g.State.CountSolve(context.Background(), repository.SolveCount{AppID: 1, Network: network, Failed: failed,
				Now: h.clock, MinFailures: 100, MaxPerNetwork: 10, MinRatioPercent: 70, Hold: time.Minute}); err != nil {
				t.Fatal(err)
			}
		}
		for i, s := range c.traffic {
			for n := range s.networks {
				network := strconv.Itoa(i) + "-" + strconv.Itoa(n)
				for range s.passes {
					count(network, false)
				}
				for range s.failures {
					count(network, true)
				}
			}
		}
		if on, err := h.g.State.UnderAttack(context.Background(), 1); err != nil || on != c.want {
			t.Errorf("%s: under attack %v, want %v (%v)", name, on, c.want, err)
		}
	}
}

// A touch answer from a desktop browser is marked even when the widget
// started by itself and the issue could not tell.
func TestAutoStartDesktopTouch(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	auto := clean()
	auto.Activation, auto.PointerMovesBeforeClick = risk.ActivationAuto, 0
	for ua, want := range map[string]bool{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/140.0.0.0 Safari/537.36":       true,
		"Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 Chrome/140.0.0.0 Mobile Safari/537.36": false,
	} {
		c := h.issueFor(t, "slide", auto, false)
		nonces, _ := pow.Solve(c.Algorithm, c.ChallengeID, c.Params)
		out, _, err := h.g.Solve(context.Background(), SolveInput{AppKey: appA, Challenge: c.Challenge, Nonces: nonces, Origin: originA,
			ClientIP: h.ip, Answer: &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX)}, Signals: touch(), HeaderUA: ua})
		if err != nil {
			t.Fatal(err)
		}
		v, _ := h.verify(out.Token, "slide", "r-"+strconv.FormatBool(want))
		if got := slices.Contains(v.RiskReasons, risk.ReasonDesktopTouch); got != want {
			t.Errorf("%s: %v", ua, v.RiskReasons)
		}
	}
}

func sealForTest(t *testing.T, bucket, keyHex, appKey, action string, sig *risk.Signals) string {
	t.Helper()
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := json.Marshal(sig)
	if err != nil {
		t.Fatal(err)
	}
	nonce := []byte("0123456789ab")
	cipherText := make([]byte, len(plain))
	var blockIn [28]byte
	copy(blockIn[:12], "bg-seal-enc\x00")
	copy(blockIn[12:24], nonce)
	for off, counter := 0, uint32(0); off < len(plain); off, counter = off+32, counter+1 {
		binary.BigEndian.PutUint32(blockIn[24:28], counter)
		m := hmac.New(sha256.New, key)
		m.Write(blockIn[:])
		stream := m.Sum(nil)
		end := min(len(plain), off+32)
		for i := off; i < end; i++ {
			cipherText[i] = plain[i] ^ stream[i-off]
		}
	}
	header := "v1." + bucket + "." + base64.RawURLEncoding.EncodeToString(nonce) + "." + base64.RawURLEncoding.EncodeToString(cipherText)
	m := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(m, "bg-seal-mac\x00%s\x00%d:%s\x00%d:%s", header, len(appKey), appKey, len(action), action)
	return header + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func TestRotatingSignalSealingAndUnsealedPenalty(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	h.g.Settings.UnsealedSignalsScore = 30
	ctx := context.Background()

	bucket, keyHex := h.g.SignalSeal()
	unixHour := h.clock.Unix() / 3600
	if bucket != strconv.FormatInt(unixHour, 10) {
		t.Fatalf("bucket = %s, want %d", bucket, unixHour)
	}
	wantKey, err := hkdf.Key(sha256.New, h.g.Settings.SignalSealKey, nil, "botguard sdk signal seal v1\x00"+bucket, 32)
	if err != nil || keyHex != hex.EncodeToString(wantKey) {
		t.Fatalf("HKDF key mismatch: got %s, want %x (%v)", keyHex, wantKey, err)
	}

	// Sealed clean signals stay low-risk (invisible) even when UnsealedSignalsScore=30.
	sealed := sealForTest(t, bucket, keyHex, appA, "adaptive", clean())
	c, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "adaptive", Origin: originA, ClientIP: h.ip, SignalsSealed: sealed, Widget: "0.5.1"})
	if err != nil || c.Kind != domain.KindInvisible {
		t.Fatalf("sealed adaptive: %+v %v", c, err)
	}
	nonces, _ := pow.Solve(c.Algorithm, c.ChallengeID, c.Params)
	sol, _, err := h.g.Solve(ctx, SolveInput{AppKey: appA, Challenge: c.Challenge, Nonces: nonces, Origin: originA, ClientIP: h.ip, SignalsSealed: sealed})
	if err != nil {
		t.Fatal(err)
	}
	v, err := h.verify(sol.Token, "adaptive", "r-sealed-ok")
	if err != nil || !v.Success || v.RiskLevel != risk.LevelLow || len(v.RiskReasons) != 0 {
		t.Fatalf("sealed verify: %+v %v", v, err)
	}

	// Plain signals without seal add UnsealedSignalsScore once (30 -> medium -> slider) + UNSEALED_SIGNALS.
	cPlain, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "adaptive", Origin: originA, ClientIP: h.ip, Signals: clean()})
	if err != nil || cPlain.Kind != domain.KindSlider {
		t.Fatalf("plain signals must escalate to medium puzzle: %+v %v", cPlain, err)
	}
	h.clock = h.clock.Add(2 * time.Second)
	noncesPlain, _ := pow.Solve(cPlain.Algorithm, cPlain.ChallengeID, cPlain.Params)
	// Keyboard drag (+15): 30 + 15 = 45 (still medium, proving UnsealedSignalsScore is not double-charged on solve).
	kbSignals := clean()
	kbSignals.PointerType = risk.PointerKeyboard
	solPlain, _, err := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: cPlain.Challenge, Nonces: noncesPlain, Origin: originA, ClientIP: h.ip,
		Answer: &SliderAnswer{X: answerX, Trajectory: [][3]float64{{0, 0, 0}, {400, answerX, 0}}}, Signals: kbSignals,
	})
	if err != nil {
		t.Fatal(err)
	}
	vPlain, _ := h.verify(solPlain.Token, "adaptive", "r-plain-unsealed")
	if !slices.Contains(vPlain.RiskReasons, risk.ReasonUnsealedSignals) || vPlain.RiskLevel != risk.LevelMedium {
		t.Fatalf("plain unsealed verify: %+v", vPlain)
	}

	// Up to 24 hours (unixHour-24) still accepted for long-lived SPA tabs; >24h rejected as NO_SIGNALS when no plaintext fallback is sent.
	h.clock = h.clock.Add(20 * time.Hour)
	cPrev, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "adaptive", Origin: originA, ClientIP: h.ip, SignalsSealed: sealed})
	if err != nil || cPrev.Kind != domain.KindInvisible {
		t.Fatalf("20h SPA seal bucket must still open: %+v %v", cPrev, err)
	}

	// Wrong action binding or >24h expired bucket without plain signals is treated as nil signals (NO_SIGNALS).
	wrongAction := sealForTest(t, bucket, keyHex, appA, "login", clean())
	cBadBind, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "adaptive", Origin: originA, ClientIP: h.ip, SignalsSealed: wrongAction})
	if err != nil || cBadBind.Kind != domain.KindSlider {
		t.Fatalf("wrong action seal must fall back to nil signals: %+v %v", cBadBind, err)
	}
	h.clock = h.clock.Add(6 * time.Hour)
	cExpired, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "adaptive", Origin: originA, ClientIP: h.ip, SignalsSealed: sealed})
	if err != nil || cExpired.Kind != domain.KindSlider {
		t.Fatalf("26h old seal without plaintext fallback must expire to nil signals: %+v %v", cExpired, err)
	}

	// Expired seal WITH plaintext fallback (e.g. touch phone after >24h or severe clock jump)
	// falls back to plaintext signals (preserving pointer_type="touch" and charging only
	// UnsealedSignalsScore, never NO_SIGNALS or SESSION_MISMATCH on Solve).
	touchSig := touch()
	cFallbackPlain, _, err := h.g.Issue(ctx, IssueInput{
		AppKey: appA, Action: "slide", Origin: originA, ClientIP: h.ip,
		Signals: touchSig, SignalsSealed: sealed, // sealed is 26h expired
	})
	if err != nil {
		t.Fatal(err)
	}
	h.clock = h.clock.Add(2 * time.Second)
	noncesFB, _ := pow.Solve(cFallbackPlain.Algorithm, cFallbackPlain.ChallengeID, cFallbackPlain.Params)
	levelDrag := humanDrag(answerX)
	for i := range levelDrag {
		levelDrag[i][2] = 0
	}
	solFB, _, err := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: cFallbackPlain.Challenge, Nonces: noncesFB,
		Origin: originA, ClientIP: h.ip,
		Answer:        &SliderAnswer{X: answerX, Trajectory: levelDrag},
		Signals:       touchSig,
		SignalsSealed: "v2.1.1.aaaaaaaaaaaa.bbbb.ccccccccccccccccccccccccccccccccccccccccccc",
	})
	if err != nil {
		t.Fatalf("expired seal with plaintext touch fallback rejected: %v", err)
	}
	vFB, err := h.verify(solFB.Token, "slide", "r-expired-seal-touch-fallback")
	if err != nil || !vFB.Success || slices.Contains(vFB.RiskReasons, risk.ReasonNoSignals) ||
		slices.Contains(vFB.RiskReasons, risk.ReasonSessionMismatch) ||
		!slices.Contains(vFB.RiskReasons, risk.ReasonTouchInput) ||
		!slices.Contains(vFB.RiskReasons, risk.ReasonUnsealedSignals) {
		t.Fatalf("expected plaintext touch fallback without NO_SIGNALS/SESSION_MISMATCH, got %+v %v", vFB, err)
	}
}

func TestWorkerMismatchCounterAndVerifyClientIP(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	ctx := context.Background()

	wm := clean()
	wm.WorkerMismatch = true
	c := h.issueFor(t, "adaptive", wm, false)
	if c.Kind != domain.KindSlider {
		t.Fatalf("worker mismatch (45) must require puzzle: %s", c.Kind)
	}
	hours, err := h.g.Stats.Hours(ctx, 1, h.clock, h.clock)
	if err != nil {
		t.Fatal(err)
	}
	counts := hours[0].Counts
	if counts["reason:"+risk.ReasonWorkerMismatch] != 1 || counts[FieldCombo+":"+risk.ComboWorkerNoWebdriver] != 1 || counts[FieldSignalsFlagged] != 1 {
		t.Fatalf("worker mismatch counters: %v", counts)
	}

	// Solve from 192.0.2.10, verify with same /24 (different /32), different /24, and bad client_ip.
	tok1 := h.token(t)
	inSame := signed(keyA, secretA, h.clock, appA, tok1, "login", "r-ip-same")
	inSame.UserIPRaw = "192.0.2.250"
	vSame, err := h.g.Verify(ctx, inSame)
	if err != nil || !vSame.Success || slices.Contains(vSame.RiskReasons, risk.ReasonVerifyIPChanged) || !slices.Contains(vSame.RiskReasons, risk.ReasonExactIPChanged) {
		t.Fatalf("same /24 different /32: %+v %v", vSame, err)
	}

	tok2 := h.token(t)
	inDiff := signed(keyA, secretA, h.clock, appA, tok2, "login", "r-ip-diff")
	inDiff.UserIPRaw = "198.51.100.42"
	vDiff, err := h.g.Verify(ctx, inDiff)
	if err != nil || !vDiff.Success || !slices.Contains(vDiff.RiskReasons, risk.ReasonVerifyIPChanged) || vDiff.RiskLevel != risk.LevelMedium {
		// issue(t) had no signals -> NO_SIGNALS (40, medium); VERIFY_IP_CHANGED weight 0 keeps medium.
		t.Fatalf("different /24: %+v %v", vDiff, err)
	}

	// Reusing request_id with a different visitor network must conflict.
	inConflict := signed(keyA, secretA, h.clock, appA, tok2, "login", "r-ip-diff")
	inConflict.UserIPRaw = "192.0.2.10"
	if _, err := h.g.Verify(ctx, inConflict); code(err) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("different client_ip with same request_id: %v", err)
	}

	for _, badIP := range []string{"not-an-ip", "192.0.2.1:8080", "fe80::1%eth0", strings.Repeat("1", 65)} {
		inBad := signed(keyA, secretA, h.clock, appA, tok1, "login", "r-bad-ip")
		inBad.UserIPRaw = badIP
		if _, err := h.g.Verify(ctx, inBad); code(err) != "INVALID_REQUEST" {
			t.Errorf("bad client_ip %q accepted: %v", badIP, err)
		}
	}
}

func TestArgon2idGatewayPolicyAndLimiter(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	ctx := context.Background()
	h.g.Monitor = &Monitor{Instance: "gw-argon:8090"}
	h.g.PowLimiter = pow.NewVerifierLimiter(1, 64)

	highSig := clean()
	highSig.Webdriver = true
	highSig.HeadlessUA = true // score 100 -> LevelHigh

	// Disabled by default: high risk still gets sha256-target-v1.
	if c := h.issueFor(t, "adaptive", highSig, false); c.Algorithm != pow.AlgSHA256Target {
		t.Fatalf("argon2id disabled should issue sha256: %s", c.Algorithm)
	}

	// Enable Argon2id with fast 64 KiB test cost.
	h.g.Settings.Argon2idEnabled = true
	h.g.Settings.Argon2idMemoryKiB = 64
	h.g.Settings.Argon2idIterations = 2
	h.g.Settings.Argon2idPuzzles = 2
	h.g.Settings.Argon2idDifficulty = 2

	// Low-risk and medium-risk (NO_SIGNALS=40) stay on sha256-target-v1.
	if c := h.issueFor(t, "adaptive", clean(), false); c.Algorithm != pow.AlgSHA256Target {
		t.Fatalf("low risk must stay sha256: %s", c.Algorithm)
	}
	if c := h.issueFor(t, "adaptive", nil, false); c.Algorithm != pow.AlgSHA256Target {
		t.Fatalf("medium risk must stay sha256: %s", c.Algorithm)
	}

	// High-risk challenge gets argon2id-target-v1.
	cHigh := h.issueFor(t, "adaptive", highSig, false)
	if cHigh.Algorithm != pow.AlgArgon2idTarget || cHigh.Params.MemoryKiB != 64 || cHigh.Params.Iterations != 2 || cHigh.Params.Puzzles != 2 {
		t.Fatalf("high risk argon2id issue: %+v", cHigh)
	}
	noncesHigh, err := pow.Solve(cHigh.Algorithm, cHigh.ChallengeID, cHigh.Params)
	if err != nil {
		t.Fatalf("pow.Solve argon2id: %v", err)
	}

	// Saturate the single Argon2id verification slot: Argon2id solve must answer
	// 503 UNAVAILABLE immediately without burning the challenge, while SHA-256
	// solves continue unaffected.
	hold, err := h.g.PowLimiter.Acquire(pow.AlgArgon2idTarget, cHigh.Params)
	if err != nil {
		t.Fatal(err)
	}
	cSHA := h.issueFor(t, "login", clean(), false)
	shaNonces, _ := pow.Solve(cSHA.Algorithm, cSHA.ChallengeID, cSHA.Params)
	if _, _, err := h.g.Solve(ctx, SolveInput{AppKey: appA, Challenge: cSHA.Challenge, Nonces: shaNonces, Origin: originA, ClientIP: h.ip}); err != nil {
		hold()
		t.Fatalf("sha256 solve must bypass saturated argon2id slots: %v", err)
	}
	h.clock = h.clock.Add(2 * time.Second)
	drag := &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX)}
	if _, _, err := h.g.Solve(ctx, SolveInput{AppKey: appA, Challenge: cHigh.Challenge, Nonces: noncesHigh, Origin: originA, ClientIP: h.ip, Answer: drag, Signals: highSig}); code(err) != "UNAVAILABLE" {
		hold()
		t.Fatalf("saturated argon2id solve: got %v, want UNAVAILABLE", err)
	}
	hold()

	// Once capacity frees up, the unburned Argon2id challenge verifies and produces a valid token.
	solHigh, _, err := h.g.Solve(ctx, SolveInput{AppKey: appA, Challenge: cHigh.Challenge, Nonces: noncesHigh, Origin: originA, ClientIP: h.ip, Answer: drag, Signals: highSig})
	if err != nil {
		t.Fatalf("argon2id solve after release: %v", err)
	}
	if v, err := h.verify(solHigh.Token, "adaptive", "r-argon-high"); err != nil || !v.Success || v.RiskLevel != risk.LevelHigh {
		t.Fatalf("argon2id verify: %+v %v", v, err)
	}

	// Wrong Argon2id proof returns 422 PROOF_INVALID and burns the challenge (409 CHALLENGE_USED).
	cBad := h.issueFor(t, "login", highSig, false)
	badNonces := []string{"0", "0"}
	for n := 1; pow.Verify(cBad.Algorithm, cBad.ChallengeID, cBad.Params, badNonces) == nil; n++ {
		badNonces[0] = strconv.Itoa(n)
	}
	if _, _, err := h.g.Solve(ctx, SolveInput{AppKey: appA, Challenge: cBad.Challenge, Nonces: badNonces, Origin: originA, ClientIP: h.ip}); code(err) != "PROOF_INVALID" {
		t.Fatalf("wrong argon2id proof: %v", err)
	}
	goodForBad, _ := pow.Solve(cBad.Algorithm, cBad.ChallengeID, cBad.Params)
	if _, _, err := h.g.Solve(ctx, SolveInput{AppKey: appA, Challenge: cBad.Challenge, Nonces: goodForBad, Origin: originA, ClientIP: h.ip}); code(err) != "CHALLENGE_USED" {
		t.Fatalf("reused argon2id challenge: %v", err)
	}

	// Under-attack app issues argon2id-target-v1 even for low-risk traffic,
	// EXCEPT allowlisted IPs which stay on sha256-target-v1 + invisible.
	h.g.Settings.AttackFailures, h.g.Settings.AttackRatioPercent, h.g.Settings.AttackHold = 2, 50, 10*time.Minute
	for i := 0; i < 2; i++ {
		att := netip.AddrFrom4([4]byte{203, 0, byte(10 + i), 9})
		c, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "slide", Origin: originA, ClientIP: att, Signals: clean()})
		if err != nil {
			t.Fatal(err)
		}
		ns, _ := pow.Solve(c.Algorithm, c.ChallengeID, c.Params)
		_, _, _ = h.g.Solve(ctx, SolveInput{AppKey: appA, Challenge: c.Challenge, Nonces: ns, Origin: originA, ClientIP: att, Answer: &SliderAnswer{X: 10, Trajectory: humanDrag(10)}, Signals: clean()})
	}
	cAttacked := h.issueFor(t, "adaptive", clean(), false)
	if cAttacked.Algorithm != pow.AlgArgon2idTarget {
		t.Fatalf("under attack should issue argon2id: %s", cAttacked.Algorithm)
	}
	allowPrefix, _ := domain.NormalizeCIDR("198.51.100.77")
	h.apps.apps[appA].IPList = []domain.ListEntry{{Prefix: allowPrefix, Effect: domain.ListAllow}}
	cAllow, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "adaptive", Origin: originA, ClientIP: netip.MustParseAddr("198.51.100.77"), Signals: highSig})
	if err != nil || cAllow.Algorithm != pow.AlgSHA256Target || cAllow.Kind != domain.KindInvisible {
		t.Fatalf("allowlisted under attack must stay sha256 invisible: %+v %v", cAllow, err)
	}

	hm := h.g.Monitor.take(h.clock)
	if hm.Argon2idVerified != 2 || hm.Argon2idSaturated != 1 {
		t.Fatalf("monitor argon2id counters: verified=%d saturated=%d", hm.Argon2idVerified, hm.Argon2idSaturated)
	}
}

func TestClickAndGridFittsPathTelemetry(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	ctx := context.Background()

	// clickTargets: (60,50) -> (220,80) -> (140,160)
	clicks := [][3]float64{{620, 60, 50}, {1340, 220, 80}, {2190, 140, 160}}
	moves := []int{6, 12, 11}

	// Build a natural curved, late-decelerating human path vs a laser-collinear path.
	humanHop := func(a, b [3]float64, arc float64) [][3]float64 {
		var pts [][3]float64
		dx, dy := b[1]-a[1], b[2]-a[2]
		dt := b[0] - a[0]
		// Strong ease-out (1 - (1-u)^2.4) so the final 25% of distance takes much longer.
		for k := 1; k <= 12; k++ {
			u := float64(k) / 13.0
			s := 1 - math.Pow(1-u, 2.4)
			nx, ny := -dy/math.Hypot(dx, dy), dx/math.Hypot(dx, dy)
			curve := math.Sin(math.Pi*s) * arc
			pts = append(pts, [3]float64{a[0] + u*dt, a[1] + s*dx + nx*curve, a[2] + s*dy + ny*curve})
		}
		return pts
	}
	var humanPath [][3]float64
	humanPath = append(humanPath, humanHop(clicks[0], clicks[1], 14)...)
	humanPath = append(humanPath, humanHop(clicks[1], clicks[2], -11)...)

	var laserPath [][3]float64
	for i := 1; i < len(clicks); i++ {
		a, b := clicks[i-1], clicks[i]
		for k := 1; k <= 6; k++ {
			u := float64(k) / 7.0
			laserPath = append(laserPath, [3]float64{a[0] + u*(b[0]-a[0]), a[1] + u*(b[1]-a[1]), a[2] + u*(b[2]-a[2])})
		}
	}

	// 1. Oversized answer.path (> 200 points) rejected with 400 INVALID_REQUEST on both click and grid.
	tooLong := make([][3]float64, 201)
	cClick := h.issueFor(t, "clicks", clean(), false)
	if _, err := h.solveWith(cClick, &SliderAnswer{Clicks: clicks, MovesBetween: moves, Path: tooLong}, clean()); code(err) != "INVALID_REQUEST" {
		t.Fatalf("oversized click path: %v", err)
	}
	cGrid := h.issueFor(t, "count", clean(), false)
	gridClicks := [][3]float64{{650, 53, 33}, {1380, 160, 100}, {2260, 266, 166}}
	if _, err := h.solveWith(cGrid, &SliderAnswer{Clicks: gridClicks, MovesBetween: moves, Path: tooLong}, clean()); code(err) != "INVALID_REQUEST" {
		t.Fatalf("oversized grid path: %v", err)
	}

	// 2. Empty path (older widget) and curved human path pass without CLICK_PATH_SUSPICIOUS.
	for name, path := range map[string][][3]float64{"empty": nil, "human": humanPath} {
		c := h.issueFor(t, "clicks", clean(), false)
		sol, err := h.solveWith(c, &SliderAnswer{Clicks: clicks, MovesBetween: moves, Path: path}, clean())
		if err != nil {
			t.Fatalf("%s solve: %v", name, err)
		}
		v, err := h.verify(sol.Token, "clicks", "r-path-"+name)
		if err != nil || !v.Success || slices.Contains(v.RiskReasons, risk.ReasonClickPathSuspicious) {
			t.Fatalf("%s verify: %+v %v", name, v, err)
		}
	}

	// 3. Touch input skips mouse/pen Fitts path check even if path points are collinear.
	cTouch := h.issueFor(t, "clicks", touch(), false)
	solTouch, err := h.solveWith(cTouch, &SliderAnswer{Clicks: clicks, MovesBetween: []int{0, 0, 0}, Path: laserPath}, touch())
	if err != nil {
		t.Fatalf("touch solve: %v", err)
	}
	if v, _ := h.verify(solTouch.Token, "clicks", "r-path-touch"); slices.Contains(v.RiskReasons, risk.ReasonClickPathSuspicious) {
		t.Fatalf("touch flagged CLICK_PATH_SUSPICIOUS: %+v", v)
	}

	// 4. Synthetic laser-collinear path on click_shape (+25 weight pushes score 10 -> 35 = medium)
	// and on grid_count flags CLICK_PATH_SUSPICIOUS and increments solve_reason:CLICK_PATH_SUSPICIOUS.
	mildSig := clean()
	mildSig.DesktopNoPlugins = true // weight 10; +25 = 35 -> medium
	cSusClick := h.issueFor(t, "clicks", mildSig, false)
	solSusClick, err := h.solveWith(cSusClick, &SliderAnswer{Clicks: clicks, MovesBetween: moves, Path: laserPath}, mildSig)
	if err != nil {
		t.Fatalf("suspicious click solve: %v", err)
	}
	vSusClick, err := h.verify(solSusClick.Token, "clicks", "r-path-sus-click")
	if err != nil || !vSusClick.Success || vSusClick.RiskLevel != risk.LevelMedium || !slices.Contains(vSusClick.RiskReasons, risk.ReasonClickPathSuspicious) {
		t.Fatalf("suspicious click verify: %+v %v", vSusClick, err)
	}

	var gridLaser [][3]float64
	for i := 1; i < len(gridClicks); i++ {
		a, b := gridClicks[i-1], gridClicks[i]
		for k := 1; k <= 6; k++ {
			u := float64(k) / 7.0
			gridLaser = append(gridLaser, [3]float64{a[0] + u*(b[0]-a[0]), a[1] + u*(b[1]-a[1]), a[2] + u*(b[2]-a[2])})
		}
	}
	cSusGrid := h.issueFor(t, "count", clean(), false)
	solSusGrid, err := h.solveWith(cSusGrid, &SliderAnswer{Clicks: gridClicks, MovesBetween: moves, Path: gridLaser}, clean())
	if err != nil {
		t.Fatalf("suspicious grid solve: %v", err)
	}
	vSusGrid, err := h.verify(solSusGrid.Token, "count", "r-path-sus-grid")
	if err != nil || !vSusGrid.Success || !slices.Contains(vSusGrid.RiskReasons, risk.ReasonClickPathSuspicious) {
		t.Fatalf("suspicious grid verify: %+v %v", vSusGrid, err)
	}

	hours, err := h.g.Stats.Hours(ctx, 1, h.clock.Add(-time.Hour), h.clock)
	if err != nil {
		t.Fatal(err)
	}
	var solveReasonCount int64
	for _, hr := range hours {
		solveReasonCount += hr.Counts[FieldSolveReason+risk.ReasonClickPathSuspicious]
	}
	if solveReasonCount != 2 {
		t.Fatalf("solve_reason:CLICK_PATH_SUSPICIOUS = %d, want 2", solveReasonCount)
	}
}
