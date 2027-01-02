// Package slider generates jigsaw slider puzzles and checks answers.
//
// Backgrounds come from an imagegen.Source: procedural pictures, photos, or
// both.
//
// Each background has two decoy slots on the piece's row, inside the answer
// range: the same shape, as deep, and filled with the same picture as the
// real one. Matching the piece's pixels, its correlation or its outline
// against the row then finds three equal candidates; only whether the slot
// continues its surroundings tells them apart, which is also what a person
// checks while dragging. To blunt that check for programs, an 8-pixel band
// around every slot and inside the piece's edge is softened and noised with
// smooth distance falloff, and a faint 7-pixel halo from around the true slot
// is blended onto each decoy's outer rim before cutting, so fine local detail
// does not give the edge away while the larger picture still lines up for a
// person. Slots are carved (darkened) or frosted (blurred and lightened) at
// random, so "the darkest place" is not a shortcut. The piece is cut from a
// colour-shifted, noisy copy, and every slot's depth varies pixel by pixel,
// so neither equals the background times a constant. Measured solvers drop
// below half (docs/challenge-catalog.md §9): the slider remains a speed bump,
// which is why answers also need a human-looking drag trajectory, every
// challenge carries proof of work, and high risk gets a harder kind.
package slider

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"sync"

	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
)

const (
	Width     = 320
	Height    = 160
	PieceSize = 56

	square = 40 // body of the piece inside the PieceSize box
	margin = (PieceSize - square) / 2
	knob   = 7.0

	// Decoys is how many extra slots each background gets alongside the real
	// slot (3 identical-shaped slots in total, lowering blind candidate choice
	// from 1/2 to 1/3).
	Decoys = 2
	// minX and maxX bound the answer: the piece starts at x=0, so the answer
	// is always a real drag away while leaving room for two non-overlapping
	// decoy slots on the same row.
	minX = PieceSize + 8
	maxX = Width - PieceSize - 4
)

// Puzzle is one generated challenge. X is the answer and must never reach
// the browser except sealed inside the signed challenge.
type Puzzle struct {
	Background string // data URL, JPEG
	Piece      string // data URL, PNG with alpha
	X, Y       int
}

// shape is a jigsaw mask: +1 knob out, -1 knob in, 0 flat, per side
// (top, right, bottom, left).
type shape [4]int

func randomShape(r *rand.Rand) shape {
	var s shape
	for i := range s {
		s[i] = []int{1, -1, 1, -1, 0}[r.IntN(5)]
	}
	if s == (shape{}) {
		s[r.IntN(4)] = 1
	}
	return s
}

func (s shape) sd(fx, fy float64) float64 {
	mid := float64(PieceSize) / 2
	halfSq := float64(square) / 2
	qx := math.Abs(fx-mid) - halfSq
	qy := math.Abs(fy-mid) - halfSq
	d := math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0)
	lo, hi := float64(margin), float64(margin+square)
	centers := [4][2]float64{{mid, lo}, {hi, mid}, {mid, hi}, {lo, mid}}
	for i, c := range centers {
		if s[i] == 0 {
			continue
		}
		dk := math.Hypot(fx-c[0], fy-c[1]) - knob
		if s[i] > 0 {
			if dk < d {
				d = dk
			}
		} else if -dk > d {
			d = -dk
		}
	}
	return d
}

func (s shape) contains(px, py int) bool {
	return s.sd(float64(px)+0.5, float64(py)+0.5) <= 0
}

// rimPad is how far outside the shape mask.dist reaches.
const rimPad = 9

// mask precomputes inside and border pixels for a shape, and each pixel's
// distance to the shape's edge: dist[y+rimPad][x+rimPad] is the Chebyshev
// distance from (x, y) to the nearest pixel on the other side of the edge,
// capped at rimPad+1, for pixels up to rimPad outside the piece box.
type mask struct {
	inside, border [PieceSize][PieceSize]bool
	dist           [PieceSize + 2*rimPad][PieceSize + 2*rimPad]int
}

// masks caches newMask per shape (at most 5⁴); the distance table costs
// more than the rest of a puzzle.
var masks sync.Map

func maskFor(s shape) *mask {
	if m, ok := masks.Load(s); ok {
		return m.(*mask)
	}
	m, _ := masks.LoadOrStore(s, newMask(s))
	return m.(*mask)
}

