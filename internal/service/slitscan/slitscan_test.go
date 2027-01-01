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
