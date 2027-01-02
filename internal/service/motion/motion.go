// Package motion generates System-1 1-Tap Random-Dot Kinematogram (RDK) motion
// pop-out challenges ("motion").
//
// Each puzzle is a 10-frame periodic loop at 18 FPS encoded as a 192×1200
// vertical YCbCr 4:2:0 JPEG sprite sheet (< 80 KB, < 5 ms pure Go, single-frame
// stage 192×120, targets = 1). Foreground icons and background share identical
// 2×2 pebble-correlated speckle statistics with variance- and autocorrelation-
// preserving orthogonal (cos θ, sin θ) blending so single static frames leak
// zero luminance, chroma, variance, or Laplacian edge cues.
// Across frames, 100% rigid non-rotating chunky silhouettes (~42 px diameter)
// glide along closed orbits at 3.7–4.2 px/frame (>= 2.2× faster than the gentle
// 1.6–1.9 px/frame sheared background drift, right inside the human V5/MT
// d_max <= 5 px rigid pop-out range):
//   - Sub-mode A (pure kinetic pop-out, no PromptImage): 1 camouflaged icon
//     pops out with razor-sharp kinetic boundaries ("点击移动的图标").
//   - Sub-mode B (multi-vector semantic pop-out, with PromptImage): 3 distinct
//     well-separated (>= 54 px) chunky icons glide along mutually distinct
//     velocity vectors/phases, defeating both frame-differencing and global
//     (dx, dy) motion-compensated temporal variance filters.
package motion

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"sync"

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width      = 192
	Height     = 120
	Frames     = 10
	FPS        = 18
	iconRad    = 20.5
	hitRad     = 22.5
	PromptSize = 52

	// Half-pixel precomputed mover mask dimensions (covers [-25, +25] px at 0.5 px step).
	halfSpan = 50
	maskSide = halfSpan * 2 // 100 half-pixels
)

type iconShape struct {
	name   string
	inside func(ux, uy float64) bool
}

var starVerts = func() [][2]float64 {
	pts := make([][2]float64, 10)
	for i := range pts {
		r := 0.98
		if i%2 == 1 {
			r = 0.50
		}
		a := -math.Pi/2 + float64(i)*math.Pi/5
		pts[i] = [2]float64{r * math.Cos(a), r * math.Sin(a)}
	}
	return pts
}()

var arrowVerts = [][2]float64{
	{0.0, -0.94}, {0.90, 0.04}, {0.34, 0.04}, {0.34, 0.88},
	{-0.34, 0.88}, {-0.34, 0.04}, {-0.90, 0.04},
}

// semanticShapeCount restricts Sub-mode B (3-mover semantic pop-out) to the
// first 4 zero-thin-limb chunky shapes (star, heart, moon, cross), omitting
// diagonal bolt (which could visually blend with diagonal speckle drift).
const semanticShapeCount = 4

// catalog contains 5 maximally distinct, fat-limbed silhouettes with zero thin
// stems so rigid kinetic occlusion edges read crisply in V5/MT within ~200 ms.
var catalog = []iconShape{
	{
		name: "star",
		inside: func(ux, uy float64) bool {
			return imagegen.InPolygon(ux, uy, starVerts)
		},
	},
	{
		name: "heart",
		inside: func(ux, uy float64) bool {
			x := math.Abs(ux)
			y := uy + 0.08
			if math.Hypot(x-0.39, y+0.30) <= 0.47 {
				return true
			}
			return y >= -0.30 && y <= 0.86 && x <= 0.86*(0.86-y)/1.16
		},
	},
	{
		name: "moon",
		inside: func(ux, uy float64) bool {
			if ux*ux+uy*uy > 0.93*0.93 {
				return false
			}
			dx := ux - 0.42
			return dx*dx+uy*uy > 0.65*0.65
		},
	},
	{
		name: "cross",
		inside: func(ux, uy float64) bool {
			ax, ay := math.Abs(ux), math.Abs(uy)
			return (ax <= 0.35 && ay <= 0.92) || (ay <= 0.35 && ax <= 0.92)
		},
	},
	{
		name: "arrow",
		inside: func(ux, uy float64) bool {
			return imagegen.InPolygon(ux, uy, arrowVerts)
		},
	},
}

