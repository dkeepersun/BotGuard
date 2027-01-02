package logic

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/service/click"
	"github.com/dkeepersun/BotGuard/internal/service/grid"
	"github.com/dkeepersun/BotGuard/internal/service/intent"
	"github.com/dkeepersun/BotGuard/internal/service/pow"
	"github.com/dkeepersun/BotGuard/internal/service/prompt"
	"github.com/dkeepersun/BotGuard/internal/service/risk"
	"github.com/dkeepersun/BotGuard/internal/service/signature"
	"github.com/dkeepersun/BotGuard/internal/service/sliderorbit"
)

func sealSignalsV2ForTest(t *testing.T, g *Gateway, sig risk.Signals, appKey, action, challengeID string, ts int64) string {
	t.Helper()
	bucketStr, keyHex := g.SignalSeal()
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := json.Marshal(sig)
	if err != nil {
		t.Fatal(err)
	}
	var nonce [12]byte
	_, _ = rand.Read(nonce[:])
	cipherText := make([]byte, len(plain))
	var blockIn [28]byte
	copy(blockIn[:12], "bg-seal-enc\x00")
	copy(blockIn[12:24], nonce[:])
	for off, counter := 0, uint32(0); off < len(plain); off, counter = off+32, counter+1 {
		binary.BigEndian.PutUint32(blockIn[24:28], counter)
		sh := hmac.New(sha256.New, key)
		sh.Write(blockIn[:])
		stream := sh.Sum(nil)
		end := min(len(plain), off+32)
		for i := off; i < end; i++ {
			cipherText[i] = plain[i] ^ stream[i-off]
		}
	}
	header := fmt.Sprintf("v2.%s.%d.%s.%s",
		bucketStr, ts,
		base64.RawURLEncoding.EncodeToString(nonce[:]),
		base64.RawURLEncoding.EncodeToString(cipherText))
	mh := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mh, "bg-seal-mac-v2\x00%s\x00%d:%s\x00%d:%s\x00%d:%s",
		header, len(appKey), appKey, len(action), action, len(challengeID), challengeID)
	return header + "." + base64.RawURLEncoding.EncodeToString(mh.Sum(nil))
}

func TestL4FiveNewChallengeKindsRealGenerators(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// Exercise all 9 real pure-Go L4 generators (no mock overrides) through Issue -> Solve -> Verify!
	for _, kind := range []string{
		domain.KindSliderOrbit,
		domain.KindMotion,
		domain.KindSlitScan,
		domain.KindShadowAnomaly,
		domain.KindHybridPop,
		domain.KindGaborPop,
		domain.KindTraceEnd,
		domain.KindSpatial3D,
		domain.KindGestalt,
	} {
		actName := "l4_" + kind
		h.apps.apps[appA].Actions[actName] = domain.ActionPolicy{
			Enabled: true, Mode: domain.ModeInteractive, Kinds: []string{kind}, Puzzles: 2, Difficulty: 8,
		}
		ch, _, err := h.g.Issue(ctx, IssueInput{
			AppKey: appA, Action: actName, Origin: originA, ClientIP: h.ip, Signals: clean(), Lang: "en-US",
		})
		if err != nil {
			t.Fatalf("%s issue failed: %v", kind, err)
		}
		if ch.Kind != kind {
			t.Fatalf("got kind %s, want %s", ch.Kind, kind)
		}

		// Extract private ground truth via h.g.Keys.Open to build a genuine human answer.
		_, priv, err := h.g.Keys.Open(ch.Challenge)
		if err != nil {
			t.Fatal(err)
		}
		var st sealedState
		if err := json.Unmarshal(priv, &st); err != nil {
			t.Fatal(err)
		}

		var ans *SliderAnswer
		switch kind {
		case domain.KindSliderOrbit:
			if ch.Orbit == nil || ch.Orbit.Track != sliderorbit.Track {
				t.Fatalf("slider_orbit missing orbit render: %+v", ch.Orbit)
			}
			ans = &SliderAnswer{X: float64(st.X), Trajectory: humanDrag(float64(st.X)), FirstMoveMs: 420}
		case domain.KindMotion:
			if ch.Click == nil || ch.Click.Frames != 10 || ch.Click.FPS != 18 || len(st.Targets) != 1 {
				t.Fatalf("motion missing frames/fps render: %+v", ch.Click)
			}
			ans = &SliderAnswer{
				Clicks:       [][3]float64{{1150, st.Targets[0].X, st.Targets[0].Y}},
				MovesBetween: []int{7},
				DwellMs:      []float64{74},
				FirstMoveMs:  310,
			}
		case domain.KindSlitScan:
			if ch.Click == nil || ch.Click.Frames != 12 || ch.Click.FPS != 20 || len(st.Targets) != 1 || ch.Click.PromptImage == "" {
				t.Fatalf("slit_scan missing frames/fps/prompt_image render: %+v", ch.Click)
			}
			ans = &SliderAnswer{
				Clicks:       [][3]float64{{1210, st.Targets[0].X, st.Targets[0].Y}},
				MovesBetween: []int{8},
				DwellMs:      []float64{79},
				FirstMoveMs:  340,
			}
		case domain.KindShadowAnomaly, domain.KindHybridPop, domain.KindGaborPop:
			if ch.Click == nil || len(st.Targets) != 1 {
				t.Fatalf("%s missing 1-Tap click render: %+v", kind, ch.Click)
			}
			if (kind == domain.KindHybridPop) != (ch.Click.PromptImage != "") {
				t.Fatalf("%s unexpected prompt_image=%q", kind, ch.Click.PromptImage)
			}
			ans = &SliderAnswer{
				Clicks:       [][3]float64{{1120, st.Targets[0].X, st.Targets[0].Y}},
				MovesBetween: []int{6},
				DwellMs:      []float64{82},
				FirstMoveMs:  290,
			}
		case domain.KindTraceEnd, domain.KindSpatial3D:
			if ch.Click == nil || len(st.Targets) != 2 {
				t.Fatalf("%s missing click render: %+v", kind, ch.Click)
			}
			ans = &SliderAnswer{
				Clicks:       [][3]float64{{1600, st.Targets[0].X, st.Targets[0].Y}, {2520, st.Targets[1].X, st.Targets[1].Y}},
				MovesBetween: []int{6, 12},
				DwellMs:      []float64{69, 91},
				FirstMoveMs:  410,
			}
		case domain.KindGestalt:
			if ch.Grid == nil || st.Grid == nil || len(st.Grid.Cells) < 2 {
				t.Fatalf("gestalt missing grid render: %+v", ch.Grid)
			}
			var clicks [][3]float64
			var moves []int
			var dwells []float64
			tm := 1500.0
			for i, cell := range st.Grid.Cells {
				x0, y0, x1, y1 := grid.Cell(st.Grid.Width, st.Grid.Height, st.Grid.Rows, st.Grid.Cols, cell)
				clicks = append(clicks, [3]float64{tm, 0.5 * (x0 + x1), 0.5 * (y0 + y1)})
				moves = append(moves, 5+i*3)
				dwells = append(dwells, 72+float64(i)*14)
				tm += 760 + float64(i)*190
			}
			ans = &SliderAnswer{Clicks: clicks, MovesBetween: moves, DwellMs: dwells, FirstMoveMs: 390}
		}

		sol, err := h.solveWith(ch, ans, clean())
		if err != nil {
			t.Fatalf("%s solve failed: %v", kind, err)
		}
		v, err := h.verify(sol.Token, actName, "req-"+kind)
		if err != nil || !v.Success || v.ChallengeKind != kind {
			t.Fatalf("%s verify failed: %+v %v", kind, v, err)
		}
	}
}

