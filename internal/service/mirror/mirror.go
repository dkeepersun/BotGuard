// Package mirror generates mirror-image grids: eight turned copies of one
// asymmetric shape, two or three of them flipped; the user selects the
// flipped ones. Telling a mirror image from a rotation needs mental
// rotation, which people do reliably and multimodal models do not (Mind's
// Eye: people about 80%, models under 50%; MirrorQA: the best model 65% on
// left/right reasoning), and the 2×4 multi-select answer leaves a blind
// guess about one chance in 255 (docs/challenge-catalog.md §7.4).
//
// The catalog combines unambiguous long-spine polyominoes with bold asymmetric
// vector silhouettes (flags, keys, notes, hooks, turn arrows, tools) whose
// handedness a person reads at a glance, while each cell copy carries subtle
// orientation-preserving aspect stretch and shear so rigid template matching
// against PromptImage does not align.
package mirror

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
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
	// PromptSize is the reference picture's side in pixels.
	PromptSize = 56
	// maxTurn bounds every copy's rotation either way (±45° keeps everyday
	// silhouettes effortless to compare at a glance).
	maxTurn = 45.0
)

type square [2]int

// shape is a polyomino translated so its smallest coordinates are 0.
type shape []square

func normalize(s shape) shape {
	minX, minY := s[0][0], s[0][1]
	for _, q := range s {
		minX, minY = min(minX, q[0]), min(minY, q[1])
	}
	out := make(shape, len(s))
	for i, q := range s {
		out[i] = square{q[0] - minX, q[1] - minY}
	}
	slices.SortFunc(out, func(a, b square) int {
		if a[1] != b[1] {
			return a[1] - b[1]
		}
		return a[0] - b[0]
	})
	return out
}

func (s shape) turned() shape {
	out := make(shape, len(s))
	for i, q := range s {
		out[i] = square{-q[1], q[0]}
	}
	return normalize(out)
}

func (s shape) flipped() shape {
	out := make(shape, len(s))
	for i, q := range s {
		out[i] = square{-q[0], q[1]}
	}
	return normalize(out)
}

// chiral reports whether no rotation of s equals its mirror image.
func (s shape) chiral() bool {
	m := s.flipped()
	t := normalize(s)
	for range 4 {
		if slices.Equal(t, m) {
			return false
		}
		t = t.turned()
	}
	return true
}

// bases are chiral polyominoes made of a clearly dominant spine plus a foot,
// block, hook or branch on one side, avoiding S/Z or equal-arm L shapes.
var bases = []shape{
	{{0, 0}, {0, 1}, {0, 2}, {0, 3}, {1, 3}},                         // L pentomino
	{{1, 0}, {0, 1}, {1, 1}, {1, 2}, {1, 3}},                         // Y pentomino
	{{0, 0}, {0, 1}, {0, 2}, {0, 3}, {0, 4}, {1, 4}},                 // long L hexomino
	{{0, 0}, {1, 0}, {0, 1}, {1, 1}, {0, 2}, {0, 3}},                 // P-block hexomino
	{{0, 0}, {1, 0}, {2, 0}, {0, 1}, {0, 2}, {1, 2}, {0, 3}, {0, 4}}, // long F octomino
	{{0, 0}, {0, 1}, {0, 2}, {0, 3}, {0, 4}, {1, 4}, {2, 4}, {2, 3}}, // J-hook octomino
	{{0, 0}, {1, 0}, {2, 0}, {0, 1}, {1, 1}, {0, 2}, {0, 3}, {0, 4}}, // stepped pennant octomino
	{{0, 0}, {0, 1}, {0, 2}, {0, 3}, {0, 4}, {1, 2}, {2, 2}, {2, 1}}, // raised-arm octomino
}

// extent returns the centroid and farthest corner radius of a polyomino.
func extent(s shape) (cx, cy, reach float64) {
	for _, q := range s {
		cx += float64(q[0]) + 0.5
		cy += float64(q[1]) + 0.5
	}
	cx /= float64(len(s))
	cy /= float64(len(s))
	for _, q := range s {
		for _, c := range [][2]float64{{0, 0}, {1, 0}, {0, 1}, {1, 1}} {
			reach = math.Max(reach, math.Hypot(float64(q[0])+c[0]-cx, float64(q[1])+c[1]-cy))
		}
	}
	return
}

