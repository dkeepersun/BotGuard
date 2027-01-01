// Package sliderorbit generates curved-orbit + coupled-angular-velocity slider
// puzzles ("slider_orbit").
//
// Unlike a horizontal 1D slider where a single row scan locates candidate gaps,
// the piece travels along a randomized quadratic Bézier orbit P(u) across the
// 320×160 canvas while simultaneously rotating by Θ(u) = θ0 + ω·u as the user
// drags the slider handle u = x / Track in [0, 1]. The piece PNG is cut in an
// asymmetric 3-tabbed medallion mask pre-rotated by -Θ(u*), and two decoy
// cutouts rotated to match Θ(u_d1) and Θ(u_d2) are placed elsewhere along the
// same orbit curve with feathered halos, defeating 1D row scans and unrotated
// template correlation while snapping upright at u*.
package sliderorbit

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"

	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
)

const (
	Width     = 320
	Height    = 160
	PieceSize = 56
	Track     = Width - PieceSize // 264 px horizontal drag range
	Tolerance = 9.5               // ±9.5 px on the 264 px slider track
	Decoys    = 2
)

// Puzzle holds the rendered images, public orbit parameters sent to the
// widget, and the secret target parameter U in [0.24, 0.90].
type Puzzle struct {
	Background string
	Piece      string
	// P0, P1, P2 are the quadratic Bézier control points for the piece center
	// in 320×160 image coordinates.
	P0, P1, P2 [2]float64
	Theta0     float64 // degrees at u = 0
	Omega      float64 // degrees swept from u = 0 to u = 1
	U          float64 // secret target parameter in (0, 1)
}

// AnswerX is the horizontal slider position in [0, Track] that aligns the
// piece at P(U) and Θ(U).
func (p Puzzle) AnswerX() float64 {
	return p.U * Track
}

// Pos returns the piece center P(u) along the quadratic Bézier orbit.
func (p Puzzle) Pos(u float64) (x, y float64) {
	om := 1 - u
	x = om*om*p.P0[0] + 2*om*u*p.P1[0] + u*u*p.P2[0]
	y = om*om*p.P0[1] + 2*om*u*p.P1[1] + u*u*p.P2[1]
	return x, y
}

// Angle returns the clockwise CSS rotation angle Θ(u) in degrees.
func (p Puzzle) Angle(u float64) float64 {
	return p.Theta0 + p.Omega*u
}

type medallionGeom struct {
	tx, ty [3]float64
	tr     [3]float64
	nx, ny float64
}

func newMedallionGeom(tabPhase float64) medallionGeom {
	angles := [3]float64{tabPhase, tabPhase + 112*math.Pi/180, tabPhase + 238*math.Pi/180}
	radii := [3]float64{6.2, 5.4, 5.8}
	dists := [3]float64{17.2, 17.0, 17.0}
	var g medallionGeom
	g.tr = radii
	for i, a := range angles {
		s, c := math.Sincos(a)
		g.tx[i], g.ty[i] = c*dists[i], s*dists[i]
	}
	ns, nc := math.Sincos(tabPhase + 176*math.Pi/180)
	g.nx, g.ny = nc*18.2, ns*18.2
	return g
}

// sd returns the signed distance (negative inside) of local offset (dx, dy)
// from an asymmetric 3-tabbed medallion centered at (0, 0) in its canonical
// upright orientation. Max radius is ~23.5 px < PieceSize/2 (28 px), so any
// rotation fits inside the 56×56 piece box without clipping.
func (g medallionGeom) sd(dx, dy float64) float64 {
	r2 := dx*dx + dy*dy
	if r2 > 34.0*34.0 {
		return 10.5
	}
	d := math.Sqrt(r2) - 18.0
	for i := range 3 {
		ux, uy := dx-g.tx[i], dy-g.ty[i]
		td := math.Sqrt(ux*ux+uy*uy) - g.tr[i]
		if td < d {
			d = td
		}
	}
	ux, uy := dx-g.nx, dy-g.ny
	nd := math.Sqrt(ux*ux+uy*uy) - 4.8
	if -nd > d {
		d = -nd
	}
	return d
}