func TestChallengeGrindingEscalatesLocksHardestAndBlocks(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	h.g.Settings.GrindingEscalateThreshold = 3
	h.g.Settings.GrindingBlockThreshold = 5
	ctx := context.Background()

	h.apps.apps[appA].Actions["grind_act"] = domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInteractive,
		Kinds: []string{domain.KindSlider, domain.KindSpatial3D}, Puzzles: 2, Difficulty: 16,
	}

	// First 3 uncompleted interactive issues are normal; 4th triggers CHALLENGE_GRINDING (+50) & locks hardest kind (spatial_3d).
	for i := 0; i < 3; i++ {
		if _, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "grind_act", Origin: originA, ClientIP: h.ip, Signals: clean()}); err != nil {
			t.Fatalf("issue %d: %v", i, err)
		}
	}
	ch4, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "grind_act", Origin: originA, ClientIP: h.ip, Signals: clean()})
	if err != nil || ch4.Kind != domain.KindSpatial3D {
		t.Fatalf("expected hardest kind spatial_3d on 4th unsolved issue, got %+v %v", ch4, err)
	}
	_, priv, _ := h.g.Keys.Open(ch4.Challenge)
	var st sealedState
	_ = json.Unmarshal(priv, &st)
	if !slices.Contains(st.Reasons, risk.ReasonChallengeGrinding) || st.Score < 50 {
		t.Fatalf("expected CHALLENGE_GRINDING +50 in sealed state: %+v", st)
	}

	// 5th unsolved issue hits GrindingBlockThreshold (5) -> 429 RATE_LIMITED!
	ch5, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "grind_act", Origin: originA, ClientIP: h.ip, Signals: clean()})
	if err != nil {
		t.Fatalf("5th issue (count was 4 < 5) should be last allowed: %v", err)
	}
	if _, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "grind_act", Origin: originA, ClientIP: h.ip, Signals: clean()}); code(err) != "RATE_LIMITED" {
		t.Fatalf("6th issue (count=5 >= block=5) must return RATE_LIMITED, got %v", err)
	}

	// Completing ch5 clears the grinding counter immediately!
	human := &SliderAnswer{Clicks: [][3]float64{{1700, 62, 48}, {2600, 224, 83}, {3350, 137, 158}}, MovesBetween: []int{3, 12, 9}}
	if _, err := h.solveWith(ch5, human, clean()); err != nil {
		t.Fatalf("solve ch5 failed: %v", err)
	}
	if _, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "grind_act", Origin: originA, ClientIP: h.ip, Signals: clean()}); err != nil {
		t.Fatalf("after valid solve, grinding counter should be cleared: %v", err)
	}
}

func TestSealedSignalsV2WindowChallengeBindingAndSplitSession(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	ctx := context.Background()
	chromeUA := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/140.0.0.0 Safari/537.36"
	sig := *clean()
	sig.UserAgent = chromeUA

	// 1. Valid v2 seal on Issue (empty challengeID) and bound to ch.ChallengeID on Solve -> clean low risk.
	issueSeal := sealSignalsV2ForTest(t, h.g, sig, appA, "slide", "", h.clock.Unix())
	ch, _, err := h.g.Issue(ctx, IssueInput{
		AppKey: appA, Action: "slide", Origin: originA, ClientIP: h.ip,
		HeaderUA: chromeUA, TLSFingerprint: "t13d1516h2_8daaf6152771_b0da82dd1658",
		SignalsSealed: issueSeal,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Replaying Issue's v2 seal onto Solve fails challenge_id HMAC binding -> triggers SESSION_MISMATCH + NO_SIGNALS!
	nonces, _ := pow.Solve(ch.Algorithm, ch.ChallengeID, ch.Params)
	h.clock = h.clock.Add(2 * time.Second)
	solReplay, _, err := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: ch.Challenge, Nonces: nonces, Origin: originA, ClientIP: h.ip,
		HeaderUA: "python-requests/2.32", TLSFingerprint: "bot",
		Answer:        &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX)},
		SignalsSealed: issueSeal, // wrong challenge_id!
	})
	if err != nil {
		t.Fatal(err)
	}
	vReplay, err := h.verify(solReplay.Token, "slide", "r-split-session")
	if err != nil || !vReplay.Success {
		t.Fatalf("verify: %+v %v", vReplay, err)
	}
	for _, want := range []string{risk.ReasonSessionMismatch, risk.ReasonNoSignals, risk.ReasonCriticalRisk} {
		// Note: ChromeUA vs python-requests + stripped seal + missing signals = 35+40 = 75 (high); if TLS_UA_MISMATCH not triggered on non-browser UA, check SESSION_MISMATCH & NO_SIGNALS!
		if want != risk.ReasonCriticalRisk && !slices.Contains(vReplay.RiskReasons, want) {
			t.Fatalf("expected %s in split-session reasons, got %v (level=%s)", want, vReplay.RiskReasons, vReplay.RiskLevel)
		}
	}
	if vReplay.RiskLevel != risk.LevelHigh {
		t.Fatalf("expected high risk_level on split-session solve, got %s (%v)", vReplay.RiskLevel, vReplay.RiskReasons)
	}

	// 2. Expired v2 seal (> 60s + skew old) is rejected by OpenSealedSignalsFor.
	expiredSeal := sealSignalsV2ForTest(t, h.g, sig, appA, "slide", "", h.clock.Unix()-75)
	if _, ok := h.g.OpenSealedSignalsFor(expiredSeal, appA, "slide", ""); ok {
		t.Fatal("expected 75s-old v2 seal to be rejected outside 60s window")
	}

	// 3. Properly bound v2 seal with matching challengeID passes cleanly with 0 risk reasons!
	freshIssueSeal := sealSignalsV2ForTest(t, h.g, sig, appA, "slide", "", h.clock.Unix())
	ch2, _, err := h.g.Issue(ctx, IssueInput{
		AppKey: appA, Action: "slide", Origin: originA, ClientIP: h.ip,
		HeaderUA: chromeUA, SignalsSealed: freshIssueSeal,
	})
	if err != nil {
		t.Fatal(err)
	}
	nonces2, _ := pow.Solve(ch2.Algorithm, ch2.ChallengeID, ch2.Params)
	h.clock = h.clock.Add(2 * time.Second)
	solveSeal2 := sealSignalsV2ForTest(t, h.g, sig, appA, "slide", ch2.ChallengeID, h.clock.Unix())
	solClean, _, err := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: ch2.Challenge, Nonces: nonces2, Origin: originA, ClientIP: h.ip,
		HeaderUA:      chromeUA,
		Answer:        &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX)},
		SignalsSealed: solveSeal2,
	})
	if err != nil {
		t.Fatal(err)
	}
	vClean, err := h.verify(solClean.Token, "slide", "r-v2-clean")
	if err != nil || !vClean.Success || vClean.RiskLevel != risk.LevelLow || len(vClean.RiskReasons) != 0 {
		t.Fatalf("clean v2 round-trip: %+v %v", vClean, err)
	}
}

