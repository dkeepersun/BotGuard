package mirror

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"unicode"

	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

func seeded(n uint64) *rand.Rand {
	var seed [32]byte
	seed[0], seed[1] = byte(n), byte(n>>8)
	return rand.New(rand.NewChaCha8(seed))
}

func TestChirality(t *testing.T) {
	for name, c := range map[string]struct {
		s      shape
		chiral bool
	}{
		"P": {shape{{0, 0}, {1, 0}, {0, 1}, {1, 1}, {0, 2}}, true},
		"L": {shape{{0, 0}, {0, 1}, {0, 2}, {0, 3}, {1, 3}}, true},
		"F": {shape{{1, 0}, {2, 0}, {0, 1}, {1, 1}, {1, 2}}, true},
		"T": {shape{{0, 0}, {1, 0}, {2, 0}, {1, 1}, {1, 2}}, false},
		"U": {shape{{0, 0}, {2, 0}, {0, 1}, {1, 1}, {2, 1}}, false},
		"W": {shape{{0, 0}, {0, 1}, {1, 1}, {1, 2}, {2, 2}}, false},
	} {
		if got := normalize(c.s).chiral(); got != c.chiral {
			t.Errorf("%s: chiral %v, want %v", name, got, c.chiral)
		}
	}
	for i, b := range bases {
		if !normalize(b).chiral() {
			t.Errorf("base %d is not chiral", i)
		}
	}
}

func rasterMask(f figure, deg float64, flipped bool, n int) []bool {
	sin, cos := math.Sincos(-deg * math.Pi / 180)
	mask := make([]bool, n*n)
	const span = 1.15
	for iy := 0; iy < n; iy++ {
		y := -span + 2*span*(float64(iy)+0.5)/float64(n)
		for ix := 0; ix < n; ix++ {
			x := -span + 2*span*(float64(ix)+0.5)/float64(n)
			u, v := x*cos-y*sin, x*sin+y*cos
			if flipped {
				u = -u
			}
			mask[iy*n+ix] = f.in(u, v)
		}
	}
	return mask
}

func maskIoU(a, b []bool) float64 {
	var inter, uni int
	for i := range a {
		if a[i] && b[i] {
			inter++
		}
		if a[i] || b[i] {
			uni++
		}
	}
	if uni == 0 {
		return 0
	}
	return float64(inter) / float64(uni)
}

// TestCatalogChiralityAllRotations verifies that the catalog holds 16+ distinct
// shapes and that every shape remains strictly chiral across all 0°..360°
// rotations: no rotated flipped rendering ever approaches the upright shape,
// and no two catalog entries are rotations or reflections of each other.
func TestCatalogChiralityAllRotations(t *testing.T) {
	if len(catalog) < 16 {
		t.Fatalf("catalog has %d shapes, want >= 16", len(catalog))
	}
	const gridN = 72
	upright := make([][]bool, len(catalog))
	seenNames := map[string]bool{}
	for i, f := range catalog {
		if f.name == "" || seenNames[f.name] {
			t.Fatalf("duplicate or empty figure name %q", f.name)
		}
		seenNames[f.name] = true
		orig := rasterMask(f, 0, false, gridN)
		upright[i] = orig
		area := 0
		for _, on := range orig {
			if on {
				area++
			}
		}
		fillFrac := float64(area) / float64(gridN*gridN)
		if fillFrac < 0.05 || fillFrac > 0.55 {
			t.Fatalf("%s: unexpected fill fraction %.3f", f.name, fillFrac)
		}

		maxMirrorIoU := 0.0
		bestDeg := 0.0
		for deg := 0.0; deg < 360.0; deg += 2.0 {
			flippedRot := rasterMask(f, deg, true, gridN)
			if iou := maskIoU(orig, flippedRot); iou > maxMirrorIoU {
				maxMirrorIoU = iou
				bestDeg = deg
			}
		}
		// An achiral or near-achiral shape reaches IoU ~0.95–1.0 at some
		// rotation; require a large minimum IoU distance (>= 0.22).
		if maxMirrorIoU > 0.78 {
			t.Errorf("%s is too close to its mirror at %.0f°: max IoU = %.3f (distance %.3f < 0.22)",
				f.name, bestDeg, maxMirrorIoU, 1-maxMirrorIoU)
		}
		t.Logf("%-12s fill=%.2f maxMirrorIoU=%.3f (minDist=%.3f at %.0f°)",
			f.name, fillFrac, maxMirrorIoU, 1-maxMirrorIoU, bestDeg)
	}

	// Verify pairwise distinctness across all quarter-turns and flips.
	for i := 0; i < len(catalog); i++ {
		for j := i + 1; j < len(catalog); j++ {
			for _, flip := range []bool{false, true} {
				for deg := 0.0; deg < 360.0; deg += 15.0 {
					cand := rasterMask(catalog[j], deg, flip, gridN)
					if iou := maskIoU(upright[i], cand); iou > 0.85 {
						t.Errorf("shapes %s and %s are too similar (IoU=%.3f at %.0f° flip=%v)",
							catalog[i].name, catalog[j].name, iou, deg, flip)
					}
				}
			}
		}
	}

	if sheet := os.Getenv("MIRROR_SHEET_PATH"); sheet != "" {
		cols := 5
		rows := (len(catalog) + cols - 1) / cols
		cell := 72
		img := image.NewRGBA(image.Rect(0, 0, cols*cell, rows*cell))
		for k := 0; k < len(img.Pix); k += 4 {
			img.Pix[k], img.Pix[k+1], img.Pix[k+2], img.Pix[k+3] = 246, 248, 250, 255
		}
		for idx, f := range catalog {
			cx := float64((idx%cols)*cell) + float64(cell)/2
			cy := float64((idx/cols)*cell) + float64(cell)/2
			paint(img, f, cx, cy, float64(cell)*0.38, 0, false, 1, 1, 0, 1.6, imagegen.HSV(float64(idx*37%360), 0.65, 0.78))
		}
		var b bytes.Buffer
		if err := png.Encode(&b, img); err == nil {
			_ = os.WriteFile(sheet, b.Bytes(), 0o644)
		}
	}
}

