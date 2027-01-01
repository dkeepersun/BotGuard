// Package gridcount generates counting grids: "select every cell with
// exactly 4 triangles". Counting is a weak spot of multimodal models (no
// model in Open CaptchaWorld solved its dice-counting task, and COGNITION
// lists counting among the hardest), and the 3×3 multi-select answer leaves
// a blind guess about one chance in 511 (docs/challenge-catalog.md §7.2).
//
// Every cell holds a few small shapes of mixed kinds and random colours.
// Cells that are not part of the answer prefer counts one off the asked
// number, so a rough estimate is not enough.
package gridcount

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"unicode/utf8"

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/grid"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width  = 320
	Height = 200
	Rows   = 2
	Cols   = 3
	// maxItems caps total shapes per 106×100 cell at 4 (instant subitizing).
	maxItems = 4
)

// shapes are the kinds a prompt can count; each stays recognisable when
// small and turned (squares are only tilted a little, or they would pass for
// diamonds).
// names translates the shape names (Traditional Chinese, English singular).
var names = map[string]struct{ tw, en string }{
	"圆": {"圓", "circle"}, "三角": {"三角", "triangle"}, "方块": {"方塊", "square"},
	"星": {"星", "star"}, "十字": {"十字", "cross"},
}

var (
	triPts  = [][2]float64{{0, -1}, {0.95, 0.72}, {-0.95, 0.72}}
	starPts = func() [][2]float64 {
		pts := make([][2]float64, 10)
		for i := range pts {
			rr := 1.0
			if i%2 == 1 {
				rr = 0.45
			}
			a := -math.Pi/2 + math.Pi*float64(i)/5
			pts[i] = [2]float64{math.Cos(a) * rr, math.Sin(a) * rr}
		}
		return pts
	}()
)

var shapes = []struct {
	name   string                  // Simplified Chinese; names has the others
	inside func(x, y float64) bool // unit coordinates, centred
	spin   float64                 // largest rotation, radians
}{
	{"圆", func(x, y float64) bool { return x*x+y*y <= 1 }, 0},
	{"三角", func(x, y float64) bool {
		return imagegen.InPolygon(x, y, triPts)
	}, math.Pi},
	{"方块", func(x, y float64) bool { return math.Abs(x) <= 0.8 && math.Abs(y) <= 0.8 }, 0.25},
	{"星", star, math.Pi},
	{"十字", func(x, y float64) bool {
		return math.Abs(x) <= 0.32 && math.Abs(y) <= 1 || math.Abs(y) <= 0.32 && math.Abs(x) <= 1
	}, math.Pi / 4},
}

func star(x, y float64) bool {
	return imagegen.InPolygon(x, y, starPts)
}

type item struct {
	shape   int
	x, y, r float64
	rot     float64
	fill    color.RGBA
}

// counts plans how many target shapes each cell holds: k cells with n, the
// rest preferring n±1 within [0, maxItems].
func counts(r *rand.Rand, n, k int) []int {
	out := make([]int, Rows*Cols)
	cells := r.Perm(Rows * Cols)
	for i, c := range cells {
		if i < k {
			out[c] = n
			continue
		}
		var near []int
		for _, v := range []int{n - 1, n + 1} {
			if v >= 0 && v <= maxItems {
				near = append(near, v)
			}
		}
		if r.IntN(8) > 0 {
			out[c] = near[r.IntN(len(near))]
			continue
		}
		for {
			v := r.IntN(maxItems + 1)
			if v != n {
				out[c] = v
				break
			}
		}
	}
	return out
}

// fill places want shapes of the target kind and some others in one cell
// (total <= maxItems = 4) without overlap; false when the cell is too crowded.
func fill(r *rand.Rand, cell int, target, want int) ([]item, bool) {
	x0, y0, x1, y1 := grid.Cell(Width, Height, Rows, Cols, cell)
	rem := maxItems - want
	others := 0
	if want == 0 {
		others = 2 + r.IntN(3) // 2..4
	} else if rem > 0 {
		lo := 0
		if rem >= 2 {
			lo = 1
		}
		others = lo + r.IntN(rem-lo+1)
	}
	var placed []click.Target
	var items []item
	for i := 0; i < want+others; i++ {
		kind := target
		if i >= want {
			kind = r.IntN(len(shapes) - 1)
			if kind >= target {
				kind++
			}
		}
		rad := 10.0 + r.Float64()*2.8
		found := false
		for try := 0; try < 200; try++ {
			x := x0 + 4 + rad + r.Float64()*(x1-x0-8-2*rad)
			y := y0 + 4 + rad + r.Float64()*(y1-y0-8-2*rad)
			if !click.Overlaps(placed, x, y, rad, 4) {
				placed = append(placed, click.Target{X: x, Y: y, R: rad})
				items = append(items, item{shape: kind, x: x, y: y, r: rad, rot: (r.Float64()*2 - 1) * shapes[kind].spin,
					fill: imagegen.HSV(r.Float64()*360, 0.55+r.Float64()*0.35, 0.55+r.Float64()*0.35)})
				found = true
				break
			}
		}
		if !found {
			return nil, false
		}
	}
	return items, true
}

// Generate builds a puzzle from r. Production callers seed r from crypto/rand.
func Generate(r *rand.Rand, src imagegen.Source) (grid.Puzzle, error) {
	p, _, err := generate(r, src)
	return p, err
}

