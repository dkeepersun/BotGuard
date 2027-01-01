package gaborpop

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
)

func TestZeroMeanGaborDCInvariance(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 7))
	field := make([]float64, Width*Height)
	for range 50 {
		for i := range field {
			field[i] = 0
		}
		p := gaborPatch{
			x:     40 + r.Float64()*240,
			y:     40 + r.Float64()*120,
			phi:   r.Float64() * math.Pi,
			phase: r.Float64() * 2 * math.Pi,
		}
		stampZeroMeanGabor(field, p)
		var sum float64
		for _, v := range field {
			sum += v
		}
		if math.Abs(sum) > 1e-7 {
			t.Fatalf("expected strictly zero-mean Gabor patch, got sum=%g", sum)
		}
	}
}

func TestGenerateGaborPop(t *testing.T) {
	energyHits := 0
	const trials = 30
	for seed := uint64(1); seed <= trials; seed++ {
		r := rand.New(rand.NewPCG(seed, 113))
		_, _, patches := layoutPatches(rand.New(rand.NewPCG(seed, 113)))
		if len(patches) < 78 || len(patches) > 92 {
			t.Fatalf("seed %d: expected ~85 patches, got %d", seed, len(patches))
		}

		p, err := Generate(r, imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.Width != Width || p.Height != Height || len(p.Targets) != 1 {
			t.Fatalf("seed %d: unexpected metadata %+v", seed, p)
		}
		if utf8.RuneCountInString(p.Prompt) > 9 {
			t.Fatalf("seed %d: prompt too long (%d runes): %q", seed, utf8.RuneCountInString(p.Prompt), p.Prompt)
		}
		tg := p.Targets[0]
		hitFrac := math.Pi * tg.R * tg.R / float64(Width*Height)
		if hitFrac >= 0.035 {
			t.Fatalf("seed %d: blind-guess area %.4f >= 3.5%%", seed, hitFrac)
		}

		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Image, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil || img.Bounds().Dx() != Width || img.Bounds().Dy() != Height {
			t.Fatalf("seed %d: decode err=%v", seed, err)
		}

		// Verify uniform local RMS energy: a 48×48 local contrast/variance peak
		// detector should not trivially locate the ring (>85% failure rate).
		bestVar := -1.0
		var bestX, bestY float64
		for cy := 32; cy <= Height-32; cy += 8 {
			for cx := 32; cx <= Width-32; cx += 8 {
				var sum, sq float64
				n := 0
				for dy := -24; dy < 24; dy += 2 {
					for dx := -24; dx < 24; dx += 2 {
						r0, _, _, _ := img.At(cx+dx, cy+dy).RGBA()
						v := float64(r0 >> 8)
						sum += v
						sq += v * v
						n++
					}
				}
				mean := sum / float64(n)
				variance := sq/float64(n) - mean*mean
				if variance > bestVar {
					bestVar = variance
					bestX, bestY = float64(cx), float64(cy)
				}
			}
		}
		if math.Hypot(bestX-tg.X, bestY-tg.Y) <= tg.R {
			energyHits++
		}
	}
	if energyHits > 4 {
		t.Fatalf("local RMS energy peak detector hit %d/%d puzzles (expected <= 4)", energyHits, trials)
	}
}

func TestGaborPopFast(t *testing.T) {
	r := rand.New(rand.NewPCG(31, 31))
	start := time.Now()
	const n = 25
	for range n {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			t.Fatal(err)
		}
	}
	per := time.Since(start) / n
	t.Logf("gabor_pop: %v per puzzle", per)
	if per > 8*time.Millisecond && !raceEnabled {
		t.Fatalf("gabor_pop too slow: %v", per)
	}
}
