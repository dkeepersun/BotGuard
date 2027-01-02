// Package clickshape generates "click the shapes in order" puzzles that mix
// precise localisation with counting: dots on dice, sides of polygons. Those
// are the abilities multimodal LLMs are weakest at (COGNITION, 2025), so
// near-miss decoys are deliberate: 4 versus 5 dots, pentagon versus hexagon.
// Everything is drawn procedurally; there are no image assets.
package clickshape

import (
	"fmt"
	"image"
	"image/color"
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

type kind int

const (
	triangle kind = iota
	pentagon
	hexagon
	circle
	star
	dice
)

var kindNames = map[kind]prompt.Text{
	triangle: {prompt.ZhCN: "三角", prompt.ZhTW: "三角", prompt.En: "triangle"},
	pentagon: {prompt.ZhCN: "五边形", prompt.ZhTW: "五邊形", prompt.En: "pentagon"},
	hexagon:  {prompt.ZhCN: "六边形", prompt.ZhTW: "六邊形", prompt.En: "hexagon"},
	circle:   {prompt.ZhCN: "圆", prompt.ZhTW: "圓", prompt.En: "circle"},
	star:     {prompt.ZhCN: "星", prompt.ZhTW: "星", prompt.En: "star"},
}

type namedColor struct {
	name prompt.Text
	c    color.RGBA
}

// Five colours people can name without hesitation.
var palette = []namedColor{
	{prompt.Text{prompt.ZhCN: "红", prompt.ZhTW: "紅", prompt.En: "red"}, color.RGBA{220, 50, 55, 255}},
	{prompt.Text{prompt.ZhCN: "蓝", prompt.ZhTW: "藍", prompt.En: "blue"}, color.RGBA{45, 95, 215, 255}},
	{prompt.Text{prompt.ZhCN: "绿", prompt.ZhTW: "綠", prompt.En: "green"}, color.RGBA{35, 150, 85, 255}},
	{prompt.Text{prompt.ZhCN: "黄", prompt.ZhTW: "黃", prompt.En: "yellow"}, color.RGBA{240, 190, 0, 255}},
	{prompt.Text{prompt.ZhCN: "紫", prompt.ZhTW: "紫", prompt.En: "purple"}, color.RGBA{135, 70, 190, 255}},
}

type object struct {
	kind  kind
	dots  int // dice only
	color namedColor
	big   bool
	x, y  float64
	r     float64
	rot   float64
}

// desc lists the ways to name o, shortest first, in every language.
func (o object) desc() []prompt.Text {
	if o.kind == dice {
		dots := fmt.Sprintf("the %d-dot square", o.dots)
		if o.dots == 1 {
			dots = "the 1-dot square"
		}
		return []prompt.Text{{prompt.ZhCN: fmt.Sprintf("%d点方块", o.dots), prompt.ZhTW: fmt.Sprintf("%d點方塊", o.dots), prompt.En: dots}}
	}
	k := kindNames[o.kind]
	size := prompt.Text{prompt.ZhCN: "小", prompt.ZhTW: "小", prompt.En: "small"}
	if o.big {
		size = prompt.Text{prompt.ZhCN: "大", prompt.ZhTW: "大", prompt.En: "large"}
	}
	of := func(adj prompt.Text) prompt.Text {
		return prompt.Text{prompt.ZhCN: adj[prompt.ZhCN] + k[prompt.ZhCN], prompt.ZhTW: adj[prompt.ZhTW] + k[prompt.ZhTW],
			prompt.En: "the " + adj[prompt.En] + " " + k[prompt.En]}
	}
	bare := prompt.Text{prompt.ZhCN: k[prompt.ZhCN], prompt.ZhTW: k[prompt.ZhTW], prompt.En: "the " + k[prompt.En]}
	return []prompt.Text{bare, of(o.color.name), of(size)}
}

// unique returns the descriptions of objs[i] that match no other object
// (compared in Simplified Chinese, which tells every description apart).
func unique(objs []object, i int) []prompt.Text {
	var out []prompt.Text
	for _, d := range objs[i].desc() {
		clash := false
		for j, o := range objs {
			if j == i {
				continue
			}
			for _, e := range o.desc() {
				if e[prompt.ZhCN] == d[prompt.ZhCN] {
					clash = true
				}
			}
		}
		if !clash {
			out = append(out, d)
		}
	}
	return out
}

func pick[T any](r *rand.Rand, s []T) T { return s[r.IntN(len(s))] }

func plan(r *rand.Rand) []object {
	var kinds []kind
	// Subitizing range (1..4 pips) keeps human recognition instant while still
	// forcing exact dot discrimination against a d / d+1 near-miss pair;
	// pentagon and hexagon never share the same board so humans never have to
	// count polygon edges.
	d := 1 + r.IntN(3)
	poly := pick(r, []kind{pentagon, hexagon})
	kinds = append(kinds, dice, dice, triangle, poly)
	pool := []kind{triangle, poly, circle, star, dice}
	for n := 2 + r.IntN(2); n > 0; n-- {
		kinds = append(kinds, pick(r, pool))
	}
	objs := make([]object, len(kinds))
	for i, k := range kinds {
		rot := r.Float64() * 2 * math.Pi
		if k == dice {
			rot = (r.Float64()*2 - 1) * (15.0 * math.Pi / 180.0)
		}
		objs[i] = object{kind: k, color: pick(r, palette), big: r.IntN(2) == 0, rot: rot}
		if k == dice {
			objs[i].dots = 1 + r.IntN(4)
		}
	}
	objs[0].dots, objs[1].dots = d, d+1
	return objs
}

// place assigns positions without overlap; false when the layout is too tight.
func place(r *rand.Rand, objs []object) bool {
	var placed []click.Target
	for i := range objs {
		radius := 11.8 + r.Float64()*1.5
		if objs[i].big {
			radius = 22.2 + r.Float64()*2.6
		}
		if objs[i].kind == dice {
			// Dice carry no size description, and their pips must stay
			// countable on a phone: always draw them large.
			radius = 20.5 + r.Float64()*3.5
		}
		ok := false
		for try := 0; try < 200; try++ {
			x := radius + 6 + r.Float64()*(Width-2*radius-12)
			y := radius + 6 + r.Float64()*(Height-2*radius-12)
			if !click.Overlaps(placed, x, y, radius, 6) {
				objs[i].x, objs[i].y, objs[i].r = x, y, radius
				placed = append(placed, click.Target{X: x, Y: y, R: radius})
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func regular(o object, n int, scale float64) [][2]float64 {
	pts := make([][2]float64, n)
	for i := range pts {
		a := o.rot + 2*math.Pi*float64(i)/float64(n)
		pts[i] = [2]float64{o.x + math.Cos(a)*o.r*scale, o.y + math.Sin(a)*o.r*scale}
	}
	return pts
}

func starPoints(o object, scale float64) [][2]float64 {
	pts := make([][2]float64, 10)
	for i := range pts {
		rad := o.r * scale
		if i%2 == 1 {
			rad *= 0.45
		}
		a := o.rot + math.Pi*float64(i)/5
		pts[i] = [2]float64{o.x + math.Cos(a)*rad, o.y + math.Sin(a)*rad}
	}
	return pts
}

// Standard dice pip layouts on a [-1, 1] square.
var pips = map[int][][2]float64{
	1: {{0, 0}},
	2: {{-0.5, -0.5}, {0.5, 0.5}},
	3: {{-0.5, -0.5}, {0, 0}, {0.5, 0.5}},
	4: {{-0.5, -0.5}, {0.5, -0.5}, {-0.5, 0.5}, {0.5, 0.5}},
	5: {{-0.5, -0.5}, {0.5, -0.5}, {0, 0}, {-0.5, 0.5}, {0.5, 0.5}},
	6: {{-0.5, -0.55}, {0.5, -0.55}, {-0.5, 0}, {0.5, 0}, {-0.5, 0.55}, {0.5, 0.55}},
}

func draw(img *image.RGBA, o object) {
	outline := color.RGBA{30, 30, 30, 255}
	box := func(scale float64) (int, int, int, int) {
		e := o.r*scale + 2
		return int(o.x - e), int(o.y - e), int(o.x+e) + 1, int(o.y+e) + 1
	}
	poly := func(pts func(float64) [][2]float64) {
		outer, inner := pts(1+2.5/o.r), pts(1)
		x0, y0, x1, y1 := box(1.2)
		imagegen.FillShape(img, x0, y0, x1, y1, outline, 0.9, func(x, y float64) bool { return imagegen.InPolygon(x, y, outer) })
		imagegen.FillShape(img, x0, y0, x1, y1, o.color.c, 1, func(x, y float64) bool { return imagegen.InPolygon(x, y, inner) })
	}
	switch o.kind {
	case triangle:
		poly(func(s float64) [][2]float64 { return regular(o, 3, s) })
	case pentagon:
		poly(func(s float64) [][2]float64 { return regular(o, 5, s) })
	case hexagon:
		poly(func(s float64) [][2]float64 { return regular(o, 6, s) })
	case star:
		poly(func(s float64) [][2]float64 { return starPoints(o, s) })
	case circle:
		x0, y0, x1, y1 := box(1.2)
		or2, ir2 := (o.r+2.5)*(o.r+2.5), o.r*o.r
		imagegen.FillShape(img, x0, y0, x1, y1, outline, 0.9, func(x, y float64) bool {
			dx, dy := x-o.x, y-o.y
			return dx*dx+dy*dy <= or2
		})
		imagegen.FillShape(img, x0, y0, x1, y1, o.color.c, 1, func(x, y float64) bool {
			dx, dy := x-o.x, y-o.y
			return dx*dx+dy*dy <= ir2
		})
	case dice:
		// A square inscribed in the bounding circle, with high-contrast pips:
		// bright dice faces (e.g. yellow) use deep charcoal pips (WCAG > 10:1),
		// while darker faces use crisp white pips ringed by a 1.2 px charcoal rim.
		sq := o
		sq.rot = o.rot + math.Pi/4
		poly(func(s float64) [][2]float64 { return regular(sq, 4, s) })
		half := o.r / math.Sqrt2
		sin, cos := math.Sincos(o.rot)
		pipR := math.Max(3, half*0.22)
		pipR2 := pipR * pipR
		ringR2 := (pipR + 1.2) * (pipR + 1.2)
		charcoal := color.RGBA{18, 20, 26, 255}
		brightFace := imagegen.Luma(o.color.c) >= 145
		for _, p := range pips[o.dots] {
			px, py := p[0]*half, p[1]*half
			cx, cy := o.x+px*cos-py*sin, o.y+px*sin+py*cos
			if brightFace {
				imagegen.FillShape(img, int(cx-pipR-2), int(cy-pipR-2), int(cx+pipR)+3, int(cy+pipR)+3, charcoal, 1,
					func(x, y float64) bool {
						dx, dy := x-cx, y-cy
						return dx*dx+dy*dy <= pipR2
					})
			} else {
				imagegen.FillShape(img, int(cx-pipR-3), int(cy-pipR-3), int(cx+pipR)+4, int(cy+pipR)+4, charcoal, 0.92,
					func(x, y float64) bool {
						dx, dy := x-cx, y-cy
						return dx*dx+dy*dy <= ringR2
					})
				imagegen.FillShape(img, int(cx-pipR-2), int(cy-pipR-2), int(cx+pipR)+3, int(cy+pipR)+3, color.RGBA{255, 255, 255, 255}, 1,
					func(x, y float64) bool {
						dx, dy := x-cx, y-cy
						return dx*dx+dy*dy <= pipR2
					})
			}
		}
	}
}

// Generate draws a puzzle with 2 or 3 targets.
func Generate(r *rand.Rand, src imagegen.Source) (click.Puzzle, error) {
	for attempt := 0; attempt < 50; attempt++ {
		objs := plan(r)
		if !place(r, objs) {
			continue
		}
		var candidates []int
		descs := map[int][]prompt.Text{}
		for i := range objs {
			if u := unique(objs, i); len(u) > 0 {
				candidates = append(candidates, i)
				descs[i] = u
			}
		}
		n := 2 + r.IntN(2)
		if len(candidates) < n {
			continue
		}
		r.Shuffle(len(candidates), func(i, j int) { candidates[i], candidates[j] = candidates[j], candidates[i] })
		var targets []click.Target
		words := map[string][]string{}
		for _, i := range candidates[:n] {
			o := objs[i]
			targets = append(targets, click.Target{X: o.x, Y: o.y, R: o.r})
			// Prefer the shortest description: a bare count ("五边形",
			// "有 4 个点的方块") makes the user, and a model, count.
			for _, lang := range prompt.Langs {
				words[lang] = append(words[lang], descs[i][0][lang])
			}
		}

		bg, _ := src.Background(r, Width, Height)
		// Wash the background towards white so saturated shapes stand out.
		white := color.RGBA{255, 255, 255, 255}
		for y := 0; y < Height; y++ {
			for x := 0; x < Width; x++ {
				imagegen.Blend(bg, x, y, white, 0.45)
			}
		}
		imagegen.Clutter(r, bg, false)
		fg := imagegen.NewLayer(Width, Height)
		for _, o := range objs {
			draw(fg, o)
		}
		imagegen.CompositeWarped(r, bg, fg, 2.2)
		imagegen.Finish(r, bg)
		url, err := imagegen.JPEG(r, bg)
		if err != nil {
			return click.Puzzle{}, err
		}
		t := shapePrompt(r.IntN(4), words)
		return click.Puzzle{Image: url, Prompt: t[prompt.ZhCN], Prompts: t, Width: Width, Height: Height, Targets: targets}, nil
	}
	return click.Puzzle{}, fmt.Errorf("clickshape: no valid layout after 50 attempts")
}

func shapePrompt(variant int, words map[string][]string) prompt.Text {
	switch variant % 4 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: "按序点：" + strings.Join(words[prompt.ZhCN], " → "),
			prompt.ZhTW: "按序點：" + strings.Join(words[prompt.ZhTW], " → "),
			prompt.En:   "Tap in order: " + strings.Join(words[prompt.En], " -> "),
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: "请点击：" + prompt.Join(prompt.ZhCN, words[prompt.ZhCN]),
			prompt.ZhTW: "請點擊：" + prompt.Join(prompt.ZhTW, words[prompt.ZhTW]),
			prompt.En:   "Click in sequence: " + prompt.Join(prompt.En, words[prompt.En]),
		}
	case 3:
		return prompt.Text{
			prompt.ZhCN: "点选：" + strings.Join(words[prompt.ZhCN], " → "),
			prompt.ZhTW: "點選：" + strings.Join(words[prompt.ZhTW], " → "),
			prompt.En:   "Select: " + strings.Join(words[prompt.En], " -> "),
		}
	default:
		return prompt.Text{
			prompt.ZhCN: "依次点：" + strings.Join(words[prompt.ZhCN], " → "),
			prompt.ZhTW: "依次點：" + strings.Join(words[prompt.ZhTW], " → "),
			prompt.En:   "Click in order: " + strings.Join(words[prompt.En], " -> "),
		}
	}
}
