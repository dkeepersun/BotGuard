package click

import (
	"math"
	"math/rand/v2"
	"testing"
)

var targets = []Target{{X: 50, Y: 60, R: 20}, {X: 200, Y: 40, R: 18}, {X: 120, Y: 150, R: 22}}

func TestCheck(t *testing.T) {
	human := [][3]float64{{1800, 52, 58}, {2650, 205, 44}, {3320, 118, 156}}
	moves := []int{0, 14, 9}
	cases := map[string]struct {
		clicks [][3]float64
		moves  []int
		input  string
		want   string
	}{
		"human mouse":     {human, moves, "mouse", ""},
		"edge of target":  {[][3]float64{{1800, 50 + 20 + 3.9, 60}, {2650, 200, 40}, {3320, 120, 150}}, moves, "mouse", ""},
		"wrong order":     {[][3]float64{{1800, 200, 40}, {2650, 50, 60}, {3320, 120, 150}}, moves, "mouse", ReasonPosition},
		"just outside":    {[][3]float64{{1800, 50 + 20 + 4.1, 60}, {2650, 200, 40}, {3320, 120, 150}}, moves, "mouse", ReasonPosition},
		"too few":         {human[:2], moves[:2], "mouse", ReasonCount},
		"no time to read": {[][3]float64{{120, 52, 58}, {900, 205, 44}, {1700, 118, 156}}, moves, "mouse", ReasonTooSoon},
		"machine gun":     {[][3]float64{{1800, 52, 58}, {1850, 205, 44}, {2500, 118, 156}}, moves, "mouse", ReasonTooFast},
		"metronome":       {[][3]float64{{1800, 52, 58}, {2400, 205, 44}, {3005, 118, 156}}, moves, "mouse", ReasonEqualGaps},
		"teleport clicks": {human, []int{5, 0, 1}, "mouse", ReasonTeleport},
		"missing moves":   {human, nil, "mouse", ReasonTeleport},
		"touch taps":      {human, []int{0, 0, 0}, "touch", ""},
		"out of order ts": {[][3]float64{{1800, 52, 58}, {1500, 205, 44}, {3320, 118, 156}}, moves, "mouse", ReasonTimeOrder},
		"too slow":        {[][3]float64{{1800, 52, 58}, {2650, 205, 44}, {61000, 118, 156}}, moves, "mouse", ReasonTooSlow},
	}
	for name, c := range cases {
		if got := Check(targets, c.clicks, c.moves, c.input); got != c.want {
			t.Errorf("%s: got %q want %q", name, got, c.want)
		}
	}
}

func TestOverlaps(t *testing.T) {
	if !Overlaps(targets, 60, 60, 10, 0) || Overlaps(targets, 300, 190, 5, 2) {
		t.Fatal("overlap")
	}
}

// A tap 7 px outside the target counts for touch, not for a mouse.
func TestTouchTolerance(t *testing.T) {
	targets := []Target{{X: 50, Y: 50, R: 15}, {X: 200, Y: 120, R: 15}}
	clicks := [][3]float64{{900, 50 + 15 + 7, 50}, {1700, 200, 120}}
	if r := Check(targets, clicks, []int{3, 5}, "mouse"); r != ReasonPosition {
		t.Fatalf("mouse: %q", r)
	}
	if r := Check(targets, clicks, nil, "touch"); r != "" {
		t.Fatalf("touch: %q", r)
	}
	far := [][3]float64{{900, 50 + 15 + 10, 50}, {1700, 200, 120}}
	if r := Check(targets, far, nil, "touch"); r != ReasonPosition {
		t.Fatalf("touch 10 px out: %q", r)
	}
}

