// Package clock generates analog-clock puzzles: "click the clock showing
// 3:40, then the one showing 8:15". Reading hands is where multimodal models
// fail (ClockBench, 2025: people 89%, the best model 13%), while the
// arithmetic around it is easy for them, so the puzzle asks for reading and
// nothing else (docs/challenge-catalog.md §7.1).
//
// Four or five clocks of varied face styles share the picture. Decoys show
// the times models confuse a target with: hour and minute hands swapped, the
// face mirrored, a few minutes off. Times are whole multiples of five
// minutes, hands are never close to overlapping, and the hour hand is much
// shorter and thicker than the minute hand, so a person reads every clock
// unambiguously.
package clock

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand/v2"

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width  = 320
	Height = 200
	// Targets is the number of clocks to click.
	Targets = 2
	// minHandGap keeps the hands visibly apart, in degrees.
	minHandGap = 24.0
)

// Time is minutes past 12:00, in [0, 720), a multiple of 5.
type Time int

func (t Time) String() string {
	h := int(t) / 60
	if h == 0 {
		h = 12
	}
	return fmt.Sprintf("%d:%02d", h, int(t)%60)
}

// hands returns the hour and minute hand angles in degrees, clockwise from 12.
func (t Time) hands() (hour, minute float64) {
	return float64(t) / 2, float64(int(t)%60) * 6
}

// readable reports whether the hands are far enough apart to tell.
func (t Time) readable() bool {
	h, m := t.hands()
	d := math.Mod(math.Abs(h-m), 360)
	return math.Min(d, 360-d) >= minHandGap
}

// fromHands is the time whose hour hand points at hour° and minute hand at
// minute°, rounded to five minutes; hour picks the hour, minute the minutes.
func fromHands(hour, minute float64) Time {
	h := int(math.Floor(math.Mod(hour+360, 360)/30)) % 12
	m := int(math.Round(math.Mod(minute+360, 360)/30)) * 5 % 60
	return Time(h*60 + m)
}

// swapped reads t with the hands taken for each other.
func (t Time) swapped() Time { h, m := t.hands(); return fromHands(m, h) }

// mirrored is t seen in a mirror (left and right exchanged).
func (t Time) mirrored() Time { h, m := t.hands(); return fromHands(360-h, 360-m) }

// apart is the distance between two times in minutes, around the dial.
func apart(a, b Time) int {
	d := int(a) - int(b)
	if d < 0 {
		d = -d
	}
	return min(d, 720-d)
}

var targetMinuteChoices = [10]int{0, 5, 10, 15, 20, 25, 30, 35, 40, 45}

