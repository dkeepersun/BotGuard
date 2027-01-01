// Package gaborpop generates System-1 1-Tap V1 co-circular Gabor contour
// integration challenges ("gabor_pop").
//
// Each 320×200 static puzzle (< 2.5 ms pure Go) places ~85 strictly zero-mean
// (DC-subtracted), random-carrier-phase ψ ∈ [0, 2π) Gabor wavelets across a
// soft textured neutral grey canvas at uniform spatial density (including an
// interior non-aligned background wavelet inside the target loop and 4 open
// half-arc distractors). At a random (x, y) location, 7–8 wavelets align
// tangentially around a 360° closed ring/oval, evoking vivid V1 horizontal-
// association closed-contour pop-out while local luminance mean, RMS contrast,
// annulus-vs-core energy, and unclosed radial-gradient sums stay camouflaged.
package gaborpop

import (
	"image"
	"math"
	"math/rand/v2"
	"sync"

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
	gain  float64 // per-patch contrast multiplier around 1.0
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
	tx = 54.0 + r.Float64()*(Width-108.0)
	ty = 48.0 + r.Float64()*(Height-96.0)

	// Closed 360° target ring with randomized radius [22.0, 32.5] and subtle
	// oval aspect so every wavelet links tangentially head-to-tail in V1.
	ringR := 22.0 + r.Float64()*10.5
	ringCount := 7
	if ringR >= 27.0 {
		ringCount = 8
	}
	aspect := 1.04 + r.Float64()*0.08
	if r.IntN(2) == 0 {
		aspect = 1.0 / aspect
	}
	ovalRot := r.Float64() * math.Pi
	cosO, sinO := math.Cos(ovalRot), math.Sin(ovalRot)
	rx, ry := ringR*aspect, ringR/aspect
	baseAng := r.Float64() * 2 * math.Pi

	patches = make([]gaborPatch, 0, 90)
	for k := range ringCount {
		a := baseAng + 2*math.Pi*float64(k)/float64(ringCount)
		sa, ca := math.Sincos(a)
		lx, ly := rx*ca, ry*sa
		px := tx + lx*cosO - ly*sinO
		py := ty + lx*sinO + ly*cosO
		// Exact tangent vector (-rx*sin(a), ry*cos(a)) rotated by ovalRot;
		// normal phi is perpendicular to tangent so stripes run along the curve.
		txVec := -rx*sa*cosO - ry*ca*sinO
		tyVec := -rx*sa*sinO + ry*ca*cosO
		normPhi := math.Atan2(tyVec, txVec) - math.Pi*0.5
		jitPhi := (r.Float64()*2 - 1) * 0.05
		patches = append(patches, gaborPatch{
			x:     px,
			y:     py,
			phi:   normPhi + jitPhi,
			phase: r.Float64() * 2 * math.Pi,
			gain:  0.88 + r.Float64()*0.09,
		})
	}

	// Place 1 randomly-oriented background patch near the interior of the ring
	// (well clear of the perimeter wavelets) to match Blue-Noise core energy
	// and eliminate any annulus-minus-core variance void.
	inAng := r.Float64() * 2 * math.Pi
	inDist := r.Float64() * 4.2
	patches = append(patches, gaborPatch{
		x:     tx + inDist*math.Cos(inAng),
		y:     ty + inDist*math.Sin(inAng),
		phi:   r.Float64() * math.Pi,
		phase: r.Float64() * 2 * math.Pi,
		gain:  1.02 + r.Float64()*0.14,
	})

	clearOf := func(x, y, minDist float64) bool {
		for _, p := range patches {
			if math.Hypot(x-p.x, y-p.y) < minDist {
				return false
			}
		}
		return true
	}

	// Place 4 open half-arc distractors (4–5 patches spanning <= 170°, clearly
	// open on one entire side so humans never mistake them for a closed circle,
	// while carrying higher radial-gradient energy than fixed-annulus Hough).
	type arcCenter struct{ x, y float64 }
	var arcs []arcCenter
	for range 4 {
		for range 100 {
			ax := 46.0 + r.Float64()*(Width-92.0)
			ay := 44.0 + r.Float64()*(Height-88.0)
			if math.Hypot(ax-tx, ay-ty) < 68.0 {
				continue
			}
			okArc := true
			for _, prev := range arcs {
				if math.Hypot(ax-prev.x, ay-prev.y) < 54.0 {
					okArc = false
					break
				}
			}
			if !okArc {
				continue
			}
			a0 := r.Float64() * 2 * math.Pi
			arcR := 25.5 + r.Float64()*3.5
			const nArc = 4
			var cand [nArc]gaborPatch
			fits := true
			// Span ~155° (open half-arc C, missing > 200° of closure!).
			step := (155.0 * math.Pi / 180.0) / float64(nArc-1)
			for k := range nArc {
				ang := a0 + (float64(k)-1.5)*step
				px := ax + arcR*math.Cos(ang)
				py := ay + arcR*math.Sin(ang)
				if px < 13 || px > Width-13 || py < 13 || py > Height-13 || !clearOf(px, py, 17.8) {
					fits = false
					break
				}
				cand[k] = gaborPatch{
					x:     px,
					y:     py,
					phi:   ang + (r.Float64()*2-1)*0.06,
					phase: r.Float64() * 2 * math.Pi,
					gain:  1.15 + r.Float64()*0.12,
				}
			}
			if fits {
				arcs = append(arcs, arcCenter{ax, ay})
				patches = append(patches, cand[:]...)
				break
			}
		}
	}

	// Fill remaining canvas with Blue-Noise background patches (~85 total).
	wantTotal := 84 + r.IntN(5)
	minSpacing := 18.6
	for tries := 0; len(patches) < wantTotal && tries < 3400; tries++ {
		if tries == 1600 {
			minSpacing = 17.2
		} else if tries == 2500 {
			minSpacing = 15.8
		}
		px := 13.0 + r.Float64()*(Width-26.0)
		py := 13.0 + r.Float64()*(Height-26.0)
		if !clearOf(px, py, minSpacing) {
			continue
		}
		patches = append(patches, gaborPatch{
			x:     px,
			y:     py,
			phi:   r.Float64() * math.Pi,
			phase: r.Float64() * 2 * math.Pi,
			gain:  0.92 + r.Float64()*0.24,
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

var fieldPool = sync.Pool{New: func() any { return &[Width * Height]float64{} }}

// Generate synthesizes a 320×200 V1 co-circular Gabor contour puzzle (< 2.5 ms).
func Generate(r *rand.Rand, _ imagegen.Source) (click.Puzzle, error) {
	tx, ty, patches := layoutPatches(r)

	field := fieldPool.Get().(*[Width * Height]float64)
	defer fieldPool.Put(field)
	clear(field[:])
	for _, p := range patches {
		stampZeroMeanGabor(field[:], p)
	}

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
