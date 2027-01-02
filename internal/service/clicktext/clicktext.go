// Package clicktext generates "click these characters in order" puzzles.
//
// Glyphs come from a pre-rendered atlas (assets/glyphs.png, made by
// tools/glyphatlas from Noto Sans SC under the SIL OFL 1.1), so the gateway
// needs no font at run time. Each character is scaled, rotated, sheared and
// coloured independently, drawn in one of three styles (dark with a halo,
// 3D extruded, hollow) and sometimes broken by thin cuts, and decoy
// characters are mixed in.
//
// This style is familiar to users and hard for general AI agents to localise
// precisely, but dedicated text-click solvers exist; treat it as one option
// among several, not as a barrier on its own.
package clicktext

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width   = 320
	Height  = 200
	Cell    = 64 // atlas cell size in pixels
	Columns = 24 // atlas cells per row
)

//go:embed assets/glyphs.png
var atlasPNG []byte

var (
	atlasOnce sync.Once
	atlas     *image.Gray
	atlasErr  error
	runes     = []rune(Chars)
)

func loadAtlas() (*image.Gray, error) {
	atlasOnce.Do(func() {
		img, err := png.Decode(bytes.NewReader(atlasPNG))
		if err != nil {
			atlasErr = err
			return
		}
		g, ok := img.(*image.Gray)
		if !ok {
			atlasErr = fmt.Errorf("clicktext: atlas is %T, want *image.Gray", img)
			return
		}
		if rows := (len(runes) + Columns - 1) / Columns; g.Bounds().Dx() != Columns*Cell || g.Bounds().Dy() != rows*Cell {
			atlasErr = fmt.Errorf("clicktext: atlas size %v does not match %d chars; regenerate with tools/glyphatlas", g.Bounds(), len(runes))
			return
		}
		atlas = g
	})
	return atlas, atlasErr
}

// sample returns the glyph coverage at (u, v) in cell pixels, bilinear.
func sample(a *image.Gray, idx int, u, v float64) float64 {
	if u < 0 || v < 0 || u >= Cell-1 || v >= Cell-1 {
		return 0
	}
	ox, oy := (idx%Columns)*Cell, (idx/Columns)*Cell
	x0, y0 := int(u), int(v)
	fx, fy := u-float64(x0), v-float64(y0)
	at := func(x, y int) float64 { return float64(a.Pix[a.PixOffset(ox+x, oy+y)]) / 255 }
	top := at(x0, y0)*(1-fx) + at(x0+1, y0)*fx
	bottom := at(x0, y0+1)*(1-fx) + at(x0+1, y0+1)*fx
	return top*(1-fy) + bottom*fy
}

// Glyph styles. Each character gets one at random, so no single colour
// or brightness threshold separates all of them from the background.
const (
	stylePlain   = iota // dark fill, light halo
	styleExtrude        // light or vivid face over a darker 3D extrusion
	styleHollow         // light fill inside a dark outline
	styleCount
)

type glyph struct {
	idx        int
	x, y, size float64
	rot, shear float64
	style      int
	face, edge color.RGBA // fill, and halo / extrusion / outline
	haloOpac   float64
	ex, ey     float64 // extrusion step in image pixels
	depth      int
	cuts       [][3]float64 // breaks: unit normal and offset, in glyph pixels
}

// local maps image point (x, y) into the glyph's atlas cell, and returns the
// glyph-space point before scaling (for cuts).
func (g glyph) local(x, y float64) (u, v, rx, ry float64) {
	sin, cos := math.Sincos(-g.rot)
	dx, dy := x-g.x, y-g.y
	rx, ry = dx*cos-dy*sin, dx*sin+dy*cos
	rx -= ry * g.shear
	scale := float64(Cell) / g.size
	return rx*scale + Cell/2, ry*scale + Cell/2, rx, ry
}