func TestExactIPBindingAndIntentRateLimiting(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	ctx := context.Background()

	h.apps.apps[appA].Actions["strict_pay"] = domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInvisible, Puzzles: 2, Difficulty: 8,
		RequireIntent: true, RejectExactIPChange: true,
	}
	h.g.Settings.IntentChallengePerMinute = 2
	h.g.Settings.IntentFailureBlockThreshold = 2

	ip1 := netip.MustParseAddr("192.0.2.10")
	ip2SameSubnet := netip.MustParseAddr("192.0.2.55") // same /24, different /32!

	subj := "order:8888"
	subjHash, _ := intent.HashSubject(subj)
	ticket, err := intent.Sign(appA, keyA, []byte(secretA), "strict_pay", subj, 5*time.Minute, h.clock)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Issue from ip1, Solve from ip1, Verify with client_ip = ip2SameSubnet -> rejected with VERIFY_IP_CHANGED!
	ch1, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "strict_pay", Intent: ticket, Origin: originA, ClientIP: ip1, Signals: clean()})
	if err != nil {
		t.Fatal(err)
	}
	ns1, _ := pow.Solve(ch1.Algorithm, ch1.ChallengeID, ch1.Params)
	sol1, _, err := h.g.Solve(ctx, SolveInput{AppKey: appA, Challenge: ch1.Challenge, Nonces: ns1, Origin: originA, ClientIP: ip1, Signals: clean()})
	if err != nil {
		t.Fatal(err)
	}
	vOut, err := h.verifyFull(sol1.Token, "strict_pay", "r-exact-ip-1", ip2SameSubnet.String(), subjHash)
	if err != nil || vOut.Success || vOut.Reason != repositoryReasonIPChanged() {
		t.Fatalf("expected VERIFY_IP_CHANGED on same-/24 /32 drift when RejectExactIPChange=true, got %+v %v", vOut, err)
	}
	// Fail-closed check: omitting client_ip when RejectExactIPChange=true must ALSO reject
	// with VERIFY_IP_CHANGED and leave the token unconsumed!
	vOmitted, err := h.verifyFull(sol1.Token, "strict_pay", "r-exact-ip-1-omitted", "", subjHash)
	if err != nil || vOmitted.Success || vOmitted.Reason != repositoryReasonIPChanged() {
		t.Fatalf("expected fail-closed VERIFY_IP_CHANGED when client_ip omitted on RejectExactIPChange=true, got %+v %v", vOmitted, err)
	}
	// Pre-consumption VERIFY_IP_CHANGED rejections must NOT consume the token:
	// verifying next with the true solver IP succeeds, and a subsequent retry
	// with a fresh request_id reports TOKEN_CONSUMED.
	vRetryOK, err := h.verifyFull(sol1.Token, "strict_pay", "r-exact-ip-1-true-ip", ip1.String(), subjHash)
	if err != nil || !vRetryOK.Success {
		t.Fatalf("expected token to remain unconsumed after VERIFY_IP_CHANGED rejection, got %+v %v", vRetryOK, err)
	}
	vAfterConsume, err := h.verifyFull(sol1.Token, "strict_pay", "r-exact-ip-1-after", ip1.String(), subjHash)
	if err != nil || vAfterConsume.Success || vAfterConsume.Reason != "TOKEN_CONSUMED" {
		t.Fatalf("expected TOKEN_CONSUMED after successful consume, got %+v %v", vAfterConsume, err)
	}

	// Non-blocking action (RejectExactIPChange=false): same-/24 /32 drift on /v1/verify
	// passes and appends EXACT_IP_CHANGED to risk_reasons; reusing the same request_id
	// with another /32 in the same /24 raises 409 IDEMPOTENCY_CONFLICT!
	chObs, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "login", Origin: originA, ClientIP: ip1, Signals: clean()})
	if err != nil {
		t.Fatal(err)
	}
	nsObs, _ := pow.Solve(chObs.Algorithm, chObs.ChallengeID, chObs.Params)
	solObs, _, err := h.g.Solve(ctx, SolveInput{AppKey: appA, Challenge: chObs.Challenge, Nonces: nsObs, Origin: originA, ClientIP: ip1, Signals: clean(), ASNClass: "datacenter"})
	if err != nil {
		t.Fatal(err)
	}
	vObs, err := h.verifyFull(solObs.Token, "login", "r-obs-exact-1", ip2SameSubnet.String(), "")
	if err != nil || !vObs.Success || !slices.Contains(vObs.RiskReasons, risk.ReasonExactIPChanged) || !slices.Contains(vObs.RiskReasons, risk.ReasonIDCNetwork) {
		t.Fatalf("expected PASS with EXACT_IP_CHANGED and IDC_NETWORK, got %+v %v", vObs, err)
	}
	if _, err := h.verifyFull(solObs.Token, "login", "r-obs-exact-1", ip1.String(), ""); code(err) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("expected 409 IDEMPOTENCY_CONFLICT when reusing request_id with different /32 in same /24, got %v", err)
	}

	// 2. Issue from ip1, Solve from ip2SameSubnet (proxy pool swap within /24), Verify from ip2SameSubnet -> ALSO rejected with VERIFY_IP_CHANGED!
	ch2, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "strict_pay", Intent: ticket, Origin: originA, ClientIP: ip1, Signals: clean()})
	if err != nil {
		t.Fatal(err)
	}
	ns2, _ := pow.Solve(ch2.Algorithm, ch2.ChallengeID, ch2.Params)
	sol2, _, err := h.g.Solve(ctx, SolveInput{AppKey: appA, Challenge: ch2.Challenge, Nonces: ns2, Origin: originA, ClientIP: ip2SameSubnet, Signals: clean()})
	if err != nil {
		t.Fatal(err)
	}
	vOut2, err := h.verifyFull(sol2.Token, "strict_pay", "r-exact-ip-2", ip2SameSubnet.String(), subjHash)
	if err != nil || vOut2.Success || vOut2.Reason != repositoryReasonIPChanged() {
		t.Fatalf("expected VERIFY_IP_CHANGED on Issue->Solve /32 drift, got %+v %v", vOut2, err)
	}

	// 3. 3rd issue on same intent_hash (> quota=2) adds INTENT_HIGH_RATE (+35); > 6 (3x quota) returns 429 RATE_LIMITED across rotating IPs!
	ch3, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "strict_pay", Intent: ticket, Origin: originA, ClientIP: netip.MustParseAddr("198.51.100.1"), Signals: clean()})
	if err != nil {
		t.Fatal(err)
	}
	_, priv3, _ := h.g.Keys.Open(ch3.Challenge)
	var st3 sealedState
	_ = json.Unmarshal(priv3, &st3)
	if !slices.Contains(st3.Reasons, risk.ReasonIntentHighRate) {
		t.Fatalf("expected INTENT_HIGH_RATE on 3rd issue for same intent_hash, got %v", st3.Reasons)
	}
	for k := 4; k <= 6; k++ {
		_, _, _ = h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "strict_pay", Intent: ticket, Origin: originA, ClientIP: netip.MustParseAddr(fmt.Sprintf("198.51.100.%d", k)), Signals: clean()})
	}
	if _, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "strict_pay", Intent: ticket, Origin: originA, ClientIP: netip.MustParseAddr("203.0.113.99"), Signals: clean()}); code(err) != "RATE_LIMITED" {
		t.Fatalf("expected 429 RATE_LIMITED when single intent_hash exceeds 3x per-minute limit across IPs, got %v", err)
	}

	// 4. IPv4-mapped IPv6 addresses (::ffff:a.b.c.d) must unmap to their IPv4 /32
	// bucket rather than collapsing into ::/64: distinct mapped IPv4s must not
	// collide on RejectExactIPChange, and ::ffff:192.0.2.10 must match 192.0.2.10.
	subjMap := "order:9999"
	subjMapHash, _ := intent.HashSubject(subjMap)
	ticketMap, err := intent.Sign(appA, keyA, []byte(secretA), "strict_pay", subjMap, 5*time.Minute, h.clock)
	if err != nil {
		t.Fatal(err)
	}
	mappedIP1 := netip.MustParseAddr("::ffff:192.0.2.10")
	mappedIP2 := netip.MustParseAddr("::ffff:192.0.2.55")
	chMap, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "strict_pay", Intent: ticketMap, Origin: originA, ClientIP: mappedIP1, Signals: clean()})
	if err != nil {
		t.Fatal(err)
	}
	nsMap, _ := pow.Solve(chMap.Algorithm, chMap.ChallengeID, chMap.Params)
	solMap, _, err := h.g.Solve(ctx, SolveInput{AppKey: appA, Challenge: chMap.Challenge, Nonces: nsMap, Origin: originA, ClientIP: ip1, Signals: clean()})
	if err != nil {
		t.Fatal(err)
	}
	vMapDiff, err := h.verifyWithUserIP(solMap.Token, "strict_pay", "r-mapped-diff", mappedIP2, subjMapHash)
	if err != nil || vMapDiff.Success || vMapDiff.Reason != repositoryReasonIPChanged() {
		t.Fatalf("distinct IPv4-mapped IPv6 addresses must not collide on RejectExactIPChange: %+v %v", vMapDiff, err)
	}
	vMapSame, err := h.verifyWithUserIP(solMap.Token, "strict_pay", "r-mapped-same", mappedIP1, subjMapHash)
	if err != nil || !vMapSame.Success {
		t.Fatalf("::ffff:192.0.2.10 must match 192.0.2.10 on RejectExactIPChange: %+v %v", vMapSame, err)
	}
}

func repositoryReasonIPChanged() string { return "VERIFY_IP_CHANGED" }

func (h *harness) verifyWithUserIP(token, action, reqID string, userIP netip.Addr, intentHash string) (*VerifyOutput, error) {
	bodyMap := map[string]string{"app_key": appA, "token": token, "action": action, "request_id": reqID, "client_ip": userIP.String()}
	if intentHash != "" {
		bodyMap["intent_hash"] = intentHash
	}
	raw, _ := json.Marshal(bodyMap)
	ts := strconv.FormatInt(h.clock.Unix(), 10)
	var nb [12]byte
	_, _ = rand.Read(nb[:])
	nonce := "nonce_" + hex.EncodeToString(nb[:])
	sig := signVerifyTest(secretA, ts, nonce, raw)
	return h.g.Verify(context.Background(), VerifyInput{
		ClientIP: h.ip, SecretID: keyA, Timestamp: ts, Nonce: nonce, Signature: sig, Body: raw,
		AppKey: appA, Token: token, Action: action, RequestID: reqID, UserIP: userIP, IntentHash: intentHash,
	})
}

func (h *harness) verifyFull(token, action, reqID, clientIP, intentHash string) (*VerifyOutput, error) {
	bodyMap := map[string]string{"app_key": appA, "token": token, "action": action, "request_id": reqID}
	if clientIP != "" {
		bodyMap["client_ip"] = clientIP
	}
	if intentHash != "" {
		bodyMap["intent_hash"] = intentHash
	}
	raw, _ := json.Marshal(bodyMap)
	ts := strconv.FormatInt(h.clock.Unix(), 10)
	var nb [12]byte
	_, _ = rand.Read(nb[:])
	nonce := "nonce_" + hex.EncodeToString(nb[:])
	sig := signVerifyTest(secretA, ts, nonce, raw)
	return h.g.Verify(context.Background(), VerifyInput{
		ClientIP: h.ip, SecretID: keyA, Timestamp: ts, Nonce: nonce, Signature: sig, Body: raw,
		AppKey: appA, Token: token, Action: action, RequestID: reqID, UserIPRaw: clientIP, IntentHash: intentHash,
	})
}

