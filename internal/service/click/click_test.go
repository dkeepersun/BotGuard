package click

import (
	"math"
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

	// Curved path (11 px arc) with slow timing, but zero deceleration / accelerating into clicks across 3 clicks.
	undecelPath := buildCurvedHumanPath(normalClicks, 11.0, false)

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
		{"laser collinear two clicks", normalClicks[:2], buildCurvedHumanPath(normalClicks[:2], 0.08, true), "mouse", true},
		{"curved undecelerated synthetic approach", normalClicks, undecelPath, "mouse", true},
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