// coverage is the glyph's ink at image point (x, y), with its breaks cut
// out: thin gaps across a stroke that a reader bridges without noticing.
func (g glyph) coverage(a *image.Gray, x, y float64) float64 {
	u, v, rx, ry := g.local(x, y)
	c := sample(a, g.idx, u, v)
	for _, cut := range g.cuts {
		if math.Abs(rx*cut[0]+ry*cut[1]-cut[2]) < 0.9 {
			c *= 0.12
		}
	}
	return c
}

// maxHalo8 samples the max glyph coverage on an 8-point ring of radius d in
// atlas pixels, providing a thick, continuous 360° border around every stroke.
func maxHalo8(a *image.Gray, idx int, u, v, d float64) float64 {
	diag := d * 0.7071
	m := math.Max(math.Max(sample(a, idx, u-d, v), sample(a, idx, u+d, v)),
		math.Max(sample(a, idx, u, v-d), sample(a, idx, u, v+d)))
	m2 := math.Max(math.Max(sample(a, idx, u-diag, v-diag), sample(a, idx, u+diag, v-diag)),
		math.Max(sample(a, idx, u-diag, v+diag), sample(a, idx, u+diag, v+diag)))
	return math.Max(m, m2)
}

// draw renders the glyph by inverse-mapping each destination pixel into the
// atlas cell: rotate, shear, then scale.
func draw(img *image.RGBA, a *image.Gray, g glyph) {
	half := g.size*0.85 + float64(g.depth)*math.Hypot(g.ex, g.ey)
	x0, x1 := max(0, int(g.x-half)), min(Width, int(g.x+half)+1)
	y0, y1 := max(0, int(g.y-half)), min(Height, int(g.y+half)+1)
	light := color.RGBA{255, 255, 255, 255}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			cov := g.coverage(a, px, py)
			u, v, _, _ := g.local(px, py)
			switch g.style {
			case styleExtrude:
				// Dark outer rim around the front face so light extruded faces
				// never vanish into bright regions on the non-extruded side.
				rim := maxHalo8(a, g.idx, u, v, 2.3)
				if rim > cov {
					darkRim := color.RGBA{g.edge.R / 2, g.edge.G / 2, g.edge.B / 2, 255}
					imagegen.Blend(img, x, y, darkRim, math.Min(1, (rim-cov)*0.94))
				}
				// Nearer layers of the extrusion are darker, as if lit from
				// the front.
				for k := g.depth; k >= 1; k-- {
					if side := g.coverage(a, px-float64(k)*g.ex, py-float64(k)*g.ey); side > 0 {
						shade := 1 - 0.5*float64(k)/float64(g.depth)
						c := color.RGBA{uint8(float64(g.edge.R) * shade), uint8(float64(g.edge.G) * shade), uint8(float64(g.edge.B) * shade), 255}
						imagegen.Blend(img, x, y, c, side)
						break
					}
				}
			case styleHollow:
				// Thick 2-ring 8-way dark outline (~1.4 px image-space) guarantees
				// crisp readability even on bright photo regions.
				halo := math.Max(maxHalo8(a, g.idx, u, v, 3.1), maxHalo8(a, g.idx, u, v, 1.7))
				if halo > cov {
					imagegen.Blend(img, x, y, g.edge, math.Min(1, (halo-cov)*0.98))
				}
			default:
				halo := maxHalo8(a, g.idx, u, v, 3.0)
				if halo > cov {
					imagegen.Blend(img, x, y, light, (halo-cov)*g.haloOpac)
				}
			}
			if cov > 0 {
				imagegen.Blend(img, x, y, g.face, cov)
			}
		}
	}
}

func darkColor(r *rand.Rand) color.RGBA {
	for {
		c := imagegen.RandomColor(r)
		c.R, c.G, c.B = c.R/2, c.G/2, c.B/2
		if imagegen.Luma(c) < 68 {
			return c
		}
	}
}

