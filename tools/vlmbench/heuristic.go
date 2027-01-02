package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"slices"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/service/jigsaw"
	"github.com/dkeepersun/BotGuard/internal/service/slider"
)

// HeuristicSolver implements fast, deterministic offline classical CV and
// chance baselines across all 11 interactive kinds using ONLY public puzzle
// images and render geometry (zero access to GroundTruth, zero API keys).
type HeuristicSolver struct {
	Seed uint64
}

func (h *HeuristicSolver) Name() string  { return "heuristic" }
func (h *HeuristicSolver) Model() string { return "classical-cv-baseline-v1" }

func (h *HeuristicSolver) Solve(_ context.Context, s Sample) (SolverResponse, error) {
	switch {
	case s.Kind == domain.KindSlider:
		x, err := solveSliderHeuristic(s)
		if err != nil {
			return SolverResponse{}, err
		}
		b, _ := json.Marshal(struct {
			X int `json:"x"`
		}{X: x})
		return SolverResponse{RawText: string(b)}, nil

	case s.Kind == domain.KindSliderOrbit:
		x, err := solveSliderOrbitHeuristic(s)
		if err != nil {
			return SolverResponse{}, err
		}
		b, _ := json.Marshal(struct {
			X int `json:"x"`
		}{X: x})
		return SolverResponse{RawText: string(b)}, nil

	case s.Kind == domain.KindRotate:
		deg, err := solveRotateHeuristic(s)
		if err != nil {
			return SolverResponse{}, err
		}
		b, _ := json.Marshal(struct {
			Degrees float64 `json:"degrees"`
		}{Degrees: math.Round(deg*10) / 10})
		return SolverResponse{RawText: string(b)}, nil

	case s.Kind == domain.KindJigsaw:
		pair, err := solveJigsawHeuristic(s)
		if err != nil {
			return SolverResponse{}, err
		}
		b, _ := json.Marshal(struct {
			Swap [2]int `json:"swap"`
		}{Swap: pair})
		return SolverResponse{RawText: string(b)}, nil

	case domain.ClickKind(s.Kind):
		clicks := solveClickHeuristic(h.Seed, s)
		b, _ := json.Marshal(struct {
			Clicks [][2]float64 `json:"clicks"`
		}{Clicks: clicks})
		return SolverResponse{RawText: string(b)}, nil

	case domain.GridKind(s.Kind):
		cells := solveGridHeuristic(h.Seed, s)
		b, _ := json.Marshal(struct {
			Cells []int `json:"cells"`
		}{Cells: cells})
		return SolverResponse{RawText: string(b)}, nil

	default:
		return SolverResponse{}, fmt.Errorf("heuristic: unsupported kind %q", s.Kind)
	}
}

func pixelLuma(img *image.RGBA, x, y int) float64 {
	i := img.PixOffset(x, y)
	return 0.299*float64(img.Pix[i]) + 0.587*float64(img.Pix[i+1]) + 0.114*float64(img.Pix[i+2])
}