func sampleOrbit(r *rand.Rand) (p0, p1, p2 [2]float64, theta0, omega, uStar float64, decoys [Decoys]float64) {
	const margin = 31.0
	for range 200 {
		p0 = [2]float64{margin + r.Float64()*10, margin + 6 + r.Float64()*(Height-2*(margin+6))}
		p2 = [2]float64{Width - margin - r.Float64()*10, margin + 6 + r.Float64()*(Height-2*(margin+6))}
		midX, midY := 0.5*(p0[0]+p2[0]), 0.5*(p0[1]+p2[1])
		// Push control point up or down so curve sagitta >= 28 px while staying in bounds.
		upRoom := midY - (margin + 2)
		downRoom := (Height - margin - 2) - midY
		var bulge float64
		if upRoom > downRoom {
			bulge = -(58 + r.Float64()*min(38, max(4, upRoom*1.6-58)))
		} else {
			bulge = 58 + r.Float64()*min(38, max(4, downRoom*1.6-58))
		}
		p1 = [2]float64{midX + (r.Float64()*2-1)*28, midY + bulge}

		tmp := Puzzle{P0: p0, P1: p1, P2: p2}
		inBounds := true
		for k := 0; k <= 40; k++ {
			x, y := tmp.Pos(float64(k) / 40)
			if x < margin-1 || x > Width-(margin-1) || y < margin-1 || y > Height-(margin-1) {
				inBounds = false
				break
			}
		}
		if !inBounds {
			continue
		}
		mx, my := tmp.Pos(0.5)
		sagitta := math.Hypot(mx-midX, my-midY)
		if sagitta < 26 {
			continue
		}

		// Pick 3 non-overlapping slot u parameters symmetrically in [0.22, 0.89]
		// along the orbit, then assign u* and the 2 decoys via a uniform permutation
		// so slot coordinates carry zero information about which slot is true.
		var placed []float64
		for range 120 {
			cand := 0.22 + r.Float64()*0.67
			cx, cy := tmp.Pos(cand)
			ok := true
			for _, prev := range placed {
				px, py := tmp.Pos(prev)
				if math.Hypot(cx-px, cy-py) < 51 {
					ok = false
					break
				}
			}
			if ok {
				placed = append(placed, cand)
				if len(placed) == 1+Decoys {
					break
				}
			}
		}
		if len(placed) < 1+Decoys {
			continue
		}
		perm := r.Perm(1 + Decoys)
		uStar = placed[perm[0]]
		decoys[0], decoys[1] = placed[perm[1]], placed[perm[2]]
		theta0 = math.Round((r.Float64()*320-160)*10) / 10
		mag := 65 + r.Float64()*45
		if r.IntN(2) == 0 {
			mag = -mag
		}
		omega = math.Round(mag*10) / 10
		return
	}
	// Deterministic safe fallback arc with permuted slot roles.
	p0 = [2]float64{34, 118}
	p1 = [2]float64{160, 14}
	p2 = [2]float64{286, 114}
	theta0, omega = -75, 88
	fallbackSlots := [1 + Decoys]float64{0.24, 0.56, 0.88}
	perm := r.Perm(1 + Decoys)
	uStar = fallbackSlots[perm[0]]
	decoys = [Decoys]float64{fallbackSlots[perm[1]], fallbackSlots[perm[2]]}
	return
}

