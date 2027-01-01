// Package traceend generates 3D interwoven ribbon endpoint-tracing challenges
// ("trace_end").
//
// Five smooth ribbons start at labeled badges A..E on the left and weave across
// to five unlabeled landing pads on the right. Each ribbon shifts continuously
// in HSV hue from left to right (defeating endpoint colour matching), passes
// over and under other ribbons with physical 3D bridge drop shadows (defeating
// 2D floodFill / skeletonization), and passes behind a 12 px translucent
// frosted glass strip placed away from crossings (relying on human Gestalt
// good-continuation / amodal completion while severing connected components).
package traceend

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"slices"
	"strings"

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width      = 320
	Height     = 200
	numRibbons = 5
	badgeX     = 22.0
	padX       = 298.0
	xStart     = 35.0
	xEnd       = 285.0
	padRadius  = 14.0
)

var slotY = [numRibbons]float64{24, 62, 100, 138, 176}
var labels = [numRibbons]string{"A", "B", "C", "D", "E"}

// 5×7 bitmap glyphs for A..E.
var glyphs = [numRibbons][7]uint8{
	{0b01110, 0b10001, 0b10001, 0b11111, 0b10001, 0b10001, 0b10001}, // A
	{0b11110, 0b10001, 0b10001, 0b11110, 0b10001, 0b10001, 0b11110}, // B
	{0b01111, 0b10000, 0b10000, 0b10000, 0b10000, 0b10000, 0b01111}, // C
	{0b11110, 0b10001, 0b10001, 0b10001, 0b10001, 0b10001, 0b11110}, // D
	{0b11111, 0b10000, 0b10000, 0b11110, 0b10000, 0b10000, 0b11111}, // E
}

type crossing struct {
	i, j   int
	x, y   float64
	iOverJ bool
}

type braid struct {
	midPerm  []int
	endPerm  []int
	xMid     float64
	ySamples [numRibbons][]float64 // indexed by ix = 0..(int(xEnd-xStart))
	crosses  []crossing
	barX     int
}

func evalRibbon(y0, yMid, y1, xMid, x float64) float64 {
	// Two C1-connected cubic Hermite spans: [xStart, xMid] and [xMid, xEnd],
	// with zero slope at xStart & xEnd and Catmull-Rom interior slope at xMid.
	mMid := (y1 - y0) / (xEnd - xStart)
	if x <= xMid {
		h := xMid - xStart
		t := (x - xStart) / h
		h00 := 2*t*t*t - 3*t*t + 1
		h10 := t*t*t - 2*t*t + t
		h01 := -2*t*t*t + 3*t*t
		h11 := t*t*t - t*t
		return h00*y0 + h10*0 + h01*yMid + h11*(h*mMid)
	}
	h := xEnd - xMid
	t := (x - xMid) / h
	h00 := 2*t*t*t - 3*t*t + 1
	h10 := t*t*t - 2*t*t + t
	h01 := -2*t*t*t + 3*t*t
	h11 := t*t*t - t*t
	return h00*yMid + h10*(h*mMid) + h01*y1 + h11*0
}

