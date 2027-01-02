// Package shadowanomaly generates System-1 1-Tap 3D cast-shadow inconsistency
// challenges ("shadow_anomaly").
//
// A 320×200 pure-Go analytic ray-cast tabletop scene (< 4 ms) displays a
// clearly visible glowing sun sphere in the upper-left or upper-right sky
// above a perspective checkerboard studio table holding 6–7 colourful 3D
// solids. Surface diffuse and specular lighting on EVERY solid strictly obeys
// the true sun position, and 5–6 solids cast normal backlit ground shadows
// away from the sun — except 1 target solid whose ground shadow azimuth is
// rotated 135°–180° backward toward the sun. Human visual cortex detects
// global illumination-shadow violations pre-attentively within ~0.8 s.
package shadowanomaly

import (
	"fmt"
	"image"
	"math"
	"math/rand/v2"

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width  = 320
	Height = 200

	minUniqueFakeShadowPx = 115
)

var cameraEye = vec3{0, 2.90, -4.35}

const (
	shapeSphere = iota
	shapeCylinder
	shapeCube
	shapeCone
)

var palette = [][3]float64{
	{0.90, 0.24, 0.26}, // coral red
	{0.20, 0.48, 0.90}, // cobalt blue
	{0.18, 0.68, 0.38}, // emerald green
	{0.95, 0.72, 0.14}, // amber gold
	{0.62, 0.30, 0.84}, // violet
	{0.14, 0.70, 0.74}, // teal
	{0.92, 0.46, 0.16}, // tangerine
}

type vec3 struct{ x, y, z float64 }

func vAdd(a, b vec3) vec3           { return vec3{a.x + b.x, a.y + b.y, a.z + b.z} }
func vSub(a, b vec3) vec3           { return vec3{a.x - b.x, a.y - b.y, a.z - b.z} }
func vScale(a vec3, s float64) vec3 { return vec3{a.x * s, a.y * s, a.z * s} }
func vDot(a, b vec3) float64        { return a.x*b.x + a.y*b.y + a.z*b.z }
func vCross(a, b vec3) vec3 {
	return vec3{a.y*b.z - a.z*b.y, a.z*b.x - a.x*b.z, a.x*b.y - a.y*b.x}
}
func vNorm(a vec3) vec3 {
	l := math.Sqrt(vDot(a, a))
	if l < 1e-12 {
		return vec3{0, 1, 0}
	}
	return vec3{a.x / l, a.y / l, a.z / l}
}

type solid struct {
	shape      int
	color      int
	center     vec3
	cosY, sinY float64
	rad, hh    float64
	boundR     float64
	texPhase   float64
	// Ground shadow ray direction (towards light for normal solids; rotated
	// 135°..180° in XZ azimuth for solid 0, the anomalous target).
	shadDir vec3
	// Precomputed 2D screen AABB [px0, px1] × [py0, py1] and tabletop shadow XZ AABB.
	px0, px1, py0, py1 int
	sx0, sx1, sz0, sz1 float64
}

