package app

import (
	"net/http"
	"strings"
	"testing"

	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/platform/totp"
)

// Two-step sign-in with an authenticator app for every account, opt-in
// (API 0.79.0, FR-001): the administrators' implementation under /v1/me/mfa
// and POST /v1/auth/login/mfa.
func TestAccountMFA(t *testing.T) {
	e := newEnv(t)
	email := identity.SeedConsumerEmail
	me := withBearer(e.loginBearer(email, seedPassword))
	const base = "/v1/me/mfa"

	wantError(t, e.get(base), http.StatusUnauthorized, "UNAUTHENTICATED")
	st := decode[mfaStatusBody](t, e.get(base, me))
	if st.Enrolled || st.Required || st.PendingSetup {
		t.Fatalf("before: %+v", st)
	}
	wantError(t, e.do(http.MethodDelete, base+"/totp", obj{"code": "123456"}, me), http.StatusConflict, identity.CodeMFANotEnrolled)

	// Set up and confirm.
	rec := e.post(base+"/totp/setup", nil, me)
	wantStatus(t, rec, http.StatusOK)
	setup := decode[totpSetupBody](t, rec)
	if setup.AccountName != email || setup.Digits != 6 {
		t.Fatalf("setup: %s", rec.Body)
	}
	secret, err := totp.DecodeSecret(setup.SecretBase32)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, e.post(base+"/totp/confirm", obj{"code": "000000"}, me), http.StatusBadRequest, "VALIDATION_FAILED")
	e.nextStep()
	rec = e.post(base+"/totp/confirm", obj{"code": e.code(secret)}, me)
	wantStatus(t, rec, http.StatusOK)
	confirmed := decode[recoveryCodesBody](t, rec)
	if len(confirmed.RecoveryCodes) != 10 || !confirmed.MFA.Enrolled || confirmed.MFA.Required {
		t.Fatalf("confirm: %s", rec.Body)
	}
	// The session that set it up keeps working.
	wantStatus(t, e.get("/v1/me", me), http.StatusOK)

	// Signing in now ends at the authenticator: no session after the emailed code.
	challenge := func() string {
		t.Helper()
		rec := e.post("/v1/auth/login", obj{"email": email, "password": seedPassword, "token_delivery": "bearer"}, nextIP())
		wantStatus(t, rec, http.StatusOK)
		c := decode[mfaChallengeBody](t, rec)
		if c.Status != "MFA_REQUIRED" || c.ChallengeID == "" || strings.Join(c.Methods, ",") != "totp,recovery_code" ||
			strings.Contains(rec.Body.String(), "access_token") {
			t.Fatalf("challenge: %s", rec.Body)
		}
		return c.ChallengeID
	}
	id := challenge()
	wantError(t, e.post("/v1/auth/login/mfa", obj{"challenge_id": id, "code": "000000"}, nextIP()), http.StatusBadRequest, "VALIDATION_FAILED")
	// The administrators' route does not accept a customer challenge.
	e.nextStep()
	wantError(t, e.post("/v1/admin/auth/login/mfa", obj{"challenge_id": id, "code": e.code(secret)}, nextIP()), http.StatusBadRequest, "CODE_EXPIRED")
	e.nextStep()
	rec = e.post("/v1/auth/login/mfa", obj{"challenge_id": id, "code": e.code(secret)}, nextIP())
	wantStatus(t, rec, http.StatusOK)
	token := decode[authBody](t, rec).AccessToken
	if token == "" {
		t.Fatalf("no session: %s", rec.Body)
	}
	fresh := withBearer(token)
	wantStatus(t, e.get("/v1/me", fresh), http.StatusOK)
	// A challenge is single use.
	wantError(t, e.post("/v1/auth/login/mfa", obj{"challenge_id": id, "code": e.code(secret)}, nextIP()), http.StatusBadRequest, "CODE_EXPIRED")

	// A recovery code works once and the owner is told.
	id = challenge()
	rec = e.post("/v1/auth/login/mfa", obj{"challenge_id": id, "recovery_code": confirmed.RecoveryCodes[0]}, nextIP())
	wantStatus(t, rec, http.StatusOK)
	if e.mfaEvents(identity.EventAdminMFARecoveryCodeUsed, identity.SeedConsumerUserID) != 1 {
		t.Fatal("the recovery code notice was not queued")
	}
	if st := decode[mfaStatusBody](t, e.get(base, fresh)); st.RecoveryCodesRemaining != 9 {
		t.Fatalf("after a recovery code: %+v", st)
	}
	id = challenge()
	wantError(t, e.post("/v1/auth/login/mfa", obj{"challenge_id": id, "recovery_code": confirmed.RecoveryCodes[0]}, nextIP()), http.StatusBadRequest, "VALIDATION_FAILED")

	// New recovery codes and removal both need a current code.
	e.nextStep()
	rec = e.post(base+"/recovery-codes/regenerate", obj{"code": e.code(secret)}, fresh)
	wantStatus(t, rec, http.StatusOK)
	if len(decode[recoveryCodesBody](t, rec).RecoveryCodes) != 10 {
		t.Fatalf("regenerate: %s", rec.Body)
	}
	wantError(t, e.do(http.MethodDelete, base+"/totp", obj{"code": "000000"}, fresh), http.StatusBadRequest, "VALIDATION_FAILED")
	e.nextStep()
	wantStatus(t, e.do(http.MethodDelete, base+"/totp", obj{"code": e.code(secret)}, fresh), http.StatusNoContent)
	if st := decode[mfaStatusBody](t, e.get(base, fresh)); st.Enrolled {
		t.Fatalf("after removal: %+v", st)
	}
	// Back to one step after the emailed code.
	if e.loginBearer(email, seedPassword) == "" {
		t.Fatal("sign-in without the authenticator failed after removal")
	}
}
