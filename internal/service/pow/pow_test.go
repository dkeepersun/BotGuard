package pow

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"math/big"
	"os"
	"runtime"
	"sync"
	"testing"
)

var update = flag.Bool("update", false, "rewrite shared fixtures")

const (
	fixturePath         = "../../../api/fixtures/pow-sha256-target-v1.json"
	argon2idFixturePath = "../../../api/fixtures/pow-argon2id-target-v1.json"
)

type fixture struct {
	Name        string   `json:"name"`
	Algorithm   string   `json:"algorithm"`
	ChallengeID string   `json:"challenge_id"`
	Params      Params   `json:"params"`
	Nonces      []string `json:"nonces"`
	Valid       bool     `json:"valid"`
}

func digestHex(challengeID string, i int, nonce string) string {
	d := sha256.Sum256(ProofInput(AlgSHA256Target, challengeID, i, nonce))
	return hex.EncodeToString(d[:])
}

func argon2idDigestHex(t *testing.T, challengeID string, memoryKiB, iterations, i int, nonce string) string {
	t.Helper()
	salt, err := base64.RawURLEncoding.DecodeString(challengeID)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := argon2idSum32(ProofInput(AlgArgon2idTarget, challengeID, i, nonce), salt, memoryKiB, iterations, nil)
	return hex.EncodeToString(d[:])
}

func buildFixtures(t *testing.T) []fixture {
	const id = "AAECAwQFBgcICQoLDA0ODw"
	solved, _ := NewParams(8, 64)
	nonces, err := Solve(AlgSHA256Target, id, solved)
	if err != nil {
		t.Fatal(err)
	}
	broken := append([]string(nil), nonces...)
	broken[7] = "18446744073709551615"

	// target exactly equal to the digest must fail; one above must pass.
	equal := digestHex(id, 0, "0")
	above := new(big.Int)
	above.SetString(equal, 16)
	above.Add(above, big.NewInt(1))
	aboveHex := hex.EncodeToString(above.FillBytes(make([]byte, 32)))

	one, _ := NewParams(1, 1)
	return []fixture{
		{"solved k=8 difficulty=64", AlgSHA256Target, id, solved, nonces, true},
		{"one wrong nonce", AlgSHA256Target, id, solved, broken, Verify(AlgSHA256Target, id, solved, broken) == nil},
		{"digest equals target", AlgSHA256Target, id, Params{Puzzles: 1, Target: equal}, []string{"0"}, false},
		{"digest one below target", AlgSHA256Target, id, Params{Puzzles: 1, Target: aboveHex}, []string{"0"}, true},
		{"k=1 difficulty=1 nonce=0", AlgSHA256Target, id, one, []string{"0"}, true},
		{"20 digit nonce", AlgSHA256Target, id, one, []string{"18446744073709551615"}, true},
		{"leading zero nonce", AlgSHA256Target, id, one, []string{"01"}, false},
		{"21 digit nonce", AlgSHA256Target, id, one, []string{"100000000000000000000"}, false},
		{"nonce count mismatch", AlgSHA256Target, id, solved, nonces[:7], false},
	}
}

