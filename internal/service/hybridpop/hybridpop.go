// Package hybridpop generates System-1 1-Tap spatial-frequency decoupled
// challenges ("hybrid_pop").
//
// Each 320×200 static puzzle (< 3 ms pure Go) combines:
//  1. A multi-scale fBm luminance + blue-yellow opponent cloud field overlaid
//     with zero-mean high-frequency luminance & chroma halftone/dither;
//  2. Six to eight razor-sharp high-contrast fine-line decoy icons on top that
//     monopolize Canny/Sobel edge gradients and VLM patch attention; and
//  3. Across open background regions clear of decoy centers, smooth Gaussian-
//     blurred (~68 px, zero sharp edge gradient) luminance + blue-yellow
//     (deuteranopia/protanopia-safe) giant silhouettes — only one of which
//     matches the upright PromptImage reference.
package hybridpop

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/rand/v2"
	"sync"

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width      = 320
	Height     = 200
	PromptSize = 52
	giantRad   = 34.5 // ~69 px diameter solid giant target silhouette
	hitRad     = 33.5 // covers stretched giant silhouette envelope including asymmetric shapes
)

type shapeDef struct {
	name   string
	symDeg float64 // rotational symmetry period (360 for chiral/1-fold, 72 for 5-star, 90 for cross)
	inside func(ux, uy float64) bool
	wire   [][][2]float64
}

var (
	starPoly = func() [][2]float64 {
		pts := make([][2]float64, 11)
		for i := range 10 {
			r := 0.98
			if i%2 == 1 {
				r = 0.42
			}
			a := -math.Pi/2 + float64(i)*math.Pi/5
			pts[i] = [2]float64{r * math.Cos(a), r * math.Sin(a)}
		}
		pts[10] = pts[0]
		return pts
	}()
	boltPoly = [][2]float64{
		{0.30, -0.94}, {-0.64, 0.10}, {-0.14, 0.10},
		{-0.30, 0.94}, {0.64, -0.10}, {0.14, -0.10}, {0.30, -0.94},
	}
	crownPoly = [][2]float64{
		{-0.78, 0.72}, {-0.96, -0.58}, {-0.38, 0.24},
		{0.00, -0.84}, {0.38, 0.24}, {0.96, -0.58}, {0.78, 0.72}, {-0.78, 0.72},
	}
	houseOuterPoly = [][2]float64{
		{0.0, -0.90}, {1.00, -0.04}, {0.64, -0.04}, {0.64, 0.84},
		{0.22, 0.84}, {0.22, 0.20}, {-0.22, 0.20}, {-0.22, 0.84},
		{-0.64, 0.84}, {-0.64, -0.04}, {-1.00, -0.04}, {0.0, -0.90},
	}
	arrowPoly = [][2]float64{
		{0.0, -0.95}, {0.92, 0.06}, {0.27, -0.12}, {0.27, 0.88},
		{-0.27, 0.88}, {-0.27, -0.12}, {-0.92, 0.06}, {0.0, -0.95},
	}
	heartWire = func() [][2]float64 {
		const n = 28
		pts := make([][2]float64, n+1)
		for i := 0; i <= n; i++ {
			t := 2 * math.Pi * float64(i) / n
			st := math.Sin(t)
			x := 16 * st * st * st
			y := -(13*math.Cos(t) - 5*math.Cos(2*t) - 2*math.Cos(3*t) - math.Cos(4*t))
			pts[i] = [2]float64{x / 19.5, y/19.5 + 0.06}
		}
		pts[n] = pts[0]
		return pts
	}()
)

