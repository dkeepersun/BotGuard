package shadowanomaly

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
)

func TestGenerateShadowAnomaly(t *testing.T) {
	centerPriorHits := 0
	const trials = 50
	for seed := uint64(1); seed <= trials; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 83)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.Width != Width || p.Height != Height || len(p.Targets) != 1 || p.Frames != 0 {
			t.Fatalf("seed %d: unexpected metadata %+v", seed, p)
		}
		if utf8.RuneCountInString(p.Prompt) > 9 {
			t.Fatalf("seed %d: prompt too long (%d runes): %q", seed, utf8.RuneCountInString(p.Prompt), p.Prompt)
		}
		tg := p.Targets[0]
		if tg.X < 18 || tg.X > Width-18 || tg.Y < 32 || tg.Y > Height-14 {
			t.Fatalf("seed %d: target out of bounds %+v", seed, tg)
		}

		// Verify shadow azimuth offset on buildScene is strictly 135°..180°.
		sunPos := vec3{2.1, 2.1, 1.4}
		solids, ok := buildScene(rand.New(rand.NewPCG(seed, 91)), sunPos)
		if ok {
			trueL := vNorm(vSub(sunPos, vec3{solids[0].center.x, 0, solids[0].center.z}))
			txz := math.Hypot(trueL.x, trueL.z)
			sxz := math.Hypot(solids[0].shadDir.x, solids[0].shadDir.z)
			cosAz := (trueL.x*solids[0].shadDir.x + trueL.z*solids[0].shadDir.z) / (txz * sxz)
			deg := math.Acos(math.Max(-1, math.Min(1, cosAz))) * 180 / math.Pi
			if deg < 134.5 || deg > 180.5 {
				t.Fatalf("seed %d: anomalous shadow azimuth %.1f° outside [135°, 180°]", seed, deg)
			}
		}

		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Image, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil || img.Bounds().Dx() != Width || img.Bounds().Dy() != Height {
			t.Fatalf("seed %d: decode err=%v", seed, err)
		}

		// Verify zero center-placement bias: clicking the most central colorful
		// object must stay near the ~1/6.5 (~15%) uniform 6-7 object baseline.
		bestDist := 1e9
		var cxBest, cyBest float64
		for y := 55; y < Height-18; y += 4 {
			for x := 24; x < Width-24; x += 4 {
				var satSum float64
				for dy := -4; dy <= 4; dy += 4 {
					for dx := -4; dx <= 4; dx += 4 {
						r0, g0, b0, _ := img.At(x+dx, y+dy).RGBA()
						rf, gf, bf := float64(r0>>8), float64(g0>>8), float64(b0>>8)
						satSum += max(rf, max(gf, bf)) - min(rf, min(gf, bf))
					}
				}
				if satSum/9.0 >= 55 {
					if d := math.Hypot(float64(x)-160, float64(y)-128); d < bestDist {
						bestDist = d
						cxBest, cyBest = float64(x), float64(y)
					}
				}
			}
		}
		if math.Hypot(cxBest-tg.X, cyBest-tg.Y) <= tg.R+4 {
			centerPriorHits++
		}
	}
	t.Logf("shadow_anomaly center-most object prior: %d/%d", centerPriorHits, trials)
	if centerPriorHits > 12 {
		t.Fatalf("target exhibits center-placement bias: %d/%d (expected <= 12)", centerPriorHits, trials)
	}
}

func TestShadowAnomalyFast(t *testing.T) {
	r := rand.New(rand.NewPCG(23, 23))
	best := time.Hour
	for range 3 {
		start := time.Now()
		const n = 20
		for range n {
			if _, err := Generate(r, imagegen.Source{}); err != nil {
				t.Fatal(err)
			}
		}
		if per := time.Since(start) / n; per < best {
			best = per
		}
	}
	t.Logf("shadow_anomaly: %v per puzzle", best)
	// The limit leaves room for shared CI runners, about 2-4x slower than a laptop.
	if best > 35*time.Millisecond && !raceEnabled {
		t.Fatalf("shadow_anomaly too slow: %v", best)
	}
}

func TestShadowAnomaly300SeedsVisibilityAndSidewaysProjection(t *testing.T) {
	for seed := uint64(1); seed <= 300; seed++ {
		p, uniqueFakePx, err := generateWithStats(rand.New(rand.NewPCG(seed, 2027)), imagegen.Source{})
		if err != nil {
			t.Fatalf("seed %d: Generate failed: %v", seed, err)
		}
		if uniqueFakePx < 115 {
			t.Fatalf("seed %d: uniqueFakePx=%d < 115 (fake shadow occluded or hidden)", seed, uniqueFakePx)
		}
		if p.Targets[0].R < 16 || p.Targets[0].R > 25 {
			t.Fatalf("seed %d: unexpected target radius %.2f", seed, p.Targets[0].R)
		}

		sunPos := vec3{2.1, 2.1, 1.4}
		if solids, ok := buildScene(rand.New(rand.NewPCG(seed, 4099)), sunPos); ok {
			castX, castZ := -solids[0].shadDir.x, -solids[0].shadDir.z
			vx, vz := solids[0].center.x-cameraEye.x, solids[0].center.z-cameraEye.z
			cosView := (castX*vx + castZ*vz) / (math.Hypot(castX, castZ) * math.Hypot(vx, vz))
			angDeg := math.Acos(math.Max(-1, math.Min(1, cosView))) * 180 / math.Pi
			if angDeg < 33.9 {
				t.Fatalf("seed %d: fake shadow horizontal angle from camera sightline %.2f° < 34°", seed, angDeg)
			}
		}
	}
}
