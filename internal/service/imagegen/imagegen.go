// Package imagegen draws the backgrounds and primitives shared by the
// challenge kinds: procedural pictures that never repeat (background.go) and
// treated photos from a library (photo.go; the built-in one is in photos/).
package imagegen

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"math/rand/v2"
)

func RandomColor(r *rand.Rand) color.RGBA {
	return HSV(r.Float64()*360, 0.3+r.Float64()*0.45, 0.45+r.Float64()*0.45)
}

// HSV converts hue in degrees, saturation and value in [0, 1].
func HSV(h, s, v float64) color.RGBA {
	h = math.Mod(h, 360)
	c := v * s
	x := c * (1 - math.Abs(math.Mod(h/60, 2)-1))
	var rr, gg, bb float64
	switch int(h / 60) {
	case 0:
		rr, gg = c, x
	case 1:
		rr, gg = x, c
	case 2:
		gg, bb = c, x
	case 3:
		gg, bb = x, c
	case 4:
		rr, bb = x, c
	default:
		rr, bb = c, x
	}
	m := v - c
	return color.RGBA{uint8((rr + m) * 255), uint8((gg + m) * 255), uint8((bb + m) * 255), 255}
}

func Blend(dst *image.RGBA, x, y int, c color.RGBA, a float64) {
	i := dst.PixOffset(x, y)
	p := dst.Pix[i : i+4 : i+4]
	p[0] = uint8(float64(p[0])*(1-a) + float64(c.R)*a)
	p[1] = uint8(float64(p[1])*(1-a) + float64(c.G)*a)
	p[2] = uint8(float64(p[2])*(1-a) + float64(c.B)*a)
	if p[3] < 255 {
		p[3] = clamp8(float64(p[3])*(1-a) + 255*a)
	}
}

// NewLayer creates a transparent premultiplied RGBA foreground layer of size
// w×h for drawing targets before non-rigid compositing onto a background.
func NewLayer(w, h int) *image.RGBA {
	return image.NewRGBA(image.Rect(0, 0, w, h))
}

// CompositeWarped warps layer with a smooth low-frequency 2D elastic
// displacement field (amplitude in [1.2, maxAmp], period 26..44 px), applies
// subtle internal directional luminance and hue texture shading (±8..12%)
// across opaque foreground pixels, and alpha-composites the result onto dst.
func CompositeWarped(r *rand.Rand, dst, layer *image.RGBA, maxAmp float64) {
	b := dst.Bounds().Intersect(layer.Bounds())
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return
	}
	amp := 0.0
	if maxAmp > 0 {
		lo := min(1.2, maxAmp)
		amp = lo + r.Float64()*(maxAmp-lo)
	}
	dx := sampleField(w, h, 4, newNoise(r, w, h, 26+r.Float64()*18).at)
	dy := sampleField(w, h, 4, newNoise(r, w, h, 26+r.Float64()*18).at)
	tex := sampleField(w, h, 4, newFBM(r, w, h, 20+r.Float64()*24, 2).at)
	hue := sampleField(w, h, 4, newNoise(r, w, h, 24+r.Float64()*22).at)
	depth := 0.08 + r.Float64()*0.04
	sinDir, cosDir := math.Sincos(r.Float64() * 2 * math.Pi)
	dirPeriod := 28 + r.Float64()*26
	maxHue := (7 + r.Float64()*3) * math.Pi / 180

	// Coarse 8×8 occupancy grid dilated by 1 block skips empty background spans.
	const tile = 8
	tw, th := (w+tile-1)/tile, (h+tile-1)/tile
	rawOcc := make([]bool, tw*th)
	for y := 0; y < h; y++ {
		row := (b.Min.Y+y-layer.Rect.Min.Y)*layer.Stride + (b.Min.X-layer.Rect.Min.X)*4
		ty := y / tile * tw
		for tx := 0; tx < tw; tx++ {
			xEnd := min(w, (tx+1)*tile)
			for x := tx * tile; x < xEnd; x++ {
				if layer.Pix[row+x*4+3] != 0 {
					rawOcc[ty+tx] = true
					break
				}
			}
		}
	}
	occ := make([]bool, tw*th)
	for ty := 0; ty < th; ty++ {
		for tx := 0; tx < tw; tx++ {
			if !rawOcc[ty*tw+tx] {
				continue
			}
			for ny := max(0, ty-1); ny <= min(th-1, ty+1); ny++ {
				for nx := max(0, tx-1); nx <= min(tw-1, tx+1); nx++ {
					occ[ny*tw+nx] = true
				}
			}
		}
	}

	fw, fh := float64(w-1), float64(h-1)
	lStride := layer.Stride
	lBaseX, lBaseY := b.Min.X-layer.Rect.Min.X, b.Min.Y-layer.Rect.Min.Y
	for y := 0; y < h; y++ {
		tyRow := (y / tile) * tw
		for txBlk := 0; txBlk < tw; txBlk++ {
			if !occ[tyRow+txBlk] {
				continue
			}
			xEnd := min(w, (txBlk+1)*tile)
			for x := txBlk * tile; x < xEnd; x++ {
				sx, sy := float64(x), float64(y)
				if amp > 0 {
					sx = max(0, min(fw, sx+(dx.at(x, y)*2-1)*amp))
					sy = max(0, min(fh, sy+(dy.at(x, y)*2-1)*amp))
				}
				x0, y0 := int(sx), int(sy)
				x1, y1 := min(x0+1, w-1), min(y0+1, h-1)
				i00 := (lBaseY+y0)*lStride + (lBaseX+x0)*4
				i10 := (lBaseY+y0)*lStride + (lBaseX+x1)*4
				i01 := (lBaseY+y1)*lStride + (lBaseX+x0)*4
				i11 := (lBaseY+y1)*lStride + (lBaseX+x1)*4
				a00, a10 := layer.Pix[i00+3], layer.Pix[i10+3]
				a01, a11 := layer.Pix[i01+3], layer.Pix[i11+3]
				if a00|a10|a01|a11 == 0 {
					continue
				}
				fx, fy := sx-float64(x0), sy-float64(y0)
				w00 := (1 - fx) * (1 - fy)
				w10 := fx * (1 - fy)
				w01 := (1 - fx) * fy
				w11 := fx * fy
				pa := float64(a00)*w00 + float64(a10)*w10 + float64(a01)*w01 + float64(a11)*w11
				if pa < 0.5 {
					continue
				}
				pr := float64(layer.Pix[i00])*w00 + float64(layer.Pix[i10])*w10 + float64(layer.Pix[i01])*w01 + float64(layer.Pix[i11])*w11
				pg := float64(layer.Pix[i00+1])*w00 + float64(layer.Pix[i10+1])*w10 + float64(layer.Pix[i01+1])*w01 + float64(layer.Pix[i11+1])*w11
				pb := float64(layer.Pix[i00+2])*w00 + float64(layer.Pix[i10+2])*w10 + float64(layer.Pix[i01+2])*w01 + float64(layer.Pix[i11+2])*w11
				alpha := pa / 255.0

				dir := wave(float64(x)*cosDir+float64(y)*sinDir, dirPeriod)
				s := 0.5*dir + 0.5*(tex.at(x, y)*2-1)
				gain := 1 + alpha*depth*s
				ang := alpha * maxHue * (hue.at(x, y)*2 - 1)
				yi := 0.596*pr - 0.274*pg - 0.322*pb
				yq := 0.211*pr - 0.523*pg + 0.312*pb
				cm1 := -0.5 * ang * ang
				di := yi*cm1 - yq*ang
				dq := yi*ang + yq*cm1
				pr = max(0, min(pa, (pr+0.956*di+0.621*dq)*gain))
				pg = max(0, min(pa, (pg-0.272*di-0.647*dq)*gain))
				pb = max(0, min(pa, (pb-1.106*di+1.703*dq)*gain))

				dstIdx := dst.PixOffset(b.Min.X+x, b.Min.Y+y)
				om := 1 - alpha
				dst.Pix[dstIdx] = clamp8(float64(dst.Pix[dstIdx])*om + pr)
				dst.Pix[dstIdx+1] = clamp8(float64(dst.Pix[dstIdx+1])*om + pg)
				dst.Pix[dstIdx+2] = clamp8(float64(dst.Pix[dstIdx+2])*om + pb)
				if dst.Pix[dstIdx+3] < 255 {
					dst.Pix[dstIdx+3] = clamp8(float64(dst.Pix[dstIdx+3])*om + pa)
				}
			}
		}
	}
}