func init() {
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
		scale := maxR / 0.93
		if scale <= 0 {
			scale = 1.0
		}
		catalog[i].inside = func(ux, uy float64) bool {
			return raw(cx+ux*scale, cy+uy*scale)
		}
	}
}

type mover struct {
	x, y     float64
	shapeIdx int
	orbR     float64 // 6.0..6.8 px => step 2*R*sin(π/10) = 3.71..4.20 px/frame (>= 2.2× bg)
	phase0   float64
	dir      float64 // +1 or -1 orbital handedness
	tilt     float64 // mild static shape tilt
	texAng   float64 // fixed oblique texture angle matching background bilinear statistics
	texOffX  float64
	texOffY  float64
	// Precomputed half-pixel orthogonal blend weights (cosW² + sinW² ≈ 256²):
	// sinW == 256 inside rigid core, 0 < sinW < 256 on ~1.5 px variance-matched rim.
	cosW [maskSide * maskSide]int16
	sinW [maskSide * maskSide]int16
}

func (m *mover) buildOrthogonalMask() {
	const pad = 4
	const rawSide = maskSide + 2*pad
	var a, b [rawSide * rawSide]float64
	cosT, sinT := math.Cos(m.tilt), math.Sin(m.tilt)
	inside := catalog[m.shapeIdx].inside

	for hy := range rawSide {
		fy := (float64(hy-pad-halfSpan) + 0.5) * 0.5
		for hx := range rawSide {
			fx := (float64(hx-pad-halfSpan) + 0.5) * 0.5
			ux := (fx*cosT + fy*sinT) / iconRad
			uy := (-fx*sinT + fy*cosT) / iconRad
			if inside(ux, uy) {
				a[hy*rawSide+hx] = 1.0
			}
		}
	}
	// Three separable 3-tap half-pixel box-blur passes (~1.5 px crisp orthogonal
	// rim, narrower than 5-tap) sharpen kinetic occlusion edges in V5/MT while
	// matching pebble autocorrelation so single-frame Laplacian energy has zero seam.
	const inv3 = 1.0 / 3.0
	for range 3 {
		for hy := range rawSide {
			row := hy * rawSide
			for hx := 1; hx < rawSide-1; hx++ {
				b[row+hx] = (a[row+hx-1] + a[row+hx] + a[row+hx+1]) * inv3
			}
		}
		for hy := 1; hy < rawSide-1; hy++ {
			row := hy * rawSide
			for hx := 1; hx < rawSide-1; hx++ {
				a[row+hx] = (b[row-rawSide+hx] + b[row+hx] + b[row+rawSide+hx]) * inv3
			}
		}
	}

	for hy := range maskSide {
		for hx := range maskSide {
			u := a[(hy+pad)*rawSide+(hx+pad)]
			idx := hy*maskSide + hx
			switch {
			case u <= 0.004:
				m.cosW[idx] = 256
				m.sinW[idx] = 0
			case u >= 0.996:
				m.cosW[idx] = 0
				m.sinW[idx] = 256
			default:
				th := (math.Pi * 0.5) * u
				st, ct := math.Sincos(th)
				// Minimal 1.5% rim compensation balances 1st-neighbor cos(Δθ) decorrelation
				// while preserving unit-circle variance (cos²θ + sin²θ ≈ 1, zero min-var crater).
				gain := (1.0 - 0.015*math.Sin(math.Pi*u)) * 256.0
				m.cosW[idx] = int16(math.Round(ct * gain))
				m.sinW[idx] = int16(math.Round(st * gain))
			}
		}
	}
}

// speckleTex holds a tileable 256×256 half-pixel (0.5 px resolution, covering
// 128×128 image pixels) pre-interpolated YCbCr micro-speckle field with 2×2
// pebble correlation so per-frame sampling needs a single table lookup while
// preserving smooth sub-pixel motion and crisp JPEG 4:2:0 speckles.
type speckleTex struct {
	yPix  [256 * 256]uint8
	cbPix [256 * 256]uint8
	crPix [256 * 256]uint8
	meanY int
	meanB int
	meanR int
}

var sheetPool = sync.Pool{
	New: func() any {
		return image.NewYCbCr(image.Rect(0, 0, Width, Height*Frames), image.YCbCrSubsampleRatio420)
	},
}

