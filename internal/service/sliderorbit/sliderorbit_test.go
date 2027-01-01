package sliderorbit

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
)

func TestGenerateOrbit(t *testing.T) {
	for seed := uint64(1); seed <= 30; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 19)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.AnswerX() < 50 || p.AnswerX() > Track-15 {
			t.Fatalf("seed %d: AnswerX out of range: %.1f", seed, p.AnswerX())
		}
		if math.Abs(p.Omega) < 65 || math.Abs(p.Omega) > 110 {
			t.Fatalf("seed %d: Omega out of [65, 110] range: %.1f", seed, p.Omega)
		}
		if Tolerance != 7.0 {
			t.Fatalf("expected Tolerance=7.0, got %.1f", Tolerance)
		}
		// Ensure quadratic Bézier is genuinely curved (sagitta >= 25 px) and stays inside canvas.
		midX, midY := 0.5*(p.P0[0]+p.P2[0]), 0.5*(p.P0[1]+p.P2[1])
		cx, cy := p.Pos(0.5)
		if sag := math.Hypot(cx-midX, cy-midY); sag < 25 {
			t.Fatalf("seed %d: orbit too flat, sagitta=%.1f", seed, sag)
		}
		for k := 0; k <= 20; k++ {
			x, y := p.Pos(float64(k) / 20)
			if x < PieceSize/2 || x > Width-PieceSize/2 || y < PieceSize/2 || y > Height-PieceSize/2 {
				t.Fatalf("seed %d: orbit center (%.1f, %.1f) clips viewport", seed, x, y)
			}
		}

		bgRaw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Background, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		bgImg, err := jpeg.Decode(bytes.NewReader(bgRaw))
		if err != nil || bgImg.Bounds().Dx() != Width || bgImg.Bounds().Dy() != Height {
			t.Fatalf("bg decode: %v", err)
		}
		pcRaw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(p.Piece, "data:image/png;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		pcImg, err := png.Decode(bytes.NewReader(pcRaw))
		if err != nil || pcImg.Bounds().Dx() != PieceSize || pcImg.Bounds().Dy() != PieceSize {
			t.Fatalf("piece decode: %v", err)
		}
	}
}

func TestGenerateFast(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 7))
	start := time.Now()
	const n = 10
	for range n {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			t.Fatal(err)
		}
	}
	per := time.Since(start) / n
	t.Logf("slider_orbit: %v per puzzle", per)
	if per > 35*time.Millisecond && !raceEnabled {
		t.Fatalf("slider_orbit too slow: %v", per)
	}
}
