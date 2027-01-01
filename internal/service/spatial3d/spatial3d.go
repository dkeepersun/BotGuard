// Package spatial3d generates 3D physical/spatial relation challenges
// ("spatial_3d") rendered with a pure-Go analytic ray-caster.
//
// Unlike 2D planar layout puzzles where left/right/above/below reduce to 2D
// bounding-box centroids, spatial_3d requires true 3D scene understanding:
// physical support/stacking ("resting on top of", "supporting from underneath"),
// 3D cone orientation ("pointed at by the cone's tip"), and perspective camera
// depth ("closest to the viewer at the front of the table").
package spatial3d

import (
	"fmt"
	"image"
	"math"
	"math/rand/v2"
	"strings"

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width  = 320
	Height = 200
)

const (
	shapeSphere = iota
	shapeCylinder
	shapeCube
	shapeCone
	shapeHexPrism
)

type namedColor struct {
	name prompt.Text
	rgb  [3]float64
}

var palette = []namedColor{
	{prompt.Text{prompt.ZhCN: "红色", prompt.ZhTW: "紅色", prompt.En: "red"}, [3]float64{0.88, 0.22, 0.24}},
	{prompt.Text{prompt.ZhCN: "蓝色", prompt.ZhTW: "藍色", prompt.En: "blue"}, [3]float64{0.20, 0.44, 0.88}},
	{prompt.Text{prompt.ZhCN: "绿色", prompt.ZhTW: "綠色", prompt.En: "green"}, [3]float64{0.18, 0.66, 0.36}},
	{prompt.Text{prompt.ZhCN: "黄色", prompt.ZhTW: "黃色", prompt.En: "yellow"}, [3]float64{0.94, 0.74, 0.12}},
	{prompt.Text{prompt.ZhCN: "紫色", prompt.ZhTW: "紫色", prompt.En: "purple"}, [3]float64{0.60, 0.28, 0.82}},
}

var shapeNames = []prompt.Text{
	{prompt.ZhCN: "球体", prompt.ZhTW: "球體", prompt.En: "sphere"},
	{prompt.ZhCN: "圆柱", prompt.ZhTW: "圓柱", prompt.En: "cylinder"},
	{prompt.ZhCN: "立方体", prompt.ZhTW: "立方體", prompt.En: "cube"},
	{prompt.ZhCN: "圆锥", prompt.ZhTW: "圓錐", prompt.En: "cone"},
	{prompt.ZhCN: "六棱柱", prompt.ZhTW: "六稜柱", prompt.En: "hexagonal prism"},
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
	shape  int
	color  int
	center vec3
	// Orthonormal local basis (ux, uy, uz); uy is the solid's symmetry/up axis.
	ux, uy, uz vec3
	rad, hh    float64
	boundR     float64
	texPhase   float64
}

func (s solid) label(lang string) string {
	if lang == prompt.En {
		return palette[s.color].name[lang] + " " + shapeNames[s.shape][lang]
	}
	return palette[s.color].name[lang] + shapeNames[s.shape][lang]
}

func uprightBasis(yaw float64) (ux, uy, uz vec3) {
	c, s := math.Cos(yaw), math.Sin(yaw)
	return vec3{c, 0, -s}, vec3{0, 1, 0}, vec3{s, 0, c}
}

func aimedHorizontalBasis(dirXZ vec3) (ux, uy, uz vec3) {
	uy = vNorm(vec3{dirXZ.x, 0, dirXZ.z}) // cone apex points along +uy
	uz = vec3{0, 1, 0}
	ux = vNorm(vCross(uy, uz))
	return ux, uy, uz
}

func (s *solid) toLocal(v vec3) vec3 {
	return vec3{vDot(v, s.ux), vDot(v, s.uy), vDot(v, s.uz)}
}

