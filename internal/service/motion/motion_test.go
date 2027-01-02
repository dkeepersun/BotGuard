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
	lapPeakHits, minVarHits, lag2Hits := 0, 0, 0
	maxBytes := 0
	totalBytes := 0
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
		if tg.R != hitRad {
			t.Fatalf("seed %d: got target R=%.1f, want %.1f", seed, tg.R, hitRad)
		}
		hitFrac := math.Pi * tg.R * tg.R / float64(Width*Height)
		if hitFrac >= 0.072 {
			t.Fatalf("seed %d: blind-guess area %.4f >= 7.2%%", seed, hitFrac)
		}

		// Verify 3-mover Sub-mode B spacing (>= 54 px) and V5/MT 3.7..4.2 px/frame pop-out step.
		rCheck := rand.New(rand.NewPCG(seed, 99))
		mv, ok := placeMovers(rCheck, 3)
		if !ok {
			t.Fatalf("seed %d: placeMovers(3) failed", seed)
		}
		for i, m := range mv {
			step := 2 * m.orbR * math.Sin(math.Pi/Frames)
			if step < 3.65 || step > 4.25 {
				t.Fatalf("seed %d: mover step %.3f outside [3.65, 4.25] px/frame", seed, step)
			}
			for j := range i {
				if dist := math.Hypot(m.x-mv[j].x, m.y-mv[j].y); dist < 54.0 {
					t.Fatalf("seed %d: movers %d and %d too close: %.2f < 54 px", seed, i, j, dist)
				}
			}
		}

		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Image, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) >= 80*1024 || len(raw) >= 85*1024 {
			t.Fatalf("seed %d: raw JPEG %d bytes >= 80 KB target (< 85 KB cap)", seed, len(raw))
		}
		if len(raw) > maxBytes {
			maxBytes = len(raw)
		}
		totalBytes += len(raw)
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != Width || img.Bounds().Dy() != Height*Frames {
			t.Fatalf("sprite sheet bounds: %v", img.Bounds())
		}

		var luma0, luma2 [Height][Width]float64
		for y := range Height {
			for x := range Width {
				r0, g0, b0, _ := img.At(x, y).RGBA()
				luma0[y][x] = 0.299*float64(r0>>8) + 0.587*float64(g0>>8) + 0.114*float64(b0>>8)
				r2, g2, b2, _ := img.At(x, 2*Height+y).RGBA()
				luma2[y][x] = 0.299*float64(r2>>8) + 0.587*float64(g2>>8) + 0.114*float64(b2>>8)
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

		// Adversarial single-frame 28×28 Laplacian energy peak AND minimum-variance
		// detectors across the canvas must perform at random chance (no boundary
		// spike and no interior low-variance sinkhole).
		bestLap := -1.0
		bestMinVar := math.Inf(1)
		var bx, by, mvx, mvy float64
		for cy := 16; cy <= Height-16; cy += 4 {
			for cx := 16; cx <= Width-16; cx += 4 {
				var lapE, s, sq float64
				n := 0
				for dy := -14; dy <= 14; dy += 2 {
					for dx := -14; dx <= 14; dx += 2 {
						c := luma0[cy+dy][cx+dx]
						s += c
						sq += c * c
						n++
						lap := 4*c - luma0[cy+dy][cx+dx-1] - luma0[cy+dy][cx+dx+1] -
							luma0[cy+dy-1][cx+dx] - luma0[cy+dy+1][cx+dx]
						lapE += lap * lap
					}
				}
				if lapE > bestLap {
					bestLap = lapE
					bx, by = float64(cx), float64(cy)
				}
				mean := s / float64(n)
				variance := sq/float64(n) - mean*mean
				if variance < bestMinVar {
					bestMinVar = variance
					mvx, mvy = float64(cx), float64(cy)
				}
			}
		}
		if math.Hypot(bx-tg.X, by-tg.Y) <= tg.R {
			lapPeakHits++
		}
		if math.Hypot(mvx-tg.X, mvy-tg.Y) <= tg.R {
			minVarHits++
		}

		// Adversarial 2-frame lagged positive block-matching check (Frame 0 -> Frame 2):
		// verifies background drifts coherently without contrast-inverting boiling.
		bestSAD := math.Inf(1)
		var sbx, sby float64
		for cy := 22; cy <= Height-22; cy += 8 {
			for cx := 22; cx <= Width-22; cx += 8 {
				minPatch := math.Inf(1)
				for shY := -9; shY <= 9; shY += 3 {
					for shX := -9; shX <= 9; shX += 3 {
						var sad float64
						for dy := -9; dy <= 9; dy += 3 {
							for dx := -9; dx <= 9; dx += 3 {
								sad += math.Abs(luma0[cy+dy][cx+dx] - luma2[cy+dy+shY][cx+dx+shX])
							}
						}
						if sad < minPatch {
							minPatch = sad
						}
					}
				}
				if minPatch < bestSAD {
					bestSAD = minPatch
					sbx, sby = float64(cx), float64(cy)
				}
			}
		}
		if math.Hypot(sbx-tg.X, sby-tg.Y) <= tg.R {
			lag2Hits++
		}
	}
	t.Logf("motion JPEG size across %d seeds: avg=%.1f KB max=%.1f KB, lapPeakHits=%d/%d minVarHits=%d/%d lag2Hits=%d/%d",
		trials, float64(totalBytes)/float64(trials)/1024.0, float64(maxBytes)/1024.0, lapPeakHits, trials, minVarHits, trials, lag2Hits, trials)
	if !seenSingle || !seenSemantic {
		t.Fatalf("expected both Sub-mode A and Sub-mode B across %d seeds: single=%v semantic=%v", trials, seenSingle, seenSemantic)
	}
	if lapPeakHits > 7 {
		t.Fatalf("single-frame Laplacian peak detector hit %d/%d puzzles (expected <= 7)", lapPeakHits, trials)
	}
	if minVarHits > 11 {
		t.Fatalf("single-frame minimum-variance detector hit %d/%d puzzles (expected <= 11)", minVarHits, trials)
	}
	if lag2Hits > 11 {
		t.Fatalf("2-frame lagged block-matching detector hit %d/%d puzzles (expected <= 11)", lag2Hits, trials)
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
	// The limit leaves room for shared CI runners, about 2-4x slower than a laptop.
	if best > 45*time.Millisecond && !raceEnabled {
		t.Fatalf("motion too slow: %v", best)
	}
}

func TestMotionCentroidSemanticPoolAndOrbitCoverage(t *testing.T) {
	const gridN = 200
	for _, sh := range catalog {
		if sh.name == "bolt" {
			t.Fatal("bolt must be excluded from motion catalog")
		}
		var sx, sy, maxR float64
		var cnt int
		for gy := range gridN {
			y := -1.2 + (float64(gy)+0.5)*(2.4/gridN)
			for gx := range gridN {
				x := -1.2 + (float64(gx)+0.5)*(2.4/gridN)
				if sh.inside(x, y) {
					sx += x
					sy += y
					cnt++
					maxR = max(maxR, math.Hypot(x, y))
				}
			}
		}
		cx, cy := sx/float64(cnt), sy/float64(cnt)
		if math.Hypot(cx, cy) > 0.025 || maxR > 0.95 {
			t.Fatalf("shape %s centroid=(%.3f, %.3f) maxR=%.3f", sh.name, cx, cy, maxR)
		}
	}

	// Verify Sub-mode B (3 movers) uses exclusively {star, heart, moon, cross}
	// and >= 97% of target mover pixels at max orbital radius fall inside hitRad + 4.0.
	hitLim := hitRad + 4.0
	for seed := uint64(1); seed <= 120; seed++ {
		mv, ok := placeMovers(rand.New(rand.NewPCG(seed, 404)), 3)
		if !ok {
			t.Fatalf("seed %d: placeMovers failed", seed)
		}
		for _, m := range mv {
			if m.shapeIdx >= semanticShapeCount {
				t.Fatalf("seed %d: Sub-mode B used non-chunky shape %s", seed, catalog[m.shapeIdx].name)
			}
		}
		m0 := mv[0]
		cosT, sinT := math.Cos(m0.tilt), math.Sin(m0.tilt)
		inside := catalog[m0.shapeIdx].inside
		for angIdx := range 8 {
			ang := 2 * math.Pi * float64(angIdx) / 8.0
			dxOrb, dyOrb := m0.orbR*math.Cos(ang), m0.orbR*math.Sin(ang)
			totalPx, coveredPx := 0, 0
			for py := -24; py <= 24; py++ {
				for px := -24; px <= 24; px++ {
					fx, fy := float64(px)+0.5, float64(py)+0.5
					ux := (fx*cosT + fy*sinT) / iconRad
					uy := (-fx*sinT + fy*cosT) / iconRad
					if inside(ux, uy) {
						totalPx++
						if math.Hypot(dxOrb+fx, dyOrb+fy) <= hitLim {
							coveredPx++
						}
					}
				}
			}
			cov := float64(coveredPx) / float64(max(1, totalPx))
			if cov < 0.97 {
				t.Fatalf("seed %d (%s): orbital coverage %.3f < 0.97", seed, catalog[m0.shapeIdx].name, cov)
			}
		}
	}
}
