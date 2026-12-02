package app

import (
	"net/http"
	"testing"

	"rightproperty365.com/backend/internal/devseed"
	"rightproperty365.com/backend/internal/platform/auth"
	"rightproperty365.com/backend/internal/platform/httpx"
)

// An administrator with an authenticator signs in to the mobile app (API
// 0.64.0): the password and the emailed code give no session, and the
// authenticator step answers the token in the body, never a cookie.
func TestAdminAppSessionWithAuthenticator(t *testing.T) {
	e := newEnv(t)
	email := devseed.PlatformAdminEmail
	admin := browser(e.adminLogin(email, seedPassword, nextIP()))
	secret, _ := e.enrol(t, admin, email)
	e.nextStep()

	ip := nextIP()
	rec := e.post("/v1/admin/auth/login", obj{"email": email, "password": seedPassword, "token_delivery": "bearer"}, ip)
	wantStatus(t, rec, http.StatusOK)
	challenge := decode[mfaChallengeBody](t, rec)
	if challenge.Status != "MFA_REQUIRED" || challenge.ChallengeID == "" || sessionCookie(rec) != nil || decode[authBody](t, rec).AccessToken != "" {
		t.Fatalf("no session before the second factor: %s", rec.Body)
	}

	rec = e.post("/v1/admin/auth/login/mfa", obj{"challenge_id": challenge.ChallengeID, "code": e.code(secret)}, ip)
	wantStatus(t, rec, http.StatusOK)
	sess := decode[adminSessionBody](t, rec)
	token := decode[authBody](t, rec).AccessToken
	if token == "" || sessionCookie(rec) != nil || sess.Session.Scope != "admin" || sess.Session.MFAEnrolmentRequired || sess.User.Email != email {
		t.Fatalf("the app's session is a token in the body: %s", rec.Body)
	}
	wantStatus(t, e.get("/v1/admin/me", withBearer(token)), http.StatusOK)
	// The app's token is not a website session.
	wantError(t, e.get("/v1/admin/me", withCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})), http.StatusUnauthorized, httpx.CodeUnauthenticated)
	// The authenticator status reads the same in the app.
	if st := decode[mfaStatusBody](t, e.get("/v1/admin/auth/mfa", withBearer(token))); !st.Enrolled {
		t.Fatalf("status in the app: %+v", st)
	}
}
