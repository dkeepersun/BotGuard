// Package hybridpop generates System-1 1-Tap spatial-frequency decoupled
// challenges ("hybrid_pop").
//
// Each 320×200 static puzzle (< 3 ms pure Go) combines:
//  1. A multi-scale fBm + zero-mean high-frequency halftone/dither textured ground;
//  2. Six to eight razor-sharp high-contrast fine-line decoy icons on top that
//     monopolize Canny/Sobel edge gradients and VLM patch attention; and
//  3. At a random open background region clear of decoy centers, a ~60 px
//     low-spatial-frequency Gaussian-smoothed (3-pass box blur, zero sharp edge
//     gradient) luminance + blue-yellow (deuteranopia/protanopia-safe) giant
//     target silhouette matching PromptImage.
package hybridpop

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/rand/v2"

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width      = 320
	Height     = 200
	PromptSize = 52
	giantRad   = 30.0 // ~60 px diameter giant silhouette
	hitRad     = 28.5 // π·28.5² / (320·200) = 3.99% (~4-5% blind-guess area)
)

type shapeDef struct {
	name   string
	inside func(ux, uy float64) bool
	wire   [][][2]float64 // sharp polyline strokes for small decoy icons
}

var (
	starPoly = func() [][2]float64 {
		pts := make([][2]float64, 11)
		for i := range 10 {
			r := 0.96
			if i%2 == 1 {
				r = 0.46
			}
			a := -math.Pi/2 + float64(i)*math.Pi/5
			pts[i] = [2]float64{r * math.Cos(a), r * math.Sin(a)}
		}
		pts[10] = pts[0]
		return pts
	}()
	boltPoly = [][2]float64{
		{0.18, -0.95}, {-0.54, 0.08}, {-0.04, 0.08},
		{-0.24, 0.95}, {0.56, -0.10}, {0.06, -0.10}, {0.18, -0.95},
	}
	crownPoly = [][2]float64{
		{-0.82, 0.66}, {-0.92, -0.44}, {-0.40, 0.12},
		{0.00, -0.68}, {0.40, 0.12}, {0.92, -0.44}, {0.82, 0.66}, {-0.82, 0.66},
	}
	housePoly = [][2]float64{
		{0.0, -0.92}, {0.88, -0.08}, {0.62, -0.08}, {0.62, 0.82},
		{-0.62, 0.82}, {-0.62, -0.08}, {-0.88, -0.08}, {0.0, -0.92},
	}
	arrowPoly = [][2]float64{
		{0.0, -0.92}, {0.82, -0.06}, {0.36, -0.06}, {0.36, 0.86},
		{-0.36, 0.86}, {-0.36, -0.06}, {-0.82, -0.06}, {0.0, -0.92},
	}
)

