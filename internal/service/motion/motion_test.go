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
	for seed := uint64(1); seed <= 60; seed++ {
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

		// Single-frame camouflage check on frame 0 + multi-frame drift check.
		var inSum, outSum, inGrad, outGrad, bgTemporalDiff, temporalDiff float64
		var inN, outN, inGN, outGN int
		for y := range Height {
			for x := range Width {
				r0, g0, b0, _ := img.At(x, y).RGBA()
				luma0 := 0.299*float64(r0>>8) + 0.587*float64(g0>>8) + 0.114*float64(b0>>8)
				d := math.Hypot(float64(x)-tg.X, float64(y)-tg.Y)
				grad := 0.0
				if x+1 < Width && y+1 < Height {
					rx, gx, bx, _ := img.At(x+1, y).RGBA()
					ry, gy, by, _ := img.At(x, y+1).RGBA()
					lx := 0.299*float64(rx>>8) + 0.587*float64(gx>>8) + 0.114*float64(bx>>8)
					ly := 0.299*float64(ry>>8) + 0.587*float64(gy>>8) + 0.114*float64(by>>8)
					grad = math.Abs(luma0-lx) + math.Abs(luma0-ly)
				}
				if d <= 10 {
					inSum += luma0
					inN++
					if x+1 < Width && y+1 < Height {
						inGrad += grad
						inGN++
					}
					r2, g2, b2, _ := img.At(x, 3*Height+y).RGBA()
					temporalDiff += math.Abs(float64(r0>>8)-float64(r2>>8)) +
						math.Abs(float64(g0>>8)-float64(g2>>8)) +
						math.Abs(float64(b0>>8)-float64(b2>>8))
				} else if d > 30 {
					outSum += luma0
					outN++
					if x+1 < Width && y+1 < Height {
						outGrad += grad
						outGN++
					}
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
		inGMean, outGMean := inGrad/float64(inGN), outGrad/float64(outGN)
		if math.Abs(inGMean-outGMean) > 15 {
			t.Fatalf("seed %d: single-frame target local sharpness %.1f leaks against background %.1f", seed, inGMean, outGMean)
		}
		if temporalDiff/float64(inN) < 12 {
			t.Fatalf("seed %d: expected strong multi-frame motion inside target, got %.2f", seed, temporalDiff/float64(inN))
		}
		if bgTemporalDiff/float64(outN) < 10 {
			t.Fatalf("seed %d: expected sheared background drift defeating frame-diff, got %.2f", seed, bgTemporalDiff/float64(outN))
		}
	}
	if !seenSingle || !seenSemantic {
		t.Fatalf("expected both Sub-mode A and Sub-mode B across 24 seeds: single=%v semantic=%v", seenSingle, seenSemantic)
	}
}

func TestMotionFast(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 5))
	start := time.Now()
	const n = 20
	for range n {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			t.Fatal(err)
		}
	}
	per := time.Since(start) / n
	t.Logf("motion: %v per puzzle", per)
	if per > 15*time.Millisecond && !raceEnabled {
		t.Fatalf("motion too slow: %v", per)
	}
}
