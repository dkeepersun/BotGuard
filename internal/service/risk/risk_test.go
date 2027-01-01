package risk

import (
	"reflect"
	"testing"
)

const ua = "Mozilla/5.0 (Macintosh) Chrome/140"

func human() *Signals {
	return &Signals{UserAgent: ua, MsToClick: 2400, PointerMovesBeforeClick: 35, PointerType: "mouse"}
}

func TestCleanBrowserScoresZero(t *testing.T) {
	if a := Assess(human(), Facts{HeaderUA: ua}); a.Score != 0 || len(a.Reasons) != 0 {
		t.Fatalf("%+v", a)
	}
	// A touch tap or keyboard activation without prior pointer moves is normal.
	for _, pt := range []string{"touch", "keyboard", "pen"} {
		s := human()
		s.PointerType, s.PointerMovesBeforeClick = pt, 0
		if a := Assess(s, Facts{HeaderUA: ua}); a.Score != 0 {
			t.Errorf("%s: %+v", pt, a)
		}
	}
}

func TestRulesAndCaps(t *testing.T) {
	cases := map[string]struct {
		mut   func(*Signals, *Facts)
		score int
		want  []string
	}{
		"webdriver":     {func(s *Signals, _ *Facts) { s.Webdriver = true }, 60, []string{ReasonWebdriver}},
		"mouse no move": {func(s *Signals, _ *Facts) { s.PointerMovesBeforeClick = 0 }, 20, []string{ReasonClickWithoutMove}},
		// An invented pointer type is held to the mouse rules.
		"bogus pointer": {func(s *Signals, _ *Facts) { s.PointerType, s.PointerMovesBeforeClick = "MOUSE", 0 }, 20, []string{ReasonClickWithoutMove}},
		// The header copy is cleaned before comparison; the signal must be too.
		"ua padded":    {func(s *Signals, _ *Facts) { s.UserAgent = "  " + ua + "\n" }, 0, nil},
		"fast click":   {func(s *Signals, _ *Facts) { s.MsToClick = 120 }, 15, []string{ReasonFastClick}},
		"ua mismatch":  {func(_ *Signals, f *Facts) { f.HeaderUA = "curl/8" }, 30, []string{ReasonUAHeaderMismatch}},
		"failures cap": {func(_ *Signals, f *Facts) { f.RecentFailures = 9 }, 40, []string{ReasonIPRecentFailures}},
		"fallback":     {func(_ *Signals, f *Facts) { f.Fallback = true }, 0, []string{ReasonFallbackChosen}},
		// The widget always reports how long the page was open.
		"no interaction": {func(s *Signals, _ *Facts) { s.MsToClick = 0 }, 20, []string{ReasonNoInteraction}},
		"windows touch": {func(s *Signals, f *Facts) {
			s.PointerType, s.PointerMovesBeforeClick = "touch", 0
			s.UserAgent, f.HeaderUA = "", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/140"
		}, 10, []string{ReasonDesktopTouch}},
		// iPadOS Safari says Macintosh.
		"ipad touch":          {func(s *Signals, _ *Facts) { s.PointerType, s.PointerMovesBeforeClick = "touch", 0 }, 0, nil},
		"prefix failures":     {func(_ *Signals, f *Facts) { f.PrefixFailures = 10 }, 15, []string{ReasonPrefixFailures}},
		"few prefix failures": {func(_ *Signals, f *Facts) { f.PrefixFailures = 9 }, 0, nil},
		"media mismatch":      {func(s *Signals, _ *Facts) { s.MediaMismatch = true }, 25, []string{ReasonMediaMismatch}},
		"canvas tampered":     {func(s *Signals, _ *Facts) { s.CanvasTampered = true }, 30, []string{ReasonCanvasTampered}},
		"stealth anti-detect": {func(s *Signals, _ *Facts) {
			s.MediaMismatch, s.CanvasTampered = true, true
		}, 55, []string{ReasonCanvasTampered, ReasonMediaMismatch}},
		"headless stack": {func(s *Signals, _ *Facts) {
			s.Webdriver, s.HeadlessUA, s.SoftwareGL = true, true, true
		}, 100, []string{ReasonHeadlessUA, ReasonSoftwareGL, ReasonWebdriver}},
	}
	for name, c := range cases {
		s, f := human(), Facts{HeaderUA: ua}
		c.mut(s, &f)
		a := Assess(s, f)
		if a.Score != c.score || !reflect.DeepEqual(a.Reasons, c.want) {
			t.Errorf("%s: %+v", name, a)
		}
	}
	if a := Assess(nil, Facts{}); a.Score != 40 || !reflect.DeepEqual(a.Reasons, []string{ReasonNoSignals}) {
		t.Fatalf("no signals: %+v", a)
	}
}