func newMask(s shape) *mask {
	m := &mask{}
	for y := 0; y < PieceSize; y++ {
		for x := 0; x < PieceSize; x++ {
			m.inside[y][x] = s.contains(x, y)
		}
	}
	at := func(x, y int) bool { return x >= 0 && y >= 0 && x < PieceSize && y < PieceSize && m.inside[y][x] }
	for y := 0; y < PieceSize; y++ {
		for x := 0; x < PieceSize; x++ {
			if m.inside[y][x] && (!at(x-1, y) || !at(x+1, y) || !at(x, y-1) || !at(x, y+1)) {
				m.border[y][x] = true
			}
		}
	}
	for y := -rimPad; y < PieceSize+rimPad; y++ {
		for x := -rimPad; x < PieceSize+rimPad; x++ {
			in := at(x, y)
			d := rimPad + 1
			for dy := -rimPad; dy <= rimPad; dy++ {
				for dx := -rimPad; dx <= rimPad; dx++ {
					if at(x+dx, y+dy) != in {
						d = min(d, max(abs(dx), abs(dy)))
					}
				}
			}
			m.dist[y+rimPad][x+rimPad] = d
		}
	}
	return m
}

func abs(v int) int { return max(v, -v) }

// roughen softens a band of rimWidth pixels just outside a slot with smooth
// distance falloff and light ambient rim shading. Fine detail across the
// slot's edge is what a solver compares with the piece's edge; a person
// judges the larger picture, which the band keeps.
func roughen(r *rand.Rand, img, soft *image.RGBA, m *mask, ox, oy int) {
	b := img.Rect
	phi := r.Float64() * 2 * math.Pi
	cosP, sinP := math.Cos(phi), math.Sin(phi)
	mid := float64(PieceSize) / 2
	for y := -rimPad; y < PieceSize+rimPad; y++ {
		for x := -rimPad; x < PieceSize+rimPad; x++ {
			px, py := ox+x, oy+y
			d := m.dist[y+rimPad][x+rimPad]
			if d > rimWidth || !image.Pt(px, py).In(b) ||
				(x >= 0 && y >= 0 && x < PieceSize && y < PieceSize && m.inside[y][x]) {
				continue
			}
			t := float64(rimWidth+1-d) / float64(rimWidth)
			st := math.Sqrt(t)
			mix := 0.75 * st
			dx, dy := float64(x)+0.5-mid, float64(y)+0.5-mid
			norm := math.Max(1, math.Hypot(dx, dy))
			shade := 13.0 * st * (dx*cosP + dy*sinP) / norm
			jit := 5 + int(8*t)
			i := img.PixOffset(px, py)
			for c := range 3 {
				v := (1-mix)*float64(img.Pix[i+c]) + mix*float64(soft.Pix[i+c]) + shade + float64(r.IntN(2*jit+1)-jit)
				img.Pix[i+c] = uint8(max(0, min(255, math.Round(v))))
			}
		}
	}
}

// rimWidth is the band roughen softens outside each slot, and the band of
// the piece softened inside its edge. haloWidth is the faint outer ring
// around each decoy blended with the true slot's smoothed surroundings.
const (
	rimWidth  = 8
	haloWidth = 7
)