func (s *solid) toWorldDir(n vec3) vec3 {
	return vec3{
		n.x*s.ux.x + n.y*s.uy.x + n.z*s.uz.x,
		n.x*s.ux.y + n.y*s.uy.y + n.z*s.uz.y,
		n.x*s.ux.z + n.y*s.uy.z + n.z*s.uz.z,
	}
}

var hexNormals = func() [6][2]float64 {
	var out [6][2]float64
	for i := range 6 {
		a := float64(i) * math.Pi / 3
		out[i] = [2]float64{math.Cos(a), math.Sin(a)}
	}
	return out
}()

func (s *solid) intersect(ro, rd vec3) (t float64, worldN, localHit vec3, hit bool) {
	// Fast bounding-sphere cull.
	oc := vSub(ro, s.center)
	b := vDot(oc, rd)
	c := vDot(oc, oc) - s.boundR*s.boundR
	if c > 0 && b > 0 {
		return 0, vec3{}, vec3{}, false
	}
	if b*b-c < 0 {
		return 0, vec3{}, vec3{}, false
	}

	lo := s.toLocal(oc)
	ld := s.toLocal(rd)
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
		// Apex at y = +hh, circular base of radius rad at y = -hh.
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

	case shapeHexPrism:
		tMin, tMax := 1e-3, bestT
		var nEnter vec3
		// Top & bottom planes: ±y <= hh.
		for _, sgn := range [2]float64{-1, 1} {
			num := s.hh - sgn*lo.y
			den := sgn * ld.y
			if math.Abs(den) < 1e-9 {
				if num < 0 {
					return 0, vec3{}, vec3{}, false
				}
				continue
			}
			cand := num / den
			if den < 0 {
				if cand > tMin {
					tMin = cand
					nEnter = vec3{0, sgn, 0}
				}
			} else if cand < tMax {
				tMax = cand
			}
		}
		for _, hn := range hexNormals {
			num := s.rad - (hn[0]*lo.x + hn[1]*lo.z)
			den := hn[0]*ld.x + hn[1]*ld.z
			if math.Abs(den) < 1e-9 {
				if num < 0 {
					return 0, vec3{}, vec3{}, false
				}
				continue
			}
			cand := num / den
			if den < 0 {
				if cand > tMin {
					tMin = cand
					nEnter = vec3{hn[0], 0, hn[1]}
				}
			} else if cand < tMax {
				tMax = cand
			}
		}
		if tMin <= tMax && tMin < bestT && (nEnter != (vec3{})) {
			bestT = tMin
			bestN = nEnter
		}
	}

	if bestT == math.MaxFloat64 {
		return 0, vec3{}, vec3{}, false
	}
	lp := vAdd(lo, vScale(ld, bestT))
	return bestT, vNorm(s.toWorldDir(bestN)), lp, true
}

const (
	qStackTop = iota
	qStackBase
	qPointedByCone
	qClosestCamera
)

type clause struct {
	kind   int
	anchor int
	target int
}

func clausePhrase(c clause, solids []solid, lang string) string {
	switch c.kind {
	case qStackTop:
		a := solids[c.anchor].label(lang)
		switch lang {
		case prompt.ZhTW:
			return fmt.Sprintf("疊在%s正上方的立體物", a)
		case prompt.En:
			return fmt.Sprintf("the 3D object stacked directly on top of the %s", a)
		default:
			return fmt.Sprintf("叠在%s正上方的立体物", a)
		}
	case qStackBase:
		a := solids[c.anchor].label(lang)
		switch lang {
		case prompt.ZhTW:
			return fmt.Sprintf("在下方托住%s的底座立體物", a)
		case prompt.En:
			return fmt.Sprintf("the base 3D object supporting the %s from underneath", a)
		default:
			return fmt.Sprintf("在下方托住%s的底座立体物", a)
		}
	case qPointedByCone:
		a := solids[c.anchor].label(lang)
		switch lang {
		case prompt.ZhTW:
			return fmt.Sprintf("被%s尖端所指向的立體物", a)
		case prompt.En:
			return fmt.Sprintf("the 3D object pointed at by the sharp tip of the %s", a)
		default:
			return fmt.Sprintf("被%s尖端所指向的立体物", a)
		}
	default:
		switch lang {
		case prompt.ZhTW:
			return "桌面上離鏡頭最近（最靠前）的那個立體物"
		case prompt.En:
			return "the 3D object closest to the viewer at the front edge of the table"
		default:
			return "桌面上离镜头最近（最靠前）的那个立体物"
		}
	}
}

