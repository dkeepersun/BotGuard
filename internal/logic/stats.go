package logic

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/netip"
	"strconv"
	"strings"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/errx"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/service/clientip"
	"github.com/dkeepersun/BotGuard/internal/service/risk"
	"github.com/zeromicro/go-zero/core/logx"
)

// ipTag is a short salted hash of the client IP bucket: enough to see that
// events come from the same client, useless for recovering the address.
func (g *Gateway) ipTag(ip netip.Addr) string {
	if len(g.Settings.IPHashKey) == 0 || !ip.IsValid() {
		return ""
	}
	m := hmac.New(sha256.New, g.Settings.IPHashKey)
	m.Write([]byte(clientip.Bucket(ip)))
	return hex.EncodeToString(m.Sum(nil))[:12]
}

// record updates the console statistics. It never fails the request:
// statistics are best effort (docs/admin.md §4).
func (g *Gateway) record(ctx context.Context, appID int64, fields []string, ev *repository.Event) {
	if g.Stats == nil || appID == 0 {
		return
	}
	if ev != nil {
		ev.At = g.Now().UnixMilli()
	}
	if err := g.Stats.Record(ctx, appID, g.Now(), fields, ev); err != nil {
		logx.WithContext(ctx).Errorf("record stats: %v", err)
	}
}

// errCode is the contract code of err, or UNAVAILABLE for anything untyped.
func errCode(err error) string {
	var e *errx.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return errx.ErrUnavailable.Code
}

// reasonFields turns risk reasons into counter fields.
func reasonFields(prefix string, reasons []string) []string {
	out := make([]string, 0, len(reasons))
	for _, r := range reasons {
		out = append(out, prefix+r)
	}
	return out
}

// Stats fields about the signals behind issued challenges, for the
// console's signal page (docs/sdk-hardening.md §6 step 2). Single signals
// need no fields of their own: each already counts as "reason:<code>".
const (
	// The denominator is FieldWidgetCurrent + FieldWidgetOutdated: both
	// count exactly the issues that carried signals.
	//
	// FieldSignalsFlagged counts those with any environment signal set.
	FieldSignalsFlagged = "signals_flagged"
	// FieldSignalsSealed counts issues whose signals arrived sealed under
	// the rotating /sdk/v1/signals.js key.
	FieldSignalsSealed = "signals_sealed"
	// FieldCombo prefixes risk.Combos ("combo:<code>"); FieldComboAny
	// counts issues with at least one, since one issue can match several.
	FieldCombo    = "combo"
	FieldComboAny = "combo_any"
	// FieldPointer prefixes the pointer the widget reported at issue.
	FieldPointer = "pointer"
	// FieldAutoStart counts widgets that started without a click.
	FieldAutoStart = "activation:auto"
	// FieldSolveReason prefixes reasons a passing solve added to the
	// issue's ("solve_reason:<code>"), such as TRAJECTORY_SMOOTH.
	FieldSolveReason = "solve_reason:"
	// FieldSolveDrag counts passing solves of drag kinds and the jigsaw,
	// the only ones whose trajectory is judged.
	FieldSolveDrag = "solve_ok_drag"
)

// signalFields are the counter fields for one issue's signals. s has its
// pointer normalised; headerUA has been through risk.CleanUA. Environment
// flags (including worker_mismatch, media_mismatch and canvas_tampered) roll
// into FieldSignalsFlagged, and contradictions (such as CANVAS_NO_WEBDRIVER)
// emit FieldCombo:<code> plus FieldComboAny.
func signalFields(s *risk.Signals, headerUA string) []string {
	if s == nil {
		return nil
	}
	out := []string{FieldPointer + ":" + risk.NormalizePointer(s.PointerType)}
	if s.EnvFlagged() {
		out = append(out, FieldSignalsFlagged)
	}
	if s.AutoStart() {
		out = append(out, FieldAutoStart)
	}
	combos := risk.Contradictions(s, headerUA)
	if len(combos) > 0 {
		out = append(out, FieldComboAny)
	}
	return append(out, reasonFields(FieldCombo+":", combos)...)
}

// newReasons lists the reasons in final that issued did not have.
func newReasons(issued, final []string) []string {
	var out []string
	for _, r := range final {
		found := false
		for _, o := range issued {
			if o == r {
				found = true
				break
			}
		}
		if !found {
			out = append(out, r)
		}
	}
	return out
}

// Stats fields counting the widget versions behind issued challenges, so
// the console can say whether widgets older than domain.MinWidget (which
// cannot show domain.WidgetKinds) are still in use.
const (
	FieldWidgetCurrent  = "widget:current"
	FieldWidgetOutdated = "widget:outdated"
	FieldWidgetPreL4    = "widget:pre_l4"
)

// widgetCurrent reports whether a reported widget version is at least
// domain.MinWidget. Anything unparsable counts as outdated.
func widgetCurrent(v string) bool { return widgetAtLeast(v, domain.MinWidget) }

// widgetL4Current reports whether a reported widget version is at least
// domain.MinL4Widget (0.7.0+, required for L4 kinds and step_up Round 2).
func widgetL4Current(v string) bool { return widgetAtLeast(v, domain.MinL4Widget) }

func widgetAtLeast(v, minVer string) bool {
	got, ok := semver(v)
	if !ok {
		return false
	}
	want, _ := semver(minVer)
	for i := range got {
		if got[i] != want[i] {
			return got[i] > want[i]
		}
	}
	return true
}

// semver parses "X.Y.Z", ignoring a pre-release or build suffix.
func semver(v string) ([3]int, bool) {
	var out [3]int
	if len(v) == 0 || len(v) > 32 {
		return out, false
	}
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
