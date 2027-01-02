package slider

import "math"

// Point is one trajectory sample: milliseconds since pointer down, and the
// piece position in puzzle pixels (x) plus vertical pointer offset (y).
type Point struct {
	T, X, Y float64
}

const MaxPoints = 400

// Rejection reasons, logged server-side only. The browser always sees the
// single ANSWER_INVALID code so it cannot learn which check failed.
const (
	ReasonPosition         = "POSITION"
	ReasonTooFewPoints     = "TOO_FEW_POINTS"
	ReasonDuration         = "DURATION"
	ReasonTimeOrder        = "TIME_ORDER"
	ReasonStart            = "START"
	ReasonEndMismatch      = "END_MISMATCH"
	ReasonTeleport         = "TELEPORT"
	ReasonEqualIntervals   = "EQUAL_INTERVALS"
	ReasonConstantVelocity = "CONSTANT_VELOCITY"
	ReasonStraightLine     = "STRAIGHT_LINE"
)

// Check returns "" when the answer is accepted, otherwise the first failing
// reason. input is the pointer type: mouse, touch, pen or keyboard.
func Check(answerX, submittedX, tolerance float64, points []Point, input string) string {
	if math.Abs(submittedX-answerX) > tolerance {
		return ReasonPosition
	}
	minPoints, minMs := 8, 300.0
	if input == "keyboard" {
		minPoints = 2
	}
	if len(points) < minPoints || len(points) > MaxPoints {
		return ReasonTooFewPoints
	}
	first, last := points[0], points[len(points)-1]
	if d := last.T - first.T; d < minMs || d > 30_000 {
		return ReasonDuration
	}
	for i := 1; i < len(points); i++ {
		if points[i].T < points[i-1].T {
			return ReasonTimeOrder
		}
	}
	if first.X < -2 || first.X > 6 {
		return ReasonStart
	}
	if math.Abs(last.X-submittedX) > 3 {
		return ReasonEndMismatch
	}
	if input == "keyboard" {
		// Arrow keys move in fixed steps at the key-repeat rate: none of the
		// pointer heuristics below apply.
		return ""
	}

	total := math.Abs(last.X - first.X)
	minX, maxX := first.X, first.X
	for _, p := range points[1:] {
		minX = math.Min(minX, p.X)
		maxX = math.Max(maxX, p.X)
	}
	span := maxX - minX
	// A brisk first step can cover more than half of a short drag, but never nearly
	// all of it: allow up to 65% of the span, capped at 30 px, before the 50% rule.
	maxStep := max(span*0.5, min(span*0.65, 30.0))
	var dts, speeds []float64
	maxY := 0.0
	for i := 1; i < len(points); i++ {
		dx := math.Abs(points[i].X - points[i-1].X)
		dt := points[i].T - points[i-1].T
		if span > 20 && dx > maxStep {
			return ReasonTeleport
		}
		dts = append(dts, dt)
		if dt > 0 && dx > 0 {
			speeds = append(speeds, dx/dt)
		}
		maxY = math.Max(maxY, math.Abs(points[i].Y-first.Y))
	}
	if len(dts) >= 8 && spread(dts) < 0.05 {
		return ReasonEqualIntervals
	}
	// Humans accelerate, decelerate and correct; a scripted linear move does not.
	if len(speeds) >= 8 && cv(speeds) < 0.08 {
		return ReasonConstantVelocity
	}
	if input == "mouse" && total > 60 && maxY < 0.5 {
		return ReasonStraightLine
	}
	return ""
}

// spread is the max deviation of values from their mean, in the same unit.
func spread(v []float64) float64 {
	mean := 0.0
	for _, x := range v {
		mean += x
	}
	mean /= float64(len(v))
	worst := 0.0
	for _, x := range v {
		worst = math.Max(worst, math.Abs(x-mean))
	}
	return worst
}

// cv is the coefficient of variation (stddev / mean).
func cv(v []float64) float64 {
	mean := 0.0
	for _, x := range v {
		mean += x
	}
	mean /= float64(len(v))
	if mean == 0 {
		return 0
	}
	ss := 0.0
	for _, x := range v {
		ss += (x - mean) * (x - mean)
	}
	return math.Sqrt(ss/float64(len(v))) / mean
}