// buildCurvedHumanPath generates a curved, decelerating pointer trajectory
// between clicks, including pre-first-click movement and natural hover dwell
// before each mouse click.
func buildCurvedHumanPath(clicks [][3]float64, arcPx float64, decelerate bool) [][3]float64 {
	var path [][3]float64
	// Initial approach before click 0.
	c0 := clicks[0]
	for k := 0; k < 5; k++ {
		u := float64(k) / 5
		path = append(path, [3]float64{c0[0] - 240 + u*180, c0[1] - 40*(1-u), c0[2] + 25*(1-u) + math.Sin(u*math.Pi)*4})
	}
	for i := 1; i < len(clicks); i++ {
		a, b := clicks[i-1], clicks[i]
		dx, dy := b[1]-a[1], b[2]-a[2]
		d := math.Hypot(dx, dy)
		nx, ny := -dy/d, dx/d
		const samples = 12
		moveSpan := b[0] - a[0] - 70 // 70 ms hover/press dwell on target
		if !decelerate {
			moveSpan = b[0] - a[0]
		}
		for s := 1; s <= samples; s++ {
			if !decelerate && s == samples {
				continue
			}
			tau := float64(s) / float64(samples)
			t := a[0] + tau*moveSpan
			u := tau
			if decelerate {
				// Ease-out approach: fast middle flight, gentle slowdown near target.
				u = 1 - math.Pow(1-tau, 2.2)
			} else {
				// Accelerating / un-decelerated synthetic approach.
				u = math.Pow(tau, 1.35)
			}
			arc := math.Sin(u*math.Pi) * arcPx * float64(1-2*(i%2))
			px := math.Round((a[1]+dx*u+nx*arc)*10) / 10
			py := math.Round((a[2]+dy*u+ny*arc)*10) / 10
			path = append(path, [3]float64{math.Round(t), px, py})
		}
	}
	return path
}

