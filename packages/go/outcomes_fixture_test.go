package botguard

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"
)

type verifyOutcomeFixtureSuite struct {
	Version string `json:"version"`
	Request struct {
		AppKey    string `json:"app_key"`
		Action    string `json:"action"`
		Token     string `json:"token"`
		RequestID string `json:"request_id"`
	} `json:"request"`
	Cases []verifyOutcomeFixtureCase `json:"cases"`
}

type verifyOutcomeFixtureCase struct {
	Name     string `json:"name"`
	Response struct {
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
		Body    string            `json:"body"`
	} `json:"response"`
	Expect struct {
		Outcome           string   `json:"outcome"`
		VerifiedAt        int64    `json:"verified_at"`
		ChallengeKind     *string  `json:"challenge_kind"`
		RiskLevel         *string  `json:"risk_level"`
		RiskReasons       []string `json:"risk_reasons"`
		Origin            *string  `json:"origin"`
		StepUp            *string  `json:"step_up"`
		IPChanged         bool     `json:"ip_changed"`
		Reason            string   `json:"reason"`
		Status            int      `json:"status"`
		Code              *string  `json:"code"`
		Protocol          bool     `json:"protocol"`
		RetryAfterSeconds *int     `json:"retry_after_seconds"`
	} `json:"expect"`
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func TestVerifyOutcomeFixtures(t *testing.T) {
	if _, dirErr := os.Stat("../../api/fixtures"); errors.Is(dirErr, os.ErrNotExist) {
		t.Skip("not inside the BotGuard repository")
	}
	raw, err := os.ReadFile("../../api/fixtures/verify-outcomes-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var suite verifyOutcomeFixtureSuite
	if err := json.Unmarshal(raw, &suite); err != nil {
		t.Fatalf("unmarshal verify-outcomes-v1.json: %v", err)
	}
	if suite.Version != "v1" || len(suite.Cases) < 33 {
		t.Fatalf("unexpected suite version=%q cases=%d", suite.Version, len(suite.Cases))
	}

	verifyReq := VerifyRequest{
		AppKey:    suite.Request.AppKey,
		Action:    suite.Request.Action,
		Token:     suite.Request.Token,
		RequestID: suite.Request.RequestID,
	}

	for _, tc := range suite.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			nonRetryable := tc.Expect.Outcome == "caller_error" ||
				(tc.Expect.Outcome == "unknown" && (tc.Expect.Protocol || tc.Expect.Status == http.StatusTooManyRequests))
			retries := 0
			if nonRetryable {
				retries = 2
			}

			g := newGateway(t, func(int, map[string]string) (int, http.Header, string) {
				hdr := make(http.Header, len(tc.Response.Headers))
				for k, v := range tc.Response.Headers {
					hdr.Set(k, v)
				}
				return tc.Response.Status, hdr, tc.Response.Body
			})
			client, err := New(g.server.URL, testSecretID, testSecretKey, WithAppKey(suite.Request.AppKey), WithRetries(retries))
			if err != nil {
				t.Fatal(err)
			}

			res, verifyErr := client.Verify(context.Background(), verifyReq)
			if g.count() != 1 {
				t.Fatalf("calls = %d, want 1", g.count())
			}

			switch tc.Expect.Outcome {
			case "passed":
				if verifyErr != nil || res == nil || !res.Passed || res.Rejected() {
					t.Fatalf("want passed, got res=%+v err=%v", res, verifyErr)
				}
				if res.AppKey != verifyReq.AppKey || res.Action != verifyReq.Action || res.RequestID != verifyReq.RequestID {
					t.Fatalf("identity mismatch: %+v", res)
				}
				if res.VerifiedAt.Unix() != tc.Expect.VerifiedAt {
					t.Fatalf("verified_at = %d, want %d", res.VerifiedAt.Unix(), tc.Expect.VerifiedAt)
				}
				if res.ChallengeKind != derefStr(tc.Expect.ChallengeKind) {
					t.Fatalf("challenge_kind = %q, want %q", res.ChallengeKind, derefStr(tc.Expect.ChallengeKind))
				}
				if res.RiskLevel != derefStr(tc.Expect.RiskLevel) {
					t.Fatalf("risk_level = %q, want %q", res.RiskLevel, derefStr(tc.Expect.RiskLevel))
				}
				if !slices.Equal(res.RiskReasons, tc.Expect.RiskReasons) {
					t.Fatalf("risk_reasons = %v, want %v", res.RiskReasons, tc.Expect.RiskReasons)
				}
				if res.Origin != derefStr(tc.Expect.Origin) {
					t.Fatalf("origin = %q, want %q", res.Origin, derefStr(tc.Expect.Origin))
				}
				if res.StepUp() != derefStr(tc.Expect.StepUp) {
					t.Fatalf("step_up = %q, want %q", res.StepUp(), derefStr(tc.Expect.StepUp))
				}
				if res.IPChanged() != tc.Expect.IPChanged {
					t.Fatalf("ip_changed = %v, want %v", res.IPChanged(), tc.Expect.IPChanged)
				}

			case "rejected":
				if verifyErr != nil || res == nil || res.Passed || !res.Rejected() {
					t.Fatalf("want rejected, got res=%+v err=%v", res, verifyErr)
				}
				if res.Reason != tc.Expect.Reason {
					t.Fatalf("reason = %q, want %q", res.Reason, tc.Expect.Reason)
				}
				if res.RequestID != verifyReq.RequestID {
					t.Fatalf("request_id = %q, want %q", res.RequestID, verifyReq.RequestID)
				}
				if res.StepUp() != "" || res.IPChanged() {
					t.Fatalf("rejected must have empty StepUp and false IPChanged: %+v", res)
				}

			case "caller_error":
				if res != nil || !IsCallerError(verifyErr) || IsUnknown(verifyErr) {
					t.Fatalf("want caller_error, got res=%+v err=%v", res, verifyErr)
				}
				var ce *CallerError
				if !errors.As(verifyErr, &ce) {
					t.Fatalf("errors.As CallerError failed: %v", verifyErr)
				}
				if ce.Status != tc.Expect.Status || ce.Code != derefStr(tc.Expect.Code) || ce.RequestID != verifyReq.RequestID {
					t.Fatalf("caller_error = %+v, want status=%d code=%q request_id=%q",
						ce, tc.Expect.Status, derefStr(tc.Expect.Code), verifyReq.RequestID)
				}

			case "unknown":
				if res != nil || !IsUnknown(verifyErr) || IsCallerError(verifyErr) {
					t.Fatalf("want unknown, got res=%+v err=%v", res, verifyErr)
				}
				var ue *UnknownError
				if !errors.As(verifyErr, &ue) {
					t.Fatalf("errors.As UnknownError failed: %v", verifyErr)
				}
				wantRetry := time.Duration(0)
				if tc.Expect.RetryAfterSeconds != nil {
					wantRetry = time.Duration(*tc.Expect.RetryAfterSeconds) * time.Second
				}
				if ue.Status != tc.Expect.Status || ue.Code != derefStr(tc.Expect.Code) ||
					ue.Protocol != tc.Expect.Protocol || ue.RetryAfter != wantRetry || ue.RequestID != verifyReq.RequestID {
					t.Fatalf("unknown = %+v, want status=%d code=%q protocol=%v retry_after=%s request_id=%q",
						ue, tc.Expect.Status, derefStr(tc.Expect.Code), tc.Expect.Protocol, wantRetry, verifyReq.RequestID)
				}

			default:
				t.Fatalf("unknown fixture outcome %q", tc.Expect.Outcome)
			}
		})
	}
}
