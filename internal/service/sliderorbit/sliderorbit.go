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
	Tolerance = 7.0               // ±7 px on the 264 px slider track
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

		// Pick u* and 2 non-overlapping decoy u parameters along the orbit.
		uStar = 0.25 + r.Float64()*0.63
		sx, sy := tmp.Pos(uStar)
		var placed []float64
		for range 80 {
			cand := 0.20 + r.Float64()*0.72
			cx, cy := tmp.Pos(cand)
			if math.Hypot(cx-sx, cy-sy) < 52 {
				continue
			}
			ok := true
			for _, prev := range placed {
				px, py := tmp.Pos(prev)
				if math.Hypot(cx-px, cy-py) < 50 {
					ok = false
					break
				}
			}
			if ok {
				placed = append(placed, cand)
				if len(placed) == Decoys {
					break
				}
			}
		}
		if len(placed) < Decoys {
			continue
		}
		theta0 = math.Round((r.Float64()*320-160)*10) / 10
		mag := 65 + r.Float64()*45
		if r.IntN(2) == 0 {
			mag = -mag
		}
		omega = math.Round(mag*10) / 10
		decoys[0], decoys[1] = placed[0], placed[1]
		return
	}
	// Deterministic safe fallback arc.
	p0 = [2]float64{34, 118}
	p1 = [2]float64{160, 14}
	p2 = [2]float64{286, 114}
	theta0, omega = -75, 88
	uStar = 0.62
	decoys = [Decoys]float64{0.24, 0.88}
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
	fx = math.Max(0, math.Min(float64(w-1), fx))
	fy = math.Max(0, math.Min(float64(h-1), fy))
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

// macroOrbitContrast scores how clearly the macro colour-block structure
// outside the 9.5 px feathered halo distinguishes the true slot P(uStar) from
// the orientation-matched decoy P(d0) (quadrant hue/structure contrast) while
// keeping scalar ring luminance balanced so 1D ring-luma probes cannot rank them.
func macroOrbitContrast(img *image.RGBA, p Puzzle, d0 float64) float64 {
	quadRGB := func(cx, cy float64) ([4][3]float64, float64) {
		var q [4][3]float64
		var qn [4]float64
		var lumaSum, n float64
		for _, rad := range [2]float64{31.0, 38.0} {
			for k := range 16 {
				a := 2 * math.Pi * float64(k) / 16
				px := int(math.Round(cx + rad*math.Cos(a)))
				py := int(math.Round(cy + rad*math.Sin(a)))
				if px < 0 || py < 0 || px >= Width || py >= Height {
					continue
				}
				qi := k / 4
				i := img.PixOffset(px, py)
				r0, g0, b0 := float64(img.Pix[i]), float64(img.Pix[i+1]), float64(img.Pix[i+2])
				q[qi][0] += r0
				q[qi][1] += g0
				q[qi][2] += b0
				qn[qi]++
				lumaSum += 0.299*r0 + 0.587*g0 + 0.114*b0
				n++
			}
		}
		for qi := range 4 {
			if qn[qi] > 0 {
				q[qi][0] /= qn[qi]
				q[qi][1] /= qn[qi]
				q[qi][2] /= qn[qi]
			}
		}
		if n == 0 {
			return q, 128
		}
		return q, lumaSum / n
	}
	sx, sy := p.Pos(p.U)
	dx, dy := p.Pos(d0)
	qTrue, lTrue := quadRGB(sx, sy)
	qDecoy, lDecoy := quadRGB(dx, dy)
	var patternDiff, structTrue float64
	for qi := range 4 {
		next := (qi + 1) & 3
		for c := range 3 {
			patternDiff += math.Abs((qTrue[qi][c] - lTrue) - (qDecoy[qi][c] - lDecoy))
			structTrue += math.Abs(qTrue[qi][c] - qTrue[next][c])
		}
	}
	return patternDiff + 0.35*structTrue - 1.6*math.Abs(lTrue-lDecoy)
}

