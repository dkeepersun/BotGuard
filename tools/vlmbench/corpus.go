package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/clickicon"
	"github.com/dkeepersun/BotGuard/internal/service/clickshape"
	"github.com/dkeepersun/BotGuard/internal/service/clicktext"
	"github.com/dkeepersun/BotGuard/internal/service/clock"
	"github.com/dkeepersun/BotGuard/internal/service/gaborpop"
	"github.com/dkeepersun/BotGuard/internal/service/gestalt"
	"github.com/dkeepersun/BotGuard/internal/service/grid"
	"github.com/dkeepersun/BotGuard/internal/service/gridcount"
	"github.com/dkeepersun/BotGuard/internal/service/hybridpop"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen/photos"
	"github.com/dkeepersun/BotGuard/internal/service/jigsaw"
	"github.com/dkeepersun/BotGuard/internal/service/mirror"
	"github.com/dkeepersun/BotGuard/internal/service/motion"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
	"github.com/dkeepersun/BotGuard/internal/service/rotate"
	"github.com/dkeepersun/BotGuard/internal/service/shadowanomaly"
	"github.com/dkeepersun/BotGuard/internal/service/slider"
	"github.com/dkeepersun/BotGuard/internal/service/sliderorbit"
	"github.com/dkeepersun/BotGuard/internal/service/slitscan"
	"github.com/dkeepersun/BotGuard/internal/service/spatial"
	"github.com/dkeepersun/BotGuard/internal/service/spatial3d"
	"github.com/dkeepersun/BotGuard/internal/service/traceend"
)

// GroundTruth holds the private answer of a generated puzzle. It is used solely
// by the benchmark scorer after a solver returns a prediction and is never
// exposed in solver prompts or exported manifest files.
type GroundTruth struct {
	TargetX int
	Angle   float64
	AnswerX float64
	Swap    [2]int
	Targets []click.Target
	Cells   []int
}

// Sample holds one generated BotGuard challenge with its public render fields
// and private ground truth.
type Sample struct {
	ID         string
	Index      int
	Kind       string
	BgMode     string
	Lang       string
	Width      int
	Height     int
	Prompt     string
	PieceY     int
	PieceSz    int
	CX         int
	CY         int
	Radius     int
	Track      int
	Rows       int
	Cols       int
	Targets    int
	Frames     int
	FPS        int
	MotionMode string
	OrbitP0    [2]float64
	OrbitP1    [2]float64
	OrbitP2    [2]float64
	Theta0     float64
	Omega      float64

	// ImageDataURL is the primary rendered puzzle image shown to a solver.
	ImageDataURL string
	// PromptImageDataURL is the secondary reference image (click_icon, mirror).
	PromptImageDataURL string

	// Raw component data URLs emitted by two-layer generators (slider, rotate),
	// matching the public /v1/challenges response fields.
	RawBackgroundDataURL string
	RawOverlayDataURL    string

	Truth GroundTruth
}

// CorpusOptions controls in-process puzzle generation.
type CorpusOptions struct {
	Kinds          []string
	SamplesPerKind int
	BgMode         string
	Lang           string
	Seed           uint64
	MotionMode     string
}

// ParseKinds parses a comma-separated kind list or "all" into validated
// interactive kinds in domain.InteractiveKinds.
func ParseKinds(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "all") {
		return slices.Clone(domain.InteractiveKinds), nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		k := strings.TrimSpace(part)
		if k == "" {
			continue
		}
		if !domain.ValidInteractiveKind(k) {
			return nil, fmt.Errorf("unknown interactive kind %q (valid: %s, or all)", k, strings.Join(domain.InteractiveKinds, ","))
		}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("at least one interactive kind is required")
	}
	return out, nil
}

