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
	for seed := uint64(1); seed <= 25; seed++ {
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
		if tg.X < 20 || tg.X > Width-20 || tg.Y < 35 || tg.Y > Height-15 {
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
	}
}

func TestShadowAnomalyFast(t *testing.T) {
	r := rand.New(rand.NewPCG(23, 23))
	start := time.Now()
	const n = 20
	for range n {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			t.Fatal(err)
		}
	}
	per := time.Since(start) / n
	t.Logf("shadow_anomaly: %v per puzzle", per)
	if per > 12*time.Millisecond && !raceEnabled {
		t.Fatalf("shadow_anomaly too slow: %v", per)
	}
}
