package spatial

import (
	"encoding/base64"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// Every question names a unique shape whose neighbour in that direction is
// exactly the target.
func TestQuestionsAreUnambiguous(t *testing.T) {
	for seed := uint64(1); seed <= 200; seed++ {
		r := rand.New(rand.NewPCG(seed, 3))
		objs := layout(r)
		seen := map[[2]int]bool{}
		for _, o := range objs {
			if seen[[2]int{o.col, o.row}] {
				t.Fatal("two shapes in one cell")
			}
			seen[[2]int{o.col, o.row}] = true
		}
		for _, q := range questions(objs) {
			a, b := objs[q.anchor], objs[q.target]
			if b.col-a.col != q.dir.dc || b.row-a.row != q.dir.dr {
				t.Fatalf("seed %d: %s is not %s of %s", seed, b.name(prompt.ZhCN), q.dir.name[prompt.ZhCN], a.name(prompt.ZhCN))
			}
			n := 0
			for _, o := range objs {
				if o.name(prompt.ZhCN) == a.name(prompt.ZhCN) {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("seed %d: %s is not unique", seed, a.name(prompt.ZhCN))
			}
		}
	}
}

func TestGenerate(t *testing.T) {
	variants := map[string]bool{}
	for seed := uint64(1); seed <= 120; seed++ {
		p, err := Generate(rand.New(rand.NewPCG(seed, 9)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Targets) != 2 {
			t.Fatalf("seed %d: got %d targets", seed, len(p.Targets))
		}
		for _, lang := range prompt.Langs {
			if p.Prompts[lang] == "" {
				t.Fatalf("seed %d: empty %s prompt", seed, lang)
			}
		}
		for _, c := range p.Prompts[prompt.En] {
			if unicode.Is(unicode.Han, c) {
				t.Fatalf("seed %d: English prompt %q contains Han", seed, p.Prompts[prompt.En])
			}
		}
		if utf8.RuneCountInString(p.Prompt) > 11 {
			t.Fatalf("seed %d: spatial prompt %q exceeds 11 runes (%d)", seed, p.Prompt, utf8.RuneCountInString(p.Prompt))
		}
		switch {
		case strings.HasPrefix(p.Prompt, "点：") && strings.Contains(p.Prompt, "→"):
			variants["v0"] = true
		case strings.HasPrefix(p.Prompt, "先") && strings.Contains(p.Prompt, "→再"):
			variants["v1"] = true
		case strings.HasPrefix(p.Prompt, "按序") && strings.Contains(p.Prompt, "→"):
			variants["v2"] = true
		case strings.HasPrefix(p.Prompt, "依次") && strings.Contains(p.Prompt, "→"):
			variants["v3"] = true
		default:
			t.Fatalf("seed %d: unexpected prompt %q", seed, p.Prompt)
		}
	}
	if len(variants) != 4 {
		t.Fatalf("expected all 4 spatial prompt variants, got %v", variants)
	}
	if dir := os.Getenv("KIND_SAMPLE_DIR"); dir != "" {
		p, _ := Generate(rand.New(rand.NewPCG(7, 7)), imagegen.Source{})
		b, _ := base64.StdEncoding.DecodeString(p.Image[strings.Index(p.Image, ",")+1:])
		_ = os.WriteFile(dir+"/spatial.jpg", b, 0o644)
		_ = os.WriteFile(dir+"/spatial.txt", []byte(p.Prompt), 0o644)
	}
}

func BenchmarkGenerate(b *testing.B) {
	r := rand.New(rand.NewPCG(7, 9))
	for b.Loop() {
		if _, err := Generate(r, imagegen.Source{}); err != nil {
			b.Fatal(err)
		}
	}
}
