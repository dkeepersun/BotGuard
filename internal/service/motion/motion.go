// Package motion generates multi-target Random-Dot Kinematogram (RDK) motion
// challenges ("motion").
//
// Six foreground shapes share the exact same multi-tone micro-speckle texture
// statistics as the background, leaving zero luminosity, hue, or edge boundary
// in any single static screenshot frame. Across an 8-frame periodic loop at
// 15 FPS (encoded as a 240×1200 vertical JPEG sprite sheet), each shape moves
// according to one of 5 coherent motion classes (clockwise spin, counter-
// clockwise spin, breathing scale pulse, vertical bounce, horizontal sway).
// Human visual area V5/MT segments coherent motion within ~200 ms, whereas
// single-frame screenshot GUI Agents see uniform speckle noise.
package motion

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"strings"

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

const (
	Width  = 240
	Height = 150
	Frames = 8
	FPS    = 15
	objRad = 19.0
)

type motionClass struct {
	id   int
	name prompt.Text
}

var classes = []motionClass{
	{0, prompt.Text{prompt.ZhCN: "顺时针旋转", prompt.ZhTW: "順時針旋轉", prompt.En: "spinning clockwise"}},
	{1, prompt.Text{prompt.ZhCN: "逆时针旋转", prompt.ZhTW: "逆時針旋轉", prompt.En: "spinning counter-clockwise"}},
	{2, prompt.Text{prompt.ZhCN: "放大缩小呼吸", prompt.ZhTW: "放大縮小呼吸", prompt.En: "pulsing larger and smaller"}},
	{3, prompt.Text{prompt.ZhCN: "上下往复移动", prompt.ZhTW: "上下往復移動", prompt.En: "moving up and down"}},
	{4, prompt.Text{prompt.ZhCN: "左右往复移动", prompt.ZhTW: "左右往復移動", prompt.En: "moving left and right"}},
}

type mover struct {
	x, y     float64
	classIdx int
	phase0   int // frame offset 0..7
	texOffX  float64
	texOffY  float64
	shapeAng float64
}

// insideShape defines a bold 1-fold asymmetric rounded droplet/pointer disc
// inside radius 1.0 so 8-frame ±45° rotation steps never suffer wagon-wheel
// symmetry aliasing.
func insideShape(ux, uy float64) bool {
	// Main rounded body + single prominent directional lobe at +x.
	if ux*ux+uy*uy <= 0.72*0.72 {
		return true
	}
	dx := ux - 0.42
	if dx*dx+uy*uy <= 0.46*0.46 {
		return true
	}
	// Smooth tangent bridge between main disc and lobe.
	if ux >= 0 && ux <= 0.48 && math.Abs(uy) <= 0.70-0.46*ux {
		return true
	}
	return false
}

// speckleTex holds a tileable W×H RGB micro-speckle texture with 2×2 pebble
// correlation so JPEG compression preserves crisp coherent motion speckles.
type speckleTex struct {
	w, h int
	pix  []uint8 // 3 bytes per pixel (R, G, B)
}

