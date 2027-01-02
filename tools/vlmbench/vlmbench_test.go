package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/slitscan"
)

var sampleIDPattern = regexp.MustCompile(`Sample ID:\s*([a-z0-9_]+-\d{4})`)

func oracleJSONForSample(t *testing.T, s Sample, rotateViaX bool) string {
	t.Helper()
	switch {
	case s.Kind == domain.KindSlider || s.Kind == domain.KindSliderOrbit:
		b, _ := json.Marshal(map[string]any{"x": s.Truth.TargetX})
		return string(b)
	case s.Kind == domain.KindRotate:
		if rotateViaX {
			b, _ := json.Marshal(map[string]any{"x": s.Truth.AnswerX})
			return string(b)
		}
		b, _ := json.Marshal(map[string]any{"degrees": s.Truth.Angle})
		return string(b)
	case s.Kind == domain.KindJigsaw:
		// Intentionally reverse swap order [B, A] to verify unordered pair scoring.
		b, _ := json.Marshal(map[string]any{"swap": []int{s.Truth.Swap[1], s.Truth.Swap[0]}})
		return string(b)
	case domain.ClickKind(s.Kind):
		clicks := make([][2]float64, len(s.Truth.Targets))
		for i, tg := range s.Truth.Targets {
			clicks[i] = [2]float64{tg.X, tg.Y}
		}
		b, _ := json.Marshal(map[string]any{"clicks": clicks})
		return string(b)
	case domain.GridKind(s.Kind):
		rev := slices.Clone(s.Truth.Cells)
		slices.Reverse(rev)
		b, _ := json.Marshal(map[string]any{"cells": rev})
		return string(b)
	default:
		t.Fatalf("unexpected kind %q", s.Kind)
		return "{}"
	}
}

func TestCorpusGenerationAndScoringAll20Kinds(t *testing.T) {
	if len(domain.InteractiveKinds) != 20 {
		t.Fatalf("expected 20 interactive kinds, got %d", len(domain.InteractiveKinds))
	}

	for _, bg := range []string{domain.BackgroundProcedural, domain.BackgroundPhoto, domain.BackgroundMixed} {
		for _, lang := range []string{"zh-CN", "en"} {
			samples, err := GenerateCorpus(CorpusOptions{
				Kinds:          domain.InteractiveKinds,
				SamplesPerKind: 1,
				BgMode:         bg,
				Lang:           lang,
				Seed:           101,
			})
			if err != nil {
				t.Fatalf("GenerateCorpus(bg=%s, lang=%s): %v", bg, lang, err)
			}
			if len(samples) != 20 {
				t.Fatalf("expected 20 samples, got %d", len(samples))
			}

			for _, s := range samples {
				img, _, err := decodeDataURLImage(s.ImageDataURL)
				if err != nil {
					t.Fatalf("%s (%s/%s) decode image: %v", s.ID, bg, lang, err)
				}
				if img.Bounds().Dx() != s.Width || img.Bounds().Dy() != s.Height {
					t.Fatalf("%s image size %v != %dx%d", s.ID, img.Bounds(), s.Width, s.Height)
				}
				if s.Kind == domain.KindClickIcon || s.Kind == domain.KindMirror || s.Kind == domain.KindSlitScan || s.Kind == domain.KindHybridPop {
					if s.PromptImageDataURL == "" {
						t.Fatalf("%s expected non-empty PromptImageDataURL", s.ID)
					}
					if _, _, err := decodeDataURLImage(s.PromptImageDataURL); err != nil {
						t.Fatalf("%s decode prompt_image: %v", s.ID, err)
					}
				}
				if domain.ClickKind(s.Kind) || domain.GridKind(s.Kind) {
					if strings.TrimSpace(s.Prompt) == "" {
						t.Fatalf("%s expected non-empty prompt for lang=%s", s.ID, lang)
					}
				}

				// Ensure ground truth passes exact scoring.
				rawOracle := oracleJSONForSample(t, s, false)
				pred, err := ParsePrediction(s.Kind, rawOracle)
				if err != nil {
					t.Fatalf("%s ParsePrediction(%s): %v", s.ID, rawOracle, err)
				}
				if ok, detail := ScorePrediction(s, pred, DefaultScoreConfig()); !ok {
					t.Fatalf("%s oracle failed scoring: %s", s.ID, detail)
				}
			}
		}
	}
}

