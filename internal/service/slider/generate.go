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

func (s shape) contains(px, py int) bool {
	x, y := float64(px)+0.5, float64(py)+0.5
	lo, hi := float64(margin), float64(margin+square)
	in := x >= lo && x < hi && y >= lo && y < hi
	mid := float64(PieceSize) / 2
	centers := [4][2]float64{{mid, lo}, {hi, mid}, {mid, hi}, {lo, mid}}
	for i, c := range centers {
		if s[i] == 0 {
			continue
		}
		d := math.Hypot(x-c[0], y-c[1]) <= knob
		if s[i] > 0 && d {
			in = true
		} else if s[i] < 0 && d {
			in = false
		}
	}
	return in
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

// gapStyle is how every slot in one puzzle is drawn: carved (darkened) or
// frosted (blurred and lightened, like the glass slots of the big vendors).
// Mixing the two means a solver cannot look for the darkest place.
type gapStyle struct {
	frosted bool
	depth   float64
}

func randomStyle(r *rand.Rand) gapStyle {
	if r.IntN(2) == 0 {
		return gapStyle{frosted: true, depth: 0.35 + r.Float64()*0.15}
	}
	return gapStyle{depth: 0.5 + r.Float64()*0.1}
}

// cutGap draws a slot: the inside darkened, or blurred (from soft, a blurred
// copy of img) and lightened, with a light outline. The depth varies by up
// to ±0.06 per pixel, so the slot is not the background times one constant.
func cutGap(r *rand.Rand, img, soft *image.RGBA, m *mask, ox, oy int, st gapStyle) {
	white := color.RGBA{255, 255, 255, 255}
	black := color.RGBA{0, 0, 0, 255}
	outline := 0.4
	if st.frosted {
		outline = 0.6
	}
	for y := 0; y < PieceSize; y++ {
		for x := 0; x < PieceSize; x++ {
			if !m.inside[y][x] {
				continue
			}
			px, py := ox+x, oy+y
			depth := st.depth + (r.Float64()*2-1)*0.06
			switch {
			case m.border[y][x]:
				imagegen.Blend(img, px, py, white, outline)
			case st.frosted:
				i := img.PixOffset(px, py)
				copy(img.Pix[i:i+3], soft.Pix[i:i+3])
				imagegen.Blend(img, px, py, white, depth)
			default:
				imagegen.Blend(img, px, py, black, depth)
			}
		}
	}
}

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

// shift returns a channel value moved by gain, offset and noise, clamped.
func shift(v uint8, gain, offset float64, noise int) uint8 {
	return uint8(min(255, max(0, float64(v)*gain+offset+float64(noise))))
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

// sampleSlots picks the answer x and Decoys non-overlapping decoy positions,
// re-sampling together if an initial placement cannot fit all decoys.
func sampleSlots(r *rand.Rand) (int, []int) {
	for {
		x := minX + r.IntN(maxX-minX)
		if taken, ok := placeDecoys(r, x); ok {
			return x, taken
		}
	}
}

// macroSlotScore measures macro background structure (horizon/object edge
// gradient across the slot) while preferring decoy positions with comparable
// ambient brightness so 4 px local rim-luma probes cannot rank the 3 slots,
// whereas humans see unmistakable macro scene continuity 12–50 px outside.
func macroSlotScore(img *image.RGBA, x, y int, taken []int) float64 {
	quadMean := func(x0, y0, x1, y1 int) float64 {
		return imagegen.MeanLuma(img, image.Rect(x0, y0, x1, y1))
	}
	qL := quadMean(x-22, y+4, x-9, y+PieceSize-4)
	qR := quadMean(x+PieceSize+9, y+4, x+PieceSize+22, y+PieceSize-4)
	qT := quadMean(x+4, y-16, x+PieceSize-4, y-8)
	qB := quadMean(x+4, y+PieceSize+8, x+PieceSize-4, y+PieceSize+16)
	grad := math.Abs(qL-qR) + 0.8*math.Abs(qT-qB)

	trueMean := 0.5 * (qL + qR)
	lumaGap := 0.0
	for _, dx := range taken[1:] {
		dm := 0.5 * (quadMean(dx-18, y+4, dx-9, y+PieceSize-4) + quadMean(dx+PieceSize+9, y+4, dx+PieceSize+18, y+PieceSize-4))
		lumaGap += math.Abs(trueMean - dm)
	}
	return grad - 0.35*lumaGap
}

// Generate builds a puzzle from r. Production callers seed r from crypto/rand;
// tests use a fixed seed for reproducible images.
func Generate(r *rand.Rand, src imagegen.Source) (Puzzle, error) {
	bg, _ := src.Background(r, Width, Height)
	m := maskFor(randomShape(r))

	x, taken := sampleSlots(r)
	y := 4 + r.IntN(Height-PieceSize-8)
	bestScore := macroSlotScore(bg, x, y, taken)
	for range 4 {
		cx, ctaken := sampleSlots(r)
		cy := 4 + r.IntN(Height-PieceSize-8)
		if sc := macroSlotScore(bg, cx, cy, ctaken); sc > bestScore {
			bestScore = sc
			x, taken, y = cx, ctaken, cy
		}
	}

	orig := image.NewRGBA(bg.Rect)
	copy(orig.Pix, bg.Pix)
	origSoft := blur(orig, 3)

	// Decoys: copy the real slot's interior from orig onto the same row, and
	// blend a faint 1..7 px halo ring from the true slot's smoothed
	// surroundings onto each decoy's outer rim (tapering smoothly to 0 past
	// 7 px) so local rim-continuity checks cannot separate them while macro
	// scene structure 15–60 px away remains intact.
	haloPeak := 0.44 + r.Float64()*0.06
	for _, dx := range taken[1:] {
		for py := -haloWidth; py < PieceSize+haloWidth; py++ {
			for px := -haloWidth; px < PieceSize+haloWidth; px++ {
				tx, ty := dx+px, y+py
				if !image.Pt(tx, ty).In(bg.Rect) {
					continue
				}
				if px >= 0 && py >= 0 && px < PieceSize && py < PieceSize && m.inside[py][px] {
					i, j := orig.PixOffset(x+px, y+py), bg.PixOffset(tx, ty)
					copy(bg.Pix[j:j+3], orig.Pix[i:i+3])
					continue
				}
				d := m.dist[py+rimPad][px+rimPad]
				if d < 1 || d > haloWidth {
					continue
				}
				sx := max(bg.Rect.Min.X, min(bg.Rect.Max.X-1, x+px))
				sy := max(bg.Rect.Min.Y, min(bg.Rect.Max.Y-1, y+py))
				u := float64(haloWidth+1-d) / float64(haloWidth)
				alpha := haloPeak * math.Sin(0.5*math.Pi*u)
				si, di := origSoft.PixOffset(sx, sy), bg.PixOffset(tx, ty)
				for c := range 3 {
					v := (1-alpha)*float64(bg.Pix[di+c]) + alpha*float64(origSoft.Pix[si+c])
					bg.Pix[di+c] = uint8(max(0, min(255, math.Round(v))))
				}
			}
		}
	}
	soft := blur(bg, 3)

	// The piece is the background under the slot, shifted in colour, shaded
	// with a gentle glass sheen, and noised, so its pixels never equal the
	// background's.
	var gain, offset [3]float64
	for c := range gain {
		gain[c], offset[c] = 0.88+r.Float64()*0.24, r.Float64()*28-14
	}
	sheenAng := r.Float64() * 2 * math.Pi
	sheenX, sheenY := math.Cos(sheenAng), math.Sin(sheenAng)
	mid := float64(PieceSize) / 2
	// Its own edge band is softened with smooth distance falloff like the
	// band around each slot, and lightened like beveled glass.
	piece := image.NewRGBA(image.Rect(0, 0, PieceSize, PieceSize))
	for py := 0; py < PieceSize; py++ {
		for px := 0; px < PieceSize; px++ {
			if !m.inside[py][px] {
				continue
			}
			i, j := orig.PixOffset(x+px, y+py), piece.PixOffset(px, py)
			d := m.dist[py+rimPad][px+rimPad]
			t := 0.0
			if d <= rimPad {
				t = float64(rimPad+1-d) / float64(rimPad)
			}
			sheen := 13.0 * ((float64(px)+0.5-mid)*sheenX + (float64(py)+0.5-mid)*sheenY) / mid
			for c := range 3 {
				mix := 0.72 * t
				v := uint8(math.Round((1-mix)*float64(orig.Pix[i+c]) + mix*float64(origSoft.Pix[i+c])))
				piece.Pix[j+c] = shift(v, gain[c], offset[c]+sheen, r.IntN(17)-8)
			}
			piece.Pix[j+3] = 255
			switch {
			case m.border[py][px]:
				imagegen.Blend(piece, px, py, color.RGBA{255, 255, 255, 255}, 0.7)
			case t > 0:
				imagegen.Blend(piece, px, py, color.RGBA{255, 255, 255, 255}, 0.25*t)
			}
		}
	}

	// Every slot gets the same softened band around it and is cut the
	// same way.
	st := randomStyle(r)
	for _, sx := range taken {
		roughen(r, bg, soft, m, sx, y)
	}
	for _, sx := range taken {
		cutGap(r, bg, soft, m, sx, y, st)
	}

	var jb, pb bytes.Buffer
	if err := jpeg.Encode(&jb, bg, &jpeg.Options{Quality: 60 + r.IntN(21)}); err != nil {
		return Puzzle{}, err
	}
	if err := png.Encode(&pb, piece); err != nil {
		return Puzzle{}, err
	}
	return Puzzle{Background: imagegen.DataURL("image/jpeg", jb.Bytes()), Piece: imagegen.DataURL("image/png", pb.Bytes()), X: x, Y: y}, nil
}
