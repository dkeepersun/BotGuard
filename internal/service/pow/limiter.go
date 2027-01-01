package pow

import (
	"runtime"
	"sync"
	"sync/atomic"
)

const defaultMaxMemoryKiB int64 = 256 * 1024 // 256 MiB

// VerifierLimiter enforces a non-blocking global concurrency and memory budget
// on Argon2id PoW verifications so forged solve floods fail fast with
// ErrVerifySaturated instead of queueing unbounded goroutines or RAM.
//
// SHA-256 verifications bypass the Argon2id slots and execute directly.
type VerifierLimiter struct {
	maxConcurrent int64
	maxMemoryKiB  int64

	mu          sync.Mutex
	inFlight    atomic.Int64
	memoryInUse atomic.Int64
	totalChecks atomic.Int64
	saturated   atomic.Int64
}

// NewVerifierLimiter creates a limiter allowing up to maxConcurrent simultaneous
// Argon2id verifications and maxMemoryKiB total scratch RAM. Values <= 0 use
// sensible defaults (runtime.NumCPU() and 256 MiB respectively).
func NewVerifierLimiter(maxConcurrent int, maxMemoryKiB int64) *VerifierLimiter {
	if maxConcurrent <= 0 {
		maxConcurrent = max(1, runtime.NumCPU())
	}
	if maxMemoryKiB <= 0 {
		maxMemoryKiB = defaultMaxMemoryKiB
	}
	return &VerifierLimiter{
		maxConcurrent: int64(maxConcurrent),
		maxMemoryKiB:  maxMemoryKiB,
	}
}

// MaxConcurrent returns the configured Argon2id concurrency cap.
func (l *VerifierLimiter) MaxConcurrent() int {
	if l == nil {
		return 0
	}
	return int(l.maxConcurrent)
}

// MaxMemoryKiB returns the configured Argon2id memory budget in KiB.
func (l *VerifierLimiter) MaxMemoryKiB() int64 {
	if l == nil {
		return 0
	}
	return l.maxMemoryKiB
}

// InFlight returns the number of Argon2id verifications currently running.
func (l *VerifierLimiter) InFlight() int64 {
	if l == nil {
		return 0
	}
	return l.inFlight.Load()
}

// MemoryInUseKiB returns the Argon2id scratch memory currently reserved in KiB.
func (l *VerifierLimiter) MemoryInUseKiB() int64 {
	if l == nil {
		return 0
	}
	return l.memoryInUse.Load()
}

// TotalChecks returns the total number of Argon2id verifications admitted and run.
func (l *VerifierLimiter) TotalChecks() int64 {
	if l == nil {
		return 0
	}
	return l.totalChecks.Load()
}

// Saturated returns the number of Argon2id verification attempts rejected due
// to concurrency or memory saturation.
func (l *VerifierLimiter) Saturated() int64 {
	if l == nil {
		return 0
	}
	return l.saturated.Load()
}

// Acquire non-blockingly reserves 1 slot and p.MemoryKiB KiB for an
// AlgArgon2idTarget verification, returning a release callback (idempotent) or
// ErrVerifySaturated when full. For AlgSHA256Target it is a no-op.
func (l *VerifierLimiter) Acquire(algorithm string, p Params) (func(), error) {
	if l == nil || algorithm != AlgArgon2idTarget {
		return func() {}, nil
	}
	if p.MemoryKiB < MinArgon2idMemoryKiB || p.MemoryKiB > MaxArgon2idMemoryKiB || p.MemoryKiB%4 != 0 {
		return nil, ErrBadParams
	}
	mem := int64(p.MemoryKiB)

	l.mu.Lock()
	curFlight := l.inFlight.Load()
	curMem := l.memoryInUse.Load()
	if curFlight+1 > l.maxConcurrent || curMem+mem > l.maxMemoryKiB {
		l.mu.Unlock()
		l.saturated.Add(1)
		return nil, ErrVerifySaturated
	}
	l.inFlight.Store(curFlight + 1)
	l.memoryInUse.Store(curMem + mem)
	l.mu.Unlock()

	l.totalChecks.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			l.inFlight.Add(-1)
			l.memoryInUse.Add(-mem)
			l.mu.Unlock()
		})
	}, nil
}

// Verify checks every puzzle like pow.Verify, guarding AlgArgon2idTarget behind
// the non-blocking concurrency and memory budget. Cheap parameter and nonce
// format validation runs before acquiring capacity.
func (l *VerifierLimiter) Verify(algorithm, challengeID string, p Params, nonces []string) error {
	if l == nil || algorithm != AlgArgon2idTarget {
		return Verify(algorithm, challengeID, p, nonces)
	}
	target, salt, err := prepareArgon2id(challengeID, p)
	if err != nil {
		return err
	}
	if err := CheckNonces(p, nonces); err != nil {
		return err
	}
	release, err := l.Acquire(algorithm, p)
	if err != nil {
		return err
	}
	defer release()
	return verifyArgon2idPrepared(challengeID, p, target, salt, nonces)
}