func buildPrompt(variant int, solids []solid, c0, c1 clause) prompt.Text {
	p0CN, p1CN := clausePhrase(c0, solids, prompt.ZhCN), clausePhrase(c1, solids, prompt.ZhCN)
	p0TW, p1TW := clausePhrase(c0, solids, prompt.ZhTW), clausePhrase(c1, solids, prompt.ZhTW)
	p0EN, p1EN := clausePhrase(c0, solids, prompt.En), clausePhrase(c1, solids, prompt.En)
	switch variant % 4 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("观察三维桌面场景，先点击%s，再点击%s", p0CN, p1CN),
			prompt.ZhTW: fmt.Sprintf("觀察三維桌面場景，先點擊%s，再點擊%s", p0TW, p1TW),
			prompt.En:   fmt.Sprintf("Inspect the 3D scene: first click %s, then click %s", p0EN, p1EN),
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("请按顺序点选立体目标：1) %s；2) %s", p0CN, p1CN),
			prompt.ZhTW: fmt.Sprintf("請按順序點選立體目標：1) %s；2) %s", p0TW, p1TW),
			prompt.En:   fmt.Sprintf("Select in sequence: (1) %s, (2) %s", p0EN, p1EN),
		}
	case 3:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("按先后顺序找出三维物体：%s → %s", p0CN, p1CN),
			prompt.ZhTW: fmt.Sprintf("按先後順序找出三維物體：%s → %s", p0TW, p1TW),
			prompt.En:   fmt.Sprintf("Find and click in 3D space: %s -> %s", p0EN, p1EN),
		}
	default:
		return prompt.Text{
			prompt.ZhCN: "依次点击：" + strings.Join([]string{"①" + p0CN, "②" + p1CN}, "，"),
			prompt.ZhTW: "依次點擊：" + strings.Join([]string{"①" + p0TW, "②" + p1TW}, "，"),
			prompt.En:   "Click in order: " + strings.Join([]string{"① " + p0EN, "② " + p1EN}, "; "),
		}
	}
}

func makeSolid(r *rand.Rand, shape, col int, pos vec3, rad, hh float64) solid {
	ux, uy, uz := uprightBasis(r.Float64() * math.Pi)
	if shape == shapeSphere {
		hh = rad
	}
	return solid{
		shape:    shape,
		color:    col,
		center:   pos,
		ux:       ux,
		uy:       uy,
		uz:       uz,
		rad:      rad,
		hh:       hh,
		boundR:   math.Hypot(rad, hh) * 1.16,
		texPhase: r.Float64() * 10,
	}
}

