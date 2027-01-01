package imagegen

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"testing"
)

func seeded(n uint64) *rand.Rand { return rand.New(rand.NewPCG(n, 0x9e3779b97f4a7c15)) }

// stats summarises an image for the tests below.
func stats(img *image.RGBA) (mean, lo, hi float64) {
	lo, hi = 255, 0
	var sum float64
	b := img.Bounds()
	// 8×8 blocks: block means show the large-scale structure.
	for y := 0; y+8 <= b.Dy(); y += 8 {
		for x := 0; x+8 <= b.Dx(); x += 8 {
			m := MeanLuma(img, image.Rect(x, y, x+8, y+8))
			sum += m
			lo, hi = min(lo, m), max(hi, m)
		}
	}
	n := float64((b.Dx() / 8) * (b.Dy() / 8))
	return sum / n, lo, hi
}

func TestBackgroundDeterministic(t *testing.T) {
	a, b := Background(seeded(1), 320, 200), Background(seeded(1), 320, 200)
	if !bytes.Equal(a.Pix, b.Pix) {
		t.Fatal("same seed must give the same background")
	}
	if c := Background(seeded(2), 320, 200); bytes.Equal(a.Pix, c.Pix) {
		t.Fatal("different seeds gave the same background")
	}
}

// Backgrounds must vary in structure, not only in colour: large-scale
// brightness differs inside each picture, and the brightest region moves
// around between pictures (the old gradient always ran top-left to
// bottom-right).
func TestBackgroundVaries(t *testing.T) {
	quadrant := map[int]int{}
	for i := uint64(0); i < 200; i++ {
		img := Background(seeded(i), 320, 200)
		mean, lo, hi := stats(img)
		if hi-lo < 20 {
			t.Fatalf("seed %d: nearly flat background (block luma %.0f–%.0f)", i, lo, hi)
		}
		if mean < 40 || mean > 230 {
			t.Fatalf("seed %d: mean luma %.0f out of range", i, mean)
		}
		best, q := -1.0, 0
		for k, rc := range []image.Rectangle{image.Rect(0, 0, 160, 100), image.Rect(160, 0, 320, 100), image.Rect(0, 100, 160, 200), image.Rect(160, 100, 320, 200)} {
			if m := MeanLuma(img, rc); m > best {
				best, q = m, k
			}
		}
		quadrant[q]++
	}
	for q := 0; q < 4; q++ {
		if quadrant[q] < 20 {
			t.Fatalf("brightest quadrant distribution %v: structure is not varying", quadrant)
		}
	}
}

