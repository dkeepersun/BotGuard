// Package pow implements the multi-puzzle, numeric-target proof of work
// described in api/contract-v1.md.
package pow

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"
	"strconv"
)

const (
	AlgSHA256Target   = "sha256-target-v1"
	AlgArgon2idTarget = "argon2id-target-v1"

	MaxPuzzles     = 32
	MaxNonceDigits = 20

	MinArgon2idMemoryKiB  = 64
	MaxArgon2idMemoryKiB  = 65536
	MinArgon2idIterations = 1
	MaxArgon2idIterations = 16
	Argon2idSaltLen       = 16
)

var (
	ErrUnsupportedAlgorithm = errors.New("pow: unsupported algorithm")
	ErrBadParams            = errors.New("pow: invalid params")
	ErrBadNonces            = errors.New("pow: malformed nonces")
	ErrProofInvalid         = errors.New("pow: proof does not meet target")
	ErrVerifySaturated      = errors.New("pow: verification capacity saturated")
)

// Params are the server-chosen puzzle parameters carried inside a signed challenge.
type Params struct {
	Puzzles    int    `json:"puzzles"`
	Target     string `json:"target"`
	MemoryKiB  int    `json:"memory_kib,omitempty"`
	Iterations int    `json:"iterations,omitempty"`
}

// NewParams builds SHA-256 params for k puzzles, each needing difficulty expected attempts.
func NewParams(puzzles int, difficulty uint64) (Params, error) {
	if puzzles < 1 || puzzles > MaxPuzzles || difficulty < 1 {
		return Params{}, ErrBadParams
	}
	t := Target(difficulty)
	return Params{Puzzles: puzzles, Target: hex.EncodeToString(t[:])}, nil
}

// NewArgon2idParams builds Argon2id params for k puzzles, each needing
// difficulty expected attempts with memoryKiB KiB RAM and iterations passes.
func NewArgon2idParams(puzzles int, difficulty uint64, memoryKiB, iterations int) (Params, error) {
	if puzzles < 1 || puzzles > MaxPuzzles || difficulty < 1 {
		return Params{}, ErrBadParams
	}
	if err := checkArgon2idCost(memoryKiB, iterations); err != nil {
		return Params{}, err
	}
	t := Target(difficulty)
	return Params{
		Puzzles:    puzzles,
		Target:     hex.EncodeToString(t[:]),
		MemoryKiB:  memoryKiB,
		Iterations: iterations,
	}, nil
}

func checkArgon2idCost(memoryKiB, iterations int) error {
	if memoryKiB < MinArgon2idMemoryKiB || memoryKiB > MaxArgon2idMemoryKiB || memoryKiB%4 != 0 {
		return ErrBadParams
	}
	if iterations < MinArgon2idIterations || iterations > MaxArgon2idIterations {
		return ErrBadParams
	}
	return nil
}

// Target returns floor(2^256 / difficulty), capped at 2^256-1.
func Target(difficulty uint64) [32]byte {
	var out [32]byte
	if difficulty <= 1 {
		for i := range out {
			out[i] = 0xff
		}
		return out
	}
	n := new(big.Int).Lsh(big.NewInt(1), 256)
	n.Quo(n, new(big.Int).SetUint64(difficulty))
	n.FillBytes(out[:])
	return out
}

// ProofInput is the exact byte string hashed for puzzle i.
func ProofInput(algorithm, challengeID string, i int, nonce string) []byte {
	return []byte("BG1\n" + algorithm + "\n" + challengeID + "\n" + strconv.Itoa(i) + "\n" + nonce)
}