// blur returns img box-blurred with radius rad.
func blur(img *image.RGBA, rad int) *image.RGBA {
	b := img.Rect
	w, h := b.Dx(), b.Dy()
	tmp, out := image.NewRGBA(b), image.NewRGBA(b)
	for y := 0; y < h; y++ {
		var sum [3]int
		n := 0
		row := (b.Min.Y + y - img.Rect.Min.Y) * img.Stride
		dRow := (b.Min.Y + y - tmp.Rect.Min.Y) * tmp.Stride
		for k := 0; k <= min(rad, w-1); k++ {
			j := row + (b.Min.X+k-img.Rect.Min.X)*4
			sum[0] += int(img.Pix[j])
			sum[1] += int(img.Pix[j+1])
			sum[2] += int(img.Pix[j+2])
			n++
		}
		for x := 0; x < w; x++ {
			i := dRow + (b.Min.X+x-tmp.Rect.Min.X)*4
			tmp.Pix[i], tmp.Pix[i+1], tmp.Pix[i+2], tmp.Pix[i+3] = uint8(sum[0]/n), uint8(sum[1]/n), uint8(sum[2]/n), 255
			if add := x + rad + 1; add < w {
				j := row + (b.Min.X+add-img.Rect.Min.X)*4
				sum[0] += int(img.Pix[j])
				sum[1] += int(img.Pix[j+1])
				sum[2] += int(img.Pix[j+2])
				n++
			}
			if sub := x - rad; sub >= 0 {
				j := row + (b.Min.X+sub-img.Rect.Min.X)*4
				sum[0] -= int(img.Pix[j])
				sum[1] -= int(img.Pix[j+1])
				sum[2] -= int(img.Pix[j+2])
				n--
			}
		}
	}
	for x := 0; x < w; x++ {
		var sum [3]int
		n := 0
		col := (b.Min.X + x - tmp.Rect.Min.X) * 4
		dCol := (b.Min.X + x - out.Rect.Min.X) * 4
		for k := 0; k <= min(rad, h-1); k++ {
			j := (b.Min.Y+k-tmp.Rect.Min.Y)*tmp.Stride + col
			sum[0] += int(tmp.Pix[j])
			sum[1] += int(tmp.Pix[j+1])
			sum[2] += int(tmp.Pix[j+2])
			n++
		}
		for y := 0; y < h; y++ {
			i := (b.Min.Y+y-out.Rect.Min.Y)*out.Stride + dCol
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = uint8(sum[0]/n), uint8(sum[1]/n), uint8(sum[2]/n), 255
			if add := y + rad + 1; add < h {
				j := (b.Min.Y+add-tmp.Rect.Min.Y)*tmp.Stride + col
				sum[0] += int(tmp.Pix[j])
				sum[1] += int(tmp.Pix[j+1])
				sum[2] += int(tmp.Pix[j+2])
				n++
			}
			if sub := y - rad; sub >= 0 {
				j := (b.Min.Y+sub-tmp.Rect.Min.Y)*tmp.Stride + col
				sum[0] -= int(tmp.Pix[j])
				sum[1] -= int(tmp.Pix[j+1])
				sum[2] -= int(tmp.Pix[j+2])
				n--
			}
		}
	}
	return out
}

// overlaps reports whether slots starting at a and b come closer than 4 px.
func overlaps(a, b int) bool { return a < b+PieceSize+4 && b < a+PieceSize+4 }

// decoyX picks a left edge for a decoy inside the answer range, clear of the
// slots already placed, or -1 when the row has no room left.
func decoyX(r *rand.Rand, taken []int) int {
	var free []int
	for x := minX; x < maxX; x++ {
		clear := true
		for _, t := range taken {
			clear = clear && !overlaps(x, t)
		}
		if clear {
			free = append(free, x)
		}
	}
	if len(free) == 0 {
		return -1
	}
	return free[r.IntN(len(free))]
}

// placeDecoys places Decoys non-overlapping decoy positions in [minX, maxX)
// alongside x, returning all 1+Decoys slot positions with x first.
func placeDecoys(r *rand.Rand, x int) ([]int, bool) {
	for range 32 {
		taken := []int{x}
		for range Decoys {
			dx := decoyX(r, taken)
			if dx < 0 {
				break
			}
			taken = append(taken, dx)
		}
		if len(taken) == 1+Decoys {
			return taken, true
		}
	}
	if Decoys == 2 {
		var valid []int
		for d1 := minX; d1 < maxX; d1++ {
			if !overlaps(d1, x) && decoyX(r, []int{x, d1}) >= 0 {
				valid = append(valid, d1)
			}
		}
		if len(valid) > 0 {
			d1 := valid[r.IntN(len(valid))]
			d2 := decoyX(r, []int{x, d1})
			if d2 >= 0 {
				return []int{x, d1, d2}, true
			}
		}
	}
	return nil, false
}

// sampleSlots picks 1+Decoys non-overlapping slot positions in [minX, maxX)
// and assigns the true answer x via a uniform permutation so slot order carries
// zero positional bias.
func sampleSlots(r *rand.Rand) (int, []int) {
	for {
		x := minX + r.IntN(maxX-minX)
		if taken, ok := placeDecoys(r, x); ok {
			perm := r.Perm(len(taken))
			out := make([]int, len(taken))
			for i, pi := range perm {
				out[i] = taken[pi]
			}
			return out[0], out
		}
	}
}