func boxBlur(img *image.RGBA, rad int) *image.RGBA {
	b := img.Rect
	w, h := b.Dx(), b.Dy()
	tmp, out := image.NewRGBA(b), image.NewRGBA(b)
	for y := range h {
		var sum [3]int
		n := 0
		for k := 0; k <= min(rad, w-1); k++ {
			j := img.PixOffset(k, y)
			sum[0] += int(img.Pix[j])
			sum[1] += int(img.Pix[j+1])
			sum[2] += int(img.Pix[j+2])
			n++
		}
		for x := range w {
			i := tmp.PixOffset(x, y)
			tmp.Pix[i], tmp.Pix[i+1], tmp.Pix[i+2], tmp.Pix[i+3] = uint8(sum[0]/n), uint8(sum[1]/n), uint8(sum[2]/n), 255
			if add := x + rad + 1; add < w {
				j := img.PixOffset(add, y)
				sum[0] += int(img.Pix[j])
				sum[1] += int(img.Pix[j+1])
				sum[2] += int(img.Pix[j+2])
				n++
			}
			if sub := x - rad; sub >= 0 {
				j := img.PixOffset(sub, y)
				sum[0] -= int(img.Pix[j])
				sum[1] -= int(img.Pix[j+1])
				sum[2] -= int(img.Pix[j+2])
				n--
			}
		}
	}
	for x := range w {
		var sum [3]int
		n := 0
		for k := 0; k <= min(rad, h-1); k++ {
			j := tmp.PixOffset(x, k)
			sum[0] += int(tmp.Pix[j])
			sum[1] += int(tmp.Pix[j+1])
			sum[2] += int(tmp.Pix[j+2])
			n++
		}
		for y := range h {
			i := out.PixOffset(x, y)
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = uint8(sum[0]/n), uint8(sum[1]/n), uint8(sum[2]/n), 255
			if add := y + rad + 1; add < h {
				j := tmp.PixOffset(x, add)
				sum[0] += int(tmp.Pix[j])
				sum[1] += int(tmp.Pix[j+1])
				sum[2] += int(tmp.Pix[j+2])
				n++
			}
			if sub := y - rad; sub >= 0 {
				j := tmp.PixOffset(x, sub)
				sum[0] -= int(tmp.Pix[j])
				sum[1] -= int(tmp.Pix[j+1])
				sum[2] -= int(tmp.Pix[j+2])
				n--
			}
		}
	}
	return out
}

func sampleBilinear(img *image.RGBA, fx, fy float64) [3]float64 {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	fx = math.Max(0, math.Min(float64(w-1), fx-0.5))
	fy = math.Max(0, math.Min(float64(h-1), fy-0.5))
	x0, y0 := int(fx), int(fy)
	x1, y1 := min(x0+1, w-1), min(y0+1, h-1)
	tx, ty := fx-float64(x0), fy-float64(y0)
	i00, i10 := img.PixOffset(x0, y0), img.PixOffset(x1, y0)
	i01, i11 := img.PixOffset(x0, y1), img.PixOffset(x1, y1)
	var out [3]float64
	for c := range 3 {
		v0 := float64(img.Pix[i00+c])*(1-tx) + float64(img.Pix[i10+c])*tx
		v1 := float64(img.Pix[i01+c])*(1-tx) + float64(img.Pix[i11+c])*tx
		out[c] = v0*(1-ty) + v1*ty
	}
	return out
}

func clamp8(v float64) uint8 {
	return uint8(math.Max(0, math.Min(255, math.Round(v))))
}

// macroOrbitContrast symmetrically scores how clearly the rotated inner pattern
// (r = 8..14 px) and surrounding background structure (r = 22..32 px) distinguish
// all 3 orbit slots at their relative rotation angles Δθ without biasing which
// of the 3 slots is the true slot.
func macroOrbitContrast(img *image.RGBA, p Puzzle, decoys [Decoys]float64) float64 {
	const dirs = 12
	radii := [4]float64{8.5, 13.5, 23.0, 31.0}
	sampleRings := func(cx, cy, rotRad float64) [4][dirs][3]float64 {
		var rings [4][dirs][3]float64
		for ri, rad := range radii {
			for k := range dirs {
				a := 2*math.Pi*float64(k)/dirs + rotRad
				rings[ri][k] = sampleBilinear(img, cx+rad*math.Cos(a), cy+rad*math.Sin(a))
			}
		}
		return rings
	}
	slots := [1 + Decoys]float64{p.U, decoys[0], decoys[1]}
	var slotRings [1 + Decoys][4][dirs][3]float64
	var structSum float64
	for si, us := range slots {
		cx, cy := p.Pos(us)
		rotRad := p.Angle(us) * math.Pi / 180
		slotRings[si] = sampleRings(cx, cy, rotRad)
		for ri := range radii {
			for k := range dirs {
				next := (k + 1) % dirs
				for c := range 3 {
					structSum += math.Abs(slotRings[si][ri][k][c] - slotRings[si][ri][next][c])
				}
			}
		}
	}
	minDiff := math.Inf(1)
	for i := 0; i < len(slots); i++ {
		for j := i + 1; j < len(slots); j++ {
			var diff float64
			for ri := range radii {
				for k := range dirs {
					for c := range 3 {
						diff += math.Abs(slotRings[i][ri][k][c] - slotRings[j][ri][k][c])
					}
				}
			}
			if diff < minDiff {
				minDiff = diff
			}
		}
	}
	return minDiff + 0.10*structSum
}

