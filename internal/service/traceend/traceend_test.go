package traceend

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
)

func TestGenerateTraceEnd(t *testing.T) {
	for seed := uint64(1); seed <= 25; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 41)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.Width != Width || p.Height != Height || len(p.Targets) != 2 {
			t.Fatalf("unexpected trace_end puzzle: %+v", p)
		}
		if math.Hypot(p.Targets[0].X-p.Targets[1].X, p.Targets[0].Y-p.Targets[1].Y) < 30 {
			t.Fatalf("seed %d: targets overlap: %+v", seed, p.Targets)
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

func TestTraceEndFast(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 9))
	start := time.Now()
	const n = 10
	for range n {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			t.Fatal(err)
		}
	}
	per := time.Since(start) / n
	t.Logf("trace_end: %v per puzzle", per)
	if per > 35*time.Millisecond && !raceEnabled {
		t.Fatalf("trace_end too slow: %v", per)
	}
}
