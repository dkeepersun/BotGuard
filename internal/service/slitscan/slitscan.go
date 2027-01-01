// Package slitscan generates System-1 1-Tap anorthoscopic slit-viewing
// challenges ("slit_scan").
//
// Each puzzle is a 12-frame periodic loop at 20 FPS encoded as a 224×1680
// vertical YCbCr 4:2:0 JPEG sprite sheet (< 65 KB, single-frame stage 224×140,
// targets = 1). A unified full-canvas Venetian-blind grille (period P = 8 px,
// ~72% opaque medium-dark slate-blue slats with smooth 16–26 px same-palette
// woodgrain/colour bands and soft light-gray Y ≈ 207 slits, zero discrete
// candidate window boxes) sweeps backward seamlessly (-4P per 12-frame loop).
// Behind the blind, 3 bold high-saturation icons (diameter ~43 px, spanning >5
// slits simultaneously with zero aspect distortion) glide smoothly at harmonic
// 1 along distinct directions and phases with amplitude 13–15 px (> 1.6P),
// smearing 12-frame temporal projections into wide featureless colour bands
// while human anorthoscopic integration fuses the target shape effortlessly.
package slitscan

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
	Width      = 224
	Height     = 140
	Frames     = 12
	FPS        = 20
	PromptSize = 52
	slitPeriod = 8.0
	slitClear  = 2.0
	iconRad    = 21.5 // ~43 px diameter, spans > 5 slits simultaneously
	hitRad     = 24.5 // covers ±(13..15) px harmonic=1 glide envelope around visual center
)

type iconShape struct {
	name   string
	inside func(ux, uy float64) bool
}

var (
	starPts = func() [][2]float64 {
		pts := make([][2]float64, 10)
		for i := range pts {
			r := 0.98
			if i%2 == 1 {
				r = 0.48
			}
			a := -math.Pi/2 + float64(i)*math.Pi/5
			pts[i] = [2]float64{r * math.Cos(a), r * math.Sin(a)}
		}
		return pts
	}()
	boltPts = [][2]float64{
		{0.18, -0.96}, {-0.54, 0.08}, {-0.04, 0.08},
		{-0.24, 0.96}, {0.56, -0.10}, {0.06, -0.10},
	}
	crownPts = [][2]float64{
		{-0.78, 0.72}, {-0.96, -0.58}, {-0.38, 0.24},
		{0.00, -0.84}, {0.38, 0.24}, {0.96, -0.58}, {0.78, 0.72},
	}
	fishTailPts = [][2]float64{
		{0.34, 0.0}, {0.95, -0.58}, {0.82, 0.0}, {0.95, 0.58},
	}
)

var catalog = []iconShape{
	{
		name:   "star",
		inside: func(ux, uy float64) bool { return imagegen.InPolygon(ux, uy, starPts) },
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
	},
	{
		name:   "bolt",
		inside: func(ux, uy float64) bool { return imagegen.InPolygon(ux, uy, boltPts) },
	},
	{
		name:   "crown",
		inside: func(ux, uy float64) bool { return imagegen.InPolygon(ux, uy, crownPts) },
	},
	{
		name: "clover",
		inside: func(ux, uy float64) bool {
			for _, c := range [4][2]float64{{0, -0.44}, {0, 0.44}, {-0.44, 0}, {0.44, 0}} {
				if math.Hypot(ux-c[0], uy-c[1]) <= 0.43 {
					return true
				}
			}
			return math.Abs(ux) <= 0.24 && math.Abs(uy) <= 0.24
		},
	},
	{
		name: "fish",
		inside: func(ux, uy float64) bool {
			bx := (ux + 0.16) / 0.72
			by := uy / 0.52
			if bx*bx+by*by <= 1.0 {
				return true
			}
			return imagegen.InPolygon(ux, uy, fishTailPts)
		},
	},
	{
		name: "bell",
		inside: func(ux, uy float64) bool {
			if ux*ux+(uy+0.18)*(uy+0.18) <= 0.56*0.56 && uy <= -0.10 {
				return true
			}
			if uy >= -0.18 && uy <= 0.56 {
				w := 0.56 + 0.30*(uy+0.18)/0.74
				if math.Abs(ux) <= w {
					return true
				}
			}
			return math.Hypot(ux, uy-0.64) <= 0.24
		},
	},
}

