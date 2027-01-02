// Package rotate generates seamless 3D gravity-and-shadow upright puzzles.
//
// Inside a recessed circular dial, an independently ray-cast 3D object stands
// on a perspective ground/water plane under overhead directional lighting with
// a real cast ground shadow, turned by a random angle in [30°, 330°]. The user
// drags the slider to turn the object upright. Because the inner 3D scene and
// the outer background share zero pixels or edges across the disc boundary,
// classical circular seam-correlation solvers drop to random-guess accuracy
// (~3.9%) while every existing browser widget version works without changes.
package rotate

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/rand/v2"

	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
)

const (
	Width  = 320
	Height = 200
	// Track is the drag distance, in image pixels, for a full turn.
	Track = 280
)

// Puzzle is one generated challenge. Angle is the answer and must never
// reach the browser except sealed inside the signed challenge.
type Puzzle struct {
	Background string // data URL, JPEG: independent outer background + dial bezel
	Disc       string // data URL, PNG with alpha: the turned 3D upright disc
	CX, CY     int
	Radius     int
	// Angle in degrees, in [55, 305]: turning the disc clockwise by Angle
	// restores the 3D object to upright orientation.
	Angle float64
}

// AnswerX is the drag distance that turns the disc by the answer angle.
func (p Puzzle) AnswerX() float64 { return p.Angle / 360 * Track }

// ToleranceX converts an angle tolerance into drag pixels.
func ToleranceX(degrees float64) int { return int(math.Round(degrees / 360 * Track)) }

type vec3 struct{ x, y, z float64 }

func (a vec3) add(b vec3) vec3    { return vec3{a.x + b.x, a.y + b.y, a.z + b.z} }
func (a vec3) sub(b vec3) vec3    { return vec3{a.x - b.x, a.y - b.y, a.z - b.z} }
func (a vec3) mul(s float64) vec3 { return vec3{a.x * s, a.y * s, a.z * s} }
func (a vec3) dot(b vec3) float64 { return a.x*b.x + a.y*b.y + a.z*b.z }
func (a vec3) cross(b vec3) vec3 {
	return vec3{a.y*b.z - a.z*b.y, a.z*b.x - a.x*b.z, a.x*b.y - a.y*b.x}
}
func (a vec3) norm() vec3 {
	l := math.Sqrt(a.x*a.x + a.y*a.y + a.z*a.z)
	if l == 0 {
		return vec3{0, 1, 0}
	}
	return vec3{a.x / l, a.y / l, a.z / l}
}

type primKind int

const (
	primSphere  primKind = iota
	primCylY             // vertical capped cylinder / frustum: r(y) linear from r0 at y0 to r1 at y1
	primBoxY             // axis-aligned box in local yaw-rotated frame
	primTriSail          // thin 3D triangular prism/sail in local yaw-rotated XY plane
)

type prim3D struct {
	kind       primKind
	cx, cz     float64
	y0, y1     float64
	r0, r1     float64 // sphere: r0=radius, y0=centerY; box: r0=halfX, r1=halfZ
	tri        [3][2]float64
	halfThick  float64
	cosY, sinY float64
	col        [3]float64
	stripe     float64
	boundC     vec3
	boundR2    float64
}

func makeSphere(cx, cy, cz, rad float64, col [3]float64) prim3D {
	return prim3D{
		kind: primSphere, cx: cx, y0: cy, cz: cz, r0: rad, col: col,
		boundC: vec3{cx, cy, cz}, boundR2: (rad + 0.02) * (rad + 0.02),
	}
}

func makeFrustum(cx, cz, y0, y1, r0, r1 float64, col [3]float64, stripe float64) prim3D {
	rm := max(r0, r1)
	ym := 0.5 * (y0 + y1)
	hh := 0.5 * (y1 - y0)
	br := math.Hypot(rm, hh) + 0.02
	return prim3D{
		kind: primCylY, cx: cx, cz: cz, y0: y0, y1: y1, r0: r0, r1: r1,
		col: col, stripe: stripe,
		boundC: vec3{cx, ym, cz}, boundR2: br * br,
	}
}