// solveSliderHeuristic runs a 2-stage classical vision probe:
//  1. Extracts the opaque mask of the 56x56 piece PNG and locates slider.Decoys+1
//     (3) non-overlapping slot candidates on row PieceY whose interior differs
//     most in mean luma from a 3..6 px ring around the mask.
//  2. Ranks those candidates by piece-to-surroundings RGB+luma boundary
//     continuity across the slot seam (4 px offset).
func solveSliderHeuristic(s Sample) (int, error) {
	bgImg, _, err := decodeDataURLImage(s.RawBackgroundDataURL)
	if err != nil {
		return 0, fmt.Errorf("decode slider bg: %w", err)
	}
	pcImg, _, err := decodeDataURLImage(s.RawOverlayDataURL)
	if err != nil {
		return 0, fmt.Errorf("decode slider piece: %w", err)
	}
	bg := toRGBAImage(bgImg)
	piece := toRGBAImage(pcImg)

	pw, ph := piece.Rect.Dx(), piece.Rect.Dy()
	var mask [][2]int
	inMask := make(map[[2]int]bool, pw*ph)
	for y := range ph {
		for x := range pw {
			if piece.Pix[piece.PixOffset(x, y)+3] > 128 {
				pt := [2]int{x, y}
				mask = append(mask, pt)
				inMask[pt] = true
			}
		}
	}
	if len(mask) == 0 {
		return s.Width / 2, nil
	}

	var ring [][2]int
	for py := -6; py < ph+6; py++ {
		for px := -6; px < pw+6; px++ {
			if inMask[[2]int{px, py}] {
				continue
			}
			d := 99
			for _, p := range mask {
				cheb := max(absInt(p[0]-px), absInt(p[1]-py))
				if cheb < d {
					d = cheb
				}
			}
			if d >= 3 && d <= 6 {
				ring = append(ring, [2]int{px, py})
			}
		}
	}

	w, h := bg.Rect.Dx(), bg.Rect.Dy()
	maxX := w - pw
	if maxX <= 0 {
		return 0, nil
	}
	contrast := make([]float64, maxX)
	for x := range maxX {
		var sin, sout float64
		var nin, nout int
		for _, p := range mask {
			qx, qy := x+p[0], s.PieceY+p[1]
			if qx >= 0 && qy >= 0 && qx < w && qy < h {
				sin += pixelLuma(bg, qx, qy)
				nin++
			}
		}
		for _, p := range ring {
			qx, qy := x+p[0], s.PieceY+p[1]
			if qx >= 0 && qy >= 0 && qx < w && qy < h {
				sout += pixelLuma(bg, qx, qy)
				nout++
			}
		}
		if nin > 0 && nout > 0 {
			contrast[x] = math.Abs(sin/float64(nin) - sout/float64(nout))
		}
	}

	candCount := slider.Decoys + 1
	cands := make([]int, 0, candCount)
	for range candCount {
		best := -1
		for x := pw + 8; x < maxX-4; x++ {
			clear := true
			for _, prev := range cands {
				if absInt(x-prev) < pw {
					clear = false
					break
				}
			}
			if clear && (best < 0 || contrast[x] > contrast[best]) {
				best = x
			}
		}
		if best < 0 {
			break
		}
		cands = append(cands, best)
	}
	if len(cands) == 0 {
		return w / 2, nil
	}

	const depth = 4
	bestX := cands[0]
	bestErr := math.Inf(1)
	for _, cx := range cands {
		sumErr := 0.0
		n := 0
		for _, p := range mask {
			for _, dir := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				if inMask[[2]int{p[0] + dir[0], p[1] + dir[1]}] {
					continue
				}
				out := [2]int{p[0] + depth*dir[0], p[1] + depth*dir[1]}
				inner := [2]int{p[0] - (depth+1)*dir[0], p[1] - (depth+1)*dir[1]}
				if inMask[out] || !inMask[inner] {
					continue
				}
				bx, by := cx+out[0], s.PieceY+out[1]
				if bx < 0 || by < 0 || bx >= w || by >= h {
					continue
				}
				sumErr += math.Abs(pixelLuma(piece, inner[0], inner[1]) - pixelLuma(bg, bx, by))
				n++
			}
		}
		if n > 0 {
			avg := sumErr / float64(n)
			if avg < bestErr {
				bestErr = avg
				bestX = cx
			}
		}
	}
	return bestX, nil
}