// NormalizeLang validates and normalizes -lang to a supported prompt language.
func NormalizeLang(raw string) (string, error) {
	t := strings.TrimSpace(raw)
	switch strings.ToLower(t) {
	case "", "zh", "zh-cn", "zh-hans":
		return prompt.ZhCN, nil
	case "zh-tw", "zh-hk", "zh-hant":
		return prompt.ZhTW, nil
	case "en", "en-us", "en-gb":
		return prompt.En, nil
	default:
		return "", fmt.Errorf("unsupported language %q (valid: zh-CN, zh-TW, en)", raw)
	}
}

// BackgroundSource constructs an imagegen.Source for procedural, photo, or mixed.
func BackgroundSource(mode string) (imagegen.Source, error) {
	switch strings.TrimSpace(mode) {
	case domain.BackgroundProcedural:
		return imagegen.Source{Share: 0}, nil
	case domain.BackgroundPhoto:
		return imagegen.Source{Photos: photos.Library(), Share: 1}, nil
	case domain.BackgroundMixed:
		return imagegen.Source{Photos: photos.Library(), Share: 0.5}, nil
	default:
		return imagegen.Source{}, fmt.Errorf("unsupported background mode %q (valid: procedural, photo, mixed)", mode)
	}
}

// GenerateCorpus generates an in-process puzzle corpus across opts.Kinds using
// BotGuard's local puzzle generators.
func GenerateCorpus(opts CorpusOptions) ([]Sample, error) {
	if len(opts.Kinds) == 0 {
		return nil, errors.New("corpus kinds must not be empty")
	}
	if opts.SamplesPerKind <= 0 {
		return nil, fmt.Errorf("samples per kind must be >= 1, got %d", opts.SamplesPerKind)
	}
	lang, err := NormalizeLang(opts.Lang)
	if err != nil {
		return nil, err
	}
	src, err := BackgroundSource(opts.BgMode)
	if err != nil {
		return nil, err
	}

	motionMode := strings.ToLower(strings.TrimSpace(opts.MotionMode))
	if motionMode == "" {
		motionMode = "single"
	}
	if motionMode != "single" && motionMode != "multi" {
		return nil, fmt.Errorf("unsupported motion mode %q (valid: single, multi)", opts.MotionMode)
	}

	out := make([]Sample, 0, len(opts.Kinds)*opts.SamplesPerKind)
	for _, kind := range opts.Kinds {
		kindSalt := hashKindSalt(kind)
		rng := rand.New(rand.NewPCG(opts.Seed^kindSalt, kindSalt|1))
		for i := range opts.SamplesPerKind {
			s, err := generateOne(rng, src, kind, opts.BgMode, lang, motionMode, i)
			if err != nil {
				return nil, fmt.Errorf("generate %s #%d: %w", kind, i+1, err)
			}
			out = append(out, s)
		}
	}
	return out, nil
}

func hashKindSalt(kind string) uint64 {
	const offset64 = 14695981039346656037
	const prime64 = 1099511628211
	var h uint64 = offset64
	for i := 0; i < len(kind); i++ {
		h ^= uint64(kind[i])
		h *= prime64
	}
	return h
}

