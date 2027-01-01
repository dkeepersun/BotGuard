package sliderorbit

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen/photos"
)

func TestGenerateOrbit(t *testing.T) {
	for seed := uint64(1); seed <= 30; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 19)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.AnswerX() < 50 || p.AnswerX() > Track-15 {
			t.Fatalf("seed %d: AnswerX out of range: %.1f", seed, p.AnswerX())
		}
		if math.Abs(p.Omega) < 65 || math.Abs(p.Omega) > 110 {
			t.Fatalf("seed %d: Omega out of [65, 110] range: %.1f", seed, p.Omega)
		}
		if Tolerance != 9.5 {
			t.Fatalf("expected Tolerance=9.5, got %.1f", Tolerance)
		}
		// Ensure quadratic Bézier is genuinely curved (sagitta >= 25 px) and stays inside canvas.
		midX, midY := 0.5*(p.P0[0]+p.P2[0]), 0.5*(p.P0[1]+p.P2[1])
		cx, cy := p.Pos(0.5)
		if sag := math.Hypot(cx-midX, cy-midY); sag < 25 {
			t.Fatalf("seed %d: orbit too flat, sagitta=%.1f", seed, sag)
		}
		for k := 0; k <= 20; k++ {
			x, y := p.Pos(float64(k) / 20)
			if x < PieceSize/2 || x > Width-PieceSize/2 || y < PieceSize/2 || y > Height-PieceSize/2 {
				t.Fatalf("seed %d: orbit center (%.1f, %.1f) clips viewport", seed, x, y)
			}
		}

		bgRaw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Background, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		bgImg, err := jpeg.Decode(bytes.NewReader(bgRaw))
		if err != nil || bgImg.Bounds().Dx() != Width || bgImg.Bounds().Dy() != Height {
			t.Fatalf("bg decode: %v", err)
		}
		pcRaw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Piece, "data:image/png;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		pcImg, err := png.Decode(bytes.NewReader(pcRaw))
		if err != nil || pcImg.Bounds().Dx() != PieceSize || pcImg.Bounds().Dy() != PieceSize {
			t.Fatalf("piece decode: %v", err)
		}
	}
}

func TestGenerateFast(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 7))
	start := time.Now()
	const n = 10
	for range n {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			t.Fatal(err)
		}
	}
	per := time.Since(start) / n
	t.Logf("slider_orbit: %v per puzzle", per)
	if per > 35*time.Millisecond && !raceEnabled {
		t.Fatalf("slider_orbit too slow: %v", per)
	}
}

func TestSampleBilinearPixelCenterAlignment(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.SetRGBA(1, 2, color.RGBA{R: 120, G: 210, B: 60, A: 255})
	img.SetRGBA(2, 2, color.RGBA{R: 20, G: 30, B: 240, A: 255})
	// Continuous coordinate (1.5, 2.5) is the exact center of pixel (1, 2).
	got := sampleBilinear(img, 1.5, 2.5)
	if math.Abs(got[0]-120) > 1e-6 || math.Abs(got[1]-210) > 1e-6 || math.Abs(got[2]-60) > 1e-6 {
		t.Fatalf("expected exact pixel (1,2) RGB [120,210,60] at (1.5,2.5), got %v", got)
	}
	// Midpoint (2.0, 2.5) between centers (1.5, 2.5) and (2.5, 2.5) averages 50/50.
	mid := sampleBilinear(img, 2.0, 2.5)
	if math.Abs(mid[0]-70) > 1e-6 || math.Abs(mid[1]-120) > 1e-6 || math.Abs(mid[2]-150) > 1e-6 {
		t.Fatalf("expected 50/50 midpoint [70,120,150] at (2.0,2.5), got %v", mid)
	}
}