// solveRotateHeuristic probes normalized per-channel RGB angular profiles just
// inside the disc boundary vs just outside the blanked rim across all 360 degrees.
func solveRotateHeuristic(s Sample) (float64, error) {
	bgImg, _, err := decodeDataURLImage(s.RawBackgroundDataURL)
	if err != nil {
		return 0, fmt.Errorf("decode rotate bg: %w", err)
	}
	dcImg, _, err := decodeDataURLImage(s.RawOverlayDataURL)
	if err != nil {
		return 0, fmt.Errorf("decode rotate disc: %w", err)
	}
	bg := toRGBAImage(bgImg)
	disc := toRGBAImage(dcImg)

	const samples = 360
	R := float64(s.Radius)
	half := float64(disc.Rect.Dx()) / 2.0

	var outer, inner [3][samples]float64
	for m := range samples {
		rad := float64(m) * math.Pi / 180.0
		cosA, sinA := math.Cos(rad), math.Sin(rad)

		// Sample outside the 4 px feathered rim on background and inside the
		// 6.5 px inner blur/ring on the disc.
		ox1, oy1 := float64(s.CX)+(R+5.0)*cosA, float64(s.CY)+(R+5.0)*sinA
		ox2, oy2 := float64(s.CX)+(R+7.0)*cosA, float64(s.CY)+(R+7.0)*sinA
		ix1, iy1 := half+(R-6.5)*cosA, half+(R-6.5)*sinA
		ix2, iy2 := half+(R-8.5)*cosA, half+(R-8.5)*sinA

		o1 := sampleRGBClamped(bg, ox1, oy1)
		o2 := sampleRGBClamped(bg, ox2, oy2)
		i1 := sampleRGBClamped(disc, ix1, iy1)
		i2 := sampleRGBClamped(disc, ix2, iy2)
		for c := range 3 {
			outer[c][m] = 0.5 * (o1[c] + o2[c])
			inner[c][m] = 0.5 * (i1[c] + i2[c])
		}
	}

	zNormalize := func(arr *[samples]float64) {
		var mean, sq float64
		for _, v := range arr {
			mean += v
		}
		mean /= samples
		for _, v := range arr {
			d := v - mean
			sq += d * d
		}
		sd := math.Sqrt(math.Max(1e-6, sq/samples))
		for i, v := range arr {
			arr[i] = (v - mean) / sd
		}
	}
	for c := range 3 {
		zNormalize(&outer[c])
		zNormalize(&inner[c])
	}

	bestDeg := 0
	bestCorr := math.Inf(-1)
	for deg := range samples {
		corr := 0.0
		for m := range samples {
			// Rotating the disc clockwise by deg places disc angle (m - deg) at screen angle m.
			dm := (m - deg + samples) % samples
			for c := range 3 {
				corr += outer[c][m] * inner[c][dm]
			}
		}
		if corr > bestCorr {
			bestCorr = corr
			bestDeg = deg
		}
	}
	return float64(bestDeg), nil
}

func sampleRGBClamped(img *image.RGBA, x, y float64) [3]float64 {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	ix := min(w-1, max(0, int(math.Round(x))))
	iy := min(h-1, max(0, int(math.Round(y))))
	off := img.PixOffset(ix, iy)
	return [3]float64{float64(img.Pix[off]), float64(img.Pix[off+1]), float64(img.Pix[off+2])}
}

// solveJigsawHeuristic evaluates all 28 unordered tile swap pairs in the 2x4
// grid and selects the swap that minimizes internal tile-border L1 RGB seam cost.
func solveJigsawHeuristic(s Sample) ([2]int, error) {
	rawImg, _, err := decodeDataURLImage(s.ImageDataURL)
	if err != nil {
		return [2]int{0, 1}, fmt.Errorf("decode jigsaw image: %w", err)
	}
	img := toRGBAImage(rawImg)
	rows, cols := s.Rows, s.Cols
	if rows <= 0 || cols <= 0 {
		rows, cols = jigsaw.Rows, jigsaw.Cols
	}
	tileW, tileH := img.Rect.Dx()/cols, img.Rect.Dy()/rows
	nTiles := rows * cols

	// Precompute horizontal seam cost hCost[leftTile][rightTile] and vertical
	// seam cost vCost[topTile][bottomTile] at 1 px border and 3 px inset.
	hCost := make([][]float64, nTiles)
	vCost := make([][]float64, nTiles)
	for i := range nTiles {
		hCost[i] = make([]float64, nTiles)
		vCost[i] = make([]float64, nTiles)
	}

	for a := range nTiles {
		ax, ay := (a%cols)*tileW, (a/cols)*tileH
		for b := range nTiles {
			bx, by := (b%cols)*tileW, (b/cols)*tileH
			var hs float64
			for y := 4; y < tileH-4; y++ {
				i1 := img.PixOffset(ax+tileW-1, ay+y)
				j1 := img.PixOffset(bx, by+y)
				i3 := img.PixOffset(ax+tileW-3, ay+y)
				j3 := img.PixOffset(bx+2, by+y)
				for c := range 3 {
					hs += 0.4*math.Abs(float64(img.Pix[i1+c])-float64(img.Pix[j1+c])) +
						0.6*math.Abs(float64(img.Pix[i3+c])-float64(img.Pix[j3+c]))
				}
			}
			hCost[a][b] = hs / float64(tileH-8)

			var vs float64
			for x := 4; x < tileW-4; x++ {
				i1 := img.PixOffset(ax+x, ay+tileH-1)
				j1 := img.PixOffset(bx+x, by)
				i3 := img.PixOffset(ax+x, ay+tileH-3)
				j3 := img.PixOffset(bx+x, by+2)
				for c := range 3 {
					vs += 0.4*math.Abs(float64(img.Pix[i1+c])-float64(img.Pix[j1+c])) +
						0.6*math.Abs(float64(img.Pix[i3+c])-float64(img.Pix[j3+c]))
				}
			}
			vCost[a][b] = vs / float64(tileW-8)
		}
	}

	perm := make([]int, nTiles)
	bestPair := [2]int{0, 1}
	bestScore := math.Inf(1)
	for a := 0; a < nTiles; a++ {
		for b := a + 1; b < nTiles; b++ {
			for k := range nTiles {
				perm[k] = k
			}
			perm[a], perm[b] = perm[b], perm[a]

			total := 0.0
			for r := range rows {
				for c := range cols - 1 {
					left := perm[r*cols+c]
					right := perm[r*cols+c+1]
					total += hCost[left][right]
				}
			}
			for r := range rows - 1 {
				for c := range cols {
					top := perm[r*cols+c]
					bot := perm[(r+1)*cols+c]
					total += vCost[top][bot]
				}
			}
			if total < bestScore {
				bestScore = total
				bestPair = [2]int{a, b}
			}
		}
	}
	return bestPair, nil
}

