// Package motion generates System-1 1-Tap Random-Dot Kinematogram (RDK) motion
// pop-out challenges ("motion").
//
// Each puzzle is a 10-frame periodic loop at 18 FPS encoded as a 192×1200
// vertical JPEG sprite sheet (single-frame stage 192×120, targets = 1).
// Foreground icons and background share identical 2×2 pebble-correlated
// speckle statistics (zero single-frame luminance, hue, or sharpness edge).
// Across frames, rigid non-rotating chunky silhouettes glide along closed
// orbits at 2.45–3.15 px/frame (the human V5/MT short-range motion sweet spot)
// over a smoothly spatially-sheared drifting speckle field:
//   - Sub-mode A (pure kinetic pop-out, no PromptImage): 1 camouflaged icon
//     pops out with razor-sharp kinetic boundaries ("点击移动的图标").
//   - Sub-mode B (multi-vector semantic pop-out, with PromptImage): 3–4
//     chunky icons glide along mutually distinct velocity vectors/phases over
//     the sheared background stream, defeating both frame-differencing and
//     global (dx, dy) motion-compensated temporal variance filters.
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

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width      = 192
	Height     = 120
	Frames     = 10
	FPS        = 18
	iconRad    = 18.0
	hitRad     = 16.5 // π·16.5² / (192·120) = 3.71% < 4.5% blind-guess area
	PromptSize = 52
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

var boltVerts = [][2]float64{
	{0.18, -0.96}, {-0.54, 0.08}, {-0.04, 0.08},
	{-0.24, 0.96}, {0.56, -0.10}, {0.06, -0.10},
}

// catalog contains 6 chunky, fat-limbed silhouettes with zero thin stems so
// rigid kinetic occlusion edges read crisply in V5/MT within ~200 ms.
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
			// Two upper circular lobes + broad V lower body.
			if math.Hypot(x-0.38, y+0.30) <= 0.46 {
				return true
			}
			return y >= -0.30 && y <= 0.86 && x <= 0.84*(0.86-y)/1.16
		},
	},
	{
		name: "moon",
		inside: func(ux, uy float64) bool {
			if ux*ux+uy*uy > 0.92*0.92 {
				return false
			}
			dx := ux - 0.40
			return dx*dx+uy*uy > 0.66*0.66
		},
	},
	{
		name: "bolt",
		inside: func(ux, uy float64) bool {
			return imagegen.InPolygon(ux, uy, boltVerts)
		},
	},
	{
		name: "cross",
		inside: func(ux, uy float64) bool {
			ax, ay := math.Abs(ux), math.Abs(uy)
			return (ax <= 0.34 && ay <= 0.92) || (ay <= 0.34 && ax <= 0.92)
		},
	},
	{
		name: "drop",
		inside: func(ux, uy float64) bool {
			// Plump raindrop: rounded lower bulb + broad upper apex.
			dy := uy - 0.24
			if ux*ux+dy*dy <= 0.64*0.64 {
				return true
			}
			if uy >= -0.92 && uy <= 0.24 {
				w := 0.64 * (uy + 0.92) / 1.16
				return math.Abs(ux) <= w
			}
			return false
		},
	},
}

type mover struct {
	x, y     float64
	shapeIdx int
	orbR     float64 // 4.05..5.05 px => step 2*R*sin(π/10) = 2.50..3.12 px/frame
	phase0   float64
	dir      float64 // +1 or -1 orbital handedness
	tilt     float64 // mild static shape tilt (±14°)
	texAng   float64 // fixed oblique texture angle matching background bilinear statistics
	texOffX  float64
	texOffY  float64
}

// speckleTex holds a tileable 256×256 RGB micro-speckle texture with 2×2 pebble
// correlation so JPEG 4:2:0 compression preserves crisp coherent speckles.
type speckleTex struct {
	w, h int
	pix  []uint8
}

func newSpeckleTex(r *rand.Rand, w, h int, palette [6][3]uint8) speckleTex {
	gw, gh := (w+1)/2, (h+1)/2
	s := r.Uint64() | 1
	next := func() uint64 {
		s ^= s << 13
		s ^= s >> 7
		s ^= s << 17
		return s
	}
	coarse := make([][3]uint8, gw*gh)
	for i := range coarse {
		coarse[i] = palette[int(next()%uint64(len(palette)))]
	}
	pix := make([]uint8, w*h*3)
	for y := range h {
		gy := y / 2
		gy2 := (gy + int(y&1)) % gh
		for x := range w {
			gx := x / 2
			gx2 := (gx + int(x&1)) % gw
			c0 := coarse[gy*gw+gx]
			c1 := coarse[gy2*gw+gx2]
			jit := int((next()>>24)&15) - 7
			idx := (y*w + x) * 3
			for c := range 3 {
				v := (int(c0[c])*3+int(c1[c]))/4 + jit
				pix[idx+c] = uint8(max(0, min(255, v)))
			}
		}
	}
	return speckleTex{w: w, h: h, pix: pix}
}