func TestGeometricScoringBoundaries(t *testing.T) {
	cfg := DefaultScoreConfig()

	// 1. Slider: |x - targetX| <= 7 px
	sliderSample := Sample{Kind: domain.KindSlider, Truth: GroundTruth{TargetX: 150}}
	for _, tc := range []struct {
		x    float64
		want bool
	}{
		{150, true},
		{157.0, true},
		{143.0, true},
		{157.1, false},
		{142.9, false},
	} {
		ok, _ := ScorePrediction(sliderSample, Prediction{HasX: true, X: tc.x}, cfg)
		if ok != tc.want {
			t.Errorf("slider x=%.1f: got %v, want %v", tc.x, ok, tc.want)
		}
	}

	// 2. Rotate: shortest circular angular error <= 10 degrees, plus {"x": ...}
	rotSample := Sample{
		Kind:  domain.KindRotate,
		Track: 280,
		Truth: GroundTruth{Angle: 356.0},
	}
	for _, tc := range []struct {
		pred Prediction
		want bool
	}{
		{Prediction{HasDegrees: true, Degrees: 356.0}, true},
		{Prediction{HasDegrees: true, Degrees: 6.0}, true},  // circular wraparound 10 deg
		{Prediction{HasDegrees: true, Degrees: -4.0}, true}, // negative equivalent
		{Prediction{HasDegrees: true, Degrees: 6.2}, false}, // 10.2 deg > 10
		{Prediction{HasX: true, X: 356.0 / 360.0 * 280}, true},
		{Prediction{HasX: true, X: 200.0 / 360.0 * 280}, false},
	} {
		ok, _ := ScorePrediction(rotSample, tc.pred, cfg)
		if ok != tc.want {
			t.Errorf("rotate %+v: got %v, want %v", tc.pred, ok, tc.want)
		}
	}

	// 3. Jigsaw: unordered pair {a, b}
	jigSample := Sample{Kind: domain.KindJigsaw, Rows: 2, Cols: 4, Truth: GroundTruth{Swap: [2]int{2, 6}}}
	for _, tc := range []struct {
		swap []int
		want bool
	}{
		{[]int{2, 6}, true},
		{[]int{6, 2}, true},
		{[]int{2, 5}, false},
		{[]int{2, 2}, false},
	} {
		ok, _ := ScorePrediction(jigSample, Prediction{Swap: tc.swap}, cfg)
		if ok != tc.want {
			t.Errorf("jigsaw %v: got %v, want %v", tc.swap, ok, tc.want)
		}
	}

	// 4. Click: ordered targets with hit radius r + 4
	clickSample := Sample{
		Kind: domain.KindClickShape,
		Truth: GroundTruth{
			Targets: []click.Target{
				{X: 50, Y: 60, R: 14},
				{X: 200, Y: 120, R: 16},
			},
		},
	}
	if ok, _ := ScorePrediction(clickSample, Prediction{Clicks: [][2]float64{{50 + 18.0, 60}, {200, 120 - 20.0}}}, cfg); !ok {
		t.Error("click on exact r+4 boundary should pass")
	}
	if ok, _ := ScorePrediction(clickSample, Prediction{Clicks: [][2]float64{{50 + 18.2, 60}, {200, 120}}}, cfg); ok {
		t.Error("click outside r+4 boundary must fail")
	}
	if ok, _ := ScorePrediction(clickSample, Prediction{Clicks: [][2]float64{{200, 120}, {50, 60}}}, cfg); ok {
		t.Error("click in wrong order must fail")
	}
	if ok, _ := ScorePrediction(clickSample, Prediction{Clicks: [][2]float64{{50, 60}}}, cfg); ok {
		t.Error("click with wrong count must fail")
	}

	// 5. Grid: exact selected cell set match
	gridSample := Sample{
		Kind:  domain.KindGridCount,
		Rows:  3,
		Cols:  3,
		Truth: GroundTruth{Cells: []int{1, 4, 8}},
	}
	if ok, _ := ScorePrediction(gridSample, Prediction{HasCells: true, Cells: []int{8, 1, 4, 1}}, cfg); !ok {
		t.Error("grid matching cell set (unordered/deduped) should pass")
	}
	if ok, _ := ScorePrediction(gridSample, Prediction{HasCells: true, Cells: []int{1, 4}}, cfg); ok {
		t.Error("grid partial subset must fail")
	}
	if ok, _ := ScorePrediction(gridSample, Prediction{HasCells: true, Cells: []int{1, 4, 8, 9}}, cfg); ok {
		t.Error("grid out-of-range cell index must fail")
	}
}

