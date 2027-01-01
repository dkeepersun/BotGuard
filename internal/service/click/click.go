// Package click defines click-in-order challenges and checks answers.
//
// A puzzle is an image plus a prompt naming 3–4 targets; the user clicks them
// in order. Research on multimodal LLM solvers (COGNITION, 2025) found
// ordered clicking and counting among the hardest task types, because models
// recognise objects well but localise and count poorly. That raises cost for
// general AI agents; it does not stop solvers trained for a specific style,
// so answers also have to look like a hand made them.
package click

import (
	"math"

	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

// Target is a circle in image pixels. The puzzle's answer is the ordered list
// of targets; it never reaches the browser except sealed in the challenge.
type Target struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	R float64 `json:"r"`
}

// Puzzle is one generated challenge.
type Puzzle struct {
	Image  string // data URL
	Prompt string // in Simplified Chinese; Prompts has every language
	// Prompts is the prompt in each language of package prompt.
	Prompts prompt.Text
	// PromptImage, when set, shows the targets as pictures (icon kinds).
	PromptImage string
	Width       int
	Height      int
	Targets     []Target
}

const (
	// Slack added to every target radius (image pixels).
	Tolerance = 4.0
	// TouchTolerance is wider: a fingertip covers far more than a cursor,
	// and compact H5 layouts show the image at about 0.6×. Touch answers
	// carry TOUCH_INPUT, so this relaxed path stays visible.
	TouchTolerance = 9.0
	MaxClicks      = 8

	minFirstMs    = 400.0
	minGapMs      = 150.0
	maxTotalMs    = 60_000.0
	equalGapMs    = 15.0
	minMovesMouse = 2
)

// Rejection reasons, logged server-side only; the browser always sees
// ANSWER_INVALID.
const (
	ReasonCount     = "COUNT"
	ReasonPosition  = "POSITION"
	ReasonTooSoon   = "TOO_SOON"
	ReasonTooFast   = "TOO_FAST"
	ReasonTooSlow   = "TOO_SLOW"
	ReasonTimeOrder = "TIME_ORDER"
	ReasonEqualGaps = "EQUAL_GAPS"
	ReasonTeleport  = "TELEPORT"
)

// Check validates clicks ([ms since the panel appeared, x, y]) against the
// ordered targets. movesBetween[i] is the pointer moves seen before click i.
// input is the pointer type; touch has no hover moves, so it skips that rule.
func Check(targets []Target, clicks [][3]float64, movesBetween []int, input string) string {
	if len(targets) == 0 || len(clicks) != len(targets) {
		return ReasonCount
	}
	slack := Tolerance
	if input == "touch" {
		slack = TouchTolerance
	}
	for i, c := range clicks {
		t := targets[i]
		if math.Hypot(c[1]-t.X, c[2]-t.Y) > t.R+slack {
			return ReasonPosition
		}
	}
	return Rhythm(clicks, movesBetween, input)
}

// Rhythm applies the timing and pointer-movement rules to a click sequence
// (any kind answered with clicks): time to read the prompt, gaps between
// clicks, total time, machine-regular gaps and, for a mouse, moves between
// clicks.
func Rhythm(clicks [][3]float64, movesBetween []int, input string) string {
	if len(clicks) == 0 {
		return ReasonCount
	}
	if clicks[0][0] < minFirstMs {
		return ReasonTooSoon
	}
	var gaps []float64
	for i := 1; i < len(clicks); i++ {
		gap := clicks[i][0] - clicks[i-1][0]
		if gap < 0 {
			return ReasonTimeOrder
		}
		if gap < minGapMs {
			return ReasonTooFast
		}
		gaps = append(gaps, gap)
	}
	if clicks[len(clicks)-1][0] > maxTotalMs {
		return ReasonTooSlow
	}
	if len(gaps) >= 2 {
		lo, hi := gaps[0], gaps[0]
		for _, g := range gaps {
			lo, hi = math.Min(lo, g), math.Max(hi, g)
		}
		if hi-lo < equalGapMs {
			return ReasonEqualGaps
		}
	}
	if input == "mouse" || input == "pen" {
		if len(movesBetween) != len(clicks) {
			return ReasonTeleport
		}
		// The first click may follow a move made before the panel opened.
		for i := 1; i < len(movesBetween); i++ {
			if movesBetween[i] < minMovesMouse {
				return ReasonTeleport
			}
		}
	}
	return ""
}

// Overlaps reports whether a circle at (x, y, r) intersects any placed one
// with the given gap in between.
func Overlaps(placed []Target, x, y, r, gap float64) bool {
	for _, p := range placed {
		if math.Hypot(p.X-x, p.Y-y) < p.R+r+gap {
			return true
		}
	}
	return false
}

