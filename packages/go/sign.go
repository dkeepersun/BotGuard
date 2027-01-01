package botguard

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"
)

// BG1-HMAC-SHA256 request signing, the counterpart of the gateway's
// internal/service/signature. Like Yidun, the secret key never leaves the
// business server; unlike Yidun's MD5 over concatenated parameters, the HMAC
// covers the exact request body bytes.
const (
	scheme     = "BG1-HMAC-SHA256"
	verifyPath = "/v1/verify"

	headerSecretID  = "X-BG-Secret-Id"
	headerTimestamp = "X-BG-Timestamp"
	headerNonce     = "X-BG-Nonce"
	headerSignature = "X-BG-Signature"

	// IntentScheme is the canonical HMAC header for pre-signed bgi1 intent tickets.
	IntentScheme = "BG1-INTENT-HMAC-SHA256"
	// IntentPrefix is the wire prefix for pre-signed business intent tickets.
	IntentPrefix = "bgi1"
	// DefaultIntentTTL is the recommended 5-minute TTL for pre-signed intent tickets.
	DefaultIntentTTL = 5 * time.Minute
	// MinIntentTTL is the minimum valid bgi1 ticket lifetime (1s).
	MinIntentTTL = time.Second
	// MaxIntentTTL is the maximum valid bgi1 ticket lifetime (24h).
	MaxIntentTTL = 24 * time.Hour
	// MaxIntentSubjectBytes bounds the UTF-8 byte length of a business intent subject.
	MaxIntentSubjectBytes = 512
)

// HashIntent returns the 64-character lowercase hex SHA-256 digest of subject's
// exact UTF-8 bytes (without trimming whitespace). An empty string, invalid
// UTF-8, or a string exceeding 512 UTF-8 bytes returns a *CallerError with
// code INVALID_REQUEST.
func HashIntent(subject string) (string, error) {
	if len(subject) < 1 || len(subject) > MaxIntentSubjectBytes || !utf8.ValidString(subject) {
		return "", &CallerError{
			Code:    "INVALID_REQUEST",
			Message: "intent subject 格式错误：应为 1–512 字节的合法 UTF-8 字符串",
		}
	}
	sum := sha256.Sum256([]byte(subject))
	return hex.EncodeToString(sum[:]), nil
}

func intentCanonical(appKey, action, expStr, intentHash string) string {
	return IntentScheme + "\n" + appKey + "\n" + action + "\n" + expStr + "\n" + intentHash
}

func canonical(method, path string, timestamp int64, nonce string, body []byte) string {
	sum := sha256.Sum256(body)
	return scheme + "\n" + method + "\n" + path + "\n" + strconv.FormatInt(timestamp, 10) + "\n" + nonce + "\n" + hex.EncodeToString(sum[:])
}

func sign(secretKey []byte, canonical string) string {
	mac := hmac.New(sha256.New, secretKey)
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

// newNonce is a 32-character URL-safe nonce from a CSPRNG.
func newNonce() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("botguard: crypto/rand: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// signHeaders sets the signature headers for one attempt. Every retry needs
// fresh ones: a reused nonce is rejected as a replay.
func signHeaders(h http.Header, secretID string, secretKey, body []byte, timestamp int64, nonce string) {
	h.Set(headerSecretID, secretID)
	h.Set(headerTimestamp, strconv.FormatInt(timestamp, 10))
	h.Set(headerNonce, nonce)
	h.Set(headerSignature, sign(secretKey, canonical(http.MethodPost, verifyPath, timestamp, nonce, body)))
}