// decoys proposes swapped-hand and mirrored-face readings that models confuse
// with the targets while staying >= 15 minutes apart for human readers.
func decoys(r *rand.Rand, targets []Time) []Time {
	var out []Time
	for _, t := range targets {
		out = append(out, t.swapped(), t.mirrored())
	}
	r.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

// pickTimes chooses the targets and decoys: targets pick minutes exclusively
// from {0..45} (avoiding :50/:55 hour-hand wrap illusion), and every decoy is
// >= 15 minutes apart from all clocks and never same-minute ±1h (apart == 60)
// from any target.
func pickTimes(r *rand.Rand, n int) ([]Time, bool) {
	var times []Time
	validTarget := func(t Time) bool {
		if !t.readable() {
			return false
		}
		for _, u := range times {
			if apart(t, u) < 30 || apart(t, u) == 60 {
				return false
			}
		}
		return len(times) == 0 || (apart(t.swapped(), times[0]) >= 15 && apart(t.mirrored(), times[0]) >= 15)
	}
	for tries := 0; len(times) < Targets && tries < 400; tries++ {
		h := r.IntN(12)
		m := targetMinuteChoices[r.IntN(len(targetMinuteChoices))]
		t := Time(h*60 + m)
		if validTarget(t) {
			times = append(times, t)
		}
	}
	if len(times) < Targets {
		return nil, false
	}
	validDecoy := func(t Time) bool {
		if !t.readable() {
			return false
		}
		for i, u := range times {
			if apart(t, u) < 15 {
				return false
			}
			if i < Targets && apart(t, u) == 60 {
				return false
			}
		}
		return true
	}
	for _, d := range decoys(r, times[:Targets]) {
		if len(times) < n && validDecoy(d) {
			times = append(times, d)
		}
	}
	for tries := 0; len(times) < n && tries < 300; tries++ {
		if t := Time(r.IntN(144) * 5); validDecoy(t) {
			times = append(times, t)
		}
	}
	return times, len(times) == n
}

// face is one drawn clock.
type face struct {
	x, y, r float64
	t       Time
	style   int
	// rot turns the whole face, hands included; only faces whose 12 is
	// marked are turned, so "up" stays readable.
	rot        float64
	fill, rim  color.RGBA
	hand       color.RGBA
	minuteHand color.RGBA
}

const (
	styleArabic   = iota // all twelve numerals
	styleQuarters        // 12, 3, 6, 9 and ticks
	styleRoman           // XII, III, VI, IX and ticks
	styleTicks           // ticks only, a triangle at 12
	styles
)

// layout places n clocks without overlap.
func layout(r *rand.Rand, n int) ([]face, bool) {
	var placed []click.Target
	var faces []face
	lo, hi := 38.0, 44.0
	if n == 5 {
		lo, hi = 33, 37
	}
	for i := 0; i < n; i++ {
		rad := lo + r.Float64()*(hi-lo)
		found := false
		for try := 0; try < 400; try++ {
			x := rad + 3 + r.Float64()*(Width-2*rad-6)
			y := rad + 3 + r.Float64()*(Height-2*rad-6)
			if !click.Overlaps(placed, x, y, rad, 6) {
				placed = append(placed, click.Target{X: x, Y: y, R: rad})
				faces = append(faces, face{x: x, y: y, r: rad})
				found = true
				break
			}
		}
		if !found {
			return nil, false
		}
	}
	return faces, true
}

// Generate builds a puzzle from r. Production callers seed r from crypto/rand.
func Generate(r *rand.Rand, src imagegen.Source) (click.Puzzle, error) {
	p, _, err := generate(r, src)
	return p, err
}

// generate also returns the faces, for tests; the targets are the first
// Targets of them.
func generate(r *rand.Rand, src imagegen.Source) (click.Puzzle, []face, error) {
	for attempt := 0; attempt < 50; attempt++ {
		n := 4
		if r.IntN(3) == 0 {
			n = 5
		}
		faces, ok := layout(r, n)
		if !ok {
			continue
		}
		times, ok := pickTimes(r, n)
		if !ok {
			continue
		}
		// Targets are the first times; the faces are already in random
		// positions, so assigning in order leaks nothing.
		for i := range faces {
			f := &faces[i]
			f.t = times[i]
			// Only styleArabic (all 12 numerals) and styleQuarters (12/3/6/9)
			// with upright orientation (rot = 0) so humans read hands without
			// mental rotation or tick counting.
			f.style = r.IntN(2)
			f.rot = 0
			f.fill = imagegen.HSV(r.Float64()*360, 0.04+r.Float64()*0.10, 0.95+r.Float64()*0.05)
			f.rim = imagegen.HSV(r.Float64()*360, 0.3+r.Float64()*0.5, 0.25+r.Float64()*0.35)
			f.hand = color.RGBA{22, 26, 34, 255}
			if r.IntN(2) == 0 {
				f.minuteHand = color.RGBA{198, 28, 46, 255} // crimson minute hand
			} else {
				f.minuteHand = color.RGBA{22, 82, 206, 255} // sapphire minute hand
			}
		}

		bg, _ := src.Background(r, Width, Height)
		white := color.RGBA{255, 255, 255, 255}
		for y := 0; y < Height; y++ {
			for x := 0; x < Width; x++ {
				imagegen.Blend(bg, x, y, white, 0.3)
			}
		}
		imagegen.Clutter(r, bg, true)
		// Hairlines stay under the faces, where they cannot pass for a hand.
		imagegen.Hairlines(r, bg)
		fg := imagegen.NewLayer(Width, Height)
		for _, f := range faces {
			drawFace(r, fg, f)
		}
		imagegen.CompositeWarped(r, bg, fg, 1.6)
		imagegen.Perturb(r, bg)
		url, err := imagegen.JPEG(r, bg)
		if err != nil {
			return click.Puzzle{}, nil, err
		}
		var targets []click.Target
		for _, f := range faces[:Targets] {
			targets = append(targets, click.Target{X: f.x, Y: f.y, R: f.r * 0.95})
		}
		t := clockPrompt(r.IntN(4), faces[0].t.String(), faces[1].t.String())
		return click.Puzzle{Image: url, Prompt: t[prompt.ZhCN], Prompts: t, Width: Width, Height: Height, Targets: targets}, faces, nil
	}
	return click.Puzzle{}, nil, fmt.Errorf("clock: no layout after 50 attempts")
}

func clockPrompt(variant int, t0, t1 string) prompt.Text {
	switch variant % 4 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("按序点 %s → %s", t0, t1),
			prompt.ZhTW: fmt.Sprintf("按序點 %s → %s", t0, t1),
			prompt.En:   fmt.Sprintf("Tap in order: %s -> %s", t0, t1),
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("先点 %s 再点 %s", t0, t1),
			prompt.ZhTW: fmt.Sprintf("先點 %s 再點 %s", t0, t1),
			prompt.En:   fmt.Sprintf("First %s, then %s", t0, t1),
		}
	case 3:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("点钟面：%s → %s", t0, t1),
			prompt.ZhTW: fmt.Sprintf("點鐘面：%s → %s", t0, t1),
			prompt.En:   fmt.Sprintf("Select clocks: %s -> %s", t0, t1),
		}
	default:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("依次点 %s → %s", t0, t1),
			prompt.ZhTW: fmt.Sprintf("依次點 %s → %s", t0, t1),
			prompt.En:   fmt.Sprintf("Click %s -> %s", t0, t1),
		}
	}
}

