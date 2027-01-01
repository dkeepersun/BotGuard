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
	// Frames > 1 marks a vertically stacked animated sprite sheet (motion).
	Frames int
	FPS    int
}

const (
	// Slack added to every target radius (image pixels).
	Tolerance = 4.0
	// TouchTolerance is wider: a fingertip covers far more than a cursor,
	// and compact H5 layouts show the image at about 0.6×. Touch answers
	// carry TOUCH_INPUT, so this relaxed path stays visible.
	TouchTolerance = 9.0
	// StrictTouchTolerance tightens touch hit slack under elevated risk or
	// strict/fortress security levels.
	StrictTouchTolerance = 5.0
	MaxClicks            = 8

	minFirstMs       = 400.0
	minFirstOneTapMs = 250.0
	minGapMs         = 150.0
	maxTotalMs       = 60_000.0
	equalGapMs       = 15.0
	equalGapTwoMs    = 5.5
	minMovesMouse    = 2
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
	return CheckWithSlack(targets, clicks, movesBetween, input, false)
}

// CheckWithSlack is Check with optional tightened touch tolerance (+5 px
// instead of +9 px) for medium/high risk and strict/fortress actions.
func CheckWithSlack(targets []Target, clicks [][3]float64, movesBetween []int, input string, strictTouch bool) string {
	return CheckRound(targets, clicks, movesBetween, input, strictTouch, 1)
}

// CheckRound is CheckWithSlack aware of L4 step-up round index: on Round 2+
// 1-Tap challenges, a target may refresh directly underneath the resting cursor,
// so movesBetween[0] >= 0 is permitted.
func CheckRound(targets []Target, clicks [][3]float64, movesBetween []int, input string, strictTouch bool, round int) string {
	if len(targets) == 0 || len(clicks) != len(targets) {
		return ReasonCount
	}
	slack := Tolerance
	if input == "touch" {
		slack = TouchTolerance
		if strictTouch {
			slack = StrictTouchTolerance
		}
	}
	for i, c := range clicks {
		t := targets[i]
		if math.Hypot(c[1]-t.X, c[2]-t.Y) > t.R+slack {
			return ReasonPosition
		}
	}
	return RhythmRound(clicks, movesBetween, input, round)
}

// Rhythm applies the timing and pointer-movement rules to a click sequence
// (any kind answered with clicks): time to read the prompt, gaps between
// clicks, total time, machine-regular gaps and, for a mouse, moves between
// clicks.
func Rhythm(clicks [][3]float64, movesBetween []int, input string) string {
	return RhythmRound(clicks, movesBetween, input, 1)
}

