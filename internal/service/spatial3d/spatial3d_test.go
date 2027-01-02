package spatial3d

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

func TestGenerateSpatial3D(t *testing.T) {
	for seed := uint64(1); seed <= 20; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 53)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.Width != Width || p.Height != Height || len(p.Targets) != 2 {
			t.Fatalf("unexpected spatial_3d puzzle: %+v", p)
		}
		if strings.Contains(p.Prompt, "六棱柱") || utf8.RuneCountInString(p.Prompt) > 14 {
			t.Fatalf("seed %d prompt too long or contains retired term (%d runes): %q", seed, utf8.RuneCountInString(p.Prompt), p.Prompt)
		}
		if strings.Contains(p.Prompt, "底座") && !strings.Contains(p.Prompt, "下的底座") {
			t.Fatalf("seed %d stack base clause lacks unambiguous particle: %q", seed, p.Prompt)
		}
		for i, tg := range p.Targets {
			if tg.X < 18 || tg.X > Width-18 || tg.Y < 18 || tg.Y > Height-18 || tg.R < 13 {
				t.Fatalf("seed %d target %d out of bounds: %+v", seed, i, tg)
			}
		}
		if math.Hypot(p.Targets[0].X-p.Targets[1].X, p.Targets[0].Y-p.Targets[1].Y) < 34 {
			t.Fatalf("seed %d targets too close: %+v", seed, p.Targets)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Image, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil || img.Bounds().Dx() != Width || img.Bounds().Dy() != Height {
			t.Fatalf("decode: %v", err)
		}
	}
}

func TestSpatial3DFast(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 11))
	start := time.Now()
	const n = 10
	for range n {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			t.Fatal(err)
		}
	}
	per := time.Since(start) / n
	t.Logf("spatial_3d: %v per puzzle", per)
	if per > 40*time.Millisecond {
		t.Fatalf("spatial_3d too slow: %v", per)
	}
}
