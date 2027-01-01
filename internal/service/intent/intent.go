// Package intent implements the bgi1 offline pre-signed business intent
// binding protocol.
//
// Business servers sign a short-lived intent ticket without a network call:
//
//	intent_hash = lower_hex(sha256(utf8(subject)))
//	canonical   = "BG1-INTENT-HMAC-SHA256\n" + app_key + "\n" + action + "\n" + exp + "\n" + intent_hash
//	mac         = lower_hex(HMAC-SHA256(secret_key, canonical))
//	ticket      = "bgi1." + secret_id + "." + exp + "." + intent_hash + "." + mac
//
// The browser carries the ticket into POST /v1/challenges, the gateway seals
// intent_hash into the challenge and resulting token, and POST /v1/verify
// checks intent_hash bidirectionally without raw PII ever leaving the business
// server.
package intent

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dkeepersun/BotGuard/internal/domain"
)

const (
	Prefix        = "bgi1"
	Scheme        = "BG1-INTENT-HMAC-SHA256"
	MaxTicketLen  = 256
	MaxSubjectLen = 512
	MaxTTL        = 24 * time.Hour
)

var (
	ErrInvalidSubject = errors.New("intent subject must be valid UTF-8 of 1..512 bytes")
	ErrInvalidInput   = errors.New("invalid intent signing input")
	ErrInvalidTicket  = errors.New("invalid bgi1 intent ticket")
)

// ValidHash reports whether h is an exact 64-character lowercase hex digest.
func ValidHash(h string) bool {
	if len(h) != 64 {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// HashSubject returns the 64-character lowercase hex SHA-256 of subject's
// exact UTF-8 bytes (without trimming whitespace). subject must be valid UTF-8
// with 1 <= len(subject) <= 512.
func HashSubject(subject string) (string, error) {
	if len(subject) < 1 || len(subject) > MaxSubjectLen || !utf8.ValidString(subject) {
		return "", ErrInvalidSubject
	}
	sum := sha256.Sum256([]byte(subject))
	return hex.EncodeToString(sum[:]), nil
}

// Canonical formats the 5-line UTF-8 HMAC signing string (no trailing newline).
func Canonical(appKey, action, expPart, intentHash string) string {
	return Scheme + "\n" + appKey + "\n" + action + "\n" + expPart + "\n" + intentHash
}

// SignMAC computes the 64-character lowercase hex HMAC-SHA256 of canonical.
func SignMAC(secretKey []byte, canonical string) string {
	m := hmac.New(sha256.New, secretKey)
	m.Write([]byte(canonical))
	return hex.EncodeToString(m.Sum(nil))
}

// EqualMAC compares got against HMAC-SHA256(secretKey, canonical) in constant time.
func EqualMAC(secretKey []byte, canonical, got string) bool {
	if !ValidHash(got) || len(secretKey) == 0 {
		return false
	}
	return hmac.Equal([]byte(SignMAC(secretKey, canonical)), []byte(got))
}

// Ticket is a syntactically parsed bgi1 intent ticket.
type Ticket struct {
	SecretID   string
	Exp        int64
	ExpPart    string
	IntentHash string
	MAC        string
}

// Parse validates the lexical structure of a bgi1 ticket without checking the
// clock or HMAC.
func Parse(raw string) (Ticket, error) {
	if len(raw) == 0 || len(raw) > MaxTicketLen {
		return Ticket{}, ErrInvalidTicket
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 5 || parts[0] != Prefix {
		return Ticket{}, ErrInvalidTicket
	}
	secretID, expPart, intentHash, mac := parts[1], parts[2], parts[3], parts[4]
	if !domain.ValidSecretID(secretID) || !ValidHash(intentHash) || !ValidHash(mac) {
		return Ticket{}, ErrInvalidTicket
	}
	exp, err := strconv.ParseInt(expPart, 10, 64)
	if err != nil || exp <= 0 || strconv.FormatInt(exp, 10) != expPart {
		return Ticket{}, ErrInvalidTicket
	}
	return Ticket{
		SecretID:   secretID,
		Exp:        exp,
		ExpPart:    expPart,
		IntentHash: intentHash,
		MAC:        mac,
	}, nil
}

// ValidWindow reports whether t.Exp falls within
// [now.Unix() - skewSec, now.Unix() + 86400 + skewSec].
func (t Ticket) ValidWindow(now time.Time, clockSkew time.Duration) bool {
	skewSec := int64(clockSkew / time.Second)
	if skewSec < 0 {
		skewSec = 0
	}
	nowUnix := now.Unix()
	maxHorizon := int64(MaxTTL / time.Second)
	return t.Exp >= nowUnix-skewSec && t.Exp <= nowUnix+maxHorizon+skewSec
}

// Verify checks the ticket's HMAC over (appKey, action, t.ExpPart, t.IntentHash)
// in constant time.
func (t Ticket) Verify(secretKey []byte, appKey, action string) bool {
	if !domain.ValidAppKey(appKey) || !domain.ValidAction(action) || !domain.ValidSecretID(t.SecretID) {
		return false
	}
	expPart := t.ExpPart
	if expPart == "" && t.Exp > 0 {
		expPart = strconv.FormatInt(t.Exp, 10)
	}
	if expPart == "" {
		return false
	}
	return EqualMAC(secretKey, Canonical(appKey, action, expPart, t.IntentHash), t.MAC)
}

// Sign builds a bgi1 ticket at now with ttl (1s <= ttl <= 24h).
func Sign(appKey, secretID string, secretKey []byte, action, subject string, ttl time.Duration, now time.Time) (string, error) {
	if !domain.ValidAppKey(appKey) || !domain.ValidSecretID(secretID) || len(secretKey) == 0 || !domain.ValidAction(action) {
		return "", ErrInvalidInput
	}
	if ttl < time.Second || ttl > MaxTTL || ttl%time.Second != 0 {
		return "", ErrInvalidInput
	}
	intentHash, err := HashSubject(subject)
	if err != nil {
		return "", err
	}
	exp := now.Unix() + int64(ttl/time.Second)
	if exp <= 0 {
		return "", ErrInvalidInput
	}
	expPart := strconv.FormatInt(exp, 10)
	canon := Canonical(appKey, action, expPart, intentHash)
	mac := SignMAC(secretKey, canon)
	ticket := Prefix + "." + secretID + "." + expPart + "." + intentHash + "." + mac
	if len(ticket) > MaxTicketLen {
		return "", ErrInvalidTicket
	}
	return ticket, nil
}