// figure is a chiral silhouette centred at (0, 0) within the unit disc.
type figure struct {
	name string
	in   func(u, v float64) bool
}

type pred func(x, y float64) bool

func box(x0, y0, x1, y1 float64) pred {
	return func(x, y float64) bool { return x >= x0 && x <= x1 && y >= y0 && y <= y1 }
}

func disc(cx, cy, r float64) pred {
	return func(x, y float64) bool { return math.Hypot(x-cx, y-cy) <= r }
}

func capsule(ax, ay, bx, by, r float64) pred {
	dx, dy := bx-ax, by-ay
	l2 := dx*dx + dy*dy
	return func(x, y float64) bool {
		t := ((x-ax)*dx + (y-ay)*dy) / l2
		t = math.Max(0, math.Min(1, t))
		return math.Hypot(x-(ax+t*dx), y-(ay+t*dy)) <= r
	}
}

func poly(pts ...[2]float64) pred {
	return func(x, y float64) bool { return imagegen.InPolygon(x, y, pts) }
}

func union(parts ...pred) pred {
	return func(x, y float64) bool {
		for _, p := range parts {
			if p(x, y) {
				return true
			}
		}
		return false
	}
}

func minus(a, b pred) pred {
	return func(x, y float64) bool { return a(x, y) && !b(x, y) }
}

func tiltedEllipse(cx, cy, rx, ry, deg float64) pred {
	sin, cos := math.Sincos(-deg * math.Pi / 180)
	return func(x, y float64) bool {
		dx, dy := x-cx, y-cy
		u, v := (dx*cos-dy*sin)/rx, (dx*sin+dy*cos)/ry
		return u*u+v*v <= 1
	}
}

func polyPred(s shape) pred {
	s = normalize(s)
	cx, cy, reach := extent(s)
	has := make(map[square]bool, len(s))
	for _, q := range s {
		has[q] = true
	}
	return func(u, v float64) bool {
		qx, qy := u*reach+cx, v*reach+cy
		return has[square{int(math.Floor(qx)), int(math.Floor(qy))}]
	}
}

// normalizeFigure centres raw on its area centroid and scales its reach to 1.
func normalizeFigure(name string, raw pred) figure {
	const steps = 121
	const span = 1.25
	var sumX, sumY float64
	var pts [][2]float64
	for iy := 0; iy < steps; iy++ {
		y := -span + 2*span*float64(iy)/float64(steps-1)
		for ix := 0; ix < steps; ix++ {
			x := -span + 2*span*float64(ix)/float64(steps-1)
			if raw(x, y) {
				sumX += x
				sumY += y
				pts = append(pts, [2]float64{x, y})
			}
		}
	}
	cx, cy := sumX/float64(len(pts)), sumY/float64(len(pts))
	reach := 0.0
	for _, p := range pts {
		reach = math.Max(reach, math.Hypot(p[0]-cx, p[1]-cy))
	}
	reach *= 1.03
	return figure{
		name: name,
		in: func(u, v float64) bool {
			return raw(cx+u*reach, cy+v*reach)
		},
	}
}

var catalog = buildCatalog()