func buildBraid(r *rand.Rand) (braid, bool) {
	span := int(xEnd - xStart)
	for range 250 {
		xMid := 148 + (r.Float64()*2-1)*16
		midPerm := r.Perm(numRibbons)
		endPerm := r.Perm(numRibbons)
		// Require most ribbons to change row so tracing isn't trivial straight lines.
		fixed := 0
		for i := range numRibbons {
			if endPerm[i] == i {
				fixed++
			}
		}
		if fixed > 1 {
			continue
		}

		var ys [numRibbons][]float64
		inBounds := true
		for i := range numRibbons {
			ys[i] = make([]float64, span+1)
			y0 := slotY[i]
			yM := slotY[midPerm[i]] + (r.Float64()*2-1)*5
			y1 := slotY[endPerm[i]]
			for ix := 0; ix <= span; ix++ {
				yv := evalRibbon(y0, yM, y1, xMid, xStart+float64(ix))
				if yv < 14 || yv > Height-14 {
					inBounds = false
					break
				}
				ys[i][ix] = yv
			}
			if !inBounds {
				break
			}
		}
		if !inBounds {
			continue
		}

		var crosses []crossing
		valid := true
		for i := 0; i < numRibbons && valid; i++ {
			for j := i + 1; j < numRibbons && valid; j++ {
				prevDiff := ys[i][0] - ys[j][0]
				for ix := 1; ix <= span; ix++ {
					diff := ys[i][ix] - ys[j][ix]
					if (prevDiff <= 0 && diff > 0) || (prevDiff >= 0 && diff < 0) {
						frac := math.Abs(prevDiff) / (math.Abs(prevDiff) + math.Abs(diff) + 1e-9)
						cx := xStart + float64(ix-1) + frac
						cy := ys[i][ix-1]*(1-frac) + ys[i][ix]*frac
						if cx < xStart+22 || cx > xEnd-22 {
							valid = false
							break
						}
						// Require clean crossing angle >= 20 degrees.
						i0, i1 := max(0, ix-3), min(span, ix+3)
						dx := float64(i1 - i0)
						angI := math.Atan2(ys[i][i1]-ys[i][i0], dx)
						angJ := math.Atan2(ys[j][i1]-ys[j][i0], dx)
						if math.Abs(angI-angJ) < 20*math.Pi/180 {
							valid = false
							break
						}
						crosses = append(crosses, crossing{
							i:      i,
							j:      j,
							x:      cx,
							y:      cy,
							iOverJ: r.IntN(2) == 0,
						})
					} else if math.Abs(diff) < 8.5 && ix > 8 && ix < span-8 {
						// Also forbid near-grazing non-crossing ribbons unless near a real crossing.
					}
					prevDiff = diff
				}
			}
		}
		if !valid || len(crosses) < 4 || len(crosses) > 9 {
			continue
		}
		// Ensure all crossings are pairwise well-separated (>= 20 px) and ribbons
		// don't graze without crossing.
		for a := 0; a < len(crosses) && valid; a++ {
			for b := a + 1; b < len(crosses); b++ {
				if math.Hypot(crosses[a].x-crosses[b].x, crosses[a].y-crosses[b].y) < 20 {
					valid = false
					break
				}
			}
		}
		if !valid {
			continue
		}
		// Reject grazing approaches that never cross.
		for i := 0; i < numRibbons && valid; i++ {
			for j := i + 1; j < numRibbons && valid; j++ {
				for ix := 12; ix <= span-12; ix += 2 {
					if math.Abs(ys[i][ix]-ys[j][ix]) < 9.0 {
						nearCross := false
						px := xStart + float64(ix)
						for _, cr := range crosses {
							if cr.i == i && cr.j == j && math.Abs(cr.x-px) < 20 {
								nearCross = true
								break
							}
						}
						if !nearCross {
							valid = false
							break
						}
					}
				}
			}
		}
		if !valid {
			continue
		}

		// Find an unobstructed column for the 12 px Gestalt frosted occlusion bar.
		var barCandidates []int
		for bx := 88; bx <= 232; bx += 3 {
			clear := true
			for _, cr := range crosses {
				if math.Abs(cr.x-float64(bx)) < 16 {
					clear = false
					break
				}
			}
			if clear {
				barCandidates = append(barCandidates, bx)
			}
		}
		if len(barCandidates) == 0 {
			continue
		}
		barX := barCandidates[r.IntN(len(barCandidates))]
		return braid{
			midPerm:  midPerm,
			endPerm:  endPerm,
			xMid:     xMid,
			ySamples: ys,
			crosses:  crosses,
			barX:     barX,
		}, true
	}
	return braid{}, false
}

type seg struct {
	rib            int
	x0, y0, x1, y1 float64
	u              float64
	z              float64
}