func TestHeuristicProviderEndToEndAndExport(t *testing.T) {
	tmp := t.TempDir()
	exportDir := filepath.Join(tmp, "exported")
	outMD := filepath.Join(tmp, "report.md")
	outJSON := filepath.Join(tmp, "report.json")

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"-provider", "heuristic",
		"-kinds", "all",
		"-samples", "2",
		"-bg", "mixed",
		"-lang", "zh-CN",
		"-seed", "77",
		"-export-dir", exportDir,
		"-out-md", outMD,
		"-out-json", outJSON,
	}, func(string) string { return "" }, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run heuristic exited %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "BotGuard VLM & OCR Benchmark Report") {
		t.Fatalf("unexpected stdout markdown:\n%s", stdout.String())
	}

	// Validate JSON report metrics & Wilson CIs.
	rawReport, err := os.ReadFile(outJSON)
	if err != nil {
		t.Fatalf("read out-json: %v", err)
	}
	var rep Report
	if err := json.Unmarshal(rawReport, &rep); err != nil {
		t.Fatalf("unmarshal report json: %v", err)
	}
	if rep.Aggregate.Attempts != 40 || len(rep.Kinds) != 20 {
		t.Fatalf("unexpected report counts: attempts=%d kinds=%d", rep.Aggregate.Attempts, len(rep.Kinds))
	}
	if rep.Aggregate.ParseErrors != 0 || rep.Aggregate.RequestErrors != 0 {
		t.Fatalf("heuristic had errors: parse=%d req=%d", rep.Aggregate.ParseErrors, rep.Aggregate.RequestErrors)
	}
	seenRanks := make(map[int]bool, 20)
	for _, k := range rep.Kinds {
		if k.CILow < 0 || k.CILow > k.PassRate+1e-9 || k.PassRate > k.CIHigh+1e-9 || k.CIHigh > 1 {
			t.Errorf("%s invalid Wilson CI [%.4f, %.4f] for rate %.4f", k.Kind, k.CILow, k.CIHigh, k.PassRate)
		}
		if k.P50Ms > k.P95Ms+1e-9 {
			t.Errorf("%s p50 %.3f > p95 %.3f", k.Kind, k.P50Ms, k.P95Ms)
		}
		seenRanks[k.EmpiricalRank] = true
	}
	if len(seenRanks) != 20 {
		t.Fatalf("expected 20 distinct empirical ranks 1..20, got %v", seenRanks)
	}

	// Validate -export-dir manifest and image assets (and ensure no answer leakage).
	manifestRaw, err := os.ReadFile(filepath.Join(exportDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	manifestStr := string(manifestRaw)
	for _, forbidden := range []string{`"target_x"`, `"angle"`, `"answer_x"`, `"cells"`} {
		if strings.Contains(manifestStr, forbidden) {
			t.Fatalf("manifest.json leaked ground-truth field %s", forbidden)
		}
	}
	var manifest Manifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatalf("unmarshal manifest.json: %v", err)
	}
	if len(manifest.Samples) != 40 {
		t.Fatalf("expected 40 exported manifest entries, got %d", len(manifest.Samples))
	}
	for _, entry := range manifest.Samples {
		checkImageFile(t, filepath.Join(exportDir, entry.ImageFile), entry.Width, entry.Height)
		if entry.Kind == domain.KindClickIcon || entry.Kind == domain.KindMirror {
			if entry.PromptImageFile == "" {
				t.Fatalf("%s missing prompt_image_file in manifest", entry.ID)
			}
			checkImageFile(t, filepath.Join(exportDir, entry.PromptImageFile), 0, 0)
		}
		if entry.Kind == domain.KindSlider || entry.Kind == domain.KindSliderOrbit || entry.Kind == domain.KindRotate {
			if entry.RawBackgroundFile == "" || entry.RawOverlayFile == "" {
				t.Fatalf("%s missing raw bg/overlay files in manifest", entry.ID)
			}
			checkImageFile(t, filepath.Join(exportDir, entry.RawBackgroundFile), entry.Width, entry.Height)
			checkImageFile(t, filepath.Join(exportDir, entry.RawOverlayFile), 0, 0)
		}
	}
}