func TestPieceNRGBANoAlphaOverflowAndTrueLandmarkAlignment(t *testing.T) {
	srcs := []imagegen.Source{
		{Share: 0},
		{Photos: photos.Library(), Share: 1},
	}
	for si, src := range srcs {
		for seed := uint64(1); seed <= 20; seed++ {
			p, err := Generate(rand.New(rand.NewPCG(seed*13+uint64(si), 31)), src)
			if err != nil {
				t.Fatal(err)
			}
			pcRaw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Piece, "data:image/png;base64,"))
			if err != nil {
				t.Fatal(err)
			}
			pcImg, err := png.Decode(bytes.NewReader(pcRaw))
			if err != nil {
				t.Fatal(err)
			}
			nrgba, ok := pcImg.(*image.NRGBA)
			if !ok {
				t.Fatalf("expected piece PNG to decode as straight-alpha *image.NRGBA, got %T", pcImg)
			}
			semiCount := 0
			for y := 1; y < PieceSize-1; y++ {
				for x := 1; x < PieceSize-1; x++ {
					c := nrgba.NRGBAAt(x, y)
					if c.A == 0 || c.A == 255 {
						continue
					}
					semiCount++
					// Compare anti-aliased edge pixel against nearest fully opaque interior neighbor:
					// straight-alpha NRGBA rim whitening moves smoothly toward white, never wrapping mod 256.
					for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
						nb := nrgba.NRGBAAt(x+d[0], y+d[1])
						if nb.A == 255 {
							// With 0.35 white rim blend, edge channel cannot drop >85 below opaque neighbor while another spikes.
							dr := int(c.R) - int(nb.R)
							dg := int(c.G) - int(nb.G)
							db := int(c.B) - int(nb.B)
							hi := max(dr, max(dg, db))
							lo := min(dr, min(dg, db))
							if hi-lo > 110 {
								t.Fatalf("src=%d seed=%d (%d,%d) alpha=%d rainbow overflow spike: edge=%+v neighbor=%+v",
									si, seed, x, y, c.A, c, nb)
							}
							break
						}
					}
				}
			}
			if semiCount < 40 {
				t.Fatalf("src=%d seed=%d expected anti-aliased NRGBA edge pixels, got %d", si, seed, semiCount)
			}

			// Verify that rotating piece by +Angle(U) at Pos(U) aligns its core colour with
			// the true slot's outer landmark ribbon (r = 25..34 px).
			bgRaw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Background, "data:image/jpeg;base64,"))
			bgDec, _ := jpeg.Decode(bytes.NewReader(bgRaw))
			bgRGBA := image.NewRGBA(bgDec.Bounds())
			for y := range Height {
				for x := range Width {
					bgRGBA.Set(x, y, bgDec.At(x, y))
				}
			}
			sx, sy := p.Pos(p.U)
			rad := p.Angle(p.U) * math.Pi / 180
			cosA, sinA := math.Cos(rad), math.Sin(rad)
			half := float64(PieceSize) / 2
			bestRayErr := math.Inf(1)
			for k := range 36 {
				a := 2 * math.Pi * float64(k) / 36
				ca, sa := math.Cos(a), math.Sin(a)
				// Inner core point at r=9 px in world frame -> map back to piece local frame.
				wx, wy := 9.0*ca, 9.0*sa
				lx := wx*cosA + wy*sinA + half
				ly := -wx*sinA + wy*cosA + half
				pcCol := nrgba.NRGBAAt(int(lx), int(ly))
				bgCol := sampleBilinear(bgRGBA, sx+28.0*ca, sy+28.0*sa)
				errRGB := (math.Abs(float64(pcCol.R)-bgCol[0]) +
					math.Abs(float64(pcCol.G)-bgCol[1]) +
					math.Abs(float64(pcCol.B)-bgCol[2])) / 3.0
				if errRGB < bestRayErr {
					bestRayErr = errRGB
				}
			}
			if bestRayErr > 32.0 {
				t.Fatalf("src=%d seed=%d piece core failed to match true slot outer landmark colour: bestRayErr=%.1f",
					si, seed, bestRayErr)
			}
		}
	}
}