func buildCatalog() []figure {
	vectors := []struct {
		name string
		raw  pred
	}{
		// Flag on mast with round finial ball.
		{"flag", union(
			capsule(-0.46, -0.80, -0.46, 0.88, 0.10),
			disc(-0.46, -0.82, 0.16),
			poly([2]float64{-0.40, -0.72}, [2]float64{0.80, -0.34}, [2]float64{-0.40, 0.06}),
		)},
		// Key with ring bow and two asymmetric side teeth.
		{"key", union(
			minus(disc(-0.14, -0.54, 0.36), disc(-0.14, -0.54, 0.15)),
			capsule(-0.14, -0.22, -0.14, 0.84, 0.11),
			box(-0.14, 0.24, 0.56, 0.44),
			box(-0.14, 0.58, 0.40, 0.80),
		)},
		// Eighth-note: tilted head on bottom-left, tall stem, sweeping right flag.
		{"note", union(
			tiltedEllipse(-0.24, 0.62, 0.32, 0.22, -24),
			box(-0.04, -0.86, 0.15, 0.62),
			poly([2]float64{0.10, -0.86}, [2]float64{0.74, -0.40}, [2]float64{0.62, -0.04}, [2]float64{0.44, -0.14}, [2]float64{0.48, -0.36}, [2]float64{0.10, -0.56}),
		)},
		// 90-degree bent right-turn traffic arrow.
		{"turn-arrow", union(
			box(-0.50, -0.34, -0.20, 0.88),
			box(-0.50, -0.46, 0.26, -0.16),
			poly([2]float64{0.20, -0.76}, [2]float64{0.86, -0.31}, [2]float64{0.20, 0.14}),
		)},
		// 180-degree U-turn traffic arrow.
		{"uturn-arrow", union(
			box(-0.62, -0.30, -0.34, 0.88),
			func(x, y float64) bool {
				r := math.Hypot(x+0.06, y+0.30)
				return y <= -0.28 && r >= 0.28 && r <= 0.56
			},
			box(0.22, -0.32, 0.50, 0.08),
			poly([2]float64{0.02, 0.04}, [2]float64{0.70, 0.04}, [2]float64{0.36, 0.58}),
		)},
		// Curved walking-cane / J-crook with long left stem.
		{"cane", union(
			capsule(-0.38, -0.86, -0.38, 0.38, 0.12),
			func(x, y float64) bool {
				r := math.Hypot(x-0.02, y-0.38)
				return y >= 0.36 && r >= 0.28 && r <= 0.52
			},
			capsule(0.42, 0.18, 0.42, 0.38, 0.12),
		)},
		// Bold asymmetric checkmark (short left down-stroke, long right up-stroke).
		{"checkmark", union(
			capsule(-0.68, 0.10, -0.20, 0.68, 0.14),
			capsule(-0.20, 0.68, 0.72, -0.78, 0.14),
		)},
		// Tall side-profile boot facing right.
		{"boot", minus(
			union(
				box(-0.52, -0.82, 0.02, 0.82),
				box(-0.58, -0.86, 0.08, -0.64),
				box(-0.52, 0.30, 0.54, 0.82),
				func(x, y float64) bool { return y <= 0.82 && math.Hypot(x-0.52, y-0.56) <= 0.26 },
			),
			box(-0.16, 0.70, 0.16, 0.90),
		)},
		// Single-bladed tomahawk axe facing right.
		{"axe", union(
			capsule(-0.40, -0.88, -0.40, 0.90, 0.11),
			func(x, y float64) bool {
				return math.Hypot(x+0.40, y+0.42) <= 1.08 &&
					imagegen.InPolygon(x, y, [][2]float64{{-0.38, -0.66}, {0.78, -0.96}, {0.78, 0.12}, {-0.38, -0.18}})
			},
		)},
		// Pipe wrench with open jaw facing right.
		{"wrench", union(
			capsule(-0.26, -0.10, -0.26, 0.88, 0.13),
			minus(
				union(box(-0.46, -0.86, 0.52, -0.10), disc(-0.10, -0.48, 0.38)),
				box(-0.02, -0.64, 0.60, -0.32),
			),
		)},
		// Drafting set-square (2:1 scalene right triangle with inner cutout).
		{"set-square", minus(
			poly([2]float64{-0.50, -0.92}, [2]float64{-0.50, 0.88}, [2]float64{0.48, 0.88}),
			poly([2]float64{-0.26, -0.20}, [2]float64{-0.26, 0.64}, [2]float64{0.14, 0.64}),
		)},
		// Crescent sickle blade on lower-left straight handle.
		{"sickle", union(
			capsule(-0.37, 0.22, -0.37, 0.90, 0.12),
			minus(
				union(
					capsule(-0.37, 0.24, -0.45, 0.02, 0.13),
					func(x, y float64) bool {
						return y <= 0.30 && math.Hypot(x-0.02, y+0.18) <= 0.72
					},
				),
				disc(0.22, -0.10, 0.53),
			),
		)},
		// Side-profile dining chair facing right.
		{"chair", union(
			box(-0.56, -0.88, -0.36, 0.88),
			box(-0.56, 0.04, 0.52, 0.24),
			box(0.32, 0.18, 0.52, 0.88),
		)},
		// Asymmetric single-mast sailboat sailing right.
		{"sailboat", union(
			poly([2]float64{-0.76, 0.48}, [2]float64{0.78, 0.48}, [2]float64{0.52, 0.84}, [2]float64{-0.60, 0.84}),
			box(-0.36, -0.88, -0.22, 0.52),
			poly([2]float64{-0.18, -0.84}, [2]float64{0.76, 0.36}, [2]float64{-0.18, 0.36}),
		)},
		// Kick scooter facing right with front steering column and wheels.
		{"scooter", union(
			box(-0.70, 0.42, 0.56, 0.60),
			disc(-0.58, 0.68, 0.22),
			disc(0.54, 0.68, 0.22),
			capsule(0.46, 0.48, 0.28, -0.78, 0.09),
			capsule(0.02, -0.78, 0.34, -0.78, 0.10),
		)},
		// Side-profile duck facing right with upturned tail and beak.
		{"duck", union(
			tiltedEllipse(-0.16, 0.36, 0.54, 0.35, -8),
			poly([2]float64{-0.66, 0.26}, [2]float64{-0.88, -0.22}, [2]float64{-0.34, 0.12}),
			capsule(0.08, 0.12, 0.24, -0.26, 0.20),
			disc(0.26, -0.36, 0.29),
			poly([2]float64{0.48, -0.46}, [2]float64{0.90, -0.32}, [2]float64{0.48, -0.20}),
		)},
	}
	out := make([]figure, 0, len(vectors))
	for _, v := range vectors {
		out = append(out, normalizeFigure(v.name, v.raw))
	}
	return out
}

