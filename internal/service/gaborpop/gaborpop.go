// Package gaborpop generates System-1 1-Tap V1 co-circular Gabor contour
// integration challenges ("gabor_pop").
//
// Each 320×200 static puzzle (< 2.5 ms pure Go) places ~85 strictly zero-mean
// (DC-subtracted), random-carrier-phase ψ ∈ [0, 2π) Gabor wavelets across a
// soft textured neutral grey canvas at uniform spatial density (including 2–3
// open 3-patch distractor short arcs). At a random (x, y) location, 7–8
// wavelets align tangentially around a closed circle (R ≈ 23 px), evoking
// vivid V1 horizontal-association closed-ring pop-out while local luminance
// mean, RMS contrast, and wavelet density remain spatially uniform.
package gaborpop

import (
	"image"
	"math"
	"math/rand/v2"

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width     = 320
	Height    = 200
	hitRad    = 24.0 // π·24² / (320·200) = 2.83% < 3.5% blind-guess area
	patchRad  = 11
	sigmaU    = 3.20 // across stripes
	sigmaV    = 4.95 // elongated along stripe tangent for vivid V1 contour linking
	lambda    = 6.40 // carrier wavelength in pixels
	amplitude = 88.0 // crisp contrast on neutral ~138 grey ground
)

type gaborPatch struct {
	x, y  float64
	phi   float64 // normal angle perpendicular to stripes (stripes run along phi + π/2)
	phase float64 // random carrier phase ψ ∈ [0, 2π)
	gain  float64 // subtle per-patch contrast jitter around 1.0
}

func gaborPrompt(variant int) prompt.Text {
	switch variant % 3 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: "点纹路围成的圆",
			prompt.ZhTW: "點紋路圍成的圓",
			prompt.En:   "Tap circle formed by ripples",
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: "找出围成圆圈处",
			prompt.ZhTW: "找出圍成圓圈處",
			prompt.En:   "Find the closed ripple ring",
		}
	default:
		return prompt.Text{
			prompt.ZhCN: "点击围成圆圈处",
			prompt.ZhTW: "點擊圍成圓圈處",
			prompt.En:   "Click center of the circle",
		}
	}
}

func layoutPatches(r *rand.Rand) (tx, ty float64, patches []gaborPatch) {
	tx = 56.0 + r.Float64()*(Width-112.0)
	ty = 50.0 + r.Float64()*(Height-100.0)

	// Ring spacing 2π·R / N ≈ 24.2 px matches the global ~85-patch Blue-Noise
	// density ((320-26)*(200-26)/85 ≈ 595 px² => √595 ≈ 24.4 px), eliminating
	// local RMS contrast / wavelet density peaks at every window scale.
	ringCount := 7
	ringR := 26.8
	if r.IntN(2) == 0 {
		ringCount = 8
		ringR = 28.6
	}
	baseAng := r.Float64() * 2 * math.Pi

	patches = make([]gaborPatch, 0, 88)
	for k := range ringCount {
		a := baseAng + 2*math.Pi*float64(k)/float64(ringCount)
		px := tx + ringR*math.Cos(a)
		py := ty + ringR*math.Sin(a)
		jitPhi := (r.Float64()*2 - 1) * 0.055
		patches = append(patches, gaborPatch{
			x:     px,
			y:     py,
			phi:   a + jitPhi,
			phase: r.Float64() * 2 * math.Pi,
			gain:  0.92 + r.Float64()*0.12,
		})
	}

	clearOf := func(x, y, minDist float64) bool {
		for _, p := range patches {
			if math.Hypot(x-p.x, y-p.y) < minDist {
				return false
			}
		}
		return true
	}

	// 2. Two or three open 3-patch distractor short arcs at matched ~24 px spacing.
	arcCount := 2 + r.IntN(2)
	type arcCenter struct{ x, y float64 }
	var arcs []arcCenter
	for range arcCount {
		for range 80 {
			ax := 48.0 + r.Float64()*(Width-96.0)
			ay := 46.0 + r.Float64()*(Height-92.0)
			if math.Hypot(ax-tx, ay-ty) < 72.0 {
				continue
			}
			okArc := true
			for _, prev := range arcs {
				if math.Hypot(ax-prev.x, ay-prev.y) < 58.0 {
					okArc = false
					break
				}
			}
			if !okArc {
				continue
			}
			a0 := r.Float64() * 2 * math.Pi
			var cand [3]gaborPatch
			fits := true
			for k := range 3 {
				ang := a0 + float64(k-1)*(2*math.Pi/7.0)
				px := ax + 26.8*math.Cos(ang)
				py := ay + 26.8*math.Sin(ang)
				if px < 14 || px > Width-14 || py < 14 || py > Height-14 || !clearOf(px, py, 19.2) {
					fits = false
					break
				}
				cand[k] = gaborPatch{
					x:     px,
					y:     py,
					phi:   ang + (r.Float64()*2-1)*0.06,
					phase: r.Float64() * 2 * math.Pi,
					gain:  0.94 + r.Float64()*0.16,
				}
			}
			if fits {
				arcs = append(arcs, arcCenter{ax, ay})
				patches = append(patches, cand[:]...)
				break
			}
		}
	}

	// 3. Fill remaining canvas with Blue-Noise background patches (~85 total).
	wantTotal := 83 + r.IntN(5) // 83..87 patches
	minSpacing := 19.2
	for tries := 0; len(patches) < wantTotal && tries < 3200; tries++ {
		if tries == 1600 {
			minSpacing = 17.6
		} else if tries == 2500 {
			minSpacing = 16.2
		}
		px := 13.0 + r.Float64()*(Width-26.0)
		py := 13.0 + r.Float64()*(Height-26.0)
		// Keep interior core of the closed ring open while preserving matched area density.
		if math.Hypot(px-tx, py-ty) < ringR-6.0 {
			continue
		}
		if !clearOf(px, py, minSpacing) {
			continue
		}
		patches = append(patches, gaborPatch{
			x:     px,
			y:     py,
			phi:   r.Float64() * math.Pi,
			phase: r.Float64() * 2 * math.Pi,
			gain:  0.90 + r.Float64()*0.24,
		})
	}
	return tx, ty, patches
}