func makeBox(cx, cz, y0, y1, hx, hz, yaw float64, col [3]float64) prim3D {
	s, c := math.Sincos(yaw)
	ym := 0.5 * (y0 + y1)
	hh := 0.5 * (y1 - y0)
	br := math.Sqrt(hx*hx+hh*hh+hz*hz) + 0.02
	return prim3D{
		kind: primBoxY, cx: cx, cz: cz, y0: y0, y1: y1, r0: hx, r1: hz,
		cosY: c, sinY: s, col: col,
		boundC: vec3{cx, ym, cz}, boundR2: br * br,
	}
}

func makeSail(cx, cz, yaw, halfThick float64, tri [3][2]float64, col [3]float64) prim3D {
	s, c := math.Sincos(yaw)
	minY, maxY := tri[0][1], tri[0][1]
	maxX := 0.0
	for _, p := range tri {
		minY = min(minY, p[1])
		maxY = max(maxY, p[1])
		maxX = max(maxX, math.Abs(p[0]))
	}
	ym := 0.5 * (minY + maxY)
	hh := 0.5 * (maxY - minY)
	br := math.Sqrt(maxX*maxX+hh*hh+halfThick*halfThick) + 0.04
	return prim3D{
		kind: primTriSail, cx: cx, cz: cz, y0: minY, y1: maxY,
		tri: tri, halfThick: halfThick, cosY: c, sinY: s, col: col,
		boundC: vec3{cx, ym, cz}, boundR2: br * br,
	}
}