// randomFigure picks an everyday chiral silhouette upright, randomly left- or
// right-facing so the reference handedness cannot be memorized.
func randomFigure(r *rand.Rand) figure {
	base := catalog[r.IntN(len(catalog))]
	flipBase := r.IntN(2) == 0
	return figure{
		name: base.name,
		in: func(u, v float64) bool {
			if flipBase {
				u = -u
			}
			return base.in(u, v)
		},
	}
}

// copyOf is one cell's picture of the figure, carrying orientation-preserving
// geometric perturbation (sx*sy > 0) so rigid template correlation fails.
type copyOf struct {
	turn    float64 // degrees
	flipped bool
	scale   float64
	sx, sy  float64 // per-axis stretch in [0.88, 1.12]
	shear   float64 // mild shear in [-0.08, 0.08]
	outline float64 // outline width in pixels
	fill    color.RGBA
}

var outlineOffsets = [8][2]float64{
	{-1, 0}, {1, 0}, {0, -1}, {0, 1},
	{-0.7071, -0.7071}, {0.7071, -0.7071}, {-0.7071, 0.7071}, {0.7071, 0.7071},
}

// paint draws f centred at (x, y) with radius rad, turned, optionally flipped,
// and stretched/sheared by (sx, sy, shear), surrounded by a dark outline.
func paint(img *image.RGBA, f figure, x, y, rad, turn float64, flipped bool, sx, sy, shear, outlinePx float64, fill color.RGBA) {
	sin, cos := math.Sincos(-turn * math.Pi / 180)
	// unrotated maps screen pixels to post-stretch shape space.
	unrotated := func(px, py float64) (float64, float64) {
		dx, dy := (px-x)/rad, (py-y)/rad
		return dx*cos - dy*sin, dx*sin + dy*cos
	}
	inside := func(u2, v2 float64) bool {
		v1 := v2 / sy
		u1 := (u2 - v1*shear) / sx
		if flipped {
			u1 = -u1
		}
		return f.in(u1, v1)
	}
	edge := outlinePx / rad
	maxStretch := math.Max(sx, sy) + math.Abs(shear) + 0.05
	half := rad*maxStretch + outlinePx + 3
	b := img.Bounds()
	x0, y0 := max(int(x-half), b.Min.X), max(int(y-half), b.Min.Y)
	x1, y1 := min(int(x+half+1), b.Max.X), min(int(y+half+1), b.Max.Y)
	dark := color.RGBA{30, 30, 34, 255}
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			u2, v2 := unrotated(float64(px)+0.5, float64(py)+0.5)
			if inside(u2, v2) {
				imagegen.Blend(img, px, py, fill, 1)
				continue
			}
			for _, off := range outlineOffsets {
				if inside(u2+off[0]*edge, v2+off[1]*edge) {
					imagegen.Blend(img, px, py, dark, 0.9)
					break
				}
			}
		}
	}
}

