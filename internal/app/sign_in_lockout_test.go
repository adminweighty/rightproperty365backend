package app

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"rightproperty365.com/backend/internal/modules/identity"
)

// Too many wrong passwords for one address close its password step for a
// while, from any connection, registered or not (API 0.71.0).
func TestSignInLockout(t *testing.T) {
	e := newCodeEnv(t, nil)
	for _, tc := range []struct{ path, email string }{
		{customerLogin, identity.SeedConsumerEmail},
		{customerLogin, "nobody.here@example.test"},
		{adminLogin, identity.SeedAdminEmail},
	} {
		for i := 0; i < identity.LockoutMaxFailures; i++ {
			// Each attempt from another connection: the per-address limit is not what stops it.
			rec := e.post(tc.path, obj{"email": tc.email, "password": "not-the-password"}, withIP("198.51.100."+strconv.Itoa(i+1)))
			wantError(t, rec, http.StatusUnauthorized, identity.CodeInvalidCredentials)
		}
		rec := e.post(tc.path, obj{"email": tc.email, "password": seedPassword}, withIP("198.51.100.200"))
		wantError(t, rec, http.StatusTooManyRequests, identity.CodeSignInLocked)
		if rec.Header().Get("Retry-After") == "" {
			t.Fatalf("%s %s: a locked sign-in must say when to try again", tc.path, tc.email)
		}
	}

	// Another address is not affected, and the admin count is apart from the customer one.
	e.passwordStep(customerLogin, identity.SeedAgentEmail, nil, withIP("198.51.100.201"))

	// The lock ends by itself.
	e.now = e.now.Add(identity.LockoutDuration + time.Minute)
	e.passwordStep(customerLogin, identity.SeedConsumerEmail, nil, withIP("198.51.100.202"))
	e.passwordStep(adminLogin, identity.SeedAdminEmail, nil, withIP("198.51.100.203"))
}

// A correct password before the limit clears the count.
func TestSignInLockoutClearsOnSuccess(t *testing.T) {
	e := newCodeEnv(t, nil)
	for round := 0; round < 2; round++ {
		for i := 0; i < identity.LockoutMaxFailures-1; i++ {
			rec := e.post(customerLogin, obj{"email": identity.SeedConsumerEmail, "password": "not-the-password"}, withIP("198.51.100."+strconv.Itoa(round*20+i+1)))
			wantError(t, rec, http.StatusUnauthorized, identity.CodeInvalidCredentials)
		}
		e.passwordStep(customerLogin, identity.SeedConsumerEmail, nil, withIP("198.51.100.250"))
	}
}