func signVerifyTest(secret, ts, nonce string, body []byte) string {
	tUnix, _ := strconv.ParseInt(ts, 10, 64)
	return signature.Sign([]byte(secret), signature.Canonical("POST", "/v1/verify", tUnix, nonce, body))
}

func TestL4FortressAndStrictTwoRoundHeterogeneousStepUp(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	ctx := context.Background()

	// Fortress action offering slider (drag family) + spatial (click family).
	h.apps.apps[appA].Actions["fortress_vault"] = domain.ActionPolicy{
		Enabled:       true,
		Mode:          domain.ModeAdaptive,
		Kinds:         []string{domain.KindSlider, domain.KindSpatial},
		Puzzles:       2,
		Difficulty:    16,
		SecurityLevel: domain.SecurityFortress,
	}

	// 1. Even a clean low-risk browser in Fortress mode NEVER gets invisible on Round 1!
	r1, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "fortress_vault", Origin: originA, ClientIP: h.ip, Signals: clean()})
	if err != nil || r1.Kind == domain.KindInvisible {
		t.Fatalf("fortress must never issue invisible challenge: %+v %v", r1, err)
	}

	solveRound := func(ch *IssueOutput, stepUp bool, pauseMs float64) (*SolveOutput, error) {
		nonces, _ := pow.Solve(ch.Algorithm, ch.ChallengeID, ch.Params)
		h.clock = h.clock.Add(2 * time.Second)
		var ans *SliderAnswer
		if domain.DragKind(ch.Kind) {
			ans = &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX), FirstMoveMs: pauseMs}
		} else {
			ans = &SliderAnswer{
				Clicks:       [][3]float64{{1700, 62, 48}, {2600, 224, 83}, {3350, 137, 158}},
				MovesBetween: []int{4, 12, 9},
				DwellMs:      []float64{75, 92, 81},
				FirstMoveMs:  pauseMs,
			}
		}
		return func() (*SolveOutput, error) {
			out, _, err := h.g.Solve(ctx, SolveInput{
				AppKey: appA, Challenge: ch.Challenge, Nonces: nonces,
				Origin: originA, ClientIP: h.ip, Answer: ans, Signals: clean(), StepUp: stepUp,
			})
			return out, err
		}()
	}

	// 2. Omitting step_up: true on Round 1 in fortress mode is rejected with 422 ANSWER_INVALID!
	if _, err := solveRound(r1, false, 400); code(err) != "ANSWER_INVALID" {
		t.Fatalf("fortress without step_up=true must reject with ANSWER_INVALID, got %v", err)
	}

	// 3. Sending step_up: true returns { step_up: true, challenge } from a HETEROGENEOUS family,
	// and solving Round 2 cleanly issues the final bgt1 token!
	r1b, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "fortress_vault", Origin: originA, ClientIP: h.ip, Signals: clean()})
	if err != nil {
		t.Fatal(err)
	}
	stepOut, err := solveRound(r1b, true, 420)
	if err != nil {
		t.Fatalf("fortress round 1 solve failed: %v", err)
	}
	if !stepOut.StepUp || stepOut.Token != "" || stepOut.Challenge == nil {
		t.Fatalf("expected step_up response without token, got %+v", stepOut)
	}
	if kindFamily(stepOut.Challenge.Kind) == kindFamily(r1b.Kind) {
		t.Fatalf("expected heterogeneous Round 2 family, got %s after %s", stepOut.Challenge.Kind, r1b.Kind)
	}
	finalSol, err := solveRound(stepOut.Challenge, true, 450)
	if err != nil || finalSol.StepUp || finalSol.Token == "" {
		t.Fatalf("fortress round 2 solve failed: %+v %v", finalSol, err)
	}
	v, err := h.verify(finalSol.Token, "fortress_vault", "r-fortress-ok")
	if err != nil || !v.Success || (v.RiskLevel != risk.LevelLow && v.RiskLevel != risk.LevelMedium && v.RiskLevel != risk.LevelHigh) {
		t.Fatalf("fortress verify failed: %+v %v", v, err)
	}

	// 4. Strict mode: clean human passes in 1 round; GUI-agent pause+burst triggers Round 2 step-up,
	// and if Round 2 ALSO has synthetic dwell (< 6 ms) it is hard-rejected with 422 ANSWER_INVALID!
	h.apps.apps[appA].Actions["strict_login"] = domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInteractive,
		Kinds: []string{domain.KindSlider, domain.KindSpatial}, Puzzles: 2, Difficulty: 16,
		SecurityLevel: domain.SecurityStrict,
	}
	sClean, _, _ := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "strict_login", Origin: originA, ClientIP: h.ip, Signals: clean()})
	oneRoundOut, err := solveRound(sClean, true, 420)
	if err != nil || oneRoundOut.StepUp || oneRoundOut.Token == "" {
		t.Fatalf("clean human in strict mode should pass in 1 round: %+v %v", oneRoundOut, err)
	}

	// Now simulate AGENT_REASONING_PAUSE on Round 1 (3.8s silence + rapid burst) -> triggers Round 2 step-up!
	h.apps.apps[appA].Actions["strict_click"] = domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInteractive,
		Kinds: []string{domain.KindSpatial, domain.KindSlider}, Puzzles: 2, Difficulty: 16,
		SecurityLevel: domain.SecurityStrict,
	}
	sSusp, _, _ := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "strict_click", Origin: originA, ClientIP: h.ip, Signals: clean()})
	if sSusp.Kind == domain.KindSpatial {
		ns, _ := pow.Solve(sSusp.Algorithm, sSusp.ChallengeID, sSusp.Params)
		h.clock = h.clock.Add(5 * time.Second)
		agentAns := &SliderAnswer{
			Clicks:       [][3]float64{{3900, 62, 48}, {4120, 224, 83}, {4375, 137, 158}},
			MovesBetween: []int{0, 2, 2},
			DwellMs:      []float64{2, 2, 2}, // DWELL_SUSPICIOUS + AGENT_REASONING_PAUSE!
			FirstMoveMs:  3880,
		}
		r2Out, _, err := h.g.Solve(ctx, SolveInput{
			AppKey: appA, Challenge: sSusp.Challenge, Nonces: ns,
			Origin: originA, ClientIP: h.ip, Answer: agentAns, Signals: clean(), StepUp: true,
		})
		if err != nil || !r2Out.StepUp || r2Out.Challenge == nil || r2Out.Challenge.Kind != domain.KindSlider {
			t.Fatalf("expected strict mode step-up to slider on agent pause + dwell suspicious: %+v %v", r2Out, err)
		}
		// Round 2 also exhibits untrusted event -> hard rejected with 422 ANSWER_INVALID!
		ns2, _ := pow.Solve(r2Out.Challenge.Algorithm, r2Out.Challenge.ChallengeID, r2Out.Challenge.Params)
		h.clock = h.clock.Add(2 * time.Second)
		badSig := clean()
		badSig.UntrustedEvent = true
		_, _, err = h.g.Solve(ctx, SolveInput{
			AppKey: appA, Challenge: r2Out.Challenge.Challenge, Nonces: ns2,
			Origin: originA, ClientIP: h.ip,
			Answer: &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX)}, Signals: badSig, StepUp: true,
		})
		if code(err) != "ANSWER_INVALID" {
			t.Fatalf("round 2 with behavioral anomaly must hard-reject with ANSWER_INVALID, got %v", err)
		}
	}
}

func sealSignalsV1ForTest(t *testing.T, g *Gateway, sig risk.Signals, appKey, action string) string {
	t.Helper()
	bucketStr, keyHex := g.SignalSeal()
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := json.Marshal(sig)
	if err != nil {
		t.Fatal(err)
	}
	var nonce [12]byte
	_, _ = rand.Read(nonce[:])
	cipherText := make([]byte, len(plain))
	var blockIn [28]byte
	copy(blockIn[:12], "bg-seal-enc\x00")
	copy(blockIn[12:24], nonce[:])
	for off, counter := 0, uint32(0); off < len(plain); off, counter = off+32, counter+1 {
		binary.BigEndian.PutUint32(blockIn[24:28], counter)
		sh := hmac.New(sha256.New, key)
		sh.Write(blockIn[:])
		stream := sh.Sum(nil)
		end := min(len(plain), off+32)
		for i := off; i < end; i++ {
			cipherText[i] = plain[i] ^ stream[i-off]
		}
	}
	header := fmt.Sprintf("v1.%s.%s.%s",
		bucketStr,
		base64.RawURLEncoding.EncodeToString(nonce[:]),
		base64.RawURLEncoding.EncodeToString(cipherText))
	mh := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mh, "bg-seal-mac\x00%s\x00%d:%s\x00%d:%s",
		header, len(appKey), appKey, len(action), action)
	return header + "." + base64.RawURLEncoding.EncodeToString(mh.Sum(nil))
}

