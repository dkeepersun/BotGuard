package hybridpop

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

func TestGenerateHybridPop(t *testing.T) {
	sobelHits := 0
	const trials = 30
	for seed := uint64(1); seed <= trials; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 101)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.Width != Width || p.Height != Height || len(p.Targets) != 1 {
			t.Fatalf("seed %d: unexpected metadata %+v", seed, p)
		}
		if utf8.RuneCountInString(p.Prompt) > 9 {
			t.Fatalf("seed %d: prompt too long (%d runes): %q", seed, utf8.RuneCountInString(p.Prompt), p.Prompt)
		}
		if !strings.HasPrefix(p.PromptImage, "data:image/png;base64,") {
			t.Fatalf("seed %d: missing PromptImage", seed)
		}
		tg := p.Targets[0]
		hitFrac := math.Pi * tg.R * tg.R / float64(Width*Height)
		if hitFrac > 0.055 {
			t.Fatalf("seed %d: blind-guess area %.4f too large", seed, hitFrac)
		}

		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Image, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil || img.Bounds().Dx() != Width || img.Bounds().Dy() != Height {
			t.Fatalf("seed %d: decode err=%v", seed, err)
		}

		// Verify high-frequency edge hijacking: a 24×24 peak Sobel/gradient window
		// solver should be hijacked by the sharp wireframe decoys rather than the
		// smooth low-frequency giant target (>90% failure rate).
		bestScore := -1.0
		var bestX, bestY float64
		for cy := 24; cy <= Height-24; cy += 8 {
			for cx := 24; cx <= Width-24; cx += 8 {
				var sum float64
				for dy := -12; dy < 12; dy += 2 {
					for dx := -12; dx < 12; dx += 2 {
						r0, g0, b0, _ := img.At(cx+dx, cy+dy).RGBA()
						rx, gx, bx, _ := img.At(cx+dx+1, cy+dy).RGBA()
						ry, gy, by, _ := img.At(cx+dx, cy+dy+1).RGBA()
						l0 := 0.299*float64(r0>>8) + 0.587*float64(g0>>8) + 0.114*float64(b0>>8)
						lx := 0.299*float64(rx>>8) + 0.587*float64(gx>>8) + 0.114*float64(bx>>8)
						ly := 0.299*float64(ry>>8) + 0.587*float64(gy>>8) + 0.114*float64(by>>8)
						sum += math.Abs(l0-lx) + math.Abs(l0-ly)
					}
				}
				if sum > bestScore {
					bestScore = sum
					bestX, bestY = float64(cx), float64(cy)
				}
			}
		}
		if math.Hypot(bestX-tg.X, bestY-tg.Y) <= tg.R {
			sobelHits++
		}
	}
	if sobelHits > 3 {
		t.Fatalf("Sobel peak gradient solver hit %d/%d puzzles (expected <= 3)", sobelHits, trials)
	}
}

func TestHybridPopFast(t *testing.T) {
	r := rand.New(rand.NewPCG(29, 29))
	start := time.Now()
	const n = 20
	for range n {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			t.Fatal(err)
		}
	}
	per := time.Since(start) / n
	t.Logf("hybrid_pop: %v per puzzle", per)
	if per > 10*time.Millisecond && !raceEnabled {
		t.Fatalf("hybrid_pop too slow: %v", per)
	}
}