// solveClickHeuristic runs classical CV feature probes on the 5 Moravec 1-Tap
// challenges (Sobel edge energy, local RMS Gabor energy, frame-diff/chroma peak,
// darkest shadow centroid) and a deterministic non-overlapping layout baseline
// on multi-target click puzzles, using ONLY public images and metadata.
func solveClickHeuristic(seed uint64, s Sample) [][2]float64 {
	if s.Targets == 1 {
		if pt, ok := solveOneTapCVProbe(s); ok {
			return [][2]float64{pt}
		}
	}
	rng := rand.New(rand.NewPCG(seed^hashKindSalt(s.ID), uint64(s.Index+1)*0x517cc1b727220a95))
	n := max(1, s.Targets)
	marginX := min(24.0, float64(s.Width)*0.15)
	marginY := min(24.0, float64(s.Height)*0.15)
	spanX := math.Max(1, float64(s.Width)-2*marginX)
	spanY := math.Max(1, float64(s.Height)-2*marginY)

	clicks := make([][2]float64, 0, n)
	for len(clicks) < n {
		var pt [2]float64
		for try := range 40 {
			pt = [2]float64{
				math.Round((marginX+rng.Float64()*spanX)*10) / 10,
				math.Round((marginY+rng.Float64()*spanY)*10) / 10,
			}
			ok := true
			for _, prev := range clicks {
				if math.Hypot(pt[0]-prev[0], pt[1]-prev[1]) < 34 && try < 39 {
					ok = false
					break
				}
			}
			if ok {
				break
			}
		}
		clicks = append(clicks, pt)
	}
	return clicks
}

