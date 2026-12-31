package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dkeepersun/BotGuard/internal/service/releasesign"
)

func TestCLIRoundTripAndSecurityChecks(t *testing.T) {
	var out, errOut bytes.Buffer

	// 1. keygen
	if code := run([]string{"keygen", "-id", "rel2026"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("keygen failed (%d): %s", code, errOut.String())
	}
	var pubSpec, privSpec string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if v, ok := strings.CutPrefix(line, "BOTGUARD_RELEASE_PUBKEY="); ok {
			pubSpec = v
		}
		if v, ok := strings.CutPrefix(line, "BOTGUARD_RELEASE_SIGNING_KEY="); ok {
			privSpec = v
		}
	}
	if pubSpec == "" || privSpec == "" {
		t.Fatalf("keygen output missing keys:\n%s", out.String())
	}

	env := func(k string) string {
		if k == releasesign.SigningKeyEnv {
			return privSpec
		}
		return ""
	}

	// 2. pubkey derivation from env
	out.Reset()
	errOut.Reset()
	if code := run([]string{"pubkey"}, env, &out, &errOut); code != 0 || strings.TrimSpace(out.String()) != pubSpec {
		t.Fatalf("pubkey: code=%d got=%q want=%q err=%s", code, out.String(), pubSpec, errOut.String())
	}

	// 3. Reject private key passed as CLI flag
	out.Reset()
	errOut.Reset()
	if code := run([]string{"sign", "-key", privSpec, "-version", "v0.9.0", "-in", "x"}, env, &out, &errOut); code != 2 {
		t.Fatalf("expected CLI -key rejection (code 2), got %d", code)
	}

	// 4. Sign & verify round-trip
	dir := t.TempDir()
	chkFile := filepath.Join(dir, "checksums.txt")
	sigFile := filepath.Join(dir, "checksums.txt.sig")
	if err := os.WriteFile(chkFile, []byte("abcd1234  botguard_0.9.0_linux_amd64.tar.gz\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"sign", "-version", "v0.9.0", "-in", chkFile, "-out", sigFile}, env, &out, &errOut); code != 0 {
		t.Fatalf("sign failed (%d): %s", code, errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"verify", "-version", "v0.9.0", "-in", chkFile, "-sig", sigFile, "-pubkey", pubSpec}, nil, &out, &errOut); code != 0 {
		t.Fatalf("verify failed (%d): %s", code, errOut.String())
	}

	// 5. Wrong version tag fails verification with exit code 1
	out.Reset()
	errOut.Reset()
	if code := run([]string{"verify", "-version", "v0.9.1", "-in", chkFile, "-sig", sigFile, "-pubkey", pubSpec}, nil, &out, &errOut); code != 1 {
		t.Fatalf("verify wrong version: code=%d, want 1", code)
	}
}
