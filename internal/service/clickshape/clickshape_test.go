package clickshape

import (
	"bytes"
	"encoding/base64"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"unicode"

	"github.com/dkeepersun/BotGuard/internal/service/click"
)

func seeded(n uint64) *rand.Rand {
	var seed [32]byte
	seed[0], seed[1] = byte(n), byte(n>>8)
	return rand.New(rand.NewChaCha8(seed))
}

func TestGenerate(t *testing.T) {
	a, err := Generate(seeded(1), imagegen.Source{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Generate(seeded(1), imagegen.Source{})
	if a.Prompt != b.Prompt || a.Image != b.Image {
		t.Fatal("same seed must give the same puzzle")
	}
	variants := map[string]bool{}
	for i := uint64(0); i < 300; i++ {
		p, err := Generate(seeded(i), imagegen.Source{})
		if err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
		n := len(p.Targets)
		sepCount := strings.Count(p.Prompt, "、")
		if strings.Contains(p.Prompt, " → ") {
			sepCount = strings.Count(p.Prompt, " → ")
		}
		if n < 2 || n > 3 || sepCount != n-1 {
			t.Fatalf("seed %d: %d targets, prompt %q", i, n, p.Prompt)
		}
		for _, lang := range prompt.Langs {
			if p.Prompts[lang] == "" {
				t.Fatalf("seed %d: empty %s prompt", i, lang)
			}
		}
		for _, c := range p.Prompts[prompt.En] {
			if unicode.Is(unicode.Han, c) {
				t.Fatalf("seed %d: English prompt %q contains Han", i, p.Prompts[prompt.En])
			}
		}
		switch {
		case strings.HasPrefix(p.Prompt, "依次点："):
			variants["v0"] = true
		case strings.HasPrefix(p.Prompt, "按序点："):
			variants["v1"] = true
		case strings.HasPrefix(p.Prompt, "请点击："):
			variants["v2"] = true
		case strings.HasPrefix(p.Prompt, "点选："):
			variants["v3"] = true
		default:
			t.Fatalf("seed %d: unexpected prompt %q", i, p.Prompt)
		}
		for j, tg := range p.Targets {
			if tg.X-tg.R < 0 || tg.Y-tg.R < 0 || tg.X+tg.R > Width || tg.Y+tg.R > Height {
				t.Fatalf("seed %d: target outside image", i)
			}
			if click.Overlaps(append(append([]click.Target{}, p.Targets[:j]...), p.Targets[j+1:]...), tg.X, tg.Y, tg.R, 0) {
				t.Fatalf("seed %d: overlapping targets", i)
			}
		}
	}
	if len(variants) != 4 {
		t.Fatalf("expected all 4 clickshape prompt variants, got %v", variants)
	}
	raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(a.Image, "data:image/jpeg;base64,"))
	if img, err := jpeg.Decode(bytes.NewReader(raw)); err != nil || img.Bounds().Dx() != Width {
		t.Fatalf("image: %v", err)
	}
}

// Every description must point at exactly one object, or a human cannot
// answer either.
func TestDescriptionsAreUnique(t *testing.T) {
	for i := uint64(0); i < 300; i++ {
		r := seeded(i)
		objs := plan(r)
		if !place(r, objs) {
			continue
		}
		for j := range objs {
			for _, d := range unique(objs, j) {
				// Unique in every language, not only the one compared.
				for _, lang := range prompt.Langs {
					matches := 0
					for _, o := range objs {
						for _, e := range o.desc() {
							if e[lang] == d[lang] {
								matches++
							}
						}
					}
					if matches != 1 {
						t.Fatalf("seed %d: %q matches %d objects", i, d[lang], matches)
					}
				}
			}
		}
	}
}

func TestNearMissDecoys(t *testing.T) {
	for i := uint64(0); i < 200; i++ {
		objs := plan(seeded(i))
		if objs[0].kind != dice || objs[1].kind != dice || objs[1].dots != objs[0].dots+1 {
			t.Fatalf("seed %d dice pair: %+v %+v", i, objs[0], objs[1])
		}
		hasPent, hasHex := false, false
		for _, o := range objs {
			if o.kind == dice && (o.dots < 1 || o.dots > 4) {
				t.Fatalf("seed %d dice dots %d outside subitizing 1..4", i, o.dots)
			}
			if o.kind == pentagon {
				hasPent = true
			}
			if o.kind == hexagon {
				hasHex = true
			}
		}
		if hasPent && hasHex {
			t.Fatalf("seed %d placed pentagon and hexagon together", i)
		}
		r := seeded(i + 500)
		if place(r, objs) {
			maxSmall, minBig := 0.0, math.Inf(1)
			for _, o := range objs {
				if o.kind == dice {
					if math.Abs(o.rot) > 15.0*math.Pi/180.0+1e-6 {
						t.Fatalf("seed %d: dice rotation %.2f° exceeds ±15°", i, o.rot*180/math.Pi)
					}
					continue
				}
				if o.big {
					minBig = math.Min(minBig, o.r)
				} else {
					maxSmall = math.Max(maxSmall, o.r)
				}
			}
			if maxSmall > 0 && minBig < math.Inf(1) && minBig/maxSmall < 1.65 {
				t.Fatalf("seed %d: big/small radius ratio %.3f < 1.65", i, minBig/maxSmall)
			}
		}
	}
}

func BenchmarkGenerate(b *testing.B) {
	r := seeded(9)
	for b.Loop() {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			b.Fatal(err)
		}
	}
}