// Smooth reports a long drag whose steps or velocity curve grow and shrink too
// evenly. Between pointer samples a hand moves by uneven amounts (it corrects,
// the sensor rounds, frames arrive late, and it decelerates asymmetrically
// with micro-corrections in the final 20% of travel to align the piece). A
// synthetic easing curve (cubic-bezier, ease-in-out, ghost-cursor) has either
// tiny step differences or, when timing dt is jittered, an analytic unimodal
// velocity profile with smooth second differences and near-zero excess speed
// variation. It only adds risk (risk.ReasonTrajectorySmooth): the drag already
// passed Check.
func Smooth(points []Point) bool {
	if len(points) < 16 {
		return false
	}
	dxTotal := points[len(points)-1].X - points[0].X
	dyTotal := points[len(points)-1].Y - points[0].Y
	chord := math.Hypot(dxTotal, dyTotal)
	ux, uy := 1.0, 0.0
	if chord > 0 {
		ux, uy = dxTotal/chord, dyTotal/chord
	}
	var steps, dts, speeds, proj []float64
	var sum, totalTime float64
	for i := 1; i < len(points); i++ {
		dt := points[i].T - points[i-1].T
		if dt <= 0 {
			continue
		}
		dx, dy := points[i].X-points[i-1].X, points[i].Y-points[i-1].Y
		d := math.Hypot(dx, dy)
		steps = append(steps, d)
		dts = append(dts, dt)
		speeds = append(speeds, d/dt)
		proj = append(proj, dx*ux+dy*uy)
		sum += d
		totalTime += dt
	}
	if len(steps) < 15 || sum == 0 || totalTime <= 0 {
		return false
	}
	reversals := 0
	for _, p := range proj {
		if p < -0.35 {
			reversals++
		}
	}
	var lateTime float64
	lateSamples := 0
	cum := 0.0
	for i, d := range steps {
		if cum >= 0.80*sum {
			lateTime += dts[i]
			lateSamples++
		}
		cum += d
	}
	lateTimeShare := lateTime / totalTime
	lateSampleShare := float64(lateSamples) / float64(len(steps))

	mean := sum / float64(len(steps))
	var change, d2Step float64
	stepTurns := 0
	prevStepDiff := 0.0
	for i, d := range steps {
		if i > 0 {
			diff := d - steps[i-1]
			change += math.Abs(diff)
			if math.Abs(diff) > 1e-6 {
				if prevStepDiff != 0 && (diff > 0) != (prevStepDiff > 0) {
					stepTurns++
				}
				prevStepDiff = diff
			}
		}
		if i >= 2 {
			d2Step += math.Abs(d - 2*steps[i-1] + steps[i-2])
		}
	}
	if change/float64(len(steps)-1)/mean < 0.15 && !(reversals >= 1 && lateTimeShare >= 0.35) {
		return true
	}

	// Extended kinematics for drags with >= 18 points and total distance > 60 px:
	// catches parametric easing curves (ghost-cursor, cubic-bezier, sinusoidal /
	// quadratic ease-in-out) even when sample timing dt is randomly jittered.
	if len(points) < 18 || len(steps) < 17 || sum <= 60 {
		return false
	}
	hasLateAlignment := reversals >= 1 || lateTimeShare >= 0.36 || lateSampleShare >= 0.36

	d2StepNorm := d2Step / float64(len(steps)-2) / mean
	stepTurnRate := float64(stepTurns) / float64(len(steps)-1)
	if !hasLateAlignment && d2StepNorm < 0.08 && stepTurnRate <= 0.20 {
		return true
	}

	var vSum, vChange, d2Vel, vMax float64
	velTurns := 0
	prevVelDiff := 0.0
	for i, v := range speeds {
		vSum += v
		vMax = max(vMax, v)
		if i > 0 {
			dv := v - speeds[i-1]
			vChange += math.Abs(dv)
			if math.Abs(dv) > 1e-6 {
				if prevVelDiff != 0 && (dv > 0) != (prevVelDiff > 0) {
					velTurns++
				}
				prevVelDiff = dv
			}
		}
		if i >= 2 {
			d2Vel += math.Abs(v - 2*speeds[i-1] + speeds[i-2])
		}
	}
	vMean := vSum / float64(len(speeds))
	if vMean <= 0 {
		return false
	}
	d2VelNorm := d2Vel / float64(len(speeds)-2) / vMean
	velTurnRate := float64(velTurns) / float64(len(speeds)-1)
	unimodalMinTV := (vMax - speeds[0]) + (vMax - speeds[len(speeds)-1])
	vExcess := math.Max(0, vChange-unimodalMinTV) / float64(len(speeds)-1) / vMean

	// Analytic unimodal velocity curve without corrective reversals (both symmetric
	// and asymmetric CSS cubic-bezier / ghost-cursor curves with timing jitter).
	if reversals == 0 && velTurnRate <= 0.18 && vExcess < 0.035 && d2VelNorm < 0.16 {
		return true
	}
	if hasLateAlignment {
		return false
	}

	half := len(speeds) / 2
	var symDiff float64
	for i := 0; i < half; i++ {
		symDiff += math.Abs(speeds[i] - speeds[len(speeds)-1-i])
	}
	symNorm := symDiff / float64(half) / vMean

	return (velTurnRate <= 0.22 && d2VelNorm < 0.14) ||
		(vExcess < 0.045 && d2VelNorm < 0.18) ||
		(symNorm < 0.16 && velTurnRate <= 0.28 && vExcess < 0.08)
}

// AgentReasoningPause detects the multimodal GUI Agent signature on drag/swap
// challenges: >= 1.5 s of pre-action pointer silence after challenge display,
// followed by a fast one-shot ballistic drag (< 480 ms) with zero reversals and
// no late visual alignment slowdown.
func AgentReasoningPause(points []Point, firstMoveMs float64, input string) bool {
	if input == "keyboard" || input == "touch" || len(points) < 8 || math.IsNaN(firstMoveMs) || math.IsInf(firstMoveMs, 0) {
		return false
	}
	if firstMoveMs < 1500 || firstMoveMs > 15000 {
		return false
	}
	dur := points[len(points)-1].T - points[0].T
	if dur <= 0 || dur >= 480 {
		return false
	}
	dxTotal := points[len(points)-1].X - points[0].X
	dyTotal := points[len(points)-1].Y - points[0].Y
	chord := math.Hypot(dxTotal, dyTotal)
	if chord <= 60 {
		return false
	}
	ux, uy := dxTotal/chord, dyTotal/chord
	var steps, dts []float64
	var sum float64
	for i := 1; i < len(points); i++ {
		dt := points[i].T - points[i-1].T
		if dt <= 0 {
			continue
		}
		dx, dy := points[i].X-points[i-1].X, points[i].Y-points[i-1].Y
		if dx*ux+dy*uy < -0.35 {
			return false
		}
		d := math.Hypot(dx, dy)
		steps = append(steps, d)
		dts = append(dts, dt)
		sum += d
	}
	if sum <= 0 {
		return false
	}
	var lateTime, cum float64
	for i, d := range steps {
		if cum >= 0.80*sum {
			lateTime += dts[i]
		}
		cum += d
	}
	return lateTime/dur < 0.22
}
