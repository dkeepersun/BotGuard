package logic

import (
	"context"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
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