func TestMotionSingleVsMultiFrameCorpus(t *testing.T) {
	single, err := GenerateCorpus(CorpusOptions{
		Kinds: []string{domain.KindMotion, domain.KindSlitScan}, SamplesPerKind: 1, BgMode: domain.BackgroundMixed, Lang: "en", Seed: 42, MotionMode: "single",
	})
	if err != nil {
		t.Fatal(err)
	}
	sImg, _, err := decodeDataURLImage(single[0].ImageDataURL)
	if err != nil || sImg.Bounds().Dx() != 192 || sImg.Bounds().Dy() != 120 {
		t.Fatalf("single motion image bounds: %v %v", sImg.Bounds(), err)
	}
	slitSingle, _, err := decodeDataURLImage(single[1].ImageDataURL)
	if err != nil || slitSingle.Bounds().Dx() != slitscan.Width || slitSingle.Bounds().Dy() != slitscan.Height {
		t.Fatalf("single slit_scan image bounds: %v %v", slitSingle.Bounds(), err)
	}
	multi, err := GenerateCorpus(CorpusOptions{
		Kinds: []string{domain.KindMotion, domain.KindSlitScan}, SamplesPerKind: 1, BgMode: domain.BackgroundMixed, Lang: "en", Seed: 42, MotionMode: "multi",
	})
	if err != nil {
		t.Fatal(err)
	}
	mImg, _, err := decodeDataURLImage(multi[0].ImageDataURL)
	if err != nil || mImg.Bounds().Dx() != 192 || mImg.Bounds().Dy() != 120*10 {
		t.Fatalf("multi motion sprite bounds: %v %v", mImg.Bounds(), err)
	}
	slitMulti, _, err := decodeDataURLImage(multi[1].ImageDataURL)
	if err != nil || slitMulti.Bounds().Dx() != slitscan.Width || slitMulti.Bounds().Dy() != slitscan.Height*slitscan.Frames {
		t.Fatalf("multi slit_scan sprite bounds: %v %v", slitMulti.Bounds(), err)
	}
}

func checkImageFile(t *testing.T, path string, wantW, wantH int) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	if wantW > 0 && (img.Bounds().Dx() != wantW || img.Bounds().Dy() != wantH) {
		t.Fatalf("%s dimensions %v != %dx%d", path, img.Bounds(), wantW, wantH)
	}
}

