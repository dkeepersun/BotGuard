package intent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHashSubjectAndValidHash(t *testing.T) {
	for _, subject := range []string{
		"user:alice@example.com",
		"  leading-and-trailing-spaces  ",
		"订单:2026-手机-13800138000",
		"a",
		strings.Repeat("x", 512),
	} {
		got, err := HashSubject(subject)
		if err != nil {
			t.Fatalf("HashSubject(%q): %v", subject, err)
		}
		sum := sha256.Sum256([]byte(subject))
		want := hex.EncodeToString(sum[:])
		if got != want || !ValidHash(got) {
			t.Fatalf("HashSubject(%q) = %q, want %q", subject, got, want)
		}
	}

	// Whitespace is NOT trimmed.
	h1, _ := HashSubject("alice")
	h2, _ := HashSubject(" alice ")
	if h1 == h2 {
		t.Fatal("HashSubject must not trim whitespace")
	}

	for name, bad := range map[string]string{
		"empty":          "",
		"513 ascii":      strings.Repeat("a", 513),
		"513 utf8 bytes": strings.Repeat("中", 171) + "a", // 514 bytes
		"invalid utf8":   string([]byte{0xff, 0xfe}),
	} {
		if _, err := HashSubject(bad); err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	for name, h := range map[string]string{
		"empty":     "",
		"short":     strings.Repeat("a", 63),
		"long":      strings.Repeat("a", 65),
		"uppercase": strings.Repeat("A", 64),
		"non-hex":   strings.Repeat("g", 64),
		"newline":   strings.Repeat("a", 63) + "\n",
	} {
		if ValidHash(h) {
			t.Errorf("ValidHash(%s) = true", name)
		}
	}
}

func TestSignParseVerifyAndTampering(t *testing.T) {
	now := time.Unix(1_790_000_000, 0)
	const (
		appKey    = "app_demo_123"
		secretID  = "sid_demo_12345"
		secretKey = "kD3n9QxV2bLr7tYpZ0aFhW8sJmC4eUiN6oGq1RvXyTw"
		action    = "login"
		subject   = "订单:2026-手机-13800138000"
	)
	raw, err := Sign(appKey, secretID, []byte(secretKey), action, subject, 5*time.Minute, now)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	tk, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	wantHash, _ := HashSubject(subject)
	if tk.SecretID != secretID || tk.Exp != 1_790_000_300 || tk.ExpPart != "1790000300" || tk.IntentHash != wantHash {
		t.Fatalf("parsed ticket: %+v", tk)
	}
	wantCanon := "BG1-INTENT-HMAC-SHA256\napp_demo_123\nlogin\n1790000300\n" + wantHash
	if got := Canonical(appKey, action, tk.ExpPart, tk.IntentHash); got != wantCanon {
		t.Fatalf("canonical:\n%q\nwant:\n%q", got, wantCanon)
	}
	if !tk.ValidWindow(now, 5*time.Second) {
		t.Fatal("valid window rejected fresh ticket")
	}
	if !tk.Verify([]byte(secretKey), appKey, action) {
		t.Fatal("Verify rejected valid ticket")
	}

	// Wrong app, action, or secret must fail HMAC check.
	if tk.Verify([]byte(secretKey), "app_other_123", action) {
		t.Fatal("wrong appKey accepted")
	}
	if tk.Verify([]byte(secretKey), appKey, "pay") {
		t.Fatal("wrong action accepted")
	}
	if tk.Verify([]byte(secretKey+"x"), appKey, action) {
		t.Fatal("wrong secretKey accepted")
	}

	// Tampered ticket components.
	parts := strings.Split(raw, ".")
	flipHex := func(s string) string {
		if s[0] == 'a' {
			return "b" + s[1:]
		}
		return "a" + s[1:]
	}
	for name, mut := range map[string]func([]string) string{
		"wrong prefix":     func(p []string) string { p[0] = "bgi2"; return strings.Join(p, ".") },
		"short secret_id":  func(p []string) string { p[1] = "short"; return strings.Join(p, ".") },
		"leading zero exp": func(p []string) string { p[2] = "0" + p[2]; return strings.Join(p, ".") },
		"plus sign exp":    func(p []string) string { p[2] = "+" + p[2]; return strings.Join(p, ".") },
		"zero exp":         func(p []string) string { p[2] = "0"; return strings.Join(p, ".") },
		"negative exp":     func(p []string) string { p[2] = "-10"; return strings.Join(p, ".") },
		"upper hash":       func(p []string) string { p[3] = strings.ToUpper(p[3]); return strings.Join(p, ".") },
		"upper mac":        func(p []string) string { p[4] = strings.ToUpper(p[4]); return strings.Join(p, ".") },
		"extra part":       func(p []string) string { return strings.Join(append(p, "x"), ".") },
		"missing part":     func(p []string) string { return strings.Join(p[:4], ".") },
		"oversized": func(p []string) string {
			p[1] = strings.Repeat("s", 64)
			p[2] = "9223372036854775807"
			s := strings.Join(p, ".")
			if len(s) <= MaxTicketLen {
				s += strings.Repeat("x", MaxTicketLen)
			}
			return s
		},
	} {
		cp := append([]string(nil), parts...)
		if _, err := Parse(mut(cp)); err == nil {
			t.Errorf("Parse(%s) succeeded", name)
		}
	}

	// Valid lexical format, tampered values -> Verify fails.
	for name, mut := range map[string]func([]string){
		"tampered exp":  func(p []string) { p[2] = strconv.FormatInt(tk.Exp+1, 10) },
		"tampered hash": func(p []string) { p[3] = flipHex(p[3]) },
		"tampered mac":  func(p []string) { p[4] = flipHex(p[4]) },
	} {
		cp := append([]string(nil), parts...)
		mut(cp)
		parsed, err := Parse(strings.Join(cp, "."))
		if err != nil {
			t.Fatalf("Parse(%s): %v", name, err)
		}
		if parsed.Verify([]byte(secretKey), appKey, action) {
			t.Errorf("Verify(%s) accepted tampered ticket", name)
		}
	}
}

func TestExpiryWindowAndClockSkew(t *testing.T) {
	now := time.Unix(1_790_000_000, 0)
	skew := 5 * time.Second
	check := func(exp int64) bool {
		return Ticket{Exp: exp}.ValidWindow(now, skew)
	}
	if !check(now.Unix() - 5) {
		t.Fatal("exp at now - skew must be accepted")
	}
	if check(now.Unix() - 6) {
		t.Fatal("exp before now - skew must be rejected")
	}
	if !check(now.Unix() + 86400 + 5) {
		t.Fatal("exp at now + 86400 + skew must be accepted")
	}
	if check(now.Unix() + 86400 + 6) {
		t.Fatal("exp beyond now + 86400 + skew must be rejected")
	}

	// Sign rejects TTL outside [1s, 24h].
	for _, badTTL := range []time.Duration{0, -time.Second, 500 * time.Millisecond, 24*time.Hour + time.Second} {
		if _, err := Sign("app_demo_123", "sid_demo_12345", []byte("secret"), "login", "alice", badTTL, now); err == nil {
			t.Errorf("Sign accepted ttl %v", badTTL)
		}
	}
}

func TestIntentTicketV1Fixture(t *testing.T) {
	fixturePath := filepath.Join("..", "..", "..", "api", "fixtures", "intent-ticket-v1.json")
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read %s: %v", fixturePath, err)
	}
	goSDKCopy := filepath.Join("..", "..", "..", "packages", "go", "testdata", "intent-ticket-v1.json")
	if sdkRaw, err := os.ReadFile(goSDKCopy); err != nil {
		t.Fatalf("read %s: %v", goSDKCopy, err)
	} else if !bytes.Equal(raw, sdkRaw) {
		t.Fatalf("%s differs from %s", goSDKCopy, fixturePath)
	}

	var doc struct {
		Version string `json:"version"`
		Scheme  string `json:"scheme"`
		Prefix  string `json:"prefix"`
		Cases   []struct {
			Name             string `json:"name"`
			Valid            bool   `json:"valid"`
			AppKey           string `json:"app_key"`
			SecretID         string `json:"secret_id"`
			SecretKey        string `json:"secret_key"`
			Action           string `json:"action"`
			Subject          string `json:"subject"`
			SubjectUTF8Bytes int    `json:"subject_utf8_bytes"`
			Now              int64  `json:"now"`
			TTLSeconds       int64  `json:"ttl_seconds"`
			Exp              int64  `json:"exp"`
			IntentHash       string `json:"intent_hash"`
			Canonical        string `json:"canonical"`
			MAC              string `json:"mac"`
			Ticket           string `json:"ticket"`
			ErrorCode        string `json:"error_code"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	if doc.Version != "v1" || doc.Scheme != Scheme || doc.Prefix != Prefix {
		t.Fatalf("fixture header mismatch: version=%q scheme=%q prefix=%q", doc.Version, doc.Scheme, doc.Prefix)
	}
	if len(doc.Cases) == 0 {
		t.Fatal("fixture contains no cases")
	}

	for _, tc := range doc.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			now := time.Unix(tc.Now, 0)
			ttl := time.Duration(tc.TTLSeconds) * time.Second
			gotTicket, err := Sign(tc.AppKey, tc.SecretID, []byte(tc.SecretKey), tc.Action, tc.Subject, ttl, now)
			if !tc.Valid {
				if err == nil {
					t.Fatalf("expected invalid case %q (%s) to fail, got ticket %q", tc.Name, tc.ErrorCode, gotTicket)
				}
				return
			}
			if err != nil {
				t.Fatalf("Sign failed: %v", err)
			}
			if len(tc.Subject) != tc.SubjectUTF8Bytes {
				t.Fatalf("subject byte length = %d, fixture says %d", len(tc.Subject), tc.SubjectUTF8Bytes)
			}
			gotHash, err := HashSubject(tc.Subject)
			if err != nil {
				t.Fatalf("HashSubject: %v", err)
			}
			if gotHash != tc.IntentHash {
				t.Fatalf("intent_hash = %q, want %q", gotHash, tc.IntentHash)
			}
			expStr := strconv.FormatInt(tc.Exp, 10)
			gotCanon := Canonical(tc.AppKey, tc.Action, expStr, gotHash)
			if gotCanon != tc.Canonical {
				t.Fatalf("canonical = %q, want %q", gotCanon, tc.Canonical)
			}
			gotMAC := SignMAC([]byte(tc.SecretKey), gotCanon)
			if gotMAC != tc.MAC || !EqualMAC([]byte(tc.SecretKey), gotCanon, tc.MAC) {
				t.Fatalf("mac = %q, want %q", gotMAC, tc.MAC)
			}
			if gotTicket != tc.Ticket {
				t.Fatalf("ticket = %q, want %q", gotTicket, tc.Ticket)
			}
			parsed, err := Parse(tc.Ticket)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tc.Ticket, err)
			}
			if parsed.SecretID != tc.SecretID || parsed.Exp != tc.Exp || parsed.IntentHash != tc.IntentHash || parsed.MAC != tc.MAC {
				t.Fatalf("parsed = %+v", parsed)
			}
			if !parsed.ValidWindow(now, 0) {
				t.Fatalf("ValidWindow rejected valid fixture ticket exp=%d at now=%d", parsed.Exp, tc.Now)
			}
			if !parsed.Verify([]byte(tc.SecretKey), tc.AppKey, tc.Action) {
				t.Fatal("Verify rejected valid fixture ticket")
			}
		})
	}
}
