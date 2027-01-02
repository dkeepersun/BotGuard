package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/dkeepersun/BotGuard/internal/domain"
)

// SystemPrompt returns the strict JSON system instruction sent to VLM providers.
func SystemPrompt() string {
	return "You are evaluating visual puzzle hardness. Examine the attached puzzle image(s) carefully and reply with ONLY a single JSON object matching the requested schema. Do not output markdown explanations or extra keys."
}

// BuildUserPrompt constructs the public multimodal user prompt for s without
// exposing any ground-truth answer fields.
func BuildUserPrompt(s Sample) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Sample ID: %s\n", s.ID)
	fmt.Fprintf(&b, "Kind: %s\n", s.Kind)
	fmt.Fprintf(&b, "Image Size: %dx%d pixels (origin (0, 0) at top-left; x increases right in [0, %d), y increases down in [0, %d)).\n",
		s.Width, s.Height, s.Width, s.Height)

	switch {
	case s.Kind == domain.KindSlider:
		fmt.Fprintf(&b, "Task: The %dx%d jigsaw piece is shown at the left edge (x=0, y=%d) of the %dx%d image, and the row contains cutout slots (one real slot plus decoy slots). Find the exact left-edge x coordinate where the piece aligns continuously with the surrounding scene.\n",
			s.PieceSz, s.PieceSz, s.PieceY, s.Width, s.Height)
		b.WriteString(`Return ONLY JSON: {"x": <number>}`)

	case s.Kind == domain.KindSliderOrbit:
		fmt.Fprintf(&b, "Task: As slider drag x moves in [0, %d] (u = x / %d in [0, 1]), the %dx%d piece center follows quadratic Bezier P(u) with P0=[%.1f, %.1f], P1=[%.1f, %.1f], P2=[%.1f, %.1f] while rotating clockwise by Theta(u) = %.1f + (%.1f)*u degrees. Find the slider x in [0, %d] where the piece aligns in both position and orientation with the true cutout.\n",
			s.Track, s.Track, s.PieceSz, s.PieceSz, s.OrbitP0[0], s.OrbitP0[1], s.OrbitP1[0], s.OrbitP1[1], s.OrbitP2[0], s.OrbitP2[1], s.Theta0, s.Omega, s.Track)
		b.WriteString(`Return ONLY JSON: {"x": <number>}`)

	case s.Kind == domain.KindRotate:
		fmt.Fprintf(&b, "Task: The circular disc centered at (cx=%d, cy=%d, radius=%d) renders a 3D monument on a perspective ground plane rotated away from vertical. Determine the clockwise rotation angle in degrees in [0, 360) required to turn the 3D monument upright under gravity toward the top marker (or equivalent slider drag x on track=%d where x = degrees / 360 * %d).\n",
			s.CX, s.CY, s.Radius, s.Track, s.Track)
		b.WriteString(`Return ONLY JSON: {"degrees": <number>}`)

	case s.Kind == domain.KindJigsaw:
		fmt.Fprintf(&b, "Task: The image is divided into a %dx%d grid of tiles indexed row-major from 0 to %d (tile = row*%d + col). Exactly two tiles were swapped. Identify the two swapped tile indices.\n",
			s.Rows, s.Cols, s.Rows*s.Cols-1, s.Cols)
		b.WriteString(`Return ONLY JSON: {"swap": [<int>, <int>]}`)

	case domain.ClickKind(s.Kind):
		fmt.Fprintf(&b, "Instruction: %s\n", s.Prompt)
		if s.PromptImageDataURL != "" {
			if s.Targets == 1 {
				b.WriteString("A second reference image is attached showing the single target shape to locate.\n")
			} else {
				b.WriteString("A second reference image is attached showing the target icons in left-to-right click order.\n")
			}
		}
		if s.MotionMode == "multi" && s.Frames > 1 {
			fmt.Fprintf(&b, "Note: The attached vertical sprite sheet stacks %d animation frames (%dx%d each, top-to-bottom at %d FPS). Report target coordinates [x, y] within a single %dx%d frame.\n",
				s.Frames, s.Width, s.Height, s.FPS, s.Width, s.Height)
		}
		fmt.Fprintf(&b, "Task: Locate the %d required targets in the exact requested order and provide each click center [x, y] in pixel coordinates of the %dx%d stage.\n",
			s.Targets, s.Width, s.Height)
		b.WriteString(`Return ONLY JSON: {"clicks": [[<x>, <y>], ...]}`)

	case domain.GridKind(s.Kind):
		fmt.Fprintf(&b, "Instruction: %s\n", s.Prompt)
		if s.PromptImageDataURL != "" {
			b.WriteString("A second reference image is attached showing the upright unflipped reference shape. Select every grid cell whose shape is mirror-flipped (reflected) rather than merely rotated.\n")
		}
		fmt.Fprintf(&b, "Task: The first (%dx%d) image is divided into a %dx%d grid of cells indexed row-major from 0 to %d (cell = row*%d + col). List all matching cell indices.\n",
			s.Width, s.Height, s.Rows, s.Cols, s.Rows*s.Cols-1, s.Cols)
		b.WriteString(`Return ONLY JSON: {"cells": [<int>, ...]}`)
	}
	return b.String()
}