func TestOpenAIProviderOracleFencedAndErrors(t *testing.T) {
	corpus, err := GenerateCorpus(CorpusOptions{
		Kinds:          domain.InteractiveKinds,
		SamplesPerKind: 2,
		BgMode:         domain.BackgroundProcedural,
		Lang:           "en",
		Seed:           555,
	})
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]Sample, len(corpus))
	for _, s := range corpus {
		byID[s.ID] = s
	}

	var reqNum atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-openai-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req openAIChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(req.Messages) != 2 {
			t.Errorf("expected 2 messages, got %d", len(req.Messages))
		}
		partsJSON, _ := json.Marshal(req.Messages[1].Content)
		var parts []openAIContentPart
		_ = json.Unmarshal(partsJSON, &parts)
		if len(parts) < 2 {
			t.Errorf("expected text + image_url parts, got %d", len(parts))
		}
		m := sampleIDPattern.FindStringSubmatch(parts[0].Text)
		if len(m) != 2 {
			t.Errorf("missing Sample ID in prompt: %s", parts[0].Text)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		sample := byID[m[1]]
		wantImages := 1
		if sample.PromptImageDataURL != "" {
			wantImages = 2
		}
		if len(parts)-1 != wantImages {
			t.Errorf("%s expected %d image parts, got %d", sample.ID, wantImages, len(parts)-1)
		}

		n := reqNum.Add(1)
		answer := oracleJSONForSample(t, sample, n%2 == 0)
		// Wrap half of the answers in markdown code fences + prose to test tolerant JSON extraction.
		if n%2 == 0 {
			answer = "Here is the puzzle solution:\n```json\n" + answer + "\n```\n"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": answer}},
			},
			"usage": map[string]any{
				"prompt_tokens":     1000,
				"completion_tokens": 50,
			},
		})
	}))
	defer srv.Close()

	solver, err := buildSolver(ProviderOpenAI, srv.URL+"/v1", "qwen2.5-vl-72b", 555, 5e9, func(k string) string {
		if k == "VLMBENCH_API_KEY" {
			return "test-openai-key"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}

	rep := Evaluate(context.Background(), solver, corpus, domain.InteractiveKinds, Report{
		BgMode:         domain.BackgroundProcedural,
		Lang:           "en",
		Seed:           555,
		SamplesPerKind: 2,
	}, EvalConfig{
		Concurrency:     4,
		InputCostPer1M:  2.50,
		OutputCostPer1M: 10.00,
		Score:           DefaultScoreConfig(),
	})

	if rep.Aggregate.Attempts != 40 || rep.Aggregate.Passed != 40 || rep.Aggregate.PassRate != 1.0 {
		t.Fatalf("expected 40/40 oracle pass across all 20 kinds, got %d/%d (parseErr=%d, reqErr=%d)",
			rep.Aggregate.Passed, rep.Aggregate.Attempts, rep.Aggregate.ParseErrors, rep.Aggregate.RequestErrors)
	}
	if rep.Aggregate.InputTokens != 40_000 || rep.Aggregate.OutputTokens != 2_000 {
		t.Fatalf("unexpected token totals: in=%d out=%d", rep.Aggregate.InputTokens, rep.Aggregate.OutputTokens)
	}
	// Each call costs (1000/1e6)*2.50 + (50/1e6)*10.00 = $0.003 -> 1,000 passes = $3.00.
	if rep.Aggregate.CostPer1KPasses == nil || math.Abs(*rep.Aggregate.CostPer1KPasses-3.0) > 1e-6 {
		t.Fatalf("expected cost_per_1k_passes=$3.00, got %v", rep.Aggregate.CostPer1KPasses)
	}

	// Verify malformed JSON, HTTP 429, and HTTP 500 handling.
	var errTurn atomic.Int64
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch errTurn.Add(1) {
		case 1:
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate limit exceeded"}`))
		case 2:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"upstream crash"}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"I cannot solve this puzzle."}}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`))
		}
	}))
	defer errSrv.Close()

	errSolver := &OpenAISolver{BaseURL: errSrv.URL, ModelName: "mock", Client: errSrv.Client()}
	errRep := Evaluate(context.Background(), errSolver, corpus[:3], []string{corpus[0].Kind, corpus[2].Kind}, Report{}, EvalConfig{Concurrency: 1})
	if errRep.Aggregate.RequestErrors != 2 || errRep.Aggregate.ParseErrors != 1 || errRep.Aggregate.Passed != 0 {
		t.Fatalf("unexpected error accounting: %+v", errRep.Aggregate)
	}
	if errRep.Aggregate.CostPer1KPasses != nil {
		t.Fatalf("expected nil CostPer1KPasses when passed==0, got %v", *errRep.Aggregate.CostPer1KPasses)
	}
	if _, err := FormatJSON(errRep); err != nil {
		t.Fatalf("FormatJSON with 0 passes must succeed without NaN/Inf: %v", err)
	}
}

func TestGeminiProviderOracleFencedAndErrors(t *testing.T) {
	corpus, err := GenerateCorpus(CorpusOptions{
		Kinds:          domain.InteractiveKinds,
		SamplesPerKind: 1,
		BgMode:         domain.BackgroundPhoto,
		Lang:           "zh-CN",
		Seed:           888,
	})
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]Sample, len(corpus))
	for _, s := range corpus {
		byID[s.ID] = s
	}

	var callCount atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models/gemini-2.5-flash:generateContent" {
			t.Errorf("unexpected gemini path: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("x-goog-api-key") != "test-gemini-key" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var req geminiGenerateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.GenerationConfig.ResponseMimeType != "application/json" {
			t.Errorf("expected responseMimeType=application/json, got %q", req.GenerationConfig.ResponseMimeType)
		}
		if len(req.Contents) != 1 || len(req.Contents[0].Parts) < 2 {
			t.Errorf("unexpected gemini contents structure")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		parts := req.Contents[0].Parts
		m := sampleIDPattern.FindStringSubmatch(parts[0].Text)
		if len(m) != 2 {
			t.Errorf("missing Sample ID in gemini prompt")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		sample := byID[m[1]]
		for i := 1; i < len(parts); i++ {
			if parts[i].InlineData == nil || parts[i].InlineData.MimeType == "" {
				t.Errorf("%s part %d missing inlineData", sample.ID, i)
				continue
			}
			rawImg, err := base64.StdEncoding.DecodeString(parts[i].InlineData.Data)
			if err != nil {
				t.Errorf("%s part %d invalid base64: %v", sample.ID, i, err)
				continue
			}
			if _, _, err := image.Decode(bytes.NewReader(rawImg)); err != nil {
				t.Errorf("%s part %d invalid image bytes: %v", sample.ID, i, err)
			}
		}

		n := callCount.Add(1)
		ans := oracleJSONForSample(t, sample, false)
		if n%3 == 0 {
			ans = "```json\n" + ans + "\n```"
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"candidates":[{"content":{"parts":[{"text":%q}]}}],"usageMetadata":{"promptTokenCount":800,"candidatesTokenCount":40}}`, ans)
	}))
	defer srv.Close()

	solver, err := buildSolver(ProviderGemini, srv.URL, "gemini-2.5-flash", 888, 5e9, func(k string) string {
		if k == "GEMINI_API_KEY" {
			return "test-gemini-key"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}

	rep := Evaluate(context.Background(), solver, corpus, domain.InteractiveKinds, Report{
		BgMode:         domain.BackgroundPhoto,
		Lang:           "zh-CN",
		Seed:           888,
		SamplesPerKind: 1,
	}, EvalConfig{
		Concurrency:     3,
		InputCostPer1M:  0.30,
		OutputCostPer1M: 2.50,
		Score:           DefaultScoreConfig(),
	})
	if rep.Aggregate.Attempts != 20 || rep.Aggregate.Passed != 20 || rep.Aggregate.PassRate != 1.0 {
		t.Fatalf("expected 20/20 gemini oracle pass, got %d/%d (parseErr=%d, reqErr=%d)",
			rep.Aggregate.Passed, rep.Aggregate.Attempts, rep.Aggregate.ParseErrors, rep.Aggregate.RequestErrors)
	}
	if rep.Aggregate.InputTokens != 16_000 || rep.Aggregate.OutputTokens != 800 {
		t.Fatalf("unexpected gemini tokens: in=%d out=%d", rep.Aggregate.InputTokens, rep.Aggregate.OutputTokens)
	}

	// Test Gemini 429, 500, and malformed JSON handling.
	var turn atomic.Int64
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch turn.Add(1) {
		case 1:
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"message":"RESOURCE_EXHAUSTED"}}`))
		case 2:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":500,"message":"INTERNAL"}}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"wrong_key\": 123}"}]}}],"usageMetadata":{"promptTokenCount":50,"candidatesTokenCount":8}}`))
		}
	}))
	defer errSrv.Close()

	errSolver := &GeminiSolver{BaseURL: errSrv.URL, ModelName: "gemini-2.5-flash", APIKey: "k", Client: errSrv.Client()}
	errRep := Evaluate(context.Background(), errSolver, corpus[:3], []string{corpus[0].Kind, corpus[1].Kind, corpus[2].Kind}, Report{}, EvalConfig{Concurrency: 1})
	if errRep.Aggregate.RequestErrors != 2 || errRep.Aggregate.ParseErrors != 1 || errRep.Aggregate.Passed != 0 {
		t.Fatalf("unexpected gemini error accounting: %+v", errRep.Aggregate)
	}
}