func TestSplitSessionStrippedHeadersDowngradeAndWindowsTouchFortress(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	ctx := context.Background()

	chromeUA := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/140.0.0.0 Safari/537.36"
	sig := *clean()
	sig.UserAgent = chromeUA

	// 1. Issue with User-Agent + Sec-CH-UA* + v2 seal; Solve strips User-Agent or Sec-CH-UA* or downgrades to v1 seal -> SESSION_MISMATCH!
	for _, tc := range []struct {
		name    string
		solveUA string
		solveCH string
		useV1   bool
	}{
		{"empty_ua", "", `"Google Chrome";v="140"`, false},
		{"stripped_ch", chromeUA, "", false},
		{"downgrade_v1_seal", chromeUA, `"Google Chrome";v="140"`, true},
	} {
		issueSeal := sealSignalsV2ForTest(t, h.g, sig, appA, "slide", "", h.clock.Unix())
		ch, _, err := h.g.Issue(ctx, IssueInput{
			AppKey: appA, Action: "slide", Origin: originA, ClientIP: h.ip,
			HeaderUA: chromeUA, SecCHUA: `"Google Chrome";v="140"`, SecCHUAPlatform: `"Windows"`, SecCHUAMobile: "?0",
			SignalsSealed: issueSeal,
		})
		if err != nil {
			t.Fatalf("%s issue: %v", tc.name, err)
		}
		nonces, _ := pow.Solve(ch.Algorithm, ch.ChallengeID, ch.Params)
		h.clock = h.clock.Add(2 * time.Second)
		solveSeal := sealSignalsV2ForTest(t, h.g, sig, appA, "slide", ch.ChallengeID, h.clock.Unix())
		if tc.useV1 {
			solveSeal = sealSignalsV1ForTest(t, h.g, sig, appA, "slide")
		}
		solvePltfm := `"Windows"`
		solveMob := "?0"
		if tc.solveCH == "" {
			solvePltfm, solveMob = "", ""
		}
		sol, _, err := h.g.Solve(ctx, SolveInput{
			AppKey: appA, Challenge: ch.Challenge, Nonces: nonces, Origin: originA, ClientIP: h.ip,
			HeaderUA: tc.solveUA, SecCHUA: tc.solveCH, SecCHUAPlatform: solvePltfm, SecCHUAMobile: solveMob,
			Answer:        &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX)},
			SignalsSealed: solveSeal,
		})
		if err != nil {
			t.Fatalf("%s solve: %v", tc.name, err)
		}
		v, err := h.verify(sol.Token, "slide", "r-ss-"+tc.name)
		if err != nil || !v.Success || !slices.Contains(v.RiskReasons, risk.ReasonSessionMismatch) {
			t.Fatalf("%s expected SESSION_MISMATCH, got %+v %v", tc.name, v, err)
		}
	}

	// 2. Legitimate Windows touchscreen user (DESKTOP_TOUCH = +20 at Issue) on a 2-round Fortress
	// action must NOT be double-charged on Solve or permanently locked out on Round 2!
	h.apps.apps[appA].Actions["fortress_surface"] = domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeAdaptive,
		Kinds: []string{domain.KindSlider, domain.KindSpatial}, Puzzles: 2, Difficulty: 16,
		SecurityLevel: domain.SecurityFortress,
	}
	touchSig := touch()
	touchSig.UserAgent = chromeUA
	r1, _, err := h.g.Issue(ctx, IssueInput{
		AppKey: appA, Action: "fortress_surface", Origin: originA, ClientIP: h.ip,
		HeaderUA: chromeUA, Signals: touchSig,
	})
	if err != nil || r1.Kind != domain.KindSlider {
		t.Fatalf("expected fortress Round 1 kinematic drag slider, got %+v %v", r1, err)
	}
	ns1, _ := pow.Solve(r1.Algorithm, r1.ChallengeID, r1.Params)
	h.clock = h.clock.Add(2 * time.Second)
	step, _, err := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: r1.Challenge, Nonces: ns1, Origin: originA, ClientIP: h.ip,
		HeaderUA: chromeUA, Signals: touchSig, StepUp: true,
		Answer: &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX), FirstMoveMs: 420},
	})
	if err != nil || !step.StepUp || step.Challenge == nil || step.Challenge.Kind != domain.KindSpatial {
		t.Fatalf("expected Round 2 spatial step-up, got %+v %v", step, err)
	}
	ns2, _ := pow.Solve(step.Challenge.Algorithm, step.Challenge.ChallengeID, step.Challenge.Params)
	h.clock = h.clock.Add(3 * time.Second)
	r2Sol, _, err := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: step.Challenge.Challenge, Nonces: ns2, Origin: originA, ClientIP: h.ip,
		HeaderUA: chromeUA, Signals: touchSig, StepUp: true,
		Answer: &SliderAnswer{
			Clicks:       [][3]float64{{1800, 62, 48}, {2550, 224, 83}, {3350, 137, 158}},
			MovesBetween: []int{0, 0, 0},
			DwellMs:      []float64{82, 95, 76},
			FirstMoveMs:  1800,
		},
	})
	if err != nil || r2Sol.Token == "" {
		t.Fatalf("Windows touchscreen user must not be locked out on Fortress Round 2: %+v %v", r2Sol, err)
	}
	vSurf, err := h.verify(r2Sol.Token, "fortress_surface", "r-fortress-surface")
	if err != nil || !vSurf.Success || vSurf.RiskLevel != risk.LevelLow {
		t.Fatalf("DESKTOP_TOUCH (+20) must be charged once (low risk < 30), got %+v %v", vSurf, err)
	}

	// 3. Attempting wrong answers (with valid PoW) increments RecentFailures without falsely
	// accusing the user of CHALLENGE_GRINDING, while prior abandoned-challenge debt is preserved!
	grindIP := netip.MustParseAddr("198.51.100.77")
	h.g.Settings.GrindingEscalateThreshold = 3
	for i := 0; i < 3; i++ {
		ch, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "slide", Origin: originA, ClientIP: grindIP, Signals: clean()})
		if err != nil {
			t.Fatal(err)
		}
		ns, _ := pow.Solve(ch.Algorithm, ch.ChallengeID, ch.Params)
		h.clock = h.clock.Add(2 * time.Second)
		_, _, err = h.g.Solve(ctx, SolveInput{
			AppKey: appA, Challenge: ch.Challenge, Nonces: ns, Origin: originA, ClientIP: grindIP,
			Signals: clean(), Answer: &SliderAnswer{X: 5, Trajectory: humanDrag(5)},
		})
		if code(err) != "ANSWER_INVALID" {
			t.Fatalf("expected ANSWER_INVALID on wrong slider X, got %v", err)
		}
	}
	chAfterTries, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "slide", Origin: originA, ClientIP: grindIP, Signals: clean()})
	if err != nil {
		t.Fatal(err)
	}
	_, privTries, _ := h.g.Keys.Open(chAfterTries.Challenge)
	var stTries sealedState
	_ = json.Unmarshal(privTries, &stTries)
	if slices.Contains(stTries.Reasons, risk.ReasonChallengeGrinding) {
		t.Fatalf("genuinely attempted wrong answers must not be mislabeled CHALLENGE_GRINDING: %v", stTries.Reasons)
	}
}