func TestAddAndLevel(t *testing.T) {
	a := Assessment{Score: 70, Reasons: []string{"A", "B"}}.Add(Assessment{Score: 50, Reasons: []string{"B", "C"}})
	if a.Score != 100 || !reflect.DeepEqual(a.Reasons, []string{"A", "B", "C"}) {
		t.Fatalf("%+v", a)
	}
	for score, want := range map[int]string{0: LevelLow, 29: LevelLow, 30: LevelMedium, 69: LevelMedium, 70: LevelHigh} {
		if got := Level(score, 30, 70); got != want {
			t.Errorf("%d: %s", score, got)
		}
	}
}

// A widget that started on its own (inline mode) has no click to judge.
func TestAutoStartSkipsClickRules(t *testing.T) {
	s := human()
	s.MsToClick, s.PointerMovesBeforeClick, s.Activation = 120, 0, ActivationAuto
	if a := Assess(s, Facts{HeaderUA: ua}); a.Score != 0 {
		t.Fatalf("auto start: %+v", a)
	}
	s.Activation = ""
	if a := Assess(s, Facts{HeaderUA: ua}); a.Score == 0 {
		t.Fatal("the same signals from a click must score")
	}
	if (*Signals)(nil).AutoStart() {
		t.Fatal("no signals is not an auto start")
	}
}