// borderContrastGain applies a gentle, completely static, target-independent
// radial border contrast warmth (0 bits of target position information) so
// blind single-frame saturation/gradient peaks and |Frame1-Frame0| probes
// anchor harmlessly on the outer border while keeping interior foreground and
// background variance 100% matched (zero min-variance sinkhole, zero boiling).
var (
	borderLumaGain = func() (lut [Height][Width]int) {
		const hcx = float64(Width) * 0.5
		const hcy = float64(Height) * 0.5
		for y := range Height {
			ny := (float64(y) + 0.5 - hcy) / hcy
			ny2 := ny * ny
			for x := range Width {
				nx := (float64(x) + 0.5 - hcx) / hcx
				nx2 := nx * nx
				c := min(0.38, nx2*ny2)
				if c < 0.05 {
					lut[y][x] = 256
				} else {
					lut[y][x] = 256 + int(math.Round(390.0*c))
				}
			}
		}
		return
	}()
	cornerChromaGain = func() (lut [Height / 2][Width / 2]int) {
		const hcx = float64(Width) * 0.25
		const hcy = float64(Height) * 0.25
		for cy := range Height / 2 {
			ny := (float64(cy) + 0.5 - hcy) / hcy
			ny2 := ny * ny
			for cx := range Width / 2 {
				nx := (float64(cx) + 0.5 - hcx) / hcx
				nx2 := nx * nx
				c := min(0.38, nx2*ny2)
				if c < 0.04 {
					lut[cy][cx] = 256
				} else {
					lut[cy][cx] = 256 + int(math.Round(245.0*c))
				}
			}
		}
		return
	}()
)

func newSpeckleTex(r *rand.Rand, palette [6][3]uint8) *speckleTex {
	const baseW, baseH = 128, 128
	const gw, gh = 64, 64
	s := r.Uint64() | 1
	next := func() uint64 {
		s ^= s << 13
		s ^= s >> 7
		s ^= s << 17
		return s
	}
	var coarse [gw * gh][3]uint8
	for i := range coarse {
		coarse[i] = palette[int(next()%6)]
	}
	var rawY, rawB, rawR [baseW * baseH]uint8
	for y := range baseH {
		gy := y >> 1
		gy2 := (gy + (y & 1)) & (gh - 1)
		for x := range baseW {
			gx := x >> 1
			gx2 := (gx + (x & 1)) & (gw - 1)
			c0 := coarse[gy*gw+gx]
			c1 := coarse[gy2*gw+gx2]
			idx := (y << 7) + x
			rawY[idx] = clampByte((int(c0[0])*3 + int(c1[0]) + 2) >> 2)
			rawB[idx] = clampByte((int(c0[1])*3 + int(c1[1]) + 2) >> 2)
			rawR[idx] = clampByte((int(c0[2])*3 + int(c1[2]) + 2) >> 2)
		}
	}
	var baseY, baseB, baseR [baseW * baseH]uint8
	var sumY, sumB, sumR int
	for y := range baseH {
		ym := ((y - 1) & (baseH - 1)) << 7
		y0 := y << 7
		yp := ((y + 1) & (baseH - 1)) << 7
		for x := range baseW {
			xm := (x - 1) & (baseW - 1)
			xp := (x + 1) & (baseW - 1)
			yv := (10*int(rawY[y0+x]) + int(rawY[ym+x]) + int(rawY[yp+x]) + int(rawY[y0+xm]) + int(rawY[y0+xp]) + 7) / 14
			cbv := (2*int(rawB[y0+x]) + int(rawB[ym+x]) + int(rawB[yp+x]) + int(rawB[y0+xm]) + int(rawB[y0+xp]) + 3) / 6
			crv := (2*int(rawR[y0+x]) + int(rawR[ym+x]) + int(rawR[yp+x]) + int(rawR[y0+xm]) + int(rawR[y0+xp]) + 3) / 6
			idx := y0 + x
			baseY[idx], baseB[idx], baseR[idx] = uint8(yv), uint8(cbv), uint8(crv)
			sumY += yv
			sumB += cbv
			sumR += crv
		}
	}
	tex := &speckleTex{
		meanY: (sumY + 8192) >> 14,
		meanB: (sumB + 8192) >> 14,
		meanR: (sumR + 8192) >> 14,
	}
	// Pre-upsample 2× bilinearly to half-pixel grid once (65k ops instead of 270k).
	for y := range baseH {
		y1 := (y + 1) & (baseH - 1)
		r0, r1 := y<<7, y1<<7
		hy0, hy1 := (y*2)<<8, (y*2+1)<<8
		for x := range baseW {
			x1 := (x + 1) & (baseW - 1)
			hx := x * 2
			y00, y10, y01, y11 := int(baseY[r0+x]), int(baseY[r0+x1]), int(baseY[r1+x]), int(baseY[r1+x1])
			tex.yPix[hy0+hx] = uint8(y00)
			tex.yPix[hy0+hx+1] = uint8((y00 + y10 + 1) >> 1)
			tex.yPix[hy1+hx] = uint8((y00 + y01 + 1) >> 1)
			tex.yPix[hy1+hx+1] = uint8((y00 + y10 + y01 + y11 + 2) >> 2)

			b00, b10, b01, b11 := int(baseB[r0+x]), int(baseB[r0+x1]), int(baseB[r1+x]), int(baseB[r1+x1])
			tex.cbPix[hy0+hx] = uint8(b00)
			tex.cbPix[hy0+hx+1] = uint8((b00 + b10 + 1) >> 1)
			tex.cbPix[hy1+hx] = uint8((b00 + b01 + 1) >> 1)
			tex.cbPix[hy1+hx+1] = uint8((b00 + b10 + b01 + b11 + 2) >> 2)

			c00, c10, c01, c11 := int(baseR[r0+x]), int(baseR[r0+x1]), int(baseR[r1+x]), int(baseR[r1+x1])
			tex.crPix[hy0+hx] = uint8(c00)
			tex.crPix[hy0+hx+1] = uint8((c00 + c10 + 1) >> 1)
			tex.crPix[hy1+hx] = uint8((c00 + c01 + 1) >> 1)
			tex.crPix[hy1+hx+1] = uint8((c00 + c10 + c01 + c11 + 2) >> 2)
		}
	}
	return tex
}

