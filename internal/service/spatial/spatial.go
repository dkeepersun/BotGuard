// Package spatial generates spatial-reasoning puzzles: "click the shape right
// of the red circle". The answer is never the shape the prompt names but its
// neighbour, so reading the prompt and finding the named shape is not enough;
// the relation has to be understood (docs/challenge-catalog.md §3.4).
//
// Shapes sit on a loose 4×3 grid. A question is only asked when the named
// shape is the only one of its colour and kind, and the neighbouring cell in
// that direction holds exactly one shape, so every answer is unambiguous.
package spatial

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"unicode/utf8"

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width  = 320
	Height = 200
	cols   = 4
	rows   = 3
)

type namedColor struct {
	name prompt.Text
	c    color.RGBA
}

var palette = []namedColor{
	{prompt.Text{prompt.ZhCN: "红", prompt.ZhTW: "紅", prompt.En: "red"}, color.RGBA{220, 50, 55, 255}},
	{prompt.Text{prompt.ZhCN: "蓝", prompt.ZhTW: "藍", prompt.En: "blue"}, color.RGBA{45, 95, 215, 255}},
	{prompt.Text{prompt.ZhCN: "绿", prompt.ZhTW: "綠", prompt.En: "green"}, color.RGBA{35, 150, 85, 255}},
	{prompt.Text{prompt.ZhCN: "黄", prompt.ZhTW: "黃", prompt.En: "yellow"}, color.RGBA{240, 185, 0, 255}},
	{prompt.Text{prompt.ZhCN: "紫", prompt.ZhTW: "紫", prompt.En: "purple"}, color.RGBA{135, 70, 190, 255}},
}

var shapeNames = []prompt.Text{
	{prompt.ZhCN: "圆", prompt.ZhTW: "圓", prompt.En: "circle"},
	{prompt.ZhCN: "方块", prompt.ZhTW: "方塊", prompt.En: "square"},
	{prompt.ZhCN: "三角", prompt.ZhTW: "三角", prompt.En: "triangle"},
	{prompt.ZhCN: "星", prompt.ZhTW: "星", prompt.En: "star"},
	{prompt.ZhCN: "菱形", prompt.ZhTW: "菱形", prompt.En: "diamond"},
}

type object struct {
	col, row int
	x, y, r  float64
	shape    int
	color    int
}

// name is the object's colour and shape in lang ("红色圆形", "red circle").
func (o object) name(lang string) string {
	if lang == prompt.En {
		return palette[o.color].name[lang] + " " + shapeNames[o.shape][lang]
	}
	return palette[o.color].name[lang] + shapeNames[o.shape][lang]
}

var (
	spatialTriPts = [][2]float64{{0, -1}, {0.95, 0.75}, {-0.95, 0.75}}
	spatialStar   = func() [][2]float64 {
		pts := make([][2]float64, 10)
		for i := range pts {
			rr := 1.0
			if i%2 == 1 {
				rr = 0.42
			}
			a := -math.Pi/2 + math.Pi*float64(i)/5
			pts[i] = [2]float64{math.Cos(a) * rr, math.Sin(a) * rr}
		}
		return pts
	}()
	spatialHex = func() [][2]float64 {
		pts := make([][2]float64, 6)
		for i := range pts {
			a := math.Pi * float64(i) / 3
			pts[i] = [2]float64{math.Cos(a), math.Sin(a)}
		}
		return pts
	}()
)

func (o object) inside(x, y float64) bool {
	dx, dy := (x-o.x)/o.r, (y-o.y)/o.r
	switch o.shape {
	case 0:
		return dx*dx+dy*dy <= 1
	case 1:
		return math.Abs(dx) <= 0.8 && math.Abs(dy) <= 0.8
	case 2:
		return imagegen.InPolygon(dx, dy, spatialTriPts)
	case 3:
		return imagegen.InPolygon(dx, dy, spatialStar)
	case 4:
		// Narrow acute upright diamond (~1.64:1 aspect ratio), visually unmistakable from a square.
		return math.Abs(dx)/0.66+math.Abs(dy)/1.08 <= 1
	default:
		return imagegen.InPolygon(dx, dy, spatialHex)
	}
}