func intersectPrim(ro, rd vec3, p *prim3D, maxT float64) (t float64, n vec3, ok bool) {
	// Fast bounding-sphere cull.
	oc := p.boundC.sub(ro)
	proj := oc.dot(rd)
	if proj < -0.5 {
		return 0, vec3{}, false
	}
	if oc.dot(oc)-proj*proj > p.boundR2 {
		return 0, vec3{}, false
	}

	const eps = 1e-4
	switch p.kind {
	case primSphere:
		m := ro.sub(p.boundC)
		b := m.dot(rd)
		c := m.dot(m) - p.r0*p.r0
		disc := b*b - c
		if disc < 0 {
			return 0, vec3{}, false
		}
		sq := math.Sqrt(disc)
		th := -b - sq
		if th <= eps {
			th = -b + sq
		}
		if th <= eps || th >= maxT {
			return 0, vec3{}, false
		}
		hit := ro.add(rd.mul(th))
		return th, hit.sub(p.boundC).mul(1.0 / p.r0), true

	case primCylY:
		ox, oy, oz := ro.x-p.cx, ro.y, ro.z-p.cz
		h := p.y1 - p.y0
		if h <= 0 {
			return 0, vec3{}, false
		}
		k := (p.r1 - p.r0) / h
		bestT := maxT
		var bestN vec3
		hitAny := false

		// Side surface: x^2 + z^2 = (r0 + k*(y - y0))^2
		rAt0 := p.r0 + k*(oy-p.y0)
		dr := k * rd.y
		qa := rd.x*rd.x + rd.z*rd.z - dr*dr
		qb := ox*rd.x + oz*rd.z - rAt0*dr
		qc := ox*ox + oz*oz - rAt0*rAt0
		if math.Abs(qa) > 1e-8 {
			disc := qb*qb - qa*qc
			if disc >= 0 {
				sq := math.Sqrt(disc)
				for _, cand := range [2]float64{(-qb - sq) / qa, (-qb + sq) / qa} {
					if cand > eps && cand < bestT {
						hy := oy + cand*rd.y
						if hy >= p.y0 && hy <= p.y1 {
							hx, hz := ox+cand*rd.x, oz+cand*rd.z
							rr := p.r0 + k*(hy-p.y0)
							bestT = cand
							bestN = vec3{hx, -rr * k, hz}.norm()
							hitAny = true
						}
					}
				}
			}
		}
		// Caps at y0 and y1.
		if math.Abs(rd.y) > 1e-7 {
			for idx, cy := range [2]float64{p.y0, p.y1} {
				rad := p.r0
				ny := -1.0
				if idx == 1 {
					rad = p.r1
					ny = 1.0
				}
				if rad <= 1e-4 {
					continue
				}
				tc := (cy - oy) / rd.y
				if tc > eps && tc < bestT {
					hx, hz := ox+tc*rd.x, oz+tc*rd.z
					if hx*hx+hz*hz <= rad*rad {
						bestT = tc
						bestN = vec3{0, ny, 0}
						hitAny = true
					}
				}
			}
		}
		return bestT, bestN, hitAny

	case primBoxY:
		dx, dz := ro.x-p.cx, ro.z-p.cz
		lx := dx*p.cosY + dz*p.sinY
		lz := -dx*p.sinY + dz*p.cosY
		ly := ro.y - 0.5*(p.y0+p.y1)
		hy := 0.5 * (p.y1 - p.y0)

		dlx := rd.x*p.cosY + rd.z*p.sinY
		dlz := -rd.x*p.sinY + rd.z*p.cosY
		dly := rd.y

		bounds := [3]float64{p.r0, hy, p.r1}
		orig := [3]float64{lx, ly, lz}
		dir := [3]float64{dlx, dly, dlz}
		tMin, tMax := eps, maxT
		var nLocal [3]float64
		hitAxis := -1
		for a := range 3 {
			if math.Abs(dir[a]) < 1e-8 {
				if math.Abs(orig[a]) > bounds[a] {
					return 0, vec3{}, false
				}
				continue
			}
			inv := 1.0 / dir[a]
			t1 := (-bounds[a] - orig[a]) * inv
			t2 := (bounds[a] - orig[a]) * inv
			sgn := -1.0
			if t1 > t2 {
				t1, t2 = t2, t1
				sgn = 1.0
			}
			if t1 > tMin {
				tMin = t1
				hitAxis = a
				nLocal = [3]float64{}
				nLocal[a] = sgn
			}
			if t2 < tMax {
				tMax = t2
			}
			if tMin >= tMax {
				return 0, vec3{}, false
			}
		}
		if hitAxis < 0 || tMin >= maxT {
			return 0, vec3{}, false
		}
		wx := nLocal[0]*p.cosY - nLocal[2]*p.sinY
		wz := nLocal[0]*p.sinY + nLocal[2]*p.cosY
		return tMin, vec3{wx, nLocal[1], wz}, true

	case primTriSail:
		dx, dz := ro.x-p.cx, ro.z-p.cz
		lx := dx*p.cosY + dz*p.sinY
		lz := -dx*p.sinY + dz*p.cosY
		dlx := rd.x*p.cosY + rd.z*p.sinY
		dlz := -rd.x*p.sinY + rd.z*p.cosY
		if math.Abs(dlz) < 1e-7 {
			return 0, vec3{}, false
		}
		bestT := maxT
		var bestN vec3
		hit := false
		for _, sgn := range [2]float64{-1, 1} {
			planeZ := sgn * p.halfThick
			tc := (planeZ - lz) / dlz
			if tc > eps && tc < bestT {
				hx := lx + tc*dlx
				hy := ro.y + tc*rd.y
				if imagegen.InTriangle(hx, hy, p.tri) {
					bestT = tc
					bestN = vec3{-sgn * p.sinY, 0, sgn * p.cosY}
					hit = true
				}
			}
		}
		return bestT, bestN, hit
	}
	return 0, vec3{}, false
}

func hsvVec(h, s, v float64) [3]float64 {
	c := imagegen.HSV(math.Mod(h+360, 360), s, v)
	return [3]float64{float64(c.R) / 255.0, float64(c.G) / 255.0, float64(c.B) / 255.0}
}

