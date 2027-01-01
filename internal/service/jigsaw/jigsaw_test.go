package jigsaw

import (
	"bytes"
	"encoding/base64"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"image"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
)

// humanPath is an eased, wobbly drag from the centre of one tile to another.
func humanPath(from, to int) [][3]float64 {
	x0, y0 := float64(from%Cols*TileW+TileW/2), float64(from/Cols*TileH+TileH/2)
	x1, y1 := float64(to%Cols*TileW+TileW/2), float64(to/Cols*TileH+TileH/2)
	var out [][3]float64
	t := 0.0
	for i := 0; i <= 30; i++ {
		p := float64(i) / 30
		e := p * p * (3 - 2*p)
		out = append(out, [3]float64{t, x0 + (x1-x0)*e + math.Sin(p*5)*3, y0 + (y1-y0)*e + math.Cos(p*4)*2})
		t += 12 + float64(i%4)*3
	}
	return out
}

func TestCheck(t *testing.T) {
	good := humanPath(1, 6)
	if r := Check(1, 6, []int{6, 1}, good, "mouse"); r != "" {
		t.Fatalf("human drag: %s", r)
	}
	if r := Check(1, 6, []int{1, 5}, good, "mouse"); r != ReasonPair {
		t.Fatalf("wrong pair: %s", r)
	}
	if r := Check(1, 6, []int{1, 6}, humanPath(2, 6), "mouse"); r != ReasonEnds {
		t.Fatalf("drag from another tile: %s", r)
	}
	var straight [][3]float64
	for i := 0; i <= 30; i++ {
		p := float64(i) / 30
		straight = append(straight, [3]float64{float64(i)*16 + float64(i%3)*4, 120 + 160*p*p*(3-2*p), 50})
	}
	if r := Check(1, 3, []int{1, 3}, straight, "mouse"); r != ReasonStraightLine {
		t.Fatalf("ruler-straight mouse drag: %s", r)
	}
	if r := Check(1, 3, []int{1, 3}, straight, "touch"); r != "" {
		t.Fatalf("touch drag: %s", r)
	}
	jump := [][3]float64{{0, 120, 50}, {50, 121, 50}, {100, 122, 51}, {150, 123, 50}, {200, 124, 51}, {300, 280, 50}}
	if r := Check(1, 3, []int{1, 3}, jump, "touch"); r != ReasonTeleport {
		t.Fatalf("teleport: %s", r)
	}
	// Fast adjacent-tile swap (175ms >= 160ms, initial step 42px <= 45px floor on 76px drag) passes Check.
	briskAdjacent := [][3]float64{
		{0, 42, 50}, {32, 83, 52}, {68, 102, 53},
		{104, 114, 52}, {140, 117, 51}, {175, 118, 50},
	}
	if r := Check(0, 1, []int{0, 1}, briskAdjacent, "mouse"); r != "" {
		t.Fatalf("brisk 175ms adjacent-tile human swap false-rejected: %s", r)
	}
}

func TestGenerate(t *testing.T) {
	for seed := uint64(1); seed <= 20; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 2)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.A == p.B || p.A < 0 || p.B >= Rows*Cols || p.A > p.B {
			t.Fatalf("%d %d", p.A, p.B)
		}
	}
	if TileAt(0, 0) != 0 || TileAt(319, 199) != 7 || TileAt(-1, 5) != -1 {
		t.Fatal("TileAt")
	}

	// Verify per-tile colour jitter and 2 px inner-border feathering break
	// exact pixel equality across unswapped tile seams.
	flat := image.NewRGBA(image.Rect(0, 0, Width, Height))
	for i := 0; i < len(flat.Pix); i += 4 {
		flat.Pix[i], flat.Pix[i+1], flat.Pix[i+2], flat.Pix[i+3] = 140, 140, 140, 255
	}
	hardenTiles(rand.New(rand.NewPCG(11, 13)), flat)
	seamDiff := 0
	for y := 10; y < TileH-10; y++ {
		i, j := flat.PixOffset(TileW-1, y), flat.PixOffset(TileW, y)
		for c := range 3 {
			d := int(flat.Pix[i+c]) - int(flat.Pix[j+c])
			seamDiff += max(d, -d)
		}
	}
	if seamDiff == 0 {
		t.Fatal("expected per-tile jitter and inner-border feathering to decorrelate adjacent tile borders")
	}
	if dir := os.Getenv("KIND_SAMPLE_DIR"); dir != "" {
		p, _ := Generate(rand.New(rand.NewPCG(4, 4)), imagegen.Source{})
		b, _ := base64.StdEncoding.DecodeString(p.Image[strings.Index(p.Image, ",")+1:])
		_ = os.WriteFile(dir+"/jigsaw.jpg", b, 0o644)
		_ = os.WriteFile(dir+"/jigsaw.txt", []byte(string(rune('0'+p.A))+","+string(rune('0'+p.B))), 0o644)
	}
}