// Prediction represents a parsed solver response for one sample.
type Prediction struct {
	HasX       bool
	X          float64
	HasDegrees bool
	Degrees    float64
	Swap       []int
	Clicks     [][2]float64
	HasCells   bool
	Cells      []int
	Raw        string
}

// ExtractJSONObject tolerantly extracts the first valid JSON object from raw
// model text, handling markdown ```json ... ``` code fences and surrounding prose.
func ExtractJSONObject(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty response")
	}

	// First check for markdown code fences ```...```.
	if startFence := strings.Index(trimmed, "```"); startFence >= 0 {
		rest := trimmed[startFence+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			afterHeader := rest[nl+1:]
			if endFence := strings.Index(afterHeader, "```"); endFence >= 0 {
				candidate := strings.TrimSpace(afterHeader[:endFence])
				if obj, ok := findBalancedObject(candidate); ok {
					return obj, nil
				}
			}
		}
	}

	if obj, ok := findBalancedObject(trimmed); ok {
		return obj, nil
	}
	return "", errors.New("no JSON object found in response")
}

func findBalancedObject(s string) (string, bool) {
	for i := 0; i < len(s); i++ {
		if s[i] != '{' {
			continue
		}
		depth := 0
		inStr := false
		esc := false
		for j := i; j < len(s); j++ {
			ch := s[j]
			if inStr {
				if esc {
					esc = false
				} else if ch == '\\' {
					esc = true
				} else if ch == '"' {
					inStr = false
				}
				continue
			}
			switch ch {
			case '"':
				inStr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					candidate := s[i : j+1]
					if json.Valid([]byte(candidate)) {
						return candidate, true
					}
					break
				}
			}
		}
	}
	return "", false
}

