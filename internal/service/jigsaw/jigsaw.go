// Package jigsaw generates "swap the two misplaced tiles" puzzles. A
// procedural picture is cut into 2×4 tiles and two of them are swapped; the
// bands running across the picture break at the swapped tiles. The user drags
// one onto the other. Answers are the tile pair plus the drag path, checked
// like the slider's (docs/challenge-catalog.md §3.1).
package jigsaw

import (
	"image"
	"image/color"
	"math"
	"math/rand/v2"

	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/slider"
)

const (
	Width  = 320
	Height = 200
	Rows   = 2
	Cols   = 4
	TileW  = Width / Cols
	TileH  = Height / Rows
	// MaxPoints matches the slider's cap on submitted path samples.
	MaxPoints = 400
)

// Puzzle is one generated challenge; A and B are the answer and must never
// reach the browser except sealed inside the signed challenge.
type Puzzle struct {
	Image string // data URL, JPEG, with tiles A and B swapped
	A, B  int
}

// picture returns the background. A procedural one gets long bands and arcs
// across the whole image, so every tile border cuts through several of them;
// a photo is left as it is, since its own content runs across the borders.
func picture(r *rand.Rand, src imagegen.Source) (*image.RGBA, bool) {
	img, photo := src.Background(r, Width, Height)
	if photo {
		return img, true
	}
	white := color.RGBA{255, 255, 255, 255}
	for y := 0; y < Height; y++ {
		for x := 0; x < Width; x++ {
			imagegen.Blend(img, x, y, white, 0.2)
		}
	}
	for n := 5 + r.IntN(3); n > 0; n-- {
		ang := r.Float64() * math.Pi
		cx, cy := r.Float64()*Width, r.Float64()*Height
		nx, ny := -math.Sin(ang), math.Cos(ang)
		w := 10 + r.Float64()*10
		c := imagegen.RandomColor(r)
		imagegen.FillShape(img, 0, 0, Width, Height, c, 0.88, func(x, y float64) bool {
			return math.Abs((x-cx)*nx+(y-cy)*ny) <= w/2
		})
	}
	for n := 2 + r.IntN(2); n > 0; n-- {
		cx, cy := r.Float64()*Width, r.Float64()*Height
		rad := 44 + r.Float64()*72
		w := 8 + r.Float64()*7
		c := imagegen.RandomColor(r)
		imagegen.FillShape(img, 0, 0, Width, Height, c, 0.84, func(x, y float64) bool {
			return math.Abs(math.Hypot(x-cx, y-cy)-rad) <= w/2
		})
	}
	return img, false
}

func swapTiles(img *image.RGBA, a, b int) {
	ax, ay := (a%Cols)*TileW, (a/Cols)*TileH
	bx, by := (b%Cols)*TileW, (b/Cols)*TileH
	for y := 0; y < TileH; y++ {
		for x := 0; x < TileW; x++ {
			i, j := img.PixOffset(ax+x, ay+y), img.PixOffset(bx+x, by+y)
			for k := 0; k < 4; k++ {
				img.Pix[i+k], img.Pix[j+k] = img.Pix[j+k], img.Pix[i+k]
			}
		}
	}
}

// FrameWidth is each tile's 3 px beveled frame; adjacent tiles therefore have
// a 6 px physical kerf excised between their interiors.
const FrameWidth = 3