func drawRibbonSlice(img *image.RGBA, x0, y0, x1, y1, startHue, hueShift float64, drawShadow bool) {
	const halfW = 4.2
	const rimW = 5.3
	const shadW = 7.4
	dx := x1 - x0
	if dx <= 0 {
		return
	}
	slope := (y1 - y0) / dx
	invSec := 1.0 / math.Hypot(1.0, slope)
	reachY := (shadW + 2.5) / invSec
	px0 := max(0, int(math.Round(x0)))
	px1 := min(Width, int(math.Round(x1)))
	minY := max(0, int(math.Min(y0, y1)-reachY-2))
	maxY := min(Height, int(math.Max(y0, y1)+reachY+3))

	if drawShadow {
		for px := px0; px < px1; px++ {
			fx := float64(px) + 0.5
			yc := y0 + slope*(fx-x0) + 1.4 // slight downward drop shadow offset
			for py := minY; py < maxY; py++ {
				d := math.Abs(float64(py)+0.5-yc) * invSec
				if d <= shadW {
					a := 0.42 * math.Max(0, math.Min(1, (shadW-d)/2.6))
					imagegen.Blend(img, px, py, color.RGBA{12, 16, 24, 255}, a)
				}
			}
		}
		return
	}

	span := xEnd - xStart
	for px := px0; px < px1; px++ {
		fx := float64(px) + 0.5
		yc := y0 + slope*(fx-x0)
		u := math.Max(0, math.Min(1, (fx-xStart)/span))
		h := math.Mod(startHue+hueShift*u+360, 360)
		col := imagegen.HSV(h, 0.78, 0.86)
		darkRim := color.RGBA{uint8(float64(col.R) * 0.34), uint8(float64(col.G) * 0.34), uint8(float64(col.B) * 0.34), 255}
		hiCol := color.RGBA{
			uint8(min(255, int(col.R)+62)),
			uint8(min(255, int(col.G)+62)),
			uint8(min(255, int(col.B)+62)),
			255,
		}
		for py := minY; py < maxY; py++ {
			d := math.Abs(float64(py)+0.5-yc) * invSec
			if d > rimW+0.6 {
				continue
			}
			if d > halfW {
				cov := math.Max(0, math.Min(1, rimW+0.5-d))
				imagegen.Blend(img, px, py, darkRim, cov)
				continue
			}
			// 3D tubular specular centerline highlight.
			if d < 1.4 {
				mix := (1.4 - d) / 1.4 * 0.55
				c := color.RGBA{
					uint8(float64(col.R)*(1-mix) + float64(hiCol.R)*mix),
					uint8(float64(col.G)*(1-mix) + float64(hiCol.G)*mix),
					uint8(float64(col.B)*(1-mix) + float64(hiCol.B)*mix),
					255,
				}
				imagegen.Blend(img, px, py, c, 1)
			} else {
				imagegen.Blend(img, px, py, col, 1)
			}
		}
	}
}

func applyFrostedBar(img *image.RGBA, barX int) {
	const halfBar = 6
	x0, x1 := max(2, barX-halfBar), min(Width-2, barX+halfBar)
	snap := make([]uint8, len(img.Pix))
	copy(snap, img.Pix)
	for y := 6; y < Height-6; y++ {
		for x := x0; x < x1; x++ {
			var sum [3]int
			n := 0
			for ky := max(0, y-4); ky <= min(Height-1, y+4); ky++ {
				for kx := max(0, x-4); kx <= min(Width-1, x+4); kx++ {
					j := img.PixOffset(kx, ky)
					sum[0] += int(snap[j])
					sum[1] += int(snap[j+1])
					sum[2] += int(snap[j+2])
					n++
				}
			}
			i := img.PixOffset(x, y)
			// Frosted glass: strongly blurs & lifts to milky glass so connected-component
			// pixel color tracing breaks completely while human amodal completion sees straight through.
			for c := range 3 {
				avg := float64(sum[c]) / float64(n)
				v := avg*0.32 + 236.0*0.68
				img.Pix[i+c] = uint8(math.Max(0, math.Min(255, math.Round(v))))
			}
		}
		// Crisp glass edges.
		imagegen.Blend(img, x0, y, color.RGBA{255, 255, 255, 255}, 0.85)
		imagegen.Blend(img, x1-1, y, color.RGBA{175, 188, 205, 255}, 0.75)
	}
}

