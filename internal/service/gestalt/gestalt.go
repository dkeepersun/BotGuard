// Package gestalt generates perceptual-grouping and 3D-topology grid challenges
// ("gestalt").
//
// Each 320×200 puzzle is divided into a 2×4 grid (2 or 3 answer cells) using
// one of two randomized perceptual mechanisms:
//  1. Kanizsa illusory contours: Pac-Man corner inducers align inward to evoke
//     a borderless illusory triangle or quadrilateral via human V2 modal
//     completion while zero physical edge pixels exist between the discs.
//  2. 3D interlocked rope rings (Hopf link vs unlinked stack): every cell holds
//     two overlapping coloured 3D rings with identical 2D silhouettes; answer
//     cells alternate over/under crossings (linked), whereas distractor cells
//     have one ring passing over at both crossings (unlinked).
package gestalt

import (
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"slices"

	"github.com/dkeepersun/BotGuard/internal/service/grid"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width  = 320
	Height = 200
	Rows   = 2
	Cols   = 4
)

func kanizsaPrompt(variant, sides int) prompt.Text {
	cnShape, twShape, enShape := "三角形", "三角形", "triangle"
	if sides == 4 {
		cnShape, twShape, enShape = "四边形", "四邊形", "four-sided quadrilateral"
	}
	switch variant % 3 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: "找出所有由圆饼缺口向内围出隐形【" + cnShape + "】轮廓的方格",
			prompt.ZhTW: "找出所有由圓餅缺口向內圍出隱形【" + twShape + "】輪廓的方格",
			prompt.En:   "Find all cells where the notched discs align inward to form an illusory " + enShape,
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: "请勾选缺口对齐形成错觉【" + cnShape + "】的全部格子（缺口错开或其它形状不选）",
			prompt.ZhTW: "請勾選缺口對齊形成錯覺【" + twShape + "】的全部格子（缺口錯開或其它形狀不選）",
			prompt.En:   "Mark every tile enclosing a phantom " + enShape + " between the Pac-Man cutouts (skip misaligned or other shapes)",
		}
	default:
		return prompt.Text{
			prompt.ZhCN: "请选出所有由缺口围出隐形【" + cnShape + "】的方格",
			prompt.ZhTW: "請選出所有由缺口圍出隱形【" + twShape + "】的方格",
			prompt.En:   "Select every cell whose inward cutouts form an illusory " + enShape,
		}
	}
}

func ringsPrompt(variant int) prompt.Text {
	switch variant % 3 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: "找出所有两个圆环真正【互相穿插锁扣在一起】的方格（仅上下叠放未扣住的不要选）",
			prompt.ZhTW: "找出所有兩個圓環真正【互相穿插鎖扣在一起】的方格（僅上下疊放未扣住的不要選）",
			prompt.En:   "Find all cells where the two rings are physically interlocked (skip pairs where one ring merely rests on top of the other)",
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: "请勾选双环一上一下互相套住的全部格子；直接平叠在上面可分开的不要选",
			prompt.ZhTW: "請勾選雙環一上一下互相套住的全部格子；直接平疊在上面可分開的不要選",
			prompt.En:   "Pick every tile showing two linked rings hooked through each other, ignoring unlinked rings stacked flat",
		}
	default:
		return prompt.Text{
			prompt.ZhCN: "请选出所有两个圆环真正【互相扣连套住】的方格，单纯上下叠放的不选",
			prompt.ZhTW: "請選出所有兩個圓環真正【互相扣連套住】的方格，單純上下疊放的不選",
			prompt.En:   "Select every cell where the two rings are interlocked (linked together); skip unlinked stacked pairs",
		}
	}
}

