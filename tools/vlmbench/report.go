package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
)

// EvalConfig configures benchmark execution, scoring, and cost estimation.
type EvalConfig struct {
	Concurrency     int
	Timeout         time.Duration
	InputCostPer1M  float64
	OutputCostPer1M float64
	Score           ScoreConfig
}

// SampleOutcome records one evaluated sample's prediction, score, latency, and usage.
type SampleOutcome struct {
	ID           string  `json:"id"`
	Kind         string  `json:"kind"`
	Passed       bool    `json:"passed"`
	ParseError   bool    `json:"parse_error,omitempty"`
	RequestError bool    `json:"request_error,omitempty"`
	Error        string  `json:"error,omitempty"`
	ScoreDetail  string  `json:"score_detail,omitempty"`
	LatencyMs    float64 `json:"latency_ms"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
}

// Metrics summarizes statistical performance, token consumption, and economic cost.
type Metrics struct {
	Attempts        int      `json:"attempts"`
	Passed          int      `json:"passed"`
	PassRate        float64  `json:"pass_rate"`
	CILow           float64  `json:"ci_low"`
	CIHigh          float64  `json:"ci_high"`
	ParseErrors     int      `json:"parse_errors"`
	RequestErrors   int      `json:"request_errors"`
	P50Ms           float64  `json:"p50_ms"`
	P95Ms           float64  `json:"p95_ms"`
	InputTokens     int64    `json:"input_tokens"`
	OutputTokens    int64    `json:"output_tokens"`
	TotalCostUSD    float64  `json:"total_cost_usd"`
	CostPer1KPasses *float64 `json:"cost_per_1k_passes"`
}

// KindSummary reports per-kind metrics and empirical hardness rank vs domain.InteractiveKinds.
type KindSummary struct {
	Kind           string `json:"kind"`
	ConfiguredRank int    `json:"configured_rank"`
	EmpiricalRank  int    `json:"empirical_rank"`
	RankDelta      int    `json:"rank_delta"`
	Metrics
}

// Report is the top-level structured benchmark output.
type Report struct {
	GeneratedAt     string          `json:"generated_at"`
	Provider        string          `json:"provider"`
	Model           string          `json:"model"`
	BgMode          string          `json:"bg_mode"`
	Lang            string          `json:"lang"`
	Seed            uint64          `json:"seed"`
	SamplesPerKind  int             `json:"samples_per_kind"`
	InputCostPer1M  float64         `json:"input_cost_per_1m"`
	OutputCostPer1M float64         `json:"output_cost_per_1m"`
	Aggregate       Metrics         `json:"aggregate"`
	Kinds           []KindSummary   `json:"kinds"`
	Outcomes        []SampleOutcome `json:"outcomes"`
}

// Evaluate runs solver across samples with bounded concurrency and computes
// exact ground-truth scores and aggregate statistics.
func Evaluate(ctx context.Context, solver Solver, samples []Sample, kinds []string, meta Report, cfg EvalConfig) Report {
	concurrency := max(1, cfg.Concurrency)
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	outcomes := make([]SampleOutcome, len(samples))
	jobs := make(chan int, len(samples))
	for i := range samples {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	workers := min(concurrency, max(1, len(samples)))
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				s := samples[idx]
				callCtx, cancel := context.WithTimeout(ctx, timeout)
				start := time.Now()
				resp, err := solver.Solve(callCtx, s)
				elapsedMs := float64(time.Since(start).Microseconds()) / 1000.0
				cancel()

				out := SampleOutcome{
					ID:           s.ID,
					Kind:         s.Kind,
					LatencyMs:    elapsedMs,
					InputTokens:  resp.InputTokens,
					OutputTokens: resp.OutputTokens,
				}
				if err != nil {
					out.RequestError = true
					out.Error = err.Error()
					outcomes[idx] = out
					continue
				}

				pred, perr := ParsePrediction(s.Kind, resp.RawText)
				if perr != nil {
					out.ParseError = true
					out.Error = perr.Error()
					outcomes[idx] = out
					continue
				}

				passed, detail := ScorePrediction(s, pred, cfg.Score)
				out.Passed = passed
				out.ScoreDetail = detail
				outcomes[idx] = out
			}
		}()
	}
	wg.Wait()

	byKind := make(map[string][]SampleOutcome, len(kinds))
	for _, o := range outcomes {
		byKind[o.Kind] = append(byKind[o.Kind], o)
	}

	kindSummaries := make([]KindSummary, 0, len(kinds))
	for _, k := range kinds {
		ks := KindSummary{
			Kind:           k,
			ConfiguredRank: configuredHardnessRank(k),
			Metrics:        computeMetrics(byKind[k], cfg.InputCostPer1M, cfg.OutputCostPer1M),
		}
		kindSummaries = append(kindSummaries, ks)
	}

	// Empirical hardness rank aligns with domain.InteractiveKinds ordering:
	// rank 1 = easiest (highest solver pass rate) .. rank N = hardest (lowest pass rate).
	order := make([]int, len(kindSummaries))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(i, j int) int {
		a, b := kindSummaries[i], kindSummaries[j]
		if a.PassRate != b.PassRate {
			if a.PassRate > b.PassRate {
				return -1
			}
			return 1
		}
		return a.ConfiguredRank - b.ConfiguredRank
	})
	for rankIdx, summaryIdx := range order {
		empRank := rankIdx + 1
		kindSummaries[summaryIdx].EmpiricalRank = empRank
		kindSummaries[summaryIdx].RankDelta = empRank - kindSummaries[summaryIdx].ConfiguredRank
	}

	meta.Provider = solver.Name()
	meta.Model = solver.Model()
	meta.InputCostPer1M = cfg.InputCostPer1M
	meta.OutputCostPer1M = cfg.OutputCostPer1M
	meta.Aggregate = computeMetrics(outcomes, cfg.InputCostPer1M, cfg.OutputCostPer1M)
	meta.Kinds = kindSummaries
	meta.Outcomes = outcomes
	if meta.GeneratedAt == "" {
		meta.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	}
	return meta
}

func configuredHardnessRank(kind string) int {
	for i, k := range domain.InteractiveKinds {
		if k == kind {
			return i + 1
		}
	}
	return len(domain.InteractiveKinds) + 1
}

func computeMetrics(outcomes []SampleOutcome, inCostPer1M, outCostPer1M float64) Metrics {
	n := len(outcomes)
	if n == 0 {
		return Metrics{}
	}
	var (
		passed        int
		parseErrors   int
		requestErrors int
		inTokens      int64
		outTokens     int64
		latencies     = make([]float64, 0, n)
	)
	for _, o := range outcomes {
		if o.Passed {
			passed++
		}
		if o.ParseError {
			parseErrors++
		}
		if o.RequestError {
			requestErrors++
		}
		inTokens += o.InputTokens
		outTokens += o.OutputTokens
		latencies = append(latencies, o.LatencyMs)
	}
	slices.Sort(latencies)
	rate := float64(passed) / float64(n)
	ciLow, ciHigh := Wilson95CI(passed, n)
	totalCost := (float64(inTokens)/1_000_000.0)*inCostPer1M + (float64(outTokens)/1_000_000.0)*outCostPer1M

	var costPer1K *float64
	if passed > 0 {
		v := (totalCost / float64(passed)) * 1000.0
		costPer1K = &v
	}

	return Metrics{
		Attempts:        n,
		Passed:          passed,
		PassRate:        rate,
		CILow:           ciLow,
		CIHigh:          ciHigh,
		ParseErrors:     parseErrors,
		RequestErrors:   requestErrors,
		P50Ms:           Percentile(latencies, 0.50),
		P95Ms:           Percentile(latencies, 0.95),
		InputTokens:     inTokens,
		OutputTokens:    outTokens,
		TotalCostUSD:    totalCost,
		CostPer1KPasses: costPer1K,
	}
}

// Wilson95CI computes the two-sided 95% Wilson score confidence interval for k
// passes out of n attempts.
func Wilson95CI(passed, attempts int) (low, high float64) {
	if attempts <= 0 {
		return 0, 0
	}
	const z = 1.959963984540054 // 95% normal quantile
	z2 := z * z
	n := float64(attempts)
	p := float64(passed) / n

	denom := 1.0 + z2/n
	center := (p + z2/(2.0*n)) / denom
	half := (z * math.Sqrt((p*(1.0-p))/n+z2/(4.0*n*n))) / denom

	low = math.Max(0.0, center-half)
	high = math.Min(1.0, center+half)
	return low, high
}

// Percentile computes the q-th quantile (q in [0, 1]) of a sorted float64 slice
// using linear interpolation.
func Percentile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if q <= 0 {
		return sorted[0]
	}
	if q >= 1 {
		return sorted[len(sorted)-1]
	}
	pos := q * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1.0-frac) + sorted[hi]*frac
}

// FormatMarkdown renders a human-readable Markdown benchmark report.
func FormatMarkdown(rep Report) string {
	var b strings.Builder
	b.WriteString("# BotGuard VLM & OCR Benchmark Report\n\n")
	fmt.Fprintf(&b, "- **Provider**: `%s` (`%s`)\n", rep.Provider, rep.Model)
	fmt.Fprintf(&b, "- **Corpus**: `%d` samples/kind, background=`%s`, lang=`%s`, seed=`%d`\n",
		rep.SamplesPerKind, rep.BgMode, rep.Lang, rep.Seed)
	fmt.Fprintf(&b, "- **Aggregate Pass Rate**: **%.1f%%** (`%d/%d`, 95%% Wilson CI `[%.1f%%, %.1f%%]`)\n",
		rep.Aggregate.PassRate*100, rep.Aggregate.Passed, rep.Aggregate.Attempts,
		rep.Aggregate.CILow*100, rep.Aggregate.CIHigh*100)
	fmt.Fprintf(&b, "- **Tokens & Cost**: input=`%d`, output=`%d`, total=`$%.4f`, cost/1k passes=`%s`\n\n",
		rep.Aggregate.InputTokens, rep.Aggregate.OutputTokens,
		rep.Aggregate.TotalCostUSD, formatCostPer1K(rep.Aggregate.CostPer1KPasses))

	b.WriteString("| Kind | Cfg Rank | Emp Rank | Attempts | Passed | Pass Rate | 95% Wilson CI | Parse Err | HTTP Err | p50 (ms) | p95 (ms) | In/Out Tokens | Cost / 1k Passes |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|---|---:|---:|---:|---:|---:|---:|\n")
	for _, k := range rep.Kinds {
		fmt.Fprintf(&b, "| `%s` | %d | %d | %d | %d | %.1f%% | `[%.1f%%, %.1f%%]` | %d | %d | %.2f | %.2f | %d / %d | %s |\n",
			k.Kind,
			k.ConfiguredRank,
			k.EmpiricalRank,
			k.Attempts,
			k.Passed,
			k.PassRate*100,
			k.CILow*100,
			k.CIHigh*100,
			k.ParseErrors,
			k.RequestErrors,
			k.P50Ms,
			k.P95Ms,
			k.InputTokens,
			k.OutputTokens,
			formatCostPer1K(k.CostPer1KPasses),
		)
	}
	fmt.Fprintf(&b, "| **Total** | — | — | **%d** | **%d** | **%.1f%%** | **`[%.1f%%, %.1f%%]`** | **%d** | **%d** | **%.2f** | **%.2f** | **%d / %d** | **%s** |\n",
		rep.Aggregate.Attempts,
		rep.Aggregate.Passed,
		rep.Aggregate.PassRate*100,
		rep.Aggregate.CILow*100,
		rep.Aggregate.CIHigh*100,
		rep.Aggregate.ParseErrors,
		rep.Aggregate.RequestErrors,
		rep.Aggregate.P50Ms,
		rep.Aggregate.P95Ms,
		rep.Aggregate.InputTokens,
		rep.Aggregate.OutputTokens,
		formatCostPer1K(rep.Aggregate.CostPer1KPasses),
	)

	// Empirical hardness order summary (hardest first, matching adaptive high-risk perspective).
	hardestFirst := slices.Clone(rep.Kinds)
	slices.SortFunc(hardestFirst, func(a, c KindSummary) int {
		return c.EmpiricalRank - a.EmpiricalRank
	})
	names := make([]string, 0, len(hardestFirst))
	for _, k := range hardestFirst {
		names = append(names, fmt.Sprintf("`%s` (%.1f%%)", k.Kind, k.PassRate*100))
	}
	if len(names) > 0 {
		fmt.Fprintf(&b, "\n**Empirical Hardness (hardest → easiest)**: %s\n", strings.Join(names, " > "))
	}
	return b.String()
}

func formatCostPer1K(v *float64) string {
	if v == nil {
		return "N/A"
	}
	return fmt.Sprintf("$%.4f", *v)
}

// FormatJSON serializes the structured Report as indented JSON.
func FormatJSON(rep Report) ([]byte, error) {
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