func newSpeckleTex(r *rand.Rand, w, h int, palette [6][3]uint8) speckleTex {
	// Generate on a half-resolution grid with jittered 2×2 blocks + fine grain
	// so every speckle spans ~2 px (survives JPEG 4:2:0 subsampling cleanly).
	gw, gh := (w+1)/2, (h+1)/2
	coarse := make([][3]uint8, gw*gh)
	for i := range coarse {
		coarse[i] = palette[r.IntN(len(palette))]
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
			// 75/25 blend + zero-mean micro jitter keeps exact marginal statistics.
			jit := r.IntN(19) - 9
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
	// Fast 256×256 power-of-two fixed-point (24.8) bilinear sampler.
	qx := int(math.Floor(fx * 256))
	qy := int(math.Floor(fy * 256))
	x0, y0 := (qx>>8)&255, (qy>>8)&255
	x1, y1 := (x0+1)&255, (y0+1)&255
	tx, ty := qx&255, qy&255
	itx, ity := 256-tx, 256-ty
	w00, w10 := itx*ity, tx*ity
	w01, w11 := itx*ty, tx*ty
	i00, i10 := ((y0<<8)+x0)*3, ((y0<<8)+x1)*3
	i01, i11 := ((y1<<8)+x0)*3, ((y1<<8)+x1)*3
	r := uint8((int(t.pix[i00])*w00 + int(t.pix[i10])*w10 + int(t.pix[i01])*w01 + int(t.pix[i11])*w11 + 32768) >> 16)
	g := uint8((int(t.pix[i00+1])*w00 + int(t.pix[i10+1])*w10 + int(t.pix[i01+1])*w01 + int(t.pix[i11+1])*w11 + 32768) >> 16)
	b := uint8((int(t.pix[i00+2])*w00 + int(t.pix[i10+2])*w10 + int(t.pix[i01+2])*w01 + int(t.pix[i11+2])*w11 + 32768) >> 16)
	return r, g, b
}

func buildPalette(r *rand.Rand) [6][3]uint8 {
	baseHue := r.Float64() * 360
	// High-contrast light & dark speckle tones around complementary hues:
	// crisp for human motion perception, uniform stationary distribution.
	specs := [6][3]float64{
		{baseHue, 0.22, 0.92},
		{baseHue + 35, 0.55, 0.78},
		{baseHue + 180, 0.48, 0.84},
		{baseHue + 15, 0.65, 0.34},
		{baseHue + 195, 0.60, 0.26},
		{baseHue + 95, 0.35, 0.56},
	}
	var out [6][3]uint8
	for i, s := range specs {
		c := imagegen.HSV(s[0], s[1], s[2])
		out[i] = [3]uint8{c.R, c.G, c.B}
	}
	return out
}

func placeMovers(r *rand.Rand) ([]mover, [2]int, bool) {
	// 6 movers on a jittered 3×2 layout for fast, guaranteed clear spacing.
	cols, rows := 3, 2
	cw, ch := float64(Width)/float64(cols), float64(Height)/float64(rows)
	cells := r.Perm(cols * rows)
	permClasses := r.Perm(len(classes))
	t0Class, t1Class := permClasses[0], permClasses[1]
	otherClasses := permClasses[2:] // 3 remaining classes shared across 4 distractors

	movers := make([]mover, 6)
	for i := range 6 {
		cell := cells[i]
		col, row := cell%cols, cell/cols
		cx := cw*(float64(col)+0.5) + (r.Float64()*2-1)*8
		cy := ch*(float64(row)+0.5) + (r.Float64()*2-1)*7
		cx = math.Max(29, math.Min(Width-29, cx))
		cy = math.Max(29, math.Min(Height-29, cy))

		cls := otherClasses[i%len(otherClasses)]
		if i == 0 {
			cls = t0Class
		} else if i == 1 {
			cls = t1Class
		}
		movers[i] = mover{
			x:        cx,
			y:        cy,
			classIdx: cls,
			phase0:   r.IntN(Frames),
			texOffX:  r.Float64() * 256,
			texOffY:  r.Float64() * 256,
			shapeAng: r.Float64() * 2 * math.Pi,
		}
	}
	for i := range movers {
		for j := i + 1; j < len(movers); j++ {
			if math.Hypot(movers[i].x-movers[j].x, movers[i].y-movers[j].y) < 2*objRad+14 {
				return nil, [2]int{}, false
			}
		}
	}
	return movers, [2]int{0, 1}, true
}

func motionPrompt(variant int, c0, c1 motionClass) prompt.Text {
	n0, n1 := c0.name, c1.name
	switch variant % 4 {
	case 1:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("观察动态画面，先点击正在【%s】的图形，再点击正在【%s】的图形", n0[prompt.ZhCN], n1[prompt.ZhCN]),
			prompt.ZhTW: fmt.Sprintf("觀察動態畫面，先點擊正在【%s】的圖形，再點擊正在【%s】的圖形", n0[prompt.ZhTW], n1[prompt.ZhTW]),
			prompt.En:   fmt.Sprintf("Watch the animation: first click the region %s, then click the region %s", n0[prompt.En], n1[prompt.En]),
		}
	case 2:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("请按顺序点选运动目标：1) %s的区域；2) %s的区域", n0[prompt.ZhCN], n1[prompt.ZhCN]),
			prompt.ZhTW: fmt.Sprintf("請按順序點選運動目標：1) %s的區域；2) %s的區域", n0[prompt.ZhTW], n1[prompt.ZhTW]),
			prompt.En:   fmt.Sprintf("Select the moving shapes in sequence: (1) %s, (2) %s", n0[prompt.En], n1[prompt.En]),
		}
	case 3:
		return prompt.Text{
			prompt.ZhCN: fmt.Sprintf("按先后顺序找出动态图形：%s → %s", n0[prompt.ZhCN], n1[prompt.ZhCN]),
			prompt.ZhTW: fmt.Sprintf("按先後順序找出動態圖形：%s → %s", n0[prompt.ZhTW], n1[prompt.ZhTW]),
			prompt.En:   fmt.Sprintf("Find the animated shapes one by one: %s -> %s", n0[prompt.En], n1[prompt.En]),
		}
	default:
		cn := []string{"①" + n0[prompt.ZhCN] + "的图形", "②" + n1[prompt.ZhCN] + "的图形"}
		tw := []string{"①" + n0[prompt.ZhTW] + "的圖形", "②" + n1[prompt.ZhTW] + "的圖形"}
		en := []string{"① the shape " + n0[prompt.En], "② the shape " + n1[prompt.En]}
		return prompt.Text{
			prompt.ZhCN: "依次点击动态目标：" + strings.Join(cn, "，"),
			prompt.ZhTW: "依次點擊動態目標：" + strings.Join(tw, "，"),
			prompt.En:   "Click the moving targets in order: " + strings.Join(en, "; "),
		}
	}
}