func drawKanizsaCell(r *rand.Rand, img *image.RGBA, cx, cy float64, sides int, aligned bool) {
	verts := make([][2]float64, sides)
	baseRot := (r.Float64()*2 - 1) * 0.75
	polyRad := 22.0 + (r.Float64()*2-1)*1.8
	if sides == 3 {
		polyRad = 23.5 + (r.Float64()*2-1)*1.8
	}
	for k := range sides {
		ang := baseRot - math.Pi/2 + 2*math.Pi*float64(k)/float64(sides)
		rr := polyRad + (r.Float64()*2-1)*1.4
		verts[k] = [2]float64{cx + rr*math.Cos(ang), cy + rr*math.Sin(ang)}
	}

	discCol := imagegen.HSV(r.Float64()*360, 0.68+r.Float64()*0.20, 0.28+r.Float64()*0.14)
	discRad := 10.6 + r.Float64()*1.0

	// Precompute misalignment twists when !aligned so no closed illusory shape emerges.
	twists := make([]float64, sides)
	if !aligned {
		for k := range sides {
			sgn := 1.0
			if k%2 == 1 {
				sgn = -1.0
			}
			twists[k] = sgn * (1.05 + r.Float64()*1.25)
		}
	}

	for k := range sides {
		v := verts[k]
		prev := verts[(k+sides-1)%sides]
		next := verts[(k+1)%sides]
		u1x, u1y := prev[0]-v[0], prev[1]-v[1]
		u2x, u2y := next[0]-v[0], next[1]-v[1]
		l1, l2 := math.Hypot(u1x, u1y), math.Hypot(u2x, u2y)
		u1x, u1y = u1x/l1, u1y/l1
		u2x, u2y = u2x/l2, u2y/l2

		// Bisector and half-angle of the wedge cutout.
		bx, by := u1x+u2x, u1y+u2y
		bl := math.Hypot(bx, by)
		bx, by = bx/bl, by/bl
		cosHalf := math.Max(-1, math.Min(1, bx*u1x+by*u1y))
		if !aligned {
			ct, st := math.Cos(twists[k]), math.Sin(twists[k])
			bx, by = bx*ct-by*st, bx*st+by*ct
		}

		x0, y0 := int(v[0]-discRad-2), int(v[1]-discRad-2)
		x1, y1 := int(v[0]+discRad+3), int(v[1]+discRad+3)
		for py := max(0, y0); py < min(Height, y1); py++ {
			for px := max(0, x0); px < min(Width, x1); px++ {
				dx, dy := float64(px)+0.5-v[0], float64(py)+0.5-v[1]
				d := math.Hypot(dx, dy)
				if d > discRad+0.5 {
					continue
				}
				if d > 0.4 {
					// Inside wedge mouth -> leave crisp background visible!
					if (dx*bx+dy*by)/d >= cosHalf {
						continue
					}
				}
				cov := math.Max(0, math.Min(1, discRad+0.5-d))
				imagegen.Blend(img, px, py, discCol, cov)
			}
		}
	}
}

func paintRingPixel(img *image.RGBA, px, py int, d float64, col color.RGBA) {
	const halfW = 3.3
	const rimW = 4.4
	if d > rimW+0.5 {
		return
	}
	dark := color.RGBA{24, 28, 36, 255}
	if d > halfW {
		cov := math.Max(0, math.Min(1, rimW+0.5-d))
		imagegen.Blend(img, px, py, dark, cov)
		return
	}
	if d < 1.25 {
		mix := (1.25 - d) / 1.25 * 0.55
		hi := color.RGBA{
			uint8(min(255, int(float64(col.R)*(1-mix)+255*mix))),
			uint8(min(255, int(float64(col.G)*(1-mix)+255*mix))),
			uint8(min(255, int(float64(col.B)*(1-mix)+255*mix))),
			255,
		}
		imagegen.Blend(img, px, py, hi, 1)
		return
	}
	imagegen.Blend(img, px, py, col, 1)
}