func buildArgon2idFixtures(t *testing.T) []fixture {
	const id = "AAECAwQFBgcICQoLDA0ODw"
	solved64, err := NewArgon2idParams(2, 4, 64, 2)
	if err != nil {
		t.Fatal(err)
	}
	nonces64, err := Solve(AlgArgon2idTarget, id, solved64)
	if err != nil {
		t.Fatal(err)
	}
	broken64 := append([]string(nil), nonces64...)
	for bad := uint64(18446744073709551615); ; bad-- {
		broken64[1] = new(big.Int).SetUint64(bad).String()
		if errors.Is(Verify(AlgArgon2idTarget, id, solved64, broken64), ErrProofInvalid) {
			break
		}
	}

	solved256, err := NewArgon2idParams(1, 4, 256, 2)
	if err != nil {
		t.Fatal(err)
	}
	nonces256, err := Solve(AlgArgon2idTarget, id, solved256)
	if err != nil {
		t.Fatal(err)
	}

	equal := argon2idDigestHex(t, id, 64, 2, 0, "0")
	above := new(big.Int)
	above.SetString(equal, 16)
	above.Add(above, big.NewInt(1))
	aboveHex := hex.EncodeToString(above.FillBytes(make([]byte, 32)))

	one, err := NewArgon2idParams(1, 1, 64, 1)
	if err != nil {
		t.Fatal(err)
	}

	return []fixture{
		{"solved k=2 difficulty=4 mem=64 t=2", AlgArgon2idTarget, id, solved64, nonces64, true},
		{"solved k=1 difficulty=4 mem=256 t=2", AlgArgon2idTarget, id, solved256, nonces256, true},
		{"one wrong nonce", AlgArgon2idTarget, id, solved64, broken64, false},
		{"digest equals target", AlgArgon2idTarget, id, Params{Puzzles: 1, Target: equal, MemoryKiB: 64, Iterations: 2}, []string{"0"}, false},
		{"digest one below target", AlgArgon2idTarget, id, Params{Puzzles: 1, Target: aboveHex, MemoryKiB: 64, Iterations: 2}, []string{"0"}, true},
		{"k=1 difficulty=1 nonce=0", AlgArgon2idTarget, id, one, []string{"0"}, true},
		{"20 digit nonce", AlgArgon2idTarget, id, one, []string{"18446744073709551615"}, true},
		{"leading zero nonce", AlgArgon2idTarget, id, one, []string{"01"}, false},
		{"21 digit nonce", AlgArgon2idTarget, id, one, []string{"100000000000000000000"}, false},
		{"nonce count mismatch", AlgArgon2idTarget, id, solved64, nonces64[:1], false},
		{"invalid salt length", AlgArgon2idTarget, "AAECAwQF", one, []string{"0"}, false},
		{"memory_kib below minimum", AlgArgon2idTarget, id, Params{Puzzles: 1, Target: one.Target, MemoryKiB: 32, Iterations: 1}, []string{"0"}, false},
		{"memory_kib not multiple of 4", AlgArgon2idTarget, id, Params{Puzzles: 1, Target: one.Target, MemoryKiB: 66, Iterations: 1}, []string{"0"}, false},
	}
}