// Generate creates a slider_orbit challenge.
func Generate(r *rand.Rand, src imagegen.Source) (Puzzle, error) {
	bg, _ := src.Background(r, Width, Height)
	p0, p1, p2, theta0, omega, uStar, decoys := sampleOrbit(r)
	p := Puzzle{P0: p0, P1: p1, P2: p2, Theta0: theta0, Omega: omega, U: uStar}
	bestScore := macroOrbitContrast(bg, p, decoys[0])
	for range 5 {
		cp0, cp1, cp2, ct0, com, cu, cdec := sampleOrbit(r)
		cp := Puzzle{P0: cp0, P1: cp1, P2: cp2, Theta0: ct0, Omega: com, U: cu}
		if sc := macroOrbitContrast(bg, cp, cdec[0]); sc > bestScore {
			bestScore = sc
			p, uStar, decoys = cp, cu, cdec
		}
	}
	med := newMedallionGeom(r.Float64() * 2 * math.Pi)

	orig := image.NewRGBA(bg.Rect)
	copy(orig.Pix, bg.Pix)
	origSoft := boxBlur(orig, 3)

	sx, sy := p.Pos(uStar)
	thetaStar := p.Angle(uStar) * math.Pi / 180

	// 1. Copy rotated true-slot interior + 7 px feathered halo onto each decoy
	// along the orbit, rotated by Δθ = Θ(u_decoy) - Θ(u*) so the spinning piece
	// physically matches each decoy cutout's orientation as it passes over it.
	const (
		boxRad    = 36
		rimWidth  = 7.0
		haloWidth = 9.5
	)
	haloPeak := 0.42 + r.Float64()*0.08
	var decoyAngles [Decoys]float64
	for di, ud := range decoys {
		ang := (p.Angle(ud) - p.Angle(uStar)) * math.Pi / 180
		// Offset one decoy's orientation so its 3 tabs visibly clash as the
		// piece passes over it (instant cue for humans), while keeping the
		// other decoy orientation-matched to defeat rotational template matching.
		if di == 1 {
			ang += (85 + r.Float64()*55) * math.Pi / 180
		}
		decoyAngles[di] = ang
	}
	for di, ud := range decoys {
		dxCenter, dyCenter := p.Pos(ud)
		deltaRad := decoyAngles[di]
		cosD, sinD := math.Cos(deltaRad), math.Sin(deltaRad)
		x0, y0 := max(0, int(dxCenter)-boxRad), max(0, int(dyCenter)-boxRad)
		x1, y1 := min(Width, int(dxCenter)+boxRad+1), min(Height, int(dyCenter)+boxRad+1)
		for py := y0; py < y1; py++ {
			for px := x0; px < x1; px++ {
				lx, ly := float64(px)+0.5-dxCenter, float64(py)+0.5-dyCenter
				// Rotate backwards by deltaRad into true-slot world frame.
				ux := lx*cosD + ly*sinD
				uy := -lx*sinD + ly*cosD
				sd := med.sd(ux, uy)
				if sd > haloWidth {
					continue
				}
				di := bg.PixOffset(px, py)
				if sd <= 0 {
					rgb := sampleBilinear(orig, sx+ux, sy+uy)
					bg.Pix[di], bg.Pix[di+1], bg.Pix[di+2] = clamp8(rgb[0]), clamp8(rgb[1]), clamp8(rgb[2])
					continue
				}
				u := (haloWidth - sd) / haloWidth
				alpha := haloPeak * math.Sin(0.5*math.Pi*u)
				rgb := sampleBilinear(origSoft, sx+ux, sy+uy)
				for c := range 3 {
					bg.Pix[di+c] = clamp8((1-alpha)*float64(bg.Pix[di+c]) + alpha*rgb[c])
				}
			}
		}
	}

	// 2. Render the 56×56 piece PNG pre-rotated by -Θ(u*) so CSS rotate(+Θ(u*))
	// restores it to exact world alignment at P(u*).
	var gain, offset [3]float64
	for c := range gain {
		gain[c] = 0.88 + r.Float64()*0.24
		offset[c] = r.Float64()*26 - 13
	}
	sheenAng := r.Float64() * 2 * math.Pi
	sheenX, sheenY := math.Cos(sheenAng), math.Sin(sheenAng)
	cosS, sinS := math.Cos(thetaStar), math.Sin(thetaStar)
	half := float64(PieceSize) / 2
	piece := image.NewRGBA(image.Rect(0, 0, PieceSize, PieceSize))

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
			sheen := 12.0 * (lx*sheenX + ly*sheenY) / half
			j := piece.PixOffset(px, py)
			for c := range 3 {
				mix := 0.68 * t
				v := (1-mix)*rawRGB[c] + mix*softRGB[c]
				v = v*gain[c] + offset[c] + sheen + float64(r.IntN(15)-7)
				if inDepth < 1.35 {
					v = v*0.35 + 255*0.65
				} else if t > 0 {
					v = v*(1-0.22*t) + 255*(0.22*t)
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

	// 4. Roughen outer rims and carve/frost all 3 cutouts (true + 2 decoys).
	soft := boxBlur(bg, 3)
	frosted := r.IntN(2) == 0
	depth := 0.48 + r.Float64()*0.10
	if frosted {
		depth = 0.36 + r.Float64()*0.14
	}
	slots := [1 + Decoys]float64{uStar, decoys[0], decoys[1]}
	slotAngles := [1 + Decoys]float64{0, decoyAngles[0], decoyAngles[1]}
	for si, us := range slots {
		cx, cy := p.Pos(us)
		deltaRad := slotAngles[si]
		slotDepth := depth
		if si > 0 {
			slotDepth = math.Min(0.66, depth+0.05+r.Float64()*0.05)
		}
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
					shade := 12.0 * st * (lx*cosP + ly*sinP) / norm
					jit := 4 + int(7*t)
					for c := range 3 {
						v := (1-mix)*float64(bg.Pix[i+c]) + mix*float64(soft.Pix[i+c]) + shade + float64(r.IntN(2*jit+1)-jit)
						bg.Pix[i+c] = clamp8(v)
					}
					continue
				}
				// Inside cutout.
				inDepth := -sd
				if inDepth < 1.3 {
					a := 0.45
					if frosted {
						a = 0.65
					}
					imagegen.Blend(bg, px, py, color.RGBA{255, 255, 255, 255}, a)
					continue
				}
				d := slotDepth + (r.Float64()*2-1)*0.05
				if frosted {
					copy(bg.Pix[i:i+3], soft.Pix[i:i+3])
					imagegen.Blend(bg, px, py, color.RGBA{255, 255, 255, 255}, d)
				} else {
					imagegen.Blend(bg, px, py, color.RGBA{0, 0, 0, 255}, d)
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