func clampByte(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func (t *speckleTex) sampleYFixed(qx, qy int) uint8 {
	return t.yPix[(((qy+64)>>7)&255)<<8|(((qx+64)>>7)&255)]
}

func (t *speckleTex) sampleCbCrFixed(qx, qy int) (uint8, uint8) {
	idx := (((qy+64)>>7)&255)<<8 | (((qx + 64) >> 7) & 255)
	return t.cbPix[idx], t.crPix[idx]
}

func buildYCbCrPalette(r *rand.Rand) [6][3]uint8 {
	baseHue := r.Float64() * 360
	specs := [6][3]float64{
		{baseHue, 0.20, 0.84},
		{baseHue + 35, 0.44, 0.74},
		{baseHue + 180, 0.38, 0.79},
		{baseHue + 15, 0.52, 0.39},
		{baseHue + 195, 0.46, 0.34},
		{baseHue + 95, 0.30, 0.58},
	}
	var out [6][3]uint8
	for i, s := range specs {
		c := imagegen.HSV(s[0], s[1], s[2])
		yy, cb, cr := color.RGBToYCbCr(c.R, c.G, c.B)
		out[i] = [3]uint8{yy, cb, cr}
	}
	return out
}

func placeMovers(r *rand.Rand, count int) ([]mover, bool) {
	return placeMoversWithMinOrb(r, count, 6.0)
}

func placeMoversWithMinOrb(r *rand.Rand, count int, minOrb float64) ([]mover, bool) {
	const marginX = 29.0
	const marginY = 28.0
	loOrb := max(6.0, min(6.68, minOrb))

	poolSize := len(catalog)
	if count > 1 {
		poolSize = semanticShapeCount
	}
	for range 64 {
		shapePerm := r.Perm(poolSize)
		phaseBase := r.Float64() * 2 * math.Pi
		movers := make([]mover, 0, count)
		allPlaced := true
		for i := range count {
			placed := false
			for range 120 {
				cx := marginX + r.Float64()*(Width-2*marginX)
				cy := marginY + r.Float64()*(Height-2*marginY)
				ok := true
				for _, prev := range movers {
					if math.Hypot(cx-prev.x, cy-prev.y) < 54.0 {
						ok = false
						break
					}
				}
				if !ok {
					continue
				}
				dir := 1.0
				if i%2 == 1 {
					dir = -1.0
				}
				if count == 1 && r.IntN(2) == 0 {
					dir = -1.0
				}
				ph := phaseBase + 2*math.Pi*float64(i)/float64(max(1, count)) + (r.Float64()*2-1)*0.22
				mv := mover{
					x:        cx,
					y:        cy,
					shapeIdx: shapePerm[i],
					orbR:     loOrb + r.Float64()*(6.8-loOrb), // 6.0..6.8 px => 3.71..4.20 px/frame
					phase0:   ph,
					dir:      dir,
					tilt:     (r.Float64()*2 - 1) * 0.20,
					texAng:   0.34 + r.Float64()*0.88,
					texOffX:  32 + r.Float64()*192,
					texOffY:  32 + r.Float64()*192,
				}
				mv.buildOrthogonalMask()
				movers = append(movers, mv)
				placed = true
				break
			}
			if !placed {
				allPlaced = false
				break
			}
		}
		if allPlaced {
			return movers, true
		}
	}
	return nil, false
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

	tilt := (r.Float64()*2 - 1) * 0.14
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
					ux := dx*cosT + dy*sinT
					uy := -dx*sinT + dy*cosT
					if inside(ux, uy) {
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

func singleModePrompt(variant int) prompt.Text {
	switch variant % 3 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: "点移动中的图案",
			prompt.ZhTW: "點移動中的圖案",
			prompt.En:   "Tap the moving shape",
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: "点击游动的图标",
			prompt.ZhTW: "點擊游動的圖標",
			prompt.En:   "Click the gliding icon",
		}
	default:
		return prompt.Text{
			prompt.ZhCN: "点击移动的图标",
			prompt.ZhTW: "點擊移動的圖標",
			prompt.En:   "Click the moving icon",
		}
	}
}

func semanticModePrompt(variant int) prompt.Text {
	switch variant % 3 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: "点动起来的此图",
			prompt.ZhTW: "點動起來的此圖",
			prompt.En:   "Tap this moving shape",
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: "找出动态的此图",
			prompt.ZhTW: "找出動態的此圖",
			prompt.En:   "Find this animated icon",
		}
	default:
		return prompt.Text{
			prompt.ZhCN: "点击浮现的此图",
			prompt.ZhTW: "點擊浮現的此圖",
			prompt.En:   "Click this emerging icon",
		}
	}
}

