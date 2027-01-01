package slider

import (
	"bytes"
	"encoding/base64"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen/photos"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
)

func seeded(n uint64) *rand.Rand {
	var seed [32]byte
	seed[0] = byte(n)
	return rand.New(rand.NewChaCha8(seed))
}

func decode(t *testing.T, url, prefix string) []byte {
	t.Helper()
	if !strings.HasPrefix(url, prefix) {
		t.Fatalf("data url prefix: %.30s", url)
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(url, prefix))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGenerate(t *testing.T) {
	a, err := Generate(seeded(1), imagegen.Source{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Generate(seeded(1), imagegen.Source{})
	if a != b {
		t.Fatal("same seed must give the same puzzle")
	}
	for i := uint64(0); i < 50; i++ {
		p, err := Generate(seeded(i), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.X < minX || p.X >= maxX || p.Y < 4 || p.Y > Height-PieceSize-4 {
			t.Fatalf("seed %d: answer out of range %d,%d", i, p.X, p.Y)
		}
		bg, err := jpeg.Decode(bytes.NewReader(decode(t, p.Background, "data:image/jpeg;base64,")))
		if err != nil || bg.Bounds().Dx() != Width || bg.Bounds().Dy() != Height {
			t.Fatalf("background: %v", err)
		}
		pc, err := png.Decode(bytes.NewReader(decode(t, p.Piece, "data:image/png;base64,")))
		if err != nil || pc.Bounds().Dx() != PieceSize {
			t.Fatalf("piece: %v", err)
		}
	}
	if dir := os.Getenv("SLIDER_SAMPLE_DIR"); dir != "" {
		p1, _ := Generate(seeded(7), imagegen.Source{})
		_ = os.WriteFile(dir+"/slider_proc_bg.jpg", decode(t, p1.Background, "data:image/jpeg;base64,"), 0o644)
		_ = os.WriteFile(dir+"/slider_proc_piece.png", decode(t, p1.Piece, "data:image/png;base64,"), 0o644)
		p2, _ := Generate(seeded(12), imagegen.Source{Photos: photos.Library(), Share: 1})
		_ = os.WriteFile(dir+"/slider_photo_bg.jpg", decode(t, p2.Background, "data:image/jpeg;base64,"), 0o644)
		_ = os.WriteFile(dir+"/slider_photo_piece.png", decode(t, p2.Piece, "data:image/png;base64,"), 0o644)
	}
}

func TestShapesAreJigsaws(t *testing.T) {
	for i := uint64(0); i < 20; i++ {
		m := newMask(randomShape(seeded(i)))
		n := 0
		for y := range m.inside {
			for x := range m.inside[y] {
				if m.inside[y][x] {
					n++
				}
			}
		}
		// Between a bare square minus knobs and a square plus four knobs.
		if n < square*square-4*160 || n > square*square+4*160 {
			t.Fatalf("seed %d: area %d", i, n)
		}
	}
}

func BenchmarkGenerate(b *testing.B) {
	r := seeded(9)
	for b.Loop() {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			b.Fatal(err)
		}
	}
}

// humanDrag approximates a recorded mouse drag: ease-in-out progress, frame
// timing with jitter, small vertical wobble and a final overshoot correction.
func humanDrag(target float64) []Point {
	r := seeded(42)
	var pts []Point
	t := 0.0
	for i := 0; i <= 40; i++ {
		p := float64(i) / 40
		ease := p * p * (3 - 2*p)
		x := ease * (target + 4)
		pts = append(pts, Point{T: t, X: x, Y: math.Sin(p*3)*2 + r.Float64()})
		t += 14 + r.Float64()*6
	}
	pts = append(pts, Point{T: t + 80, X: target + 1, Y: 1.5}, Point{T: t + 140, X: target, Y: 1.2})
	return pts
}

func linear(target float64, n int, dt float64) []Point {
	var pts []Point
	for i := 0; i <= n; i++ {
		pts = append(pts, Point{T: float64(i) * dt, X: target * float64(i) / float64(n), Y: 0})
	}
	return pts
}

func TestCheck(t *testing.T) {
	const ans = 180.0
	cases := map[string]struct {
		x     float64
		pts   []Point
		input string
		want  string
	}{
		"human":            {ans + 2, humanDrag(ans + 2), "mouse", ""},
		"wrong position":   {ans + 9, humanDrag(ans + 9), "mouse", ReasonPosition},
		"linear script":    {ans, linear(ans, 30, 16), "mouse", ReasonEqualIntervals},
		"too fast":         {ans, linear(ans, 10, 5), "mouse", ReasonDuration},
		"teleport":         {ans, append(humanDrag(40)[:20], Point{T: 900, X: ans, Y: 1}), "mouse", ReasonTeleport},
		"few points":       {ans, []Point{{0, 0, 0}, {500, ans, 1}}, "mouse", ReasonTooFewPoints},
		"end mismatch":     {ans, humanDrag(ans - 30), "mouse", ReasonEndMismatch},
		"keyboard steps":   {ans, linear(ans, 45, 33), "keyboard", ""},
		"keyboard instant": {ans, []Point{{0, 0, 0}, {10, ans, 0}}, "keyboard", ReasonDuration},
	}
	for name, c := range cases {
		if got := Check(ans, c.x, 4, c.pts, c.input); got != c.want {
			t.Errorf("%s: got %q want %q", name, got, c.want)
		}
	}

	// Jittered timing but constant speed: still not human.
	r := seeded(7)
	var pts []Point
	tm := 0.0
	for i := 0; i <= 30; i++ {
		pts = append(pts, Point{T: tm, X: float64(i) * 6, Y: r.Float64() * 2})
		tm += 16
		if i%2 == 0 {
			tm += 0.5
		}
	}
	for i := range pts {
		pts[i].X = pts[i].T * 180 / pts[len(pts)-1].T
	}
	if got := Check(ans, ans, 4, pts, "mouse"); got != ReasonConstantVelocity {
		t.Errorf("constant velocity: %q", got)
	}

	straight := humanDrag(ans)
	for i := range straight {
		straight[i].Y = 0
	}
	if got := Check(ans, ans, 4, straight, "mouse"); got != ReasonStraightLine {
		t.Errorf("straight line: %q", got)
	}
	if got := Check(ans, ans, 4, straight, "touch"); got != "" {
		t.Errorf("straight touch is allowed: %q", got)
	}
}

// Decoys (2) always fit on the row, inside the answer range and pairwise clear
// of the real slot and each other, wherever the real slot is placed.
func TestDecoyFits(t *testing.T) {
	r := seeded(3)
	for x := minX; x < maxX; x++ {
		taken, ok := placeDecoys(r, x)
		if !ok || len(taken) != 1+Decoys || taken[0] != x {
			t.Fatalf("slot at %d: failed to place %d decoys: %v", x, Decoys, taken)
		}
		for i, a := range taken {
			if a < minX || a >= maxX {
				t.Fatalf("slot at %d: position %d out of [%d, %d)", x, a, minX, maxX)
			}
			for j := i + 1; j < len(taken); j++ {
				if overlaps(a, taken[j]) {
					t.Fatalf("slot at %d: %d overlaps %d", x, a, taken[j])
				}
			}
		}
	}
}

func cubicBezierEase(u, x1, y1, x2, y2 float64) float64 {
	lo, hi, s := 0.0, 1.0, u
	for range 18 {
		om := 1 - s
		bx := 3*om*om*s*x1 + 3*om*s*s*x2 + s*s*s
		if bx < u {
			lo = s
		} else {
			hi = s
		}
		s = 0.5 * (lo + hi)
	}
	om := 1 - s
	return 3*om*om*s*y1 + 3*om*s*s*y2 + s*s*s
}

func TestSmooth(t *testing.T) {
	// Human 1: recorded-style drag with overshoot correction (existing fixture).
	if Smooth(humanDrag(180)) {
		t.Error("humanDrag with overshoot alignment must not be flagged Smooth")
	}

	// Human 2: hand tremor + sensor pixel rounding without reversal.
	r := seeded(202)
	var handTremor []Point
	tm := 0.0
	for i := 0; i <= 30; i++ {
		p := float64(i) / 30
		u := math.Pow(p, 0.72)
		e := u * u * (3 - 2*u)
		tremor := (r.Float64() - 0.5) * 2.4
		if i == 0 || i == 30 {
			tremor = 0
		}
		handTremor = append(handTremor, Point{
			T: tm,
			X: math.Round(e*175 + tremor),
			Y: math.Round(math.Sin(p*2.6)*3 + (r.Float64()-0.5)*1.5),
		})
		tm += 14 + float64(r.IntN(8))
	}
	if Smooth(handTremor) {
		t.Error("human drag with natural hand tremor must not be flagged Smooth")
	}

	// Human 3: ballistic primary submovement followed by slow alignment submovements in final 20%.
	var ballistic []Point
	tm, x, y := 0.0, 0.0, 0.0
	ballistic = append(ballistic, Point{0, 0, 0})
	for i := 1; i <= 15; i++ {
		tm += 15 + float64(r.IntN(6))
		p := float64(i) / 15
		x = min(180*0.86, x+math.Round(math.Sin(p*math.Pi)*15*(0.8+0.4*r.Float64())))
		y += math.Round((r.Float64() - 0.45) * 1.3)
		ballistic = append(ballistic, Point{tm, x, y})
	}
	for x < 180 {
		tm += 18 + float64(r.IntN(22))
		x = min(180, x+math.Round(0.7+r.Float64()*2.5))
		y += math.Round((r.Float64() - 0.5) * 1.0)
		ballistic = append(ballistic, Point{tm, x, y})
	}
	if Smooth(ballistic) {
		t.Error("human ballistic + late alignment drag must not be flagged Smooth")
	}

	// Bot 1: easeInOutQuad evaluated at jittered timestamps dt in [9, 27] ms.
	makeJitteredTimestamps := func(seed uint64, n int) []float64 {
		rng := seeded(seed)
		ts := make([]float64, n+1)
		for i := 1; i <= n; i++ {
			ts[i] = ts[i-1] + 9 + rng.Float64()*18
		}
		return ts
	}
	tsQuad := makeJitteredTimestamps(71, 26)
	var botQuad []Point
	for _, tVal := range tsQuad {
		u := tVal / tsQuad[len(tsQuad)-1]
		var e float64
		if u < 0.5 {
			e = 2 * u * u
		} else {
			e = 1 - math.Pow(-2*u+2, 2)/2
		}
		botQuad = append(botQuad, Point{T: tVal, X: e * 180, Y: math.Sin(u*math.Pi) * 3})
	}
	if Check(180, 180, 4, botQuad, "mouse") != "" {
		t.Fatal("botQuad should pass hard Check so Smooth is what flags it")
	}
	if !Smooth(botQuad) {
		t.Error("easeInOutQuad + timing jitter bot must be flagged Smooth")
	}

	// Bot 2: CSS cubic-bezier(0.42, 0, 0.58, 1) + timing jitter (22 steps).
	tsBezier := makeJitteredTimestamps(83, 22)
	var botBezier []Point
	for _, tVal := range tsBezier {
		u := tVal / tsBezier[len(tsBezier)-1]
		e := cubicBezierEase(u, 0.42, 0, 0.58, 1)
		botBezier = append(botBezier, Point{T: tVal, X: e * 170, Y: math.Sin(u*2.8) * 2.5})
	}
	if !Smooth(botBezier) {
		t.Error("cubic-bezier(0.42,0,0.58,1) + timing jitter bot must be flagged Smooth")
	}

	// Bot 3: asymmetric CSS ease cubic-bezier(0.25, 0.1, 0.25, 1) + timing jitter.
	tsAsym := makeJitteredTimestamps(91, 25)
	var botAsym []Point
	for _, tVal := range tsAsym {
		u := tVal / tsAsym[len(tsAsym)-1]
		e := cubicBezierEase(u, 0.25, 0.1, 0.25, 1.0)
		botAsym = append(botAsym, Point{T: tVal, X: e * 185, Y: math.Sin(u*math.Pi) * 2.2})
	}
	if !Smooth(botAsym) {
		t.Error("asymmetric cubic-bezier(0.25,0.1,0.25,1) + timing jitter bot must be flagged Smooth")
	}

	// Bot 4: sinusoidal ease-in-out at 19 points + timing jitter.
	tsSine := makeJitteredTimestamps(109, 19)
	var botSine []Point
	for _, tVal := range tsSine {
		u := tVal / tsSine[len(tsSine)-1]
		e := -(math.Cos(math.Pi*u) - 1) / 2
		botSine = append(botSine, Point{T: tVal, X: e * 165, Y: math.Sin(u*3.1) * 2.8})
	}
	if !Smooth(botSine) {
		t.Error("sinusoidal ease-in-out + timing jitter bot must be flagged Smooth")
	}
}

func TestAgentReasoningPause(t *testing.T) {
	human := humanDrag(180)
	if AgentReasoningPause(human, 480, "mouse") {
		t.Error("normal human drag flagged AgentReasoningPause")
	}
	// GUI Agent waits 3.8s in dead pointer silence for VLM coordinates, then executes a 320ms ballistic drag without fine alignment.
	var agentPts []Point
	for i := 0; i <= 18; i++ {
		u := float64(i) / 18
		agentPts = append(agentPts, Point{T: u * 320, X: u * 180, Y: math.Sin(u*3) * 2})
	}
	if !AgentReasoningPause(agentPts, 3800, "mouse") {
		t.Error("VLM GUI agent 3.8s dead silence + rapid ballistic drag not flagged AgentReasoningPause")
	}
}