func TestContradictions(t *testing.T) {
	ua := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/140"
	clean := func() *Signals {
		return &Signals{UserAgent: ua, MsToClick: 1800, PointerMovesBeforeClick: 12, PointerType: PointerMouse}
	}
	cases := []struct {
		name   string
		edit   func(*Signals)
		header string
		want   []string
	}{
		{"clean", func(*Signals) {}, ua, nil},
		{"cdp without webdriver", func(s *Signals) { s.CDP = true }, ua, []string{ComboCDPNoWebdriver}},
		{"cdp with webdriver", func(s *Signals) { s.CDP, s.Webdriver = true, true }, ua, nil},
		{"tampered without webdriver", func(s *Signals) { s.NativeTampered = true }, ua, []string{ComboTamperedNoWebdriver}},
		{"worker mismatch without webdriver", func(s *Signals) { s.WorkerMismatch = true }, ua, []string{ComboWorkerNoWebdriver}},
		{"worker mismatch with webdriver", func(s *Signals) { s.WorkerMismatch, s.Webdriver = true, true }, ua, nil},
		{"canvas tampered without webdriver", func(s *Signals) { s.CanvasTampered = true }, ua, []string{ComboCanvasNoWebdriver}},
		{"canvas tampered with webdriver", func(s *Signals) { s.CanvasTampered, s.Webdriver = true, true }, ua, nil},
		{"flagged canvas, no move", func(s *Signals) { s.PointerMovesBeforeClick, s.CanvasTampered = 0, true }, ua, []string{ComboCanvasNoWebdriver}},
		{"flagged media, no move", func(s *Signals) { s.PointerMovesBeforeClick, s.MediaMismatch = 0, true }, ua, nil},
		{"flagged worker, no move", func(s *Signals) { s.PointerMovesBeforeClick, s.WorkerMismatch = 0, true }, ua, []string{ComboWorkerNoWebdriver}},
		{"clean, no move", func(s *Signals) { s.PointerMovesBeforeClick = 0 }, ua, []string{ComboCleanNoMove}},
		{"touch, no move", func(s *Signals) { s.PointerMovesBeforeClick, s.PointerType = 0, PointerTouch }, ua, nil},
		{"auto start, no move", func(s *Signals) { s.PointerMovesBeforeClick, s.Activation = 0, ActivationAuto }, ua, nil},
		{"flagged env, no move", func(s *Signals) { s.PointerMovesBeforeClick, s.SoftwareGL = 0, true }, ua, nil},
		{"clean, untrusted", func(s *Signals) { s.UntrustedEvent = true }, ua, []string{ComboCleanUntrusted}},
		{"clean, ua mismatch", func(*Signals) {}, "curl/8", []string{ComboCleanUAMismatch}},
		{"clean, no header ua", func(*Signals) {}, "", nil},
		{"clean, no interaction", func(s *Signals) { s.MsToClick, s.PointerMovesBeforeClick = 0, 0 }, ua, []string{ComboCleanNoInteraction}},
	}
	for _, c := range cases {
		s := clean()
		c.edit(s)
		if got := Contradictions(s, c.header); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if Contradictions(nil, ua) != nil {
		t.Error("nil signals")
	}
}

func TestWorkerMismatchAndUnsealedSignals(t *testing.T) {
	s := human()
	s.WorkerMismatch = true
	if !s.EnvFlagged() {
		t.Fatal("WorkerMismatch must flag EnvFlagged")
	}
	if a := Assess(s, Facts{HeaderUA: ua}); a.Score != 45 || !reflect.DeepEqual(a.Reasons, []string{ReasonWorkerMismatch}) {
		t.Fatalf("worker mismatch: %+v", a)
	}
	sm := human()
	sm.MediaMismatch = true
	if !sm.EnvFlagged() {
		t.Fatal("MediaMismatch must flag EnvFlagged")
	}
	sc := human()
	sc.CanvasTampered = true
	if !sc.EnvFlagged() {
		t.Fatal("CanvasTampered must flag EnvFlagged")
	}
	if a := Assess(human(), Facts{HeaderUA: ua, UnsealedSignalsScore: 30}); a.Score != 30 || !reflect.DeepEqual(a.Reasons, []string{ReasonUnsealedSignals}) {
		t.Fatalf("unsealed signals: %+v", a)
	}
	// Missing signals already score NO_SIGNALS (40) without adding UNSEALED_SIGNALS.
	if a := Assess(nil, Facts{HeaderUA: ua, UnsealedSignalsScore: 30}); a.Score != 40 || !reflect.DeepEqual(a.Reasons, []string{ReasonNoSignals}) {
		t.Fatalf("nil signals with unsealed score: %+v", a)
	}
}

func TestClientHintsMismatch(t *testing.T) {
	winUA := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/140.0.0.0 Safari/537.36"
	macUA := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/140.0.0.0 Safari/537.36"
	andUA := "Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 Chrome/140.0.0.0 Mobile Safari/537.36"
	iosUA := "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1"

	cleanCases := []Facts{
		{HeaderUA: macUA}, // Safari / Firefox / unit tests without Sec-CH-UA headers
		{HeaderUA: winUA, SecCHUA: `"Chromium";v="140", "Google Chrome";v="140"`, SecCHUAPlatform: `"Windows"`, SecCHUAMobile: "?0", SecFetchMode: "cors"},
		{HeaderUA: macUA, SecCHUAPlatform: `"macOS"`, SecCHUAMobile: "?0", SecFetchMode: "same-origin"},
		{HeaderUA: andUA, SecCHUAPlatform: `"Android"`, SecCHUAMobile: "?1", SecFetchMode: "cors"},
		{HeaderUA: iosUA, SecFetchMode: "cors"},
	}
	for i, f := range cleanCases {
		s := human()
		s.UserAgent = f.HeaderUA
		if a := Assess(s, f); a.Score != 0 {
			t.Errorf("clean case %d: %+v", i, a)
		}
	}

	badCases := map[string]Facts{
		"headless ch-ua":       {HeaderUA: winUA, SecCHUA: `"Chromium";v="140", "HeadlessChrome";v="140"`},
		"phantom ch-ua":        {HeaderUA: winUA, SecCHUA: `"PhantomJS";v="2"`},
		"linux hint on win ua": {HeaderUA: winUA, SecCHUAPlatform: `"Linux"`},
		"win hint on mac ua":   {HeaderUA: macUA, SecCHUAPlatform: `"Windows"`},
		"linux hint on and ua": {HeaderUA: andUA, SecCHUAPlatform: `"Linux"`},
		"macos hint on ios ua": {HeaderUA: iosUA, SecCHUAPlatform: `"macOS"`},
		"mobile hint desktop":  {HeaderUA: winUA, SecCHUAMobile: "?1"},
		"navigate fetch mode":  {HeaderUA: winUA, SecFetchMode: "navigate"},
	}
	for name, f := range badCases {
		s := human()
		s.UserAgent = f.HeaderUA
		if a := Assess(s, f); a.Score != 35 || !reflect.DeepEqual(a.Reasons, []string{ReasonClientHintsMismatch}) {
			t.Errorf("%s: %+v", name, a)
		}
	}
}

func TestTLSUAMismatch(t *testing.T) {
	chromeUA := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/140.0.0.0 Safari/537.36"
	const browserJA4 = "t13d1516h2_8daaf6152771_b0da82dd1658"

	for name, f := range map[string]Facts{
		"no fingerprint":        {HeaderUA: chromeUA, Origin: "https://a.example"},
		"normal browser ja4":    {HeaderUA: chromeUA, Origin: "https://a.example", TLSFingerprint: browserJA4},
		"quic browser ja4":      {HeaderUA: chromeUA, Origin: "https://a.example", TLSFingerprint: "q13d0612h3_8daaf6152771_b0da82dd1658"},
		"ip origin with sni i":  {HeaderUA: chromeUA, Origin: "https://192.0.2.1:8443", TLSFingerprint: "t13i1516h2_8daaf6152771_b0da82dd1658"},
		"app origin with sni i": {HeaderUA: chromeUA, Origin: "app://com.example.shop", TLSFingerprint: "t13i1516h2_8daaf6152771_b0da82dd1658"},
		"proxy says browser":    {HeaderUA: chromeUA, Origin: "https://a.example", TLSFingerprint: "browser"},
		"non-browser ua":        {HeaderUA: "Go-http-client/2.0", Origin: "https://a.example", TLSFingerprint: "bot"},
	} {
		s := human()
		s.UserAgent = f.HeaderUA
		if a := Assess(s, f); a.Score != 0 {
			t.Errorf("%s: %+v", name, a)
		}
	}

	for name, fp := range map[string]string{
		"no alpn":         "t13d151600_8daaf6152771_b0da82dd1658",
		"few ciphers":     "t13d0416h2_8daaf6152771_b0da82dd1658",
		"few extensions":  "t13d1504h2_8daaf6152771_b0da82dd1658",
		"tls 1.0":         "t10d1516h2_8daaf6152771_b0da82dd1658",
		"tls 1.1":         "t11d1516h2_8daaf6152771_b0da82dd1658",
		"ip sni domain":   "t13i1516h2_8daaf6152771_b0da82dd1658",
		"token bot":       "bot",
		"token script":    "script",
		"token non-brows": "non-browser",
	} {
		s := human()
		s.UserAgent = chromeUA
		a := Assess(s, Facts{HeaderUA: chromeUA, Origin: "https://a.example", TLSFingerprint: fp})
		if a.Score != 45 || !reflect.DeepEqual(a.Reasons, []string{ReasonTLSUAMismatch}) {
			t.Errorf("%s (%s): %+v", name, fp, a)
		}
	}
}

func TestASNClassIDCNetwork(t *testing.T) {
	chromeUA := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/140.0.0.0 Safari/537.36"
	s := human()
	s.UserAgent = chromeUA

	for _, cleanASN := range []string{"", "residential", "isp", "mobile", "cellular", "business", "education", "type=residential;asn=4134"} {
		if a := Assess(s, Facts{HeaderUA: chromeUA, ASNClass: cleanASN}); a.Score != 0 || len(a.Reasons) != 0 {
			t.Errorf("clean ASNClass %q scored: %+v", cleanASN, a)
		}
		if hm := HeaderMismatches(s, Facts{HeaderUA: chromeUA, ASNClass: cleanASN}); len(hm) != 0 {
			t.Errorf("clean ASNClass %q flagged HeaderMismatches: %v", cleanASN, hm)
		}
	}

	for _, idcASN := range []string{"idc", "IDC", "hosting", "datacenter", "data_center", "data-center", "cloud", "vps", "colocation", "type=hosting;asn=14061"} {
		a := Assess(s, Facts{HeaderUA: chromeUA, ASNClass: idcASN})
		if a.Score != 25 || !reflect.DeepEqual(a.Reasons, []string{ReasonIDCNetwork}) {
			t.Errorf("IDC ASNClass %q: got %+v, want score=25 [%s]", idcASN, a, ReasonIDCNetwork)
		}
		hm := HeaderMismatches(s, Facts{HeaderUA: chromeUA, ASNClass: idcASN})
		if !reflect.DeepEqual(hm, []string{ReasonIDCNetwork}) {
			t.Errorf("IDC ASNClass %q HeaderMismatches: got %v", idcASN, hm)
		}
	}
}
