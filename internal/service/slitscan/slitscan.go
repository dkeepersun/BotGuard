// Package slitscan generates System-1 1-Tap anorthoscopic slit-viewing
// challenges ("slit_scan").
//
// Each puzzle is a 12-frame periodic loop at 20 FPS encoded as a 256×1920
// vertical JPEG sprite sheet (single-frame stage 256×160, targets = 1).
// A unified full-canvas tilted (±18°) Venetian-blind grille (2 px clear slit +
// 6 px opaque textured slat, period P = 8 px, 75% occlusion, zero discrete
// candidate window boxes) steps backward ~1.33 px/frame (-2P per 12-frame loop
// for seamless wrap) while carrying same-palette camouflage paint flecks on
// the opaque slats. Behind the blind, 3–4 bold high-saturation icons
// (diameter ~46 px, spanning 6 slits simultaneously with zero aspect
// distortion) oscillate smoothly at distinct phases and harmonics with
// amplitude ~18 px (> 2P), smearing any 12-frame mean/max/min temporal
// projection into ~82 px featureless colour bands while human spatiotemporal
// anorthoscopic integration fuses the target shape effortlessly.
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

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width      = 256
	Height     = 160
	Frames     = 12
	FPS        = 20
	PromptSize = 52
	slitPeriod = 8.0
	slitClear  = 2.0
	iconRad    = 23.0 // ~46 px diameter, spans ~6 slits simultaneously
	hitRad     = 21.5 // π·21.5² / (256·160) = 3.55% blind-guess area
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
		{-0.82, 0.68}, {-0.92, -0.44}, {-0.40, 0.12},
		{0.00, -0.68}, {0.40, 0.12}, {0.92, -0.44}, {0.82, 0.68},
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
			// Plump fish body facing left + bold tail fin on right.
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
			// Dome + flared skirt + clapper bulb.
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
	col      [3]uint8
	rimCol   [3]uint8
	amp      float64
	oscCos   float64
	oscSin   float64
	phase    float64
	harmonic int
	mask     [maskDim * maskDim]uint8 // 0=empty, 1=dark rim, 2=vivid fill
}