// styled fills in a glyph's style, colours and breaks.
func styled(r *rand.Rand, g glyph) glyph {
	g.style = r.IntN(styleCount)
	switch g.style {
	case styleExtrude:
		// A light or vivid face; the extrusion is a dark version of a hue.
		if r.IntN(2) == 0 {
			g.face = imagegen.HSV(r.Float64()*360, 0.05+r.Float64()*0.15, 0.95)
		} else {
			g.face = imagegen.HSV(r.Float64()*360, 0.6+r.Float64()*0.3, 0.8+r.Float64()*0.2)
		}
		g.edge = imagegen.HSV(r.Float64()*360, 0.3+r.Float64()*0.4, 0.25+r.Float64()*0.2)
		g.depth = 3 + r.IntN(3)
		dir := r.Float64() * 2 * math.Pi
		g.ex, g.ey = math.Cos(dir)*0.9, math.Sin(dir)*0.9
	case styleHollow:
		g.face = imagegen.HSV(r.Float64()*360, 0.1+r.Float64()*0.3, 0.92+r.Float64()*0.08)
		g.edge = darkColor(r)
	default:
		g.face = darkColor(r)
		g.haloOpac = 0.5 + r.Float64()*0.3
	}
	if r.IntN(5) < 2 {
		for n := 1 + r.IntN(2); n > 0; n-- {
			a := r.Float64() * math.Pi
			g.cuts = append(g.cuts, [3]float64{math.Cos(a), math.Sin(a), (r.Float64()*2 - 1) * g.size * 0.25})
		}
	}
	return g
}

func textPrompt(variant int, words []string) prompt.Text {
	switch variant % 4 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: "按序点：" + strings.Join(words, "→"),
			prompt.ZhTW: "按序點：" + strings.Join(words, "→"),
			prompt.En:   "Tap in order: " + strings.Join(words, " -> "),
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: "顺次点：" + prompt.Join(prompt.ZhCN, words),
			prompt.ZhTW: "順次點：" + prompt.Join(prompt.ZhTW, words),
			prompt.En:   "Select in sequence: " + prompt.Join(prompt.En, words),
		}
	case 3:
		return prompt.Text{
			prompt.ZhCN: "依次点：" + strings.Join(words, "→"),
			prompt.ZhTW: "依次點：" + strings.Join(words, "→"),
			prompt.En:   "Find and click: " + strings.Join(words, " -> "),
		}
	default:
		return prompt.Text{
			prompt.ZhCN: "依次点：" + prompt.Join(prompt.ZhCN, words),
			prompt.ZhTW: "依次點：" + prompt.Join(prompt.ZhTW, words),
			prompt.En:   "Click in order: " + prompt.Join(prompt.En, words),
		}
	}
}

// orderPrompt reveals 3 of the 4 idiom characters and leaves 1 blank ("给 3 字留 1 空")
// so the target idiom is unmistakable with zero multi-idiom ambiguity.
func orderPrompt(blankIdx int, target string) prompt.Text {
	rs := []rune(target)
	var hint string
	switch blankIdx % 4 {
	case 0:
		hint = fmt.Sprintf("_ %c %c %c", rs[1], rs[2], rs[3])
		return prompt.Text{
			prompt.ZhCN: "点成语：" + hint,
			prompt.ZhTW: "點成語：" + hint,
			prompt.En:   "Tap the 4-character Chinese idiom in sequence",
		}
	case 1:
		hint = fmt.Sprintf("%c _ %c %c", rs[0], rs[2], rs[3])
		return prompt.Text{
			prompt.ZhCN: "补成语：" + hint,
			prompt.ZhTW: "補成語：" + hint,
			prompt.En:   "Identify and click the 4-character Chinese idiom in order",
		}
	case 2:
		hint = fmt.Sprintf("%c %c _ %c", rs[0], rs[1], rs[3])
		return prompt.Text{
			prompt.ZhCN: "按成语点：" + hint,
			prompt.ZhTW: "按成語點：" + hint,
			prompt.En:   "Spell out the 4-character Chinese idiom in order",
		}
	default:
		hint = fmt.Sprintf("%c %c %c _", rs[0], rs[1], rs[2])
		return prompt.Text{
			prompt.ZhCN: "选成语：" + hint,
			prompt.ZhTW: "選成語：" + hint,
			prompt.En:   "Click the 4 characters of the Chinese idiom in order",
		}
	}
}

