package identity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
)

// Sign-in lockout (API 0.71.0): too many wrong passwords for one email
// address close the password step for that address for a while, whatever
// connection the attempts come from. The per-address rate limit only slows
// one connection; this stops a password being guessed from many.
//
// It is counted per email address typed, registered or not, so the answer
// says nothing about which addresses have an account. A lock ends by itself;
// a correct password before the limit clears the count.
const (
	// LockoutMaxFailures wrong passwords inside LockoutWindow lock the address.
	LockoutMaxFailures = 10
	LockoutWindow      = 15 * time.Minute
	// LockoutDuration is how long the address stays locked.
	LockoutDuration = 15 * time.Minute

	CodeSignInLocked = "SIGN_IN_LOCKED"
)

// SignInLockedError is returned by the password step while an address is locked.
type SignInLockedError struct{ After time.Duration }

func (e *SignInLockedError) Error() string {
	return fmt.Sprintf("sign-in locked for %s", e.After.Round(time.Second))
}

// Message is the sentence shown to the person.
func (e *SignInLockedError) Message() string {
	minutes := int(math.Ceil(e.After.Minutes()))
	if minutes <= 1 {
		return "Too many wrong passwords for this email address. Try again in a minute, or reset your password."
	}
	return fmt.Sprintf("Too many wrong passwords for this email address. Try again in %d minutes, or reset your password.", minutes)
}

// LockoutStore counts wrong passwords per key (the hash of scope and email).
// A store that does not implement it gives no lockout.
type LockoutStore interface {
	// SignInLockedUntil is when the key's lock ends; the zero time when it is not locked.
	SignInLockedUntil(ctx context.Context, key []byte, now time.Time) (time.Time, error)
	// RecordSignInFailure counts one wrong password and returns when the lock
	// it caused ends; the zero time while the key is under the limit. A count
	// older than window starts again from one.
	RecordSignInFailure(ctx context.Context, key []byte, now time.Time, window time.Duration, max int, lockFor time.Duration) (time.Time, error)
	// ClearSignInFailures forgets the key's count (a correct password).
	ClearSignInFailures(ctx context.Context, key []byte, now time.Time) error
}

func lockoutKey(scope, email string) []byte { return hashToken("sign-in:" + scope + ":" + email) }

// signInLocked refuses the password step while the address is locked.
func (s *Service) signInLocked(ctx context.Context, scope, email string) error {
	ls, ok := s.store.(LockoutStore)
	if !ok {
		return nil
	}
	now := s.now()
	until, err := ls.SignInLockedUntil(ctx, lockoutKey(scope, email), now)
	if err != nil {
		return fmt.Errorf("read sign-in lock: %w", err)
	}
	if until.After(now) {
		return &SignInLockedError{After: until.Sub(now)}
	}
	return nil
}

// signInFailed counts a wrong password. A storage failure is logged and
// never changes the answer the caller is about to give.
func (s *Service) signInFailed(ctx context.Context, scope, email string) {
	ls, ok := s.store.(LockoutStore)
	if !ok {
		return
	}
	now := s.now()
	until, err := ls.RecordSignInFailure(ctx, lockoutKey(scope, email), now, LockoutWindow, LockoutMaxFailures, LockoutDuration)
	if err != nil {
		s.logger.ErrorContext(ctx, "count sign-in failure", slog.String("error", err.Error()))
		return
	}
	if until.After(now) {
		s.audit(ctx, slog.LevelWarn, "sign_in_locked", "locked",
			slog.String("scope", scope), slog.String("email_sha256", emailFingerprint(email)), slog.Time("until", until))
	}
}

// signInSucceeded forgets the count.
func (s *Service) signInSucceeded(ctx context.Context, scope, email string) {
	ls, ok := s.store.(LockoutStore)
	if !ok {
		return
	}
	if err := ls.ClearSignInFailures(ctx, lockoutKey(scope, email), s.now()); err != nil {
		s.logger.ErrorContext(ctx, "clear sign-in failures", slog.String("error", err.Error()))
	}
}