func TestOneTapAntiTeleportAndMoravecFortressTwoRound(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// 1. 1-Tap mouse teleport (MovesBetween: [0]) is hard-rejected with ANSWER_INVALID.
	h.apps.apps[appA].Actions["one_tap"] = domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInteractive,
		Kinds: []string{domain.KindGaborPop}, Puzzles: 1, Difficulty: 4,
	}
	ch, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "one_tap", Origin: originA, ClientIP: h.ip, Signals: clean()})
	if err != nil {
		t.Fatal(err)
	}
	_, priv, _ := h.g.Keys.Open(ch.Challenge)
	var st sealedState
	_ = json.Unmarshal(priv, &st)
	if _, err := h.solveWith(ch, &SliderAnswer{
		Clicks:       [][3]float64{{1200, st.Targets[0].X, st.Targets[0].Y}},
		MovesBetween: []int{0},
		DwellMs:      []float64{75},
	}, clean()); code(err) != "ANSWER_INVALID" {
		t.Fatalf("1-Tap mouse zero-move teleport must be rejected, got %v", err)
	}

	// 2. Moravec Fortress (shadow_anomaly, hybrid_pop, gabor_pop, motion, slit_scan, slider_orbit):
	// Round 1 draws across multiple starters (not deadlocked), and Round 2 switches perceptual family
	// (e.g. static -> temporal motion/slit_scan for ~2.4s 2-Tap completion).
	h.apps.apps[appA].Actions["transfer_fortress"] = domain.ActionPolicy{
		Enabled:       true,
		Mode:          domain.ModeAdaptive,
		Kinds:         []string{domain.KindShadowAnomaly, domain.KindHybridPop, domain.KindGaborPop, domain.KindMotion, domain.KindSlitScan, domain.KindSliderOrbit},
		Puzzles:       1,
		Difficulty:    4,
		SecurityLevel: domain.SecurityFortress,
	}
	r1Seen := map[string]bool{}
	r2Seen := map[string]bool{}
	for i := range 18 {
		ip := netip.MustParseAddr(fmt.Sprintf("198.51.100.%d", 100+i))
		r1, _, err := h.g.Issue(ctx, IssueInput{AppKey: appA, Action: "transfer_fortress", Origin: originA, ClientIP: ip, Signals: clean()})
		if err != nil {
			t.Fatal(err)
		}
		r1Seen[r1.Kind] = true
		_, priv1, _ := h.g.Keys.Open(r1.Challenge)
		var st1 sealedState
		_ = json.Unmarshal(priv1, &st1)
		ns1, _ := pow.Solve(r1.Algorithm, r1.ChallengeID, r1.Params)
		h.clock = h.clock.Add(1200 * time.Millisecond)
		var ans1 *SliderAnswer
		if domain.DragKind(r1.Kind) {
			ans1 = &SliderAnswer{X: float64(st1.X), Trajectory: humanDrag(float64(st1.X)), FirstMoveMs: 320}
		} else {
			ans1 = &SliderAnswer{
				Clicks:       [][3]float64{{1150, st1.Targets[0].X, st1.Targets[0].Y}},
				MovesBetween: []int{7},
				DwellMs:      []float64{78},
				FirstMoveMs:  280,
			}
		}
		step, _, err := h.g.Solve(ctx, SolveInput{
			AppKey: appA, Challenge: r1.Challenge, Nonces: ns1, Origin: originA, ClientIP: ip,
			Answer: ans1, Signals: clean(), StepUp: true,
		})
		if err != nil || !step.StepUp || step.Challenge == nil {
			t.Fatalf("round 1 solve failed (%s): %+v %v", r1.Kind, step, err)
		}
		r2Kind := step.Challenge.Kind
		r2Seen[r2Kind] = true
		if kindFamily(r2Kind) == kindFamily(r1.Kind) {
			t.Fatalf("expected heterogeneous Round 2 perceptual family, got %s (%s) after %s (%s)",
				r2Kind, kindFamily(r2Kind), r1.Kind, kindFamily(r1.Kind))
		}
		if kindFamily(r1.Kind) == "static" && kindFamily(r2Kind) != "temporal" {
			t.Fatalf("expected static Round 1 (%s) to step up to temporal Round 2, got %s", r1.Kind, r2Kind)
		}

		_, priv2, _ := h.g.Keys.Open(step.Challenge.Challenge)
		var st2 sealedState
		_ = json.Unmarshal(priv2, &st2)
		ns2, _ := pow.Solve(step.Challenge.Algorithm, step.Challenge.ChallengeID, step.Challenge.Params)
		h.clock = h.clock.Add(1200 * time.Millisecond)
		sol2, _, err := h.g.Solve(ctx, SolveInput{
			AppKey: appA, Challenge: step.Challenge.Challenge, Nonces: ns2, Origin: originA, ClientIP: ip,
			Answer: &SliderAnswer{
				Clicks:       [][3]float64{{1180, st2.Targets[0].X, st2.Targets[0].Y}},
				MovesBetween: []int{8},
				DwellMs:      []float64{84},
				FirstMoveMs:  300,
			},
			Signals: clean(), StepUp: true,
		})
		if err != nil || sol2.Token == "" {
			t.Fatalf("round 2 solve failed (%s): %+v %v", r2Kind, sol2, err)
		}
	}
	if len(r1Seen) < 3 || len(r2Seen) < 2 {
		t.Fatalf("expected diverse Round 1 (%v) and Round 2 (%v) draws", r1Seen, r2Seen)
	}
}

func TestSliderOrbitFloatAnswerXToleranceAndLegacyFallback(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.apps.apps[appA].Actions["orbit_tol"] = domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInteractive,
		Kinds: []string{domain.KindSliderOrbit}, Puzzles: 1, Difficulty: 4,
	}

	// Backward compatibility: legacy sealedState without XF falls back to integer X.
	if got := (sealedState{X: 142}).answerX(); got != 142.0 {
		t.Fatalf("legacy sealedState answerX() = %.2f, want 142.00", got)
	}

	// Find an issued slider_orbit challenge with non-trivial fractional AnswerX
	// and verify exact +9.4 px from XF passes (even when > 9.5 px from rounded integer X).
	for range 40 {
		ch, _, err := h.g.Issue(ctx, IssueInput{
			AppKey: appA, Action: "orbit_tol", Origin: originA, ClientIP: h.ip, Signals: clean(),
		})
		if err != nil {
			t.Fatal(err)
		}
		_, priv, err := h.g.Keys.Open(ch.Challenge)
		if err != nil {
			t.Fatal(err)
		}
		var st sealedState
		if err := json.Unmarshal(priv, &st); err != nil {
			t.Fatal(err)
		}
		if st.XF <= 0 {
			t.Fatalf("expected positive float XF in sealedState, got %+v", st)
		}
		diff := st.XF - float64(st.X)
		if math.Abs(diff) < 0.25 {
			continue
		}
		// Pick the +9.4 or -9.4 boundary side that moves away from rounded integer st.X
		// (so |submitX - float64(st.X)| > 9.65 while |submitX - st.XF| == 9.4 <= 9.5).
		dir := 1.0
		if diff < 0 {
			dir = -1.0
		}
		submitPass := math.Round((st.XF+dir*9.4)*10) / 10
		if math.Abs(submitPass-st.XF) > 9.5 {
			submitPass = st.XF + dir*9.35
		}
		sol, err := h.solveWith(ch, &SliderAnswer{
			X: submitPass, Trajectory: humanDrag(submitPass), FirstMoveMs: 360,
		}, clean())
		if err != nil || sol.Token == "" {
			t.Fatalf("expected exact float AnswerX=%.2f (int X=%d) to accept submitX=%.2f within 9.5px tolerance, got err=%v",
				st.XF, st.X, submitPass, err)
		}

		// Verify outside 9.5 px tolerance (+9.7 px from st.XF) is rejected.
		chFail, _, err := h.g.Issue(ctx, IssueInput{
			AppKey: appA, Action: "orbit_tol", Origin: originA, ClientIP: h.ip, Signals: clean(),
		})
		if err != nil {
			t.Fatal(err)
		}
		_, privF, _ := h.g.Keys.Open(chFail.Challenge)
		var stF sealedState
		_ = json.Unmarshal(privF, &stF)
		submitFail := stF.XF + 9.7
		if _, err := h.solveWith(chFail, &SliderAnswer{
			X: submitFail, Trajectory: humanDrag(submitFail), FirstMoveMs: 360,
		}, clean()); code(err) != "ANSWER_INVALID" {
			t.Fatalf("expected submitX=%.2f (XF=%.2f, +9.7px > 9.5px) to reject ANSWER_INVALID, got %v",
				submitFail, stF.XF, err)
		}
		return
	}
	t.Fatal("did not encounter fractional AnswerX with |XF - X| >= 0.25 in 40 draws")
}