var catalog = []shapeDef{
	{
		name:   "star",
		inside: func(ux, uy float64) bool { return imagegen.InPolygon(ux, uy, starPoly[:10]) },
		wire:   [][][2]float64{starPoly},
	},
	{
		name: "heart",
		inside: func(ux, uy float64) bool {
			x := math.Abs(ux)
			y := uy + 0.08
			if math.Hypot(x-0.38, y+0.30) <= 0.46 {
				return true
			}
			return y >= -0.30 && y <= 0.86 && x <= 0.84*(0.86-y)/1.16
		},
		wire: [][][2]float64{{{0, 0.82}, {-0.76, -0.08}, {-0.68, -0.58}, {-0.26, -0.72}, {0, -0.40}, {0.26, -0.72}, {0.68, -0.58}, {0.76, -0.08}, {0, 0.82}}},
	},
	{
		name: "moon",
		inside: func(ux, uy float64) bool {
			if ux*ux+uy*uy > 0.92*0.92 {
				return false
			}
			dx := ux - 0.40
			return dx*dx+uy*uy > 0.65*0.65
		},
		wire: func() [][][2]float64 {
			var arc [][2]float64
			for i := 0; i <= 14; i++ {
				a := 0.72 + float64(i)*(2*math.Pi-1.44)/14.0
				arc = append(arc, [2]float64{0.88 * math.Cos(a), 0.88 * math.Sin(a)})
			}
			for i := 14; i >= 0; i-- {
				a := 1.05 + float64(i)*(2*math.Pi-2.10)/14.0
				arc = append(arc, [2]float64{0.38 + 0.62*math.Cos(a), 0.62 * math.Sin(a)})
			}
			arc = append(arc, arc[0])
			return [][][2]float64{arc}
		}(),
	},
	{
		name:   "bolt",
		inside: func(ux, uy float64) bool { return imagegen.InPolygon(ux, uy, boltPoly[:6]) },
		wire:   [][][2]float64{boltPoly},
	},
	{
		name:   "crown",
		inside: func(ux, uy float64) bool { return imagegen.InPolygon(ux, uy, crownPoly[:7]) },
		wire:   [][][2]float64{crownPoly},
	},
	{
		name:   "house",
		inside: func(ux, uy float64) bool { return imagegen.InPolygon(ux, uy, housePoly[:7]) },
		wire:   [][][2]float64{housePoly},
	},
	{
		name:   "arrow",
		inside: func(ux, uy float64) bool { return imagegen.InPolygon(ux, uy, arrowPoly[:7]) },
		wire:   [][][2]float64{arrowPoly},
	},
	{
		name: "cross",
		inside: func(ux, uy float64) bool {
			ax, ay := math.Abs(ux), math.Abs(uy)
			return (ax <= 0.34 && ay <= 0.90) || (ay <= 0.34 && ax <= 0.90)
		},
		wire: [][][2]float64{{
			{-0.34, -0.90}, {0.34, -0.90}, {0.34, -0.34}, {0.90, -0.34},
			{0.90, 0.34}, {0.34, 0.34}, {0.34, 0.90}, {-0.34, 0.90},
			{-0.34, 0.34}, {-0.90, 0.34}, {-0.90, -0.34}, {-0.34, -0.34}, {-0.34, -0.90},
		}},
	},
}

// boxBlur3 runs 3 separable horizontal + vertical sliding-window box-blur passes
// of radius rad (~Gaussian σ ≈ rad*1.05) in O(W·H) with zero sharp transitions.
func boxBlur3(buf, tmp []float64, w, h, rad int) {
	inv := 1.0 / float64(2*rad+1)
	for range 3 {
		for y := range h {
			row := y * w
			sum := buf[row] * float64(rad+1)
			for x := 1; x <= rad; x++ {
				sum += buf[row+min(w-1, x)]
			}
			for x := range w {
				tmp[row+x] = sum * inv
				left := max(0, x-rad)
				right := min(w-1, x+rad+1)
				sum += buf[row+right] - buf[row+left]
			}
		}
		for x := range w {
			sum := tmp[x] * float64(rad+1)
			for y := 1; y <= rad; y++ {
				sum += tmp[min(h-1, y)*w+x]
			}
			for y := range h {
				buf[y*w+x] = sum * inv
				top := max(0, y-rad)
				bot := min(h-1, y+rad+1)
				sum += tmp[bot*w+x] - tmp[top*w+x]
			}
		}
	}
}