func drawRingsCell(r *rand.Rand, img *image.RGBA, cx, cy float64, linked bool) {
	ang := (r.Float64()*2 - 1) * 1.15
	ux, uy := math.Cos(ang), math.Sin(ang)
	vx, vy := -uy, ux

	ringR := 16.2 + (r.Float64()*2-1)*0.8
	sep := 14.4 + (r.Float64()*2-1)*0.8
	c0x, c0y := cx-0.5*sep*ux, cy-0.5*sep*uy
	c1x, c1y := cx+0.5*sep*ux, cy+0.5*sep*uy

	h0 := r.Float64() * 360
	h1 := math.Mod(h0+115+r.Float64()*130, 360)
	col0 := imagegen.HSV(h0, 0.80, 0.86)
	col1 := imagegen.HSV(h1, 0.80, 0.86)

	ring0OverTop := r.IntN(2) == 0
	ring0OverBot := ring0OverTop
	if linked {
		ring0OverBot = !ring0OverTop
	}

	const reach = 31
	x0, y0 := max(0, int(cx)-reach), max(0, int(cy)-reach)
	x1, y1 := min(Width, int(cx)+reach+1), min(Height, int(cy)+reach+1)
	const shadW = 6.3
	const rimW = 4.4

	for py := y0; py < y1; py++ {
		fy := float64(py) + 0.5
		for px := x0; px < x1; px++ {
			fx := float64(px) + 0.5
			d0 := math.Abs(math.Hypot(fx-c0x, fy-c0y) - ringR)
			d1 := math.Abs(math.Hypot(fx-c1x, fy-c1y) - ringR)
			if d0 > shadW && d1 > shadW {
				continue
			}
			side := (fx-cx)*vx + (fy-cy)*vy
			zeroOnTop := ring0OverTop
			if side < 0 {
				zeroOnTop = ring0OverBot
			}

			if zeroOnTop {
				paintRingPixel(img, px, py, d1, col1)
				if d1 <= rimW+0.5 && d0 <= shadW {
					a := 0.48 * math.Max(0, math.Min(1, (shadW-d0)/2.2))
					imagegen.Blend(img, px, py, color.RGBA{10, 14, 22, 255}, a)
				}
				paintRingPixel(img, px, py, d0, col0)
			} else {
				paintRingPixel(img, px, py, d0, col0)
				if d0 <= rimW+0.5 && d1 <= shadW {
					a := 0.48 * math.Max(0, math.Min(1, (shadW-d1)/2.2))
					imagegen.Blend(img, px, py, color.RGBA{10, 14, 22, 255}, a)
				}
				paintRingPixel(img, px, py, d1, col1)
			}
		}
	}
}

// Generate creates a 2×4 Gestalt or topological-ring grid puzzle.
func Generate(r *rand.Rand, src imagegen.Source) (grid.Puzzle, error) {
	total := Rows * Cols
	ansCount := 2 + r.IntN(2) // 2 or 3 answer cells
	ans := slices.Clone(r.Perm(total)[:ansCount])
	slices.Sort(ans)

	bg, _ := src.Background(r, Width, Height)
	// Bright clean paper surface so Kanizsa illusory brightness and 3D crossing
	// shadows read effortlessly at compact widget sizes.
	paper := color.RGBA{245, 247, 250, 255}
	for y := range Height {
		for x := range Width {
			imagegen.Blend(bg, x, y, paper, 0.72)
		}
	}

	var pt prompt.Text
	useRings := r.IntN(2) == 0
	if !useRings {
		wantSides := 3 + r.IntN(2) // 3 (triangle) or 4 (quadrilateral)
		otherSides := 7 - wantSides
		distIdx := 0
		for cell := range total {
			x0, y0, x1, y1 := grid.Cell(Width, Height, Rows, Cols, cell)
			cx := 0.5*(x0+x1) + (r.Float64()*2-1)*3.0
			cy := 0.5*(y0+y1) + (r.Float64()*2-1)*3.5
			if slices.Contains(ans, cell) {
				drawKanizsaCell(r, bg, cx, cy, wantSides, true)
				continue
			}
			// Mix of other illusory polygon and misaligned non-contour inducers.
			if distIdx%2 == 0 {
				drawKanizsaCell(r, bg, cx, cy, otherSides, true)
			} else {
				drawKanizsaCell(r, bg, cx, cy, wantSides, false)
			}
			distIdx++
		}
		pt = kanizsaPrompt(r.IntN(3), wantSides)
	} else {
		for cell := range total {
			x0, y0, x1, y1 := grid.Cell(Width, Height, Rows, Cols, cell)
			cx := 0.5*(x0+x1) + (r.Float64()*2-1)*3.5
			cy := 0.5*(y0+y1) + (r.Float64()*2-1)*4.0
			drawRingsCell(r, bg, cx, cy, slices.Contains(ans, cell))
		}
		pt = ringsPrompt(r.IntN(3))
	}

	grid.Divide(bg, Rows, Cols)
	imagegen.Finish(r, bg)
	url, err := imagegen.JPEG(r, bg)
	if err != nil {
		return grid.Puzzle{}, err
	}
	return grid.Puzzle{
		Image:   url,
		Prompt:  pt[prompt.ZhCN],
		Prompts: pt,
		Width:   Width,
		Height:  Height,
		Rows:    Rows,
		Cols:    Cols,
		Answer:  ans,
	}, nil
}