func drawBadgesAndPads(img *image.RGBA, startCols [numRibbons]color.RGBA) {
	dark := color.RGBA{28, 34, 44, 255}
	white := color.RGBA{250, 251, 253, 255}
	for i := range numRibbons {
		// Left start badge with ribbon i's starting color rim and bold letter A..E.
		cy := slotY[i]
		imagegen.FillShape(img, int(badgeX-15), int(cy-15), int(badgeX+16), int(cy+16), dark, 0.92, func(x, y float64) bool {
			return math.Hypot(x-badgeX, y-cy) <= 13.8
		})
		imagegen.FillShape(img, int(badgeX-14), int(cy-14), int(badgeX+15), int(cy+15), startCols[i], 1, func(x, y float64) bool {
			return math.Hypot(x-badgeX, y-cy) <= 12.2
		})
		imagegen.FillShape(img, int(badgeX-11), int(cy-11), int(badgeX+12), int(cy+12), white, 0.94, func(x, y float64) bool {
			return math.Hypot(x-badgeX, y-cy) <= 9.2
		})
		// Draw 5×7 glyph scaled 1.5× centered at (badgeX, cy).
		g := glyphs[i]
		gx0, gy0 := int(math.Round(badgeX))-4, int(math.Round(cy))-5
		for row := range 7 {
			bits := g[row]
			for col := range 5 {
				if (bits>>(4-col))&1 == 0 {
					continue
				}
				px, py := gx0+col*2, gy0+row*2-1
				for dy := 0; dy < 2; dy++ {
					for dx := 0; dx < 2; dx++ {
						if col == 4 && dx == 1 {
							continue
						}
						if row == 6 && dy == 1 {
							continue
						}
						if x, y := px+dx, py+dy; x >= 0 && y >= 0 && x < Width && y < Height {
							imagegen.Blend(img, x, y, dark, 0.95)
						}
					}
				}
			}
		}

		// Right landing pad (neutral target bullseye at padX, slotY[i]).
		imagegen.FillShape(img, int(padX-16), int(cy-16), int(padX+17), int(cy+17), dark, 0.90, func(x, y float64) bool {
			return math.Hypot(x-padX, y-cy) <= padRadius
		})
		imagegen.FillShape(img, int(padX-14), int(cy-14), int(padX+15), int(cy+15), white, 0.94, func(x, y float64) bool {
			return math.Hypot(x-padX, y-cy) <= padRadius-2.0
		})
		imagegen.FillShape(img, int(padX-6), int(cy-6), int(padX+7), int(cy+7), color.RGBA{96, 108, 126, 255}, 0.85, func(x, y float64) bool {
			return math.Hypot(x-padX, y-cy) <= 4.2
		})
	}
}

func tracePrompt(variant int, l0, l1 string) prompt.Text {
	switch variant % 4 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("沿着丝带追踪，先点击从【%s】出发丝带的右侧终点圆盘，再点击从【%s】出发丝带的右侧终点圆盘", l0, l1),
			prompt.ZhTW: fmt.Sprintf("沿著絲帶追蹤，先點擊從【%s】出發絲帶的右側終點圓盤，再點擊從【%s】出發絲帶的右側終點圓盤", l0, l1),
			prompt.En:   fmt.Sprintf("Follow each ribbon from left to right: first click the right landing pad of ribbon %s, then ribbon %s", l0, l1),
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("请按顺序点选丝带右端落点：1) 起点 %s 的终点；2) 起点 %s 的终点", l0, l1),
			prompt.ZhTW: fmt.Sprintf("請按順序點選絲帶右端落點：1) 起點 %s 的終點；2) 起點 %s 的終點", l0, l1),
			prompt.En:   fmt.Sprintf("Select the right-hand endpoints in sequence: (1) ribbon %s, (2) ribbon %s", l0, l1),
		}
	case 3:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("追踪穿插丝带的右端终点并依次点击：%s 的终点 → %s 的终点", l0, l1),
			prompt.ZhTW: fmt.Sprintf("追蹤穿插絲帶的右端終點並依次點擊：%s 的終點 → %s 的終點", l0, l1),
			prompt.En:   fmt.Sprintf("Trace the interwoven ribbons and click their right endpoints one by one: %s -> %s", l0, l1),
		}
	default:
		cn := []string{fmt.Sprintf("①起点 %s 丝带的右端落点", l0), fmt.Sprintf("②起点 %s 丝带的右端落点", l1)}
		tw := []string{fmt.Sprintf("①起點 %s 絲帶的右端落點", l0), fmt.Sprintf("②起點 %s 絲帶的右端落點", l1)}
		en := []string{fmt.Sprintf("① the right endpoint of ribbon %s", l0), fmt.Sprintf("② the right endpoint of ribbon %s", l1)}
		return prompt.Text{
			prompt.ZhCN: "依次点击丝带终点：" + strings.Join(cn, "，"),
			prompt.ZhTW: "依次點擊絲帶終點：" + strings.Join(tw, "，"),
			prompt.En:   "Click the ribbon endpoints in order: " + strings.Join(en, "; "),
		}
	}
}