func (t speckleTex) sample(fx, fy float64) (uint8, uint8, uint8) {
	// Bias +65536 guarantees non-negative truncation without math.Floor call.
	qx := int(fx*256 + 16777216)
	qy := int(fy*256 + 16777216)
	x0, y0 := (qx>>8)&255, (qy>>8)&255
	x1, y1 := (x0+1)&255, (y0+1)&255
	tx, ty := qx&255, qy&255
	itx, ity := 256-tx, 256-ty
	w00, w10 := itx*ity, tx*ity
	w01, w11 := itx*ty, tx*ty
	i00, i10 := ((y0<<8)+x0)*3, ((y0<<8)+x1)*3
	i01, i11 := ((y1<<8)+x0)*3, ((y1<<8)+x1)*3
	cr := uint8((int(t.pix[i00])*w00 + int(t.pix[i10])*w10 + int(t.pix[i01])*w01 + int(t.pix[i11])*w11 + 32768) >> 16)
	cg := uint8((int(t.pix[i00+1])*w00 + int(t.pix[i10+1])*w10 + int(t.pix[i01+1])*w01 + int(t.pix[i11+1])*w11 + 32768) >> 16)
	cb := uint8((int(t.pix[i00+2])*w00 + int(t.pix[i10+2])*w10 + int(t.pix[i01+2])*w01 + int(t.pix[i11+2])*w11 + 32768) >> 16)
	return cr, cg, cb
}

func buildPalette(r *rand.Rand) [6][3]uint8 {
	baseHue := r.Float64() * 360
	specs := [6][3]float64{
		{baseHue, 0.22, 0.93},
		{baseHue + 35, 0.54, 0.80},
		{baseHue + 180, 0.46, 0.85},
		{baseHue + 15, 0.64, 0.32},
		{baseHue + 195, 0.58, 0.24},
		{baseHue + 95, 0.35, 0.56},
	}
	var out [6][3]uint8
	for i, s := range specs {
		c := imagegen.HSV(s[0], s[1], s[2])
		out[i] = [3]uint8{c.R, c.G, c.B}
	}
	return out
}