func mirrorPrompt(variant int) prompt.Text {
	switch variant % 4 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: "选出镜像翻转的图",
			prompt.ZhTW: "選出鏡像翻轉的圖",
			prompt.En:   "Select mirrored shapes",
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: "选出左右翻转的图",
			prompt.ZhTW: "選出左右翻轉的圖",
			prompt.En:   "Pick horizontally flipped shapes",
		}
	case 3:
		return prompt.Text{
			prompt.ZhCN: "选与示例镜像的图",
			prompt.ZhTW: "選與示例鏡像的圖",
			prompt.En:   "Mark reflected copies",
		}
	default:
		return prompt.Text{
			prompt.ZhCN: "选出水平翻转的图",
			prompt.ZhTW: "選出水平翻轉的圖",
			prompt.En:   "Select horizontally flipped shapes",
		}
	}
}

// Generate builds a puzzle from r. Production callers seed r from crypto/rand.
func Generate(r *rand.Rand, src imagegen.Source) (grid.Puzzle, error) {
	p, _, _, err := generate(r, src)
	return p, err
}

// generate also returns the chosen figure and cell copies, for tests.
func generate(r *rand.Rand, src imagegen.Source) (grid.Puzzle, figure, []copyOf, error) {
	f := randomFigure(r)
	cellW, cellH := float64(Width)/Cols, float64(Height)/Rows
	rad := math.Min(cellW, cellH) * 0.39

	copies := make([]copyOf, Rows*Cols)
	flips := r.Perm(Rows * Cols)[:2+r.IntN(2)]
	var answer []int
	for i := range copies {
		copies[i] = copyOf{
			turn:    (r.Float64()*2 - 1) * maxTurn,
			scale:   0.90 + r.Float64()*0.15,
			sx:      0.88 + r.Float64()*0.24,
			sy:      0.88 + r.Float64()*0.24,
			shear:   (r.Float64()*2 - 1) * 0.08,
			outline: 1.5 + r.Float64()*0.7,
			fill:    imagegen.HSV(r.Float64()*360, 0.5+r.Float64()*0.35, 0.6+r.Float64()*0.3),
		}
		if slices.Contains(flips, i) {
			copies[i].flipped = true
			answer = append(answer, i)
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
	for i, c := range copies {
		x0, y0, x1, y1 := grid.Cell(Width, Height, Rows, Cols, i)
		// A little jitter, so the copies do not sit on a fixed lattice.
		x := (x0+x1)/2 + (r.Float64()*2-1)*4
		y := (y0+y1)/2 + (r.Float64()*2-1)*5
		paint(bg, f, x, y, rad*c.scale, c.turn, c.flipped, c.sx, c.sy, c.shear, c.outline, c.fill)
	}
	grid.Divide(bg, Rows, Cols)
	imagegen.Finish(r, bg)
	url, err := imagegen.JPEG(r, bg)
	if err != nil {
		return grid.Puzzle{}, figure{}, nil, err
	}
	ref, err := reference(f)
	if err != nil {
		return grid.Puzzle{}, figure{}, nil, err
	}
	t := mirrorPrompt(r.IntN(4))
	return grid.Puzzle{Image: url, PromptImage: ref, Prompt: t[prompt.ZhCN], Prompts: t,
		Width: Width, Height: Height, Rows: Rows, Cols: Cols, Answer: answer}, f, copies, nil
}

// reference draws the figure upright without stretch/shear, dark on light.
func reference(f figure) (string, error) {
	img := image.NewRGBA(image.Rect(0, 0, PromptSize, PromptSize))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 246, 248, 250, 255
	}
	paint(img, f, PromptSize/2, PromptSize/2, PromptSize*0.41, 0, false, 1, 1, 0, 1.4, color.RGBA{70, 80, 96, 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return "", fmt.Errorf("mirror: %w", err)
	}
	return imagegen.DataURL("image/png", b.Bytes()), nil
}