func InTriangle(x, y float64, p [3][2]float64) bool {
	sign := func(a, b [2]float64) float64 { return (x-b[0])*(a[1]-b[1]) - (a[0]-b[0])*(y-b[1]) }
	d1, d2, d3 := sign(p[0], p[1]), sign(p[1], p[2]), sign(p[2], p[0])
	neg := d1 < 0 || d2 < 0 || d3 < 0
	pos := d1 > 0 || d2 > 0 || d3 > 0
	return !(neg && pos)
}

func DataURL(mime string, b []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b)
}

// JPEG encodes img at a random quality in [60, 80] as a data URL; the
// compression noise varies per image.
func JPEG(r *rand.Rand, img image.Image) (string, error) {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 60 + r.IntN(21)}); err != nil {
		return "", err
	}
	return DataURL("image/jpeg", b.Bytes()), nil
}

// FillShape alpha-blends c into every pixel whose centre satisfies inside,
// within the bounding box [x0,x1)×[y0,y1).
func FillShape(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA, alpha float64, inside func(x, y float64) bool) {
	b := img.Bounds()
	x0, y0 = max(x0, b.Min.X), max(y0, b.Min.Y)
	x1, y1 = min(x1, b.Max.X), min(y1, b.Max.Y)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if inside(float64(x)+0.5, float64(y)+0.5) {
				Blend(img, x, y, c, alpha)
			}
		}
	}
}

// InPolygon reports whether (x, y) is inside the polygon (even-odd rule).
func InPolygon(x, y float64, pts [][2]float64) bool {
	in := false
	for i, j := 0, len(pts)-1; i < len(pts); j, i = i, i+1 {
		a, b := pts[i], pts[j]
		if (a[1] > y) != (b[1] > y) && x < (b[0]-a[0])*(y-a[1])/(b[1]-a[1])+a[0] {
			in = !in
		}
	}
	return in
}

// Luma is the perceived brightness of c in [0, 255].
func Luma(c color.RGBA) float64 {
	return 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
}

// MeanLuma is the average brightness of img inside the rectangle.
func MeanLuma(img *image.RGBA, rect image.Rectangle) float64 {
	rect = rect.Intersect(img.Bounds())
	sum, n := 0.0, 0
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			i := img.PixOffset(x, y)
			sum += 0.299*float64(img.Pix[i]) + 0.587*float64(img.Pix[i+1]) + 0.114*float64(img.Pix[i+2])
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}
