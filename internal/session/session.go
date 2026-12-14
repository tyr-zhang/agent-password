// Package session owns the unlocked state: the in-memory DEK/KEK, idle and
// hard timeouts, and the failed-unlock backoff required by the design.
package session

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/tyr-zhang/agent-password/internal/crypto"
)

const (
	DefaultIdleTimeout = 8 * time.Hour
	DefaultHardTimeout = 365 * 24 * time.Hour // one year
	DefaultConfirmTTL  = 5 * time.Minute
	DefaultFillTTL     = 60 * time.Second
	MaxFailedAttempts  = 5
	MaxBackoff         = 60 * time.Second
)

var ErrLocked = errors.New("session: vault is locked")

type Config struct {
	IdleTimeout time.Duration
	HardTimeout time.Duration
	ConfirmTTL  time.Duration
	FillTTL     time.Duration
	// BackoffStep is the delay after a first failed attempt; every further
	// failure doubles it, up to MaxBackoff. Zero means one second. It exists
	// so tests can reach the stop threshold without waiting; production never
	// sets it.
	BackoffStep time.Duration
}

func DefaultConfig() Config {
	return Config{
		IdleTimeout: DefaultIdleTimeout,
		HardTimeout: DefaultHardTimeout,
		ConfirmTTL:  DefaultConfirmTTL,
		FillTTL:     DefaultFillTTL,
	}
}

type Session struct {
	mu          sync.Mutex
	cfg         Config
	unlockedAt  time.Time
	lastUse     time.Time
	unlockUntil time.Time
	dek         []byte
	kek         []byte
	failures    int
	lockUntil   time.Time
	// verifyFailures counts failed `cred verify` attempts since the last
	// unlock. It is kept apart from failures on purpose: calling Failure on
	// an unlocked session makes it lock itself once the backoff passes (see
	// statusLocked), and a mistyped stored value must neither do that nor
	// share the master-password count.
	verifyFailures int
	verifyUntil    time.Time
	onLock         func()
}

func New(cfg Config) *Session {
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	if cfg.HardTimeout <= 0 {
		cfg.HardTimeout = DefaultHardTimeout
	}
	return &Session{cfg: cfg}
}

// OnLock registers a callback invoked whenever the session transitions to
// locked (including idle expiry detected during an action).
func (s *Session) OnLock(fn func()) { s.onLock = fn }

func (s *Session) Unlock(dek, kek []byte) {
	s.UnlockWithDuration(dek, kek, 0)
}

// UnlockWithDuration loads keys with an absolute deadline from now. A
// positive duration suspends the idle timeout for this unlock generation;
// the hard timeout always still applies.
func (s *Session) UnlockWithDuration(dek, kek []byte, duration time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	crypto.Zero(s.dek)
	crypto.Zero(s.kek)
	s.dek = append([]byte(nil), dek...)
	s.kek = append([]byte(nil), kek...)
	s.failures = 0
	s.verifyFailures = 0
	s.lockUntil = time.Time{}
	s.verifyUntil = time.Time{}
	now := time.Now()
	s.unlockedAt = now
	s.lastUse = now
	s.unlockUntil = time.Time{}
	if duration > 0 {
		s.unlockUntil = now.Add(duration)
	}
}

func (s *Session) Lock() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clear()
}

func (s *Session) clear() {
	crypto.Zero(s.dek)
	crypto.Zero(s.kek)
	s.dek = nil
	s.kek = nil
	s.unlockedAt = time.Time{}
	s.lastUse = time.Time{}
	s.unlockUntil = time.Time{}
	fn := s.onLock
	if fn != nil {
		go fn()
	}
}

func (s *Session) IsUnlocked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked() == nil
}