type direction struct {
	name   prompt.Text // "右边", "to the right of"
	dc, dr int
}

var directions = []direction{
	{prompt.Text{prompt.ZhCN: "右邻", prompt.ZhTW: "右鄰", prompt.En: "right neighbor of"}, 1, 0},
	{prompt.Text{prompt.ZhCN: "左邻", prompt.ZhTW: "左鄰", prompt.En: "left neighbor of"}, -1, 0},
	{prompt.Text{prompt.ZhCN: "上邻", prompt.ZhTW: "上鄰", prompt.En: "upper neighbor of"}, 0, -1},
	{prompt.Text{prompt.ZhCN: "下邻", prompt.ZhTW: "下鄰", prompt.En: "lower neighbor of"}, 0, 1},
}

type question struct {
	anchor, target int
	dir            direction
}

// layout fills 6–7 of the 12 cells with wider visual spacing.
func layout(r *rand.Rand) []object {
	cw, ch := float64(Width)/cols, float64(Height)/rows
	cells := r.Perm(cols * rows)[:6+r.IntN(2)]
	objs := make([]object, 0, len(cells))
	for _, cell := range cells {
		col, row := cell%cols, cell/cols
		objs = append(objs, object{col: col, row: row,
			x: cw*(float64(col)+0.5) + (r.Float64()*2-1)*3.5, y: ch*(float64(row)+0.5) + (r.Float64()*2-1)*3.0,
			r: 17 + r.Float64()*3, shape: r.IntN(len(shapeNames)), color: r.IntN(len(palette))})
	}
	return objs
}

// questions lists every unambiguous "immediate neighbour of a uniquely named
// shape" where subsequent cells (k >= 2) along that ray are empty.
func questions(objs []object) []question {
	at := map[[2]int]int{}
	names := map[string]int{}
	for i, o := range objs {
		at[[2]int{o.col, o.row}] = i
		names[o.name(prompt.ZhCN)]++
	}
	var out []question
	for i, o := range objs {
		if names[o.name(prompt.ZhCN)] != 1 {
			continue
		}
		for _, d := range directions {
			j, ok := at[[2]int{o.col + d.dc, o.row + d.dr}]
			if !ok {
				continue
			}
			clearRay := true
			for k := 2; ; k++ {
				nc, nr := o.col+k*d.dc, o.row+k*d.dr
				if nc < 0 || nc >= cols || nr < 0 || nr >= rows {
					break
				}
				if _, occupied := at[[2]int{nc, nr}]; occupied {
					clearRay = false
					break
				}
			}
			if clearRay {
				out = append(out, question{anchor: i, target: j, dir: d})
			}
		}
	}
	return out
}

