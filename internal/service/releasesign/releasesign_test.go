package releasesign

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleChecksums = `e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  botguard_0.9.0_linux_amd64.tar.gz
29765d68f68c2065baa86cd49f307128bfe3c53702ccc6b836d84759cd90dfb3  botguard_0.9.0_darwin_arm64.tar.gz
`

func TestSignAndVerifyValid(t *testing.T) {
	pub, priv, err := GenerateKey("rel2026")
	if err != nil {
		t.Fatal(err)
	}
	// Ensure PrivateKey redacts secret key on String() and GoString()
	rawPriv := FormatPrivateKey(priv)
	if strings.Contains(priv.String(), strings.TrimPrefix(rawPriv, "rel2026:")) || !strings.Contains(priv.String(), "[REDACTED]") {
		t.Fatalf("PrivateKey.String() leaked secret material: %s", priv.String())
	}

	parsedPriv, err := ParsePrivateKey(rawPriv)
	if err != nil {
		t.Fatal(err)
	}
	parsedPub, err := ParsePublicKey(pub.String())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(parsedPriv.Public().Key, parsedPub.Key) {
		t.Fatal("derived public key mismatch")
	}
	// 64-byte private key format also parses cleanly
	full64 := "rel2026:" + base64.StdEncoding.EncodeToString(priv.Key)
	if k64, err := ParsePrivateKey(full64); err != nil || !bytes.Equal(k64.Key, priv.Key) {
		t.Fatalf("64-byte private key parse failed: %v", err)
	}

	sigFile, err := Sign("v0.9.0", []byte(sampleChecksums), parsedPriv)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sigFile), "version=v0.9.0\n") || !strings.Contains(string(sigFile), "ed25519:rel2026:") {
		t.Fatalf("unexpected signature file format:\n%s", sigFile)
	}

	matchedID, err := Verify("v0.9.0", []byte(sampleChecksums), sigFile, []PublicKey{parsedPub})
	if err != nil || matchedID != "rel2026" {
		t.Fatalf("Verify failed: id=%q err=%v", matchedID, err)
	}
}

func TestTamperedChecksumsRejected(t *testing.T) {
	pub, priv, err := GenerateKey("rel2026")
	if err != nil {
		t.Fatal(err)
	}
	sigFile, err := Sign("v0.9.0", []byte(sampleChecksums), priv)
	if err != nil {
		t.Fatal(err)
	}

	tampered := strings.Replace(sampleChecksums, "e3b0c442", "ffffffff", 1)
	if _, err := Verify("v0.9.0", []byte(tampered), sigFile, []PublicKey{pub}); err == nil {
		t.Fatal("expected tampered checksums to fail verification")
	}
}

func TestVersionTagReplayBlocked(t *testing.T) {
	pub, priv, err := GenerateKey("rel2026")
	if err != nil {
		t.Fatal(err)
	}
	oldSig, err := Sign("v0.8.2", []byte(sampleChecksums), priv)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Direct replay of v0.8.2 signature file during v0.9.0 upgrade
	if _, err := Verify("v0.9.0", []byte(sampleChecksums), oldSig, []PublicKey{pub}); err == nil {
		t.Fatal("expected old version signature replay to fail")
	}

	// 2. Attacker edits version=v0.8.2 -> version=v0.9.0 inside checksums.txt.sig:
	// must STILL fail because versionTag is bound inside the signed Ed25519 payload!
	rewrittenSig := bytes.Replace(oldSig, []byte("version=v0.8.2"), []byte("version=v0.9.0"), 1)
	if _, err := Verify("v0.9.0", []byte(sampleChecksums), rewrittenSig, []PublicKey{pub}); err == nil {
		t.Fatal("expected rewritten version= line to fail cryptographic payload check")
	}
}