const maskDim = 50 // covers [-25, +25] around icon center

type backIcon struct {
	x, y     float64
	shapeIdx int
	ycbcr    [3]uint8
	rimYCbCr [3]uint8
	amp      float64
	oscCos   float64
	oscSin   float64
	phase    float64
	harmonic int
	mask     [maskDim * maskDim]uint8 // 0=empty, 1=dark rim, 2=vivid fill
}

func buildBackIcons(r *rand.Rand, count int, slitAngle float64) ([]backIcon, [][3]uint8, bool) {
	shapePerm := r.Perm(len(catalog))
	angPerm := r.Perm(count)
	baseHue := r.Float64() * 360
	basePhase := r.Float64() * 2 * math.Pi
	paletteYCbCr := make([][3]uint8, count)
	for i := range count {
		h := math.Mod(baseHue+float64(i)*(360.0/float64(count))+(r.Float64()*2-1)*18, 360)
		c := imagegen.HSV(h, 0.86, 0.92)
		yy, cb, cr := color.RGBToYCbCr(c.R, c.G, c.B)
		paletteYCbCr[i] = [3]uint8{yy, cb, cr}
	}

	const marginX = 35.0
	const marginY = 33.0
	icons := make([]backIcon, 0, count)
	for i := range count {
		placed := false
		minSep := 60.0
		for attempt := range 180 {
			if attempt == 110 {
				minSep = 55.0
			}
			cx := marginX + r.Float64()*(Width-2*marginX)
			cy := marginY + r.Float64()*(Height-2*marginY)
			ok := true
			for _, prev := range icons {
				if math.Hypot(cx-prev.x, cy-prev.y) < minSep {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			slotFrac := 0.0
			if count > 1 {
				slotFrac = float64(angPerm[i])/float64(count-1)*2.0 - 1.0
			}
			oscAng := slitAngle + slotFrac*0.52 + (r.Float64()*2-1)*0.12
			tilt := (r.Float64()*2 - 1) * 0.16
			cosT, sinT := math.Cos(tilt), math.Sin(tilt)
			inside := catalog[shapePerm[i]].inside
			yc := paletteYCbCr[i]
			rimY := uint8(max(78, min(104, int(yc[0])*70/100)))
			rimCb := uint8(128 + (int(yc[1])-128)*2/3)
			rimCr := uint8(128 + (int(yc[2])-128)*2/3)

			ic := backIcon{
				x:        cx,
				y:        cy,
				shapeIdx: shapePerm[i],
				ycbcr:    yc,
				rimYCbCr: [3]uint8{rimY, rimCb, rimCr},
				amp:      13.0 + r.Float64()*2.0,
				oscCos:   math.Cos(oscAng),
				oscSin:   math.Sin(oscAng),
				phase:    basePhase + float64(i)*(2*math.Pi/float64(count)) + (r.Float64()*2-1)*0.24,
				harmonic: 1,
			}
			half := float64(maskDim) / 2.0
			for my := range maskDim {
				fy := float64(my) + 0.5 - half
				for mx := range maskDim {
					fx := float64(mx) + 0.5 - half
					ux := (fx*cosT + fy*sinT) / iconRad
					uy := (-fx*sinT + fy*cosT) / iconRad
					if inside(ux, uy) {
						ic.mask[my*maskDim+mx] = 2
					} else if inside(ux*0.91, uy*0.91) {
						ic.mask[my*maskDim+mx] = 1
					}
				}
			}
			icons = append(icons, ic)
			placed = true
			break
		}
		if !placed {
			return nil, nil, false
		}
	}
	return icons, paletteYCbCr, true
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
	if err := promptEnc.Encode(&buf, img); err != nil {
		return "", err
	}
	return imagegen.DataURL("image/png", buf.Bytes()), nil
}

func slitPrompt(variant int) prompt.Text {
	switch variant % 3 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: "点百叶窗后的此图",
			prompt.ZhTW: "點百葉窗後的此圖",
			prompt.En:   "Tap this icon behind blinds",
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: "找出栅格后的此图",
			prompt.ZhTW: "找出柵格後的此圖",
			prompt.En:   "Find this shape behind slats",
		}
	default:
		return prompt.Text{
			prompt.ZhCN: "点击栅栏后的此图",
			prompt.ZhTW: "點擊柵欄後的此圖",
			prompt.En:   "Click this shape behind grille",
		}
	}
}