func placeMovers(r *rand.Rand, count int) ([]mover, bool) {
	shapePerm := r.Perm(len(catalog))
	phaseBase := r.Float64() * 2 * math.Pi
	const margin = 26.0

	movers := make([]mover, 0, count)
	for i := range count {
		placed := false
		for range 120 {
			cx := margin + r.Float64()*(Width-2*margin)
			cy := margin + r.Float64()*(Height-2*margin)
			ok := true
			for _, prev := range movers {
				if math.Hypot(cx-prev.x, cy-prev.y) < 46.0 {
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
			// Well-separated phases & handedness ensure mutually distinct velocity vectors.
			ph := phaseBase + 2*math.Pi*float64(i)/float64(max(1, count)) + (r.Float64()*2-1)*0.22
			movers = append(movers, mover{
				x:        cx,
				y:        cy,
				shapeIdx: shapePerm[i],
				orbR:     4.05 + r.Float64()*1.00, // 2.50..3.12 px/frame
				phase0:   ph,
				dir:      dir,
				tilt:     (r.Float64()*2 - 1) * 0.22,
				texAng:   0.34 + r.Float64()*0.88,
				texOffX:  32 + r.Float64()*192,
				texOffY:  32 + r.Float64()*192,
			})
			placed = true
			break
		}
		if !placed {
			return nil, false
		}
	}
	return movers, true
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

	tilt := (r.Float64()*2 - 1) * 0.14
	cosT, sinT := math.Cos(tilt), math.Sin(tilt)
	const half = float64(PromptSize) / 2
	const rad = 18.5
	inside := catalog[shapeIdx].inside

	// 2×2 supersampled anti-aliased silhouette.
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
	if err := png.Encode(&buf, img); err != nil {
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
// with 1 target, randomly alternating between Sub-mode A (single mover) and
// Sub-mode B (3–4 multi-vector movers + PromptImage).
func Generate(r *rand.Rand, _ imagegen.Source) (click.Puzzle, error) {
	semanticMode := r.IntN(2) == 1
	moverCount := 1
	if semanticMode {
		moverCount = 3 + r.IntN(2) // 3 or 4 distinct moving icons
	}

	var movers []mover
	var ok bool
	for range 40 {
		movers, ok = placeMovers(r, moverCount)
		if ok {
			break
		}
	}
	if !ok {
		return click.Puzzle{}, fmt.Errorf("motion: failed to place %d movers", moverCount)
	}

	pal := buildPalette(r)
	bgTex := newSpeckleTex(r, 256, 256, pal)
	objTex := newSpeckleTex(r, 256, 256, pal)

	// Smoothly spatially-sheared background stream: local spatial frequency stays
	// within ±9% of 1:1 (preserving identical single-frame speckle statistics),
	// while drift direction varies continuously across the canvas so no single
	// global (dx, dy) motion compensation stabilizes the background.
	bgAng := 0.34 + r.Float64()*0.88
	cosB, sinB := math.Cos(bgAng), math.Sin(bgAng)
	shearAng := r.Float64() * 2 * math.Pi
	cosS, sinS := math.Cos(shearAng), math.Sin(shearAng)
	bgBaseX, bgBaseY := 48+r.Float64()*160, 48+r.Float64()*160
	bgPhase0 := r.Float64() * 2 * math.Pi
	bgDir := 1.0
	if movers[0].dir > 0 {
		bgDir = -1.0 // counter-orbit against target 0 for crisp relative shear
	}
	const bgOrbitRad = 4.25 // ~2.63 px/frame background drift
	const shearFreq = 0.022

	sheet := image.NewRGBA(image.Rect(0, 0, Width, Height*Frames))
	dPsi := shearFreq * cosS
	cosDP, sinDP := math.Cos(dPsi), math.Sin(dPsi)
	for f := range Frames {
		yBase := f * Height
		tPhi := bgPhase0 + bgDir*2*math.Pi*float64(f)/float64(Frames)
		for y := range Height {
			rowOff := sheet.PixOffset(0, yBase+y)
			fy := float64(y) + 0.5
			bx0 := bgBaseX - fy*sinB + 0.5*cosB
			by0 := bgBaseY + fy*cosB + 0.5*sinB
			psi := tPhi + shearFreq*(0.5*cosS+fy*sinS)
			sinP, cosP := math.Sincos(psi)
			dxBg, dyBg := bgOrbitRad*cosP, bgOrbitRad*sinP
			for x := range Width {
				cr, cg, cb := bgTex.sample(bx0+dxBg, by0+dyBg)
				di := rowOff + x*4
				sheet.Pix[di] = cr
				sheet.Pix[di+1] = cg
				sheet.Pix[di+2] = cb
				sheet.Pix[di+3] = 255
				bx0 += cosB
				by0 += sinB
				dxBg, dyBg = dxBg*cosDP-dyBg*sinDP, dyBg*cosDP+dxBg*sinDP
			}
		}

		// Stamp rigid non-rotating foreground speckle silhouettes (zero internal shimmer).
		for _, m := range movers {
			phi := m.phase0 + m.dir*2*math.Pi*float64(f)/float64(Frames)
			cx := m.x + m.orbR*math.Cos(phi)
			cy := m.y + m.orbR*math.Sin(phi)
			cosT, sinT := math.Cos(m.tilt), math.Sin(m.tilt)
			cosTA, sinTA := math.Cos(m.texAng), math.Sin(m.texAng)
			inside := catalog[m.shapeIdx].inside

			x0, y0 := max(0, int(cx-iconRad-2)), max(0, int(cy-iconRad-2))
			x1, y1 := min(Width, int(cx+iconRad+3)), min(Height, int(cy+iconRad+3))
			for py := y0; py < y1; py++ {
				fy := float64(py) + 0.5 - cy
				for px := x0; px < x1; px++ {
					fx := float64(px) + 0.5 - cx
					ux := (fx*cosT + fy*sinT) / iconRad
					uy := (-fx*sinT + fy*cosT) / iconRad
					if !inside(ux, uy) {
						continue
					}
					// Rigidly attached oblique texture coordinates match background bilinear spectrum.
					tx := m.texOffX + fx*cosTA - fy*sinTA
					ty := m.texOffY + fx*sinTA + fy*cosTA
					cr, cg, cb := objTex.sample(tx, ty)
					di := sheet.PixOffset(px, yBase+py)
					sheet.Pix[di], sheet.Pix[di+1], sheet.Pix[di+2], sheet.Pix[di+3] = cr, cg, cb, 255
				}
			}
		}
	}

	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, sheet, &jpeg.Options{Quality: 80 + r.IntN(6)}); err != nil {
		return click.Puzzle{}, err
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