func generateOne(r *rand.Rand, src imagegen.Source, kind, bgMode, lang, motionMode string, idx int) (Sample, error) {
	id := fmt.Sprintf("%s-%04d", kind, idx+1)
	base := Sample{
		ID:     id,
		Index:  idx,
		Kind:   kind,
		BgMode: bgMode,
		Lang:   lang,
	}

	switch kind {
	case domain.KindSlider:
		pz, err := slider.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		stageURL, err := compositeOverlay(pz.Background, pz.Piece, 0, pz.Y)
		if err != nil {
			return Sample{}, fmt.Errorf("composite slider stage: %w", err)
		}
		base.Width = slider.Width
		base.Height = slider.Height
		base.PieceY = pz.Y
		base.PieceSz = slider.PieceSize
		base.ImageDataURL = stageURL
		base.RawBackgroundDataURL = pz.Background
		base.RawOverlayDataURL = pz.Piece
		base.Truth.TargetX = pz.X
		return base, nil

	case domain.KindSliderOrbit:
		pz, err := sliderorbit.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		cx, cy := pz.Pos(0)
		stageURL, err := compositeRotatedOverlay(pz.Background, pz.Piece, cx, cy, pz.Theta0)
		if err != nil {
			return Sample{}, fmt.Errorf("composite slider_orbit stage: %w", err)
		}
		base.Width = sliderorbit.Width
		base.Height = sliderorbit.Height
		base.PieceSz = sliderorbit.PieceSize
		base.Track = sliderorbit.Track
		base.OrbitP0 = pz.P0
		base.OrbitP1 = pz.P1
		base.OrbitP2 = pz.P2
		base.Theta0 = pz.Theta0
		base.Omega = pz.Omega
		base.ImageDataURL = stageURL
		base.RawBackgroundDataURL = pz.Background
		base.RawOverlayDataURL = pz.Piece
		base.Truth.TargetX = int(math.Round(pz.AnswerX()))
		base.Truth.AnswerX = pz.AnswerX()
		return base, nil

	case domain.KindRotate:
		pz, err := rotate.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		discImg, _, err := decodeDataURLImage(pz.Disc)
		if err != nil {
			return Sample{}, fmt.Errorf("decode rotate disc: %w", err)
		}
		ox := pz.CX - discImg.Bounds().Dx()/2
		oy := pz.CY - discImg.Bounds().Dy()/2
		stageURL, err := compositeOverlay(pz.Background, pz.Disc, ox, oy)
		if err != nil {
			return Sample{}, fmt.Errorf("composite rotate stage: %w", err)
		}
		base.Width = rotate.Width
		base.Height = rotate.Height
		base.CX = pz.CX
		base.CY = pz.CY
		base.Radius = pz.Radius
		base.Track = rotate.Track
		base.ImageDataURL = stageURL
		base.RawBackgroundDataURL = pz.Background
		base.RawOverlayDataURL = pz.Disc
		base.Truth.Angle = pz.Angle
		base.Truth.AnswerX = pz.AnswerX()
		return base, nil

	case domain.KindJigsaw:
		pz, err := jigsaw.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		base.Width = jigsaw.Width
		base.Height = jigsaw.Height
		base.Rows = jigsaw.Rows
		base.Cols = jigsaw.Cols
		base.ImageDataURL = pz.Image
		base.Truth.Swap = [2]int{pz.A, pz.B}
		return base, nil

	case domain.KindClickText:
		pz, err := clicktext.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillClickSample(base, pz, lang), nil

	case domain.KindClickOrder:
		pz, err := clicktext.GenerateOrder(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillClickSample(base, pz, lang), nil

	case domain.KindClickIcon:
		pz, err := clickicon.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillClickSample(base, pz, lang), nil

	case domain.KindClickShape:
		pz, err := clickshape.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillClickSample(base, pz, lang), nil

	case domain.KindClock:
		pz, err := clock.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillClickSample(base, pz, lang), nil

	case domain.KindSpatial:
		pz, err := spatial.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillClickSample(base, pz, lang), nil

	case domain.KindTraceEnd:
		pz, err := traceend.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillClickSample(base, pz, lang), nil

	case domain.KindSpatial3D:
		pz, err := spatial3d.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillClickSample(base, pz, lang), nil

	case domain.KindShadowAnomaly:
		pz, err := shadowanomaly.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillClickSample(base, pz, lang), nil

	case domain.KindHybridPop:
		pz, err := hybridpop.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillClickSample(base, pz, lang), nil

	case domain.KindGaborPop:
		pz, err := gaborpop.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillClickSample(base, pz, lang), nil

	case domain.KindMotion, domain.KindSlitScan:
		var pz click.Puzzle
		var err error
		if kind == domain.KindSlitScan {
			pz, err = slitscan.Generate(r, src)
		} else {
			pz, err = motion.Generate(r, src)
		}
		if err != nil {
			return Sample{}, err
		}
		s := fillClickSample(base, pz, lang)
		s.Frames = pz.Frames
		s.FPS = pz.FPS
		s.MotionMode = motionMode
		s.RawBackgroundDataURL = pz.Image
		if motionMode != "multi" {
			frame0, ferr := cropTopFrame(pz.Image, pz.Width, pz.Height)
			if ferr != nil {
				return Sample{}, fmt.Errorf("crop %s frame 0: %w", kind, ferr)
			}
			s.ImageDataURL = frame0
		}
		return s, nil

	case domain.KindGridCount:
		pz, err := gridcount.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillGridSample(base, pz, lang), nil

	case domain.KindMirror:
		pz, err := mirror.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillGridSample(base, pz, lang), nil

	case domain.KindGestalt:
		pz, err := gestalt.Generate(r, src)
		if err != nil {
			return Sample{}, err
		}
		return fillGridSample(base, pz, lang), nil

	default:
		return Sample{}, fmt.Errorf("unsupported kind %q", kind)
	}
}

func fillClickSample(base Sample, pz click.Puzzle, lang string) Sample {
	p := pz.Prompts.In(lang)
	if p == "" {
		p = pz.Prompt
	}
	base.Width = pz.Width
	base.Height = pz.Height
	base.Prompt = p
	base.ImageDataURL = pz.Image
	base.PromptImageDataURL = pz.PromptImage
	base.Targets = len(pz.Targets)
	base.Truth.Targets = slices.Clone(pz.Targets)
	return base
}

func fillGridSample(base Sample, pz grid.Puzzle, lang string) Sample {
	p := pz.Prompts.In(lang)
	if p == "" {
		p = pz.Prompt
	}
	base.Width = pz.Width
	base.Height = pz.Height
	base.Rows = pz.Rows
	base.Cols = pz.Cols
	base.Prompt = p
	base.ImageDataURL = pz.Image
	base.PromptImageDataURL = pz.PromptImage
	base.Truth.Cells = slices.Clone(pz.Answer)
	return base
}

// ParseDataURL splits a data:<mime>;base64,<payload> URL into its MIME type and
// decoded raw bytes.
func ParseDataURL(dataURL string) (mimeType string, raw []byte, err error) {
	if !strings.HasPrefix(dataURL, "data:") {
		return "", nil, errors.New("missing data: prefix")
	}
	comma := strings.IndexByte(dataURL, ',')
	if comma < 0 {
		return "", nil, errors.New("missing data URL comma separator")
	}
	meta := dataURL[len("data:"):comma]
	mimeType, ok := strings.CutSuffix(meta, ";base64")
	if !ok || mimeType == "" {
		return "", nil, fmt.Errorf("unsupported data URL header %q", meta)
	}
	raw, err = base64.StdEncoding.DecodeString(dataURL[comma+1:])
	if err != nil {
		return "", nil, fmt.Errorf("decode base64: %w", err)
	}
	return mimeType, raw, nil
}

func decodeDataURLImage(dataURL string) (image.Image, string, error) {
	mimeType, raw, err := ParseDataURL(dataURL)
	if err != nil {
		return nil, "", err
	}
	var img image.Image
	switch mimeType {
	case "image/png":
		img, err = png.Decode(bytes.NewReader(raw))
	case "image/jpeg":
		img, err = jpeg.Decode(bytes.NewReader(raw))
	default:
		img, _, err = image.Decode(bytes.NewReader(raw))
	}
	if err != nil {
		return nil, "", err
	}
	return img, mimeType, nil
}

func toRGBAImage(src image.Image) *image.RGBA {
	if rgba, ok := src.(*image.RGBA); ok && rgba.Rect.Min == (image.Point{}) {
		out := image.NewRGBA(rgba.Rect)
		copy(out.Pix, rgba.Pix)
		return out
	}
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Rect, src, b.Min, draw.Src)
	return out
}