func TestBgOnlyThreeSlotPermutationSymmetry(t *testing.T) {
	src := imagegen.Source{Photos: photos.Library(), Share: 0.5}
	const samples = 120
	var hitOuterVar, hitOuterGrad, hitRadialJump, hitMinContrast, hitMaxContrast int

	lumaAt := func(img *image.RGBA, x, y int) float64 {
		x = max(0, min(Width-1, x))
		y = max(0, min(Height-1, y))
		i := img.PixOffset(x, y)
		return 0.299*float64(img.Pix[i]) + 0.587*float64(img.Pix[i+1]) + 0.114*float64(img.Pix[i+2])
	}

	for n := range samples {
		p, err := Generate(rand.New(rand.NewPCG(uint64(2000+n), 73)), src)
		if err != nil {
			t.Fatal(err)
		}
		bgRaw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Background, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		bgDec, err := jpeg.Decode(bytes.NewReader(bgRaw))
		if err != nil {
			t.Fatal(err)
		}
		bg := image.NewRGBA(bgDec.Bounds())
		for y := range Height {
			for x := range Width {
				bg.Set(x, y, bgDec.At(x, y))
			}
		}

		// Detect the 3 slots along P(u) using ONLY bg.jpg and orbit curve P(u).
		type cand struct {
			x   int
			val float64
		}
		var cands []cand
		for x := 48; x <= Track-12; x++ {
			u := float64(x) / Track
			cx, cy := p.Pos(u)
			var innerGrad, innerSat, outerSat float64
			cnt := 0
			for a := 0.0; a < 2*math.Pi; a += math.Pi / 12 {
				ix, iy := int(math.Round(cx+9*math.Cos(a))), int(math.Round(cy+9*math.Sin(a)))
				li := lumaAt(bg, ix, iy)
				ci := sampleBilinear(bg, cx+9*math.Cos(a), cy+9*math.Sin(a))
				co := sampleBilinear(bg, cx+27*math.Cos(a), cy+27*math.Sin(a))
				innerSat += max(ci[0], max(ci[1], ci[2])) - min(ci[0], min(ci[1], ci[2]))
				outerSat += max(co[0], max(co[1], co[2])) - min(co[0], min(co[1], co[2]))
				innerGrad += math.Abs(lumaAt(bg, ix+1, iy)-li) + math.Abs(lumaAt(bg, ix, iy+1)-li)
				cnt++
			}
			cands = append(cands, cand{x, (1.5*outerSat - 1.5*innerSat - 3.0*innerGrad) / float64(cnt)})
		}
		slices.SortFunc(cands, func(a, b cand) int {
			if a.val > b.val {
				return -1
			}
			if a.val < b.val {
				return 1
			}
			return 0
		})
		var slots [3]float64
		k := 0
		for _, c := range cands {
			u := float64(c.x) / Track
			cx, cy := p.Pos(u)
			ok := true
			for j := 0; j < k; j++ {
				px, py := p.Pos(slots[j])
				if math.Hypot(cx-px, cy-py) < 44 {
					ok = false
					break
				}
			}
			if ok {
				slots[k] = u
				k++
				if k == 3 {
					break
				}
			}
		}

		var outerVar, outerGrad, radialErr, contrast [3]float64
		for si, u := range slots {
			cx, cy := p.Pos(u)
			var vals []float64
			var gradSum, radDiff, sin, sout float64
			for r0 := 19.0; r0 <= 25.0; r0 += 2.0 {
				for m := range 24 {
					a := 2 * math.Pi * float64(m) / 24
					px, py := int(math.Round(cx+r0*math.Cos(a))), int(math.Round(cy+r0*math.Sin(a)))
					v := lumaAt(bg, px, py)
					vals = append(vals, v)
					gradSum += math.Abs(lumaAt(bg, px+1, py)-v) + math.Abs(lumaAt(bg, px, py+1)-v)
				}
			}
			mean := 0.0
			for _, v := range vals {
				mean += v
			}
			mean /= float64(len(vals))
			for _, v := range vals {
				outerVar[si] += (v - mean) * (v - mean)
			}
			outerGrad[si] = gradSum

			for m := range 24 {
				a := 2 * math.Pi * float64(m) / 24
				cNear := sampleBilinear(bg, cx+21.5*math.Cos(a), cy+21.5*math.Sin(a))
				cFar := sampleBilinear(bg, cx+29.5*math.Cos(a), cy+29.5*math.Sin(a))
				radDiff += math.Abs(cNear[0]-cFar[0]) + math.Abs(cNear[1]-cFar[1]) + math.Abs(cNear[2]-cFar[2])
				sin += lumaAt(bg, int(math.Round(cx+11*math.Cos(a))), int(math.Round(cy+11*math.Sin(a))))
				sout += lumaAt(bg, int(math.Round(cx+26*math.Cos(a))), int(math.Round(cy+26*math.Sin(a))))
			}
			radialErr[si] = radDiff
			contrast[si] = math.Abs(sin - sout)
		}

		argmax := func(a [3]float64) int {
			b := 0
			if a[1] > a[b] {
				b = 1
			}
			if a[2] > a[b] {
				b = 2
			}
			return b
		}
		argmin := func(a [3]float64) int {
			b := 0
			if a[1] < a[b] {
				b = 1
			}
			if a[2] < a[b] {
				b = 2
			}
			return b
		}
		pass := func(idx int) bool {
			return math.Abs(slots[idx]*Track-p.AnswerX()) <= Tolerance
		}
		if pass(argmax(outerVar)) {
			hitOuterVar++
		}
		if pass(argmax(outerGrad)) {
			hitOuterGrad++
		}
		if pass(argmin(radialErr)) {
			hitRadialJump++
		}
		if pass(argmin(contrast)) {
			hitMinContrast++
		}
		if pass(argmax(contrast)) {
			hitMaxContrast++
		}
	}

	// Under 1/3 permutation symmetry (expected 40/120 = 33.3%, sigma ~5.2),
	// no bg.jpg-only probe should leak true-slot identity (> 55/120 = 45.8%).
	for name, hits := range map[string]int{
		"argmax_outer_variance":  hitOuterVar,
		"argmax_outer_gradient":  hitOuterGrad,
		"argmin_radial_jump":     hitRadialJump,
		"argmin_cavity_contrast": hitMinContrast,
		"argmax_cavity_contrast": hitMaxContrast,
	} {
		if hits > 55 {
			t.Fatalf("bg.jpg-only %s leaked true slot: %d/%d (%.1f%% > 33.3%% symmetry bound)",
				name, hits, samples, 100*float64(hits)/samples)
		}
	}
}