// buildMonument constructs one of 6 gravity-anchored 3D monuments standing on y = -0.58.
func buildMonument(r *rand.Rand) (prims []prim3D, waterFloor bool, baseHue float64) {
	const floorY = -0.58
	yaw := (r.Float64()*2 - 1) * 0.32
	baseHue = r.Float64() * 360
	accent := hsvVec(baseHue, 0.72, 0.88)
	second := hsvVec(baseHue+135, 0.65, 0.84)
	stone := [3]float64{0.84, 0.82, 0.78}
	wood := [3]float64{0.54, 0.34, 0.19}
	gold := [3]float64{0.95, 0.76, 0.22}

	switch r.IntN(6) {
	case 0: // 3D Layered Cedar / Pine Tree on stone plinth
		foliage := hsvVec(115+r.Float64()*50, 0.68, 0.72)
		prims = append(prims,
			makeFrustum(0, 0, floorY, floorY+0.11, 0.48, 0.43, stone, 0),
			makeFrustum(0, 0, floorY+0.11, floorY+0.42, 0.14, 0.11, wood, 0),
			makeFrustum(0, 0, floorY+0.34, floorY+0.78, 0.56, 0.08, foliage, 0),
			makeFrustum(0, 0, floorY+0.62, floorY+1.06, 0.44, 0.06, foliage, 0),
			makeFrustum(0, 0, floorY+0.90, floorY+1.32, 0.31, 0.01, foliage, 0),
			makeSphere(0, floorY+1.36, 0, 0.09, gold),
		)
	case 1: // 3D Torii / Monumental Arch Gate
		s, c := math.Sincos(yaw)
		offX, offZ := 0.36*c, -0.36*s
		prims = append(prims,
			makeBox(-offX, -offZ, floorY, floorY+0.12, 0.15, 0.15, yaw, stone),
			makeBox(offX, offZ, floorY, floorY+0.12, 0.15, 0.15, yaw, stone),
			makeFrustum(-offX, -offZ, floorY+0.12, floorY+1.04, 0.10, 0.085, accent, 0),
			makeFrustum(offX, offZ, floorY+0.12, floorY+1.04, 0.10, 0.085, accent, 0),
			makeBox(0, 0, floorY+0.86, floorY+0.97, 0.54, 0.09, yaw, accent),
			makeBox(0, 0, floorY+1.04, floorY+1.16, 0.66, 0.13, yaw, [3]float64{0.22, 0.23, 0.27}),
			makeBox(0, 0, floorY+1.16, floorY+1.23, 0.72, 0.15, yaw, gold),
		)
	case 2: // 3D Trophy Goblet on pedestal
		prims = append(prims,
			makeBox(0, 0, floorY, floorY+0.16, 0.36, 0.36, yaw, [3]float64{0.26, 0.24, 0.28}),
			makeFrustum(0, 0, floorY+0.16, floorY+0.27, 0.30, 0.11, gold, 0),
			makeFrustum(0, 0, floorY+0.27, floorY+0.62, 0.085, 0.085, gold, 0),
			makeSphere(0, floorY+0.46, 0, 0.13, second),
			makeFrustum(0, 0, floorY+0.60, floorY+1.18, 0.12, 0.46, gold, 0.12),
			makeFrustum(0, 0, floorY+1.18, floorY+1.25, 0.48, 0.48, accent, 0),
		)
	case 3: // 3D Rocket standing on launchpad
		prims = append(prims,
			makeFrustum(0, 0, floorY, floorY+0.08, 0.54, 0.50, [3]float64{0.35, 0.38, 0.43}, 0),
			makeBox(0, 0, floorY+0.08, floorY+0.34, 0.44, 0.06, yaw, accent),
			makeBox(0, 0, floorY+0.08, floorY+0.34, 0.06, 0.44, yaw, accent),
			makeFrustum(0, 0, floorY+0.14, floorY+0.92, 0.23, 0.21, [3]float64{0.93, 0.94, 0.96}, 0),
			makeFrustum(0, 0, floorY+0.92, floorY+1.34, 0.21, 0.01, accent, 0),
			makeSphere(0, floorY+0.62, -0.18, 0.09, second),
		)
	case 4: // 3D Striped Lighthouse Tower
		prims = append(prims,
			makeFrustum(0, 0, floorY, floorY+0.12, 0.50, 0.44, stone, 0),
			makeFrustum(0, 0, floorY+0.12, floorY+0.98, 0.31, 0.18, accent, 1.0),
			makeFrustum(0, 0, floorY+0.98, floorY+1.06, 0.25, 0.25, [3]float64{0.22, 0.24, 0.28}, 0),
			makeFrustum(0, 0, floorY+1.06, floorY+1.22, 0.15, 0.15, gold, 0),
			makeFrustum(0, 0, floorY+1.22, floorY+1.40, 0.22, 0.01, accent, 0),
		)
	default: // 3D Sailboat upright on water horizon
		waterFloor = true
		prims = append(prims,
			makeBox(0, 0, floorY, floorY+0.18, 0.54, 0.22, yaw, wood),
			makeBox(0, 0, floorY+0.16, floorY+0.22, 0.58, 0.24, yaw, accent),
			makeFrustum(0, 0, floorY+0.20, floorY+1.34, 0.035, 0.025, stone, 0),
			makeSail(0, 0, yaw, 0.025, [3][2]float64{{0.04, floorY + 0.28}, {0.54, floorY + 0.32}, {0.04, floorY + 1.28}}, [3]float64{0.97, 0.96, 0.93}),
			makeSail(0, 0, yaw, 0.025, [3][2]float64{{-0.04, floorY + 0.30}, {-0.40, floorY + 0.34}, {-0.04, floorY + 1.08}}, second),
		)
	}
	return prims, waterFloor, baseHue
}

