package clicktext

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
)

func seeded(n uint64) *rand.Rand {
	var seed [32]byte
	seed[0], seed[1] = byte(n), byte(n>>8)
	return rand.New(rand.NewChaCha8(seed))
}

func TestCharset(t *testing.T) {
	seen := map[rune]bool{}
	for _, c := range Chars {
		if seen[c] {
			t.Fatalf("duplicate %q", c)
		}
		seen[c] = true
	}
	for _, c := range "己已巳土士未末人入日曰大太犬天王玉午牛一十口" {
		if seen[c] {
			t.Fatalf("look-alike %q must not be in the charset", c)
		}
	}
	if _, err := loadAtlas(); err != nil {
		t.Fatal(err)
	}
}

func extractTargetRunes(s string) []rune {
	// Variants format targets after "：", "图中的 ", or inside 「…」.
	if strings.Contains(s, "「") {
		var out []rune
		for _, part := range strings.Split(s, "「")[1:] {
			r := []rune(strings.TrimSuffix(part, "」"))
			if len(r) == 1 {
				out = append(out, r[0])
			}
		}
		return out
	}
	body := s
	if _, after, ok := strings.Cut(s, "："); ok {
		body = after
	} else if _, after, ok := strings.Cut(s, "图中的 "); ok {
		body = after
	}
	sep := "、"
	if strings.Contains(body, " → ") {
		sep = " → "
	} else if strings.Contains(body, "→") {
		sep = "→"
	}
	var out []rune
	for _, part := range strings.Split(body, sep) {
		r := []rune(part)
		if len(r) == 1 {
			out = append(out, r[0])
		}
	}
	return out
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
	for i := uint64(0); i < 200; i++ {
		p, err := Generate(seeded(i), imagegen.Source{})
		if err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
		for _, lang := range prompt.Langs {
			if p.Prompts[lang] == "" {
				t.Fatalf("seed %d: empty %s prompt", i, lang)
			}
		}
		switch {
		case strings.HasPrefix(p.Prompt, "依次点：") && strings.Contains(p.Prompt, "、"):
			variants["v0"] = true
		case strings.HasPrefix(p.Prompt, "按序点："):
			variants["v1"] = true
		case strings.HasPrefix(p.Prompt, "顺次点："):
			variants["v2"] = true
		case strings.HasPrefix(p.Prompt, "依次点：") && strings.Contains(p.Prompt, "→"):
			variants["v3"] = true
		default:
			t.Fatalf("seed %d: unexpected prompt %q", i, p.Prompt)
		}
		if utf8.RuneCountInString(p.Prompt) > 9 {
			t.Fatalf("seed %d: click_text prompt %q exceeds 9 chars", i, p.Prompt)
		}
		words := extractTargetRunes(p.Prompt)
		if len(words) != len(p.Targets) || len(words) < 2 || len(words) > 3 {
			t.Fatalf("seed %d: prompt %q targets %d (parsed %d)", i, p.Prompt, len(p.Targets), len(words))
		}
		for j, w := range words {
			if !strings.ContainsRune(Chars, w) {
				t.Fatalf("seed %d: word %q", i, w)
			}
			tg := p.Targets[j]
			if tg.X-tg.R < 0 || tg.Y-tg.R < 0 || tg.X+tg.R > Width || tg.Y+tg.R > Height {
				t.Fatalf("seed %d: target outside image", i)
			}
			others := append(append([]click.Target{}, p.Targets[:j]...), p.Targets[j+1:]...)
			if click.Overlaps(others, tg.X, tg.Y, tg.R, 0) {
				t.Fatalf("seed %d: overlapping targets", i)
			}
		}
	}
	if len(variants) != 4 {
		t.Fatalf("expected all 4 click_text prompt variants, got %v", variants)
	}
	raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(a.Image, "data:image/jpeg;base64,"))
	if img, err := jpeg.Decode(bytes.NewReader(raw)); err != nil || img.Bounds().Dx() != Width {
		t.Fatalf("image: %v", err)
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

func TestIdiomsAreDrawable(t *testing.T) {
	set := map[rune]bool{}
	for _, c := range Chars {
		set[c] = true
	}
	seenIdiom := map[string]bool{}
	seenRuneSet := map[string]string{}
	for _, idiom := range Idioms {
		if seenIdiom[idiom] {
			t.Errorf("duplicate idiom %q", idiom)
		}
		seenIdiom[idiom] = true
		rs := []rune(idiom)
		if len(rs) != 4 {
			t.Errorf("%q is not four characters", idiom)
			continue
		}
		local := map[rune]bool{}
		for _, c := range rs {
			if !set[c] {
				t.Errorf("%q of %q missing from Chars", c, idiom)
			}
			if local[c] {
				t.Errorf("%q has repeated character %q", idiom, c)
			}
			local[c] = true
		}
		sorted := slices.Clone(rs)
		slices.Sort(sorted)
		key := string(sorted)
		if prev, exists := seenRuneSet[key]; exists {
			t.Errorf("anagram idioms %q and %q would make click_order ambiguous", prev, idiom)
		}
		seenRuneSet[key] = idiom
	}
	if len(Idioms) < 250 {
		t.Fatalf("only %d idioms, want >= 250", len(Idioms))
	}
}

func TestGenerateOrder(t *testing.T) {
	a, err := GenerateOrder(seeded(1), imagegen.Source{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := GenerateOrder(seeded(1), imagegen.Source{})
	if a.Prompt != b.Prompt || a.Image != b.Image {
		t.Fatal("same seed must give the same puzzle")
	}

	variants := map[string]bool{}
	overlappingDecoys := 0
	const total = 400
	for seed := uint64(1); seed <= total; seed++ {
		p, target, displayed, err := generateOrder(seeded(seed), imagegen.Source{})
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if len(p.Targets) != 4 || strings.Contains(p.Prompt, target) || strings.Count(p.Prompt, "_") != 1 || utf8.RuneCountInString(p.Prompt) > 12 {
			t.Fatalf("seed %d: targets=%d prompt=%q target=%q", seed, len(p.Targets), p.Prompt, target)
		}
		for _, lang := range prompt.Langs {
			if p.Prompts[lang] == "" {
				t.Fatalf("seed %d: missing %s prompt", seed, lang)
			}
		}
		for _, c := range p.Prompts[prompt.En] {
			if unicode.Is(unicode.Han, c) {
				t.Fatalf("seed %d: English prompt %q contains Han", seed, p.Prompts[prompt.En])
			}
		}
		variants[p.Prompt] = true

		if len(displayed) < 5 || len(displayed) > 6 {
			t.Fatalf("seed %d: expected 5-6 displayed glyphs, got %d", seed, len(displayed))
		}
		targetRunes := []rune(target)
		if !slices.Equal(displayed[:4], targetRunes) {
			t.Fatalf("seed %d: first 4 displayed %q != target %q", seed, string(displayed[:4]), target)
		}
		seen := map[rune]bool{}
		for _, c := range displayed {
			if seen[c] {
				t.Fatalf("seed %d: duplicate displayed rune %q", seed, c)
			}
			seen[c] = true
		}

		// Unambiguity guarantee: no other idiom in Idioms can be completely
		// formed from the displayed 5-6 characters, and no decoy fills any blank
		// of target to form another idiom.
		if completesOtherIdiom(target, displayed) {
			t.Fatalf("seed %d: displayed runes %q for target %q complete a second idiom", seed, string(displayed), target)
		}
		for _, decoy := range displayed[4:] {
			for bIdx := range 4 {
				if fillsBlankInOtherIdiom(target, bIdx, decoy) {
					t.Fatalf("seed %d: decoy %q fills blank %d of %q to form another idiom", seed, decoy, bIdx, target)
				}
			}
		}

		// Check whether at least one decoy comes from an overlapping idiom.
		fromOverlapping := false
		for _, decoy := range displayed[4:] {
			for _, other := range Idioms {
				if other == target || !strings.ContainsRune(other, decoy) {
					continue
				}
				shared := 0
				for _, tc := range targetRunes {
					if strings.ContainsRune(other, tc) {
						shared++
					}
				}
				if shared >= 1 {
					fromOverlapping = true
					break
				}
			}
		}
		if fromOverlapping {
			overlappingDecoys++
		}
	}
	if len(variants) < 4 {
		t.Fatalf("expected >= 4 click_order prompt variants, got %d", len(variants))
	}
	if overlappingDecoys < total*9/10 {
		t.Fatalf("only %d/%d puzzles drew decoys from overlapping idioms", overlappingDecoys, total)
	}
}