// Generate asks two questions about different shapes.
func Generate(r *rand.Rand, src imagegen.Source) (click.Puzzle, error) {
	for attempt := 0; attempt < 200; attempt++ {
		objs := layout(r)
		qs := questions(objs)
		if len(qs) < 2 {
			continue
		}
		r.Shuffle(len(qs), func(i, j int) { qs[i], qs[j] = qs[j], qs[i] })
		first := qs[0]
		var second *question
		for k := 1; k < len(qs); k++ {
			q := qs[k]
			if q.target != first.target && q.anchor != first.anchor && q.target != first.anchor && q.anchor != first.target {
				second = &q
				break
			}
		}
		if second == nil {
			continue
		}
		bg, _ := src.Background(r, Width, Height)
		white := color.RGBA{255, 255, 255, 255}
		for y := 0; y < Height; y++ {
			for x := 0; x < Width; x++ {
				imagegen.Blend(bg, x, y, white, 0.5)
			}
		}
		imagegen.Clutter(r, bg, false)
		fg := imagegen.NewLayer(Width, Height)
		for _, o := range objs {
			drawObject(fg, o)
		}
		imagegen.CompositeWarped(r, bg, fg, 2.2)
		imagegen.Finish(r, bg)
		url, err := imagegen.JPEG(r, bg)
		if err != nil {
			return click.Puzzle{}, err
		}
		var targets []click.Target
		for _, q := range []question{first, *second} {
			tg := objs[q.target]
			targets = append(targets, click.Target{X: tg.x, Y: tg.y, R: tg.r})
		}
		t := spatialPrompt(r.IntN(4), objs, first, *second)
		return click.Puzzle{Image: url, Prompt: t[prompt.ZhCN], Prompts: t, Width: Width, Height: Height, Targets: targets}, nil
	}
	return click.Puzzle{}, fmt.Errorf("spatial: no unambiguous layout after 100 attempts")
}

func spatialPrompt(variant int, objs []object, first, second question) prompt.Text {
	a0, a1 := objs[first.anchor], objs[second.anchor]
	d0, d1 := first.dir.name, second.dir.name
	c0CN := a0.name(prompt.ZhCN) + d0[prompt.ZhCN]
	c1CN := a1.name(prompt.ZhCN) + d1[prompt.ZhCN]
	c0TW := a0.name(prompt.ZhTW) + d0[prompt.ZhTW]
	c1TW := a1.name(prompt.ZhTW) + d1[prompt.ZhTW]
	switch variant % 4 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("先%s→%s", c0CN, c1CN),
			prompt.ZhTW: fmt.Sprintf("先%s→%s", c0TW, c1TW),
			prompt.En:   fmt.Sprintf("First %s %s -> then %s %s", d0[prompt.En], a0.name(prompt.En), d1[prompt.En], a1.name(prompt.En)),
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("选%s→%s", c0CN, c1CN),
			prompt.ZhTW: fmt.Sprintf("選%s→%s", c0TW, c1TW),
			prompt.En:   fmt.Sprintf("In order: %s %s -> %s %s", d0[prompt.En], a0.name(prompt.En), d1[prompt.En], a1.name(prompt.En)),
		}
	case 3:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("找%s→%s", c0CN, c1CN),
			prompt.ZhTW: fmt.Sprintf("找%s→%s", c0TW, c1TW),
			prompt.En:   fmt.Sprintf("Tap: %s %s -> %s %s", d0[prompt.En], a0.name(prompt.En), d1[prompt.En], a1.name(prompt.En)),
		}
	default:
		leadCN, leadTW := "点：", "點："
		if utf8.RuneCountInString(c0CN)+utf8.RuneCountInString(c1CN) > 9 {
			leadCN, leadTW = "点", "點"
		}
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("%s%s→%s", leadCN, c0CN, c1CN),
			prompt.ZhTW: fmt.Sprintf("%s%s→%s", leadTW, c0TW, c1TW),
			prompt.En:   fmt.Sprintf("Click: %s %s -> %s %s", d0[prompt.En], a0.name(prompt.En), d1[prompt.En], a1.name(prompt.En)),
		}
	}
}

func drawObject(img *image.RGBA, o object) {
	padY := int(math.Ceil(o.r*1.12)) + 5
	padX := int(math.Ceil(o.r)) + 5
	x0, y0, x1, y1 := int(o.x)-padX, int(o.y)-padY, int(o.x)+padX+1, int(o.y)+padY+1
	outline := color.RGBA{30, 30, 30, 255}
	grown := o
	grown.r = o.r + 2.2
	imagegen.FillShape(img, x0, y0, x1, y1, outline, 0.85, grown.inside)
	imagegen.FillShape(img, x0, y0, x1, y1, palette[o.color].c, 1, o.inside)
}