func compositeOverlay(bgDataURL, overlayDataURL string, ox, oy int) (string, error) {
	bgImg, _, err := decodeDataURLImage(bgDataURL)
	if err != nil {
		return "", err
	}
	ovImg, _, err := decodeDataURLImage(overlayDataURL)
	if err != nil {
		return "", err
	}
	canvas := toRGBAImage(bgImg)
	ob := ovImg.Bounds()
	dstRect := image.Rect(ox, oy, ox+ob.Dx(), oy+ob.Dy())
	draw.Draw(canvas, dstRect, ovImg, ob.Min, draw.Over)
	var buf bytes.Buffer
	if err := png.Encode(&buf, canvas); err != nil {
		return "", err
	}
	return imagegen.DataURL("image/png", buf.Bytes()), nil
}

func compositeRotatedOverlay(bgDataURL, overlayDataURL string, cx, cy, deg float64) (string, error) {
	bgImg, _, err := decodeDataURLImage(bgDataURL)
	if err != nil {
		return "", err
	}
	ovImg, _, err := decodeDataURLImage(overlayDataURL)
	if err != nil {
		return "", err
	}
	canvas := toRGBAImage(bgImg)
	ov := toRGBAImage(ovImg)
	ow, oh := ov.Rect.Dx(), ov.Rect.Dy()
	halfX, halfY := float64(ow)/2, float64(oh)/2
	rad := deg * math.Pi / 180
	cosA, sinA := math.Cos(rad), math.Sin(rad)
	radBox := int(math.Ceil(math.Hypot(halfX, halfY))) + 2
	x0, y0 := max(0, int(cx)-radBox), max(0, int(cy)-radBox)
	x1, y1 := min(canvas.Rect.Dx(), int(cx)+radBox+1), min(canvas.Rect.Dy(), int(cy)+radBox+1)
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			dx, dy := float64(px)+0.5-cx, float64(py)+0.5-cy
			lx := dx*cosA + dy*sinA + halfX - 0.5
			ly := -dx*sinA + dy*cosA + halfY - 0.5
			ix, iy := int(math.Round(lx)), int(math.Round(ly))
			if ix < 0 || iy < 0 || ix >= ow || iy >= oh {
				continue
			}
			si := ov.PixOffset(ix, iy)
			a := float64(ov.Pix[si+3]) / 255.0
			if a <= 0 {
				continue
			}
			di := canvas.PixOffset(px, py)
			for c := range 3 {
				// ov is premultiplied *image.RGBA from toRGBAImage.
				canvas.Pix[di+c] = uint8(math.Min(255, math.Round(float64(canvas.Pix[di+c])*(1-a)+float64(ov.Pix[si+c]))))
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, canvas); err != nil {
		return "", err
	}
	return imagegen.DataURL("image/png", buf.Bytes()), nil
}

