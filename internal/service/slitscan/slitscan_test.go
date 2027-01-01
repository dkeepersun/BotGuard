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
			if ic.amp < 13.0 || ic.amp > 15.0 {
				t.Fatalf("seed %d: amp %.2f outside [13, 15]", seed, ic.amp)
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
	if best > 18*time.Millisecond && !raceEnabled {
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