var catalog = []shapeDef{
	{
		name:   "star",
		symDeg: 72,
		inside: func(ux, uy float64) bool { return imagegen.InPolygon(ux, uy, starPoly[:10]) },
		wire:   [][][2]float64{starPoly},
	},
	{
		name:   "heart",
		symDeg: 360,
		inside: func(ux, uy float64) bool {
			x := math.Abs(ux)
			y := uy + 0.08
			if math.Hypot(x-0.40, y+0.32) <= 0.48 {
				return true
			}
			return y >= -0.32 && y <= 0.88 && x <= 0.88*(0.88-y)/1.20
		},
		wire: [][][2]float64{heartWire},
	},
	{
		name:   "moon",
		symDeg: 360,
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
		symDeg: 180,
		inside: func(ux, uy float64) bool { return imagegen.InPolygon(ux, uy, boltPoly[:6]) },
		wire:   [][][2]float64{boltPoly},
	},
	{
		name:   "crown",
		symDeg: 360,
		inside: func(ux, uy float64) bool { return imagegen.InPolygon(ux, uy, crownPoly[:7]) },
		wire:   [][][2]float64{crownPoly},
	},
	{
		name:   "house",
		symDeg: 360,
		inside: func(ux, uy float64) bool { return imagegen.InPolygon(ux, uy, houseOuterPoly[:11]) },
		wire:   [][][2]float64{houseOuterPoly},
	},
	{
		name:   "arrow",
		symDeg: 360,
		inside: func(ux, uy float64) bool { return imagegen.InPolygon(ux, uy, arrowPoly[:7]) },
		wire:   [][][2]float64{arrowPoly},
	},
	{
		name:   "cross",
		symDeg: 90,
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

var shapeNormArea []float64

func init() {
	shapeNormArea = make([]float64, len(catalog))
	const gridN = 240
	const span = 3.0
	for i := range catalog {
		raw := catalog[i].inside
		var sx, sy float64
		var cnt int
		for gy := range gridN {
			y := -1.5 + (float64(gy)+0.5)*(span/gridN)
			for gx := range gridN {
				x := -1.5 + (float64(gx)+0.5)*(span/gridN)
				if raw(x, y) {
					sx += x
					sy += y
					cnt++
				}
			}
		}
		if cnt == 0 {
			continue
		}
		cx, cy := sx/float64(cnt), sy/float64(cnt)
		maxR := 0.0
		for gy := range gridN {
			y := -1.5 + (float64(gy)+0.5)*(span/gridN)
			for gx := range gridN {
				x := -1.5 + (float64(gx)+0.5)*(span/gridN)
				if raw(x, y) {
					if d := math.Hypot(x-cx, y-cy); d > maxR {
						maxR = d
					}
				}
			}
		}
		scale := maxR / 0.92
		if scale <= 0 {
			scale = 1.0
		}
		shapeNormArea[i] = (float64(cnt) * (span / gridN) * (span / gridN)) / (scale * scale)
		catalog[i].inside = func(ux, uy float64) bool {
			return raw(cx+ux*scale, cy+uy*scale)
		}
		newWire := make([][][2]float64, len(catalog[i].wire))
		for si, stroke := range catalog[i].wire {
			ns := make([][2]float64, len(stroke))
			for pi, pt := range stroke {
				ns[pi] = [2]float64{(pt[0] - cx) / scale, (pt[1] - cy) / scale}
			}
			newWire[si] = ns
		}
		catalog[i].wire = newWire
	}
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

var promptEnc = png.Encoder{
	CompressionLevel: png.BestSpeed,
	BufferPool:       &promptBufPool{},
}

type promptBufPool struct{ pool sync.Pool }

func (p *promptBufPool) Get() *png.EncoderBuffer {
	if b, ok := p.pool.Get().(*png.EncoderBuffer); ok {
		return b
	}
	return nil
}
func (p *promptBufPool) Put(b *png.EncoderBuffer) { p.pool.Put(b) }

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
	tilt := (r.Float64()*2 - 1) * 0.05
	cosT, sinT := math.Cos(tilt), math.Sin(tilt)
	const half = float64(PromptSize) / 2
	const rad = 14.2 // ~2.4× scale decoupling against canvas giantRad = 34.5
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
	if err := promptEnc.Encode(&buf, img); err != nil {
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

func antiCorrelationTilt(r *rand.Rand, shapeIdx int) float64 {
	sym := catalog[shapeIdx].symDeg
	// Keep chiral/1-fold shapes within an intuitive ±(14°..26°) human upright cone
	// while using scale decoupling (16 px vs 34 px), random polarity, and oblique
	// shading to defeat 1:1 upright template NCC.
	var deg float64
	switch {
	case sym <= 75: // 5-fold star: anti-phase at 28°..38°
		deg = 28.0 + r.Float64()*10.0
	case sym <= 95: // 4-fold cross: anti-phase at 34°..44°
		deg = 34.0 + r.Float64()*10.0
	case sym <= 185: // 2-fold bolt: ±(16°..26°)
		deg = 16.0 + r.Float64()*10.0
	default: // chiral / 1-fold shapes (crown/house/arrow/heart/moon): ±(14°..26°)
		deg = 14.0 + r.Float64()*12.0
	}
	if r.IntN(2) == 0 {
		deg = -deg
	}
	return deg * math.Pi / 180.0
}

// shapeFillGain normalizes opponent-chroma mass across slender vs bulky shapes
// using exact normalized area so blind 41×41 |R-B| integration never singles out
// bulky target silhouettes.
func shapeFillGain(shapeIdx int) float64 {
	area := shapeNormArea[shapeIdx]
	if area <= 0.1 {
		return 1.35
	}
	return math.Max(1.14, math.Min(1.85, 1.34/area))
}

func stampGiantMask(dstL, dstBY []float64, cx, cy, rad, tilt, stretch, gradAng, wL, wBY, slope float64, shapeIdx int) {
	cosT, sinT := math.Cos(tilt), math.Sin(tilt)
	cosG, sinG := math.Cos(gradAng), math.Sin(gradAng)
	inside := catalog[shapeIdx].inside
	reach := rad*1.16 + 3
	x0, y0 := max(0, int(cx-reach)), max(0, int(cy-reach))
	x1, y1 := min(Width, int(cx+reach+1)), min(Height, int(cy+reach+1))
	for y := y0; y < y1; y++ {
		fy := float64(y) + 0.5 - cy
		for x := x0; x < x1; x++ {
			fx := float64(x) + 0.5 - cx
			ux := (fx*cosT + fy*sinT) / (rad * stretch)
			uy := (-fx*sinT + fy*cosT) / (rad / stretch)
			if inside(ux, uy) {
				proj := ux*cosG + uy*sinG
				// Cohesive single-polarity luminance + blue-yellow fill across the
				// entire shape keeps every tip, notch, and shaft visually unified
				// for instant 1-second human recognition.
				shadeL := 0.96 + 0.18*proj
				shadeBY := 0.88 + slope*proj
				idx := y*Width + x
				dstL[idx] += wL * shadeL
				dstBY[idx] += wBY * max(0.28, shadeBY)
			}
		}
	}
}

type workBufs struct {
	envL, envBY, cloudL, cloudBY, tmp [Width * Height]float64
}

var workPool = sync.Pool{New: func() any { return &workBufs{} }}

// Generate synthesizes a 320×200 spatial-frequency decoupled hybrid_pop puzzle.
func Generate(r *rand.Rand, _ imagegen.Source) (click.Puzzle, error) {
	perm := r.Perm(len(catalog))
	targetShape := perm[0]

	// Place 1 giant low-frequency target silhouette + 2 well-separated non-target
	// low-frequency distractor silhouettes across the canvas (with tuple restart
	// so diagonal 2-center configurations never deadlock the 3rd silhouette).
	const margin = 43.0
	var centers [3][2]float64
	placedGiants := 0
	for outer := range 24 {
		placedGiants = 0
		minSep := 80.0
		if outer >= 12 {
			minSep = 74.0
		}
		for i := range 3 {
			for attempt := range 80 {
				sep := minSep
				if attempt >= 50 {
					sep = min(sep, 73.0)
				}
				cx := margin + r.Float64()*(Width-2*margin)
				cy := margin + r.Float64()*(Height-2*margin)
				ok := true
				for k := range placedGiants {
					if math.Hypot(cx-centers[k][0], cy-centers[k][1]) < sep {
						ok = false
						break
					}
				}
				if ok {
					centers[i] = [2]float64{cx, cy}
					placedGiants++
					break
				}
			}
			if placedGiants <= i {
				break
			}
		}
		if placedGiants == 3 {
			break
		}
	}
	if placedGiants < 3 {
		return click.Puzzle{}, fmt.Errorf("hybridpop: failed to place low-frequency silhouettes")
	}
	tx, ty := centers[0][0], centers[0][1]

	wb := workPool.Get().(*workBufs)
	defer workPool.Put(wb)
	clear(wb.envL[:])
	clear(wb.envBY[:])

	pol0 := 1.0
	if r.IntN(2) == 0 {
		pol0 = -1.0
	}
	// Target giant silhouette (~70 px diameter): unified single-colour luminance +
	// blue-yellow fill (weight 1.05..1.12) with intuitive upright-ish tilt.
	tRad := giantRad * (0.99 + r.Float64()*0.07)
	tTilt := antiCorrelationTilt(r, targetShape)
	tStretch := 1.05 + r.Float64()*0.07
	if r.IntN(2) == 0 {
		tStretch = 1.0 / tStretch
	}
	tWeight := 1.05 + r.Float64()*0.07
	stampGiantMask(wb.envL[:], wb.envBY[:], tx, ty, tRad, tTilt, tStretch, r.Float64()*2*math.Pi, pol0*tWeight, pol0*tWeight*0.66, 0.34, targetShape)

	// 2 distinct non-target low-frequency distractor silhouettes: compact ~56 px
	// diameter keeps the ~70 px target unmistakably dominant to human eyes while
	// matching the 22 px rescaled PromptImage NCC scale and 41×41 core |R-B| box.
	for d := 1; d < placedGiants; d++ {
		dShape := perm[d]
		pSign := -pol0
		if d == 2 {
			pSign = pol0
		}
		dRad := 25.0 + r.Float64()*2.5
		dTilt := (r.Float64()*2 - 1) * 0.26
		dWeight := 0.95 + r.Float64()*0.11
		byGain := shapeFillGain(dShape) * 1.25
		stampGiantMask(wb.envL[:], wb.envBY[:], centers[d][0], centers[d][1], dRad, dTilt, 1.0, r.Float64()*2*math.Pi, pSign*dWeight*0.72, pSign*dWeight*byGain, 0.14, dShape)
	}

	// Smooth with rad=3 (three 7×7 passes, ~9–10 px transition band): zero sharp
	// Canny/Sobel edges under halftone noise while keeping spikes/notches crisp!
	boxBlur3(wb.envL[:], wb.tmp[:], Width, Height, 3)
	boxBlur3(wb.envBY[:], wb.tmp[:], Width, Height, 3)

	// Multi-scale fBm clouds in BOTH luminance and blue-yellow opponent channels.
	s := r.Uint64() | 1
	next := func() uint64 {
		s ^= s << 13
		s ^= s >> 7
		s ^= s << 17
		return s
	}
	for i := range wb.cloudL {
		q := next()
		wb.cloudL[i] = float64(int(q&1023)-512) * (1.0 / 512.0)
		wb.cloudBY[i] = float64(int((q>>12)&1023)-512) * (1.0 / 512.0)
	}
	boxBlur3(wb.cloudL[:], wb.tmp[:], Width, Height, 17)
	boxBlur3(wb.cloudBY[:], wb.tmp[:], Width, Height, 15)

	// Synthesize base canvas: gentle luminance & blue-yellow clouds + low-freq
	// giant envelopes + zero-mean high-frequency luminance & chroma halftone.
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	for y := range Height {
		hy := (y >> 1) & 1
		cy := (y / 3) & 1
		for x := range Width {
			idx := y*Width + x
			eL := wb.envL[idx]
			eBY := wb.envBY[idx]
			clL := wb.cloudL[idx] * 420.0   // gentle macro luminance cloud
			clBY := wb.cloudBY[idx] * 340.0 // reduced macro blue-yellow cloud preserves silhouette borders

			checkerL := 21.0
			if ((x>>1)&1)^hy == 0 {
				checkerL = -21.0
			}
			checkerBY := 16.0
			if ((x/3)&1)^cy == 0 {
				checkerBY = -16.0
			}
			q := next()
			jitL := float64(int((q>>20)&31)-15) * 0.85
			jitBY := float64(int((q>>26)&31)-15) * 0.70

			baseL := 146.0 + clL + checkerL + jitL + eL*38.0
			by := clBY + checkerBY + jitBY + eBY*48.0
			cr := baseL + by
			cg := baseL + by*0.72
			cb := baseL - by

			off := img.PixOffset(x, y)
			img.Pix[off] = uint8(max(0, min(255, int(math.Round(cr)))))
			img.Pix[off+1] = uint8(max(0, min(255, int(math.Round(cg)))))
			img.Pix[off+2] = uint8(max(0, min(255, int(math.Round(cb)))))
			img.Pix[off+3] = 255
		}
	}

	// Draw 6–8 continuous razor-sharp fine-line high-frequency decoy icons on top,
	// keeping decoy centers clear of the target giant silhouette.
	decoyCount := 6 + r.IntN(3)
	type decoyPos struct{ x, y float64 }
	var decoys []decoyPos
	for i := range decoyCount {
		dShape := perm[1+(i%(len(catalog)-1))] // never draws targetShape as a sharp decoy
		for attempt := range 160 {
			minTargetClear := 50.0
			if attempt > 100 {
				minTargetClear = 45.0
			}
			dx := 22.0 + r.Float64()*(Width-44.0)
			dy := 22.0 + r.Float64()*(Height-44.0)
			if math.Hypot(dx-tx, dy-ty) < minTargetClear {
				continue
			}
			ok := true
			for _, p := range decoys {
				if math.Hypot(dx-p.x, dy-p.y) < 35.0 {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			decoys = append(decoys, decoyPos{dx, dy})
			rad := 13.0 + r.Float64()*2.5
			ang := (r.Float64()*2 - 1) * 0.40
			ca, sa := math.Cos(ang), math.Sin(ang)
			halo := color.RGBA{250, 252, 255, 255}
			ink := imagegen.HSV(r.Float64()*360, 0.85, 0.22)
			for _, stroke := range catalog[dShape].wire {
				pts := make([][2]float64, len(stroke))
				for k, p := range stroke {
					pts[k] = [2]float64{
						dx + (p[0]*ca-p[1]*sa)*rad,
						dy + (p[0]*sa+p[1]*ca)*rad,
					}
				}
				// Dense <= 0.5 px interpolation ensures continuous sharp fine-line strokes
				// instead of beaded vertex dots.
				dense := imagegen.Polyline(pts...)
				imagegen.Stroke(img, dense, 2.5, halo, 0.92)
				imagegen.Stroke(img, dense, 1.2, ink, 0.98)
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