// Generate draws 2–3 targets and 2 decoys.
func Generate(r *rand.Rand, src imagegen.Source) (click.Puzzle, error) {
	n := 2 + r.IntN(2)
	total := n + 2
	perm := r.Perm(len(runes))[:total]
	variant := r.IntN(4)
	return compose(r, src, perm, n, func(words []string) prompt.Text {
		return textPrompt(variant, words)
	})
}

// completesOtherIdiom reports whether any idiom in Idioms other than target
// has all four of its characters present in set.
func completesOtherIdiom(target string, set []rune) bool {
	for _, other := range Idioms {
		if other == target {
			continue
		}
		allIn := true
		for _, c := range other {
			if !slices.Contains(set, c) {
				allIn = false
				break
			}
		}
		if allIn {
			return true
		}
	}
	return false
}

// fillsBlankInOtherIdiom reports whether substituting decoy c into position
// blankIdx of target forms any other idiom in Idioms.
func fillsBlankInOtherIdiom(target string, blankIdx int, c rune) bool {
	rs := []rune(target)
	rs[blankIdx%4] = c
	cand := string(rs)
	for _, other := range Idioms {
		if other != target && other == cand {
			return true
		}
	}
	return false
}

// pickOrderDecoys chooses 1–2 decoy characters preferentially from other
// idioms that share 2+ (then 1) characters with target, while guaranteeing no
// decoy can fill blankIdx to form another idiom and no second idiom in Idioms
// can be formed from the displayed runes.
func pickOrderDecoys(r *rand.Rand, target string, blankIdx, count int) []rune {
	base := []rune(target)
	seen2 := map[rune]bool{}
	seen1 := map[rune]bool{}
	var tier2, tier1 []rune
	for _, other := range Idioms {
		if other == target {
			continue
		}
		shared := 0
		for _, c := range other {
			if slices.Contains(base, c) {
				shared++
			}
		}
		if shared >= 2 {
			for _, c := range other {
				if !slices.Contains(base, c) && !seen2[c] {
					seen2[c] = true
					tier2 = append(tier2, c)
				}
			}
		} else if shared == 1 {
			for _, c := range other {
				if !slices.Contains(base, c) && !seen1[c] {
					seen1[c] = true
					tier1 = append(tier1, c)
				}
			}
		}
	}
	r.Shuffle(len(tier2), func(i, j int) { tier2[i], tier2[j] = tier2[j], tier2[i] })
	r.Shuffle(len(tier1), func(i, j int) { tier1[i], tier1[j] = tier1[j], tier1[i] })

	chosen := make([]rune, len(base), len(base)+count)
	copy(chosen, base)
	tryAdd := func(c rune) bool {
		if slices.Contains(chosen, c) || fillsBlankInOtherIdiom(target, blankIdx, c) {
			return false
		}
		next := append(chosen, c)
		if completesOtherIdiom(target, next) {
			return false
		}
		chosen = next
		return true
	}
	for _, c := range tier2 {
		if len(chosen) >= len(base)+count {
			break
		}
		tryAdd(c)
	}
	for _, c := range tier1 {
		if len(chosen) >= len(base)+count {
			break
		}
		tryAdd(c)
	}
	if len(chosen) < len(base)+count {
		for _, idx := range r.Perm(len(runes)) {
			if len(chosen) >= len(base)+count {
				break
			}
			tryAdd(runes[idx])
		}
	}
	return chosen
}

// GenerateOrder draws a four-character idiom, shuffled, with 1–2 decoy
// characters. The prompt does not give the order: the user has to know the
// idiom, then find its characters.
func GenerateOrder(r *rand.Rand, src imagegen.Source) (click.Puzzle, error) {
	p, _, _, err := generateOrder(r, src)
	return p, err
}