// polar is the point at angle deg (clockwise from 12) and distance d.
func polar(f face, deg, d float64) [2]float64 {
	s, c := math.Sincos((deg + f.rot) * math.Pi / 180)
	return [2]float64{f.x + s*d, f.y - c*d}
}

func drawFace(r *rand.Rand, img *image.RGBA, f face) {
	shadow := color.RGBA{0, 0, 0, 255}
	sr2 := (f.r + 1) * (f.r + 1)
	imagegen.FillShape(img, int(f.x-f.r-4), int(f.y-f.r-4), int(f.x+f.r+6), int(f.y+f.r+6), shadow, 0.18, func(x, y float64) bool {
		dx, dy := x-f.x-1.5, y-f.y-2
		return dx*dx+dy*dy <= sr2
	})
	rimW := 2 + r.Float64()*2.5
	rr2 := f.r * f.r
	imagegen.FillShape(img, int(f.x-f.r-2), int(f.y-f.r-2), int(f.x+f.r+3), int(f.y+f.r+3), f.rim, 1, func(x, y float64) bool {
		dx, dy := x-f.x, y-f.y
		return dx*dx+dy*dy <= rr2
	})
	ir2 := (f.r - rimW) * (f.r - rimW)
	imagegen.FillShape(img, int(f.x-f.r), int(f.y-f.r), int(f.x+f.r+1), int(f.y+f.r+1), f.fill, 0.96, func(x, y float64) bool {
		dx, dy := x-f.x, y-f.y
		return dx*dx+dy*dy <= ir2
	})
	ink := f.hand
	inner := f.r - rimW
	// Always draw all 12 hour ticks on every dial so every 5-minute position has
	// an explicit geometric reference.
	for i := 0; i < 12; i++ {
		deg := float64(i) * 30
		long, w := 0.09, 1.0
		if i%3 == 0 {
			long, w = 0.13, 1.45
		}
		imagegen.Stroke(img, imagegen.Polyline(polar(f, deg, inner*(0.96-long)), polar(f, deg, inner*0.96)), w, ink, 0.92)
	}
	switch f.style {
	case styleArabic:
		for h := 1; h <= 12; h++ {
			drawText(img, f, float64(h)*30, inner*0.66, fmt.Sprint(h), inner*0.20, ink)
		}
	case styleQuarters:
		for _, h := range []int{12, 3, 6, 9} {
			drawText(img, f, float64(h)*30, inner*0.62, fmt.Sprint(h), inner*0.23, ink)
		}
	case styleRoman:
		for _, h := range []struct {
			n int
			s string
		}{{12, "XII"}, {3, "III"}, {6, "VI"}, {9, "IX"}} {
			drawText(img, f, float64(h.n)*30, inner*0.62, h.s, inner*0.21, ink)
		}
	case styleTicks:
		a, b, c := polar(f, 0, inner*0.93), polar(f, -6, inner*0.7), polar(f, 6, inner*0.7)
		imagegen.FillShape(img, int(f.x-f.r), int(f.y-f.r), int(f.x+f.r), int(f.y), ink, 0.95, func(x, y float64) bool {
			return imagegen.InTriangle(x, y, [3][2]float64{a, b, c})
		})
	}
	hour, minute := f.t.hands()
	minInk := f.minuteHand
	if minInk.A == 0 {
		minInk = color.RGBA{198, 28, 46, 255}
	}
	hourLine := imagegen.Polyline([2]float64{f.x, f.y}, polar(f, hour, inner*0.48))
	minLine := imagegen.Polyline([2]float64{f.x, f.y}, polar(f, minute, inner*0.84))
	hourW := max(2.2, inner*0.075)
	minW := max(1.25, inner*0.038)
	// Light dial-colored halo stroke prevents hands from blurring into numerals,
	// paired with high-contrast charcoal thick hour hand + crimson/sapphire slender minute hand.
	imagegen.Stroke(img, minLine, minW+1.5, f.fill, 0.92)
	imagegen.Stroke(img, minLine, minW, minInk, 1)
	imagegen.Stroke(img, hourLine, hourW+1.6, f.fill, 0.92)
	imagegen.Stroke(img, hourLine, hourW, ink, 1)
	imagegen.FillShape(img, int(f.x-4), int(f.y-4), int(f.x+5), int(f.y+5), ink, 1, func(x, y float64) bool {
		return math.Hypot(x-f.x, y-f.y) <= 2.6
	})
}