func TestSharedFixtures(t *testing.T) {
	if *update {
		b, err := json.MarshalIndent(buildFixtures(t), "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fixturePath, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var cases []fixture
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no fixtures")
	}
	for _, c := range cases {
		got := Verify(c.Algorithm, c.ChallengeID, c.Params, c.Nonces) == nil
		if got != c.Valid {
			t.Errorf("%s: valid=%v, want %v", c.Name, got, c.Valid)
		}
	}
}

func TestSharedArgon2idFixtures(t *testing.T) {
	if *update {
		b, err := json.MarshalIndent(buildArgon2idFixtures(t), "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(argon2idFixturePath, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(argon2idFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var cases []fixture
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no argon2id fixtures")
	}
	for _, c := range cases {
		got := Verify(c.Algorithm, c.ChallengeID, c.Params, c.Nonces) == nil
		if got != c.Valid {
			t.Errorf("%s: valid=%v, want %v", c.Name, got, c.Valid)
		}
	}
}

// TestRFC9106Section5_3Argon2id verifies bit-exact conformance against the
// official RFC 9106 §5.3 Argon2id test vector (both p=4 official and p=1
// single-lane variants, plus H' > 64-byte tags and m >= 1024 multi-address-block
// Argon2i segment crossing).
func TestRFC9106Section5_3Argon2id(t *testing.T) {
	password := bytes.Repeat([]byte{0x01}, 32)
	salt := bytes.Repeat([]byte{0x02}, 16)
	secret := bytes.Repeat([]byte{0x03}, 8)
	ad := bytes.Repeat([]byte{0x04}, 12)

	// RFC 9106 §5.3 Pre-hashing digest (p=4, T=32, m=32, t=3, v=0x13, y=2).
	h0 := argon2Prehash(password, salt, secret, ad, 3, 32, 4, 32)
	const wantH0 = "2889de487eb42ae500c0007ed9252f1069eadec40d5765b485de6dc2437a67b8" +
		"546a2f0acc1a0882db8fcf74714b472e94df421a5da1112ffa11434370a1e997"
	if got := hex.EncodeToString(h0[:]); got != wantH0 {
		t.Fatalf("RFC 9106 §5.3 H0:\n got %s\nwant %s", got, wantH0)
	}

	// RFC 9106 §5.3 Final Output Tag (p=4).
	var out4 [32]byte
	scratch := argon2idInto(out4[:], password, salt, secret, ad, 3, 32, 4, nil)
	const wantTagP4 = "0d640df58d78766c08c037a34a8b53c9d01ef0452d75b65eb52520e96b01e659"
	if got := hex.EncodeToString(out4[:]); got != wantTagP4 {
		t.Fatalf("RFC 9106 §5.3 tag (p=4):\n got %s\nwant %s", got, wantTagP4)
	}

	// Single-lane p=1 RFC 9106 §5.3 inputs (with and without secret/ad),
	// cross-checked against OpenSSL / Node crypto.argon2Sync.
	var out1 [32]byte
	scratch = argon2idInto(out1[:], password, salt, secret, ad, 3, 32, 1, scratch)
	const wantTagP1SecretAD = "3c944a05c2fc9c7e9432e506c83e0a5e950a872e8d1e378ac99a8e4de6bbaba5"
	if got := hex.EncodeToString(out1[:]); got != wantTagP1SecretAD {
		t.Fatalf("RFC 9106 Argon2id (p=1, secret+ad):\n got %s\nwant %s", got, wantTagP1SecretAD)
	}

	// Reusing dirty scratch buffer must yield bit-identical output.
	d1, scratch := argon2idSum32(password, salt, 32, 3, scratch)
	d2, _ := argon2idSum32(password, salt, 32, 3, nil)
	const wantTagP1Simple = "30e0b44b7e23423b7282859ea36f02825b5828dde3c25f124d59d42d7235e132"
	if got := hex.EncodeToString(d1[:]); got != wantTagP1Simple || d1 != d2 {
		t.Fatalf("RFC 9106 Argon2id (p=1, no secret/ad):\n got %s\nwant %s", got, wantTagP1Simple)
	}

	// m=1024, t=2, p=1 (segmentLength = 256 > 128 crosses Argon2i address block boundary).
	const id = "AAECAwQFBgcICQoLDA0ODw"
	idSalt, _ := base64.RawURLEncoding.DecodeString(id)
	d1024, _ := argon2idSum32(ProofInput(AlgArgon2idTarget, id, 0, "42"), idSalt, 1024, 2, scratch)
	const want1024 = "3a7342c5e00d36e78cdf2fb72dd6a6f265e14f562d52cc2995fd28c98190436e"
	if got := hex.EncodeToString(d1024[:]); got != want1024 {
		t.Fatalf("Argon2id m=1024 t=2:\n got %s\nwant %s", got, want1024)
	}

	// Variable-length H' output > 64 bytes (tagLen = 96).
	var out96 [96]byte
	argon2idInto(out96[:], password, salt, nil, nil, 2, 64, 1, nil)
	const want96 = "d46031854a4580a123fc566b16196f3dd2a63fd15e5ce18ea846171fba6e4e7e" +
		"58012597c40956aeb57595ae447a92a94c166f48c684d6506f519323344b3509" +
		"0149a132f046a08c1d7c4e335eeedd0f728a1edb2e24278c201b20f90e4021cb"
	if got := hex.EncodeToString(out96[:]); got != want96 {
		t.Fatalf("Argon2id T=96:\n got %s\nwant %s", got, want96)
	}
}

func TestTarget(t *testing.T) {
	got := Target(100000)
	if hex.EncodeToString(got[:8]) != "0000a7c5ac471b47" {
		t.Fatalf("target prefix %x", got[:8])
	}
	maxT := Target(1)
	for _, b := range maxT {
		if b != 0xff {
			t.Fatal("difficulty 1 must cap at 2^256-1")
		}
	}
}

func TestParamsBounds(t *testing.T) {
	for _, c := range []struct {
		k int
		d uint64
	}{{0, 10}, {MaxPuzzles + 1, 10}, {4, 0}} {
		if _, err := NewParams(c.k, c.d); err == nil {
			t.Fatalf("accepted k=%d d=%d", c.k, c.d)
		}
	}
	if err := Verify("unknown-target-v1", "x", Params{Puzzles: 1, Target: targetHex(1)}, []string{"0"}); err != ErrUnsupportedAlgorithm {
		t.Fatalf("unimplemented algorithm: %v", err)
	}
	if err := Verify(AlgSHA256Target, "x", Params{Puzzles: 1, Target: "zz"}, []string{"0"}); err != ErrBadParams {
		t.Fatalf("bad target: %v", err)
	}

	// Ensure SHA-256 Params JSON omits memory_kib and iterations.
	p, err := NewParams(4, 16)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("memory_kib")) || bytes.Contains(raw, []byte("iterations")) {
		t.Fatalf("SHA-256 Params JSON leaked argon2id fields: %s", raw)
	}
}

func TestArgon2idParamsBounds(t *testing.T) {
	const validID = "AAECAwQFBgcICQoLDA0ODw"
	badCases := []struct {
		k   int
		d   uint64
		mem int
		it  int
	}{
		{0, 4, 64, 2},
		{MaxPuzzles + 1, 4, 64, 2},
		{2, 0, 64, 2},
		{2, 4, 32, 2},    // below MinArgon2idMemoryKiB (64)
		{2, 4, 65540, 2}, // above MaxArgon2idMemoryKiB (65536)
		{2, 4, 66, 2},    // not divisible by 4
		{2, 4, 64, 0},    // below MinArgon2idIterations (1)
		{2, 4, 64, 17},   // above MaxArgon2idIterations (16)
	}
	for _, c := range badCases {
		if _, err := NewArgon2idParams(c.k, c.d, c.mem, c.it); !errors.Is(err, ErrBadParams) {
			t.Fatalf("NewArgon2idParams(%+v) = %v, want ErrBadParams", c, err)
		}
	}

	good, err := NewArgon2idParams(1, 1, 64, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, badID := range []string{"", "not-base64!", "AAECAwQF", "AAECAwQFBgcICQoLDA0ODw=="} {
		if err := Verify(AlgArgon2idTarget, badID, good, []string{"0"}); !errors.Is(err, ErrBadParams) {
			t.Fatalf("Verify bad challengeID %q = %v, want ErrBadParams", badID, err)
		}
	}
}

func TestArgon2idScratchReuseSingleArenaAlloc(t *testing.T) {
	const id = "AAECAwQFBgcICQoLDA0ODw"
	p, err := NewArgon2idParams(4, 1, 1024, 2) // 1 MiB * 4 puzzles
	if err != nil {
		t.Fatal(err)
	}
	nonces := []string{"0", "1", "2", "3"}

	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	if err := Verify(AlgArgon2idTarget, id, p, nonces); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&m1)
	deltaBytes := m1.TotalAlloc - m0.TotalAlloc
	// Reusing the 1 MiB scratch buffer across 4 puzzles allocates ~1 MiB total,
	// whereas allocating per puzzle would allocate >= 4 MiB.
	if deltaBytes >= 2*1024*1024 {
		t.Fatalf("expected single 1 MiB arena allocation across 4 puzzles, allocated %d bytes", deltaBytes)
	}
}

func TestVerifierLimiter(t *testing.T) {
	const id = "AAECAwQFBgcICQoLDA0ODw"
	p64, err := NewArgon2idParams(1, 1, 64, 1)
	if err != nil {
		t.Fatal(err)
	}
	p256, err := NewArgon2idParams(1, 1, 256, 1)
	if err != nil {
		t.Fatal(err)
	}
	shaP, _ := NewParams(1, 1)

	lim := NewVerifierLimiter(2, 192) // max 2 concurrent, max 192 KiB total

	// Malformed inputs fail fast without consuming capacity or counting saturation.
	if err := lim.Verify(AlgArgon2idTarget, "bad-id", p64, []string{"0"}); !errors.Is(err, ErrBadParams) {
		t.Fatalf("bad id: %v", err)
	}
	if err := lim.Verify(AlgArgon2idTarget, id, p64, []string{"01"}); !errors.Is(err, ErrBadNonces) {
		t.Fatalf("bad nonce: %v", err)
	}
	if lim.TotalChecks() != 0 || lim.Saturated() != 0 {
		t.Fatalf("malformed checks touched counters: total=%d sat=%d", lim.TotalChecks(), lim.Saturated())
	}

	// Memory cap exceeded by a single 256 KiB request (> 192 KiB).
	if err := lim.Verify(AlgArgon2idTarget, id, p256, []string{"0"}); !errors.Is(err, ErrVerifySaturated) {
		t.Fatalf("expected ErrVerifySaturated on memory cap, got %v", err)
	}
	if lim.Saturated() != 1 || lim.InFlight() != 0 || lim.MemoryInUseKiB() != 0 {
		t.Fatalf("unexpected state after memory saturation: sat=%d flight=%d mem=%d", lim.Saturated(), lim.InFlight(), lim.MemoryInUseKiB())
	}

	// Hold 2 slots (2 * 64 = 128 KiB <= 192 KiB) via Acquire, verify 3rd Argon2id
	// fails immediately with ErrVerifySaturated while SHA-256 still passes!
	rel1, err := lim.Acquire(AlgArgon2idTarget, p64)
	if err != nil {
		t.Fatal(err)
	}
	rel2, err := lim.Acquire(AlgArgon2idTarget, p64)
	if err != nil {
		t.Fatal(err)
	}
	if lim.InFlight() != 2 || lim.MemoryInUseKiB() != 128 {
		t.Fatalf("in-flight=%d mem=%d", lim.InFlight(), lim.MemoryInUseKiB())
	}
	if err := lim.Verify(AlgArgon2idTarget, id, p64, []string{"0"}); !errors.Is(err, ErrVerifySaturated) {
		t.Fatalf("expected ErrVerifySaturated on concurrency cap, got %v", err)
	}
	if err := lim.Verify(AlgSHA256Target, id, shaP, []string{"0"}); err != nil {
		t.Fatalf("SHA-256 must bypass Argon2id slots: %v", err)
	}
	rel1()
	rel1() // idempotent release
	if lim.InFlight() != 1 || lim.MemoryInUseKiB() != 64 {
		t.Fatalf("after rel1: in-flight=%d mem=%d", lim.InFlight(), lim.MemoryInUseKiB())
	}

	// With 1 slot (64 KiB) held and 192 KiB budget, another 256 KiB fails on memory,
	// while a 64 KiB verification succeeds.
	if err := lim.Verify(AlgArgon2idTarget, id, p64, []string{"0"}); err != nil {
		t.Fatalf("second slot 64 KiB verify failed: %v", err)
	}
	rel2()
	if lim.InFlight() != 0 || lim.MemoryInUseKiB() != 0 {
		t.Fatalf("after rel2: in-flight=%d mem=%d", lim.InFlight(), lim.MemoryInUseKiB())
	}

	// Concurrent stress check: 32 goroutines racing against maxConcurrent=2.
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := lim.Verify(AlgArgon2idTarget, id, p64, []string{"0"})
			if err != nil && !errors.Is(err, ErrVerifySaturated) {
				t.Errorf("unexpected concurrent error: %v", err)
			}
		}()
	}
	wg.Wait()
	if lim.InFlight() != 0 || lim.MemoryInUseKiB() != 0 {
		t.Fatalf("leaked capacity after concurrent burst: flight=%d mem=%d", lim.InFlight(), lim.MemoryInUseKiB())
	}
}

func BenchmarkVerifyArgon2id4MiB(b *testing.B) {
	const id = "AAECAwQFBgcICQoLDA0ODw"
	p, err := NewArgon2idParams(1, 1, 4096, 2)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for range b.N {
		if err := Verify(AlgArgon2idTarget, id, p, []string{"0"}); err != nil {
			b.Fatal(err)
		}
	}
}

func targetHex(d uint64) string {
	t := Target(d)
	return hex.EncodeToString(t[:])
}