var ribbonPalettes = [3][2][3]float64{
	// Coral Red + Warm Gold (mean luma ~155)
	{{230, 68, 72}, {246, 194, 66}},
	// Lake Blue + Mint Cyan (mean luma ~152)
	{{44, 122, 232}, {92, 230, 204}},
	// Rich Violet + Lemon Yellow (mean luma ~156)
	{{146, 66, 218}, {234, 218, 70}},
}

// drawOrbitLandmarks paints 3 symmetric, high-recognizability two-tone geometric
// ribbons across the 3 orbit slot centers P(u*), P(d0), P(d1) with permuted
// distinct colour pairs and orientations (~60° apart). Local variance, gradient
// energy, and draw order are permutation-symmetric across all 3 slots so bg.jpg
// alone yields <= 33.3% blind-guess information, while a human immediately sees
// which slot's two-tone ribbon connects seamlessly in colour and angle with the piece.
func drawOrbitLandmarks(r *rand.Rand, bg *image.RGBA, p Puzzle, decoys [Decoys]float64) {
	slots := [1 + Decoys]float64{p.U, decoys[0], decoys[1]}
	var centers [1 + Decoys][2]float64
	for i, u := range slots {
		centers[i][0], centers[i][1] = p.Pos(u)
	}
	palPerm := r.Perm(1 + Decoys)
	angPerm := r.Perm(1 + Decoys)
	drawOrder := r.Perm(1 + Decoys)
	baseAng := r.Float64() * math.Pi
	hw := 8.0 + r.Float64()*0.8
	halfLen := 48.0 + r.Float64()*10.0
	seg := halfLen - hw

	var slotAng [1 + Decoys]float64
	var slotFlip [1 + Decoys]bool
	for i := range slots {
		slotAng[i] = baseAng + float64(angPerm[i])*(math.Pi/3) + (r.Float64()*2-1)*(9*math.Pi/180)
		slotFlip[i] = r.IntN(2) == 1
	}

	for _, si := range drawOrder {
		cx, cy := centers[si][0], centers[si][1]
		ang := slotAng[si]
		cosA, sinA := math.Cos(ang), math.Sin(ang)
		pal := ribbonPalettes[palPerm[si]]
		c1, c2 := pal[0], pal[1]
		if slotFlip[si] {
			c1, c2 = c2, c1
		}
		rx := int(math.Ceil(math.Abs(cosA)*seg + hw + 3))
		ry := int(math.Ceil(math.Abs(sinA)*seg + hw + 3))
		x0, y0 := max(0, int(math.Floor(cx))-rx), max(0, int(math.Floor(cy))-ry)
		x1, y1 := min(Width, int(math.Ceil(cx))+rx+1), min(Height, int(math.Ceil(cy))+ry+1)

		for py := y0; py < y1; py++ {
			for px := x0; px < x1; px++ {
				dx, dy := float64(px)+0.5-cx, float64(py)+0.5-cy
				dOwn := math.Hypot(dx, dy)
				minOther := math.Inf(1)
				for oj := range centers {
					if oj == si {
						continue
					}
					d := math.Hypot(float64(px)+0.5-centers[oj][0], float64(py)+0.5-centers[oj][1])
					if d < minOther {
						minOther = d
					}
				}
				if minOther-dOwn <= -2.0 {
					continue
				}
				voronoiFade := math.Max(0, math.Min(1, (minOther-dOwn+2.0)/6.0))

				along := dx*cosA + dy*sinA
				across := -dx*sinA + dy*cosA
				clamped := math.Max(-seg, math.Min(seg, along))
				dist := math.Hypot(along-clamped, across) - hw
				if dist > 1.4 {
					continue
				}

				off := bg.PixOffset(px, py)
				if dist > 0 {
					// Subtle dark anti-aliased edge outline so the ribbon pops cleanly on bright backgrounds.
					edgeAlpha := 0.40 * math.Max(0, 1-dist/1.4) * voronoiFade
					for c, rimV := range [3]float64{26, 30, 38} {
						bg.Pix[off+c] = clamp8((1-edgeAlpha)*float64(bg.Pix[off+c]) + edgeAlpha*rimV)
					}
					continue
				}

				fillCov := math.Max(0, math.Min(1, 0.5-dist))
				split := math.Max(0, math.Min(1, 0.5+across/1.1))
				seam := math.Max(0, 1-math.Abs(across)/0.85)
				alpha := 0.86 * fillCov * voronoiFade
				for c := range 3 {
					col := (1-split)*c1[c] + split*c2[c]
					col = math.Min(255, col+22*seam)
					bg.Pix[off+c] = clamp8((1-alpha)*float64(bg.Pix[off+c]) + alpha*col)
				}
			}
		}
	}
}