func TestL4Round2OneTapFastSolve2In1AndFortressFallbackQuota(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	ctx := context.Background()

	h.apps.apps[appA].Actions["fort_onetap"] = domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInteractive,
		Kinds: []string{domain.KindShadowAnomaly, domain.KindMotion}, Puzzles: 2, Difficulty: 16,
		SecurityLevel: domain.SecurityFortress,
	}
	h.g.Clicks = func(kind string) (click.Puzzle, error) {
		return click.Puzzle{
			Width: 320, Height: 200, Image: "data:image/jpeg;base64,AA==",
			Prompt: "点异常", Targets: []click.Target{{X: 160, Y: 100, R: 22}},
		}, nil
	}

	// 1. Fortress Issue sets fallback_available=false and NEVER burns dimFallback (5/min) even if Fallback=true is sent 10 times!
	for i := range 10 {
		ch, _, err := h.g.Issue(ctx, IssueInput{
			AppKey: appA, Action: "fort_onetap", Origin: originA, ClientIP: h.ip,
			Signals: clean(), Fallback: true,
		})
		if err != nil {
			t.Fatalf("fortress issue #%d with Fallback=true unexpectedly rate-limited: %v", i, err)
		}
		if ch.FallbackAvailable == nil || *ch.FallbackAvailable {
			t.Fatalf("expected FallbackAvailable=false on fortress challenge, got %v", ch.FallbackAvailable)
		}
	}
	// Standard action fallback quota is still completely unspent!
	fbCh := h.issueFor(t, "slide", clean(), true)
	if fbCh.Kind != domain.KindFallback || fbCh.FallbackAvailable != nil {
		t.Fatalf("expected unspent fallback quota on standard action, got %+v", fbCh)
	}

	// 2. 2-in-1 laptop: activated with mouse, Round 1 solved by touch (no hover moves),
	// Round 2 1-Tap solved in 540 ms (< 800 ms!) by mouse resting directly on target (movesBetween=[0])
	// AND expired v2 seal falling back to plaintext signals -> passes both rounds cleanly!
	issueSeal := sealSignalsV2ForTest(t, h.g, *clean(), appA, "fort_onetap", "", h.clock.Unix())
	ch1, _, err := h.g.Issue(ctx, IssueInput{
		AppKey: appA, Action: "fort_onetap", Origin: originA, ClientIP: h.ip,
		Signals: clean(), SignalsSealed: issueSeal,
	})
	if err != nil {
		t.Fatal(err)
	}
	ns1, _ := pow.Solve(ch1.Algorithm, ch1.ChallengeID, ch1.Params)
	h.clock = h.clock.Add(550 * time.Millisecond) // 550ms >= 500ms 1-Tap minOneTapHumanSolve!
	staleV2 := sealSignalsV2ForTest(t, h.g, *touch(), appA, "fort_onetap", ch1.ChallengeID, h.clock.Unix()-180)
	r1Out, _, err := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: ch1.Challenge, Nonces: ns1, Origin: originA, ClientIP: h.ip,
		Answer: &SliderAnswer{
			Clicks:       [][3]float64{{310, 160, 100}},
			MovesBetween: []int{0},
			DwellMs:      []float64{32},
		},
		Signals: touch(), SignalsSealed: staleV2, StepUp: true,
	})
	if err != nil || !r1Out.StepUp || r1Out.Challenge == nil {
		t.Fatalf("expected 2-in-1 touch Round 1 with stale v2 seal + plaintext fallback to step up, got %+v %v", r1Out, err)
	}
	if r1Out.Challenge.FallbackAvailable == nil || *r1Out.Challenge.FallbackAvailable {
		t.Fatalf("expected Round-2 fortress challenge FallbackAvailable=false, got %v", r1Out.Challenge.FallbackAvailable)
	}

	// Round 2: 520 ms elapsed (< 800 ms, >= 500 ms), resting mouse cursor directly on target (MovesBetween=[0]) + 1.8 ms Tap-to-Click!
	ns2, _ := pow.Solve(r1Out.Challenge.Algorithm, r1Out.Challenge.ChallengeID, r1Out.Challenge.Params)
	h.clock = h.clock.Add(520 * time.Millisecond)
	solve2Seal := sealSignalsV2ForTest(t, h.g, *clean(), appA, "fort_onetap", r1Out.Challenge.ChallengeID, h.clock.Unix())
	r2Out, _, err := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: r1Out.Challenge.Challenge, Nonces: ns2, Origin: originA, ClientIP: h.ip,
		Answer: &SliderAnswer{
			Clicks:       [][3]float64{{280, 161, 99}},
			MovesBetween: []int{0},
			DwellMs:      []float64{1.8},
		},
		Signals: clean(), SignalsSealed: solve2Seal, StepUp: true,
	})
	if err != nil || r2Out.Token == "" {
		t.Fatalf("expected Round-2 520ms 1-Tap resting-cursor Tap-to-Click to pass, got %+v %v", r2Out, err)
	}
}