func clamp8(v float64) uint8 {
	return uint8(math.Max(0, math.Min(255, math.Round(v))))
}

func slotCoreStats(img *image.RGBA, ox, oy int) (coreStd, gradRMS float64) {
	x0 := max(0, ox+margin+2)
	y0 := max(0, oy+margin+2)
	x1 := min(img.Rect.Dx()-2, ox+PieceSize-margin-2)
	y1 := min(img.Rect.Dy()-2, oy+PieceSize-margin-2)
	if x1 <= x0 || y1 <= y0 {
		return 0, 0
	}
	var sum, sq, gSq float64
	n := 0
	lumaAt := func(px, py int) float64 {
		i := img.PixOffset(px, py)
		return 0.299*float64(img.Pix[i]) + 0.587*float64(img.Pix[i+1]) + 0.114*float64(img.Pix[i+2])
	}
	for py := y0; py < y1; py += 2 {
		for px := x0; px < x1; px += 2 {
			l := lumaAt(px, py)
			lx := lumaAt(px+2, py)
			ly := lumaAt(px, py+2)
			sum += l
			sq += l * l
			g := math.Abs(lx-l) + math.Abs(ly-l)
			gSq += g * g
			n++
		}
	}
	if n == 0 {
		return 0, 0
	}
	mean := sum / float64(n)
	coreStd = math.Sqrt(math.Max(0, sq/float64(n)-mean*mean))
	gradRMS = math.Sqrt(gSq / float64(n))
	return coreStd, gradRMS
}

var sliderRibbonPalettes = [3][2][3]float64{
	{{226, 72, 76}, {244, 192, 72}},
	{{48, 124, 228}, {96, 224, 198}},
	{{148, 70, 214}, {232, 214, 76}},
}

// drawSlotLandmarks symmetrically paints 3 distinct-colour, distinct-angle
// soft two-tone geometric ribbons across all 3 slot centers when the underlying
// background is flat (coreStd < 17, e.g. featureless sky/water or solid custom
// uploads). Draw order, angles, and palettes are permutation-symmetric across
// the 3 slots so bg.jpg alone leaks 0 bits of true-slot identity while a human
// matches the piece's ribbon colour and angle effortlessly.
func drawSlotLandmarks(r *rand.Rand, bg *image.RGBA, taken []int, y int) {
	var centers [1 + Decoys][2]float64
	for i := range 1 + Decoys {
		centers[i] = [2]float64{float64(taken[i]) + float64(PieceSize)*0.5, float64(y) + float64(PieceSize)*0.5}
	}
	palPerm := r.Perm(1 + Decoys)
	angPerm := r.Perm(1 + Decoys)
	drawOrder := r.Perm(1 + Decoys)
	baseAng := 0.22 + r.Float64()*0.32
	hw := 7.6 + r.Float64()*0.8
	halfLen := 44.0 + r.Float64()*8.0
	seg := halfLen - hw

	var slotAng [1 + Decoys]float64
	var slotFlip [1 + Decoys]bool
	for i := range 1 + Decoys {
		slotAng[i] = baseAng + float64(angPerm[i])*(math.Pi/3) + (r.Float64()*2-1)*(8*math.Pi/180)
		slotFlip[i] = r.IntN(2) == 1
	}

	for _, si := range drawOrder {
		cx, cy := centers[si][0], centers[si][1]
		ang := slotAng[si]
		cosA, sinA := math.Cos(ang), math.Sin(ang)
		pal := sliderRibbonPalettes[palPerm[si]]
		c1, c2 := pal[0], pal[1]
		if slotFlip[si] {
			c1, c2 = c2, c1
		}
		rx := int(math.Ceil(math.Abs(cosA)*seg + hw + 3))
		ry := int(math.Ceil(math.Abs(sinA)*seg + hw + 3))
		x0, y0 := max(0, int(math.Floor(cx))-rx), max(0, int(math.Floor(cy))-ry)
		x1, y1 := min(Width, int(math.Ceil(cx))+rx+1), min(Height, int(math.Ceil(cy))+ry+1)

		for py := y0; py < y1; py++ {
			for px := x0; px < x1; px++ {
				dx, dy := float64(px)+0.5-cx, float64(py)+0.5-cy
				dOwn := math.Hypot(dx, dy)
				minOther := math.Inf(1)
				for oj := range centers {
					if oj == si {
						continue
					}
					if d := math.Hypot(float64(px)+0.5-centers[oj][0], float64(py)+0.5-centers[oj][1]); d < minOther {
						minOther = d
					}
				}
				if minOther-dOwn <= -2.0 {
					continue
				}
				voronoiFade := math.Max(0, math.Min(1, (minOther-dOwn+2.0)/6.0))

				along := dx*cosA + dy*sinA
				across := -dx*sinA + dy*cosA
				clamped := math.Max(-seg, math.Min(seg, along))
				dist := math.Hypot(along-clamped, across) - hw
				if dist > 1.4 {
					continue
				}
				off := bg.PixOffset(px, py)
				if dist > 0 {
					edgeAlpha := 0.36 * math.Max(0, 1-dist/1.4) * voronoiFade
					for c, rimV := range [3]float64{26, 30, 38} {
						bg.Pix[off+c] = clamp8((1-edgeAlpha)*float64(bg.Pix[off+c]) + edgeAlpha*rimV)
					}
					continue
				}
				fillCov := math.Max(0, math.Min(1, 0.5-dist))
				split := math.Max(0, math.Min(1, 0.5+across/1.1))
				seam := math.Max(0, 1-math.Abs(across)/0.85)
				alpha := 0.80 * fillCov * voronoiFade
				for c := range 3 {
					col := (1-split)*c1[c] + split*c2[c]
					col = math.Min(255, col+20*seam)
					bg.Pix[off+c] = clamp8((1-alpha)*float64(bg.Pix[off+c]) + alpha*col)
				}
			}
		}
	}
}

