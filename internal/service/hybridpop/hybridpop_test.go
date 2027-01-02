package hybridpop

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
)

func decodeRGBA(t *testing.T, dataURL, prefix string, isPNG bool) *image.RGBA {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, prefix))
	if err != nil {
		t.Fatal(err)
	}
	var src image.Image
	if isPNG {
		src, err = png.Decode(bytes.NewReader(raw))
	} else {
		src, err = jpeg.Decode(bytes.NewReader(raw))
	}
	if err != nil {
		t.Fatal(err)
	}
	out := image.NewRGBA(src.Bounds())
	draw.Draw(out, out.Bounds(), src, src.Bounds().Min, draw.Src)
	return out
}

func TestGenerateHybridPopAndCVResistance(t *testing.T) {
	sobelHits, rbBlindHits, rbNCCHits := 0, 0, 0
	const trials = 50
	for seed := uint64(1); seed <= trials; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 101)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.Width != Width || p.Height != Height || len(p.Targets) != 1 {
			t.Fatalf("seed %d: unexpected metadata %+v", seed, p)
		}
		if utf8.RuneCountInString(p.Prompt) > 9 {
			t.Fatalf("seed %d: prompt too long (%d runes): %q", seed, utf8.RuneCountInString(p.Prompt), p.Prompt)
		}
		if !strings.HasPrefix(p.PromptImage, "data:image/png;base64,") {
			t.Fatalf("seed %d: missing PromptImage", seed)
		}
		tg := p.Targets[0]
		hitFrac := math.Pi * tg.R * tg.R / float64(Width*Height)
		if hitFrac > 0.056 {
			t.Fatalf("seed %d: blind-guess area %.4f too large", seed, hitFrac)
		}

		img := decodeRGBA(t, p.Image, "data:image/jpeg;base64,", false)
		pImg := decodeRGBA(t, p.PromptImage, "data:image/png;base64,", true)

		// 1. 24×24 Sobel/gradient peak solver (hijacked by sharp fine-line decoys).
		bestSobel := -1.0
		var sx, sy float64
		for cy := 24; cy <= Height-24; cy += 8 {
			for cx := 24; cx <= Width-24; cx += 8 {
				var sum float64
				for dy := -12; dy < 12; dy += 2 {
					for dx := -12; dx < 12; dx += 2 {
						o0 := img.PixOffset(cx+dx, cy+dy)
						ox := img.PixOffset(cx+dx+1, cy+dy)
						oy := img.PixOffset(cx+dx, cy+dy+1)
						l0 := 0.299*float64(img.Pix[o0]) + 0.587*float64(img.Pix[o0+1]) + 0.114*float64(img.Pix[o0+2])
						lx := 0.299*float64(img.Pix[ox]) + 0.587*float64(img.Pix[ox+1]) + 0.114*float64(img.Pix[ox+2])
						ly := 0.299*float64(img.Pix[oy]) + 0.587*float64(img.Pix[oy+1]) + 0.114*float64(img.Pix[oy+2])
						sum += math.Abs(l0-lx) + math.Abs(l0-ly)
					}
				}
				if sum > bestSobel {
					bestSobel = sum
					sx, sy = float64(cx), float64(cy)
				}
			}
		}
		if math.Hypot(sx-tg.X, sy-tg.Y) <= tg.R {
			sobelHits++
		}

		// 2. Smoothed (R - B) opponent chrominance blind energy peak & upright PromptImage NCC.
		var rb, blur [Width * Height]float64
		for y := range Height {
			for x := range Width {
				o := img.PixOffset(x, y)
				rb[y*Width+x] = float64(img.Pix[o]) - float64(img.Pix[o+2])
			}
		}
		for y := 4; y < Height-4; y++ {
			for x := 4; x < Width-4; x++ {
				var s float64
				for dy := -4; dy <= 4; dy++ {
					for dx := -4; dx <= 4; dx++ {
						s += rb[(y+dy)*Width+(x+dx)]
					}
				}
				blur[y*Width+x] = s / 81.0
			}
		}
		bestE := -1.0
		var ebx, eby float64
		for cy := 36; cy <= Height-36; cy += 6 {
			for cx := 36; cx <= Width-36; cx += 6 {
				var e float64
				for dy := -20; dy <= 20; dy += 4 {
					for dx := -20; dx <= 20; dx += 4 {
						e += math.Abs(blur[(cy+dy)*Width+(cx+dx)])
					}
				}
				if e > bestE {
					bestE = e
					ebx, eby = float64(cx), float64(cy)
				}
			}
		}
		if math.Hypot(ebx-tg.X, eby-tg.Y) <= tg.R+4 {
			rbBlindHits++
		}

		pw, ph := pImg.Rect.Dx(), pImg.Rect.Dy()
		var tmpl [61 * 61]float64
		var tSum float64
		for ty := -30; ty <= 30; ty++ {
			for tx := -30; tx <= 30; tx++ {
				px := int(math.Round(float64(pw)/2 + float64(tx)*(18.5/30.0)))
				py := int(math.Round(float64(ph)/2 + float64(ty)*(18.5/30.0)))
				v := 0.0
				if px >= 2 && px < pw-2 && py >= 2 && py < ph-2 {
					po := pImg.PixOffset(px, py)
					if 0.299*float64(pImg.Pix[po])+0.587*float64(pImg.Pix[po+1])+0.114*float64(pImg.Pix[po+2]) < 140 {
						v = 1.0
					}
				}
				tmpl[(ty+30)*61+(tx+30)] = v
				tSum += v
			}
		}
		tMean := tSum / (61 * 61)
		bestCorr := -1.0
		var nbx, nby float64
		for cy := 36; cy <= Height-36; cy += 6 {
			for cx := 36; cx <= Width-36; cx += 6 {
				var iSum float64
				cnt := 0
				for dy := -30; dy <= 30; dy += 3 {
					for dx := -30; dx <= 30; dx += 3 {
						iSum += blur[(cy+dy)*Width+(cx+dx)]
						cnt++
					}
				}
				iMean := iSum / float64(cnt)
				var cov, vImg, vTmpl float64
				for dy := -30; dy <= 30; dy += 3 {
					for dx := -30; dx <= 30; dx += 3 {
						iv := blur[(cy+dy)*Width+(cx+dx)] - iMean
						tv := tmpl[(dy+30)*61+(dx+30)] - tMean
						cov += iv * tv
						vImg += iv * iv
						vTmpl += tv * tv
					}
				}
				corr := math.Abs(cov) / math.Sqrt(math.Max(1e-9, vImg*vTmpl))
				if corr > bestCorr {
					bestCorr = corr
					nbx, nby = float64(cx), float64(cy)
				}
			}
		}
		if math.Hypot(nbx-tg.X, nby-tg.Y) <= tg.R+4 {
			rbNCCHits++
		}
	}
	t.Logf("hybrid_pop CV probes: sobel=%d/%d rbBlind=%d/%d rbNCC=%d/%d",
		sobelHits, trials, rbBlindHits, trials, rbNCCHits, trials)
	if sobelHits > 5 {
		t.Fatalf("Sobel peak solver hit %d/%d puzzles (expected <= 5)", sobelHits, trials)
	}
	if rbBlindHits > 6 {
		t.Fatalf("blind |R-B| opponent peak solver hit %d/%d puzzles (expected <= 6)", rbBlindHits, trials)
	}
	if rbNCCHits > 13 {
		t.Fatalf("upright |R-B| PromptImage NCC solver hit %d/%d puzzles (expected <= 13)", rbNCCHits, trials)
	}
}