func TestSmooth(t *testing.T) {
	// Realistic human 2D jigsaw drag from tile 1 (120, 50) to tile 6 (200, 150)
	// with hand tremor and final alignment onto the target tile.
	r := rand.New(rand.NewPCG(42, 7))
	x0, y0 := 120.0, 50.0
	x1, y1 := 200.0, 150.0
	var human [][3]float64
	tm := 0.0
	for i := 0; i <= 26; i++ {
		p := float64(i) / 26
		u := math.Pow(p, 0.74)
		e := u * u * (3 - 2*u)
		jx, jy := (r.Float64()-0.5)*2.6, (r.Float64()-0.5)*2.4
		if i == 0 || i == 26 {
			jx, jy = 0, 0
		}
		human = append(human, [3]float64{
			tm,
			math.Round(x0 + (x1-x0)*e + math.Sin(p*3)*4 + jx),
			math.Round(y0 + (y1-y0)*e + math.Cos(p*2.5)*3 + jy),
		})
		tm += 14 + float64(r.IntN(9))
	}
	human = append(human, [3]float64{tm + 75, x1 - 1, y1 + 1}, [3]float64{tm + 130, x1, y1})
	if got := Check(1, 6, []int{1, 6}, human, "mouse"); got != "" {
		t.Fatalf("human jigsaw drag failed Check: %s", got)
	}
	if Smooth(human) {
		t.Error("realistic human jigsaw drag must not be flagged Smooth")
	}

	// Ghost-cursor style 2D cubic-Bézier arc with sinusoidal ease-in-out and random dt jitter.
	ts := make([]float64, 25)
	for i := 1; i < len(ts); i++ {
		ts[i] = ts[i-1] + 10 + r.Float64()*16
	}
	dur := ts[len(ts)-1]
	cx1, cy1 := x0+(x1-x0)*0.25+18, y0+(y1-y0)*0.3-14
	cx2, cy2 := x0+(x1-x0)*0.75-12, y0+(y1-y0)*0.7+15
	var ghostBot [][3]float64
	for _, tVal := range ts {
		u := tVal / dur
		s := -(math.Cos(math.Pi*u) - 1) / 2
		om := 1 - s
		bx := om*om*om*x0 + 3*om*om*s*cx1 + 3*om*s*s*cx2 + s*s*s*x1
		by := om*om*om*y0 + 3*om*om*s*cy1 + 3*om*s*s*cy2 + s*s*s*y1
		ghostBot = append(ghostBot, [3]float64{tVal, bx, by})
	}
	if got := Check(1, 6, []int{1, 6}, ghostBot, "mouse"); got != "" {
		t.Fatalf("ghost-cursor drag should pass hard Check: %s", got)
	}
	if !Smooth(ghostBot) {
		t.Error("ghost-cursor 2D cubic-bezier + timing jitter bot must be flagged Smooth")
	}
}

func TestBorderSeamSolverDefeated(t *testing.T) {
	hits := 0
	const trials = 30
	for seed := uint64(1); seed <= trials; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 77)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Image, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}

		// Classic L1 border-seam solver sampling just inside the beveled frame.
		const inset = FrameWidth + 1
		tileAt := func(perm [8]int, idx int) (int, int) {
			src := perm[idx]
			return (src % Cols) * TileW, (src / Cols) * TileH
		}
		pxDiff := func(x1, y1, x2, y2 int) float64 {
			r1, g1, b1, _ := img.At(x1, y1).RGBA()
			r2, g2, b2, _ := img.At(x2, y2).RGBA()
			return math.Abs(float64(r1>>8)-float64(r2>>8)) +
				math.Abs(float64(g1>>8)-float64(g2>>8)) +
				math.Abs(float64(b1>>8)-float64(b2>>8))
		}
		bestA, bestB := 0, 1
		bestScore := math.MaxFloat64
		for a := 0; a < Rows*Cols; a++ {
			for b := a + 1; b < Rows*Cols; b++ {
				perm := [8]int{0, 1, 2, 3, 4, 5, 6, 7}
				perm[a], perm[b] = perm[b], perm[a]
				score := 0.0
				for row := range Rows {
					for col := 0; col < Cols-1; col++ {
						lx, ly := tileAt(perm, row*Cols+col)
						rx, ry := tileAt(perm, row*Cols+col+1)
						for dy := inset; dy < TileH-inset; dy += 2 {
							score += pxDiff(lx+TileW-1-inset, ly+dy, rx+inset, ry+dy)
						}
					}
				}
				for col := range Cols {
					tx, ty := tileAt(perm, col)
					bx, by := tileAt(perm, Cols+col)
					for dx := inset; dx < TileW-inset; dx += 2 {
						score += pxDiff(tx+dx, ty+TileH-1-inset, bx+dx, by+inset)
					}
				}
				if score < bestScore {
					bestScore = score
					bestA, bestB = a, b
				}
			}
		}
		if bestA == p.A && bestB == p.B {
			hits++
		}
	}
	if hits > 12 {
		t.Fatalf("border seam solver succeeded %d/%d times despite 6px kerf and nonlinear 2D ramp", hits, trials)
	}
}

func TestFlatSkyPhotoOverlaysCrossRibbonForClearTileSwap(t *testing.T) {
	sky := image.NewRGBA(image.Rect(0, 0, 720, 450))
	for i := 0; i < len(sky.Pix); i += 4 {
		sky.Pix[i], sky.Pix[i+1], sky.Pix[i+2], sky.Pix[i+3] = 152, 192, 228, 255
	}
	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, sky, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatal(err)
	}
	src := imagegen.Source{Photos: imagegen.NewLibrary([][]byte{jb.Bytes()}), Share: 1}
	for seed := uint64(1); seed <= 20; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 313)), src)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Image, "data:image/jpeg;base64,"))
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		rgba := image.NewRGBA(img.Bounds())
		for y := range Height {
			for x := range Width {
				r0, g0, b0, _ := img.At(x, y).RGBA()
				o := rgba.PixOffset(x, y)
				rgba.Pix[o], rgba.Pix[o+1], rgba.Pix[o+2], rgba.Pix[o+3] = uint8(r0>>8), uint8(g0>>8), uint8(b0>>8), 255
			}
		}
		if diff := macroTileDiff4x4(rgba, p.A, p.B); diff < 28.0 {
			t.Fatalf("seed %d: swapped tiles (%d,%d) on flat sky lack macro diff (%.1f < 28)", seed, p.A, p.B, diff)
		}
	}
}