func TestL4Round2SealExpiry2In1TouchDragAndRestingGrid(t *testing.T) {
	h := newHarness(t)
	withPuzzle(h)
	ctx := context.Background()
	h.g.Settings.UnsealedSignalsScore = 10

	// 1. 30s cached /sdk/v1/signals.js (max-age=30 -> clockOffsetSec = -30s) still
	// unseals cleanly within v2's 60s + skew window with zero UNSEALED_SIGNALS penalty.
	cachedSeal := sealSignalsV2ForTest(t, h.g, *clean(), appA, "slide", "", h.clock.Unix()-30)
	if _, ok := h.g.OpenSealedSignalsFor(cachedSeal, appA, "slide", ""); !ok {
		t.Fatal("expected 30s-cached signals.js v2 seal to open cleanly within 60s window")
	}

	// 2. Fortress 2-in-1 laptop: activated with mouse, Round 1 (slider) solved by
	// touchscreen after 2.4s reading (FirstMoveMs=2400, brisk 320ms curved finger drag),
	// Round 2 (1-cell mirror grid) solved by resting mouse cursor (MovesBetween=[0])
	// WITH natural v2 seal expiry on Round 2 (while Round 1 had a valid v2 seal!).
	// Must pass Round 2 without AGENT_REASONING_PAUSE, TELEPORT, or Round-2 UNSEALED_SIGNALS
	// rejection, and charge POINTER_MISMATCH (+15) + UnsealedSignalsScore (+10) = 25 (still low!).
	h.apps.apps[appA].Actions["fort_2in1_grid"] = domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeInteractive,
		Kinds: []string{domain.KindSlider, domain.KindMirror}, Puzzles: 2, Difficulty: 16,
		SecurityLevel: domain.SecurityFortress,
	}
	h.g.Grids = func(kind string) (grid.Puzzle, error) {
		return grid.Puzzle{
			Width: 320, Height: 200, Rows: 2, Cols: 4,
			Image: "data:image/jpeg;base64,AA==", Prompt: "选出镜像翻转的图",
			Answer: []int{2},
		}, nil
	}

	issueSeal := sealSignalsV2ForTest(t, h.g, *clean(), appA, "fort_2in1_grid", "", h.clock.Unix())
	ch1, _, err := h.g.Issue(ctx, IssueInput{
		AppKey: appA, Action: "fort_2in1_grid", Origin: originA, ClientIP: h.ip,
		Signals: clean(), SignalsSealed: issueSeal,
	})
	if err != nil || ch1.Kind != domain.KindSlider {
		t.Fatalf("expected Round-1 slider on fortress action, got %+v %v", ch1, err)
	}

	// Brisk 320ms curved finger drag on touchscreen after 2400ms pre-drag visual inspection:
	// would trigger slider.AgentReasoningPause if input were mistakenly treated as "mouse".
	briskTouchDrag := [][3]float64{
		{0, 0, 0}, {36, 26, 0.8}, {74, 58, 1.5}, {112, 91, 1.9},
		{150, 118, 1.4}, {192, 136, 0.9}, {238, 145, 0.6}, {282, 149, 0.8}, {320, answerX, 0.7},
	}
	ns1, _ := pow.Solve(ch1.Algorithm, ch1.ChallengeID, ch1.Params)
	h.clock = h.clock.Add(2800 * time.Millisecond)
	r1Seal := sealSignalsV2ForTest(t, h.g, *touch(), appA, "fort_2in1_grid", ch1.ChallengeID, h.clock.Unix())
	r1Out, _, err := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: ch1.Challenge, Nonces: ns1, Origin: originA, ClientIP: h.ip,
		Answer: &SliderAnswer{
			X:           answerX,
			Trajectory:  briskTouchDrag,
			FirstMoveMs: 2400,
		},
		Signals: touch(), SignalsSealed: r1Seal, StepUp: true,
	})
	if err != nil || !r1Out.StepUp || r1Out.Challenge == nil || r1Out.Challenge.Kind != domain.KindMirror {
		t.Fatalf("expected Round-1 2-in-1 touch drag to step up to mirror, got %+v %v", r1Out, err)
	}

	// Round 2 (mirror 1-cell grid): solved by touch again (verifying POINTER_MISMATCH is NOT
	// double-charged) OR resting cursor, with a naturally expired v2 seal + plaintext fallback!
	ns2, _ := pow.Solve(r1Out.Challenge.Algorithm, r1Out.Challenge.ChallengeID, r1Out.Challenge.Params)
	h.clock = h.clock.Add(1100 * time.Millisecond)
	expiredR2Seal := sealSignalsV2ForTest(t, h.g, *touch(), appA, "fort_2in1_grid", r1Out.Challenge.ChallengeID, h.clock.Unix()-120)
	r2Out, _, err := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: r1Out.Challenge.Challenge, Nonces: ns2, Origin: originA, ClientIP: h.ip,
		Answer: &SliderAnswer{
			Clicks:       [][3]float64{{520, 200, 50}}, // cell 2 on 2x4 320x200 grid
			MovesBetween: []int{0},
			DwellMs:      []float64{24},
		},
		Signals: touch(), SignalsSealed: expiredR2Seal, StepUp: true,
	})
	if err != nil || r2Out.Token == "" {
		t.Fatalf("expected Round-2 expired-seal plaintext fallback + 2-in-1 touch to pass, got %+v %v", r2Out, err)
	}
	vOut, err := h.verify(r2Out.Token, "fort_2in1_grid", "r-fort-2in1-r2-seal-exp")
	if err != nil || !vOut.Success || vOut.RiskLevel != risk.LevelLow ||
		slices.Contains(vOut.RiskReasons, risk.ReasonAgentReasoningPause) ||
		!slices.Contains(vOut.RiskReasons, risk.ReasonPointerMismatch) ||
		!slices.Contains(vOut.RiskReasons, risk.ReasonUnsealedSignals) {
		// Score must be 15 (POINTER_MISMATCH once) + 10 (UnsealedSignalsScore) = 25 < 30 (LevelLow);
		// double-charging POINTER_MISMATCH would yield 40 (LevelMedium)!
		t.Fatalf("unexpected verify outcome on 2-in-1 Round-2 fallback: %+v %v", vOut, err)
	}

	// 3. Round-2 1-cell mirror grid solved by resting mouse cursor (MovesBetween=[0]) passes,
	// whereas stripping signals_sealed completely on Round 2 when state.Sealed=true still rejects!
	issueSeal3 := sealSignalsV2ForTest(t, h.g, *clean(), appA, "fort_2in1_grid", "", h.clock.Unix())
	ch3, _, err := h.g.Issue(ctx, IssueInput{
		AppKey: appA, Action: "fort_2in1_grid", Origin: originA, ClientIP: h.ip,
		Signals: clean(), SignalsSealed: issueSeal3,
	})
	if err != nil {
		t.Fatal(err)
	}
	ns3, _ := pow.Solve(ch3.Algorithm, ch3.ChallengeID, ch3.Params)
	h.clock = h.clock.Add(1500 * time.Millisecond)
	r1Seal3 := sealSignalsV2ForTest(t, h.g, *clean(), appA, "fort_2in1_grid", ch3.ChallengeID, h.clock.Unix())
	step3, _, err := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: ch3.Challenge, Nonces: ns3, Origin: originA, ClientIP: h.ip,
		Answer:  &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX)},
		Signals: clean(), SignalsSealed: r1Seal3, StepUp: true,
	})
	if err != nil || !step3.StepUp {
		t.Fatalf("step3 round 1: %+v %v", step3, err)
	}
	ns3R2, _ := pow.Solve(step3.Challenge.Algorithm, step3.Challenge.ChallengeID, step3.Challenge.Params)
	h.clock = h.clock.Add(1100 * time.Millisecond)
	r2Seal3 := sealSignalsV2ForTest(t, h.g, *clean(), appA, "fort_2in1_grid", step3.Challenge.ChallengeID, h.clock.Unix())
	r2MouseRest, _, err := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: step3.Challenge.Challenge, Nonces: ns3R2, Origin: originA, ClientIP: h.ip,
		Answer: &SliderAnswer{
			Clicks:       [][3]float64{{480, 200, 50}},
			MovesBetween: []int{0}, // cursor already resting inside target cell 2!
			DwellMs:      []float64{1.2},
		},
		Signals: clean(), SignalsSealed: r2Seal3, StepUp: true,
	})
	if err != nil || r2MouseRest.Token == "" {
		t.Fatalf("expected Round-2 1-cell mirror resting mouse cursor to pass, got %+v %v", r2MouseRest, err)
	}

	// Stripping signals_sealed on Round 2 when Issue was sealed MUST hard-reject Round 2!
	issueSeal4 := sealSignalsV2ForTest(t, h.g, *clean(), appA, "fort_2in1_grid", "", h.clock.Unix())
	ch4, _, _ := h.g.Issue(ctx, IssueInput{
		AppKey: appA, Action: "fort_2in1_grid", Origin: originA, ClientIP: h.ip,
		Signals: clean(), SignalsSealed: issueSeal4,
	})
	ns4, _ := pow.Solve(ch4.Algorithm, ch4.ChallengeID, ch4.Params)
	h.clock = h.clock.Add(1500 * time.Millisecond)
	r1Seal4 := sealSignalsV2ForTest(t, h.g, *clean(), appA, "fort_2in1_grid", ch4.ChallengeID, h.clock.Unix())
	step4, _, _ := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: ch4.Challenge, Nonces: ns4, Origin: originA, ClientIP: h.ip,
		Answer:  &SliderAnswer{X: answerX, Trajectory: humanDrag(answerX)},
		Signals: clean(), SignalsSealed: r1Seal4, StepUp: true,
	})
	ns4R2, _ := pow.Solve(step4.Challenge.Algorithm, step4.Challenge.ChallengeID, step4.Challenge.Params)
	h.clock = h.clock.Add(1100 * time.Millisecond)
	if _, _, err := h.g.Solve(ctx, SolveInput{
		AppKey: appA, Challenge: step4.Challenge.Challenge, Nonces: ns4R2, Origin: originA, ClientIP: h.ip,
		Answer:  &SliderAnswer{Clicks: [][3]float64{{480, 200, 50}}, MovesBetween: []int{4}},
		Signals: clean(), SignalsSealed: "", StepUp: true, // stripped!
	}); code(err) != "ANSWER_INVALID" {
		t.Fatalf("expected stripped signals_sealed on Round 2 to reject ANSWER_INVALID, got %v", err)
	}
}

func TestFortressExcludesSliderOrbit(t *testing.T) {
	g := newHarness(t).g
	draws := func(level, riskLevel string, kinds ...string) (r1, r2 map[string]bool) {
		pol := domain.ActionPolicy{Enabled: true, Mode: domain.ModeAdaptive, Kinds: kinds, SecurityLevel: level}
		r1, r2 = map[string]bool{}, map[string]bool{}
		for i := range 60 {
			k, _ := g.chooseKind(pol, riskLevel, false, nil, func(n int) int { return i % n })
			r1[k] = true
			r2[pickHeterogeneousKind(pol, prompt.ZhCN, k)] = true
		}
		return r1, r2
	}
	for _, riskLevel := range []string{risk.LevelLow, risk.LevelMedium, risk.LevelHigh} {
		r1, r2 := draws(domain.SecurityFortress, riskLevel, domain.InteractiveKinds...)
		if r1[domain.KindSliderOrbit] || r2[domain.KindSliderOrbit] {
			t.Errorf("risk %s: fortress drew slider_orbit: round 1 %v, round 2 %v", riskLevel, r1, r2)
		}
		if len(r1) < 2 || len(r2) < 2 {
			t.Errorf("risk %s: fortress draws not diverse: round 1 %v, round 2 %v", riskLevel, r1, r2)
		}
	}

	// Without slider_orbit only one family is left: keep it so the two rounds still differ.
	pol := domain.ActionPolicy{
		Enabled: true, Mode: domain.ModeAdaptive, SecurityLevel: domain.SecurityFortress,
		Kinds: []string{domain.KindSliderOrbit, domain.KindMotion, domain.KindSlitScan},
	}
	k1, _ := g.chooseKind(pol, risk.LevelLow, false, nil, func(int) int { return 0 })
	if k2 := pickHeterogeneousKind(pol, prompt.ZhCN, k1); kindFamily(k1) == kindFamily(k2) {
		t.Errorf("fortress rounds share a family: %s then %s", k1, k2)
	}

	// Other security levels still offer it.
	pol.SecurityLevel, pol.Mode, pol.Kinds = domain.SecurityStandard, domain.ModeInteractive, []string{domain.KindSliderOrbit, domain.KindMotion, domain.KindGestalt}
	if k, _ := g.chooseKind(pol, risk.LevelLow, false, nil, func(int) int { return 0 }); k != domain.KindSliderOrbit {
		t.Errorf("standard level drew %s, want slider_orbit", k)
	}
}