// ValidNonce enforces the canonical decimal form: [0-9]{1,20}, no leading zero.
func ValidNonce(s string) bool {
	if len(s) == 0 || len(s) > MaxNonceDigits {
		return false
	}
	if len(s) > 1 && s[0] == '0' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// CheckNonces validates count and format without hashing, so callers can
// reject malformed submissions before spending any state.
func CheckNonces(p Params, nonces []string) error {
	if len(nonces) != p.Puzzles {
		return ErrBadNonces
	}
	for _, n := range nonces {
		if !ValidNonce(n) {
			return ErrBadNonces
		}
	}
	return nil
}

func decodeTarget(p Params) ([32]byte, error) {
	var t [32]byte
	if p.Puzzles < 1 || p.Puzzles > MaxPuzzles || len(p.Target) != 64 {
		return t, ErrBadParams
	}
	b, err := hex.DecodeString(p.Target)
	if err != nil {
		return t, ErrBadParams
	}
	copy(t[:], b)
	return t, nil
}

func prepareArgon2id(challengeID string, p Params) ([32]byte, []byte, error) {
	target, err := decodeTarget(p)
	if err != nil {
		return target, nil, err
	}
	if err := checkArgon2idCost(p.MemoryKiB, p.Iterations); err != nil {
		return target, nil, err
	}
	if len(challengeID) != 22 {
		return target, nil, ErrBadParams
	}
	salt, err := base64.RawURLEncoding.DecodeString(challengeID)
	if err != nil || len(salt) != Argon2idSaltLen {
		return target, nil, ErrBadParams
	}
	return target, salt, nil
}

func verifyArgon2idPrepared(challengeID string, p Params, target [32]byte, salt []byte, nonces []string) error {
	var scratch []argon2Block
	for i, n := range nonces {
		var d [32]byte
		d, scratch = argon2idSum32(ProofInput(AlgArgon2idTarget, challengeID, i, n), salt, p.MemoryKiB, p.Iterations, scratch)
		if bytes.Compare(d[:], target[:]) >= 0 {
			return ErrProofInvalid
		}
	}
	return nil
}

// Verify checks every puzzle and stops at the first failure.
func Verify(algorithm, challengeID string, p Params, nonces []string) error {
	switch algorithm {
	case AlgSHA256Target:
		target, err := decodeTarget(p)
		if err != nil {
			return err
		}
		if err := CheckNonces(p, nonces); err != nil {
			return err
		}
		for i, n := range nonces {
			d := sha256.Sum256(ProofInput(algorithm, challengeID, i, n))
			if bytes.Compare(d[:], target[:]) >= 0 {
				return ErrProofInvalid
			}
		}
		return nil
	case AlgArgon2idTarget:
		target, salt, err := prepareArgon2id(challengeID, p)
		if err != nil {
			return err
		}
		if err := CheckNonces(p, nonces); err != nil {
			return err
		}
		return verifyArgon2idPrepared(challengeID, p, target, salt, nonces)
	default:
		return ErrUnsupportedAlgorithm
	}
}

// Solve finds the smallest valid nonce for each puzzle. It exists for tests,
// fixtures and reference clients; the server never calls it.
func Solve(algorithm, challengeID string, p Params) ([]string, error) {
	switch algorithm {
	case AlgSHA256Target:
		target, err := decodeTarget(p)
		if err != nil {
			return nil, err
		}
		nonces := make([]string, p.Puzzles)
		for i := range nonces {
			for n := uint64(0); ; n++ {
				s := strconv.FormatUint(n, 10)
				d := sha256.Sum256(ProofInput(algorithm, challengeID, i, s))
				if bytes.Compare(d[:], target[:]) < 0 {
					nonces[i] = s
					break
				}
			}
		}
		return nonces, nil
	case AlgArgon2idTarget:
		target, salt, err := prepareArgon2id(challengeID, p)
		if err != nil {
			return nil, err
		}
		var scratch []argon2Block
		nonces := make([]string, p.Puzzles)
		for i := range nonces {
			for n := uint64(0); ; n++ {
				s := strconv.FormatUint(n, 10)
				var d [32]byte
				d, scratch = argon2idSum32(ProofInput(algorithm, challengeID, i, s), salt, p.MemoryKiB, p.Iterations, scratch)
				if bytes.Compare(d[:], target[:]) < 0 {
					nonces[i] = s
					break
				}
			}
		}
		return nonces, nil
	default:
		return nil, ErrUnsupportedAlgorithm
	}
}
