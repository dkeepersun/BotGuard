// Command vlmbench runs an in-process defensive multimodal VLM & classical CV
// benchmark exclusively against BotGuard's own local Go puzzle generators.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vlmbench", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		provider        = fs.String("provider", ProviderHeuristic, "solver backend: heuristic, openai, or gemini")
		kindsFlag       = fs.String("kinds", "all", "comma-separated interactive kinds or 'all'")
		samples         = fs.Int("samples", 10, "samples per kind")
		bgMode          = fs.String("bg", domain.BackgroundMixed, "background source: procedural, photo, or mixed")
		lang            = fs.String("lang", "zh-CN", "prompt language: zh-CN, zh-TW, or en")
		seed            = fs.Uint64("seed", 42, "deterministic PRNG seed for corpus generation")
		baseURL         = fs.String("base-url", "", "API base URL override (OpenAI-compatible or Gemini REST)")
		model           = fs.String("model", "", "VLM model identifier")
		concurrency     = fs.Int("concurrency", 4, "concurrent solver requests")
		timeout         = fs.Duration("timeout", 30*time.Second, "per-sample solver timeout")
		inCostPer1M     = fs.Float64("input-cost-per-1m", 0, "USD cost per 1,000,000 input tokens")
		outCostPer1M    = fs.Float64("output-cost-per-1m", 0, "USD cost per 1,000,000 output tokens")
		sliderTolerance = fs.Int("slider-tolerance", DefaultSliderTolerance, "slider pixel tolerance")
		rotateTolerance = fs.Float64("rotate-tolerance", DefaultRotateToleranceDeg, "rotate angular tolerance in degrees")
		motionMode      = fs.String("motion-mode", "single", "motion capture mode: single (1-frame screenshot) or multi (full multi-frame sprite sheet)")
		exportDir       = fs.String("export-dir", "", "optional directory to export puzzle PNG/JPEG files + manifest.json")
		outMD           = fs.String("out-md", "", "optional file path to write Markdown report")
		outJSON         = fs.String("out-json", "", "optional file path to write JSON report")
	)

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "vlmbench: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}
	if *concurrency < 1 {
		fmt.Fprintln(stderr, "vlmbench: -concurrency must be >= 1")
		return 2
	}
	if *inCostPer1M < 0 || *outCostPer1M < 0 {
		fmt.Fprintln(stderr, "vlmbench: token costs must be >= 0")
		return 2
	}
	mm := strings.ToLower(strings.TrimSpace(*motionMode))
	if mm != "single" && mm != "multi" {
		fmt.Fprintf(stderr, "vlmbench: invalid -motion-mode %q (valid: single, multi)\n", *motionMode)
		return 2
	}

	kinds, err := ParseKinds(*kindsFlag)
	if err != nil {
		fmt.Fprintf(stderr, "vlmbench: %v\n", err)
		return 2
	}
	normLang, err := NormalizeLang(*lang)
	if err != nil {
		fmt.Fprintf(stderr, "vlmbench: %v\n", err)
		return 2
	}

	solver, err := buildSolver(*provider, *baseURL, *model, *seed, *timeout, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "vlmbench: %v\n", err)
		return 2
	}

	corpus, err := GenerateCorpus(CorpusOptions{
		Kinds:          kinds,
		SamplesPerKind: *samples,
		BgMode:         *bgMode,
		Lang:           normLang,
		Seed:           *seed,
		MotionMode:     mm,
	})
	if err != nil {
		fmt.Fprintf(stderr, "vlmbench: %v\n", err)
		return 1
	}

	if strings.TrimSpace(*exportDir) != "" {
		if _, err := ExportCorpus(strings.TrimSpace(*exportDir), corpus); err != nil {
			fmt.Fprintf(stderr, "vlmbench: export corpus: %v\n", err)
			return 1
		}
	}

	rep := Evaluate(ctx, solver, corpus, kinds, Report{
		BgMode:         *bgMode,
		Lang:           normLang,
		Seed:           *seed,
		SamplesPerKind: *samples,
	}, EvalConfig{
		Concurrency:     *concurrency,
		Timeout:         *timeout,
		InputCostPer1M:  *inCostPer1M,
		OutputCostPer1M: *outCostPer1M,
		Score: ScoreConfig{
			SliderTolerance:    *sliderTolerance,
			RotateToleranceDeg: *rotateTolerance,
		},
	})

	md := FormatMarkdown(rep)
	_, _ = io.WriteString(stdout, md)

	if p := strings.TrimSpace(*outMD); p != "" {
		if err := writeOutputFile(p, []byte(md)); err != nil {
			fmt.Fprintf(stderr, "vlmbench: write -out-md: %v\n", err)
			return 1
		}
	}
	if p := strings.TrimSpace(*outJSON); p != "" {
		jb, err := FormatJSON(rep)
		if err != nil {
			fmt.Fprintf(stderr, "vlmbench: encode json report: %v\n", err)
			return 1
		}
		if err := writeOutputFile(p, jb); err != nil {
			fmt.Fprintf(stderr, "vlmbench: write -out-json: %v\n", err)
			return 1
		}
	}
	return 0
}

func buildSolver(provider, baseURL, model string, seed uint64, timeout time.Duration, getenv func(string) string) (Solver, error) {
	get := func(k string) string {
		if getenv == nil {
			return ""
		}
		return strings.TrimSpace(getenv(k))
	}
	httpClient := &http.Client{Timeout: max(timeout+5*time.Second, 10*time.Second)}

	switch strings.ToLower(strings.TrimSpace(provider)) {
	case ProviderHeuristic:
		return &HeuristicSolver{Seed: seed}, nil

	case ProviderOpenAI:
		effBase := strings.TrimSpace(baseURL)
		if effBase == "" {
			effBase = DefaultOpenAIBaseURL
		}
		apiKey := firstNonEmpty(get("OPENAI_API_KEY"), get("VLMBENCH_API_KEY"))
		if apiKey == "" && strings.TrimRight(effBase, "/") == DefaultOpenAIBaseURL {
			return nil, fmt.Errorf("provider openai requires OPENAI_API_KEY or VLMBENCH_API_KEY (or custom -base-url for local Ollama/vLLM)")
		}
		return &OpenAISolver{
			BaseURL:   effBase,
			ModelName: strings.TrimSpace(model),
			APIKey:    apiKey,
			Client:    httpClient,
		}, nil

	case ProviderGemini:
		effBase := strings.TrimSpace(baseURL)
		if effBase == "" {
			effBase = DefaultGeminiBaseURL
		}
		apiKey := firstNonEmpty(get("GEMINI_API_KEY"), get("VLMBENCH_API_KEY"))
		if apiKey == "" && strings.TrimRight(effBase, "/") == DefaultGeminiBaseURL {
			return nil, fmt.Errorf("provider gemini requires GEMINI_API_KEY or VLMBENCH_API_KEY")
		}
		return &GeminiSolver{
			BaseURL:   effBase,
			ModelName: strings.TrimSpace(model),
			APIKey:    apiKey,
			Client:    httpClient,
		}, nil

	default:
		return nil, fmt.Errorf("unknown -provider %q (valid: heuristic, openai, gemini)", provider)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func writeOutputFile(path string, data []byte) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}