// hardenTiles excises a 3 px beveled frame around every tile (creating a 6 px
// physical kerf across every internal tile seam), applies an independent 2D
// nonlinear luminance and warm/cool chroma ramp across each tile's interior,
// and softens the 2 px inner margin next to the frame. This breaks L1 and
// gradient seam-correlation solvers while keeping macro shapes collinear.
func hardenTiles(r *rand.Rand, img *image.RGBA) {
	clamp := func(v float64) uint8 { return uint8(math.Max(0, math.Min(255, math.Round(v)))) }
	for ty := range Rows {
		for tx := range Cols {
			ox, oy := tx*TileW, ty*TileH
			var gain, offset, chroma [3]float64
			baseGain := 0.93 + r.Float64()*0.14
			baseOff := r.Float64()*16 - 8
			for c := range gain {
				gain[c] = math.Max(0.93, math.Min(1.07, baseGain+(r.Float64()*2-1)*0.02))
				offset[c] = math.Max(-8.0, math.Min(8.0, baseOff+(r.Float64()*2-1)*1.5))
			}
			// Mild warm/cool opposite-sign chroma slope across the tile.
			tilt := (r.Float64()*2 - 1) * 12.0
			chroma[0], chroma[1], chroma[2] = tilt, (r.Float64()*2-1)*6.0, -tilt
			sx := (r.Float64()*2 - 1) * 0.16
			sy := (r.Float64()*2 - 1) * 0.16
			quad := (r.Float64()*2 - 1) * 0.08
			rimBias := (r.Float64()*2 - 1) * 24.0
			phi := r.Float64() * 2 * math.Pi
			cosP, sinP := math.Cos(phi), math.Sin(phi)

			for y := range TileH {
				v := (float64(y)+0.5)/float64(TileH)*2 - 1
				for x := range TileW {
					u := (float64(x)+0.5)/float64(TileW)*2 - 1
					ramp := 1.0 + sx*u + sy*v + quad*(u*u-v*v)
					edgeProx := math.Max(math.Abs(u), math.Abs(v))
					rim := 0.0
					if edgeProx > 0.68 {
						t := (edgeProx - 0.68) / 0.32
						rim = rimBias * t * t
					}
					axis := u*cosP + v*sinP
					i := img.PixOffset(ox+x, oy+y)
					for c := range 3 {
						val := float64(img.Pix[i+c])*gain[c]*ramp + offset[c] + chroma[c]*axis + rim
						img.Pix[i+c] = clamp(val)
					}
				}
			}
		}
	}

	snap := make([]uint8, len(img.Pix))
	copy(snap, img.Pix)
	for ty := range Rows {
		for tx := range Cols {
			ox, oy := tx*TileW, ty*TileH
			mean := imagegen.MeanLuma(img, image.Rect(ox+FrameWidth, oy+FrameWidth, ox+TileW-FrameWidth, oy+TileH-FrameWidth))
			bevelPhi := r.Float64() * 2 * math.Pi
			cosB, sinB := math.Cos(bevelPhi), math.Sin(bevelPhi)
			bevelAmp := 34.0 + r.Float64()*16.0
			for y := range TileH {
				fy := float64(y) + 0.5 - float64(TileH)*0.5
				for x := range TileW {
					d := min(min(x, TileW-1-x), min(y, TileH-1-y))
					i := img.PixOffset(ox+x, oy+y)
					if d < FrameWidth {
						// Excised 3 px physical bevel mullion (6 px total kerf across seams).
						// Top/left bevel highlight vs bottom/right bevel shadow.
						base := 148.0
						if x < FrameWidth || y < FrameWidth {
							base = 186.0 - float64(d)*10.0
						}
						if x >= TileW-FrameWidth || y >= TileH-FrameWidth {
							base = 108.0 + float64(d)*10.0
						}
						jit := float64(r.IntN(7) - 3)
						img.Pix[i] = clamp(base - 2 + jit)
						img.Pix[i+1] = clamp(base + jit)
						img.Pix[i+2] = clamp(base + 4 + jit)
						img.Pix[i+3] = 255
						continue
					}
					if d >= FrameWidth+3 {
						continue
					}
					// Soften 3 px inner bevel cushion adjacent to the physical frame
					// while keeping the central 68×88 tile interior crisp and natural.
					var sum [3]int
					n := 0
					for ky := max(FrameWidth, y-3); ky <= min(TileH-FrameWidth-1, y+3); ky++ {
						for kx := max(FrameWidth, x-3); kx <= min(TileW-FrameWidth-1, x+3); kx++ {
							j := img.PixOffset(ox+kx, oy+ky)
							sum[0] += int(snap[j])
							sum[1] += int(snap[j+1])
							sum[2] += int(snap[j+2])
							n++
						}
					}
					if n == 0 {
						continue
					}
					fx := float64(x) + 0.5 - float64(TileW)*0.5
					dir := (fx*cosB + fy*sinB) / math.Max(1.0, math.Hypot(fx, fy))
					t := float64(FrameWidth+3-d) / 3.0 // 1.0, 0.67, 0.33
					mix := 0.75 * t
					sheen := 0.30 * t
					shade := bevelAmp * t * dir
					jit := 2 + int(4*t)
					for c := range 3 {
						avg := float64(sum[c]) / float64(n)
						val := float64(snap[i+c])*(1-mix) + avg*mix
						val = val*(1-sheen) + mean*sheen + shade + float64(r.IntN(2*jit+1)-jit)
						img.Pix[i+c] = clamp(val)
					}
				}
			}
		}
	}
}