func generateOrder(r *rand.Rand, src imagegen.Source) (click.Puzzle, string, []rune, error) {
	target := Idioms[r.IntN(len(Idioms))]
	blankIdx := r.IntN(4)
	index := make(map[rune]int, len(runes))
	for i, c := range runes {
		index[c] = i
	}
	displayed := pickOrderDecoys(r, target, blankIdx, 1+r.IntN(2))
	glyphs := make([]int, 0, len(displayed))
	for _, c := range displayed {
		i, ok := index[c]
		if !ok {
			return click.Puzzle{}, "", nil, fmt.Errorf("clicktext: idiom character %q missing from the atlas", c)
		}
		glyphs = append(glyphs, i)
	}
	p, err := compose(r, src, glyphs, len([]rune(target)), func([]string) prompt.Text {
		return orderPrompt(blankIdx, target)
	})
	return p, target, displayed, err
}

// compose places and draws glyphs; the first n are the targets, in order.
func compose(r *rand.Rand, src imagegen.Source, perm []int, n int, text func(words []string) prompt.Text) (click.Puzzle, error) {
	a, err := loadAtlas()
	if err != nil {
		return click.Puzzle{}, err
	}
	total := len(perm)

	var placed []click.Target
	glyphs := make([]glyph, 0, total)
	for i := 0; i < total; i++ {
		size := 26 + r.Float64()*8
		radius := size * 0.6
		ok := false
		for try := 0; try < 300; try++ {
			x := radius + 4 + r.Float64()*(Width-2*radius-8)
			y := radius + 4 + r.Float64()*(Height-2*radius-8)
			if !click.Overlaps(placed, x, y, radius, 6) {
				placed = append(placed, click.Target{X: x, Y: y, R: radius})
				glyphs = append(glyphs, styled(r, glyph{idx: perm[i], x: x, y: y, size: size,
					rot:   (r.Float64()*70 - 35) * math.Pi / 180,
					shear: r.Float64()*0.3 - 0.15}))
				ok = true
				break
			}
		}
		if !ok {
			return click.Puzzle{}, fmt.Errorf("clicktext: could not place %d glyphs", total)
		}
	}

	bg, photo := src.Background(r, Width, Height)
	// Washed lighter so dark glyphs read; photos get ~0.30 wash for effortless readability.
	wash := 0.36
	if photo {
		wash = 0.30
	}
	white := color.RGBA{255, 255, 255, 255}
	for y := 0; y < Height; y++ {
		for x := 0; x < Width; x++ {
			imagegen.Blend(bg, x, y, white, wash)
		}
	}
	imagegen.Clutter(r, bg, true)
	// Interference lines under the glyphs.
	for k := 2 + r.IntN(3); k > 0; k-- {
		c := imagegen.RandomColor(r)
		x0, y0 := r.Float64()*Width, r.Float64()*Height
		x1, y1 := r.Float64()*Width, r.Float64()*Height
		w := 1 + r.Float64()*1.5
		imagegen.FillShape(bg, 0, 0, Width, Height, c, 0.55, func(x, y float64) bool {
			return segmentDistance(x, y, x0, y0, x1, y1) <= w
		})
	}
	for _, g := range glyphs {
		draw(bg, a, g)
	}
	imagegen.Finish(r, bg)
	url, err := imagegen.JPEG(r, bg)
	if err != nil {
		return click.Puzzle{}, err
	}

	targets := make([]click.Target, n)
	words := make([]string, n)
	for i := 0; i < n; i++ {
		g := glyphs[i]
		targets[i] = click.Target{X: g.x, Y: g.y, R: g.size * 0.55}
		words[i] = string(runes[g.idx])
	}
	t := text(words)
	return click.Puzzle{Image: url, Prompt: t[prompt.ZhCN], Prompts: t, Width: Width, Height: Height, Targets: targets}, nil
}

func segmentDistance(px, py, x0, y0, x1, y1 float64) float64 {
	dx, dy := x1-x0, y1-y0
	t := ((px-x0)*dx + (py-y0)*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(px-(x0+t*dx), py-(y0+t*dy))
}
