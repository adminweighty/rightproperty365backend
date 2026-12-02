package identity

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/platform/auth"
)

// The lifetimes of an administrator's session by how it was handed over, and
// the switch that keeps administrator sessions in the website only.
// Both stores: the Postgres one has the tables' own rules (migration 0065 lifted the two that kept
// an administrator's challenge and session cookie-only).
func TestAdminAppSessionRules(t *testing.T) { adminAppSessionRules(t, NewMemoryStore()) }

func TestAdminAppSessionRulesPostgres(t *testing.T) {
	adminAppSessionRules(t, NewPostgresStore(openTestDatabase(t)))
}

// adminStore is a Store that can also make an administrator (both stores can).
type adminStore interface {
	Store
	CreatePlatformAdmin(ctx context.Context, a NewPlatformAdmin) error
}

func adminAppSessionRules(t *testing.T, store adminStore) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	clock := now
	newSvc := func(opts ...Option) *Service {
		t.Helper()
		svc, err := NewService(store, nopMailer{}, slog.New(slog.NewTextHandler(io.Discard, nil)),
			append([]Option{WithHasher(Hasher{MemoryKiB: 64, Time: 1, Threads: 1}), WithClock(func() time.Time { return clock })}, opts...)...)
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	svc := newSvc()

	// The website: 12 hours at most, 30 minutes idle. The app: 12 hours, and idle for as long.
	if abs, idle := svc.sessionTTLs(auth.ScopeAdmin, DeliveryCookie); abs != DefaultAdminSessionTTL || idle != DefaultAdminSessionIdleTTL {
		t.Fatalf("website: %v %v", abs, idle)
	}
	if abs, idle := svc.sessionTTLs(auth.ScopeAdmin, DeliveryBearer); abs != DefaultAdminAppSessionTTL || idle != abs {
		t.Fatalf("app: %v %v", abs, idle)
	}
	if abs, idle := svc.sessionTTLs(auth.ScopeCustomer, DeliveryBearer); abs != SessionAbsoluteTTL || idle != SessionIdleTTL {
		t.Fatalf("a customer's app session is unchanged: %v %v", abs, idle)
	}

	// An administrator with an app session.
	hash, err := svc.hasher.Hash("correct-horse-battery")
	if err != nil {
		t.Fatal(err)
	}
	admin := NewPlatformAdmin{ID: uuid.New(), Name: "App Admin", Email: "app.admin." + uuid.NewString()[:8] + "@example.test", PasswordHash: hash,
		Role: auth.PlatformAdmin, CreatedAt: now}
	if err := store.CreatePlatformAdmin(ctx, admin); err != nil {
		t.Fatal(err)
	}
	user, err := store.UserByID(ctx, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.startSession(ctx, user, DeliveryBearer, auth.ScopeAdmin, now)
	if err != nil || res.Delivery != DeliveryBearer || !res.ExpiresAt.Equal(now.Add(12*time.Hour)) {
		t.Fatalf("app session: %+v %v", res, err)
	}
	p, err := svc.ResolveSession(ctx, res.Token)
	if err != nil || p.SessionDelivery != DeliveryBearer || p.SessionScope != auth.ScopeAdmin {
		t.Fatalf("resolved: %+v %v", p, err)
	}
	// Idle for eleven hours: still signed in. After twelve: not.
	clock = now.Add(11 * time.Hour)
	if _, err := svc.ResolveSession(ctx, res.Token); err != nil {
		t.Fatalf("no idle timeout in the app: %v", err)
	}
	clock = now.Add(12 * time.Hour)
	if _, err := svc.ResolveSession(ctx, res.Token); !errors.Is(err, auth.ErrNoSession) {
		t.Fatalf("the session ends at twelve hours: %v", err)
	}

	// Switched off: no new app sign-in, and the app sessions handed out stop working.
	clock = now
	off := newSvc(WithAdminAppSessions(false, 0))
	if _, err := off.AdminLogin(ctx, admin.Email, "correct-horse-battery", DeliveryBearer, "198.51.100.7"); !errors.Is(err, ErrAdminAppSessionsDisabled) {
		t.Fatalf("app sign-in while switched off: %v", err)
	}
	// The same answer for an address that is nobody's: it reveals nothing.
	if _, err := off.AdminLogin(ctx, "nobody@example.test", "x", DeliveryBearer, "198.51.100.7"); !errors.Is(err, ErrAdminAppSessionsDisabled) {
		t.Fatalf("unknown address while switched off: %v", err)
	}
	if _, err := off.startSession(ctx, user, DeliveryBearer, auth.ScopeAdmin, now); !errors.Is(err, ErrAdminAppSessionsDisabled) {
		t.Fatalf("no app session is started while switched off: %v", err)
	}
	if _, err := off.ResolveSession(ctx, res.Token); !errors.Is(err, auth.ErrNoSession) {
		t.Fatalf("an app session handed out before stops working: %v", err)
	}
	// The website is not affected.
	if _, err := off.AdminLogin(ctx, admin.Email, "correct-horse-battery", "", "198.51.100.7"); err != nil {
		t.Fatalf("the website sign-in still works: %v", err)
	}
	var verr *ValidationError
	if _, err := svc.AdminLogin(ctx, admin.Email, "correct-horse-battery", "header", "198.51.100.7"); !errors.As(err, &verr) || verr.Fields["token_delivery"] == "" {
		t.Fatalf("an unknown delivery: %v", err)
	}
}