// Generate builds a puzzle from r. Production callers seed r from crypto/rand.
func Generate(r *rand.Rand, src imagegen.Source) (Puzzle, error) {
	img, _ := picture(r, src)
	a, b, ok := pickDistinctTilePair(r, img)
	if !ok {
		drawCrossImageRibbon(r, img)
		a, b, ok = pickDistinctTilePair(r, img)
		if !ok {
			a, b = pair(r)
		}
	}
	swapTiles(img, a, b)
	hardenTiles(r, img)
	url, err := imagegen.JPEG(r, img)
	if err != nil {
		return Puzzle{}, err
	}
	return Puzzle{Image: url, A: min(a, b), B: max(a, b)}, nil
}

// TileAt returns the tile under image point (x, y), or -1 outside.
func TileAt(x, y float64) int {
	if x < 0 || y < 0 || x >= Width || y >= Height {
		return -1
	}
	return int(y)/TileH*Cols + int(x)/TileW
}

// Rejection reasons, logged server-side only.
const (
	ReasonPair         = "PAIR"
	ReasonPoints       = "TOO_FEW_POINTS"
	ReasonDuration     = "DURATION"
	ReasonTimeOrder    = "TIME_ORDER"
	ReasonEnds         = "ENDS"
	ReasonTeleport     = "TELEPORT"
	ReasonEqualSteps   = "EQUAL_INTERVALS"
	ReasonConstant     = "CONSTANT_VELOCITY"
	ReasonStraightLine = "STRAIGHT_LINE"
)

// Check validates the swapped pair and the drag that made it: path points
// are [ms since grab, x, y] in image coordinates. input is the pointer type.
func Check(a, b int, swap []int, path [][3]float64, input string) string {
	if len(swap) != 2 || swap[0] == swap[1] || min(swap[0], swap[1]) != a || max(swap[0], swap[1]) != b {
		return ReasonPair
	}
	if len(path) < 6 || len(path) > MaxPoints {
		return ReasonPoints
	}
	first, last := path[0], path[len(path)-1]
	if d := last[0] - first[0]; d < 160 || d > 30_000 {
		return ReasonDuration
	}
	from, to := TileAt(first[1], first[2]), TileAt(last[1], last[2])
	if !((from == swap[0] && to == swap[1]) || (from == swap[1] && to == swap[0])) {
		return ReasonEnds
	}
	total := 0.0
	var dts, speeds []float64
	for i := 1; i < len(path); i++ {
		if path[i][0] < path[i-1][0] {
			return ReasonTimeOrder
		}
		total += math.Hypot(path[i][1]-path[i-1][1], path[i][2]-path[i-1][2])
	}
	maxStep := max(total*0.5, 45.0)
	for i := 1; i < len(path); i++ {
		step := math.Hypot(path[i][1]-path[i-1][1], path[i][2]-path[i-1][2])
		dt := path[i][0] - path[i-1][0]
		if total > 30 && step > maxStep {
			return ReasonTeleport
		}
		dts = append(dts, dt)
		if dt > 0 && step > 0 {
			speeds = append(speeds, step/dt)
		}
	}
	if len(dts) >= 8 && spread(dts) < 0.05 {
		return ReasonEqualSteps
	}
	if len(speeds) >= 8 && cv(speeds) < 0.08 {
		return ReasonConstant
	}
	if input == "mouse" && deviation(path) < 0.5 && math.Hypot(last[1]-first[1], last[2]-first[2]) > 60 {
		return ReasonStraightLine
	}
	return ""
}

// Smooth reports whether a jigsaw drag follows a synthetic easing curve rather
// than a human hand; like slider.Smooth, it adds soft risk after Check passes.
func Smooth(path [][3]float64) bool {
	pts := make([]slider.Point, len(path))
	for i, p := range path {
		pts[i] = slider.Point{T: p[0], X: p[1], Y: p[2]}
	}
	return slider.Smooth(pts)
}

func spread(v []float64) float64 {
	mean := 0.0
	for _, x := range v {
		mean += x
	}
	mean /= float64(len(v))
	worst := 0.0
	for _, x := range v {
		worst = math.Max(worst, math.Abs(x-mean))
	}
	return worst
}

func cv(v []float64) float64 {
	mean, sq := 0.0, 0.0
	for _, x := range v {
		mean += x
	}
	mean /= float64(len(v))
	for _, x := range v {
		sq += (x - mean) * (x - mean)
	}
	if mean == 0 {
		return 0
	}
	return math.Sqrt(sq/float64(len(v))) / mean
}