// Generate creates a 10-frame 192×1200 vertical RDK sprite sheet @ 18 FPS
// (< 80 KB, < 5 ms pure Go) with 1 target, randomly alternating between
// Sub-mode A (single mover) and Sub-mode B (3 multi-vector movers + PromptImage).
func Generate(r *rand.Rand, _ imagegen.Source) (click.Puzzle, error) {
	semanticMode := r.IntN(2) == 1
	moverCount := 1
	if semanticMode {
		moverCount = 3
	}

	bgOrbitRad := 2.6 + r.Float64()*0.4 // 2.6..3.0 px => gentle 1.61..1.85 px/frame drift
	minMoverOrb := max(6.0, bgOrbitRad*2.22)

	var movers []mover
	var ok bool
	for range 80 {
		movers, ok = placeMoversWithMinOrb(r, moverCount, minMoverOrb)
		if ok {
			break
		}
	}
	if !ok {
		return click.Puzzle{}, fmt.Errorf("motion: failed to place %d movers", moverCount)
	}

	pal := buildYCbCrPalette(r)
	bgTex := newSpeckleTex(r, pal)
	objTex := newSpeckleTex(r, pal)
	meanY, meanB, meanR := bgTex.meanY, bgTex.meanB, bgTex.meanR

	// Smoothly spatially-sheared background stream: local spatial scale stays
	// within ±3% of 1:1 while drift vector rotates across the canvas so no
	// global (dx, dy) motion compensation stabilizes the background.
	bgAng := 0.34 + r.Float64()*0.88
	// Align mover oblique texture angle to bgAng + k*(π/2) ± 0.04 so bilinear
	// resampling preserves identical 2D frequency/Laplacian power spectrum on
	// every static frame while keeping foreground/background speckles uncorrelated.
	for i := range movers {
		movers[i].texAng = bgAng + float64(1+(i%3))*(math.Pi*0.5) + (r.Float64()*2-1)*0.04
	}
	cosB, sinB := math.Cos(bgAng), math.Sin(bgAng)
	shearAng := r.Float64() * 2 * math.Pi
	cosS, sinS := math.Cos(shearAng), math.Sin(shearAng)
	bgBaseX, bgBaseY := 48+r.Float64()*160, 48+r.Float64()*160
	bgPhase0 := r.Float64() * 2 * math.Pi
	bgDir := 1.0
	if movers[0].dir > 0 {
		bgDir = -1.0
	}
	const shearFreq = 0.016
	ampPhase := bgPhase0 * 1.37

	sheet := sheetPool.Get().(*image.YCbCr)
	defer sheetPool.Put(sheet)
	dPsi16 := 16.0 * shearFreq * cosS
	cosDP16, sinDP16 := math.Cos(dPsi16), math.Sin(dPsi16)
	const bias = 16777216.0

	for f := range Frames {
		yBase := f * Height
		cBase := (f * Height) >> 1
		tPhi := bgPhase0 + bgDir*2*math.Pi*float64(f)/float64(Frames)

		for y := range Height {
			yRow := (yBase + y) * sheet.YStride
			cRow := (cBase + (y >> 1)) * sheet.CStride
			evenY := (y & 1) == 0
			fy := float64(y) + 0.5
			edgeY := (fy - float64(Height)*0.5) / (float64(Height) * 0.5)
			rowOrbit := min(3.0, bgOrbitRad+0.12*math.Sin(0.036*fy+ampPhase)+0.22*edgeY*edgeY)
			bx0 := bgBaseX - fy*sinB + 0.5*cosB
			by0 := bgBaseY + fy*cosB + 0.5*sinB
			psi := tPhi + shearFreq*(0.5*cosS+fy*sinS)
			sinP, cosP := math.Sincos(psi)
			dxBg, dyBg := rowOrbit*cosP, rowOrbit*sinP
			qx := int((bx0+dxBg)*256.0 + bias)
			qy := int((by0+dyBg)*256.0 + bias)

			for xBase := 0; xBase < Width; xBase += 16 {
				nxtdx := dxBg*cosDP16 - dyBg*sinDP16
				nxtdy := dyBg*cosDP16 + dxBg*sinDP16
				bx1 := bx0 + 16.0*cosB
				by1 := by0 + 16.0*sinB
				qx1 := int((bx1+nxtdx)*256.0 + bias)
				qy1 := int((by1+nxtdy)*256.0 + bias)
				stepX := (qx1 - qx) >> 4
				stepY := (qy1 - qy) >> 4
				for k := range 16 {
					x := xBase + k
					sheet.Y[yRow+x] = bgTex.sampleYFixed(qx, qy)
					if evenY && (k&1) == 0 {
						cb, cr := bgTex.sampleCbCrFixed(qx, qy)
						ci := cRow + (x >> 1)
						sheet.Cb[ci] = cb
						sheet.Cr[ci] = cr
					}
					qx += stepX
					qy += stepY
				}
				qx, qy = qx1, qy1
				bx0, by0 = bx1, by1
				dxBg, dyBg = nxtdx, nxtdy
			}
		}

		// Stamp rigid non-rotating foreground speckle silhouettes with orthogonal
		// variance-matched rim blending (zero internal shimmer, zero single-frame seam).
		for i := range movers {
			m := &movers[i]
			phi := m.phase0 + m.dir*2*math.Pi*float64(f)/float64(Frames)
			sinPhi, cosPhi := math.Sincos(phi)
			cx := m.x + m.orbR*cosPhi
			cy := m.y + m.orbR*sinPhi
			sinTA, cosTA := math.Sincos(m.texAng)
			stepXFixed := int(math.Round(cosTA * 256.0))
			stepYFixed := int(math.Round(sinTA * 256.0))

			const reach = 24
			x0, y0 := max(0, int(cx)-reach), max(0, int(cy)-reach)
			x1, y1 := min(Width, int(cx)+reach+1), min(Height, int(cy)+reach+1)

			for py := y0; py < y1; py++ {
				fy := float64(py) + 0.5 - cy
				hy := int(math.Round(fy*2.0)) + halfSpan
				if uint(hy) >= maskSide {
					continue
				}
				maskRow := hy * maskSide
				yRow := (yBase + py) * sheet.YStride
				cRow := (cBase + (py >> 1)) * sheet.CStride
				evenY := (py & 1) == 0

				fx0 := float64(x0) + 0.5 - cx
				qx := int((m.texOffX+fx0*cosTA-fy*sinTA)*256.0 + bias)
				qy := int((m.texOffY+fx0*sinTA+fy*cosTA)*256.0 + bias)

				for px := x0; px < x1; px++ {
					hx := int(math.Round((float64(px)+0.5-cx)*2.0)) + halfSpan
					if uint(hx) < maskSide {
						sw := int(m.sinW[maskRow+hx])
						if sw > 0 {
							oy := objTex.sampleYFixed(qx, qy)
							if sw == 256 {
								sheet.Y[yRow+px] = oy
							} else {
								cw := int(m.cosW[maskRow+hx])
								by := int(sheet.Y[yRow+px])
								sheet.Y[yRow+px] = clampByte(meanY + (((by-meanY)*cw + (int(oy)-meanY)*sw + 128) >> 8))
							}
							if evenY && (px&1) == 0 {
								ocb, ocr := objTex.sampleCbCrFixed(qx, qy)
								ci := cRow + (px >> 1)
								if sw == 256 {
									sheet.Cb[ci] = ocb
									sheet.Cr[ci] = ocr
								} else {
									cw := int(m.cosW[maskRow+hx])
									sheet.Cb[ci] = clampByte(meanB + (((int(sheet.Cb[ci])-meanB)*cw + (int(ocb)-meanB)*sw + 128) >> 8))
									sheet.Cr[ci] = clampByte(meanR + (((int(sheet.Cr[ci])-meanR)*cw + (int(ocr)-meanR)*sw + 128) >> 8))
								}
							}
						}
					}
					qx += stepXFixed
					qy += stepYFixed
				}
			}
		}

		for y := range Height {
			gRow := &borderLumaGain[y]
			if gRow[0] == 256 {
				continue
			}
			yRow := (yBase + y) * sheet.YStride
			for x := range Width {
				g := gRow[x]
				if g > 256 {
					sheet.Y[yRow+x] = clampByte(meanY + (((int(sheet.Y[yRow+x])-meanY)*g + 128) >> 8))
				}
			}
		}
		for cy := range Height / 2 {
			cRow := (cBase + cy) * sheet.CStride
			for cx := range Width / 2 {
				g := cornerChromaGain[cy][cx]
				if g > 256 {
					ci := cRow + cx
					sheet.Cb[ci] = clampByte(128 + (((int(sheet.Cb[ci])-128)*g + 128) >> 8))
					sheet.Cr[ci] = clampByte(128 + (((int(sheet.Cr[ci])-128)*g + 128) >> 8))
				}
			}
		}
	}

	var jb bytes.Buffer
	q := 70 + r.IntN(4)
	if err := jpeg.Encode(&jb, sheet, &jpeg.Options{Quality: q}); err != nil {
		return click.Puzzle{}, err
	}
	if jb.Len() >= 79*1024 {
		jb.Reset()
		if err := jpeg.Encode(&jb, sheet, &jpeg.Options{Quality: 67}); err != nil {
			return click.Puzzle{}, err
		}
	}

	var promptImg string
	var pt prompt.Text
	if semanticMode {
		var err error
		promptImg, err = renderPromptIcon(r, movers[0].shapeIdx)
		if err != nil {
			return click.Puzzle{}, err
		}
		pt = semanticModePrompt(r.IntN(3))
	} else {
		pt = singleModePrompt(r.IntN(3))
	}

	tg := movers[0]
	return click.Puzzle{
		Image:       imagegen.DataURL("image/jpeg", jb.Bytes()),
		Prompt:      pt[prompt.ZhCN],
		Prompts:     pt,
		PromptImage: promptImg,
		Width:       Width,
		Height:      Height,
		Frames:      Frames,
		FPS:         FPS,
		Targets:     []click.Target{{X: tg.x, Y: tg.y, R: hitRad}},
	}, nil
}