func TestFittsSuspicious(t *testing.T) {
	normalClicks := [][3]float64{{1500, 45, 55}, {2280, 235, 48}, {2960, 115, 165}}
	humanPath := buildCurvedHumanPath(normalClicks, 11.0, true)

	// Superhuman Fitts clicks: D1 ≈ 221 px (45+38*log2(1+11.05)=181.5 ms), dt1=160 ms;
	// D2 ≈ 195 px (45+38*log2(1+9.75)=175.2 ms), dt2=152 ms (both >= 150 ms so Rhythm passes).
	superhumanClicks := [][3]float64{{1400, 30, 40}, {1560, 250, 62}, {1712, 95, 180}}
	superhumanPath := buildCurvedHumanPath(superhumanClicks, 9.0, true)

	// Single fast hop + normal second hop: should not flag (requires multiple hops).
	oneFastHopClicks := [][3]float64{{1400, 30, 40}, {1560, 250, 62}, {2350, 95, 180}}
	oneFastHopPath := buildCurvedHumanPath(oneFastHopClicks, 9.0, true)

	// Laser-straight path (rounded to 0.1 px as browser telemetry does) with normal human timing & deceleration.
	laserPath := buildCurvedHumanPath(normalClicks, 0.0, true)

	// Slow 700ms+ curved hops (human pausing / reading PromptImage mid-way) must NOT flag,
	// whereas fast unpaused < 260ms ballistic hops that accelerate into clicks DO flag.
	slowUndecelPath := buildCurvedHumanPath(normalClicks, 11.0, false)
	ballisticUndecelClicks := [][3]float64{{1500, 45, 55}, {1725, 235, 48}, {1945, 115, 165}}
	fastUndecelPath := buildCurvedHumanPath(ballisticUndecelClicks, 11.0, false)

	// Jump-straight-to-click synthetic path: dispatches 2 hover moves right at each target coordinate.
	jumpPath := [][3]float64{
		{1460, 45, 55}, {1480, 45.2, 55.1},
		{2240, 234.8, 48.1}, {2260, 235, 48},
		{2920, 115.1, 164.9}, {2945, 115, 165},
	}

	// Early-capped human path: 120 samples exhausted before click 1 so hop 2 has no samples.
	earlyCapPath := humanPath[:10]

	cases := []struct {
		name   string
		clicks [][3]float64
		path   [][3]float64
		input  string
		want   bool
	}{
		{"human curved decelerating mouse", normalClicks, humanPath, "mouse", false},
		{"human curved decelerating pen", normalClicks, humanPath, "pen", false},
		{"older widget empty path", normalClicks, nil, "mouse", false},
		{"too few path samples", normalClicks, humanPath[:3], "mouse", false},
		{"single click", normalClicks[:1], humanPath, "mouse", false},
		{"touch ignores laser path", normalClicks, laserPath, "touch", false},
		{"touch ignores superhuman Fitts", superhumanClicks, superhumanPath, "touch", false},
		{"keyboard ignores path", normalClicks, laserPath, "keyboard", false},
		{"single fast hop then normal hop", oneFastHopClicks, oneFastHopPath, "mouse", false},
		{"early capped path telemetry", normalClicks, earlyCapPath, "mouse", false},
		{"superhuman Fitts multi-hop leaps", superhumanClicks, superhumanPath, "mouse", true},
		{"superhuman Fitts pen", superhumanClicks, superhumanPath, "pen", true},
		{"laser collinear multi-segment path", normalClicks, laserPath, "mouse", true},
		{"single linear hop between two clicks (trace_end vertical endpoints)", [][3]float64{{1500, 298, 42}, {2120, 298, 164}}, buildCurvedHumanPath([][3]float64{{1500, 298, 42}, {2120, 298, 164}}, 0.0, true), "mouse", false},
		{"slow hop while reading PromptImage not false-flagged", normalClicks, slowUndecelPath, "mouse", false},
		{"fast unpaused ballistic undecelerated synthetic approach", ballisticUndecelClicks, fastUndecelPath, "mouse", true},
		{"jump straight to click coordinates", normalClicks, jumpPath, "mouse", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FittsSuspicious(tc.clicks, tc.path, tc.input); got != tc.want {
				t.Errorf("FittsSuspicious() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStrictTouchAndKinematics(t *testing.T) {
	targs := []Target{{X: 50, Y: 50, R: 15}, {X: 200, Y: 120, R: 15}, {X: 90, Y: 165, R: 15}}
	// 7 px outside R: passes default touch slack (9 px) but fails StrictTouchTolerance (5 px).
	clicks := [][3]float64{{1200, 50 + 15 + 7, 50}, {1950, 200, 120}, {2600, 90, 165}}
	if r := Check(targs, clicks, nil, "touch"); r != "" {
		t.Fatalf("default touch slack rejected 7px: %q", r)
	}
	if r := CheckWithSlack(targs, clicks, nil, "touch", true); r != ReasonPosition {
		t.Fatalf("strict touch slack accepted 7px: %q", r)
	}
	strictOK := [][3]float64{{1200, 50 + 15 + 4.5, 50}, {1950, 200, 120}, {2600, 90, 165}}
	if r := CheckWithSlack(targs, strictOK, nil, "touch", true); r != "" {
		t.Fatalf("strict touch slack rejected 4.5px: %q", r)
	}

	// TouchFittsSuspicious flags superhuman multi-hop touch taps while allowing human taps.
	if TouchFittsSuspicious(strictOK, "touch") {
		t.Error("normal human touch taps flagged TouchFittsSuspicious")
	}
	fastTouch := [][3]float64{{1200, 25, 35}, {1352, 285, 45}, {1505, 40, 175}}
	if !TouchFittsSuspicious(fastTouch, "touch") {
		t.Error("superhuman multi-hop touch taps not flagged TouchFittsSuspicious")
	}

	// DwellSuspicious allows Mac/Windows trackpad Tap-to-Click (0..4ms) and VSync /
	// Firefox RFP quantized frame multiples, while flagging >=4-tap synchronous
	// dispatchEvent bursts (< 1.5ms) and non-VSync fixed-sleep presses (< 0.5ms spread).
	if DwellSuspicious([]float64{68, 94, 81}) {
		t.Error("natural press durations flagged DwellSuspicious")
	}
	if DwellSuspicious([]float64{0, 2.4, 1.1}) {
		t.Error("trackpad Tap-to-Click (0..4ms) across 3 clicks false-flagged DwellSuspicious")
	}
	if DwellSuspicious([]float64{16.7, 16.6, 16.8, 16.7}) ||
		DwellSuspicious([]float64{8.3, 8.4, 8.3, 8.5}) ||
		DwellSuspicious([]float64{50.0, 50.2, 49.9, 50.1}) ||
		DwellSuspicious([]float64{100.0, 100.0, 100.0, 100.0}) {
		t.Error("60Hz/120Hz VSync or 100ms RFP quantized dwell false-flagged DwellSuspicious")
	}
	if !DwellSuspicious([]float64{-0.1}) || !DwellSuspicious([]float64{5001}) {
		t.Error("out-of-bounds (<0 or >5000ms) dwell not flagged DwellSuspicious")
	}
	if !DwellSuspicious([]float64{0, 0.3, 0.1, 0.4}) {
		t.Error("4-tap synchronous dispatchEvent burst (<1.5ms) not flagged DwellSuspicious")
	}
	if !DwellSuspicious([]float64{45.0, 45.2, 45.1, 45.3}) {
		t.Error("fixed-sleep non-VSync press dwell across 4 taps not flagged DwellSuspicious")
	}

	// AgentReasoningPause: early firstMoveMs > 0 (e.g. 340ms on #panel) must NEVER fall
	// through into noEarlyPath when stage path starts right before t0!
	lateEntryPath := [][3]float64{{2720, 46, 48}, {2760, 49, 49}, {2880, 110, 82}, {3010, 170, 113}}
	if AgentReasoningPause([][3]float64{{2800, 50, 50}, {3050, 175, 115}}, []int{0, 12}, lateEntryPath, 340, "mouse") {
		t.Error("early firstMoveMs=340ms fell through into noEarlyPath and false-flagged AgentReasoningPause")
	}

	// AgentReasoningPause flags 1.5-15s dead pointer silence followed by rapid uniform burst.
	humanPath := buildCurvedHumanPath(strictOK, 10, true)
	if AgentReasoningPause(strictOK, []int{6, 12, 11}, humanPath, 420, "mouse") {
		t.Error("normal human click sequence flagged AgentReasoningPause")
	}
	agentClicks := [][3]float64{{4200, 50, 50}, {4430, 200, 120}, {4670, 90, 165}}
	if !AgentReasoningPause(agentClicks, []int{0, 2, 2}, nil, 4180, "mouse") {
		t.Error("cloud VLM GUI agent pause + rapid burst not flagged AgentReasoningPause")
	}
	// Mobile touch human reading a 2-target prompt (zero hover moves before first tap)
	// then tapping two targets 260ms apart must NOT false-trigger AgentReasoningPause.
	mobileTwoTap := [][3]float64{{2400, 50, 50}, {2660, 175, 115}}
	if AgentReasoningPause(mobileTwoTap, nil, nil, 2400, "touch") {
		t.Error("normal 2-tap mobile touch user after reading prompt false-flagged AgentReasoningPause")
	}
	// Desktop human reading a 2-target prompt with resting mouse then moving naturally
	// (18 pointermove events over 280ms) must NOT false-trigger AgentReasoningPause.
	desktopTwoClick := [][3]float64{{2800, 50, 50}, {3080, 175, 115}}
	if AgentReasoningPause(desktopTwoClick, []int{0, 18}, nil, 2750, "mouse") {
		t.Error("normal 2-click desktop reader with natural inter-click path false-flagged AgentReasoningPause")
	}
	// Touch GUI agent with 3 uniformly paced taps after 3.6s inference pause IS flagged.
	touchAgent := [][3]float64{{3600, 45, 45}, {3850, 195, 120}, {4105, 85, 165}}
	if !AgentReasoningPause(touchAgent, nil, nil, 3600, "touch") {
		t.Error("3-tap uniform cadence touch agent not flagged AgentReasoningPause")
	}
}

func TestThreeClickFalsePositiveReliefAndOneTapClosure(t *testing.T) {
	// 1. Natural 3-click human cadence whose two inter-click gaps happen to be
	// 10 ms apart (e.g. 520 ms and 530 ms) must NOT be rejected as EQUAL_GAPS,
	// while 4+ clicks with < 15 ms spread and 3-click < 4 ms machine sleep still reject.
	natural3 := [][3]float64{{1500, 50, 60}, {2020, 200, 40}, {2550, 120, 150}}
	if got := Check(targets, natural3, []int{3, 9, 8}, "mouse"); got != "" {
		t.Fatalf("natural 3-click human with 10ms gap spread rejected: %q", got)
	}
	machine3 := [][3]float64{{1500, 50, 60}, {2100, 200, 40}, {2702, 120, 150}}
	if got := Check(targets, machine3, []int{3, 9, 8}, "mouse"); got != ReasonEqualGaps {
		t.Fatalf("machine 3-click with 2ms gap spread should reject EQUAL_GAPS, got %q", got)
	}
	fourTargets := append(append([]Target{}, targets...), Target{X: 255, Y: 155, R: 18})
	machine4 := [][3]float64{{1500, 50, 60}, {2020, 200, 40}, {2530, 120, 150}, {3048, 255, 155}}
	if got := Check(fourTargets, machine4, []int{2, 8, 7, 9}, "mouse"); got != ReasonEqualGaps {
		t.Fatalf("4-click with 12ms gap spread should reject EQUAL_GAPS, got %q", got)
	}

	// 2. Mobile touch user reading prompt for 2.8s then tapping 3 grid cells at
	// natural human speed (gaps 310 ms and 332 ms) must NOT false-trigger AgentReasoningPause.
	mobileThreeCell := [][3]float64{{2800, 52, 48}, {3110, 162, 52}, {3442, 268, 148}}
	if AgentReasoningPause(mobileThreeCell, nil, nil, 2800, "touch") {
		t.Error("natural mobile 3-tap grid selection after reading prompt false-flagged AgentReasoningPause")
	}
	mobileFastNatural := [][3]float64{{2500, 52, 48}, {2715, 162, 52}, {2960, 268, 148}}
	if AgentReasoningPause(mobileFastNatural, nil, nil, 2500, "touch") {
		t.Error("mobile 3-tap with 30ms gap variation false-flagged AgentReasoningPause")
	}

	// 3. 1-Tap (targets == 1) anti-teleport & entry path security closure.
	oneTarget := []Target{{X: 160, Y: 105, R: 18}}
	oneClick := [][3]float64{{1150, 162, 103}}
	if got := Check(oneTarget, oneClick, []int{0}, "mouse"); got != ReasonTeleport {
		t.Fatalf("1-tap mouse with [0] moves must reject TELEPORT, got %q", got)
	}
	if got := Check(oneTarget, oneClick, []int{1}, "pen"); got != ReasonTeleport {
		t.Fatalf("1-tap pen with [1] move must reject TELEPORT, got %q", got)
	}
	if got := Check(oneTarget, oneClick, []int{0}, "touch"); got != "" {
		t.Fatalf("1-tap touch with [0] hover moves must pass, got %q", got)
	}
	if got := Check(oneTarget, oneClick, []int{6}, "mouse"); got != "" {
		t.Fatalf("1-tap mouse with 6 pre-click moves must pass, got %q", got)
	}

	// Natural fast human wrist flick across 145 px into 1-tap target: passes FittsSuspicious.
	var humanFlick [][3]float64
	for i := 0; i < 7; i++ {
		tau := float64(i) / 7.0
		u := 1 - math.Pow(1-tau, 2.1)
		humanFlick = append(humanFlick, [3]float64{
			880 + tau*230,
			math.Round((25+137*u)*10) / 10,
			math.Round((30+73*u+math.Sin(u*math.Pi)*4.2)*10) / 10,
		})
	}
	if FittsSuspicious(oneClick, humanFlick, "mouse") {
		t.Error("natural fast curved human flick into 1-tap target flagged FittsSuspicious")
	}

	// Zero-curvature constant-speed linear script tween into 1-tap target: flagged!
	var linearTween [][3]float64
	for i := 0; i < 7; i++ {
		u := float64(i) / 7.0
		linearTween = append(linearTween, [3]float64{
			870 + u*240,
			math.Round((20+142*u)*10) / 10,
			math.Round((25+78*u)*10) / 10,
		})
	}
	if !FittsSuspicious(oneClick, linearTween, "mouse") {
		t.Error("zero-curvature linear tween into 1-tap target not flagged FittsSuspicious")
	}

	// Fake corner micro-wiggle + instant teleport jump to 1-tap target: flagged!
	wiggleTeleport := [][3]float64{
		{820, 12, 14}, {845, 13, 14.5}, {870, 13.5, 15}, {895, 14, 15.2}, {920, 14.4, 15.5},
	}
	if !FittsSuspicious(oneClick, wiggleTeleport, "mouse") {
		t.Error("corner micro-wiggle + teleport jump to 1-tap target not flagged FittsSuspicious")
	}

	// Curved constant-speed synthetic Bézier tween into 1-tap target: flagged!
	var uniformArc [][3]float64
	for i := 0; i < 7; i++ {
		u := float64(i) / 7.0
		uniformArc = append(uniformArc, [3]float64{
			860 + u*280,
			20 + 142*u,
			25 + 78*u + math.Sin(u*math.Pi)*8.5,
		})
	}
	if !FittsSuspicious(oneClick, uniformArc, "mouse") {
		t.Error("constant-speed curved synthetic Bézier into 1-tap target not flagged FittsSuspicious")
	}

	// Single-element dwell_ms validation works on 1-tap (allowing 0..4ms Tap-to-Click).
	if DwellSuspicious([]float64{0.0}) || DwellSuspicious([]float64{2.5}) {
		t.Error("1-tap trackpad Tap-to-Click (0..4ms) false-flagged DwellSuspicious")
	}
	if DwellSuspicious([]float64{76.0}) {
		t.Error("1-tap normal 76ms human press dwell flagged DwellSuspicious")
	}

	// 1-Tap fast intuition click (260ms >= 250ms) and Round-2 resting-cursor click (movesBetween=[0]).
	if got := Check(oneTarget, [][3]float64{{260, 162, 103}}, []int{4}, "mouse"); got != "" {
		t.Fatalf("1-tap fast 260ms human click rejected: %q", got)
	}
	if got := CheckRound(oneTarget, [][3]float64{{310, 162, 103}}, []int{0}, "mouse", false, 2); got != "" {
		t.Fatalf("Round-2 1-tap resting cursor click (moves=[0]) rejected: %q", got)
	}
}

func TestSingleClickFastHumanFlickNoFalsePositive(t *testing.T) {
	// 1. Real-device fast slight-arc mouse flick onto a large 1-Tap shadow_anomaly
	// target (production event #33 reproduction): 6 pre-click samples over ~96 ms
	// across 162 px, slight 0.45 px wrist arc, mid-stride press with ZERO late deceleration.
	fastClick := [][3]float64{{980, 192, 118}}
	fastSweep6 := [][3]float64{
		{884.0, 30.0, 52.0},
		{900.4, 57.2, 63.3},
		{917.1, 85.1, 74.8},
		{933.3, 112.4, 86.0},
		{950.2, 140.8, 97.4},
		{966.6, 168.5, 108.6},
	}
	if FittsSuspicious(fastClick, fastSweep6, "mouse") {
		t.Error("fast 6-sample slight-arc un-decelerated human mouse flick false-flagged FittsSuspicious")
	}

	// 2. Longer 10-sample (9-interval >= 8) fast human sweep across 220 px with
	// mild 0.28 px wrist curvature and realistic browser polling variation (cv ~0.075),
	// clicking mid-sweep without slowing down.
	longFastClick := [][3]float64{{1120, 245, 134}}
	longHumanSweep := [][3]float64{
		{962.0, 25.0, 44.0},
		{978.3, 48.2, 53.7},
		{995.1, 74.0, 64.3},
		{1011.4, 97.5, 73.9},
		{1028.8, 123.6, 84.6},
		{1045.0, 146.4, 93.9},
		{1062.4, 173.1, 104.8},
		{1078.7, 196.2, 114.2},
		{1096.2, 221.8, 124.6},
		{1112.5, 241.0, 132.4},
	}
	if FittsSuspicious(longFastClick, longHumanSweep, "mouse") {
		t.Error("9-interval mild-arc un-decelerated human mouse sweep false-flagged FittsSuspicious")
	}

	// 3. Ample-sample (>= 8 intervals) extreme machine laser-straight tween (< 0.18 px)
	// with jittered timestamps still flags.
	ts := []float64{860.0, 878.4, 895.1, 914.7, 931.2, 950.6, 967.3, 986.9, 1003.5}
	var jitteredLaser [][3]float64
	for i, tv := range ts {
		u := float64(i) / float64(len(ts))
		jitteredLaser = append(jitteredLaser, [3]float64{
			tv,
			math.Round((25+220*u)*10) / 10,
			math.Round((44+90*u)*10) / 10,
		})
	}
	if !FittsSuspicious(longFastClick, jitteredLaser, "mouse") {
		t.Error("9-interval jittered-dt laser-straight machine tween (<0.18px) must flag FittsSuspicious")
	}

	// 4. Ample-sample (>= 8 intervals) extreme machine constant-velocity curved path
	// (cv < 0.045) with jittered timestamps still flags.
	var constantSpeedArc [][3]float64
	for _, tv := range ts {
		dtFrac := (tv - ts[0]) / (1120.0 - ts[0])
		constantSpeedArc = append(constantSpeedArc, [3]float64{
			tv,
			25 + 220*dtFrac,
			44 + 90*dtFrac + math.Sin(dtFrac*math.Pi)*4.0,
		})
	}
	if !FittsSuspicious(longFastClick, constantSpeedArc, "mouse") {
		t.Error("9-interval constant-speed (cv < 0.045) curved machine path must flag FittsSuspicious")
	}

	// 5. Human 1-Tap exploration + reversal sweep (e.g. tracking slit_scan/motion
	// across 160 px rightwards with brisk 60 px frame steps, then sweeping back left
	// to click at net chord d = 70 px from entry[0]): must NOT false-flag teleport!
	reversalClick := [][3]float64{{992, 110, 72}}
	reversalExplore := [][3]float64{
		{760.0, 40.0, 70.0},
		{778.2, 92.0, 73.5},
		{796.8, 152.0, 76.2}, // 60 px step (> 0.80 * 70 = 56 px net chord, << 0.80 * 250 px arc!)
		{814.5, 200.0, 75.0},
		{895.0, 174.0, 74.1},
		{913.6, 136.0, 72.8},
		{931.4, 114.0, 72.1},
	}
	if FittsSuspicious(reversalClick, reversalExplore, "mouse") {
		t.Error("human 1-Tap visual scan + reversal sweep false-flagged FittsSuspicious")
	}

	// 6. Real-device sampling pause (> 55 ms gap in entry when cursor left margin or
	// paused before re-initiating sweep — production ID 33 & ID 39): truncates to final
	// contiguous entry segment instead of flagging the pause jump as TELEPORT.
	pausedEntryClick := [][3]float64{{1240, 210, 128}}
	pausedEntryPath := [][3]float64{
		{420, 18, 22},
		{438, 24, 25},
		// Cursor leaves stage / pauses for 680 ms (> 55 ms), re-entering near target:
		{1118, 132, 92},
		{1136, 152, 101},
		{1154, 173, 111},
		{1171, 191, 119},
		{1189, 204, 125},
	}
	if FittsSuspicious(pausedEntryClick, pausedEntryPath, "mouse") {
		t.Error("1-Tap entry with >55ms sampling gap false-flagged FittsSuspicious")
	}
}

func TestSingleClickScriptedApproachFlagged(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	for range 200 {
		// Straight scripted tween with jittered sleeps, too short for the 8-interval checks.
		for _, steps := range []int{6, 7} {
			tm := 1000.0
			var path [][3]float64
			for i := range steps {
				u := float64(i) / float64(steps)
				path = append(path, [3]float64{tm, 20 + 220*u, 30 + 90*u})
				tm += 12 + r.Float64()*10
			}
			if !FittsSuspicious([][3]float64{{tm + 60, 240, 120}}, path, "mouse") {
				t.Fatalf("%d-sample straight scripted approach not flagged: %v", steps, path)
			}
		}
		// Curved and uneven, but 247 px in 30-60 ms is out of reach for a hand.
		total := 30 + r.Float64()*30
		var fast [][3]float64
		for i := range 6 {
			u := float64(i) / 6
			fast = append(fast, [3]float64{1000 + total*u + r.Float64()*2, 20 + 230*u, 30 + 90*u + 4*math.Sin(3*u) + r.Float64()})
		}
		if !FittsSuspicious([][3]float64{{1000 + total + 1, 250, 120}}, fast, "mouse") {
			t.Fatalf("247 px approach in %.0f ms not flagged", total)
		}
	}

	// A pixel-quantized, near-horizontal human move may look perfectly straight.
	flat := [][3]float64{{0, 20, 50}, {17, 38, 50}, {33, 71, 50}, {51, 112, 50}, {67, 141, 50}, {84, 158, 50}}
	if FittsSuspicious([][3]float64{{150, 166, 50}}, flat, "mouse") {
		t.Error("short near-horizontal human move false-flagged")
	}
}