// Memory.

type memoryLockout struct {
	failures int
	started  time.Time
	until    time.Time
}

func (m *MemoryStore) SignInLockedUntil(_ context.Context, key []byte, now time.Time) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, ok := m.lockouts[string(key)]; ok && l.until.After(now) {
		return l.until, nil
	}
	return time.Time{}, nil
}

func (m *MemoryStore) RecordSignInFailure(_ context.Context, key []byte, now time.Time, window time.Duration, max int, lockFor time.Duration) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lockouts == nil {
		m.lockouts = map[string]*memoryLockout{}
	}
	l, ok := m.lockouts[string(key)]
	if !ok || now.Sub(l.started) > window {
		l = &memoryLockout{started: now}
		m.lockouts[string(key)] = l
	}
	l.failures++
	if l.failures >= max {
		l.until = now.Add(lockFor)
		l.failures, l.started = 0, now
		return l.until, nil
	}
	return time.Time{}, nil
}

func (m *MemoryStore) ClearSignInFailures(_ context.Context, key []byte, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// A lock that is running stays: only the count is forgotten.
	if l, ok := m.lockouts[string(key)]; ok && l.until.After(now) {
		return nil
	}
	delete(m.lockouts, string(key))
	return nil
}

// Postgres.

func (s *PostgresStore) SignInLockedUntil(ctx context.Context, key []byte, now time.Time) (time.Time, error) {
	var until *time.Time
	err := s.pool.QueryRow(ctx, `SELECT locked_until FROM sign_in_failures WHERE key = $1 AND locked_until > $2`, key, now).Scan(&until)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && until == nil) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return *until, nil
}

func (s *PostgresStore) RecordSignInFailure(ctx context.Context, key []byte, now time.Time, window time.Duration, max int, lockFor time.Duration) (time.Time, error) {
	var until *time.Time
	// One statement, so two wrong passwords at once are both counted. Reaching
	// the limit locks the key and starts the count again.
	err := s.pool.QueryRow(ctx, `
		INSERT INTO sign_in_failures AS f (key, failures, window_started_at, locked_until, updated_at)
		VALUES ($1, 1, $2::timestamptz, CASE WHEN $4::int <= 1 THEN $2::timestamptz + make_interval(secs => $5::float8) END, $2::timestamptz)
		ON CONFLICT (key) DO UPDATE SET
			failures = CASE
				WHEN f.window_started_at < $2::timestamptz - make_interval(secs => $3::float8) THEN 1
				WHEN f.failures + 1 >= $4::int THEN 0
				ELSE f.failures + 1 END,
			window_started_at = CASE
				WHEN f.window_started_at < $2::timestamptz - make_interval(secs => $3::float8) OR f.failures + 1 >= $4::int THEN $2::timestamptz
				ELSE f.window_started_at END,
			locked_until = CASE
				WHEN f.window_started_at >= $2::timestamptz - make_interval(secs => $3::float8) AND f.failures + 1 >= $4::int THEN $2::timestamptz + make_interval(secs => $5::float8)
				ELSE f.locked_until END,
			updated_at = $2::timestamptz
		RETURNING locked_until`,
		key, now, window.Seconds(), max, lockFor.Seconds()).Scan(&until)
	if err != nil {
		return time.Time{}, err
	}
	// Old rows are of no use to anyone.
	_, _ = s.pool.Exec(ctx, `DELETE FROM sign_in_failures WHERE updated_at < $1`, now.Add(-24*time.Hour))
	if until == nil || !until.After(now) {
		return time.Time{}, nil
	}
	return *until, nil
}

func (s *PostgresStore) ClearSignInFailures(ctx context.Context, key []byte, now time.Time) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM sign_in_failures WHERE key = $1 AND (locked_until IS NULL OR locked_until <= $2)`, key, now)
	return err
}
