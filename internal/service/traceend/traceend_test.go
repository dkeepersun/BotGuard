package traceend

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
)

func TestGenerateTraceEnd(t *testing.T) {
	for seed := uint64(1); seed <= 25; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 41)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.Width != Width || p.Height != Height || len(p.Targets) != 2 {
			t.Fatalf("unexpected trace_end puzzle: %+v", p)
		}
		if math.Hypot(p.Targets[0].X-p.Targets[1].X, p.Targets[0].Y-p.Targets[1].Y) < 30 {
			t.Fatalf("seed %d: targets overlap: %+v", seed, p.Targets)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Image, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil || img.Bounds().Dx() != Width || img.Bounds().Dy() != Height {
			t.Fatalf("decode: %v", err)
		}
	}
}

func TestTraceEndFast(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 9))
	start := time.Now()
	const n = 10
	for range n {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			t.Fatal(err)
		}
	}
	per := time.Since(start) / n
	t.Logf("trace_end: %v per puzzle", per)
	if per > 35*time.Millisecond && !raceEnabled {
		t.Fatalf("trace_end too slow: %v", per)
	}
}

func TestTraceEndCrossingBarClearanceAndHueSeparation(t *testing.T) {
	for seed := uint64(1); seed <= 200; seed++ {
		r := rand.New(rand.NewPCG(seed, 707))
		br, ok := buildBraid(r)
		if !ok {
			t.Fatalf("seed %d: buildBraid failed", seed)
		}
		for _, cr := range br.crosses {
			if math.Abs(cr.x-float64(br.barX)) < 24.0 {
				t.Fatalf("seed %d: crossing at x=%.1f too close to barX=%d (< 24 px)", seed, cr.x, br.barX)
			}
		}
		baseHue := r.Float64() * 360
		var startHues, hueShifts [numRibbons]float64
		permH := r.Perm(numRibbons)
		for i := range numRibbons {
			startHues[i] = math.Mod(baseHue+float64(permH[i])*90, 360)
			hueShifts[i] = 60.0 + r.Float64()*22.0
		}
		for _, cr := range br.crosses {
			u := (cr.x - xStart) / (xEnd - xStart)
			hi := math.Mod(startHues[cr.i]+hueShifts[cr.i]*u+360, 360)
			hj := math.Mod(startHues[cr.j]+hueShifts[cr.j]*u+360, 360)
			diff := math.Abs(hi - hj)
			if diff > 180 {
				diff = 360 - diff
			}
			if diff < 68.0-1e-6 {
				t.Fatalf("seed %d: crossing hue diff %.2f° < 68°", seed, diff)
			}
		}
	}
}
