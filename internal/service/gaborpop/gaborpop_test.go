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
		clear(field)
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

func TestGenerateGaborPopAndCVResistance(t *testing.T) {
	energyHits, voidHits, radialHoughHits := 0, 0, 0
	const trials = 50
	for seed := uint64(1); seed <= trials; seed++ {
		r := rand.New(rand.NewPCG(seed, 113))
		_, _, _, patches, _ := layoutPatches(rand.New(rand.NewPCG(seed, 113)))
		if len(patches) < 78 || len(patches) > 94 {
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
		if hitFrac >= 0.05 {
			t.Fatalf("seed %d: blind-guess area %.4f >= 5.0%%", seed, hitFrac)
		}

		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Image, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil || img.Bounds().Dx() != Width || img.Bounds().Dy() != Height {
			t.Fatalf("seed %d: decode err=%v", seed, err)
		}

		var luma [Height][Width]float64
		for y := range Height {
			for x := range Width {
				r0, _, _, _ := img.At(x, y).RGBA()
				luma[y][x] = float64(r0 >> 8)
			}
		}

		// 1. 48×48 local RMS contrast/variance peak probe.
		bestVar := -1.0
		var bestX, bestY float64
		for cy := 32; cy <= Height-32; cy += 8 {
			for cx := 32; cx <= Width-32; cx += 8 {
				var sum, sq float64
				n := 0
				for dy := -24; dy < 24; dy += 2 {
					for dx := -24; dx < 24; dx += 2 {
						v := luma[cy+dy][cx+dx]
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

		// 2. Annulus-minus-core Laplacian energy void probe & radial-gradient Hough probe.
		var hp, gx, gy [Height][Width]float64
		for y := 1; y < Height-1; y++ {
			for x := 1; x < Width-1; x++ {
				c := luma[y][x]
				lap := 4*c - luma[y][x-1] - luma[y][x+1] - luma[y-1][x] - luma[y+1][x]
				hp[y][x] = lap * lap
				gx[y][x] = luma[y][x+1] - luma[y][x-1]
				gy[y][x] = luma[y+1][x] - luma[y-1][x]
			}
		}
		bestVoid, bestTan := -1e9, -1e9
		var vx, vy, txB, tyB float64
		for cy := 42; cy <= Height-42; cy += 4 {
			for cx := 42; cx <= Width-42; cx += 4 {
				var coreE, ringE, tanScore float64
				var coreN, ringN int
				for dy := -34; dy <= 34; dy += 2 {
					for dx := -34; dx <= 34; dx += 2 {
						rad := math.Hypot(float64(dx), float64(dy))
						if rad <= 14 {
							coreE += hp[cy+dy][cx+dx]
							coreN++
						} else if rad >= 22 && rad <= 33 {
							ringE += hp[cy+dy][cx+dx]
							ringN++
							ux, uy := float64(dx)/rad, float64(dy)/rad
							gRad := math.Abs(gx[cy+dy][cx+dx]*ux + gy[cy+dy][cx+dx]*uy)
							gTan := math.Abs(-gx[cy+dy][cx+dx]*uy + gy[cy+dy][cx+dx]*ux)
							tanScore += gRad*gRad - gTan*gTan
						}
					}
				}
				sc := ringE/float64(ringN) - 2.2*(coreE/float64(coreN))
				if sc > bestVoid {
					bestVoid = sc
					vx, vy = float64(cx), float64(cy)
				}
				if tanScore > bestTan {
					bestTan = tanScore
					txB, tyB = float64(cx), float64(cy)
				}
			}
		}
		if math.Hypot(vx-tg.X, vy-tg.Y) <= tg.R+4 {
			voidHits++
		}
		if math.Hypot(txB-tg.X, tyB-tg.Y) <= tg.R+4 {
			radialHoughHits++
		}
	}
	t.Logf("gabor_pop CV probes: localRMS=%d/%d void=%d/%d radialHough=%d/%d",
		energyHits, trials, voidHits, trials, radialHoughHits, trials)
	if energyHits > 6 {
		t.Fatalf("local RMS energy peak detector hit %d/%d puzzles (expected <= 6)", energyHits, trials)
	}
	if voidHits > 6 {
		t.Fatalf("annulus-minus-core void detector hit %d/%d puzzles (expected <= 6)", voidHits, trials)
	}
	if radialHoughHits > 10 {
		t.Fatalf("unclosed radial-gradient Hough hit %d/%d puzzles (expected <= 10)", radialHoughHits, trials)
	}
}

func TestGaborPopFast(t *testing.T) {
	r := rand.New(rand.NewPCG(31, 31))
	best := time.Hour
	for range 3 {
		start := time.Now()
		const n = 25
		for range n {
			if _, err := Generate(r, imagegen.Source{}); err != nil {
				t.Fatal(err)
			}
		}
		if per := time.Since(start) / n; per < best {
			best = per
		}
	}
	t.Logf("gabor_pop: %v per puzzle", best)
	// The limit leaves room for shared CI runners, about 2-4x slower than a laptop.
	if best > 20*time.Millisecond && !raceEnabled {
		t.Fatalf("gabor_pop too slow: %v", best)
	}
}

func TestGaborPop300SeedsRingCoverageAndZeroFakeArcClosure(t *testing.T) {
	const minDevRad = 38.0*math.Pi/180.0 - 1e-6
	for seed := uint64(1); seed <= 300; seed++ {
		tx, ty, targetR, patches, arcs := layoutPatches(rand.New(rand.NewPCG(seed, 2027)))
		if math.Pi*targetR*targetR/float64(Width*Height) >= 0.05 {
			t.Fatalf("seed %d: targetR %.2f exceeds 5%% canvas area", seed, targetR)
		}
		// 1. All closed-ring wavelets must lie inside targetR so clicking any
		// point on the ripple ring perimeter or center hits 100%.
		ringCount := len(patches) - len(arcs)*6 - 1
		// Find exact ringCount (6 or 7) before the central core patch (dist < 4).
		ringN := 6
		if math.Hypot(patches[6].x-tx, patches[6].y-ty) > 10.0 {
			ringN = 7
		}
		_ = ringCount
		for k := range ringN {
			d := math.Hypot(patches[k].x-tx, patches[k].y-ty)
			if d > targetR-2.5 {
				t.Fatalf("seed %d: ring wavelet %d at dist %.2f not covered by targetR %.2f", seed, k, d, targetR)
			}
		}
		// 2. Background patches start after ringN + 1 core + 6*len(arcs) distractor patches.
		bgStart := ringN + 1 + 6*len(arcs)
		for i := bgStart; i < len(patches); i++ {
			bp := patches[i]
			for ai, arc := range arcs {
				if bp.gain < 0.88 {
					t.Fatalf("seed %d: unexpected low bg gain %.2f", seed, bp.gain)
				}
				d := math.Hypot(bp.x-arc.x, bp.y-arc.y)
				if math.Abs(d-arc.r) <= 10.0 {
					ang := math.Atan2(bp.y-arc.y, bp.x-arc.x)
					if math.Abs(signedAngleDiff(ang, arc.a0)) > arc.halfSpan {
						dev := angleDiffModPi(bp.phi, ang)
						if dev < minDevRad {
							t.Fatalf("seed %d: bg patch %d closes open side of arc %d (dev=%.1f° < 38°)",
								seed, i, ai, dev*180/math.Pi)
						}
					}
				}
			}
		}
		// 3. Verify all distractor arc gains stay within [0.88, 0.98].
		for i := ringN + 1; i < bgStart; i++ {
			if patches[i].gain < 0.88-1e-9 || patches[i].gain > 0.98+1e-9 {
				t.Fatalf("seed %d: distractor patch %d gain %.3f outside [0.88, 0.98]", seed, i, patches[i].gain)
			}
		}
	}
}