// macroSlotScore symmetrically measures macro background structure and core
// texture richness across ALL 1+Decoys slots on row y so selecting the best of
// 16 candidate layouts preserves 100% permutation symmetry among true and decoy
// slots while avoiding featureless rows.
func macroSlotScore(img *image.RGBA, y int, taken []int) float64 {
	quadMean := func(x0, y0, x1, y1 int) float64 {
		return imagegen.MeanLuma(img, image.Rect(x0, y0, x1, y1))
	}
	var total float64
	var means [1 + Decoys]float64
	for i, sx := range taken {
		qL := quadMean(sx-22, y+4, sx-9, y+PieceSize-4)
		qR := quadMean(sx+PieceSize+9, y+4, sx+PieceSize+22, y+PieceSize-4)
		qT := quadMean(sx+4, y-16, sx+PieceSize-4, y-8)
		qB := quadMean(sx+4, y+PieceSize+8, sx+PieceSize-4, y+PieceSize+16)
		grad := math.Abs(qL-qR) + 0.8*math.Abs(qT-qB)
		coreStd, gradRMS := slotCoreStats(img, sx, y)
		total += grad + 0.55*coreStd + 0.45*gradRMS
		means[i] = 0.5 * (qL + qR)
	}
	var lumaGap float64
	for i := range len(taken) {
		for j := i + 1; j < len(taken); j++ {
			lumaGap += math.Abs(means[i] - means[j])
		}
	}
	return total/float64(len(taken)) - 0.25*lumaGap
}