// drawText strokes s centred at angle deg, distance d from the centre; the
// glyphs stay upright relative to the face.
func drawText(img *image.RGBA, f face, deg, d float64, s string, size float64, c color.RGBA) {
	centre := polar(f, deg, d)
	w := 0.0
	for _, ch := range s {
		w += glyphs[ch].width + 0.25
	}
	w -= 0.25
	sin, cos := math.Sincos(f.rot * math.Pi / 180)
	x := -w / 2
	for _, ch := range s {
		g := glyphs[ch]
		for _, line := range g.strokes {
			pts := make([][2]float64, len(line))
			for i, p := range line {
				// Glyph space: unit height, y down; centred, then turned with the face.
				u, v := (x+p[0])*size, (p[1]-0.5)*size
				pts[i] = [2]float64{centre[0] + u*cos - v*sin, centre[1] + u*sin + v*cos}
			}
			imagegen.Stroke(img, imagegen.Polyline(pts...), max(0.65, size*0.085), c, 0.95)
		}
		x += g.width + 0.25
	}
}

type glyph struct {
	width   float64
	strokes [][][2]float64
}

// glyphs is a tiny stroke font for clock numerals, in a box one unit high.
var glyphs = map[rune]glyph{
	'0': {0.6, [][][2]float64{{{0.3, 0}, {0.55, 0.12}, {0.6, 0.5}, {0.55, 0.88}, {0.3, 1}, {0.05, 0.88}, {0, 0.5}, {0.05, 0.12}, {0.3, 0}}}},
	'1': {0.4, [][][2]float64{{{0.05, 0.22}, {0.32, 0}, {0.32, 1}}}},
	'2': {0.6, [][][2]float64{{{0.02, 0.2}, {0.18, 0.03}, {0.42, 0.01}, {0.58, 0.18}, {0.56, 0.38}, {0, 1}, {0.6, 1}}}},
	'3': {0.6, [][][2]float64{{{0.02, 0.08}, {0.25, 0}, {0.5, 0.06}, {0.56, 0.26}, {0.3, 0.46}, {0.56, 0.6}, {0.58, 0.84}, {0.36, 1}, {0.12, 0.98}, {0, 0.88}}}},
	'4': {0.62, [][][2]float64{{{0.46, 1}, {0.46, 0}, {0, 0.7}, {0.62, 0.7}}}},
	'5': {0.6, [][][2]float64{{{0.56, 0}, {0.08, 0}, {0.03, 0.45}, {0.3, 0.38}, {0.55, 0.5}, {0.6, 0.75}, {0.45, 0.96}, {0.2, 1}, {0, 0.9}}}},
	'6': {0.6, [][][2]float64{{{0.52, 0.04}, {0.3, 0}, {0.08, 0.2}, {0, 0.6}, {0.08, 0.92}, {0.3, 1}, {0.52, 0.92}, {0.6, 0.7}, {0.5, 0.5}, {0.28, 0.44}, {0.06, 0.55}}}},
	'7': {0.6, [][][2]float64{{{0, 0}, {0.6, 0}, {0.22, 1}}}},
	'8': {0.6, [][][2]float64{{{0.3, 0.46}, {0.08, 0.36}, {0.06, 0.12}, {0.3, 0}, {0.54, 0.12}, {0.52, 0.36}, {0.3, 0.46}, {0.04, 0.6}, {0.02, 0.86}, {0.3, 1}, {0.58, 0.86}, {0.56, 0.6}, {0.3, 0.46}}}},
	'9': {0.6, [][][2]float64{{{0.54, 0.45}, {0.32, 0.56}, {0.08, 0.48}, {0, 0.26}, {0.12, 0.04}, {0.32, 0}, {0.52, 0.08}, {0.6, 0.4}, {0.52, 0.8}, {0.3, 1}, {0.08, 0.96}}}},
	'I': {0.12, [][][2]float64{{{0.06, 0}, {0.06, 1}}}},
	'V': {0.5, [][][2]float64{{{0, 0}, {0.25, 1}, {0.5, 0}}}},
	'X': {0.5, [][][2]float64{{{0, 0}, {0.5, 1}}, {{0.5, 0}, {0, 1}}}},
}