func TestGenerate(t *testing.T) {
	a, err := Generate(seeded(1), imagegen.Source{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Generate(seeded(1), imagegen.Source{})
	if a.Image != b.Image || a.PromptImage != b.PromptImage || a.Prompt != b.Prompt {
		t.Fatal("same seed must give the same puzzle")
	}
	seenShapes := map[string]bool{}
	variants := map[string]bool{}
	stretched := 0
	for i := uint64(0); i < 300; i++ {
		p, f, copies, err := generate(seeded(i), imagegen.Source{})
		if err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
		seenShapes[f.name] = true
		variants[p.Prompt] = true
		for _, lang := range prompt.Langs {
			if p.Prompts[lang] == "" {
				t.Fatalf("seed %d: missing %s prompt", i, lang)
			}
		}
		for _, c := range p.Prompts[prompt.En] {
			if unicode.Is(unicode.Han, c) {
				t.Fatalf("seed %d: English prompt %q contains Han", i, p.Prompts[prompt.En])
			}
		}
		if k := len(p.Answer); k < 2 || k > 3 || len(copies) != Rows*Cols {
			t.Fatalf("seed %d: %d flipped of %d", i, k, len(copies))
		}
		var flipped []int
		for j, c := range copies {
			if math.Abs(c.turn) > maxTurn {
				t.Fatalf("seed %d: copy %d turned %.0f°", i, j, c.turn)
			}
			// Positive determinant preserves handedness.
			if c.sx < 0.88 || c.sx > 1.12 || c.sy < 0.88 || c.sy > 1.12 || c.sx*c.sy <= 0 {
				t.Fatalf("seed %d: invalid stretch (%.2f, %.2f)", i, c.sx, c.sy)
			}
			if math.Abs(c.sx-c.sy) > 0.04 || math.Abs(c.shear) > 0.02 {
				stretched++
			}
			if c.flipped {
				flipped = append(flipped, j)
			}
		}
		if len(flipped) != len(p.Answer) {
			t.Fatalf("seed %d: answer %v, flipped %v", i, p.Answer, flipped)
		}
		for j := range flipped {
			if flipped[j] != p.Answer[j] {
				t.Fatalf("seed %d: answer %v, flipped %v", i, p.Answer, flipped)
			}
		}
	}
	if len(seenShapes) < 16 {
		t.Fatalf("only %d shapes sampled in 300 puzzles", len(seenShapes))
	}
	if len(variants) != 4 {
		t.Fatalf("expected 4 mirror prompt variants, got %d", len(variants))
	}
	if stretched < 300*Rows*Cols/2 {
		t.Fatalf("per-cell geometric variation too rare: %d", stretched)
	}
	raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(a.Image, "data:image/jpeg;base64,"))
	if img, err := jpeg.Decode(bytes.NewReader(raw)); err != nil || img.Bounds().Dx() != Width {
		t.Fatalf("image: %v", err)
	}
	raw, _ = base64.StdEncoding.DecodeString(strings.TrimPrefix(a.PromptImage, "data:image/png;base64,"))
	if img, err := png.Decode(bytes.NewReader(raw)); err != nil || img.Bounds().Dx() != PromptSize {
		t.Fatalf("reference: %v", err)
	}
}

func BenchmarkGenerate(b *testing.B) {
	r := seeded(1)
	for b.Loop() {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			b.Fatal(err)
		}
	}
}
