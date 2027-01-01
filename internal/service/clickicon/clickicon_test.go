package clickicon

import (
	"encoding/base64"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"math"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"
)

func TestIconsAreDistinctSilhouettes(t *testing.T) {
	// Sample each icon on a grid; no two may cover nearly the same cells.
	const n = 24
	masks := make([][n * n]bool, len(icons))
	for i, ic := range icons {
		filled := 0
		for y := 0; y < n; y++ {
			for x := 0; x < n; x++ {
				u, v := (float64(x)+0.5)/n*2-1, (float64(y)+0.5)/n*2-1
				masks[i][y*n+x] = ic.shape(u, v)
				if masks[i][y*n+x] {
					filled++
				}
			}
		}
		if filled < n*n/10 || filled > n*n*8/10 {
			t.Errorf("%s fills %d of %d cells", ic.name, filled, n*n)
		}
	}
	for i := range icons {
		for j := i + 1; j < len(icons); j++ {
			same := 0
			for k := range masks[i] {
				if masks[i][k] == masks[j][k] {
					same++
				}
			}
			if same > n*n*92/100 {
				t.Errorf("%s and %s look alike (%d%%)", icons[i].name, icons[j].name, same*100/(n*n))
			}
		}
	}
}

func TestGenerate(t *testing.T) {
	// Timed as the fastest of five batches of four, so a CI runner busy with
	// other packages' tests does not fail it.
	per := time.Duration(math.MaxInt64)
	start := time.Now()
	for seed := uint64(1); seed <= 20; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 11)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Targets) < 2 || len(p.Targets) > 3 || !strings.HasPrefix(p.PromptImage, "data:image/png;base64,") {
			t.Fatalf("%+v", p.Targets)
		}
		if seed%4 == 0 {
			per = min(per, time.Since(start)/4)
			start = time.Now()
		}
	}
	if per > 50*time.Millisecond && !raceEnabled {
		t.Fatalf("too slow: %v", per)
	}
	if dir := os.Getenv("KIND_SAMPLE_DIR"); dir != "" {
		p, _ := Generate(rand.New(rand.NewPCG(5, 5)), imagegen.Source{})
		for name, url := range map[string]string{"icon.jpg": p.Image, "icon-prompt.png": p.PromptImage} {
			b, _ := base64.StdEncoding.DecodeString(url[strings.Index(url, ",")+1:])
			_ = os.WriteFile(dir+"/"+name, b, 0o644)
		}
	}
}

func BenchmarkGenerate(b *testing.B) {
	r := rand.New(rand.NewPCG(9, 11))
	for b.Loop() {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			b.Fatal(err)
		}
	}
}

func TestClickIconCentroidAndHitCoverage(t *testing.T) {
	const gridN = 200
	for _, ic := range icons {
		var sx, sy, maxR float64
		var cnt int
		for gy := range gridN {
			y := -1.2 + (float64(gy)+0.5)*(2.4/gridN)
			for gx := range gridN {
				x := -1.2 + (float64(gx)+0.5)*(2.4/gridN)
				if ic.shape(x, y) {
					sx += x
					sy += y
					cnt++
					maxR = max(maxR, math.Hypot(x, y))
				}
			}
		}
		cx, cy := sx/float64(cnt), sy/float64(cnt)
		if math.Hypot(cx, cy) > 0.025 || maxR > 0.95 {
			t.Fatalf("icon %s centroid=(%.3f, %.3f) maxR=%.3f", ic.name, cx, cy, maxR)
		}

		// Even at max CompositeWarped displacement (2.2 px) and min radius r=16,
		// >= 97% of icon pixels fall inside r + 4.0 = 20.0 px.
		const rad = 16.0
		const warp = 2.2
		const hitLim = rad + 4.0
		totalPx, coveredPx := 0, 0
		for py := -24; py <= 24; py++ {
			for px := -24; px <= 24; px++ {
				fx, fy := float64(px)+0.5, float64(py)+0.5
				if ic.shape(fx/rad, fy/rad) {
					totalPx++
					if math.Hypot(fx+warp, fy) <= hitLim {
						coveredPx++
					}
				}
			}
		}
		cov := float64(coveredPx) / float64(max(1, totalPx))
		if cov < 0.97 {
			t.Fatalf("icon %s warped coverage %.3f < 0.97", ic.name, cov)
		}
	}
}