func TestCLIFlagAndEnvValidation(t *testing.T) {
	emptyEnv := func(string) string { return "" }
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"unknown kind", []string{"-kinds", "slider,not_a_kind"}},
		{"unknown bg", []string{"-bg", "neon"}},
		{"unknown lang", []string{"-lang", "fr-FR"}},
		{"unknown provider", []string{"-provider", "anthropic"}},
		{"openai missing key on default url", []string{"-provider", "openai"}},
		{"gemini missing key on default url", []string{"-provider", "gemini"}},
		{"zero concurrency", []string{"-concurrency", "0"}},
		{"negative cost", []string{"-input-cost-per-1m", "-1"}},
		{"positional arg", []string{"extra"}},
	} {
		var out, errBuf bytes.Buffer
		code := run(context.Background(), tc.args, emptyEnv, &out, &errBuf)
		if code == 0 {
			t.Errorf("%s: expected non-zero exit code for args %v", tc.name, tc.args)
		}
	}
}

func TestCompositeRotatedOverlayNRGBANoDoublePremultiply(t *testing.T) {
	bg := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for i := 3; i < len(bg.Pix); i += 4 {
		bg.Pix[i] = 255
	}
	var bgBuf bytes.Buffer
	if err := png.Encode(&bgBuf, bg); err != nil {
		t.Fatal(err)
	}
	bgURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(bgBuf.Bytes())

	ov := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			ov.SetNRGBA(x, y, color.NRGBA{R: 240, G: 240, B: 240, A: 128})
		}
	}
	var ovBuf bytes.Buffer
	if err := png.Encode(&ovBuf, ov); err != nil {
		t.Fatal(err)
	}
	ovURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(ovBuf.Bytes())

	outURL, err := compositeRotatedOverlay(bgURL, ovURL, 8, 8, 0)
	if err != nil {
		t.Fatal(err)
	}
	outImg, _, err := decodeDataURLImage(outURL)
	if err != nil {
		t.Fatal(err)
	}
	r, _, _, _ := outImg.At(8, 8).RGBA()
	got8 := int(r >> 8)
	// Straight-alpha 240 at alpha 128/255 (~0.502) over black (0) must yield ~120, not ~60.
	if got8 < 115 || got8 > 125 {
		t.Fatalf("expected ~120 composited channel value (no double premultiplication), got %d", got8)
	}
}
