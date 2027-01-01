package gestalt

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
)

func TestGenerateGestalt(t *testing.T) {
	seenKanizsa, seenRings := false, false
	for seed := uint64(1); seed <= 30; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 67)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.Width != Width || p.Height != Height || p.Rows != Rows || p.Cols != Cols {
			t.Fatalf("unexpected gestalt dims: %+v", p)
		}
		if len(p.Answer) < 2 || len(p.Answer) > 3 || !slices.IsSorted(p.Answer) {
			t.Fatalf("unexpected gestalt answer: %v", p.Answer)
		}
		if strings.Contains(p.Prompt, "圆环") {
			seenRings = true
		} else {
			seenKanizsa = true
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
	if !seenKanizsa || !seenRings {
		t.Fatalf("expected both Kanizsa and linked-rings sub-modes across 30 seeds: kanizsa=%v rings=%v", seenKanizsa, seenRings)
	}
}

func TestGestaltFast(t *testing.T) {
	r := rand.New(rand.NewPCG(13, 13))
	start := time.Now()
	const n = 10
	for range n {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			t.Fatal(err)
		}
	}
	per := time.Since(start) / n
	t.Logf("gestalt: %v per puzzle", per)
	if per > 35*time.Millisecond {
		t.Fatalf("gestalt too slow: %v", per)
	}
}