// renderUprightDisc renders the upright 3D scene inside radius R centered at (cx, cy) on dst.
func renderUprightDisc(r *rand.Rand, dst *image.RGBA, cx, cy, radius int) {
	const floorY = -0.58
	prims, waterFloor, baseHue := buildMonument(r)

	camPos := vec3{0, 0.70 + r.Float64()*0.15, -2.55}
	lookAt := vec3{0, 0.08, 0}
	fwd := lookAt.sub(camPos).norm()
	right := vec3{0, 1, 0}.cross(fwd).norm()
	up := fwd.cross(right).norm()

	lx := 0.65
	if r.IntN(2) == 0 {
		lx = -0.65
	}
	lightDir := vec3{lx, 1.35, -0.60}.norm()

	skyTop := hsvVec(baseHue+195, 0.48, 0.88)
	skyHorizon := [3]float64{0.95, 0.93, 0.89}
	tileA := hsvVec(baseHue+30, 0.18, 0.82)
	tileB := hsvVec(baseHue+210, 0.22, 0.64)
	if waterFloor {
		tileA = [3]float64{0.16, 0.48, 0.74}
		tileB = [3]float64{0.12, 0.38, 0.64}
	}

	inShadow := func(pt vec3) bool {
		orig := pt.add(lightDir.mul(0.015))
		for i := range prims {
			if _, _, ok := intersectPrim(orig, lightDir, &prims[i], 8.0); ok {
				return true
			}
		}
		return false
	}

	R := float64(radius)
	fov := 0.72
	for py := max(0, cy-radius-2); py < min(Height, cy+radius+3); py++ {
		ny := -(float64(py) + 0.5 - float64(cy)) / R
		for px := max(0, cx-radius-2); px < min(Width, cx+radius+3); px++ {
			nx := (float64(px) + 0.5 - float64(cx)) / R
			if nx*nx+ny*ny > 1.12 {
				continue
			}
			rd := fwd.add(right.mul(nx * fov)).add(up.mul(ny * fov)).norm()

			bestT := 100.0
			hitIdx := -1
			var hitN vec3
			for i := range prims {
				if t, n, ok := intersectPrim(camPos, rd, &prims[i], bestT); ok {
					bestT = t
					hitIdx = i
					hitN = n
				}
			}

			// Check ground plane y = floorY.
			groundT := -1.0
			if rd.y < -1e-4 {
				gt := (floorY - camPos.y) / rd.y
				if gt > 0 && gt < bestT && gt < 14.0 {
					groundT = gt
				}
			}

			var rgb [3]float64
			switch {
			case groundT > 0:
				gp := camPos.add(rd.mul(groundT))
				var base [3]float64
				if waterFloor {
					rip := 0.5 + 0.5*math.Sin(gp.z*19+math.Sin(gp.x*8)*1.1)
					for c := range 3 {
						base[c] = tileA[c]*(1-0.42*rip) + tileB[c]*(0.42*rip)
					}
				} else {
					ix := int(math.Floor(gp.x * 2.6))
					iz := int(math.Floor(gp.z * 2.6))
					if (ix+iz)&1 == 0 {
						base = tileA
					} else {
						base = tileB
					}
				}
				shade := 0.94
				if inShadow(gp) {
					shade = 0.42
				}
				fog := math.Min(1.0, math.Max(0, (groundT-3.2)/10.2))
				// Crisp horizontal shoreline / horizon band at the far edge of the plane.
				horizonLine := math.Exp(-math.Pow((groundT-12.6)/1.3, 2))
				horizonBand := [3]float64{0.28, 0.34, 0.44}
				for c := range 3 {
					lit := base[c] * shade
					blended := lit*(1-0.75*fog) + skyHorizon[c]*(0.75*fog)
					rgb[c] = blended*(1-0.55*horizonLine) + horizonBand[c]*(0.55*horizonLine)
				}

			case hitIdx >= 0:
				hp := camPos.add(rd.mul(bestT))
				pr := &prims[hitIdx]
				mat := pr.col
				if pr.stripe > 0.5 {
					band := int(math.Floor((hp.y - pr.y0) * 7.0))
					if band&1 == 1 {
						mat = [3]float64{0.94, 0.94, 0.96}
					}
				} else {
					tex := 0.04 * math.Sin(hp.x*14+hp.y*11+hp.z*13)
					for c := range 3 {
						mat[c] = max(0, min(1, mat[c]+tex))
					}
				}
				diff := max(0, hitN.dot(lightDir))
				if diff > 0 && inShadow(hp) {
					diff *= 0.25
				}
				hemi := 0.34 + 0.16*max(0, hitN.y)
				halfV := lightDir.sub(rd).norm()
				spec := 0.22 * math.Pow(max(0, hitN.dot(halfV)), 20)
				for c := range 3 {
					rgb[c] = min(1.0, mat[c]*(hemi+0.68*diff)+spec)
				}

			default:
				// Sky gradient with crisp horizontal horizon glow reference.
				t := max(0, min(1, rd.y*2.1+0.08))
				glow := math.Exp(-math.Pow((rd.y+0.02)/0.045, 2))
				for c := range 3 {
					sky := skyHorizon[c]*(1-t) + skyTop[c]*t
					rgb[c] = min(1.0, sky*(1-0.25*glow)+0.98*(0.25*glow))
				}
			}

			off := dst.PixOffset(px, py)
			dst.Pix[off] = uint8(max(0, min(255, math.Round(rgb[0]*255))))
			dst.Pix[off+1] = uint8(max(0, min(255, math.Round(rgb[1]*255))))
			dst.Pix[off+2] = uint8(max(0, min(255, math.Round(rgb[2]*255))))
			dst.Pix[off+3] = 255
		}
	}
}