func (s *solid) intersect(ro, rd vec3) (t float64, worldN, localHit vec3, hit bool) {
	oc := vSub(ro, s.center)
	b := vDot(oc, rd)
	c := vDot(oc, oc) - s.boundR*s.boundR
	if c > 0 && b > 0 {
		return 0, vec3{}, vec3{}, false
	}
	if b*b-c < 0 {
		return 0, vec3{}, vec3{}, false
	}

	// Upright local coordinates (yaw rotation around Y only).
	lo := vec3{oc.x*s.cosY - oc.z*s.sinY, oc.y, oc.x*s.sinY + oc.z*s.cosY}
	ld := vec3{rd.x*s.cosY - rd.z*s.sinY, rd.y, rd.x*s.sinY + rd.z*s.cosY}
	bestT := math.MaxFloat64
	var bestN vec3

	switch s.shape {
	case shapeSphere:
		B := vDot(lo, ld)
		C := vDot(lo, lo) - s.rad*s.rad
		disc := B*B - C
		if disc < 0 {
			return 0, vec3{}, vec3{}, false
		}
		sq := math.Sqrt(disc)
		t0 := -B - sq
		if t0 < 1e-3 {
			t0 = -B + sq
		}
		if t0 < 1e-3 {
			return 0, vec3{}, vec3{}, false
		}
		bestT = t0
		p := vAdd(lo, vScale(ld, bestT))
		bestN = vScale(p, 1.0/s.rad)

	case shapeCylinder:
		A := ld.x*ld.x + ld.z*ld.z
		if A > 1e-9 {
			B := lo.x*ld.x + lo.z*ld.z
			C := lo.x*lo.x + lo.z*lo.z - s.rad*s.rad
			if disc := B*B - A*C; disc >= 0 {
				sq := math.Sqrt(disc)
				for _, cand := range [2]float64{(-B - sq) / A, (-B + sq) / A} {
					if cand > 1e-3 && cand < bestT {
						y := lo.y + cand*ld.y
						if math.Abs(y) <= s.hh {
							bestT = cand
							bestN = vec3{(lo.x + cand*ld.x) / s.rad, 0, (lo.z + cand*ld.z) / s.rad}
						}
					}
				}
			}
		}
		if math.Abs(ld.y) > 1e-9 {
			for _, sgn := range [2]float64{-1, 1} {
				cand := (sgn*s.hh - lo.y) / ld.y
				if cand > 1e-3 && cand < bestT {
					px, pz := lo.x+cand*ld.x, lo.z+cand*ld.z
					if px*px+pz*pz <= s.rad*s.rad {
						bestT = cand
						bestN = vec3{0, sgn, 0}
					}
				}
			}
		}

	case shapeCube:
		tMin, tMax := 1e-3, bestT
		var nEnter vec3
		axes := [3][3]float64{
			{lo.x, ld.x, s.rad},
			{lo.y, ld.y, s.hh},
			{lo.z, ld.z, s.rad},
		}
		norms := [3]vec3{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}
		for a := range 3 {
			o, d, half := axes[a][0], axes[a][1], axes[a][2]
			if math.Abs(d) < 1e-9 {
				if math.Abs(o) > half {
					return 0, vec3{}, vec3{}, false
				}
				continue
			}
			t1, t2 := (-half-o)/d, (half-o)/d
			n1 := vScale(norms[a], -1)
			if t1 > t2 {
				t1, t2 = t2, t1
				n1 = norms[a]
			}
			if t1 > tMin {
				tMin = t1
				nEnter = n1
			}
			if t2 < tMax {
				tMax = t2
			}
			if tMin > tMax {
				return 0, vec3{}, vec3{}, false
			}
		}
		if tMin < bestT && (nEnter != (vec3{})) {
			bestT = tMin
			bestN = nEnter
		}

	case shapeCone:
		k := s.rad / (2 * s.hh)
		k2 := k * k
		ym := s.hh - lo.y
		A := ld.x*ld.x + ld.z*ld.z - k2*ld.y*ld.y
		B := lo.x*ld.x + lo.z*ld.z + k2*ym*ld.y
		C := lo.x*lo.x + lo.z*lo.z - k2*ym*ym
		if math.Abs(A) > 1e-9 {
			if disc := B*B - A*C; disc >= 0 {
				sq := math.Sqrt(disc)
				for _, cand := range [2]float64{(-B - sq) / A, (-B + sq) / A} {
					if cand > 1e-3 && cand < bestT {
						py := lo.y + cand*ld.y
						if py >= -s.hh && py <= s.hh {
							px, pz := lo.x+cand*ld.x, lo.z+cand*ld.z
							rr := math.Hypot(px, pz)
							if rr > 1e-6 {
								bestT = cand
								bestN = vNorm(vec3{px / rr, k, pz / rr})
							}
						}
					}
				}
			}
		}
		if math.Abs(ld.y) > 1e-9 {
			cand := (-s.hh - lo.y) / ld.y
			if cand > 1e-3 && cand < bestT {
				px, pz := lo.x+cand*ld.x, lo.z+cand*ld.z
				if px*px+pz*pz <= s.rad*s.rad {
					bestT = cand
					bestN = vec3{0, -1, 0}
				}
			}
		}
	}

	if bestT == math.MaxFloat64 {
		return 0, vec3{}, vec3{}, false
	}
	lp := vAdd(lo, vScale(ld, bestT))
	wn := vec3{bestN.x*s.cosY + bestN.z*s.sinY, bestN.y, -bestN.x*s.sinY + bestN.z*s.cosY}
	return bestT, vNorm(wn), lp, true
}