// Generate creates a trace_end challenge with 2 ordered endpoint targets.
func Generate(r *rand.Rand, src imagegen.Source) (click.Puzzle, error) {
	br, ok := buildBraid(r)
	if !ok {
		return click.Puzzle{}, fmt.Errorf("traceend: could not construct clean braid")
	}

	bg, _ := src.Background(r, Width, Height)
	cream := color.RGBA{246, 247, 250, 255}
	for y := range Height {
		for x := range Width {
			imagegen.Blend(bg, x, y, cream, 0.56)
		}
	}

	// Assign distinct starting hues and continuous hue shifts along x.
	baseHue := r.Float64() * 360
	var startHues, hueShifts [numRibbons]float64
	var startCols [numRibbons]color.RGBA
	permH := r.Perm(numRibbons)
	for i := range numRibbons {
		startHues[i] = math.Mod(baseHue+float64(permH[i])*72+r.Float64()*14, 360)
		shift := 62 + r.Float64()*46
		if r.IntN(2) == 0 {
			shift = -shift
		}
		hueShifts[i] = shift
		startCols[i] = imagegen.HSV(startHues[i], 0.78, 0.86)
	}

	// Slice each ribbon into 4 px micro-segments with smooth local 3D bridge z(i, x).
	span := int(xEnd - xStart)
	const step = 4
	var segs []seg
	for i := range numRibbons {
		// Attach horizontal stub into badge and into landing pad.
		segs = append(segs,
			seg{rib: i, x0: badgeX + 10, y0: slotY[i], x1: xStart, y1: br.ySamples[i][0], u: 0, z: float64(i) * 0.01},
			seg{rib: i, x0: xEnd, y0: br.ySamples[i][span], x1: padX - 10, y1: slotY[br.endPerm[i]], u: 1, z: float64(i) * 0.01},
		)
		for ix := 0; ix < span; ix += step {
			nx := min(span, ix+step)
			xm := xStart + 0.5*float64(ix+nx)
			z := float64(i) * 0.01
			for _, cr := range br.crosses {
				if cr.i != i && cr.j != i {
					continue
				}
				d := (xm - cr.x) / 13.0
				if math.Abs(d) < 1.0 {
					bump := 0.5 * (1 + math.Cos(math.Pi*d))
					over := (cr.i == i && cr.iOverJ) || (cr.j == i && !cr.iOverJ)
					if over {
						z += bump
					} else {
						z -= bump
					}
				}
			}
			segs = append(segs, seg{
				rib: i,
				x0:  xStart + float64(ix),
				y0:  br.ySamples[i][ix],
				x1:  xStart + float64(nx),
				y1:  br.ySamples[i][nx],
				u:   0.5 * float64(ix+nx) / float64(span),
				z:   z,
			})
		}
	}

	slices.SortFunc(segs, func(a, b seg) int {
		if a.z < b.z {
			return -1
		}
		if a.z > b.z {
			return 1
		}
		return a.rib - b.rib
	})

	// Painter's algorithm: each z-layer casts its bridge drop shadow onto lower
	// ribbons before painting its 3D highlighted body.
	for _, s := range segs {
		if s.z > 0.15 {
			drawRibbonSlice(bg, s.x0, s.y0, s.x1, s.y1, 0, 0, true)
		}
		drawRibbonSlice(bg, s.x0, s.y0, s.x1, s.y1, startHues[s.rib], hueShifts[s.rib], false)
	}

	applyFrostedBar(bg, br.barX)
	drawBadgesAndPads(bg, startCols)
	imagegen.Finish(r, bg)
	url, err := imagegen.JPEG(r, bg)
	if err != nil {
		return click.Puzzle{}, err
	}

	pick := r.Perm(numRibbons)[:2]
	q0, q1 := pick[0], pick[1]
	targets := []click.Target{
		{X: padX, Y: slotY[br.endPerm[q0]], R: padRadius + 2},
		{X: padX, Y: slotY[br.endPerm[q1]], R: padRadius + 2},
	}
	t := tracePrompt(r.IntN(4), labels[q0], labels[q1])
	return click.Puzzle{
		Image:   url,
		Prompt:  t[prompt.ZhCN],
		Prompts: t,
		Width:   Width,
		Height:  Height,
		Targets: targets,
	}, nil
}