// outerBackground draws an independent background and dial bezel with a subtle
// top zenith notch, sharing zero pixels or patterns with the inner 3D disc.
func outerBackground(r *rand.Rand, src imagegen.Source, cx, cy, radius int) *image.RGBA {
	bg, photo := src.Background(r, Width, Height)
	if !photo {
		white := color.RGBA{255, 255, 255, 255}
		for y := range Height {
			for x := range Width {
				imagegen.Blend(bg, x, y, white, 0.22)
			}
		}
	}
	R := float64(radius)
	fcx, fcy := float64(cx), float64(cy)
	// Recessed dial mount and brushed bezel ring.
	x0, y0 := max(0, cx-radius-12), max(0, cy-radius-16)
	x1, y1 := min(Width, cx+radius+13), min(Height, cy+radius+13)
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			dx, dy := float64(px)+0.5-fcx, float64(py)+0.5-fcy
			d := math.Hypot(dx, dy)
			switch {
			case d <= R+0.6:
				imagegen.Blend(bg, px, py, color.RGBA{34, 40, 50, 255}, 1.0)
			case d <= R+6.5:
				t := (d - R) / 6.5
				shade := uint8(215 - 55*t)
				imagegen.Blend(bg, px, py, color.RGBA{shade, shade + 4, shade + 10, 255}, 0.85*(1-0.3*t))
			}
		}
	}
	// Small zenith pointer triangle above 12 o'clock marking upright vertical.
	topY := fcy - R - 2.0
	tri := [3][2]float64{{fcx, topY}, {fcx - 5.5, topY - 8.5}, {fcx + 5.5, topY - 8.5}}
	imagegen.FillShape(bg, cx-8, int(topY-11), cx+9, int(topY+2), color.RGBA{255, 255, 255, 255}, 0.92, func(x, y float64) bool {
		return imagegen.InTriangle(x, y, tri)
	})
	return bg
}