// Generate creates an 8-frame 240×1200 vertical RDK sprite sheet and returns
// a click.Puzzle with Frames=8, FPS=15.
func Generate(r *rand.Rand, _ imagegen.Source) (click.Puzzle, error) {
	var movers []mover
	var tIdx [2]int
	var ok bool
	for range 40 {
		movers, tIdx, ok = placeMovers(r)
		if ok {
			break
		}
	}
	if !ok {
		return click.Puzzle{}, fmt.Errorf("motion: failed to place movers")
	}

	pal := buildPalette(r)
	bgTex := newSpeckleTex(r, 256, 256, pal)
	objTex := newSpeckleTex(r, 256, 256, pal)
	// Rotate background at a non-axis-aligned oblique angle and drift it in a
	// smooth circular orbit across the 8 frames: background and objects pass
	// through identical bilinear filtering (zero single-frame sharpness/variance
	// boundary) while naive frame-differencing sees motion across the whole frame.
	bgAng := 0.36 + r.Float64()*0.84
	cosB, sinB := math.Cos(bgAng), math.Sin(bgAng)
	bgBaseX, bgBaseY := 64+r.Float64()*128, 64+r.Float64()*128
	bgPhase := r.Float64() * 2 * math.Pi
	const bgOrbitRad = 3.4

	sheet := image.NewRGBA(image.Rect(0, 0, Width, Height*Frames))
	for f := range Frames {
		yBase := f * Height
		bgPhi := bgPhase + 2*math.Pi*float64(f)/float64(Frames)
		ox := bgBaseX + bgOrbitRad*math.Cos(bgPhi)
		oy := bgBaseY + bgOrbitRad*math.Sin(bgPhi)
		for y := range Height {
			rowOff := sheet.PixOffset(0, yBase+y)
			fy := float64(y) + 0.5
			bx := ox - fy*sinB + 0.5*cosB
			by := oy + fy*cosB + 0.5*sinB
			for x := range Width {
				cr, cg, cb := bgTex.sample(bx, by)
				di := rowOff + x*4
				sheet.Pix[di] = cr
				sheet.Pix[di+1] = cg
				sheet.Pix[di+2] = cb
				sheet.Pix[di+3] = 255
				bx += cosB
				by += sinB
			}
		}

		// Stamp each camouflaged moving object using objTex transformed rigidly with the object.
		for _, m := range movers {
			step := (f + m.phase0) % Frames
			phi := 2 * math.Pi * float64(step) / float64(Frames)
			cx, cy := m.x, m.y
			ang := m.shapeAng
			scale := 1.0
			switch m.classIdx {
			case 0: // clockwise in screen space (+y down)
				ang += phi
			case 1: // counter-clockwise
				ang -= phi
			case 2: // breathing scale pulse
				scale = 1.0 + 0.21*math.Sin(phi)
			case 3: // vertical bounce
				cy += 7.5 * math.Sin(phi)
			case 4: // horizontal sway
				cx += 7.5 * math.Sin(phi)
			}

			rad := objRad * scale
			cosA, sinA := math.Cos(ang), math.Sin(ang)
			x0, y0 := max(0, int(cx-rad-2)), max(0, int(cy-rad-2))
			x1, y1 := min(Width, int(cx+rad+3)), min(Height, int(cy+rad+3))
			for py := y0; py < y1; py++ {
				for px := x0; px < x1; px++ {
					dx, dy := float64(px)+0.5-cx, float64(py)+0.5-cy
					// Inverse rotate & inverse scale into object-local unit coordinates.
					lx := (dx*cosA + dy*sinA) / rad
					ly := (-dx*sinA + dy*cosA) / rad
					if !insideShape(lx, ly) {
						continue
					}
					// Sample objTex rigidly attached to object-local coordinates at objRad scale.
					tx := m.texOffX + lx*objRad
					ty := m.texOffY + ly*objRad
					cr, cg, cb := objTex.sample(tx, ty)
					di := sheet.PixOffset(px, yBase+py)
					sheet.Pix[di], sheet.Pix[di+1], sheet.Pix[di+2], sheet.Pix[di+3] = cr, cg, cb, 255
				}
			}
		}
	}

	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, sheet, &jpeg.Options{Quality: 78 + r.IntN(8)}); err != nil {
		return click.Puzzle{}, err
	}
	m0, m1 := movers[tIdx[0]], movers[tIdx[1]]
	targets := []click.Target{
		{X: m0.x, Y: m0.y, R: objRad + 3},
		{X: m1.x, Y: m1.y, R: objRad + 3},
	}
	t := motionPrompt(r.IntN(4), classes[m0.classIdx], classes[m1.classIdx])
	return click.Puzzle{
		Image:   imagegen.DataURL("image/jpeg", jb.Bytes()),
		Prompt:  t[prompt.ZhCN],
		Prompts: t,
		Width:   Width,
		Height:  Height,
		Frames:  Frames,
		FPS:     FPS,
		Targets: targets,
	}, nil
}
