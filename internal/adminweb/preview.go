package adminweb

import (
	cryptorand "crypto/rand"
	"html/template"
	"math/rand/v2"
	"net/http"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/logic"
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
	"github.com/dkeepersun/BotGuard/internal/service/jigsaw"
	"github.com/dkeepersun/BotGuard/internal/service/mirror"
	"github.com/dkeepersun/BotGuard/internal/service/motion"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
	"github.com/dkeepersun/BotGuard/internal/service/qrcode"
	"github.com/dkeepersun/BotGuard/internal/service/rotate"
	"github.com/dkeepersun/BotGuard/internal/service/shadowanomaly"
	"github.com/dkeepersun/BotGuard/internal/service/slider"
	"github.com/dkeepersun/BotGuard/internal/service/sliderorbit"
	"github.com/dkeepersun/BotGuard/internal/service/slitscan"
	"github.com/dkeepersun/BotGuard/internal/service/spatial"
	"github.com/dkeepersun/BotGuard/internal/service/spatial3d"
	"github.com/dkeepersun/BotGuard/internal/service/traceend"
)

// qrSVG renders an otpauth URI for authenticator apps; empty if it does not
// fit (the secret is shown as text either way).
func qrSVG(uri string) template.HTML {
	c, err := qrcode.Encode([]byte(uri))
	if err != nil {
		return ""
	}
	return template.HTML(c.SVG(200))
}

func previewRand() *rand.Rand {
	var seed [32]byte
	_, _ = cryptorand.Read(seed[:])
	return rand.New(rand.NewChaCha8(seed))
}

// previewSource is the background source a preview asks for with bg: the
// default mix, photos only or procedural only, from the built-in photos.
func (s *Server) previewSource(r *http.Request) imagegen.Source {
	switch r.URL.Query().Get("bg") {
	case domain.BackgroundPhoto:
		return imagegen.Source{Photos: s.Photos, Share: 1}
	case domain.BackgroundProcedural:
		return imagegen.Source{}
	default:
		return imagegen.Source{Photos: s.Photos, Share: 0.5}
	}
}

func (s *Server) previewPage(w http.ResponseWriter, r *http.Request, p *logic.Principal) {
	s.render(w, r, "preview.html", View{Title: "题型预览", Active: "preview", Me: p})
}

// previewAPI generates one sample with its answer, so admins can compare
// kinds before choosing them. It uses the gateway's own generators.
func (s *Server) previewAPI(w http.ResponseWriter, r *http.Request, p *logic.Principal) {
	kind := r.URL.Query().Get("kind")
	rnd := previewRand()
	src := s.previewSource(r)
	lang := prompt.Lang(r.URL.Query().Get("lang"))
	out := map[string]any{"kind": kind, "name": kindNames[kind]}
	switch kind {
	case domain.KindSlider:
		pz, err := slider.Generate(rnd, src)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		out["slider"] = map[string]any{"width": slider.Width, "height": slider.Height, "background": pz.Background, "piece": pz.Piece,
			"piece_y": pz.Y, "piece_size": slider.PieceSize, "answer_x": pz.X}
	case domain.KindSliderOrbit:
		pz, err := sliderorbit.Generate(rnd, src)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		out["orbit"] = map[string]any{"width": sliderorbit.Width, "height": sliderorbit.Height, "background": pz.Background, "piece": pz.Piece,
			"piece_size": sliderorbit.PieceSize, "p0": pz.P0, "p1": pz.P1, "p2": pz.P2,
			"theta0": pz.Theta0, "omega": pz.Omega, "track": sliderorbit.Track,
			"answer_u": pz.U, "answer_x": pz.AnswerX(), "answer_deg": pz.Angle(pz.U)}
	case domain.KindRotate:
		pz, err := rotate.Generate(rnd, src)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		out["rotate"] = map[string]any{"width": rotate.Width, "height": rotate.Height, "background": pz.Background, "disc": pz.Disc,
			"cx": pz.CX, "cy": pz.CY, "radius": pz.Radius, "track": rotate.Track, "angle": pz.Angle}
	case domain.KindJigsaw:
		pz, err := jigsaw.Generate(rnd, src)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		out["jigsaw"] = map[string]any{"width": jigsaw.Width, "height": jigsaw.Height, "image": pz.Image, "rows": jigsaw.Rows, "cols": jigsaw.Cols,
			"swap": []int{pz.A, pz.B}}
	case domain.KindClickText, domain.KindClickOrder, domain.KindClickIcon, domain.KindTraceEnd, domain.KindClickShape, domain.KindClock, domain.KindSpatial,
		domain.KindShadowAnomaly, domain.KindHybridPop, domain.KindGaborPop, domain.KindMotion, domain.KindSlitScan, domain.KindSpatial3D:
		generate := map[string]func(*rand.Rand, imagegen.Source) (click.Puzzle, error){
			domain.KindClickText: clicktext.Generate, domain.KindClickOrder: clicktext.GenerateOrder, domain.KindClickIcon: clickicon.Generate,
			domain.KindTraceEnd: traceend.Generate, domain.KindClickShape: clickshape.Generate, domain.KindClock: clock.Generate,
			domain.KindSpatial: spatial.Generate, domain.KindShadowAnomaly: shadowanomaly.Generate,
			domain.KindHybridPop: hybridpop.Generate, domain.KindGaborPop: gaborpop.Generate,
			domain.KindMotion: motion.Generate, domain.KindSlitScan: slitscan.Generate, domain.KindSpatial3D: spatial3d.Generate,
		}[kind]
		pz, err := generate(rnd, src)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		m := map[string]any{"width": pz.Width, "height": pz.Height, "image": pz.Image, "prompt": pz.Prompts.In(lang),
			"prompt_image": pz.PromptImage, "targets": pz.Targets}
		if pz.Frames > 1 {
			m["frames"] = pz.Frames
			m["fps"] = pz.FPS
		}
		out["click"] = m
	case domain.KindGridCount, domain.KindMirror, domain.KindGestalt:
		generate := map[string]func(*rand.Rand, imagegen.Source) (grid.Puzzle, error){
			domain.KindGridCount: gridcount.Generate, domain.KindMirror: mirror.Generate, domain.KindGestalt: gestalt.Generate,
		}[kind]
		pz, err := generate(rnd, src)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		out["grid"] = map[string]any{"width": pz.Width, "height": pz.Height, "image": pz.Image, "prompt": pz.Prompts.In(lang),
			"prompt_image": pz.PromptImage, "rows": pz.Rows, "cols": pz.Cols, "answer": pz.Answer}
	default:
		http.Error(w, "unknown kind", http.StatusBadRequest)
		return
	}
	s.json(w, out)
}