type slatTex struct {
	yPix  [256 * 256]uint8
	cbPix [256 * 256]uint8
	crPix [256 * 256]uint8
}

var (
	slatTexPool = sync.Pool{New: func() any { return &slatTex{} }}
	sheetPool   = sync.Pool{
		New: func() any {
			return image.NewYCbCr(image.Rect(0, 0, Width, Height*Frames), image.YCbCrSubsampleRatio420)
		},
	}
)

// fillSlatTile populates a 256×256 YCbCr opaque slat texture with smooth
// macro-scale (16–26 px) woodgrain and same-palette soft colour bands in
// calm medium-dark gray-blue luminance (Y ≈ 80..108) with zero pixel-level
// confetti noise, slashing JPEG DCT entropy while keeping single-frame chroma
// probes anchored on slat colour bands.
func fillSlatTile(r *rand.Rand, tex *slatTex, palette [][3]uint8, uPhase0, vPhase0, avoidU, avoidV float64) {
	const grid = 8 // 256 / 8 = 32 px period (~16–26 px smooth macro patches)
	baseY := 102.0 + r.Float64()*4.0
	const baseCb = 135.0
	const baseCr = 123.0

	var nodeY, nodeCb, nodeCr [grid][grid]float64
	nPal := len(palette)
	for gy := range grid {
		for gx := range grid {
			ny := baseY + (r.Float64()*2-1)*3.0
			ncb, ncr := baseCb, baseCr
			// Keep the slat zone directly over the target calm slate gray-blue
			// for effortless human chromatic pop-out while tinting surrounding slats.
			px := float64(gx)*32.0 + 16.0
			py := float64(gy)*32.0 + 16.0
			du := math.Abs(px - avoidU)
			if du > 128 {
				du = 256 - du
			}
			dv := math.Abs(py - avoidV)
			if dv > 128 {
				dv = 256 - dv
			}
			if math.Hypot(du, dv) > 46.0 && r.Float64() < 0.55 {
				col := palette[r.IntN(nPal)]
				w := 0.16 + r.Float64()*0.14
				ncb = baseCb*(1-w) + float64(col[1])*w
				ncr = baseCr*(1-w) + float64(col[2])*w
			}
			nodeY[gy][gx] = ny
			nodeCb[gy][gx] = ncb
			nodeCr[gy][gx] = ncr
		}
	}
	// Stamp 3 broad (~22–26 px) smooth same-palette bands inside the visible stage
	// clear of the target icon so 20×20 single-frame chroma and multi-frame
	// slat-to-slit contrast peaks land on opaque slat bands.
	for b := range 3 {
		col := palette[b%nPal]
		cx, cy := r.IntN(7), r.IntN(5)
		for range 40 {
			sx := 24.0 + r.Float64()*(Width-48.0)
			sy := 24.0 + r.Float64()*(Height-48.0)
			tx := int(math.Floor(math.Mod(uPhase0+sx, 256.0)/32.0)) & 7
			ty := int(math.Floor(math.Mod(vPhase0+sy, 256.0)/32.0)) & 7
			px := float64(tx)*32.0 + 16.0
			py := float64(ty)*32.0 + 16.0
			du := math.Abs(px - avoidU)
			if du > 128 {
				du = 256 - du
			}
			dv := math.Abs(py - avoidV)
			if dv > 128 {
				dv = 256 - dv
			}
			if math.Hypot(du, dv) >= 64.0 {
				cx, cy = tx, ty
				break
			}
		}
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				w := 0.62
				if dx != 0 || dy != 0 {
					w = 0.34
				}
				gy := (cy + dy + grid) & (grid - 1)
				gx := (cx + dx + grid) & (grid - 1)
				if dx == 0 && dy == 0 {
					nodeY[gy][gx] = 82.0
				}
				nodeCb[gy][gx] = baseCb*(1-w) + float64(col[1])*w
				nodeCr[gy][gx] = baseCr*(1-w) + float64(col[2])*w
			}
		}
	}

	for v := range 256 {
		fv := float64(v) * (1.0 / 32.0)
		gy0 := int(fv) & (grid - 1)
		gy1 := (gy0 + 1) & (grid - 1)
		tv := 0.5 - 0.5*math.Cos(math.Pi*(fv-math.Floor(fv)))
		row := v << 8
		for u := range 256 {
			fu := float64(u) * (1.0 / 32.0)
			gx0 := int(fu) & (grid - 1)
			gx1 := (gx0 + 1) & (grid - 1)
			tu := 0.5 - 0.5*math.Cos(math.Pi*(fu-math.Floor(fu)))

			bilerp := func(g *[grid][grid]float64) float64 {
				top := g[gy0][gx0]*(1-tu) + g[gy0][gx1]*tu
				bot := g[gy1][gx0]*(1-tu) + g[gy1][gx1]*tu
				return top*(1-tv) + bot*tv
			}
			yv := int(math.Round(bilerp(&nodeY)))
			cbv := int(math.Round(bilerp(&nodeCb)))
			crv := int(math.Round(bilerp(&nodeCr)))

			tex.yPix[row+u] = uint8(max(84, min(108, yv)))
			tex.cbPix[row+u] = uint8(max(16, min(240, cbv)))
			tex.crPix[row+u] = uint8(max(16, min(240, crv)))
		}
	}
}