func buildScene(r *rand.Rand) ([]solid, []clause) {
	// Pick unique (color, shape) combinations: index 0 is reserved for the horizontal pointer cone.
	coneColor := r.IntN(len(palette))
	flatBases := []int{shapeCylinder, shapeCube, shapeHexPrism}

	type pair struct{ c, s int }
	used := map[pair]bool{{coneColor, shapeCone}: true}
	pickUnique := func(allowedShapes []int) pair {
		for {
			p := pair{r.IntN(len(palette)), allowedShapes[r.IntN(len(allowedShapes))]}
			if !used[p] {
				used[p] = true
				return p
			}
		}
	}
	allShapes := []int{shapeSphere, shapeCylinder, shapeCube, shapeCone, shapeHexPrism}
	basePair := pickUnique(flatBases)
	topPair := pickUnique(allShapes)
	pointedPair := pickUnique([]int{shapeSphere, shapeCylinder, shapeCube, shapeHexPrism})
	frontPair := pickUnique([]int{shapeSphere, shapeCylinder, shapeCube, shapeHexPrism})
	extraPair := pickUnique(allShapes)

	// Left/right flip so scenes never memorize a fixed side.
	flipX := 1.0
	if r.IntN(2) == 0 {
		flipX = -1.0
	}

	// 0: Stacked base on one side of mid/back table.
	bx := flipX * (1.42 + (r.Float64()*2-1)*0.16)
	bz := 0.55 + (r.Float64()*2-1)*0.22
	baseHH := 0.30 + r.Float64()*0.04
	baseRad := 0.42
	if basePair.s == shapeCube {
		baseRad = 0.34
	}
	sBase := makeSolid(r, basePair.s, basePair.c, vec3{bx, baseHH, bz}, baseRad, baseHH)

	// 1: Stacked top resting flush on sBase.
	topHH := 0.30
	topRad := 0.30
	if topPair.s == shapeCone {
		topHH = 0.36
		topRad = 0.31
	} else if topPair.s == shapeCube {
		topRad = 0.25
		topHH = 0.25
	}
	sTop := makeSolid(r, topPair.s, topPair.c, vec3{bx, 2*baseHH + topHH, bz}, topRad, topHH)

	// 2 & 3: Pointer cone on opposite side aiming directly at pointed target.
	cx := -flipX * (1.52 + (r.Float64()*2-1)*0.12)
	cz := 0.85 + (r.Float64()*2-1)*0.18
	px := -flipX * (0.22 + r.Float64()*0.20)
	pz := 0.32 + (r.Float64()*2-1)*0.16
	pRad, pHH := 0.34, 0.34
	if pointedPair.s == shapeCube {
		pRad, pHH = 0.29, 0.29
	}
	sPointed := makeSolid(r, pointedPair.s, pointedPair.c, vec3{px, pHH, pz}, pRad, pHH)

	coneRad, coneHH := 0.27, 0.46
	sCone := solid{
		shape:    shapeCone,
		color:    coneColor,
		center:   vec3{cx, coneRad, cz},
		rad:      coneRad,
		hh:       coneHH,
		boundR:   math.Hypot(coneRad, coneHH) * 1.05,
		texPhase: r.Float64() * 10,
	}
	sCone.ux, sCone.uy, sCone.uz = aimedHorizontalBasis(vSub(sPointed.center, sCone.center))

	// 4: Foreground object strictly closest to viewer at front edge (z ≈ -1.26).
	fx := (r.Float64()*2 - 1) * 0.85
	fz := -1.24 + (r.Float64()*2-1)*0.08
	fRad, fHH := 0.31, 0.31
	if frontPair.s == shapeCube {
		fRad, fHH = 0.26, 0.26
	}
	sFront := makeSolid(r, frontPair.s, frontPair.c, vec3{fx, fHH, fz}, fRad, fHH)

	// 5: Extra back-table distractor well clear of the cone's pointing ray.
	ex := flipX * (0.25 + r.Float64()*0.24)
	ez := 1.42 + (r.Float64()*2-1)*0.12
	eRad, eHH := 0.32, 0.34
	if extraPair.s == shapeCube {
		eRad, eHH = 0.27, 0.27
	}
	sExtra := makeSolid(r, extraPair.s, extraPair.c, vec3{ex, eHH, ez}, eRad, eHH)

	solids := []solid{sBase, sTop, sCone, sPointed, sFront, sExtra}

	stackClause := clause{kind: qStackTop, anchor: 0, target: 1}
	if r.IntN(2) == 0 {
		stackClause = clause{kind: qStackBase, anchor: 1, target: 0}
	}
	clauses := []clause{
		stackClause,
		{kind: qPointedByCone, anchor: 2, target: 3},
		{kind: qClosestCamera, anchor: -1, target: 4},
	}
	return solids, clauses
}