func cropTopFrame(spriteDataURL string, w, h int) (string, error) {
	img, _, err := decodeDataURLImage(spriteDataURL)
	if err != nil {
		return "", err
	}
	rgba := toRGBAImage(img)
	frame := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(frame, frame.Rect, rgba, image.Point{0, 0}, draw.Src)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, frame, &jpeg.Options{Quality: 85}); err != nil {
		return "", err
	}
	return imagegen.DataURL("image/jpeg", buf.Bytes()), nil
}

// Manifest contains public-only exported corpus metadata without ground-truth answers.
type Manifest struct {
	Version int             `json:"version"`
	Samples []ManifestEntry `json:"samples"`
}

// ManifestEntry records public challenge render metadata and exported filenames
// for one puzzle sample. Ground-truth answers are intentionally omitted.
type ManifestEntry struct {
	ID                string `json:"id"`
	Kind              string `json:"kind"`
	BgMode            string `json:"bg_mode"`
	Lang              string `json:"lang"`
	Width             int    `json:"width"`
	Height            int    `json:"height"`
	ImageFile         string `json:"image_file"`
	PromptImageFile   string `json:"prompt_image_file,omitempty"`
	RawBackgroundFile string `json:"raw_background_file,omitempty"`
	RawOverlayFile    string `json:"raw_overlay_file,omitempty"`
	Prompt            string `json:"prompt,omitempty"`
	PieceY            int    `json:"piece_y,omitempty"`
	PieceSize         int    `json:"piece_size,omitempty"`
	CX                int    `json:"cx,omitempty"`
	CY                int    `json:"cy,omitempty"`
	Radius            int    `json:"radius,omitempty"`
	Track             int    `json:"track,omitempty"`
	Rows              int    `json:"rows,omitempty"`
	Cols              int    `json:"cols,omitempty"`
	Targets           int    `json:"targets,omitempty"`
	SolverPrompt      string `json:"solver_prompt"`
}