// RhythmRound applies Rhythm for the given challenge round (1-indexed).
func RhythmRound(clicks [][3]float64, movesBetween []int, input string, round int) string {
	if len(clicks) == 0 {
		return ReasonCount
	}
	firstFloor := minFirstMs
	if len(clicks) == 1 {
		firstFloor = minFirstOneTapMs
	}
	if clicks[0][0] < firstFloor {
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
		thresh := equalGapMs
		if len(gaps) == 2 {
			thresh = equalGapTwoMs
		}
		if hi-lo < thresh {
			return ReasonEqualGaps
		}
	}
	if input != "touch" && len(clicks) == 1 {
		minMoves := minMovesMouse
		if round >= 2 {
			minMoves = 0
		}
		if len(movesBetween) < 1 || movesBetween[0] < minMoves {
			return ReasonTeleport
		}
	}
	if input == "mouse" || input == "pen" {
		if len(movesBetween) != len(clicks) {
			return ReasonTeleport
		}
		// On multi-click puzzles the first click may follow a move made before the panel opened.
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
// path samples and touch/keyboard inputs return false.
// It flags synthetic solver patterns:
//
//  1. Superhuman Fitts's Law leaps: across multiple hops with distance D > 80 px
//     and index of difficulty ID = log2(1 + D/20), movement time dt < 45 + 38*ID ms.
//  2. Laser-collinear or un-decelerated synthetic multi-hop paths: every hop
//     with D > 50 px has >= 4 intermediate samples within < 0.35 px perpendicular
//     deviation of a straight line, or across >= 3 clicks every such hop jumps
//     straight to the click coordinates / exhibits zero late-phase deceleration
//     (final 25% of approach faster than or un-decelerated relative to middle 50%).
func FittsSuspicious(clicks [][3]float64, path [][3]float64, input string) bool {
	if (input != "mouse" && input != "pen") || len(path) < 4 || len(clicks) == 0 {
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
	if len(clicks) == 1 {
		return singleClickPathSuspicious(clicks[0], path)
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

	if longHops >= 2 && allCollinear {
		return true
	}
	if len(clicks) >= 3 && longHops >= 2 && allUndecelerated {
		return true
	}
	return false
}

// singleClickPathSuspicious checks the approach trajectory leading into a 1-Tap
// click when enough pre-click samples and a substantial entry span exist.
// Humans clicking large 1-Tap targets often sweep across mid-stride without
// late deceleration or strong curvature on short sample runs; this only flags
// moves faster than a hand can cover the distance, corner fake-wiggle teleports,
// exact metronomic tweens, short runs on a mathematically exact oblique line, or
// ample-sample (>= 8 intervals) extreme machine straightness (< 0.18 px) /
// constant speed (cv < 0.045).
func singleClickPathSuspicious(c0 [3]float64, path [][3]float64) bool {
	var entry [][3]float64
	for _, p := range path {
		if p[0] <= c0[0] {
			if len(entry) == 0 || p[0] >= entry[len(entry)-1][0] {
				entry = append(entry, p)
			}
		}
	}
	lastCut := 0
	for k := 1; k < len(entry); k++ {
		if entry[k][0]-entry[k-1][0] > 55.0 {
			lastCut = k
		}
	}
	if lastCut > 0 {
		entry = entry[lastCut:]
	}
	if len(entry) < 5 {
		return false
	}
	start := entry[0]
	dx, dy := c0[1]-start[1], c0[2]-start[2]
	d := math.Hypot(dx, dy)
	if d <= 65 {
		return false
	}
	dtTotal := c0[0] - start[0]
	// The entry usually starts mid-flight, so the floor sits well below a full
	// Fitts movement time: ~70 ms at 150 px, ~80 ms at 250 px.
	if d > 110 && dtTotal >= 0 && dtTotal < 20+16*math.Log2(1+d/20) {
		return true
	}

	maxPerp := 0.0
	for _, p := range entry[1:] {
		if math.Hypot(p[1]-c0[1], p[2]-c0[2]) < 0.5 {
			continue
		}
		perp := math.Abs(dx*(start[2]-p[2])-(start[1]-p[1])*dy) / d
		maxPerp = math.Max(maxPerp, perp)
	}

	pts := make([][3]float64, 0, len(entry)+1)
	pts = append(pts, entry...)
	if last := pts[len(pts)-1]; last[0] < c0[0] || math.Hypot(last[1]-c0[1], last[2]-c0[2]) > 0.5 {
		pts = append(pts, c0)
	}
	maxStep := 0.0
	totalArc := 0.0
	var speeds []float64
	for k := 1; k < len(pts); k++ {
		step := math.Hypot(pts[k][1]-pts[k-1][1], pts[k][2]-pts[k-1][2])
		maxStep = math.Max(maxStep, step)
		totalArc += step
		dt := pts[k][0] - pts[k-1][0]
		if dt > 0 && step > 0 {
			speeds = append(speeds, step/dt)
		}
	}
	if maxStep > 0.80*math.Max(d, totalArc) {
		return true
	}

	var flightDts, flightSpeeds []float64
	for k := 1; k < len(entry); k++ {
		dt := entry[k][0] - entry[k-1][0]
		step := math.Hypot(entry[k][1]-entry[k-1][1], entry[k][2]-entry[k-1][2])
		if dt > 0 {
			flightDts = append(flightDts, dt)
			if step > 0 {
				flightSpeeds = append(flightSpeeds, step/dt)
			}
		}
	}

	meanCV := func(vs []float64) float64 {
		mean := 0.0
		for _, v := range vs {
			mean += v
		}
		mean /= float64(len(vs))
		if mean <= 0 {
			return 1.0
		}
		sq := 0.0
		for _, v := range vs {
			diff := v - mean
			sq += diff * diff
		}
		return math.Sqrt(sq/float64(len(vs))) / mean
	}
	dtSpread := func(dts []float64) float64 {
		mean := 0.0
		for _, v := range dts {
			mean += v
		}
		mean /= float64(len(dts))
		worst := 0.0
		for _, v := range dts {
			worst = math.Max(worst, math.Abs(v-mean))
		}
		return worst
	}

	if len(flightDts) >= 6 && dtSpread(flightDts) < 0.05 &&
		(maxPerp < 0.18 || (len(flightSpeeds) >= 6 && meanCV(flightSpeeds) < 0.055)) {
		return true
	}
	// Six or seven samples on an exact line: pointer coordinates are pixel-quantized,
	// so a hand-made oblique line strays further than this. Near-horizontal and
	// near-vertical moves can be quantized flat and are left to the longer check.
	if len(entry) >= 6 && maxPerp < 0.12 && math.Min(math.Abs(dx), math.Abs(dy)) > 8 {
		return true
	}
	if len(speeds) >= 8 && (maxPerp < 0.18 || meanCV(speeds) < 0.045) {
		return true
	}
	if len(flightSpeeds) >= 8 && meanCV(flightSpeeds) < 0.045 {
		return true
	}
	return false
}

// hopUndeceleratedOrJump reports whether the pointer path between click a and
// click b (separated by distance d > 50 px) either teleports in a single rapid
// step or executes an unpaused fast ballistic rush (< 260 ms) that accelerates
// into the click without deceleration. Slow hops where a human pauses or looks
// up at PromptImage are never penalized.
func hopUndeceleratedOrJump(a, b [3]float64, d float64, hop [][3]float64) bool {
	pts := make([][3]float64, 0, len(hop)+2)
	pts = append(pts, a)
	pts = append(pts, hop...)
	if last := pts[len(pts)-1]; last[0] < b[0] || math.Hypot(last[1]-b[1], last[2]-b[2]) > 0.5 {
		pts = append(pts, b)
	}

	cum := make([]float64, len(pts))
	maxSampleDt := 0.0
	jumpThresh := math.Max(0.82*d, 75.0)
	firstStep := 0.0
	for k := 1; k < len(pts); k++ {
		step := math.Hypot(pts[k][1]-pts[k-1][1], pts[k][2]-pts[k-1][2])
		dt := pts[k][0] - pts[k-1][0]
		if k == 1 {
			firstStep = step
		}
		if dt > maxSampleDt {
			maxSampleDt = dt
		}
		if dt >= 0 && dt <= 45.0 && step > jumpThresh {
			return true
		}
		cum[k] = cum[k-1] + step
	}
	totalLen := cum[len(cum)-1]
	if totalLen <= 0 {
		return false
	}
	// Pure endpoint fake-hover teleport: zero flight samples across the stage,
	// jumping straight onto b's coordinates with < 3 px local micro-jitter.
	if firstStep > math.Max(0.92*d, 85.0) && totalLen-firstStep < 3.0 {
		return true
	}

	hopDur := b[0] - a[0]
	if hopDur <= 0 || hopDur >= 260.0 || maxSampleDt >= 60.0 {
		return false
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
	return vFinal > 1.08*vMid
}

// TouchFittsSuspicious enforces biomechanical Fitts's Law minimum inter-tap
// times on touch answers under elevated risk: jumping > 110 px across >= 2 hops
// faster than 55 + 42*log2(1 + D/18) ms, or a single > 180 px leap in < 195 ms.
func TouchFittsSuspicious(clicks [][3]float64, input string) bool {
	if input != "touch" || len(clicks) < 2 {
		return false
	}
	for _, c := range clicks {
		if math.IsNaN(c[0]) || math.IsNaN(c[1]) || math.IsNaN(c[2]) ||
			math.IsInf(c[0], 0) || math.IsInf(c[1], 0) || math.IsInf(c[2], 0) {
			return false
		}
	}
	violations := 0
	for i := 1; i < len(clicks); i++ {
		d := math.Hypot(clicks[i][1]-clicks[i-1][1], clicks[i][2]-clicks[i-1][2])
		dt := clicks[i][0] - clicks[i-1][0]
		if len(clicks) == 2 && d > 180 && dt >= 0 && dt < 195 {
			return true
		}
		if d > 110 {
			id := math.Log2(1 + d/18)
			if dt >= 0 && dt < 55+42*id {
				violations++
			}
		}
	}
	return violations >= 2
}

func isQuantizedClockMultiple(v float64) bool {
	for _, q := range [3]float64{1000.0 / 60.0, 1000.0 / 120.0, 100.0} {
		k := math.Round(v / q)
		if k >= 1 && math.Abs(v-k*q) <= 0.35 {
			return true
		}
	}
	return false
}

// DwellSuspicious inspects pointerdown -> pointerup press dwell durations (ms)
// collected by widget 0.7.0+. Older widgets omit dwell_ms (empty slice) and
// return false. Trackpad Tap-to-Click (0..4 ms) and VSync / resistFingerprinting
// frame-quantized presses are allowed; synchronous >= 4-click dispatchEvent bursts
// (all < 1.5 ms) and non-VSync fixed-sleep presses (>= 4 taps within 0.5 ms) are flagged.
func DwellSuspicious(dwellMs []float64) bool {
	if len(dwellMs) == 0 {
		return false
	}
	lo, hi := dwellMs[0], dwellMs[0]
	for _, d := range dwellMs {
		if math.IsNaN(d) || math.IsInf(d, 0) || d < 0.0 || d > 5000.0 {
			return true
		}
		lo = math.Min(lo, d)
		hi = math.Max(hi, d)
	}
	if len(dwellMs) >= 4 && hi < 1.5 {
		return true
	}
	if len(dwellMs) >= 4 && hi >= 8.0 && hi-lo < 0.5 && !isQuantizedClockMultiple(0.5*(lo+hi)) {
		return true
	}
	return false
}

// AgentReasoningPause detects the multimodal GUI Agent signature on click/grid
// challenges: 1.5–15 s of dead pointer silence after opening the challenge
// (waiting for a cloud VLM to return all target coordinates in one response),
// followed immediately by rapid or uniformly paced ballistic multi-click execution.
func AgentReasoningPause(clicks [][3]float64, movesBetween []int, path [][3]float64, firstMoveMs float64, input string) bool {
	if len(clicks) < 2 {
		return false
	}
	for _, c := range clicks {
		if math.IsNaN(c[0]) || math.IsInf(c[0], 0) ||
			math.IsNaN(c[1]) || math.IsInf(c[1], 0) ||
			math.IsNaN(c[2]) || math.IsInf(c[2], 0) {
			return false
		}
	}
	t0 := clicks[0][0]
	if t0 < 1500 || t0 > 15000 {
		return false
	}

	// Touchscreens never emit hover pointermove events before the first tap,
	// so two sequential taps after reading a 2-target prompt carry no pre-tap
	// hover-silence or cadence-uniformity distinction from a human reader.
	if input == "touch" && len(clicks) < 3 {
		return false
	}

	// 1. Verify pre-action dead silence during cloud VLM inference.
	deadSilence := false
	hasFirstMove := !math.IsNaN(firstMoveMs) && !math.IsInf(firstMoveMs, 0) && firstMoveMs > 0
	if input == "touch" {
		deadSilence = true
	} else if hasFirstMove {
		deadSilence = firstMoveMs >= 1400 && t0-firstMoveMs <= 160
	} else if input == "mouse" || input == "pen" {
		noEarlyMoves := len(movesBetween) > 0 && movesBetween[0] <= 1
		noEarlyPath := len(path) > 0 && path[0][0] >= t0-140
		if noEarlyMoves || noEarlyPath {
			deadSilence = true
		}
	}
	if !deadSilence {
		return false
	}

	// 2. Verify post-inference ballistic burst or uniform machine cadence.
	var totalDist float64
	minGap, maxGap := math.Inf(1), 0.0
	for i := 1; i < len(clicks); i++ {
		gap := clicks[i][0] - clicks[i-1][0]
		if gap < 0 {
			return false
		}
		minGap = math.Min(minGap, gap)
		maxGap = math.Max(maxGap, gap)
		totalDist += math.Hypot(clicks[i][1]-clicks[i-1][1], clicks[i][2]-clicks[i-1][2])
	}
	avgDist := totalDist / float64(len(clicks)-1)

	if input == "touch" {
		if len(clicks) == 3 {
			return maxGap-minGap < 10 && maxGap < 260 && avgDist > 75
		}
		return (maxGap-minGap < 25 && maxGap < 450 && avgDist > 55) ||
			(maxGap < 220 && avgDist > 75)
	}

	// Rapid ballistic burst right after 1.5–15 s silence across non-trivial target spans.
	if len(clicks) >= 3 && maxGap < 290 && avgDist > 60 {
		return true
	}
	if len(clicks) == 2 && maxGap < 205 && avgDist > 90 {
		return true
	}
	// Uniformly paced multi-click execution (>= 4 clicks, gap spread < 18 ms).
	if len(clicks) >= 4 && maxGap-minGap < 18 && maxGap < 650 {
		return true
	}
	// Mouse/pen sparse ballistic hops after long silence.
	if (input == "mouse" || input == "pen") && avgDist > 60 && len(movesBetween) == len(clicks) {
		laterMoves := 0
		for i := 1; i < len(movesBetween); i++ {
			laterMoves += movesBetween[i]
		}
		if float64(laterMoves)/float64(len(clicks)-1) <= 3.0 && maxGap < 550 {
			return true
		}
	}
	return false
}
