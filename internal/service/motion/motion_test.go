package motion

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

func TestGenerateMotionAndSingleFrameCamouflage(t *testing.T) {
	seenSingle, seenSemantic := false, false
	lapPeakHits := 0
	const trials = 60
	for seed := uint64(1); seed <= trials; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 31)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.Frames != Frames || p.FPS != FPS || p.Width != Width || p.Height != Height || len(p.Targets) != 1 {
			t.Fatalf("unexpected puzzle metadata: %+v", p)
		}
		if utf8.RuneCountInString(p.Prompt) > 9 {
			t.Fatalf("seed %d: prompt too long (%d runes): %q", seed, utf8.RuneCountInString(p.Prompt), p.Prompt)
		}
		if p.PromptImage == "" {
			seenSingle = true
		} else {
			seenSemantic = true
			if !strings.HasPrefix(p.PromptImage, "data:image/png;base64,") {
				t.Fatalf("seed %d: unexpected PromptImage prefix", seed)
			}
		}

		tg := p.Targets[0]
		hitFrac := math.Pi * tg.R * tg.R / float64(Width*Height)
		if hitFrac >= 0.045 {
			t.Fatalf("seed %d: blind-guess area %.4f >= 4.5%%", seed, hitFrac)
		}

		// Verify orbital step stays strictly inside V5/MT 2.4..3.2 px/frame sweet spot.
		rCheck := rand.New(rand.NewPCG(seed, 99))
		mv, ok := placeMovers(rCheck, 4)
		if !ok {
			t.Fatalf("seed %d: placeMovers(4) failed", seed)
		}
		for _, m := range mv {
			step := 2 * m.orbR * math.Sin(math.Pi/Frames)
			if step < 2.4 || step > 3.2 {
				t.Fatalf("seed %d: mover step %.3f outside [2.4, 3.2] px/frame", seed, step)
			}
		}

		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Image, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != Width || img.Bounds().Dy() != Height*Frames {
			t.Fatalf("sprite sheet bounds: %v", img.Bounds())
		}

		var luma0 [Height][Width]float64
		for y := range Height {
			for x := range Width {
				r0, g0, b0, _ := img.At(x, y).RGBA()
				luma0[y][x] = 0.299*float64(r0>>8) + 0.587*float64(g0>>8) + 0.114*float64(b0>>8)
			}
		}

		// Single-frame camouflage check on frame 0 (interior + silhouette rim!) + multi-frame drift check.
		var inSum, outSum, inGrad, rimGrad, outGrad, bgTemporalDiff, temporalDiff float64
		var inN, outN, inGN, rimGN, outGN int
		for y := range Height {
			for x := range Width {
				l0 := luma0[y][x]
				d := math.Hypot(float64(x)-tg.X, float64(y)-tg.Y)
				grad := 0.0
				if x+1 < Width && y+1 < Height {
					grad = math.Abs(l0-luma0[y][x+1]) + math.Abs(l0-luma0[y+1][x])
				}
				if d <= 10 {
					inSum += l0
					inN++
					if x+1 < Width && y+1 < Height {
						inGrad += grad
						inGN++
					}
					r0, g0, b0, _ := img.At(x, y).RGBA()
					r2, g2, b2, _ := img.At(x, 3*Height+y).RGBA()
					temporalDiff += math.Abs(float64(r0>>8)-float64(r2>>8)) +
						math.Abs(float64(g0>>8)-float64(g2>>8)) +
						math.Abs(float64(b0>>8)-float64(b2>>8))
				} else if d > 11 && d <= 22 {
					if x+1 < Width && y+1 < Height {
						rimGrad += grad
						rimGN++
					}
				} else if d > 30 {
					outSum += l0
					outN++
					if x+1 < Width && y+1 < Height {
						outGrad += grad
						outGN++
					}
					r0, g0, b0, _ := img.At(x, y).RGBA()
					r1, g1, b1, _ := img.At(x, Height+y).RGBA()
					bgTemporalDiff += math.Abs(float64(r0>>8)-float64(r1>>8)) +
						math.Abs(float64(g0>>8)-float64(g1>>8)) +
						math.Abs(float64(b0>>8)-float64(b1>>8))
				}
			}
		}
		inMean, outMean := inSum/float64(inN), outSum/float64(outN)
		if math.Abs(inMean-outMean) > 22 {
			t.Fatalf("seed %d: single-frame target mean luma %.1f leaks against background %.1f", seed, inMean, outMean)
		}
		inGMean, rimGMean, outGMean := inGrad/float64(inGN), rimGrad/float64(rimGN), outGrad/float64(outGN)
		if math.Abs(inGMean-outGMean) > 15 || math.Abs(rimGMean-outGMean) > 15 {
			t.Fatalf("seed %d: single-frame gradient leaks (in=%.1f rim=%.1f bg=%.1f)", seed, inGMean, rimGMean, outGMean)
		}
		if temporalDiff/float64(inN) < 12 {
			t.Fatalf("seed %d: expected strong multi-frame motion inside target, got %.2f", seed, temporalDiff/float64(inN))
		}
		if bgTemporalDiff/float64(outN) < 10 {
			t.Fatalf("seed %d: expected sheared background drift defeating frame-diff, got %.2f", seed, bgTemporalDiff/float64(outN))
		}

		// Adversarial single-frame 28×28 Laplacian energy peak detector across the
		// canvas must perform at random chance (no silhouette boundary spike).
		bestLap := -1.0
		var bx, by float64
		for cy := 16; cy <= Height-16; cy += 4 {
			for cx := 16; cx <= Width-16; cx += 4 {
				var lapE float64
				for dy := -14; dy <= 14; dy += 2 {
					for dx := -14; dx <= 14; dx += 2 {
						c := luma0[cy+dy][cx+dx]
						lap := 4*c - luma0[cy+dy][cx+dx-1] - luma0[cy+dy][cx+dx+1] -
							luma0[cy+dy-1][cx+dx] - luma0[cy+dy+1][cx+dx]
						lapE += lap * lap
					}
				}
				if lapE > bestLap {
					bestLap = lapE
					bx, by = float64(cx), float64(cy)
				}
			}
		}
		if math.Hypot(bx-tg.X, by-tg.Y) <= tg.R {
			lapPeakHits++
		}
	}
	if !seenSingle || !seenSemantic {
		t.Fatalf("expected both Sub-mode A and Sub-mode B across %d seeds: single=%v semantic=%v", trials, seenSingle, seenSemantic)
	}
	if lapPeakHits > 7 {
		t.Fatalf("single-frame Laplacian peak detector hit %d/%d puzzles (expected <= 7)", lapPeakHits, trials)
	}
}

func TestMotionFast(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 5))
	best := time.Hour
	for range 3 {
		start := time.Now()
		const n = 15
		for range n {
			if _, err := Generate(r, imagegen.Source{}); err != nil {
				t.Fatal(err)
			}
		}
		if per := time.Since(start) / n; per < best {
			best = per
		}
	}
	t.Logf("motion: %v per puzzle", best)
	if best > 12*time.Millisecond && !raceEnabled {
		t.Fatalf("motion too slow: %v", best)
	}
}