func buildBackIcons(r *rand.Rand, count int, slitAngle float64) ([]backIcon, [][3]uint8, bool) {
	shapePerm := r.Perm(len(catalog))
	baseHue := r.Float64() * 360
	palette := make([][3]uint8, count)
	for i := range count {
		h := math.Mod(baseHue+float64(i)*(360.0/float64(count))+(r.Float64()*2-1)*18, 360)
		c := imagegen.HSV(h, 0.86, 0.92)
		palette[i] = [3]uint8{c.R, c.G, c.B}
	}

	const marginX = 42.0
	const marginY = 38.0
	icons := make([]backIcon, 0, count)
	for i := range count {
		placed := false
		for range 150 {
			cx := marginX + r.Float64()*(Width-2*marginX)
			cy := marginY + r.Float64()*(Height-2*marginY)
			ok := true
			for _, prev := range icons {
				if math.Hypot(cx-prev.x, cy-prev.y) < 68.0 {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			// Oscillate predominantly across the slits (±32° around slit normal)
			// so every icon sweeps across >2 full slit periods.
			oscAng := slitAngle + (r.Float64()*2-1)*0.55
			tilt := (r.Float64()*2 - 1) * 0.18
			cosT, sinT := math.Cos(tilt), math.Sin(tilt)
			inside := catalog[shapePerm[i]].inside

			ic := backIcon{
				x:        cx,
				y:        cy,
				shapeIdx: shapePerm[i],
				col:      palette[i],
				rimCol:   [3]uint8{palette[i][0] / 3, palette[i][1] / 3, palette[i][2] / 3},
				amp:      20.0 + r.Float64()*2.5,
				oscCos:   math.Cos(oscAng),
				oscSin:   math.Sin(oscAng),
				phase:    (0.35+0.30*r.Float64())*math.Pi + float64(i)*math.Pi*0.55,
				harmonic: 1 + (i % 2),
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
	return icons, palette, true
}

func renderPromptIcon(r *rand.Rand, shapeIdx int) (string, error) {
	img := image.NewRGBA(image.Rect(0, 0, PromptSize, PromptSize))
	bg := color.RGBA{248, 250, 252, 255}
	fg := color.RGBA{30, 41, 59, 255} // neutral dark charcoal defeats colour-lookup shortcuts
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

// buildSlatTile generates a full-width 256×256 opaque slat texture carrying
// realistic slat bevels plus spatially clustered same-palette camouflage paint
// flecks so single-frame chroma/colour-centroid probes land on slat fleck
// clusters rather than the 75%-occluded icons behind the 2 px slits.
func buildSlatTile(r *rand.Rand, palette [][3]uint8) []uint8 {
	tile := make([]uint8, 256*256*3)
	baseTone := uint8(58 + r.IntN(16))
	s := r.Uint64() | 1
	next := func() uint64 {
		s ^= s << 13
		s ^= s >> 7
		s ^= s << 17
		return s
	}
	for v := range 256 {
		grainV := int((next()>>20)&7) - 3
		for u := range 256 {
			m := u & 7
			bevel := 0
			if m == 2 || m == 7 {
				bevel = -14
			} else if m == 4 || m == 5 {
				bevel = 8
			}
			jit := int((next()>>24)&7) - 3
			val := uint8(max(24, min(115, int(baseTone)+bevel+grainV+jit)))
			off := (v*256 + u) * 3
			tile[off], tile[off+1], tile[off+2] = val, val+2, val+5
		}
	}

	stampFleck := func(cu, cv int, col [3]uint8, hw, hh int) {
		for dv := -hh; dv <= hh; dv++ {
			vv := (cv + dv + 256) & 255
			for du := -hw; du <= hw; du++ {
				uu := (cu + du + 256) & 255
				if (uu & 7) < 2 {
					continue
				}
				jit := int((next()>>22)&15) - 7
				off := (vv*256 + uu) * 3
				tile[off] = uint8(max(0, min(255, int(col[0])+jit)))
				tile[off+1] = uint8(max(0, min(255, int(col[1])+jit)))
				tile[off+2] = uint8(max(0, min(255, int(col[2])+jit)))
			}
		}
	}

	// Ambient scattered flecks + 8 dense confetti patches across the 256×256 slats.
	for range 450 {
		stampFleck(r.IntN(256), r.IntN(256), palette[r.IntN(len(palette))], 1+r.IntN(2), 2+r.IntN(3))
	}
	for range 8 {
		cx, cy := 24+r.IntN(208), 20+r.IntN(216)
		col := palette[r.IntN(len(palette))]
		for range 135 {
			ox := cx + r.IntN(23) - 11
			oy := cy + r.IntN(23) - 11
			stampFleck(ox, oy, col, 2, 3)
		}
	}
	return tile
}

// Generate creates a 12-frame 256×1920 vertical slit-scan sprite sheet @ 20 FPS.
func Generate(r *rand.Rand, _ imagegen.Source) (click.Puzzle, error) {
	tiltSign := 1.0
	if r.IntN(2) == 0 {
		tiltSign = -1.0
	}
	slitDeg := tiltSign * (17.0 + r.Float64()*2.0) // ±18°
	slitAng := slitDeg * math.Pi / 180.0
	cosA, sinA := math.Cos(slitAng), math.Sin(slitAng)

	iconCount := 3 + r.IntN(2) // 3 or 4 icons
	var icons []backIcon
	var palette [][3]uint8
	var ok bool
	for range 30 {
		icons, palette, ok = buildBackIcons(r, iconCount, slitAng)
		if ok {
			break
		}
	}
	if !ok {
		return click.Puzzle{}, fmt.Errorf("slitscan: failed to place %d icons", iconCount)
	}

	slatTile := buildSlatTile(r, palette)
	uPhase0 := 64.0 + r.Float64()*32.0
	vPhase0 := 64.0 + r.Float64()*64.0

	sheet := image.NewRGBA(image.Rect(0, 0, Width, Height*Frames))
	const halfMask = maskDim / 2

	for f := range Frames {
		yBase := f * Height
		// Reverse grille shift: -1 px per frame.
		slatShift := -float64(f)

		// Precompute icon screen centers for frame f.
		var icX, icY [4]int
		for i := range icons {
			disp := icons[i].amp * math.Sin(2*math.Pi*float64(icons[i].harmonic*f)/float64(Frames)+icons[i].phase)
			icX[i] = int(math.Round(icons[i].x + disp*icons[i].oscCos))
			icY[i] = int(math.Round(icons[i].y + disp*icons[i].oscSin))
		}

		// 1. Render backplane wall + oscillating vivid icons into frame f, then
		//    apply the unified full-canvas tilted Venetian-blind grille in one pass.
		for y := range Height {
			rowOff := sheet.PixOffset(0, yBase+y)
			fy := float64(y) + 0.5
			u := uPhase0 + 0.5*cosA + fy*sinA - slatShift
			v := vPhase0 - 0.5*sinA + fy*cosA
			backTone := uint8(238 - (y*12)/Height)
			for x := range Width {
				di := rowOff + x*4
				iu := int(u * 256)
				// Period 8 px = 2048 in 24.8 fixed-point; clear slit is [0, 512).
				mFixed := iu & 2047
				if mFixed < 512 {
					// Clear 2 px slit: reveal bright backplane + any icon behind this pixel.
					cr, cg, cb := backTone, backTone+2, backTone+5
					for i := range icons {
						mx := x - icX[i] + halfMask
						my := y - icY[i] + halfMask
						if uint(mx) < maskDim && uint(my) < maskDim {
							code := icons[i].mask[my*maskDim+mx]
							if code == 2 {
								cr, cg, cb = icons[i].col[0], icons[i].col[1], icons[i].col[2]
								break
							} else if code == 1 {
								cr, cg, cb = icons[i].rimCol[0], icons[i].rimCol[1], icons[i].rimCol[2]
								break
							}
						}
					}
					sheet.Pix[di], sheet.Pix[di+1], sheet.Pix[di+2], sheet.Pix[di+3] = cr, cg, cb, 255
				} else {
					// Opaque 6 px textured slat with non-periodic same-palette camouflage flecks.
					tu := (iu >> 8) & 255
					tv := int(v) & 255
					toff := (tv*256 + tu) * 3
					sheet.Pix[di], sheet.Pix[di+1], sheet.Pix[di+2], sheet.Pix[di+3] = slatTile[toff], slatTile[toff+1], slatTile[toff+2], 255
				}
				u += cosA
				v -= sinA
			}
		}
	}

	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, sheet, &jpeg.Options{Quality: 82 + r.IntN(5)}); err != nil {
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
