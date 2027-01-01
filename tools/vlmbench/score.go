package main

import (
	"fmt"
	"math"
	"slices"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/rotate"
	"github.com/dkeepersun/BotGuard/internal/service/sliderorbit"
)

const (
	DefaultSliderTolerance    = 7
	DefaultRotateToleranceDeg = 10.0
)

// ScoreConfig holds geometric scoring tolerances matching BotGuard Gateway.
type ScoreConfig struct {
	SliderTolerance    int
	RotateToleranceDeg float64
}

// DefaultScoreConfig returns Gateway's default geometric verification tolerances.
func DefaultScoreConfig() ScoreConfig {
	return ScoreConfig{
		SliderTolerance:    DefaultSliderTolerance,
		RotateToleranceDeg: DefaultRotateToleranceDeg,
	}
}

// ShortestAngularDistance returns the circular distance in degrees in [0, 180]
// between angles a and b.
func ShortestAngularDistance(a, b float64) float64 {
	norm := func(deg float64) float64 {
		m := math.Mod(deg, 360.0)
		if m < 0 {
			m += 360.0
		}
		return m
	}
	d := math.Abs(norm(a) - norm(b))
	if d > 180.0 {
		d = 360.0 - d
	}
	return d
}

// ScorePrediction evaluates pred against s.Truth using Gateway's exact geometric
// acceptance rules.
func ScorePrediction(s Sample, pred Prediction, cfg ScoreConfig) (bool, string) {
	if cfg.SliderTolerance <= 0 {
		cfg.SliderTolerance = DefaultSliderTolerance
	}
	if cfg.RotateToleranceDeg <= 0 {
		cfg.RotateToleranceDeg = DefaultRotateToleranceDeg
	}

	switch {
	case s.Kind == domain.KindSlider || s.Kind == domain.KindSliderOrbit:
		if !pred.HasX || math.IsNaN(pred.X) || math.IsInf(pred.X, 0) {
			return false, "missing x"
		}
		tol := float64(cfg.SliderTolerance)
		targetX := float64(s.Truth.TargetX)
		if s.Kind == domain.KindSliderOrbit {
			if tol < sliderorbit.Tolerance {
				tol = sliderorbit.Tolerance
			}
			if s.Truth.AnswerX > 0 {
				targetX = s.Truth.AnswerX
			}
		}
		errPx := math.Abs(pred.X - targetX)
		ok := errPx <= tol
		return ok, fmt.Sprintf("|%.1f - %.1f| = %.1f px (tol %.1f px)", pred.X, targetX, errPx, tol)

	case s.Kind == domain.KindRotate:
		var predDeg float64
		switch {
		case pred.HasDegrees:
			predDeg = pred.Degrees
		case pred.HasX:
			track := float64(s.Track)
			if track <= 0 {
				track = rotate.Track
			}
			predDeg = pred.X / track * 360.0
		default:
			return false, "missing degrees/x"
		}
		if math.IsNaN(predDeg) || math.IsInf(predDeg, 0) {
			return false, "non-finite angle"
		}
		errDeg := ShortestAngularDistance(predDeg, s.Truth.Angle)
		ok := errDeg <= cfg.RotateToleranceDeg
		return ok, fmt.Sprintf("angular_err=%.2f deg (tol %.1f deg)", errDeg, cfg.RotateToleranceDeg)

	case s.Kind == domain.KindJigsaw:
		if len(pred.Swap) != 2 || pred.Swap[0] == pred.Swap[1] {
			return false, "invalid swap pair"
		}
		a, b := min(pred.Swap[0], pred.Swap[1]), max(pred.Swap[0], pred.Swap[1])
		ok := a == s.Truth.Swap[0] && b == s.Truth.Swap[1]
		return ok, fmt.Sprintf("pred={%d,%d} truth={%d,%d}", a, b, s.Truth.Swap[0], s.Truth.Swap[1])

	case domain.ClickKind(s.Kind):
		want := len(s.Truth.Targets)
		if want == 0 || len(pred.Clicks) != want {
			return false, fmt.Sprintf("click count %d != %d", len(pred.Clicks), want)
		}
		for i, c := range pred.Clicks {
			t := s.Truth.Targets[i]
			dist := math.Hypot(c[0]-t.X, c[1]-t.Y)
			if math.IsNaN(dist) || dist > t.R+click.Tolerance {
				return false, fmt.Sprintf("target %d miss: dist=%.1f > %.1f", i, dist, t.R+click.Tolerance)
			}
		}
		return true, fmt.Sprintf("all %d ordered clicks within r+4", want)

	case domain.GridKind(s.Kind):
		if !pred.HasCells {
			return false, "missing cells"
		}
		totalCells := s.Rows * s.Cols
		seen := make(map[int]bool, len(pred.Cells))
		norm := make([]int, 0, len(pred.Cells))
		for _, c := range pred.Cells {
			if c < 0 || c >= totalCells {
				return false, fmt.Sprintf("cell %d out of [0, %d)", c, totalCells)
			}
			if !seen[c] {
				seen[c] = true
				norm = append(norm, c)
			}
		}
		slices.Sort(norm)
		ok := slices.Equal(norm, s.Truth.Cells)
		return ok, fmt.Sprintf("pred=%v truth=%v", norm, s.Truth.Cells)

	default:
		return false, "unknown kind"
	}
}