// solveGridHeuristic provides a deterministic subset-guessing baseline across
// the public Rows x Cols grid.
func solveGridHeuristic(seed uint64, s Sample) []int {
	rng := rand.New(rand.NewPCG(seed^hashKindSalt(s.ID), uint64(s.Index+1)*0x94d049bb133111eb))
	total := s.Rows * s.Cols
	if total <= 0 {
		return []int{0}
	}
	k := min(total, 2+rng.IntN(2))
	perm := rng.Perm(total)[:k]
	slices.Sort(perm)
	return perm
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// solveSliderOrbitHeuristic attacks slider_orbit with everything the browser gets:
// the background, the piece and the orbit parameters. It finds the cutouts by
// tracing the piece outline (rotated by Θ(u)) for a bright rim along P(u), then
// picks the one whose surroundings best continue the piece, by normalized
// correlation over rays. Mean and gain cancel out, so recolouring does not stop it.
func solveSliderOrbitHeuristic(s Sample) (int, error) {
	bgImg, _, err := decodeDataURLImage(s.RawBackgroundDataURL)
	if err != nil {
		return 0, fmt.Errorf("decode slider_orbit bg: %w", err)
	}
	pieceImg, _, err := decodeDataURLImage(s.RawOverlayDataURL)
	if err != nil {
		return 0, fmt.Errorf("decode slider_orbit piece: %w", err)
	}
	bg := toRGBAImage(bgImg)
	w, h := bg.Rect.Dx(), bg.Rect.Dy()
	track := s.Track
	if track <= 0 {
		track = w - s.PieceSz
	}
	rgbAt := func(x, y float64) [3]float64 {
		px, py := max(0, min(w-1, int(math.Floor(x)))), max(0, min(h-1, int(math.Floor(y))))
		i := bg.PixOffset(px, py)
		return [3]float64{float64(bg.Pix[i]), float64(bg.Pix[i+1]), float64(bg.Pix[i+2])}
	}
	luma := func(c [3]float64) float64 { return 0.299*c[0] + 0.587*c[1] + 0.114*c[2] }

	const rays = 48
	half := float64(s.PieceSz) / 2
	var outline [rays]float64
	var inner [rays][3]float64
	for k := range rays {
		sin, cos := math.Sincos(2 * math.Pi * float64(k) / rays)
		at := func(r float64) color.NRGBA {
			p := pieceImg.Bounds().Min
			return color.NRGBAModel.Convert(pieceImg.At(p.X+int(half+r*cos), p.Y+int(half+r*sin))).(color.NRGBA)
		}
		for r := half - 1; r > 8; r -= 0.25 {
			if at(r).A > 127 {
				outline[k] = r
				break
			}
		}
		for _, r := range [3]float64{9, 11, 13} {
			c := at(r)
			inner[k][0] += float64(c.R) / 3
			inner[k][1] += float64(c.G) / 3
			inner[k][2] += float64(c.B) / 3
		}
	}

	type cand struct {
		x         int
		rim, corr float64
	}
	cands := make([]cand, 0, track)
	for x := 40; x < track-12; x++ {
		u := float64(x) / float64(track)
		om := 1 - u
		cx := om*om*s.OrbitP0[0] + 2*om*u*s.OrbitP1[0] + u*u*s.OrbitP2[0]
		cy := om*om*s.OrbitP0[1] + 2*om*u*s.OrbitP1[1] + u*u*s.OrbitP2[1]
		theta := (s.Theta0 + s.Omega*u) * math.Pi / 180
		c := cand{x: x}
		var outer [rays][3]float64
		for k := range rays {
			sin, cos := math.Sincos(2*math.Pi*float64(k)/rays + theta)
			at := func(r float64) [3]float64 { return rgbAt(cx+r*cos, cy+r*sin) }
			c.rim += luma(at(outline[k]-0.6)) - 0.5*(luma(at(outline[k]-4))+luma(at(outline[k]+4)))
			for _, r := range [3]float64{28, 30, 32} {
				v := at(r)
				for ch := range 3 {
					outer[k][ch] += v[ch] / 3
				}
			}
		}
		for ch := range 3 {
			var mi, mo float64
			for k := range rays {
				mi += inner[k][ch] / rays
				mo += outer[k][ch] / rays
			}
			var io, ii, oo float64
			for k := range rays {
				di, do := inner[k][ch]-mi, outer[k][ch]-mo
				io += di * do
				ii += di * di
				oo += do * do
			}
			c.corr += io / math.Sqrt(ii*oo+1)
		}
		cands = append(cands, c)
	}
	if len(cands) == 0 {
		return track / 2, nil
	}
	slices.SortStableFunc(cands, func(a, b cand) int { return cmp.Compare(b.rim, a.rim) })
	var slots []cand
	for _, c := range cands {
		near := slices.ContainsFunc(slots, func(o cand) bool { return max(c.x-o.x, o.x-c.x) < 30 })
		if !near {
			slots = append(slots, c)
		}
		if len(slots) == 3 {
			break
		}
	}
	best := slots[0]
	for _, c := range slots[1:] {
		if c.corr > best.corr {
			best = c
		}
	}
	return best.x, nil
}

// solveOneTapCVProbe implements classical CV attacks against the 5 Moravec 1-Tap
// challenges using only public rendered images (Sobel gradient peak for hybrid_pop,
// local RMS variance peak for gabor_pop, frame-difference / chroma peak for
// motion and slit_scan, and darkest shadow-patch probe for shadow_anomaly).
func solveOneTapCVProbe(s Sample) ([2]float64, bool) {
	srcURL := s.ImageDataURL
	if (s.Kind == domain.KindMotion || s.Kind == domain.KindSlitScan) && s.MotionMode == "multi" && s.RawBackgroundDataURL != "" {
		srcURL = s.RawBackgroundDataURL
	}
	rawImg, _, err := decodeDataURLImage(srcURL)
	if err != nil {
		return [2]float64{}, false
	}
	img := toRGBAImage(rawImg)
	w, h := s.Width, s.Height
	if w <= 48 || h <= 48 || img.Rect.Dx() < w || img.Rect.Dy() < h {
		return [2]float64{}, false
	}

	switch s.Kind {
	case domain.KindHybridPop:
		// 24×24 Sobel/gradient energy peak probe (hijacked by sharp fine-line decoys).
		best := -1.0
		var bx, by int
		for cy := 24; cy <= h-24; cy += 8 {
			for cx := 24; cx <= w-24; cx += 8 {
				var sum float64
				for dy := -12; dy < 12; dy += 2 {
					for dx := -12; dx < 12; dx += 2 {
						l0 := pixelLuma(img, cx+dx, cy+dy)
						lx := pixelLuma(img, cx+dx+1, cy+dy)
						ly := pixelLuma(img, cx+dx, cy+dy+1)
						sum += math.Abs(l0-lx) + math.Abs(l0-ly)
					}
				}
				if sum > best {
					best = sum
					bx, by = cx, cy
				}
			}
		}
		return [2]float64{float64(bx), float64(by)}, true

	case domain.KindGaborPop:
		// 48×48 local RMS contrast/variance peak probe.
		best := -1.0
		var bx, by int
		for cy := 28; cy <= h-28; cy += 8 {
			for cx := 28; cx <= w-28; cx += 8 {
				var sum, sq float64
				n := 0
				for dy := -20; dy < 20; dy += 2 {
					for dx := -20; dx < 20; dx += 2 {
						v := pixelLuma(img, cx+dx, cy+dy)
						sum += v
						sq += v * v
						n++
					}
				}
				mean := sum / float64(n)
				variance := sq/float64(n) - mean*mean
				if variance > best {
					best = variance
					bx, by = cx, cy
				}
			}
		}
		return [2]float64{float64(bx), float64(by)}, true

	case domain.KindShadowAnomaly:
		// Darkest tabletop patch detector (foiled by 5–6 normal cast shadows).
		best := math.Inf(1)
		var bx, by int
		for cy := h / 2; cy <= h-22; cy += 8 {
			for cx := 28; cx <= w-28; cx += 8 {
				var sum float64
				for dy := -10; dy <= 10; dy += 2 {
					for dx := -10; dx <= 10; dx += 2 {
						sum += pixelLuma(img, cx+dx, cy+dy)
					}
				}
				if sum < best {
					best = sum
					bx, by = cx, cy
				}
			}
		}
		return [2]float64{float64(bx), float64(by)}, true

	case domain.KindMotion, domain.KindSlitScan:
		// If multi-frame sprite is visible, probe 24×24 frame-difference energy;
		// on single-frame screenshot, probe local chroma/saturation peak.
		hasFrame2 := img.Rect.Dy() >= 2*h
		best := -1.0
		var bx, by int
		for cy := 20; cy <= h-20; cy += 8 {
			for cx := 20; cx <= w-20; cx += 8 {
				var sum float64
				for dy := -10; dy <= 10; dy += 2 {
					for dx := -10; dx <= 10; dx += 2 {
						o0 := img.PixOffset(cx+dx, cy+dy)
						r0, g0, b0 := float64(img.Pix[o0]), float64(img.Pix[o0+1]), float64(img.Pix[o0+2])
						if hasFrame2 {
							o1 := img.PixOffset(cx+dx, h+cy+dy)
							sum += math.Abs(r0-float64(img.Pix[o1])) +
								math.Abs(g0-float64(img.Pix[o1+1])) +
								math.Abs(b0-float64(img.Pix[o1+2]))
						} else {
							hi := max(r0, max(g0, b0))
							lo := min(r0, min(g0, b0))
							sum += hi - lo
						}
					}
				}
				if sum > best {
					best = sum
					bx, by = cx, cy
				}
			}
		}
		return [2]float64{float64(bx), float64(by)}, true
	}
	return [2]float64{}, false
}