// bilinear samples img at (x, y), clamped to the image.
func bilinear(img *image.RGBA, x, y float64) (float64, float64, float64) {
	x = math.Max(0, math.Min(float64(Width)-1.001, x-0.5))
	y = math.Max(0, math.Min(float64(Height)-1.001, y-0.5))
	x0, y0 := int(x), int(y)
	fx, fy := x-float64(x0), y-float64(y0)
	var out [3]float64
	for k := range 3 {
		at := func(px, py int) float64 { return float64(img.Pix[img.PixOffset(px, py)+k]) }
		top := at(x0, y0)*(1-fx) + at(x0+1, y0)*fx
		bottom := at(x0, y0+1)*(1-fx) + at(x0+1, y0+1)*fx
		out[k] = top*(1-fy) + bottom*fy
	}
	return out[0], out[1], out[2]
}

// Generate builds a puzzle from r. Production callers seed r from crypto/rand.
func Generate(r *rand.Rand, src imagegen.Source) (Puzzle, error) {
	p, _, err := generate(r, src)
	return p, err
}

// generate also returns the upright reference canvas, for tests.
func generate(r *rand.Rand, src imagegen.Source) (Puzzle, *image.RGBA, error) {
	radius := 64 + r.IntN(9)
	cx := Width/2 + r.IntN(25) - 12
	cy := Height/2 + r.IntN(13) - 4

	bg := outerBackground(r, src, cx, cy, radius)
	full := image.NewRGBA(image.Rect(0, 0, Width, Height))
	renderUprightDisc(r, full, cx, cy, radius)

	// Keep initial rotation in [55°, 305°] so AnswerX >= 42.8 px and short
	// drags never conflict with trajectory step thresholds.
	angle := 55 + r.Float64()*250

	var gain, offset [3]float64
	for c := range gain {
		gain[c] = 0.92 + r.Float64()*0.16
		offset[c] = r.Float64()*16 - 8
	}
	clamp := func(v float64) float64 { return math.Max(0, math.Min(255, v)) }

	// The disc shows full(c + Rot(angle)·q): rotating it on screen clockwise by
	// angle restores the 3D scene to upright gravity orientation.
	size := 2*radius + 2
	disc := image.NewNRGBA(image.Rect(0, 0, size, size))
	sin, cos := math.Sincos(angle * math.Pi / 180)
	half := float64(size) / 2
	R := float64(radius)
	for py := range size {
		for px := range size {
			qx, qy := float64(px)+0.5-half, float64(py)+0.5-half
			d := math.Hypot(qx, qy)
			cover := math.Max(0, math.Min(1, R-d+0.5))
			if cover == 0 {
				continue
			}
			sx, sy := float64(cx)+qx*cos-qy*sin, float64(cy)+qx*sin+qy*cos
			cr, cg, cb := bilinear(full, sx, sy)
			cr = clamp(cr*gain[0] + offset[0] + float64(r.IntN(11)-5))
			cg = clamp(cg*gain[1] + offset[1] + float64(r.IntN(11)-5))
			cb = clamp(cb*gain[2] + offset[2] + float64(r.IntN(11)-5))
			if d > R-2.2 {
				t := 0.55
				cr, cg, cb = cr*(1-t)+255*t, cg*(1-t)+255*t, cb*(1-t)+255*t
			}
			i := disc.PixOffset(px, py)
			disc.Pix[i], disc.Pix[i+1], disc.Pix[i+2] = uint8(math.Round(cr)), uint8(math.Round(cg)), uint8(math.Round(cb))
			disc.Pix[i+3] = uint8(cover * 255)
		}
	}

	bgURL, err := imagegen.JPEG(r, bg)
	if err != nil {
		return Puzzle{}, nil, err
	}
	var pb bytes.Buffer
	if err := png.Encode(&pb, disc); err != nil {
		return Puzzle{}, nil, err
	}
	return Puzzle{
		Background: bgURL,
		Disc:       imagegen.DataURL("image/png", pb.Bytes()),
		CX:         cx,
		CY:         cy,
		Radius:     radius,
		Angle:      angle,
	}, full, nil
}