// FittsSuspicious analyses downsampled pointer path telemetry ([ms, x, y])
// alongside clicks ([ms, x, y]) for mouse/pen answers. Older widgets without
// path samples, touch/keyboard inputs, and single-click answers return false.
// It flags two synthetic solver patterns:
//
//  1. Superhuman Fitts's Law leaps: across multiple hops with distance D > 80 px
//     and index of difficulty ID = log2(1 + D/20), movement time dt < 45 + 38*ID ms.
//  2. Laser-collinear or un-decelerated synthetic multi-hop paths: every hop
//     with D > 50 px has >= 4 intermediate samples within < 0.35 px perpendicular
//     deviation of a straight line, or across >= 3 clicks every such hop jumps
//     straight to the click coordinates / exhibits zero late-phase deceleration
//     (final 25% of approach faster than or un-decelerated relative to middle 50%).
func FittsSuspicious(clicks [][3]float64, path [][3]float64, input string) bool {
	if (input != "mouse" && input != "pen") || len(path) < 4 || len(clicks) < 2 {
		return false
	}
	for _, c := range clicks {
		if math.IsNaN(c[0]) || math.IsNaN(c[1]) || math.IsNaN(c[2]) ||
			math.IsInf(c[0], 0) || math.IsInf(c[1], 0) || math.IsInf(c[2], 0) {
			return false
		}
	}
	for _, p := range path {
		if math.IsNaN(p[0]) || math.IsNaN(p[1]) || math.IsNaN(p[2]) ||
			math.IsInf(p[0], 0) || math.IsInf(p[1], 0) || math.IsInf(p[2], 0) {
			return false
		}
	}

	// 1. Superhuman Fitts's Law violation across multiple hops.
	fittsViolations := 0
	for i := 1; i < len(clicks); i++ {
		d := math.Hypot(clicks[i][1]-clicks[i-1][1], clicks[i][2]-clicks[i-1][2])
		dt := clicks[i][0] - clicks[i-1][0]
		if d > 80 {
			id := math.Log2(1 + d/20)
			if dt >= 0 && dt < 45+38*id {
				fittsViolations++
			}
		}
	}
	if fittsViolations >= 2 {
		return true
	}

	// 2. Laser-collinear multi-segment path and zero-deceleration / jump-to-click analysis.
	longHops := 0
	allCollinear := true
	allUndecelerated := true

	for i := 1; i < len(clicks); i++ {
		a, b := clicks[i-1], clicks[i]
		dx, dy := b[1]-a[1], b[2]-a[2]
		d := math.Hypot(dx, dy)
		if d <= 50 {
			continue
		}
		longHops++

		// Collect intermediate samples (strictly between click timestamps) and
		// hop samples in (a.t, b.t] for approach velocity / jump analysis.
		var mid, hop [][3]float64
		for _, p := range path {
			if p[0] > a[0] && p[0] < b[0] {
				mid = append(mid, p)
			}
			if p[0] > a[0] && p[0] <= b[0] {
				if len(hop) == 0 || p[0] >= hop[len(hop)-1][0] {
					hop = append(hop, p)
				}
			}
		}

		// Laser-collinear check: >= 4 intermediate samples with max perpendicular deviation < 0.35 px.
		if len(mid) < 4 {
			allCollinear = false
		} else {
			maxPerp := 0.0
			for _, p := range mid {
				perp := math.Abs(dx*(a[2]-p[2])-(a[1]-p[1])*dy) / d
				maxPerp = math.Max(maxPerp, perp)
			}
			if maxPerp >= 0.35 {
				allCollinear = false
			}
		}

		// Un-decelerated / jump-to-click check on this hop.
		if len(hop) == 0 {
			// Path telemetry ended earlier (e.g. hit sample cap); do not penalize.
			allUndecelerated = false
			continue
		}
		if !hopUndeceleratedOrJump(a, b, d, hop) {
			allUndecelerated = false
		}
	}

	if longHops > 0 && allCollinear {
		return true
	}
	if len(clicks) >= 3 && longHops >= 2 && allUndecelerated {
		return true
	}
	return false
}

// hopUndeceleratedOrJump reports whether the pointer path between click a and
// click b (separated by distance d > 50 px) either teleports directly to the
// click coordinates or fails to decelerate in the final 25% of approach
// compared with the middle 50%.
func hopUndeceleratedOrJump(a, b [3]float64, d float64, hop [][3]float64) bool {
	pts := make([][3]float64, 0, len(hop)+2)
	pts = append(pts, a)
	pts = append(pts, hop...)
	if last := pts[len(pts)-1]; last[0] < b[0] || math.Hypot(last[1]-b[1], last[2]-b[2]) > 0.5 {
		pts = append(pts, b)
	}

	cum := make([]float64, len(pts))
	maxStep := 0.0
	for k := 1; k < len(pts); k++ {
		step := math.Hypot(pts[k][1]-pts[k-1][1], pts[k][2]-pts[k-1][2])
		cum[k] = cum[k-1] + step
		maxStep = math.Max(maxStep, step)
	}
	totalLen := cum[len(cum)-1]
	if totalLen <= 0 {
		return false
	}
	// Direct jump across > 75% of the hop distance in a single interval.
	if maxStep > 0.75*d {
		return true
	}

	tAt := func(targetS float64) float64 {
		for k := 1; k < len(pts); k++ {
			if cum[k] >= targetS && cum[k] > cum[k-1] {
				alpha := (targetS - cum[k-1]) / (cum[k] - cum[k-1])
				return pts[k-1][0] + alpha*(pts[k][0]-pts[k-1][0])
			}
		}
		return pts[len(pts)-1][0]
	}

	t25 := tAt(0.25 * totalLen)
	t75 := tAt(0.75 * totalLen)
	tEnd := b[0]
	dtMid := t75 - t25
	dtFinal := tEnd - t75
	if dtMid <= 0 || dtFinal <= 0 {
		return dtFinal <= 0 && dtMid > 0
	}
	vMid := (0.50 * totalLen) / dtMid
	vFinal := (0.25 * totalLen) / dtFinal
	return vFinal > vMid || vFinal >= 0.96*vMid
}
