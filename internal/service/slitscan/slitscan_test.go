package slitscan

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

func TestGenerateSlitScan(t *testing.T) {
	opaqueCount := 0
	for _, a := range slitAlphaLUT {
		if a <= 4 {
			opaqueCount++
		}
	}
	if float64(opaqueCount)/float64(len(slitAlphaLUT)) < 0.45 {
		t.Fatalf("slitAlphaLUT opaque slat fraction %.2f < 0.45 (single-frame ghost bleed risk)", float64(opaqueCount)/float64(len(slitAlphaLUT)))
	}

	maxBytes := 0
	totalBytes := 0
	const trials = 50
	for seed := uint64(1); seed <= trials; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 71)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.Width != Width || p.Height != Height || p.Frames != Frames || p.FPS != FPS || len(p.Targets) != 1 {
			t.Fatalf("seed %d: unexpected metadata %+v", seed, p)
		}
		if utf8.RuneCountInString(p.Prompt) > 9 {
			t.Fatalf("seed %d: prompt too long (%d runes): %q", seed, utf8.RuneCountInString(p.Prompt), p.Prompt)
		}
		if !strings.HasPrefix(p.PromptImage, "data:image/png;base64,") {
			t.Fatalf("seed %d: missing PromptImage", seed)
		}
		tg := p.Targets[0]
		if tg.R != hitRad {
			t.Fatalf("seed %d: got target R=%.1f, want %.1f", seed, tg.R, hitRad)
		}
		if tg.X < 30 || tg.X > Width-30 || tg.Y < 28 || tg.Y > Height-28 {
			t.Fatalf("seed %d: target out of stage margins: %+v", seed, tg)
		}

		rCheck := rand.New(rand.NewPCG(seed, 89))
		icons, _, ok := buildBackIcons(rCheck, 3, 0.10)
		if !ok {
			t.Fatalf("seed %d: buildBackIcons failed", seed)
		}
		for _, ic := range icons {
			if ic.harmonic != 1 {
				t.Fatalf("seed %d: expected harmonic=1 for smooth gliding, got %d", seed, ic.harmonic)
			}
			if ic.amp < 10.5 || ic.amp > 12.0 {
				t.Fatalf("seed %d: amp %.2f outside [10.5, 12.0]", seed, ic.amp)
			}
		}

		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Image, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) >= 65*1024 || len(raw) >= 70*1024 {
			t.Fatalf("seed %d: raw JPEG %d bytes >= 65 KB target (< 70 KB cap)", seed, len(raw))
		}
		if len(raw) > maxBytes {
			maxBytes = len(raw)
		}
		totalBytes += len(raw)
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil || img.Bounds().Dx() != Width || img.Bounds().Dy() != Height*Frames {
			t.Fatalf("seed %d: decode bounds %v err=%v", seed, img.Bounds(), err)
		}

		// Verify unified full-canvas grille: both left/right/center regions have
		// mixed slit brightness + opaque slat darkness + inter-frame movement.
		var frameDiff float64
		for y := 10; y < Height-10; y += 2 {
			for x := 10; x < Width-10; x += 2 {
				r0, g0, b0, _ := img.At(x, y).RGBA()
				r1, g1, b1, _ := img.At(x, Height+y).RGBA()
				frameDiff += math.Abs(float64(r0>>8)-float64(r1>>8)) +
					math.Abs(float64(g0>>8)-float64(g1>>8)) +
					math.Abs(float64(b0>>8)-float64(b1>>8))
			}
		}
		samples := float64(((Height - 20) / 2) * ((Width - 20) / 2))
		if frameDiff/samples < 25 {
			t.Fatalf("seed %d: expected full-canvas grille motion across frames, got %.2f", seed, frameDiff/samples)
		}
	}
	t.Logf("slit_scan JPEG size across %d seeds: avg=%.1f KB max=%.1f KB",
		trials, float64(totalBytes)/float64(trials)/1024.0, float64(maxBytes)/1024.0)
}

func TestSlitScanFast(t *testing.T) {
	r := rand.New(rand.NewPCG(17, 17))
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
	t.Logf("slit_scan: %v per puzzle", best)
	// The limit leaves room for shared CI runners, about 2-4x slower than a laptop.
	if best > 60*time.Millisecond && !raceEnabled {
		t.Fatalf("slit_scan too slow: %v", best)
	}
}