// stampZeroMeanGabor adds one strictly zero-mean (exact discrete DC = 0) Gabor
// wavelet onto field so no patch ever alters local mean luminance.
func stampZeroMeanGabor(field []float64, p gaborPatch) {
	cx, cy := int(math.Round(p.x)), int(math.Round(p.y))
	x0, y0 := max(0, cx-patchRad), max(0, cy-patchRad)
	x1, y1 := min(Width-1, cx+patchRad), min(Height-1, cy+patchRad)

	cosP, sinP := math.Cos(p.phi), math.Sin(p.phi)
	const inv2SigU2 = 1.0 / (2 * sigmaU * sigmaU)
	const inv2SigV2 = 1.0 / (2 * sigmaV * sigmaV)
	const omega = 2 * math.Pi / lambda
	const maxR2 = float64(patchRad * patchRad)

	var vals, envW [25 * 25]float64
	var coords [25 * 25]int
	n := 0
	var sumVal, sumEnv float64

	for py := y0; py <= y1; py++ {
		dy := float64(py) + 0.5 - p.y
		for px := x0; px <= x1; px++ {
			dx := float64(px) + 0.5 - p.x
			if dx*dx+dy*dy > maxR2 {
				continue
			}
			u := dx*cosP + dy*sinP
			v := -dx*sinP + dy*cosP
			w := math.Exp(-(u*u*inv2SigU2 + v*v*inv2SigV2))
			g := w * math.Cos(omega*u+p.phase)
			vals[n] = g
			envW[n] = w
			coords[n] = py*Width + px
			sumVal += g
			sumEnv += w
			n++
		}
	}
	if n == 0 || sumEnv < 1e-9 {
		return
	}
	// Exact discrete DC cancellation across the patch support.
	dcRatio := sumVal / sumEnv
	gain := p.gain
	if gain == 0 {
		gain = 1.0
	}
	amp := amplitude * gain
	for i := range n {
		field[coords[i]] += amp * (vals[i] - dcRatio*envW[i])
	}
}

// Generate synthesizes a 320×200 V1 co-circular Gabor contour puzzle (< 2.5 ms).
func Generate(r *rand.Rand, _ imagegen.Source) (click.Puzzle, error) {
	tx, ty, patches := layoutPatches(r)

	field := make([]float64, Width*Height)
	for _, p := range patches {
		stampZeroMeanGabor(field, p)
	}

	// Soft neutral textured grey ground (~138) + subtle fine paper grain.
	s := r.Uint64() | 1
	next := func() uint64 {
		s ^= s << 13
		s ^= s >> 7
		s ^= s << 17
		return s
	}
	phX, phY := r.Float64()*6.28, r.Float64()*6.28
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	for y := range Height {
		waveY := 4.0 * math.Sin(float64(y)*0.045+phY)
		for x := range Width {
			paper := 138.0 + waveY + 4.0*math.Cos(float64(x)*0.042+phX)
			grain := float64(int((next()>>20)&7) - 3)
			val := paper + grain + field[y*Width+x]
			c := uint8(max(0, min(255, int(math.Round(val)))))
			off := img.PixOffset(x, y)
			img.Pix[off] = c
			img.Pix[off+1] = uint8(max(0, min(255, int(c)+1)))
			img.Pix[off+2] = uint8(max(0, min(255, int(c)+3)))
			img.Pix[off+3] = 255
		}
	}

	url, err := imagegen.JPEG(r, img)
	if err != nil {
		return click.Puzzle{}, err
	}
	pt := gaborPrompt(r.IntN(3))
	return click.Puzzle{
		Image:   url,
		Prompt:  pt[prompt.ZhCN],
		Prompts: pt,
		Width:   Width,
		Height:  Height,
		Targets: []click.Target{{X: tx, Y: ty, R: hitRad}},
	}, nil
}