func (s *solid) hitsShadow(ro vec3) bool {
	if ro.x < s.sx0 || ro.x > s.sx1 || ro.z < s.sz0 || ro.z > s.sz1 {
		return false
	}
	_, _, _, ok := s.intersect(ro, s.shadDir)
	return ok
}

func shadowPrompt(variant int) prompt.Text {
	switch variant % 3 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: "点影子反了的物体",
			prompt.ZhTW: "點影子反了的物體",
			prompt.En:   "Tap object with reversed shadow",
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: "找出假影子的物体",
			prompt.ZhTW: "找出假影子的物體",
			prompt.En:   "Find object casting fake shadow",
		}
	default:
		return prompt.Text{
			prompt.ZhCN: "点击假影子的物体",
			prompt.ZhTW: "點擊假影子的物體",
			prompt.En:   "Click object with wrong shadow",
		}
	}
}

func buildScene(r *rand.Rand, sunPos vec3) ([]solid, bool) {
	count := 6 + r.IntN(2) // 6 or 7 solids
	colPerm := r.Perm(len(palette))

	// 1. Place all 6–7 solids identically across the tabletop so target position
	// carries zero center-placement prior.
	solids := make([]solid, 0, count)
	for i := range count {
		sh := r.IntN(4)
		if i < 4 {
			sh = i
		}
		rad, hh := 0.30, 0.34
		switch sh {
		case shapeSphere:
			rad, hh = 0.32, 0.32
		case shapeCylinder:
			rad, hh = 0.29, 0.35
		case shapeCube:
			rad, hh = 0.26, 0.29
		case shapeCone:
			rad, hh = 0.31, 0.40
		}

		placed := false
		for range 140 {
			x := -1.72 + r.Float64()*3.44
			z := -1.06 + r.Float64()*1.90
			ok := true
			for _, prev := range solids {
				if math.Hypot(x-prev.center.x, z-prev.center.z) < 0.88 {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			trueL := vNorm(vSub(sunPos, vec3{x, 0, z}))
			yaw := r.Float64() * math.Pi
			boundR := math.Sqrt(2*rad*rad+hh*hh) * 1.05
			maxReach := (2*hh + 0.1) / math.Max(0.25, trueL.y)
			endX := x - trueL.x*maxReach
			endZ := z - trueL.z*maxReach
			pad := boundR + 0.08

			solids = append(solids, solid{
				shape:    sh,
				color:    colPerm[i%len(colPerm)],
				center:   vec3{x, hh, z},
				cosY:     math.Cos(yaw),
				sinY:     math.Sin(yaw),
				rad:      rad,
				hh:       hh,
				boundR:   boundR,
				texPhase: r.Float64() * 10,
				shadDir:  trueL,
				sx0:      min(x, endX) - pad,
				sx1:      max(x, endX) + pad,
				sz0:      min(z, endZ) - pad,
				sz1:      max(z, endZ) + pad,
			})
			placed = true
			break
		}
		if !placed {
			return nil, false
		}
	}

	// 2. Pick a uniformly random placed solid (not clipped against the very
	// bottom edge) whose 136°..178° sunward shadow projects sideways (>= 34°
	// away from the camera->object horizontal sightline) onto open tabletop.
	minCos34 := math.Cos(34.0 * math.Pi / 180.0)
	for _, idx := range r.Perm(count) {
		cand := solids[idx]
		x, z, hh := cand.center.x, cand.center.z, cand.hh
		if z < -0.56 {
			continue
		}
		trueL := vNorm(vSub(sunPos, vec3{x, 0, z}))
		vx, vz := x-cameraEye.x, z-cameraEye.z
		vLen := math.Hypot(vx, vz)
		if vLen < 1e-6 {
			continue
		}

		for attempt := range 18 {
			turn := (136.0 + r.Float64()*42.0) * math.Pi / 180.0
			if attempt%2 == 0 {
				turn = -turn
			}
			ct, st := math.Cos(turn), math.Sin(turn)
			rx := trueL.x*ct - trueL.z*st
			rz := trueL.x*st + trueL.z*ct
			shadL := vNorm(vec3{rx, trueL.y, rz})

			// Horizontal cast direction (-shadL.x, -shadL.z) must form >= 34°
			// with horizontal sightline (vx, vz) so the fake shadow opens out
			// sideways rather than hiding behind the solid's own body.
			castX, castZ := -shadL.x, -shadL.z
			castLen := math.Hypot(castX, castZ)
			if castLen < 1e-6 || (castX*vx+castZ*vz)/(castLen*vLen) > minCos34 {
				continue
			}

			tipX := x - (2*hh)*(shadL.x/shadL.y)
			tipZ := z - (2*hh)*(shadL.z/shadL.y)
			if math.Abs(tipX) > 2.42 || tipZ < -1.68 || tipZ > 1.58 {
				continue
			}
			midShadX := x - hh*(shadL.x/shadL.y)
			midShadZ := z - hh*(shadL.z/shadL.y)
			clearLobe := true
			for j := range solids {
				if j != idx && math.Hypot(solids[j].center.x-midShadX, solids[j].center.z-midShadZ) < 0.62 {
					clearLobe = false
					break
				}
			}
			if !clearLobe {
				continue
			}
			// Pre-screen sample points along the fake shadow lobe for camera
			// line-of-sight and true-shadow overlap before full ray-casting.
			visibleSamples := 0
			for sStep := 1; sStep <= 6; sStep++ {
				frac := 0.22 + 0.78*float64(sStep)/6.0
				sx := x - (2*hh*frac)*(shadL.x/shadL.y)
				sz := z - (2*hh*frac)*(shadL.z/shadL.y)
				sPt := vec3{sx, 0.003, sz}
				camDir := vNorm(vSub(sPt, cameraEye))
				camDist := math.Sqrt(vDot(vSub(sPt, cameraEye), vSub(sPt, cameraEye)))
				blocked := false
				for j := range solids {
					if j == idx {
						continue
					}
					if solids[j].hitsShadow(sPt) {
						blocked = true
						break
					}
					if hitT, _, _, hit := solids[j].intersect(cameraEye, camDir); hit && hitT < camDist {
						blocked = true
						break
					}
				}
				if !blocked {
					visibleSamples++
				}
			}
			if visibleSamples < 3 {
				continue
			}

			maxReach := (2*hh + 0.1) / math.Max(0.25, shadL.y)
			endX := x - shadL.x*maxReach
			endZ := z - shadL.z*maxReach
			pad := cand.boundR + 0.08
			cand.shadDir = shadL
			cand.sx0 = min(x, endX) - pad
			cand.sx1 = max(x, endX) + pad
			cand.sz0 = min(z, endZ) - pad
			cand.sz1 = max(z, endZ) + pad
			solids[idx] = cand
			solids[0], solids[idx] = solids[idx], solids[0]
			return solids, true
		}
	}
	return nil, false
}

// Generate renders a 320×200 3D shadow-anomaly puzzle (< 4 ms pure Go).
func Generate(r *rand.Rand, src imagegen.Source) (click.Puzzle, error) {
	p, _, err := generateWithStats(r, src)
	return p, err
}

func generateWithStats(r *rand.Rand, _ imagegen.Source) (click.Puzzle, int, error) {
	eye := cameraEye
	look := vec3{0, 0.35, 0.25}
	fwd := vNorm(vSub(look, eye))
	right := vNorm(vCross(vec3{0, 1, 0}, fwd))
	up := vCross(fwd, right)
	const focal = 1.95
	aspect := float64(Width) / float64(Height)
	invH := 2.0 / float64(Height)

	project := func(p vec3) (sx, sy, zCam float64) {
		v := vSub(p, eye)
		zCam = vDot(v, fwd)
		if zCam < 0.1 {
			zCam = 0.1
		}
		nx := focal * vDot(v, right) / zCam
		ny := focal * vDot(v, up) / zCam
		sx = (nx + aspect) * 0.5 * float64(Height)
		sy = (1.0 - ny) * 0.5 * float64(Height)
		return sx, sy, zCam
	}

	for range 80 {
		sunSide := 1.0
		if r.IntN(2) == 0 {
			sunSide = -1.0
		}
		sunPos := vec3{
			sunSide * (1.95 + r.Float64()*0.35),
			2.02 + r.Float64()*0.16,
			1.30 + r.Float64()*0.20,
		}
		solids, ok := buildScene(r, sunPos)
		if !ok {
			continue
		}

		// Precompute conservative 2D screen AABBs so rays skip distant solids.
		for i := range solids {
			sx, sy, zc := project(solids[i].center)
			pr := (focal * solids[i].boundR / zc) * 0.5 * float64(Height) * 1.28
			solids[i].px0 = max(0, int(math.Floor(sx-pr))-2)
			solids[i].px1 = min(Width-1, int(math.Ceil(sx+pr))+2)
			solids[i].py0 = max(0, int(math.Floor(sy-pr))-2)
			solids[i].py1 = min(Height-1, int(math.Ceil(sy+pr))+2)
		}

		sunSX, sunSY, _ := project(sunPos)
		img := image.NewRGBA(image.Rect(0, 0, Width, Height))
		var sumX, sumY [8]float64
		var count [8]int
		uniqueFakePx := 0
		tableTint := 0.96 + r.Float64()*0.06

		for py := range Height {
			ndcY := 1.0 - (float64(py)+0.5)*invH
			for px := range Width {
				ndcX := (float64(px)+0.5)*invH - aspect
				rd := vNorm(vec3{
					fwd.x*focal + right.x*ndcX + up.x*ndcY,
					fwd.y*focal + right.y*ndcX + up.y*ndcY,
					fwd.z*focal + right.z*ndcX + up.z*ndcY,
				})

				bestT := math.MaxFloat64
				hitObj := -1
				var hitN, localP vec3
				for idx := range solids {
					s := &solids[idx]
					if px < s.px0 || px > s.px1 || py < s.py0 || py > s.py1 {
						continue
					}
					if t, n, lp, hit := s.intersect(eye, rd); hit && t < bestT {
						bestT = t
						hitObj = idx
						hitN = n
						localP = lp
					}
				}

				// Tabletop plane y = 0 inside x in [-2.60, 2.60], z in [-1.80, 1.72].
				tableT := math.MaxFloat64
				if rd.y < -1e-5 {
					t := -eye.y / rd.y
					if t > 1e-3 && t < bestT {
						hx := eye.x + rd.x*t
						hz := eye.z + rd.z*t
						if math.Abs(hx) <= 2.60 && hz >= -1.80 && hz <= 1.72 {
							tableT = t
						}
					}
				}

				var cr, cg, cb float64
				switch {
				case tableT < bestT:
					hp := vAdd(eye, vScale(rd, tableT))
					gx := int(math.Floor((hp.x + 10) * 1.85))
					gz := int(math.Floor((hp.z + 10) * 1.85))
					// Crisp slate-and-ivory studio checkerboard gives humans strong 3D
					// perspective reference while dark tiles foil naive dark-pixel counters.
					base := 0.84 * tableTint
					if (gx+gz)&1 == 0 {
						base = 0.74 * tableTint
					}
					edge := math.Min(2.60-math.Abs(hp.x), math.Min(hp.z+1.80, 1.72-hp.z))
					if edge < 0.08 {
						base *= 0.66
					}
					shadow := 1.0
					sOrig := vec3{hp.x, 0.003, hp.z}
					fakeHit := solids[0].hitsShadow(sOrig)
					otherHit := false
					for idx := 1; idx < len(solids); idx++ {
						if solids[idx].hitsShadow(sOrig) {
							otherHit = true
							break
						}
					}
					if fakeHit || otherHit {
						shadow = 0.43
					}
					if fakeHit && !otherHit {
						uniqueFakePx++
					}
					cr = base * shadow * 0.96
					cg = base * shadow * 0.97
					cb = base * shadow * 1.00

				case hitObj >= 0:
					s := &solids[hitObj]
					hp := vAdd(eye, vScale(rd, bestT))
					sumX[hitObj] += float64(px) + 0.5
					sumY[hitObj] += float64(py) + 0.5
					count[hitObj]++

					// ALL solids (including target 0) have surface shading governed
					// strictly by the true sun position.
					trueL := vNorm(vSub(sunPos, hp))
					baseRGB := palette[s.color]
					grain := 1.0 + 0.07*math.Sin(localP.x*13+localP.y*11+localP.z*14+s.texPhase)
					diff := math.Max(0, vDot(hitN, trueL))
					halfV := vNorm(vSub(trueL, rd))
					spec := math.Pow(math.Max(0, vDot(hitN, halfV)), 28) * 0.36
					hemi := 0.28 + 0.12*(0.5*(hitN.y+1))
					lit := hemi + 0.72*diff
					cr = baseRGB[0]*grain*lit + spec
					cg = baseRGB[1]*grain*lit + spec
					cb = baseRGB[2]*grain*lit + spec

				default:
					// Crisp studio sky backdrop + prominent glowing sun sphere & corona.
					v := float64(py) / float64(Height)
					cr = 0.74 + 0.14*v
					cg = 0.83 + 0.09*v
					cb = 0.95 - 0.02*v

					dx, dy := float64(px)+0.5-sunSX, float64(py)+0.5-sunSY
					d := math.Hypot(dx, dy)
					if d < 36.0 {
						glow := math.Exp(-d * d / (2 * 13.5 * 13.5))
						ang := math.Atan2(dy, dx)
						rays := 0.14 * math.Max(0, math.Cos(ang*8)) * math.Exp(-d/18.0)
						w := math.Min(1.0, glow*0.85+rays)
						cr = cr*(1-w) + 1.00*w
						cg = cg*(1-w) + 0.93*w
						cb = cb*(1-w) + 0.56*w
						if d <= 10.5 {
							core := math.Max(0, math.Min(1, 11.0-d))
							cr = cr*(1-core) + 1.00*core
							cg = cg*(1-core) + 0.98*core
							cb = cb*(1-core) + 0.78*core
						}
					}
				}

				off := img.PixOffset(px, py)
				img.Pix[off] = uint8(math.Max(0, math.Min(255, math.Round(cr*255))))
				img.Pix[off+1] = uint8(math.Max(0, math.Min(255, math.Round(cg*255))))
				img.Pix[off+2] = uint8(math.Max(0, math.Min(255, math.Round(cb*255))))
				img.Pix[off+3] = 255
			}
		}

		allVisible := true
		for idx := range solids {
			if count[idx] < 160 {
				allVisible = false
				break
			}
		}
		if !allVisible || uniqueFakePx < minUniqueFakeShadowPx {
			continue
		}

		tx := sumX[0] / float64(count[0])
		ty := sumY[0] / float64(count[0])
		tr := math.Max(16, math.Min(25, math.Sqrt(float64(count[0])/math.Pi)*1.22))

		url, err := imagegen.JPEG(r, img)
		if err != nil {
			return click.Puzzle{}, 0, err
		}
		pt := shadowPrompt(r.IntN(3))
		return click.Puzzle{
			Image:   url,
			Prompt:  pt[prompt.ZhCN],
			Prompts: pt,
			Width:   Width,
			Height:  Height,
			Targets: []click.Target{{X: tx, Y: ty, R: tr}},
		}, uniqueFakePx, nil
	}
	return click.Puzzle{}, 0, fmt.Errorf("shadowanomaly: failed to construct unobstructed 3D scene")
}