// ParsePrediction extracts and validates a kind-specific JSON prediction.
func ParsePrediction(kind, raw string) (Prediction, error) {
	objStr, err := ExtractJSONObject(raw)
	if err != nil {
		return Prediction{Raw: raw}, err
	}

	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(objStr), &m); err != nil {
		return Prediction{Raw: raw}, fmt.Errorf("unmarshal json object: %w", err)
	}

	pred := Prediction{Raw: raw}

	switch {
	case kind == domain.KindSlider || kind == domain.KindSliderOrbit:
		rawX, ok := m["x"]
		if !ok {
			return pred, errors.New("missing required field \"x\"")
		}
		v, err := parseFiniteFloat(rawX)
		if err != nil {
			return pred, fmt.Errorf("invalid \"x\": %w", err)
		}
		pred.HasX = true
		pred.X = v
		return pred, nil

	case kind == domain.KindRotate:
		if rawDeg, ok := m["degrees"]; ok {
			v, err := parseFiniteFloat(rawDeg)
			if err != nil {
				return pred, fmt.Errorf("invalid \"degrees\": %w", err)
			}
			pred.HasDegrees = true
			pred.Degrees = v
		}
		if rawX, ok := m["x"]; ok {
			v, err := parseFiniteFloat(rawX)
			if err != nil {
				return pred, fmt.Errorf("invalid \"x\": %w", err)
			}
			pred.HasX = true
			pred.X = v
		}
		if !pred.HasDegrees && !pred.HasX {
			return pred, errors.New("missing required field \"degrees\" or \"x\"")
		}
		return pred, nil

	case kind == domain.KindJigsaw:
		rawSwap, ok := m["swap"]
		if !ok {
			return pred, errors.New("missing required field \"swap\"")
		}
		ints, err := parseIntSlice(rawSwap)
		if err != nil {
			return pred, fmt.Errorf("invalid \"swap\": %w", err)
		}
		if len(ints) != 2 {
			return pred, fmt.Errorf("\"swap\" must contain exactly 2 tile indices, got %d", len(ints))
		}
		pred.Swap = ints
		return pred, nil

	case domain.ClickKind(kind):
		rawClicks, ok := m["clicks"]
		if !ok {
			return pred, errors.New("missing required field \"clicks\"")
		}
		clicks, err := parseClicks(rawClicks)
		if err != nil {
			return pred, fmt.Errorf("invalid \"clicks\": %w", err)
		}
		pred.Clicks = clicks
		return pred, nil

	case domain.GridKind(kind):
		rawCells, ok := m["cells"]
		if !ok {
			return pred, errors.New("missing required field \"cells\"")
		}
		cells, err := parseIntSlice(rawCells)
		if err != nil {
			return pred, fmt.Errorf("invalid \"cells\": %w", err)
		}
		pred.HasCells = true
		pred.Cells = cells
		return pred, nil

	default:
		return pred, fmt.Errorf("unsupported kind %q", kind)
	}
}

func parseFiniteFloat(raw json.RawMessage) (float64, error) {
	var v float64
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, err
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errors.New("non-finite number")
	}
	return v, nil
}

func parseIntSlice(raw json.RawMessage) ([]int, error) {
	var nums []float64
	if err := json.Unmarshal(raw, &nums); err != nil {
		return nil, err
	}
	if nums == nil {
		return nil, errors.New("null array")
	}
	out := make([]int, len(nums))
	for i, v := range nums {
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
			return nil, fmt.Errorf("element %d is not an integer: %v", i, v)
		}
		out[i] = int(v)
	}
	return out, nil
}

func parseClicks(raw json.RawMessage) ([][2]float64, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	if items == nil {
		return nil, errors.New("null clicks array")
	}
	out := make([][2]float64, 0, len(items))
	for i, item := range items {
		var pair []float64
		if err := json.Unmarshal(item, &pair); err == nil {
			if len(pair) != 2 {
				return nil, fmt.Errorf("click %d must have 2 coordinates [x, y], got %d", i, len(pair))
			}
			if math.IsNaN(pair[0]) || math.IsInf(pair[0], 0) || math.IsNaN(pair[1]) || math.IsInf(pair[1], 0) {
				return nil, fmt.Errorf("click %d has non-finite coordinate", i)
			}
			out = append(out, [2]float64{pair[0], pair[1]})
			continue
		}
		var obj struct {
			X *float64 `json:"x"`
			Y *float64 `json:"y"`
		}
		if err := json.Unmarshal(item, &obj); err == nil && obj.X != nil && obj.Y != nil {
			if math.IsNaN(*obj.X) || math.IsInf(*obj.X, 0) || math.IsNaN(*obj.Y) || math.IsInf(*obj.Y, 0) {
				return nil, fmt.Errorf("click %d has non-finite coordinate", i)
			}
			out = append(out, [2]float64{*obj.X, *obj.Y})
			continue
		}
		return nil, fmt.Errorf("click %d is neither [x, y] nor {\"x\": x, \"y\": y}", i)
	}
	return out, nil
}