// Finish must move colours off any fixed value but only slightly.
func TestFinishShiftsColoursSlightly(t *testing.T) {
	changed, worst := 0, 0
	for i := uint64(0); i < 50; i++ {
		img := image.NewRGBA(image.Rect(0, 0, 64, 64))
		for p := 0; p < len(img.Pix); p += 4 {
			img.Pix[p], img.Pix[p+1], img.Pix[p+2], img.Pix[p+3] = 220, 50, 55, 255
		}
		Finish(seeded(i), img)
		for p := 0; p < len(img.Pix); p += 4 {
			d := max(abs(int(img.Pix[p])-220), abs(int(img.Pix[p+1])-50), abs(int(img.Pix[p+2])-55))
			if d > 0 {
				changed++
			}
			worst = max(worst, d)
		}
	}
	if total := 50 * 64 * 64; changed < total*3/4 {
		t.Fatalf("only %d of %d pixels moved", changed, total)
	}
	// Hairlines blend up to half towards another colour; the cast and grain
	// alone stay within about 25 levels.
	if worst > 140 {
		t.Fatalf("a pixel moved by %d levels", worst)
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func BenchmarkBackground(b *testing.B) {
	r := seeded(1)
	for b.Loop() {
		Background(r, 320, 200)
	}
}

func TestCompositeWarpedPerturbsEdgesAndTexturePreservingCentroid(t *testing.T) {
	const w, h = 320, 200
	const cx, cy, rad = 160.0, 100.0, 28.0
	baseColor := color.RGBA{220, 50, 55, 255}

	makeLayer := func() *image.RGBA {
		fg := NewLayer(w, h)
		// Semi-transparent outline + opaque interior tests premultiplied blending.
		FillShape(fg, int(cx-rad-5), int(cy-rad-5), int(cx+rad+6), int(cy+rad+6), color.RGBA{30, 30, 30, 255}, 0.85,
			func(x, y float64) bool { return math.Abs(x-cx) <= rad+2 && math.Abs(y-cy) <= rad+2 })
		FillShape(fg, int(cx-rad-2), int(cy-rad-2), int(cx+rad+3), int(cy+rad+3), baseColor, 1.0,
			func(x, y float64) bool { return math.Abs(x-cx) <= rad && math.Abs(y-cy) <= rad })
		return fg
	}

	whiteBg := func() *image.RGBA {
		bg := image.NewRGBA(image.Rect(0, 0, w, h))
		for i := 0; i < len(bg.Pix); i += 4 {
			bg.Pix[i], bg.Pix[i+1], bg.Pix[i+2], bg.Pix[i+3] = 245, 245, 245, 255
		}
		return bg
	}

	// Deterministic for identical seed, distinct across seeds.
	dst1, dst2, dst3 := whiteBg(), whiteBg(), whiteBg()
	CompositeWarped(seeded(7), dst1, makeLayer(), 2.2)
	CompositeWarped(seeded(7), dst2, makeLayer(), 2.2)
	CompositeWarped(seeded(8), dst3, makeLayer(), 2.2)
	if !bytes.Equal(dst1.Pix, dst2.Pix) {
		t.Fatal("CompositeWarped must be deterministic for the same seed")
	}
	if bytes.Equal(dst1.Pix, dst3.Pix) {
		t.Fatal("CompositeWarped must vary across seeds")
	}

	// Interior opaque pixels must exhibit texture shading (no flat constant RGB)
	// and hue/chromatic variation, while staying close to red and keeping the
	// target centroid within < 1 px of (cx, cy).
	distinctColors := map[[3]uint8]bool{}
	minLuma, maxLuma := 255.0, 0.0
	for y := int(cy - 18); y <= int(cy+18); y++ {
		for x := int(cx - 18); x <= int(cx+18); x++ {
			i := dst1.PixOffset(x, y)
			rgb := [3]uint8{dst1.Pix[i], dst1.Pix[i+1], dst1.Pix[i+2]}
			distinctColors[rgb] = true
			l := Luma(color.RGBA{rgb[0], rgb[1], rgb[2], 255})
			minLuma, maxLuma = min(minLuma, l), max(maxLuma, l)
			if rgb[0] <= rgb[1]+60 || rgb[0] <= rgb[2]+60 {
				t.Fatalf("shaded red pixel (%d,%d)=%v lost dominant red hue", x, y, rgb)
			}
		}
	}
	if len(distinctColors) < 40 {
		t.Fatalf("expected rich internal texture shading, got only %d distinct RGB values", len(distinctColors))
	}
	if maxLuma-minLuma < 8 {
		t.Fatalf("expected internal luminance shading variation, range %.2f..%.2f", minLuma, maxLuma)
	}

	// Top edge row-transition x->y must curve non-rigidly rather than staying on one scanline,
	// and centroid of non-background pixels must remain within 1.5 px of (cx, cy).
	edgeYs := map[int]bool{}
	for x := int(cx - 22); x <= int(cx+22); x++ {
		for y := int(cy - rad - 8); y <= int(cy); y++ {
			i := dst1.PixOffset(x, y)
			if dst1.Pix[i] < 235 || dst1.Pix[i+1] < 235 || dst1.Pix[i+2] < 235 {
				edgeYs[y] = true
				break
			}
		}
	}
	if len(edgeYs) < 2 {
		t.Fatalf("expected elastic warp to bend horizontal top edge across scanlines, got %v", edgeYs)
	}

	var sumX, sumY, count float64
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := dst1.PixOffset(x, y)
			if dst1.Pix[i] != 245 || dst1.Pix[i+1] != 245 || dst1.Pix[i+2] != 245 {
				if x < int(cx-rad-9) || x > int(cx+rad+9) || y < int(cy-rad-9) || y > int(cy+rad+9) {
					t.Fatalf("warped pixel leaked far outside maxAmp bound at (%d,%d)", x, y)
				}
				sumX += float64(x) + 0.5
				sumY += float64(y) + 0.5
				count++
			}
		}
	}
	if count == 0 || math.Hypot(sumX/count-cx, sumY/count-cy) > 1.5 {
		t.Fatalf("centroid shifted too far: (%.2f, %.2f) vs (%.1f, %.1f)", sumX/count, sumY/count, cx, cy)
	}
}

func BenchmarkCompositeWarped(b *testing.B) {
	r := seeded(3)
	bg := Background(seeded(1), 320, 200)
	fg := NewLayer(320, 200)
	for k := 0; k < 6; k++ {
		cx, cy := float64(40+k*45), float64(60+(k%2)*70)
		FillShape(fg, int(cx-22), int(cy-22), int(cx+23), int(cy+23), color.RGBA{220, 60, 55, 255}, 1,
			func(x, y float64) bool { return math.Hypot(x-cx, y-cy) <= 20 })
	}
	for b.Loop() {
		CompositeWarped(r, bg, fg, 2.2)
	}
}