func TestHybridPopFast(t *testing.T) {
	r := rand.New(rand.NewPCG(29, 29))
	best := time.Hour
	for range 3 {
		start := time.Now()
		const n = 20
		for range n {
			if _, err := Generate(r, imagegen.Source{}); err != nil {
				t.Fatal(err)
			}
		}
		if per := time.Since(start) / n; per < best {
			best = per
		}
	}
	t.Logf("hybrid_pop: %v per puzzle", best)
	// The limit leaves room for shared CI runners, about 2-4x slower than a laptop.
	if best > 25*time.Millisecond && !raceEnabled {
		t.Fatalf("hybrid_pop too slow: %v", best)
	}
}

func TestHybridPopPlacementReliability(t *testing.T) {
	// Regression check for diagonal 2-center deadlock (e.g. seed 281 before tuple restart).
	for seed := uint64(1); seed <= 350; seed++ {
		if _, err := Generate(rand.New(rand.NewPCG(seed, 101)), imagegen.Source{}); err != nil {
			t.Fatalf("seed %d failed placement: %v", seed, err)
		}
	}
}

func TestHybridPopCentroidAndMaxStretchCoverage(t *testing.T) {
	const gridN = 200
	hitLim := hitRad + 4.0
	maxRad := giantRad * 1.06
	maxStretch := 1.12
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

		// Verify >= 97% pixel coverage at maximum tRad and maximum stretch across tilts.
		for _, tilt := range [3]float64{-0.45, 0, 0.45} {
			cosT, sinT := math.Cos(tilt), math.Sin(tilt)
			totalPx, coveredPx := 0, 0
			for py := -48; py <= 48; py++ {
				for px := -48; px <= 48; px++ {
					fx, fy := float64(px)+0.5, float64(py)+0.5
					ux := (fx*cosT + fy*sinT) / (maxRad * maxStretch)
					uy := (-fx*sinT + fy*cosT) / (maxRad / maxStretch)
					if sh.inside(ux, uy) {
						totalPx++
						if math.Hypot(fx, fy) <= hitLim {
							coveredPx++
						}
					}
				}
			}
			cov := float64(coveredPx) / float64(max(1, totalPx))
			if cov < 0.97 {
				t.Fatalf("shape %s tilt %.2f max-stretch coverage %.3f < 0.97", sh.name, tilt, cov)
			}
		}
	}
}