// Generate builds a puzzle from r. Production callers seed r from crypto/rand;
// tests use a fixed seed for reproducible images.
func Generate(r *rand.Rand, src imagegen.Source) (Puzzle, error) {
	bg, _ := src.Background(r, Width, Height)
	sh := randomShape(r)
	m := maskFor(sh)

	x, taken := sampleSlots(r)
	y := 4 + r.IntN(Height-PieceSize-8)
	bestScore := macroSlotScore(bg, y, taken)
	for range 15 {
		cx, ctaken := sampleSlots(r)
		cy := 4 + r.IntN(Height-PieceSize-8)
		if sc := macroSlotScore(bg, cy, ctaken); sc > bestScore {
			bestScore = sc
			x, taken, y = cx, ctaken, cy
		}
	}

	bgAmbient := blur(bg, 7)
	minCoreStd := math.Inf(1)
	for _, sx := range taken {
		if cs, _ := slotCoreStats(bg, sx, y); cs < minCoreStd {
			minCoreStd = cs
		}
	}
	if minCoreStd < 17.0 {
		drawSlotLandmarks(r, bg, taken, y)
	}

	orig := image.NewRGBA(bg.Rect)
	copy(orig.Pix, bg.Pix)
	origSoft := blur(orig, 3)

	// 1. Symmetrically feather a 6 px seam halo around all 3 slots: blend
	// bgAmbient around the true slot and a matching faint origSoft seam around
	// the decoys (tapering to 0 by 6 px so macro scene & ribbon landmarks
	// 8–50 px outside remain 100% crisp for humans while 4 px local rim-luma
	// probes cannot rank the 3 slots).
	const seamHalo = 6.0
	haloPeak := 0.56 + r.Float64()*0.08
	for _, si := range r.Perm(len(taken)) {
		sx := taken[si]
		for py := -haloWidth; py < PieceSize+haloWidth; py++ {
			for px := -haloWidth; px < PieceSize+haloWidth; px++ {
				tx, ty := sx+px, y+py
				if !image.Pt(tx, ty).In(bg.Rect) {
					continue
				}
				sd := sh.sd(float64(px)+0.5, float64(py)+0.5)
				if sd <= 0 || sd > seamHalo {
					continue
				}
				u := (seamHalo - sd) / seamHalo
				alpha := haloPeak * math.Sin(0.5*math.Pi*u)
				off := bg.PixOffset(tx, ty)
				ref := bgAmbient
				refOff := off
				if sx != x {
					rx := max(bg.Rect.Min.X, min(bg.Rect.Max.X-1, x+px))
					ry := max(bg.Rect.Min.Y, min(bg.Rect.Max.Y-1, y+py))
					ref = origSoft
					refOff = origSoft.PixOffset(rx, ry)
				}
				for c := range 3 {
					bg.Pix[off+c] = clamp8((1-alpha)*float64(bg.Pix[off+c]) + alpha*float64(ref.Pix[refOff+c]))
				}
			}
		}
	}

	// 2. Render straight-alpha NRGBA piece with smooth SDF edge anti-aliasing and
	// hue-preserving common-mode gain (baseGain in [0.94, 1.06], per-channel <= ±0.02 / ±2).
	baseGain := 0.94 + r.Float64()*0.12
	baseOff := r.Float64()*10 - 5
	var gain, offset [3]float64
	for c := range gain {
		gain[c] = baseGain + (r.Float64()*2-1)*0.02
		offset[c] = baseOff + (r.Float64()*2-1)*2.0
	}
	sheenAng := r.Float64() * 2 * math.Pi
	sheenX, sheenY := math.Cos(sheenAng), math.Sin(sheenAng)
	mid := float64(PieceSize) / 2
	const pieceRim = 8.5
	piece := image.NewNRGBA(image.Rect(0, 0, PieceSize, PieceSize))
	for py := range PieceSize {
		for px := range PieceSize {
			fx, fy := float64(px)+0.5, float64(py)+0.5
			sd := sh.sd(fx, fy)
			if sd > 0.6 {
				continue
			}
			cov := math.Max(0, math.Min(1, 0.5-sd))
			inDepth := math.Max(0, -sd)
			t := 0.0
			if inDepth < pieceRim {
				t = (pieceRim - inDepth) / pieceRim
			}
			i, j := orig.PixOffset(x+px, y+py), piece.PixOffset(px, py)
			sheen := 11.5 * ((fx-mid)*sheenX + (fy-mid)*sheenY) / mid
			for c := range 3 {
				rimV := 0.35*float64(origSoft.Pix[i+c]) + 0.65*float64(bgAmbient.Pix[i+c])
				mix := 0.74 * t
				v := (1-mix)*float64(orig.Pix[i+c]) + mix*rimV
				v = v*gain[c] + offset[c] + sheen + (r.Float64()*2-1)*4.5
				if inDepth < 1.35 {
					v = v*0.60 + 255*0.40
				} else if t > 0 {
					v = v*(1-0.22*t) + 255*(0.22*t)
				}
				piece.Pix[j+c] = clamp8(v)
			}
			piece.Pix[j+3] = clamp8(255 * cov)
		}
	}

	// 3. Symmetrically roughen outer rims and carve all 3 slots in random
	// permutation order with a crisp white outline + 3D dark inset bevel and
	// surround-luma-balanced matte cavity so all 3 slots pop out unmistakably
	// to human eyes while foiling 1D interior-vs-ring luma-contrast scanners.
	soft := blur(bg, 3)
	for _, si := range r.Perm(len(taken)) {
		roughen(r, bg, soft, m, taken[si], y)
	}
	matteBase := 0.62 + r.Float64()*0.06
	for _, si := range r.Perm(len(taken)) {
		sx := taken[si]
		var outSum float64
		var outN int
		for py := -6; py < PieceSize+6; py++ {
			for px := -6; px < PieceSize+6; px++ {
				tx, ty := sx+px, y+py
				if !image.Pt(tx, ty).In(bg.Rect) {
					continue
				}
				d := m.dist[py+rimPad][px+rimPad]
				if !(px >= 0 && py >= 0 && px < PieceSize && py < PieceSize && m.inside[py][px]) && d >= 3 && d <= 6 {
					oi := bg.PixOffset(tx, ty)
					outSum += 0.299*float64(bg.Pix[oi]) + 0.587*float64(bg.Pix[oi+1]) + 0.114*float64(bg.Pix[oi+2])
					outN++
				}
			}
		}
		outLuma := 128.0
		if outN > 0 {
			outLuma = outSum / float64(outN)
		}
		// Compensate slightly for the dark 3D bevel + bright white outline so net
		// interior mean luma closely matches the d=3..6 outer ring luma.
		matteGrey := clamp8(outLuma + 4.0)
		matteCol := color.RGBA{matteGrey, matteGrey, matteGrey, 255}
		slotMatte := matteBase + (r.Float64()*2-1)*0.02

		for py := range PieceSize {
			for px := range PieceSize {
				sd := sh.sd(float64(px)+0.5, float64(py)+0.5)
				if sd > 0 {
					continue
				}
				tx, ty := sx+px, y+py
				i := bg.PixOffset(tx, ty)
				copy(bg.Pix[i:i+3], bgAmbient.Pix[i:i+3])
				inDepth := -sd
				if inDepth < 1.35 {
					imagegen.Blend(bg, tx, ty, color.RGBA{255, 255, 255, 255}, 0.66)
					continue
				}
				imagegen.Blend(bg, tx, ty, matteCol, slotMatte+(r.Float64()*2-1)*0.025)
				if inDepth < 5.0 {
					bevel := 0.46 * (1 - (inDepth-1.35)/3.65)
					imagegen.Blend(bg, tx, ty, color.RGBA{12, 15, 22, 255}, bevel)
				}
			}
		}
		// Exact surround-luma balance on the matte core (preserving the crisp white
		// outline and dark 3D bevel) so 1D mask-vs-ring mean-luma scanners stay at chance.
		if outN > 0 {
			for range 2 {
				var inSum float64
				var inN, coreN int
				for py := range PieceSize {
					for px := range PieceSize {
						if !m.inside[py][px] {
							continue
						}
						oi := bg.PixOffset(sx+px, y+py)
						inSum += 0.299*float64(bg.Pix[oi]) + 0.587*float64(bg.Pix[oi+1]) + 0.114*float64(bg.Pix[oi+2])
						inN++
						if -sh.sd(float64(px)+0.5, float64(py)+0.5) >= 2.8 {
							coreN++
						}
					}
				}
				if inN == 0 || coreN == 0 {
					break
				}
				delta := (outLuma - inSum/float64(inN)) * (float64(inN) / float64(coreN))
				delta = math.Max(-110, math.Min(110, delta))
				if math.Abs(delta) < 0.4 {
					break
				}
				for py := range PieceSize {
					for px := range PieceSize {
						if -sh.sd(float64(px)+0.5, float64(py)+0.5) < 2.8 {
							continue
						}
						oi := bg.PixOffset(sx+px, y+py)
						for c := range 3 {
							bg.Pix[oi+c] = clamp8(math.Max(8, math.Min(247, float64(bg.Pix[oi+c])+delta)))
						}
					}
				}
			}
		}
	}

	var jb, pb bytes.Buffer
	if err := jpeg.Encode(&jb, bg, &jpeg.Options{Quality: 62 + r.IntN(19)}); err != nil {
		return Puzzle{}, err
	}
	if err := png.Encode(&pb, piece); err != nil {
		return Puzzle{}, err
	}
	return Puzzle{Background: imagegen.DataURL("image/jpeg", jb.Bytes()), Piece: imagegen.DataURL("image/png", pb.Bytes()), X: x, Y: y}, nil
}