// Generate renders a 3D scene and asks 2 ordered 3D spatial-relation questions.
func Generate(r *rand.Rand, _ imagegen.Source) (click.Puzzle, error) {
	eye := vec3{0, 3.25, -4.85}
	look := vec3{0, 0.38, 0.12}
	fwd := vNorm(vSub(look, eye))
	right := vNorm(vCross(vec3{0, 1, 0}, fwd))
	// Wait: in right-handed coordinates looking towards +z, cross(up, fwd) points +x!
	// Let's verify: up=(0,1,0), fwd=(0, -0.5, 0.86) -> up×fwd = (0.86, 0, 0) = +x (screen right)!
	up := vCross(fwd, right)
	lightDir := vNorm(vec3{-0.48, 0.78, -0.40})
	const focal = 1.78

	for range 25 {
		solids, clauses := buildScene(r)
		// Verify cone ray does not pass near any non-pointed object.
		cone := solids[2]
		coneClear := true
		for idx, s := range solids {
			if idx == 2 || idx == 3 {
				continue
			}
			toObj := vSub(s.center, cone.center)
			toObj.y = 0
			dist := math.Sqrt(vDot(toObj, toObj))
			if dist < 1e-6 {
				continue
			}
			cosAng := vDot(vScale(toObj, 1/dist), cone.uy)
			if cosAng > math.Cos(32*math.Pi/180) && dist < 2.6 {
				coneClear = false
				break
			}
		}
		if !coneClear {
			continue
		}

		img := image.NewRGBA(image.Rect(0, 0, Width, Height))
		var sumX, sumY [6]float64
		var count [6]int

		aspect := float64(Width) / float64(Height)
		invH := 2.0 / float64(Height)
		tableTint := 0.94 + r.Float64()*0.10

		for py := range Height {
			ndcY := 1.0 - (float64(py)+0.5)*invH
			for px := range Width {
				ndcX := ((float64(px)+0.5)*invH - aspect)
				rd := vNorm(vec3{
					fwd.x*focal + right.x*ndcX + up.x*ndcY,
					fwd.y*focal + right.y*ndcX + up.y*ndcY,
					fwd.z*focal + right.z*ndcX + up.z*ndcY,
				})

				bestT := math.MaxFloat64
				hitObj := -1
				var hitN, localP vec3
				for idx := range solids {
					if t, n, lp, ok := solids[idx].intersect(eye, rd); ok && t < bestT {
						bestT = t
						hitObj = idx
						hitN = n
						localP = lp
					}
				}

				// Tabletop plane y = 0 inside studio mat x in [-2.65, 2.65], z in [-1.85, 2.15].
				tableT := math.MaxFloat64
				if rd.y < -1e-5 {
					t := -eye.y / rd.y
					if t > 1e-3 && t < bestT {
						hp := vAdd(eye, vScale(rd, t))
						if math.Abs(hp.x) <= 2.65 && hp.z >= -1.85 && hp.z <= 2.15 {
							tableT = t
						}
					}
				}

				var cr, cg, cb float64
				switch {
				case tableT < bestT:
					hp := vAdd(eye, vScale(rd, tableT))
					// Perspective studio grid mat aids 3D depth & grounding perception.
					gx := int(math.Floor((hp.x + 10) * 1.8))
					gz := int(math.Floor((hp.z + 10) * 1.8))
					base := 0.80 * tableTint
					if (gx+gz)&1 == 0 {
						base = 0.73 * tableTint
					}
					// Table bevel border.
					edge := math.Min(2.65-math.Abs(hp.x), math.Min(hp.z+1.85, 2.15-hp.z))
					if edge < 0.08 {
						base *= 0.68
					}
					// Cast shadow onto tabletop.
					shadow := 1.0
					sOrig := vec3{hp.x, 0.003, hp.z}
					for idx := range solids {
						if _, _, _, blocked := solids[idx].intersect(sOrig, lightDir); blocked {
							shadow = 0.54
							break
						}
					}
					cr = base * shadow * 0.96
					cg = base * shadow * 0.97
					cb = base * shadow * 1.01

				case hitObj >= 0:
					s := solids[hitObj]
					hp := vAdd(eye, vScale(rd, bestT))
					sumX[hitObj] += float64(px) + 0.5
					sumY[hitObj] += float64(py) + 0.5
					count[hitObj]++

					baseRGB := palette[s.color].rgb
					// Subtle 3D procedural surface grain prevents flat-colour blob shortcuts.
					grain := 1.0 + 0.08*math.Sin(localP.x*14+localP.y*11+localP.z*13+s.texPhase)
					diff := math.Max(0, vDot(hitN, lightDir))
					shadow := 1.0
					sOrig := vAdd(hp, vScale(hitN, 0.006))
					for idx := range solids {
						if idx == hitObj {
							continue
						}
						if _, _, _, blocked := solids[idx].intersect(sOrig, lightDir); blocked {
							shadow = 0.55
							break
						}
					}
					halfV := vNorm(vSub(lightDir, rd))
					spec := math.Pow(math.Max(0, vDot(hitN, halfV)), 26) * 0.32 * shadow
					hemi := 0.30 + 0.12*(0.5*(hitN.y+1))
					lit := hemi + 0.68*diff*shadow
					cr = baseRGB[0]*grain*lit + spec
					cg = baseRGB[1]*grain*lit + spec
					cb = baseRGB[2]*grain*lit + spec

				default:
					// Studio backdrop gradient.
					v := float64(py) / float64(Height)
					cr = 0.88 - 0.14*v
					cg = 0.90 - 0.13*v
					cb = 0.94 - 0.10*v
				}

				off := img.PixOffset(px, py)
				img.Pix[off] = uint8(math.Max(0, math.Min(255, math.Round(cr*255))))
				img.Pix[off+1] = uint8(math.Max(0, math.Min(255, math.Round(cg*255))))
				img.Pix[off+2] = uint8(math.Max(0, math.Min(255, math.Round(cb*255))))
				img.Pix[off+3] = 255
			}
		}

		// Verify every solid has clear screen visibility (>= 180 px).
		allVisible := true
		for idx := range solids {
			if count[idx] < 180 {
				allVisible = false
				break
			}
		}
		if !allVisible {
			continue
		}

		r.Shuffle(len(clauses), func(i, j int) { clauses[i], clauses[j] = clauses[j], clauses[i] })
		c0, c1 := clauses[0], clauses[1]
		t0, t1 := c0.target, c1.target
		x0, y0 := sumX[t0]/float64(count[t0]), sumY[t0]/float64(count[t0])
		x1, y1 := sumX[t1]/float64(count[t1]), sumY[t1]/float64(count[t1])
		if math.Hypot(x0-x1, y0-y1) < 34 {
			continue
		}
		r0 := math.Max(14, math.Min(22, math.Sqrt(float64(count[t0])/math.Pi)*1.15))
		r1 := math.Max(14, math.Min(22, math.Sqrt(float64(count[t1])/math.Pi)*1.15))

		imagegen.Finish(r, img)
		url, err := imagegen.JPEG(r, img)
		if err != nil {
			return click.Puzzle{}, err
		}
		pt := buildPrompt(r.IntN(4), solids, c0, c1)
		return click.Puzzle{
			Image:   url,
			Prompt:  pt[prompt.ZhCN],
			Prompts: pt,
			Width:   Width,
			Height:  Height,
			Targets: []click.Target{{X: x0, Y: y0, R: r0}, {X: x1, Y: y1, R: r1}},
		}, nil
	}
	return click.Puzzle{}, fmt.Errorf("spatial3d: failed to construct unobstructed 3D scene")
}