func renderPromptIcon(r *rand.Rand, shapeIdx int) (string, error) {
	img := image.NewRGBA(image.Rect(0, 0, PromptSize, PromptSize))
	bg := color.RGBA{248, 250, 252, 255}
	fg := color.RGBA{30, 41, 59, 255}
	border := color.RGBA{203, 213, 225, 255}
	for y := range PromptSize {
		for x := range PromptSize {
			c := bg
			if x == 0 || y == 0 || x == PromptSize-1 || y == PromptSize-1 {
				c = border
			}
			img.SetRGBA(x, y, c)
		}
	}
	tilt := (r.Float64()*2 - 1) * 0.12
	cosT, sinT := math.Cos(tilt), math.Sin(tilt)
	const half = float64(PromptSize) / 2
	const rad = 18.5
	inside := catalog[shapeIdx].inside

	for y := 2; y < PromptSize-2; y++ {
		for x := 2; x < PromptSize-2; x++ {
			hits := 0
			for sy := range 2 {
				for sx := range 2 {
					dx := (float64(x) + (float64(sx)+0.5)*0.5 - half) / rad
					dy := (float64(y) + (float64(sy)+0.5)*0.5 - half) / rad
					if inside(dx*cosT+dy*sinT, -dx*sinT+dy*cosT) {
						hits++
					}
				}
			}
			if hits > 0 {
				imagegen.Blend(img, x, y, fg, float64(hits)/4.0)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	return imagegen.DataURL("image/png", buf.Bytes()), nil
}

func hybridPrompt(variant int) prompt.Text {
	switch variant % 3 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: "点击背景里的大图",
			prompt.ZhTW: "點擊背景裡的大圖",
			prompt.En:   "Click giant shape in background",
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: "点藏在背景的大图",
			prompt.ZhTW: "點藏在背景的大圖",
			prompt.En:   "Tap big shape hidden in background",
		}
	default:
		return prompt.Text{
			prompt.ZhCN: "点击藏在背景的大图",
			prompt.ZhTW: "點擊藏在背景的大圖",
			prompt.En:   "Click large background silhouette",
		}
	}
}

func stampGiantMask(dst []float64, cx, cy, rad, tilt, weight float64, shapeIdx int) {
	cosT, sinT := math.Cos(tilt), math.Sin(tilt)
	inside := catalog[shapeIdx].inside
	x0, y0 := max(0, int(cx-rad-2)), max(0, int(cy-rad-2))
	x1, y1 := min(Width, int(cx+rad+3)), min(Height, int(cy+rad+3))
	for y := y0; y < y1; y++ {
		fy := float64(y) + 0.5 - cy
		for x := x0; x < x1; x++ {
			fx := float64(x) + 0.5 - cx
			ux := (fx*cosT + fy*sinT) / rad
			uy := (-fx*sinT + fy*cosT) / rad
			if inside(ux, uy) {
				dst[y*Width+x] += weight
			}
		}
	}
}

// Generate synthesizes a 320×200 spatial-frequency decoupled hybrid_pop puzzle.
func Generate(r *rand.Rand, _ imagegen.Source) (click.Puzzle, error) {
	perm := r.Perm(len(catalog))
	targetShape := perm[0]
	shadowDistractorShape := perm[1]

	// 1. Place the ~60 px giant low-frequency target silhouette, plus one
	//    opposite-polarity low-frequency giant distractor shape far away so
	//    naive low-pass energy / DoG peak detectors cannot bypass PromptImage.
	const margin = 44.0
	tx := margin + r.Float64()*(Width-2*margin)
	ty := margin + r.Float64()*(Height-2*margin)

	var sx, sy float64
	for range 80 {
		sx = margin + r.Float64()*(Width-2*margin)
		sy = margin + r.Float64()*(Height-2*margin)
		if math.Hypot(sx-tx, sy-ty) >= 112.0 {
			break
		}
	}

	polarity := 1.0
	if r.IntN(2) == 0 {
		polarity = -1.0
	}

	env := make([]float64, Width*Height)
	tmp := make([]float64, Width*Height)
	stampGiantMask(env, tx, ty, giantRad, (r.Float64()*2-1)*0.16, polarity*1.0, targetShape)
	stampGiantMask(env, sx, sy, giantRad*0.95, (r.Float64()*2-1)*0.20, -polarity*0.92, shadowDistractorShape)
	// Smooth over ~14 px transition band (σ ≈ 5.2 px): zero sharp Canny/Sobel edges!
	boxBlur3(env, tmp, Width, Height, 5)

	// Smooth broad cloud field so global low-pass variance spans the whole canvas.
	cloud := make([]float64, Width*Height)
	s := r.Uint64() | 1
	next := func() uint64 {
		s ^= s << 13
		s ^= s >> 7
		s ^= s << 17
		return s
	}
	for i := range cloud {
		cloud[i] = float64(int(next()&1023)-512) / 512.0
	}
	boxBlur3(cloud, tmp, Width, Height, 18)

	// 2. Synthesize base canvas: smooth cloud + low-frequency opponent target
	//    envelope + zero-mean high-frequency 2×2 halftone & micro-dither.
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	for y := range Height {
		hy := (y / 2) & 1
		for x := range Width {
			idx := y*Width + x
			e := env[idx]
			cl := cloud[idx] * 115.0 // ±22 smooth ambient variation

			// Zero-mean high-frequency halftone screen + micro grain (dominates pixel-level gradients).
			checker := 22.0
			if ((x/2)&1)^hy == 0 {
				checker = -22.0
			}
			jit := float64(int((next()>>20)&31)-15) * 0.9

			// Luminance + Blue-Yellow opponent envelope (colour-blind friendly).
			baseL := 146.0 + cl + checker + jit
			cr := baseL + e*44.0
			cg := baseL + e*35.0
			cb := baseL - e*42.0

			off := img.PixOffset(x, y)
			img.Pix[off] = uint8(max(0, min(255, int(math.Round(cr)))))
			img.Pix[off+1] = uint8(max(0, min(255, int(math.Round(cg)))))
			img.Pix[off+2] = uint8(max(0, min(255, int(math.Round(cb)))))
			img.Pix[off+3] = 255
		}
	}

	// 3. Draw 6–8 razor-sharp fine-line high-frequency decoy icons on top,
	//    keeping decoy centers well clear of the giant target center (tx, ty).
	decoyCount := 6 + r.IntN(3)
	type decoyPos struct{ x, y float64 }
	var decoys []decoyPos
	for i := range decoyCount {
		dShape := perm[1+(i%(len(catalog)-1))] // never draws targetShape as a sharp decoy
		for range 120 {
			dx := 24.0 + r.Float64()*(Width-48.0)
			dy := 24.0 + r.Float64()*(Height-48.0)
			if math.Hypot(dx-tx, dy-ty) < 48.0 {
				continue
			}
			ok := true
			for _, p := range decoys {
				if math.Hypot(dx-p.x, dy-p.y) < 38.0 {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			decoys = append(decoys, decoyPos{dx, dy})
			rad := 13.0 + r.Float64()*2.5
			ang := (r.Float64()*2 - 1) * 0.35
			ca, sa := math.Cos(ang), math.Sin(ang)
			halo := color.RGBA{250, 252, 255, 255}
			ink := imagegen.HSV(r.Float64()*360, 0.85, 0.24)
			for _, stroke := range catalog[dShape].wire {
				pts := make([][2]float64, len(stroke))
				for k, p := range stroke {
					pts[k] = [2]float64{
						dx + (p[0]*ca-p[1]*sa)*rad,
						dy + (p[0]*sa+p[1]*ca)*rad,
					}
				}
				imagegen.Stroke(img, pts, 3.0, halo, 0.92)
				imagegen.Stroke(img, pts, 1.4, ink, 0.98)
			}
			break
		}
	}

	if len(decoys) < 5 {
		return click.Puzzle{}, fmt.Errorf("hybridpop: placed only %d decoys", len(decoys))
	}

	url, err := imagegen.JPEG(r, img)
	if err != nil {
		return click.Puzzle{}, err
	}
	promptImg, err := renderPromptIcon(r, targetShape)
	if err != nil {
		return click.Puzzle{}, err
	}
	pt := hybridPrompt(r.IntN(3))
	return click.Puzzle{
		Image:       url,
		Prompt:      pt[prompt.ZhCN],
		Prompts:     pt,
		PromptImage: promptImg,
		Width:       Width,
		Height:      Height,
		Targets:     []click.Target{{X: tx, Y: ty, R: hitRad}},
	}, nil
}