// deviation is the largest distance of any point from the straight line
// between the first and last points.
func deviation(path [][3]float64) float64 {
	x0, y0, x1, y1 := path[0][1], path[0][2], path[len(path)-1][1], path[len(path)-1][2]
	l := math.Hypot(x1-x0, y1-y0)
	if l == 0 {
		return 0
	}
	worst := 0.0
	for _, p := range path {
		worst = math.Max(worst, math.Abs((x1-x0)*(y0-p[2])-(x0-p[1])*(y1-y0))/l)
	}
	return worst
}

func pair(r *rand.Rand) (a, b int) {
	a = r.IntN(Rows * Cols)
	b = r.IntN(Rows*Cols - 1)
	if b >= a {
		b++
	}
	return a, b
}

// minMacroTileDiff is the minimum 4×4 macro-downsampled mean RGB difference
// between the two swapped tiles so flat sky/water tiles are never swapped.
const minMacroTileDiff = 28.0

func macroTileDiff4x4(img *image.RGBA, a, b int) float64 {
	ax, ay := (a%Cols)*TileW, (a/Cols)*TileH
	bx, by := (b%Cols)*TileW, (b/Cols)*TileH
	const grid = 4
	cw, ch := TileW/grid, TileH/grid
	var totalDiff float64
	for gy := range grid {
		for gx := range grid {
			var sumA, sumB [3]float64
			for y := range ch {
				for x := range cw {
					ia := img.PixOffset(ax+gx*cw+x, ay+gy*ch+y)
					ib := img.PixOffset(bx+gx*cw+x, by+gy*ch+y)
					for c := range 3 {
						sumA[c] += float64(img.Pix[ia+c])
						sumB[c] += float64(img.Pix[ib+c])
					}
				}
			}
			inv := 1.0 / float64(cw*ch)
			for c := range 3 {
				totalDiff += math.Abs(sumA[c]*inv - sumB[c]*inv)
			}
		}
	}
	return totalDiff / float64(grid*grid)
}

func pickDistinctTilePair(r *rand.Rand, img *image.RGBA) (int, int, bool) {
	var pairs [][2]int
	for i := range Rows * Cols {
		for j := i + 1; j < Rows*Cols; j++ {
			pairs = append(pairs, [2]int{i, j})
		}
	}
	r.Shuffle(len(pairs), func(i, j int) { pairs[i], pairs[j] = pairs[j], pairs[i] })
	bestA, bestB := pairs[0][0], pairs[0][1]
	bestDiff := -1.0
	for _, pr := range pairs {
		d := macroTileDiff4x4(img, pr[0], pr[1])
		if d >= minMacroTileDiff {
			return pr[0], pr[1], true
		}
		if d > bestDiff {
			bestDiff = d
			bestA, bestB = pr[0], pr[1]
		}
	}
	return bestA, bestB, false
}

// drawCrossImageRibbon overlays a soft, unmistakable cross-canvas two-tone
// geometric ribbon across flat custom/photo backgrounds before cutting tiles,
// guaranteeing crisp macro alignment cues when no natural pair meets >= 28 diff.
func drawCrossImageRibbon(r *rand.Rand, img *image.RGBA) {
	palettes := [3][2][3]float64{
		{{226, 68, 74}, {244, 194, 68}},
		{{42, 118, 226}, {92, 224, 196}},
		{{142, 64, 212}, {234, 212, 72}},
	}
	pal := palettes[r.IntN(len(palettes))]
	c1, c2 := pal[0], pal[1]
	ang := (22 + r.Float64()*14) * math.Pi / 180
	if r.IntN(2) == 0 {
		ang = -ang
	}
	nx, ny := -math.Sin(ang), math.Cos(ang)
	cx := float64(Width)*0.5 + (r.Float64()*2-1)*18
	cy := float64(Height)*0.5 + (r.Float64()*2-1)*14
	const hw = 24.0
	for y := range Height {
		fy := float64(y) + 0.5 - cy
		for x := range Width {
			fx := float64(x) + 0.5 - cx
			across := fx*nx + fy*ny
			dist := math.Abs(across) - hw
			if dist > 1.5 {
				continue
			}
			cov := math.Max(0, math.Min(1, 0.5-dist))
			split := math.Max(0, math.Min(1, 0.5+across/1.4))
			seam := math.Max(0, 1-math.Abs(across)/1.0)
			alpha := 0.84 * cov
			off := img.PixOffset(x, y)
			for c := range 3 {
				col := math.Min(255, (1-split)*c1[c]+split*c2[c]+22*seam)
				v := (1-alpha)*float64(img.Pix[off+c]) + alpha*col
				img.Pix[off+c] = uint8(math.Max(0, math.Min(255, math.Round(v))))
			}
		}
	}
}