// TestSlatAccentHuesIndependentOfTarget rules out decoys by the palette hue that is
// least present in the stage corners. palette[0] is the target's hue, so every hue
// must be ruled out about equally often.
func TestSlatAccentHuesIndependentOfTarget(t *testing.T) {
	const trials = 300
	const baseCb, baseCr = 135.0, 123.0
	palette := [][3]uint8{{120, 90, 210}, {150, 60, 80}, {100, 210, 110}}
	corners := [4][2]int{{2, 2}, {Width - 34, 2}, {2, Height - 34}, {Width - 34, Height - 34}}
	tex := &slatTex{}
	var ruledOut [3]int
	for seed := uint64(1); seed <= trials; seed++ {
		r := rand.New(rand.NewPCG(seed, 77))
		u0, v0 := 64+r.IntN(8)*4, 64+r.IntN(64)
		fillSlatTile(r, tex, palette, float64(u0), float64(v0))

		best := [3]float64{math.Inf(-1), math.Inf(-1), math.Inf(-1)}
		for _, c := range corners {
			var db, dr float64
			for y := c[1]; y < c[1]+32; y++ {
				for x := c[0]; x < c[0]+32; x++ {
					idx := ((v0+y)&255)<<8 | (u0+x)&255
					db += float64(tex.cbPix[idx]) - baseCb
					dr += float64(tex.crPix[idx]) - baseCr
				}
			}
			for i, p := range palette {
				pb, pr := float64(p[1])-baseCb, float64(p[2])-baseCr
				best[i] = max(best[i], (db*pb+dr*pr)/math.Hypot(pb, pr))
			}
		}
		least := 0
		for i := range best {
			if best[i] < best[least] {
				least = i
			}
		}
		ruledOut[least]++
	}
	t.Logf("hue least present in corners: target=%d decoys=%d,%d of %d", ruledOut[0], ruledOut[1], ruledOut[2], trials)
	for i, n := range ruledOut {
		if n < trials/5 || n > trials/2 {
			t.Fatalf("palette[%d] ruled out %d/%d times, want about %d: slat accents leak the target hue", i, n, trials, trials/3)
		}
	}
}

func TestSlitScanCentroidNormalizationAndTurnaroundCoverage(t *testing.T) {
	// 1. Verify every catalog shape has area centroid at ~(0,0) and circumradius <= 0.95.
	const gridN = 200
	for _, sh := range catalog {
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

	// 2. At maximum swing turnaround (+/- amp up to 12.0 px), >= 97% of target icon
	// pixels must lie inside the mouse hit circle (hitRad + 4.0 = 31.5 px).
	hitLim := hitRad + 4.0
	for seed := uint64(1); seed <= 120; seed++ {
		r := rand.New(rand.NewPCG(seed, 505))
		var icons []backIcon
		var ok bool
		for range 30 {
			icons, _, ok = buildBackIcons(r, 3, 0.30)
			if ok {
				break
			}
		}
		if !ok {
			t.Fatalf("seed %d: buildBackIcons failed after retries", seed)
		}
		ic := icons[0]
		for _, sign := range [2]float64{-1, 1} {
			dxDisp := sign * ic.amp * ic.oscCos
			dyDisp := sign * ic.amp * ic.oscSin
			totalPx, coveredPx := 0, 0
			half := float64(maskDim) / 2.0
			for my := range maskDim {
				fy := float64(my) + 0.5 - half
				for mx := range maskDim {
					if ic.mask[my*maskDim+mx] == 0 {
						continue
					}
					fx := float64(mx) + 0.5 - half
					totalPx++
					if math.Hypot(dxDisp+fx, dyDisp+fy) <= hitLim {
						coveredPx++
					}
				}
			}
			cov := float64(coveredPx) / float64(max(1, totalPx))
			if cov < 0.97 {
				t.Fatalf("seed %d (%s): turnaround coverage %.3f < 0.97", seed, catalog[ic.shapeIdx].name, cov)
			}
		}
	}
}