func extForMIME(mimeType string) string {
	switch mimeType {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	default:
		return ".bin"
	}
}

// ExportCorpus writes all sample images and a public-only manifest.json to dir.
func ExportCorpus(dir string, samples []Sample) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create export dir: %w", err)
	}
	manifest := Manifest{
		Version: 1,
		Samples: make([]ManifestEntry, 0, len(samples)),
	}
	writeAsset := func(stem, suffix, dataURL string) (string, error) {
		if dataURL == "" {
			return "", nil
		}
		mimeType, raw, err := ParseDataURL(dataURL)
		if err != nil {
			return "", err
		}
		name := stem + suffix + extForMIME(mimeType)
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o644); err != nil {
			return "", err
		}
		return name, nil
	}

	for _, s := range samples {
		imgFile, err := writeAsset(s.ID, "", s.ImageDataURL)
		if err != nil {
			return "", fmt.Errorf("export %s image: %w", s.ID, err)
		}
		promptFile, err := writeAsset(s.ID, "_prompt", s.PromptImageDataURL)
		if err != nil {
			return "", fmt.Errorf("export %s prompt_image: %w", s.ID, err)
		}
		rawBgFile, err := writeAsset(s.ID, "_bg", s.RawBackgroundDataURL)
		if err != nil {
			return "", fmt.Errorf("export %s raw_bg: %w", s.ID, err)
		}
		overlaySuffix := "_overlay"
		switch s.Kind {
		case domain.KindSlider, domain.KindSliderOrbit:
			overlaySuffix = "_piece"
		case domain.KindRotate:
			overlaySuffix = "_disc"
		}
		rawOvFile, err := writeAsset(s.ID, overlaySuffix, s.RawOverlayDataURL)
		if err != nil {
			return "", fmt.Errorf("export %s raw_overlay: %w", s.ID, err)
		}

		manifest.Samples = append(manifest.Samples, ManifestEntry{
			ID:                s.ID,
			Kind:              s.Kind,
			BgMode:            s.BgMode,
			Lang:              s.Lang,
			Width:             s.Width,
			Height:            s.Height,
			ImageFile:         imgFile,
			PromptImageFile:   promptFile,
			RawBackgroundFile: rawBgFile,
			RawOverlayFile:    rawOvFile,
			Prompt:            s.Prompt,
			PieceY:            s.PieceY,
			PieceSize:         s.PieceSz,
			CX:                s.CX,
			CY:                s.CY,
			Radius:            s.Radius,
			Track:             s.Track,
			Rows:              s.Rows,
			Cols:              s.Cols,
			Targets:           s.Targets,
			SolverPrompt:      BuildUserPrompt(s),
		})
	}

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", err
	}
	manifestBytes = append(manifestBytes, '\n')
	manifestPath := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifestPath, manifestBytes, 0o644); err != nil {
		return "", err
	}
	return manifestPath, nil
}
