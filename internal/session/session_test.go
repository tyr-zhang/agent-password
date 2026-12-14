package session

import (
	"bytes"
	"testing"
	"time"
)

func TestUnlockKeysAndLock(t *testing.T) {
	s := New(DefaultConfig())
	if s.IsUnlocked() {
		t.Fatal("new session is unlocked")
	}
	dek := bytes.Repeat([]byte{1}, 32)
	kek := bytes.Repeat([]byte{2}, 32)
	s.Unlock(dek, kek)
	gotDEK, gotKEK, err := s.Keys()
	if err != nil || !bytes.Equal(gotDEK, dek) || !bytes.Equal(gotKEK, kek) {
		t.Fatalf("keys: %v", err)
	}
	s.Lock()
	if _, _, err := s.Keys(); err == nil {
		t.Fatal("locked session returned keys")
	}
}

func TestBackoffAndStop(t *testing.T) {
	s := New(DefaultConfig())
	var stop bool
	for i, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second} {
		got, shouldStop := s.Failure()
		if got != want {
			t.Errorf("failure %d: backoff %v, want %v", i+1, got, want)
		}
		stop = shouldStop
	}
	if !stop {
		t.Fatal("five failures did not request shutdown")
	}
	s.ResetFailures()
	if s.BackoffRemaining() != 0 {
		t.Fatal("reset did not clear backoff")
	}
	if s.VerifyBackoff() != 0 {
		t.Fatal("reset did not clear the verify backoff")
	}
}

// A mismatch in `cred verify` follows the unlock backoff curve but keeps a
// count of its own.
func TestVerifyFailureSharesCurveNotState(t *testing.T) {
	s := New(Config{IdleTimeout: time.Hour, HardTimeout: time.Hour})
	s.Unlock(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32))
	var stop bool
	for i, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second} {
		delay, shouldStop := s.VerifyFailure()
		if delay != want {
			t.Errorf("mismatch %d: backoff %v, want %v", i+1, delay, want)
		}
		stop = shouldStop
		if remaining := s.VerifyBackoff(); remaining <= 0 || remaining > want {
			t.Errorf("mismatch %d: %v left to wait", i+1, remaining)
		}
		if _, _, failures := s.Status(); failures != 0 || s.BackoffRemaining() != 0 {
			t.Errorf("mismatch %d reached the master-password count: %d failures, %v to wait",
				i+1, failures, s.BackoffRemaining())
		}
		// Step past the wait instead of sleeping through it.
		s.verifyUntil = time.Time{}
	}
	if !stop {
		t.Fatal("five mismatches did not request shutdown")
	}
}

// Unlike Failure on an unlocked session, whose wait ends in a lock (see
// statusLocked), a mismatch leaves the session open, and nothing but an
// unlock clears the count.
func TestVerifyFailureKeepsTheSessionOpen(t *testing.T) {
	s := New(Config{IdleTimeout: time.Hour, HardTimeout: time.Hour, BackoffStep: 10 * time.Millisecond})
	s.Unlock(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32))
	s.VerifyFailure()
	s.verifyUntil = time.Now().Add(-time.Second)
	if !s.IsUnlocked() {
		t.Fatal("a failed verify locked the session")
	}
	// Routine use neither spends nor clears the count: the next mismatch is
	// the second one, with the longer wait.
	s.Keys()
	s.Touch()
	s.Status()
	if delay, stop := s.VerifyFailure(); delay != 20*time.Millisecond || stop {
		t.Fatalf("count did not survive routine use: delay %v stop %v", delay, stop)
	}
}

func TestVerifyFailuresClearOnUnlock(t *testing.T) {
	s := New(Config{IdleTimeout: time.Hour, HardTimeout: time.Hour})
	dek, kek := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	s.Unlock(dek, kek)
	for i := 0; i < 3; i++ {
		s.VerifyFailure()
		s.verifyUntil = time.Time{}
	}
	s.Lock()
	s.Unlock(dek, kek)
	if s.verifyFailures != 0 || s.VerifyBackoff() != 0 {
		t.Fatalf("unlock left %d mismatches and %v to wait", s.verifyFailures, s.VerifyBackoff())
	}
	if delay, stop := s.VerifyFailure(); delay != time.Second || stop {
		t.Fatalf("count did not restart after unlock: delay %v stop %v", delay, stop)
	}
}

func TestIdleExpiry(t *testing.T) {
	s := New(Config{IdleTimeout: 20 * time.Millisecond, HardTimeout: time.Hour})
	s.Unlock(bytes.Repeat([]byte{3}, 32), bytes.Repeat([]byte{4}, 32))
	time.Sleep(40 * time.Millisecond)
	if _, _, err := s.Keys(); err == nil {
		t.Fatal("idle session did not expire")
	}
}

func TestDefaultTimeouts(t *testing.T) {
	if DefaultIdleTimeout != 8*time.Hour || DefaultHardTimeout != 365*24*time.Hour {
		t.Fatalf("unexpected default session timeouts: idle=%v hard=%v", DefaultIdleTimeout, DefaultHardTimeout)
	}
}

func TestUnlockWithDurationDeadline(t *testing.T) {
	s := New(Config{IdleTimeout: 20 * time.Millisecond, HardTimeout: time.Hour})
	locked := make(chan struct{}, 1)
	s.OnLock(func() { locked <- struct{}{} })
	s.UnlockWithDuration(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), 300*time.Millisecond)

	// Past the idle timeout, but the per-unlock deadline suspends idle expiry.
	time.Sleep(80 * time.Millisecond)
	unlocked, expires, _ := s.Status()
	if !unlocked {
		t.Fatal("per-unlock deadline did not suspend idle expiry")
	}
	if remaining := time.Until(expires); remaining < 100*time.Millisecond || remaining > 250*time.Millisecond {
		t.Fatalf("expires_at %v (%v away), want ~300ms from unlock", expires, remaining)
	}

	time.Sleep(260 * time.Millisecond)
	if s.IsUnlocked() {
		t.Fatal("session did not expire at the per-unlock deadline")
	}
	select {
	case <-locked:
	case <-time.After(time.Second):
		t.Fatal("OnLock was not called on deadline expiry")
	}
	if !s.unlockUntil.IsZero() {
		t.Fatal("expiry left a stale unlock deadline")
	}
}

func TestUnlockWithDurationHardTimeoutWins(t *testing.T) {
	s := New(Config{IdleTimeout: time.Hour, HardTimeout: 40 * time.Millisecond})
	s.UnlockWithDuration(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), time.Hour)
	_, expires, _ := s.Status()
	if remaining := time.Until(expires); remaining > s.cfg.HardTimeout {
		t.Fatalf("expires_at %v exceeds hard timeout", expires)
	}
	time.Sleep(80 * time.Millisecond)
	if s.IsUnlocked() {
		t.Fatal("hard timeout did not cap the per-unlock deadline")
	}
}

func TestUnlockResetsDeadline(t *testing.T) {
	s := New(Config{IdleTimeout: 20 * time.Millisecond, HardTimeout: time.Hour})
	dek, kek := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	s.UnlockWithDuration(dek, kek, time.Hour)
	s.Unlock(dek, kek)
	time.Sleep(60 * time.Millisecond)
	if s.IsUnlocked() {
		t.Fatal("plain Unlock did not restore idle expiry")
	}
	s.UnlockWithDuration(dek, kek, time.Hour)
	s.Lock()
	if !s.unlockUntil.IsZero() {
		t.Fatal("Lock did not clear the unlock deadline")
	}
}