func TestWrongKeyAndKeyRotation(t *testing.T) {
	pub2026, priv2026, _ := GenerateKey("rel2026")
	pub2027, priv2027, _ := GenerateKey("rel2027")
	_, attackerPriv, _ := GenerateKey("rel2026") // Same key ID, attacker's key material!

	// Attacker signs with matching key ID "rel2026" but wrong private key
	forgedSig, err := Sign("v0.9.0", []byte(sampleChecksums), attackerPriv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify("v0.9.0", []byte(sampleChecksums), forgedSig, []PublicKey{pub2026}); err == nil {
		t.Fatal("forged signature with matching key ID must fail")
	}

	// Untrusted key ID
	sig2027Only, err := Sign("v0.9.0", []byte(sampleChecksums), priv2027)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify("v0.9.0", []byte(sampleChecksums), sig2027Only, []PublicKey{pub2026}); err == nil {
		t.Fatal("signature by untrusted key ID must fail")
	}

	// Verifier trusting rotated list "rel2026,rel2027" accepts signatures from either key
	trustedList, err := ParsePublicKeys("# comment line\n" + pub2026.String() + "," + pub2027.String() + "\n")
	if err != nil || len(trustedList) != 2 {
		t.Fatalf("ParsePublicKeys: %v (%d)", err, len(trustedList))
	}
	if id, err := Verify("v0.9.0", []byte(sampleChecksums), sig2027Only, trustedList); err != nil || id != "rel2027" {
		t.Fatalf("key rotation verify failed: id=%q err=%v", id, err)
	}

	// Dual-signed release accepted by old-only, new-only, and both-key verifiers
	dualSig, err := Sign("v0.9.0", []byte(sampleChecksums), priv2026, priv2027)
	if err != nil {
		t.Fatal(err)
	}
	for name, set := range map[string][]PublicKey{
		"old-only": {pub2026},
		"new-only": {pub2027},
		"both":     trustedList,
	} {
		if _, err := Verify("v0.9.0", []byte(sampleChecksums), dualSig, set); err != nil {
			t.Fatalf("dual-signed verify (%s) failed: %v", name, err)
		}
	}
}

func TestMalformedInputsAndCLI(t *testing.T) {
	pub, priv, _ := GenerateKey("rel2026")
	validSig, _ := Sign("v0.9.0", []byte(sampleChecksums), priv)

	badSigs := map[string]string{
		"empty":              "",
		"missing version":    "ed25519:rel2026:AAAA\n",
		"duplicate version":  "version=v0.9.0\nversion=v0.9.0\n",
		"missing ed25519":    "version=v0.9.0\n",
		"unknown line":       string(validSig) + "extra=garbage\n",
		"bad sig base64":     "version=v0.9.0\ned25519:rel2026:not-base64!!!\n",
		"short sig bytes":    "version=v0.9.0\ned25519:rel2026:YWJj\n",
		"duplicate key line": string(validSig) + strings.Split(strings.TrimSpace(string(validSig)), "\n")[2] + "\n",
	}
	for name, content := range badSigs {
		if _, err := Verify("v0.9.0", []byte(sampleChecksums), []byte(content), []PublicKey{pub}); err == nil {
			t.Errorf("malformed case %q unexpectedly passed", name)
		}
	}

	if _, err := CanonicalPayload("0.9.0", []byte("abc")); err == nil {
		t.Error("version without v prefix must fail")
	}
	if _, err := CanonicalPayload("v0.9.0\nv0.9.1", []byte("abc")); err == nil {
		t.Error("version with newline must fail")
	}
	if _, err := CanonicalPayload("v0.9.0", nil); err == nil {
		t.Error("empty checksums must fail")
	}

	// Test RunVerifyCLI end-to-end with -file and -in and -pubkey-file
	dir := t.TempDir()
	chkPath := filepath.Join(dir, "checksums.txt")
	sigPath := filepath.Join(dir, "checksums.txt.sig")
	pubPath := filepath.Join(dir, "release-pubkey")
	if err := os.WriteFile(chkPath, []byte(sampleChecksums), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sigPath, validSig, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pubPath, []byte("# pinned key\n"+pub.String()+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var outBuf, errBuf bytes.Buffer
	code := RunVerifyCLI(
		[]string{"-version", "v0.9.0", "-file", chkPath, "-sig", sigPath, "-pubkey", pub.String()},
		func(string) string { return "" },
		&outBuf,
		&errBuf,
	)
	if code != 0 || errBuf.Len() != 0 {
		t.Fatalf("RunVerifyCLI valid: code=%d err=%s", code, errBuf.String())
	}

	outBuf.Reset()
	errBuf.Reset()
	code = RunVerifyCLI(
		[]string{"-version", "v0.9.0", "-in", chkPath, "-pubkey-file", pubPath},
		func(string) string { return "" },
		&outBuf,
		&errBuf,
	)
	if code != 0 {
		t.Fatalf("RunVerifyCLI -in/-pubkey-file: code=%d err=%s", code, errBuf.String())
	}

	// Wrong version tag -> exit code 1 with Chinese error on stderr
	outBuf.Reset()
	errBuf.Reset()
	code = RunVerifyCLI(
		[]string{"-version", "v0.9.1", "-file", chkPath, "-sig", sigPath, "-pubkey", pub.String()},
		func(string) string { return "" },
		&outBuf,
		&errBuf,
	)
	if code != 1 || !strings.Contains(errBuf.String(), "错误:") {
		t.Fatalf("RunVerifyCLI wrong version: code=%d err=%s", code, errBuf.String())
	}

	// Missing flags -> exit code 2
	outBuf.Reset()
	errBuf.Reset()
	if code := RunVerifyCLI([]string{"-version", "v0.9.0"}, nil, &outBuf, &errBuf); code != 2 {
		t.Fatalf("RunVerifyCLI missing flags: code=%d, want 2", code)
	}
}