// generate also returns each cell's items, for tests.
func generate(r *rand.Rand, src imagegen.Source) (grid.Puzzle, [][]item, error) {
	for attempt := 0; attempt < 50; attempt++ {
		target := r.IntN(len(shapes))
		n := 2 + r.IntN(2) // locked to 2 or 3
		k := 2
		if r.IntN(4) == 0 {
			k = 3
		}
		plan := counts(r, n, k)
		cells := make([][]item, len(plan))
		ok := true
		for c, want := range plan {
			if cells[c], ok = fill(r, c, target, want); !ok {
				break
			}
		}
		if !ok {
			continue
		}
		var answer []int
		for c, want := range plan {
			if want == n {
				answer = append(answer, c)
			}
		}

		bg, _ := src.Background(r, Width, Height)
		white := color.RGBA{255, 255, 255, 255}
		for y := 0; y < Height; y++ {
			for x := 0; x < Width; x++ {
				imagegen.Blend(bg, x, y, white, 0.42)
			}
		}
		imagegen.Clutter(r, bg, false)
		fg := imagegen.NewLayer(Width, Height)
		for _, cell := range cells {
			for _, it := range cell {
				draw(fg, it)
			}
		}
		imagegen.CompositeWarped(r, bg, fg, 1.5)
		grid.Divide(bg, Rows, Cols)
		imagegen.Finish(r, bg)
		url, err := imagegen.JPEG(r, bg)
		if err != nil {
			return grid.Puzzle{}, nil, err
		}
		t := gridCountPrompt(r.IntN(4), n, shapes[target].name)
		return grid.Puzzle{Image: url, Prompt: t[prompt.ZhCN], Prompts: t,
			Width: Width, Height: Height, Rows: Rows, Cols: Cols, Answer: answer}, cells, nil
	}
	return grid.Puzzle{}, nil, fmt.Errorf("gridcount: no layout after 50 attempts")
}

func gridCountPrompt(variant, n int, cnShape string) prompt.Text {
	name := names[cnShape]
	plural := name.en + "s"
	if n == 1 {
		plural = name.en
	}
	twoRune := utf8.RuneCountInString(cnShape) >= 2
	switch variant % 4 {
	case 1:
		if twoRune {
			return prompt.Text{
				prompt.ZhCN: fmt.Sprintf("点有%d个%s的格", n, cnShape),
				prompt.ZhTW: fmt.Sprintf("點有%d個%s的格", n, name.tw),
				prompt.En:   fmt.Sprintf("Tap cells with %d %s", n, plural),
			}
		}
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("点有%d个%s的格子", n, cnShape),
			prompt.ZhTW: fmt.Sprintf("點有%d個%s的格子", n, name.tw),
			prompt.En:   fmt.Sprintf("Tap cells with %d %s", n, plural),
		}
	case 2:
		if twoRune {
			return prompt.Text{
				prompt.ZhCN: fmt.Sprintf("选%d个%s的格子", n, cnShape),
				prompt.ZhTW: fmt.Sprintf("選%d個%s的格子", n, name.tw),
				prompt.En:   fmt.Sprintf("Pick tiles with %d %s", n, plural),
			}
		}
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("选正好%d个%s的格", n, cnShape),
			prompt.ZhTW: fmt.Sprintf("選正好%d個%s的格", n, name.tw),
			prompt.En:   fmt.Sprintf("Pick tiles with %d %s", n, plural),
		}
	case 3:
		if twoRune {
			return prompt.Text{
				prompt.ZhCN: fmt.Sprintf("找%d个%s的方格", n, cnShape),
				prompt.ZhTW: fmt.Sprintf("找%d個%s的方格", n, name.tw),
				prompt.En:   fmt.Sprintf("Find squares with %d %s", n, plural),
			}
		}
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("找出%d个%s的方格", n, cnShape),
			prompt.ZhTW: fmt.Sprintf("找出%d個%s的方格", n, name.tw),
			prompt.En:   fmt.Sprintf("Find squares with %d %s", n, plural),
		}
	default:
		if twoRune {
			return prompt.Text{
				prompt.ZhCN: fmt.Sprintf("选含%d个%s的格", n, cnShape),
				prompt.ZhTW: fmt.Sprintf("選含%d個%s的格", n, name.tw),
				prompt.En:   fmt.Sprintf("Select cells with %d %s", n, plural),
			}
		}
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("选含%d个%s的格子", n, cnShape),
			prompt.ZhTW: fmt.Sprintf("選含%d個%s的格子", n, name.tw),
			prompt.En:   fmt.Sprintf("Select cells with %d %s", n, plural),
		}
	}
}

func draw(img *image.RGBA, it item) {
	sin, cos := math.Sincos(it.rot)
	unit := func(scale float64) func(x, y float64) bool {
		return func(x, y float64) bool {
			dx, dy := (x-it.x)/(it.r*scale), (y-it.y)/(it.r*scale)
			return shapes[it.shape].inside(dx*cos+dy*sin, -dx*sin+dy*cos)
		}
	}
	x0, y0, x1, y1 := int(it.x-it.r-3), int(it.y-it.r-3), int(it.x+it.r+4), int(it.y+it.r+4)
	// A dark outline on every shape keeps neighbours apart for counting.
	imagegen.FillShape(img, x0, y0, x1, y1, color.RGBA{30, 30, 34, 255}, 0.85, unit(1+1.6/it.r))
	imagegen.FillShape(img, x0, y0, x1, y1, it.fill, 1, unit(1))
}