func (s *Session) statusLocked() error {
	if s.dek == nil || s.kek == nil {
		return ErrLocked
	}
	if !s.lockUntil.IsZero() && time.Now().After(s.lockUntil) {
		s.clear()
		return ErrLocked
	}
	now := time.Now()
	if now.After(s.unlockedAt.Add(s.cfg.HardTimeout)) {
		s.clear()
		return ErrLocked
	}
	if !s.unlockUntil.IsZero() {
		if now.After(s.unlockUntil) {
			s.clear()
			return ErrLocked
		}
	} else if now.After(s.lastUse.Add(s.cfg.IdleTimeout)) {
		s.clear()
		return ErrLocked
	}
	return nil
}

// Keys returns copies of the session keys, enforcing timeouts.
func (s *Session) Keys() (dek, kek []byte, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.statusLocked(); err != nil {
		return nil, nil, err
	}
	s.lastUse = time.Now()
	return append([]byte(nil), s.dek...), append([]byte(nil), s.kek...), nil
}

// Touch records a successful action, preventing idle lockout.
func (s *Session) Touch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dek != nil {
		s.lastUse = time.Now()
	}
}

func (s *Session) Failure() (retryAfter time.Duration, shouldStop bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures++
	d, stop := backoff(s.failures, s.cfg.BackoffStep)
	s.lockUntil = time.Now().Add(d)
	return d, stop
}

// VerifyFailure records a failed `cred verify`: the caller supplied a value
// that differs from the stored one. A successful unlock is the only thing
// that clears the count, so knowing one stored value never buys unlimited
// guesses at another. Unlike Failure it never locks the session; the fifth
// mismatch returns shouldStop and the daemon exits.
func (s *Session) VerifyFailure() (retryAfter time.Duration, shouldStop bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.verifyFailures++
	d, stop := backoff(s.verifyFailures, s.cfg.BackoffStep)
	s.verifyUntil = time.Now().Add(d)
	return d, stop
}

// backoff is the curve every failed-attempt count follows: step after the
// first failure, doubling up to MaxBackoff, and a stop once the fifth attempt
// fails. A zero step is one second.
func backoff(failures int, step time.Duration) (delay time.Duration, shouldStop bool) {
	if step <= 0 {
		step = time.Second
	}
	d := step
	for i := 1; i < failures && d < MaxBackoff; i++ {
		d *= 2
	}
	if d > MaxBackoff {
		d = MaxBackoff
	}
	return d, failures >= MaxFailedAttempts
}

// BackoffRemaining reports how long the caller should wait after failed
// unlock attempts. Zero means another attempt is allowed now.
func (s *Session) BackoffRemaining() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lockUntil.IsZero() {
		return 0
	}
	d := time.Until(s.lockUntil)
	if d < 0 {
		return 0
	}
	return d
}

// VerifyBackoff reports how long `cred verify` must wait after a mismatch.
// Zero means another attempt is allowed now.
func (s *Session) VerifyBackoff() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.verifyUntil.IsZero() {
		return 0
	}
	d := time.Until(s.verifyUntil)
	if d < 0 {
		return 0
	}
	return d
}

func (s *Session) ResetFailures() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = 0
	s.verifyFailures = 0
	s.lockUntil = time.Time{}
	s.verifyUntil = time.Time{}
}

func (s *Session) Status() (unlocked bool, expiresAt time.Time, failures int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.statusLocked(); err != nil {
		return false, time.Time{}, s.failures
	}
	expiresAt = s.unlockedAt.Add(s.cfg.HardTimeout)
	if !s.unlockUntil.IsZero() {
		if s.unlockUntil.Before(expiresAt) {
			expiresAt = s.unlockUntil
		}
	} else if idle := s.lastUse.Add(s.cfg.IdleTimeout); idle.Before(expiresAt) {
		expiresAt = idle
	}
	return true, expiresAt, s.failures
}

// StableID derives a short, non-secret identifier for this unlocked session,
// used to bind fill handles to a session generation.
func (s *Session) StableID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dek == nil {
		return ""
	}
	sum := sha256.Sum256(s.dek)
	return hex.EncodeToString(sum[:8])
}
