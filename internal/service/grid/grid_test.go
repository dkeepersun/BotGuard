package grid

import (
	"math"
	"testing"

	"github.com/dkeepersun/BotGuard/internal/service/click"
)

func TestCellAt(t *testing.T) {
	for _, c := range []struct {
		x, y float64
		want int
	}{{0, 0, 0}, {106, 10, 0}, {107, 10, 1}, {319.9, 199.9, 8}, {160, 100, 4}, {-1, 5, -1}, {320, 5, -1}} {
		if got := CellAt(320, 200, 3, 3, c.x, c.y); got != c.want {
			t.Errorf("(%v, %v): %d, want %d", c.x, c.y, got, c.want)
		}
	}
}

func TestCheck(t *testing.T) {
	p := Puzzle{Width: 320, Height: 200, Rows: 3, Cols: 3, Answer: []int{0, 4, 8}}
	human := [][3]float64{{1500, 50, 30}, {2350, 160, 100}, {3050, 270, 170}}
	moves := []int{5, 9, 7}
	cases := []struct {
		name   string
		clicks [][3]float64
		moves  []int
		input  string
		want   string
	}{
		{"correct", human, moves, "mouse", ""},
		// Selecting a wrong cell and taking it back still counts.
		{"second thoughts", [][3]float64{{1500, 50, 30}, {2100, 160, 30}, {2800, 160, 40}, {3500, 160, 100}, {4300, 270, 170}}, []int{4, 6, 5, 8, 9}, "mouse", ""},
		{"missing cell", human[:2], moves[:2], "mouse", ReasonSelection},
		{"extra cell", append(append([][3]float64{}, human...), [3]float64{3900, 50, 170}), []int{5, 9, 7, 6}, "mouse", ReasonSelection},
		{"outside", [][3]float64{{1500, 50, 30}, {2300, 400, 100}}, []int{5, 9}, "mouse", ReasonOutside},
		{"no clicks", nil, nil, "mouse", click.ReasonCount},
		{"too soon", [][3]float64{{100, 50, 30}, {2300, 160, 100}, {3100, 270, 170}}, moves, "mouse", click.ReasonTooSoon},
		{"teleport", human, []int{5, 0, 0}, "mouse", click.ReasonTeleport},
		{"touch skips moves", human, []int{0, 0, 0}, "touch", ""},
		{"equal gaps", [][3]float64{{1500, 50, 30}, {2300, 160, 100}, {3100, 270, 170}, {3900, 270, 30}, {4700, 270, 30}}, []int{4, 4, 4, 4, 4}, "mouse", click.ReasonEqualGaps},
	}
	for _, c := range cases {
		if got := Check(p, c.clicks, c.moves, c.input); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	long := make([][3]float64, MaxClicks+1)
	if got := Check(p, long, nil, "mouse"); got != click.ReasonCount {
		t.Errorf("too many clicks: %q", got)
	}

	// Single-cell grid (e.g. mirror): Round 1 requires pre-click mouse moves,
	// whereas Round 2+ allows resting cursor (movesBetween=[0]) directly on cell.
	oneCell := Puzzle{Width: 320, Height: 200, Rows: 2, Cols: 4, Answer: []int{2}}
	if got := CheckRound(oneCell, [][3]float64{{900, 200, 50}}, []int{0}, "mouse", 1); got != click.ReasonTeleport {
		t.Errorf("Round-1 1-cell grid resting cursor must reject TELEPORT, got %q", got)
	}
	if got := CheckRound(oneCell, [][3]float64{{900, 200, 50}}, []int{0}, "mouse", 2); got != "" {
		t.Errorf("Round-2 1-cell grid resting cursor rejected: %q", got)
	}
}

func makeGridPath(clicks [][3]float64, curvePx float64, decelerate bool) [][3]float64 {
	var path [][3]float64
	c0 := clicks[0]
	for k := 0; k < 4; k++ {
		u := float64(k) / 4
		path = append(path, [3]float64{c0[0] - 200 + u*150, c0[1] - 30*(1-u), c0[2] + 20*(1-u)})
	}
	for i := 1; i < len(clicks); i++ {
		a, b := clicks[i-1], clicks[i]
		dx, dy := b[1]-a[1], b[2]-a[2]
		d := math.Hypot(dx, dy)
		nx, ny := -dy/d, dx/d
		span := b[0] - a[0] - 65
		if !decelerate {
			span = b[0] - a[0]
		}
		for s := 1; s <= 10; s++ {
			if !decelerate && s == 10 {
				continue
			}
			tau := float64(s) / 10
			t := a[0] + tau*span
			u := tau
			if decelerate {
				u = 1 - math.Pow(1-tau, 2.1)
			} else {
				u = math.Pow(tau, 1.3)
			}
			arc := math.Sin(u*math.Pi) * curvePx
			path = append(path, [3]float64{
				math.Round(t),
				math.Round((a[1]+dx*u+nx*arc)*10) / 10,
				math.Round((a[2]+dy*u+ny*arc)*10) / 10,
			})
		}
	}
	return path
}

func TestFittsSuspicious(t *testing.T) {
	p := Puzzle{Width: 320, Height: 200, Rows: 3, Cols: 3, Answer: []int{0, 2, 6, 8}}
	// Four corner cell selections on a 3×3 grid: cell 0 (53,33) -> cell 2 (266,33) -> cell 6 (53,166) -> cell 8 (266,166).
	humanClicks := [][3]float64{{1400, 53, 33}, {2150, 266, 33}, {3020, 53, 166}, {3790, 266, 166}}
	moves := []int{4, 10, 11, 10}
	if reason := Check(p, humanClicks, moves, "mouse"); reason != "" {
		t.Fatalf("valid grid clicks rejected by Check: %q", reason)
	}

	// Superhuman Fitts grid clicks: D = 213..251 px (threshold ~178..187 ms), gaps 155, 172, 152 ms.
	fastClicks := [][3]float64{{1400, 53, 33}, {1555, 266, 33}, {1727, 53, 166}, {1879, 266, 166}}
	if reason := Check(p, fastClicks, moves, "mouse"); reason != "" {
		t.Fatalf("fast grid clicks should pass Check so FittsSuspicious flags them: %q", reason)
	}

	humanPath := makeGridPath(humanClicks, 10.0, true)
	fastPath := makeGridPath(fastClicks, 8.0, true)
	laserPath := makeGridPath(humanClicks, 0.0, true)
	slowUndecelPath := makeGridPath(humanClicks, 9.5, false)
	ballisticGridClicks := [][3]float64{{1400, 53, 33}, {1625, 266, 33}, {1855, 53, 166}, {2080, 266, 166}}
	fastUndecelPath := makeGridPath(ballisticGridClicks, 9.5, false)
	jumpPath := [][3]float64{
		{1370, 53, 33},
		{2135, 266, 33},
		{3005, 53, 166},
		{3775, 266, 166},
	}

	cases := []struct {
		name   string
		clicks [][3]float64
		path   [][3]float64
		input  string
		want   bool
	}{
		{"human curved decelerating grid selection", humanClicks, humanPath, "mouse", false},
		{"legacy client without path", humanClicks, nil, "mouse", false},
		{"touch grid taps", humanClicks, laserPath, "touch", false},
		{"keyboard input", humanClicks, laserPath, "keyboard", false},
		{"superhuman Fitts grid leaps", fastClicks, fastPath, "mouse", true},
		{"laser straight grid hops", humanClicks, laserPath, "mouse", true},
		{"slow grid hops while checking PromptImage", humanClicks, slowUndecelPath, "mouse", false},
		{"fast unpaused ballistic grid hops without deceleration", ballisticGridClicks, fastUndecelPath, "mouse", true},
		{"teleport jumps straight to grid cell centres", humanClicks, jumpPath, "mouse", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FittsSuspicious(tc.clicks, tc.path, tc.input); got != tc.want {
				t.Errorf("FittsSuspicious() = %v, want %v", got, tc.want)
			}
		})
	}
}