// Generate creates a slider_orbit challenge.
func Generate(r *rand.Rand, src imagegen.Source) (Puzzle, error) {
	bg, _ := src.Background(r, Width, Height)
	p0, p1, p2, theta0, omega, uStar, decoys := sampleOrbit(r)
	p := Puzzle{P0: p0, P1: p1, P2: p2, Theta0: theta0, Omega: omega, U: uStar}
	bestScore := macroOrbitContrast(bg, p, decoys)
	for range 5 {
		cp0, cp1, cp2, ct0, com, cu, cdec := sampleOrbit(r)
		cp := Puzzle{P0: cp0, P1: cp1, P2: cp2, Theta0: ct0, Omega: com, U: cu}
		if sc := macroOrbitContrast(bg, cp, cdec); sc > bestScore {
			bestScore = sc
			p, uStar, decoys = cp, cu, cdec
		}
	}
	med := newMedallionGeom(r.Float64() * 2 * math.Pi)

	// Ambient pre-landmark blur fills empty cutout cavities and 5.0 px seam halos
	// cleanly without ghosting ribbons or leaking true-slot identity onto bg.jpg.
	bgAmbient := boxBlur(bg, 7)
	drawOrbitLandmarks(r, bg, p, decoys)

	orig := image.NewRGBA(bg.Rect)
	copy(orig.Pix, bg.Pix)
	origSoft := boxBlur(orig, 3)

	sx, sy := p.Pos(uStar)
	thetaStar := p.Angle(uStar) * math.Pi / 180

	// 1. Symmetrically feather a 5.0 px ambient halo around ALL 3 orientation-matched
	// slots (true + 2 decoys) rotated by Δθ = Θ(u_slot) - Θ(u*), so all 3 cutouts
	// match the spinning 3-tabbed silhouette, carry an identical 8.2 px (3.2 + 5.0 px)
	// cross-seam buffer, and exhibit identical outer variance & gradient energy on bg.jpg.
	const (
		boxRad    = 36
		rimWidth  = 3.2
		haloWidth = 5.0
	)
	var decoyAngles [Decoys]float64
	for di, ud := range decoys {
		decoyAngles[di] = (p.Angle(ud) - p.Angle(uStar)) * math.Pi / 180
	}
	slots := [1 + Decoys]float64{uStar, decoys[0], decoys[1]}
	slotAngles := [1 + Decoys]float64{0, decoyAngles[0], decoyAngles[1]}
	haloPeak := 0.56 + r.Float64()*0.08
	for _, si := range r.Perm(1 + Decoys) {
		cx, cy := p.Pos(slots[si])
		deltaRad := slotAngles[si]
		cosD, sinD := math.Cos(deltaRad), math.Sin(deltaRad)
		x0, y0 := max(0, int(cx)-boxRad), max(0, int(cy)-boxRad)
		x1, y1 := min(Width, int(cx)+boxRad+1), min(Height, int(cy)+boxRad+1)
		for py := y0; py < y1; py++ {
			for px := x0; px < x1; px++ {
				lx, ly := float64(px)+0.5-cx, float64(py)+0.5-cy
				ux := lx*cosD + ly*sinD
				uy := -lx*sinD + ly*cosD
				sd := med.sd(ux, uy)
				if sd <= 0 || sd > haloWidth {
					continue
				}
				off := bg.PixOffset(px, py)
				u := (haloWidth - sd) / haloWidth
				alpha := haloPeak * math.Sin(0.5*math.Pi*u)
				for c := range 3 {
					bg.Pix[off+c] = clamp8((1-alpha)*float64(bg.Pix[off+c]) + alpha*float64(bgAmbient.Pix[off+c]))
				}
			}
		}
	}

	// 2. Render the 56×56 straight-alpha NRGBA piece PNG pre-rotated by -Θ(u*)
	// with hue-preserving common-mode gain/offset so CSS rotate(+Θ(u*)) restores
	// seamless world alignment and natural colour matching at P(u*).
	baseGain := 0.94 + r.Float64()*0.12
	baseOff := r.Float64()*12 - 6
	var gain, offset [3]float64
	for c := range gain {
		gain[c] = baseGain + (r.Float64()*2-1)*0.02
		offset[c] = baseOff + (r.Float64()*2-1)*2.0
	}
	sheenAng := r.Float64() * 2 * math.Pi
	sheenX, sheenY := math.Cos(sheenAng), math.Sin(sheenAng)
	cosS, sinS := math.Cos(thetaStar), math.Sin(thetaStar)
	half := float64(PieceSize) / 2
	piece := image.NewNRGBA(image.Rect(0, 0, PieceSize, PieceSize))

	for py := range PieceSize {
		for px := range PieceSize {
			// Local piece coordinates; rotating by +thetaStar maps to world offset at u*.
			lx, ly := float64(px)+0.5-half, float64(py)+0.5-half
			wx := lx*cosS - ly*sinS
			wy := lx*sinS + ly*cosS
			sd := med.sd(wx, wy)
			if sd > 0.6 {
				continue
			}
			cov := math.Max(0, math.Min(1, 0.5-sd))
			inDepth := math.Max(0, -sd)
			t := 0.0
			if inDepth < rimWidth {
				t = (rimWidth - inDepth) / rimWidth
			}
			rawRGB := sampleBilinear(orig, sx+wx, sy+wy)
			softRGB := sampleBilinear(origSoft, sx+wx, sy+wy)
			ambRGB := sampleBilinear(bgAmbient, sx+wx, sy+wy)
			sheen := 6.0 * (lx*sheenX + ly*sheenY) / half
			j := piece.PixOffset(px, py)
			for c := range 3 {
				rimRGB := 0.45*softRGB[c] + 0.55*ambRGB[c]
				mix := 0.68 * t
				v := (1-mix)*rawRGB[c] + mix*rimRGB
				v = v*gain[c] + offset[c] + sheen + (r.Float64()*2-1)*3.5
				if inDepth < 1.35 {
					v = v*0.65 + 255*0.35
				} else if t > 0 {
					v = v*(1-0.16*t) + 255*(0.16*t)
				}
				piece.Pix[j+c] = clamp8(v)
			}
			piece.Pix[j+3] = clamp8(255 * cov)
		}
	}

	// 3. Draw a subtle dashed orbit guide track along P(u) before cutting slots
	// so users immediately see the curved trajectory without obscuring background structure.
	for step := 0; step <= 52; step++ {
		if (step/2)%2 == 1 {
			continue
		}
		gx, gy := p.Pos(float64(step) / 52)
		ix, iy := int(math.Round(gx)), int(math.Round(gy))
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				if px, py := ix+dx, iy+dy; px >= 0 && py >= 0 && px < Width && py < Height {
					imagegen.Blend(bg, px, py, color.RGBA{255, 255, 255, 255}, 0.28)
				}
			}
		}
	}

	// 4. Symmetrically roughen outer rims and carve all 3 cutouts in random
	// permutation order with a crisp 3D inset shadow bevel (inDepth 1.4..4.8 px)
	// and a matte surround-balanced core (r <= 13 px). Matching core mean luma to
	// the r = 26 px surround neutralizes unrotated radial-contrast scanners while
	// keeping all 3 slots 100% permutation-symmetric (<= 33.3% on bg.jpg).
	soft := boxBlur(bg, 3)
	matteBase := 0.58 + r.Float64()*0.08
	for _, si := range r.Perm(1 + Decoys) {
		cx, cy := p.Pos(slots[si])
		deltaRad := slotAngles[si]
		var outSum [3]float64
		var outN int
		for k := range 24 {
			a := 2 * math.Pi * float64(k) / 24
			ox, oy := int(math.Round(cx+26*math.Cos(a))), int(math.Round(cy+26*math.Sin(a)))
			if ox >= 0 && oy >= 0 && ox < Width && oy < Height {
				oi := bg.PixOffset(ox, oy)
				outSum[0] += float64(bg.Pix[oi])
				outSum[1] += float64(bg.Pix[oi+1])
				outSum[2] += float64(bg.Pix[oi+2])
				outN++
			}
		}
		outLuma := 128.0
		if outN > 0 {
			outLuma = (0.299*outSum[0] + 0.587*outSum[1] + 0.114*outSum[2]) / float64(outN)
		}
		matteGrey := clamp8(outLuma)
		matteCol := color.RGBA{matteGrey, matteGrey, matteGrey, 255}
		slotMatte := matteBase + (r.Float64()*2-1)*0.025
		cosD, sinD := math.Cos(deltaRad), math.Sin(deltaRad)
		phi := r.Float64() * 2 * math.Pi
		cosP, sinP := math.Cos(phi), math.Sin(phi)
		x0, y0 := max(0, int(cx)-boxRad), max(0, int(cy)-boxRad)
		x1, y1 := min(Width, int(cx)+boxRad+1), min(Height, int(cy)+boxRad+1)
		for py := y0; py < y1; py++ {
			for px := x0; px < x1; px++ {
				lx, ly := float64(px)+0.5-cx, float64(py)+0.5-cy
				ux := lx*cosD + ly*sinD
				uy := -lx*sinD + ly*cosD
				sd := med.sd(ux, uy)
				if sd > rimWidth {
					continue
				}
				i := bg.PixOffset(px, py)
				if sd > 0 {
					t := (rimWidth - sd) / rimWidth
					st := math.Sqrt(t)
					mix := 0.72 * st
					norm := math.Max(1, math.Hypot(lx, ly))
					shade := 10.0 * st * (lx*cosP + ly*sinP) / norm
					jit := 3 + int(6*t)
					for c := range 3 {
						v := (1-mix)*float64(bg.Pix[i+c]) + mix*float64(soft.Pix[i+c]) + shade + float64(r.IntN(2*jit+1)-jit)
						bg.Pix[i+c] = clamp8(v)
					}
					continue
				}
				// Inside cutout: base on ambient pre-landmark blur so empty cavities
				// neither ghost the ribbon nor leak true-slot colour/angle on bg.jpg.
				copy(bg.Pix[i:i+3], bgAmbient.Pix[i:i+3])
				inDepth := -sd
				if inDepth < 1.35 {
					imagegen.Blend(bg, px, py, color.RGBA{255, 255, 255, 255}, 0.62)
					continue
				}
				m := slotMatte + (r.Float64()*2-1)*0.03
				imagegen.Blend(bg, px, py, matteCol, m)
				if inDepth < 4.8 {
					bevel := 0.44 * (1 - (inDepth-1.35)/3.45)
					imagegen.Blend(bg, px, py, color.RGBA{12, 15, 22, 255}, bevel)
				}
			}
		}
	}

	var jb, pb bytes.Buffer
	if err := jpeg.Encode(&jb, bg, &jpeg.Options{Quality: 64 + r.IntN(18)}); err != nil {
		return Puzzle{}, err
	}
	if err := png.Encode(&pb, piece); err != nil {
		return Puzzle{}, err
	}
	p.Background = imagegen.DataURL("image/jpeg", jb.Bytes())
	p.Piece = imagegen.DataURL("image/png", pb.Bytes())
	return p, nil
}