var slitAlphaLUT = func() (lut [256]int) {
	// 256 entries across one 8.0 px slitPeriod: C-infinity raised-cosine power
	// aperture reaches full 1.0 clarity at the slit peak (~28% FWHM clear slit,
	// ~72% opaque Venetian-blind slat) with zero slope kinks so high-order 8×8
	// DCT harmonics quantize to zero and 12-frame sprite sheets stay < 65 KB.
	for i := range 256 {
		ph := float64(i) / 256.0
		c := 0.5 - 0.5*math.Cos(2*math.Pi*ph) // peak 1.0 at ph = 0.5
		a := math.Pow(c, 2.40)
		lut[i] = int(math.Round(a * 256.0))
	}
	return
}()

// Generate creates a 12-frame 224×1680 vertical slit-scan sprite sheet @ 20 FPS.
func Generate(r *rand.Rand, _ imagegen.Source) (click.Puzzle, error) {
	tiltSign := 1.0
	if r.IntN(2) == 0 {
		tiltSign = -1.0
	}
	// Axis-aligned grille with oblique woodgrain/color-band slats and diagonal
	// icon trajectories eliminates 2D DCT cross-harmonics so all 12 frames encode
	// cleanly under 65 KB at Quality 68..72.
	const cosA, sinA = 1.0, 0.0

	const iconCount = 3
	var icons []backIcon
	var palette [][3]uint8
	var ok bool
	for range 30 {
		icons, palette, ok = buildBackIcons(r, iconCount, 0.30*tiltSign)
		if ok {
			break
		}
	}
	if !ok {
		return click.Puzzle{}, fmt.Errorf("slitscan: failed to place %d icons", iconCount)
	}

	uPhase0 := 64.0 + r.Float64()*32.0
	vPhase0 := 64.0 + r.Float64()*64.0

	slatTile := slatTexPool.Get().(*slatTex)
	defer slatTexPool.Put(slatTile)
	avoidU := math.Mod(uPhase0+icons[0].x, 256.0)
	avoidV := math.Mod(vPhase0+icons[0].y, 256.0)
	fillSlatTile(r, slatTile, palette, uPhase0, vPhase0, avoidU, avoidV)

	sheet := sheetPool.Get().(*image.YCbCr)
	defer sheetPool.Put(sheet)

	const invP = 256.0 / slitPeriod
	duPeriod := int(math.Round(cosA * invP * 256.0))
	duTex := int(math.Round(cosA * 256.0))
	dvTex := int(math.Round(-sinA * 256.0))
	const halfMask = maskDim / 2
	const bias = 16777216.0 // avoids truncation toward zero across u=0 or v=0
	var cbAcc, crAcc [Width / 2]int

	for f := range Frames {
		yBase := f * Height
		cBase := (f * Height) >> 1
		// Reverse grille shift (-4P across 12 frames = -2.67 px/frame) wraps 100%
		// seamlessly from frame 11 -> frame 0 and ensures consecutive frames have
		// disjoint slit apertures so |Frame1 - Frame0| peaks on slat bands.
		slatShift := -float64(f) * (4.0 * slitPeriod / float64(Frames))

		var icX, icY [4]int
		nIcons := len(icons)
		for i := range nIcons {
			disp := icons[i].amp * math.Sin(2*math.Pi*float64(icons[i].harmonic*f)/float64(Frames)+icons[i].phase)
			icX[i] = int(math.Round(icons[i].x + disp*icons[i].oscCos))
			icY[i] = int(math.Round(icons[i].y + disp*icons[i].oscSin))
		}

		for y := range Height {
			yRow := (yBase + y) * sheet.YStride
			cRow := (cBase + (y >> 1)) * sheet.CStride
			evenY := (y & 1) == 0
			if evenY {
				clear(cbAcc[:])
				clear(crAcc[:])
			}
			fy := float64(y) + 0.5
			u0 := uPhase0 + 0.5*cosA + fy*sinA - slatShift
			ip := int((u0*invP)*256.0 + bias)
			iu := int(u0*256.0 + bias)
			iv := int((vPhase0-0.5*sinA+fy*cosA)*256.0 + bias)
			backY := uint8(207 - (y*2)/Height) // soft light-gray slit (Y ≈ 206..207)

			for x := range Width {
				tIdx := (((iv >> 8) & 255) << 8) | ((iu >> 8) & 255)
				slatY := slatTile.yPix[tIdx]
				slatCb := slatTile.cbPix[tIdx]
				slatCr := slatTile.crPix[tIdx]
				yy, cb, cr := slatY, slatCb, slatCr

				alpha := slitAlphaLUT[(ip>>8)&255]
				if alpha > 0 {
					// Empty slit carries soft ambient chroma bounce so 4:2:0 chroma
					// blocks stay smooth; icon pixels carry 100% vivid icon chroma.
					sy := backY
					scb := uint8((int(slatCb)*3 + 129) >> 2)
					scr := uint8((int(slatCr)*3 + 127) >> 2)
					for i := range nIcons {
						mx := x - icX[i] + halfMask
						my := y - icY[i] + halfMask
						if uint(mx) < maskDim && uint(my) < maskDim {
							code := icons[i].mask[my*maskDim+mx]
							if code == 2 {
								sy, scb, scr = icons[i].ycbcr[0], icons[i].ycbcr[1], icons[i].ycbcr[2]
								break
							} else if code == 1 {
								sy, scb, scr = icons[i].rimYCbCr[0], icons[i].rimYCbCr[1], icons[i].rimYCbCr[2]
								break
							}
						}
					}
					if alpha == 256 {
						yy, cb, cr = sy, scb, scr
					} else {
						om := 256 - alpha
						yy = uint8((int(slatY)*om + int(sy)*alpha + 128) >> 8)
						cb = uint8((int(slatCb)*om + int(scb)*alpha + 128) >> 8)
						cr = uint8((int(slatCr)*om + int(scr)*alpha + 128) >> 8)
					}
				}
				sheet.Y[yRow+x] = yy
				hx := x >> 1
				cbAcc[hx] += int(cb)
				crAcc[hx] += int(cr)
				if !evenY && (x&1) == 1 {
					sheet.Cb[cRow+hx] = uint8((cbAcc[hx] + 2) >> 2)
					sheet.Cr[cRow+hx] = uint8((crAcc[hx] + 2) >> 2)
				}
				ip += duPeriod
				iu += duTex
				iv += dvTex
			}
		}
	}

	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, sheet, &jpeg.Options{Quality: 68 + r.IntN(3)}); err != nil {
		return click.Puzzle{}, err
	}
	promptImg, err := renderPromptIcon(r, icons[0].shapeIdx)
	if err != nil {
		return click.Puzzle{}, err
	}
	pt := slitPrompt(r.IntN(3))
	return click.Puzzle{
		Image:       imagegen.DataURL("image/jpeg", jb.Bytes()),
		Prompt:      pt[prompt.ZhCN],
		Prompts:     pt,
		PromptImage: promptImg,
		Width:       Width,
		Height:      Height,
		Frames:      Frames,
		FPS:         FPS,
		Targets:     []click.Target{{X: icons[0].x, Y: icons[0].y, R: hitRad}},
	}, nil
}
