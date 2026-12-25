package app

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"rightproperty365.com/backend/internal/modules/analytics"
	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/platform/httpx"
)

type analyticsChoiceBody struct {
	Choice    *string `json:"choice"`
	UpdatedAt *string `json:"updated_at"`
}

// API 0.80.0 (FR-003 / FR-036): the person's own analytics choice is stored
// on the account, shown by /v1/me, and a refusal drops their events.
func TestAnalyticsChoice(t *testing.T) {
	e := newEnv(t)
	consumer := e.as(identity.SeedConsumerEmail)
	agent := e.as(identity.SeedAgentEmail)
	tendai, _, _ := analyticsSamples(t, e.now)
	send := func(session string, who ...reqOpt) ingestBody {
		rec := e.sendAnalytics([]obj{analyticsEvent(analytics.TypeDetailView, tendai.ID, e.now, session)}, who...)
		wantStatus(t, rec, http.StatusAccepted)
		return decode[ingestBody](t, rec)
	}

	// Signed out: 401. Never chose: both null.
	wantError(t, e.get("/v1/me/analytics-choice"), http.StatusUnauthorized, httpx.CodeUnauthenticated)
	rec := e.get("/v1/me/analytics-choice", consumer)
	wantStatus(t, rec, http.StatusOK)
	if got := decode[analyticsChoiceBody](t, rec); got.Choice != nil || got.UpdatedAt != nil {
		t.Fatalf("default: %+v", got)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("Cache-Control %q", cc)
	}
	if !strings.Contains(e.get("/v1/me", consumer).Body.String(), `"analytics":{"choice":null,"updated_at":null}`) {
		t.Fatal("/v1/me does not carry the analytics choice")
	}
	if got := send("sessionAAAAAAAAAAAAAAAA1", consumer); got.Accepted != 1 {
		t.Fatalf("before any choice: %+v", got)
	}

	// Refusals of the request.
	for _, body := range []obj{{}, {"choice": "MAYBE"}, {"choice": 1}, {"choice": nil}} {
		rec := e.put("/v1/me/analytics-choice", body, consumer)
		wantError(t, rec, http.StatusBadRequest, httpx.CodeValidationFailed)
		if !strings.Contains(rec.Body.String(), `"choice"`) {
			t.Fatalf("no fields.choice: %s", rec.Body)
		}
	}

	// REFUSED: stored, shown, and their events are dropped; other people's are not.
	rec = e.put("/v1/me/analytics-choice", obj{"choice": "REFUSED"}, consumer)
	wantStatus(t, rec, http.StatusOK)
	first := decode[analyticsChoiceBody](t, rec)
	if first.Choice == nil || *first.Choice != "REFUSED" || first.UpdatedAt == nil {
		t.Fatalf("PUT REFUSED: %+v", first)
	}
	if !strings.Contains(e.get("/v1/me", consumer).Body.String(), `"analytics":{"choice":"REFUSED"`) {
		t.Fatal("/v1/me after the refusal")
	}
	if got := send("sessionAAAAAAAAAAAAAAAA2", consumer); got.Accepted != 0 || got.Rejected != 1 {
		t.Fatalf("after the refusal: %+v", got)
	}
	if got := send("sessionAAAAAAAAAAAAAAAA3", agent); got.Accepted != 1 {
		t.Fatalf("someone else: %+v", got)
	}
	if got := send("sessionAAAAAAAAAAAAAAAA4"); got.Accepted != 1 {
		t.Fatalf("a visitor: %+v", got)
	}
	if got := decode[analyticsChoiceBody](t, e.get("/v1/me/analytics-choice", agent)); got.Choice != nil {
		t.Fatalf("the agent's choice changed: %+v", got)
	}

	// The same choice again keeps its time; ALLOWED counts again.
	e.now = e.now.Add(time.Minute)
	again := decode[analyticsChoiceBody](t, e.put("/v1/me/analytics-choice", obj{"choice": "REFUSED"}, consumer))
	if again.UpdatedAt == nil || *again.UpdatedAt != *first.UpdatedAt {
		t.Fatalf("the same choice moved its time: %v -> %v", *first.UpdatedAt, again.UpdatedAt)
	}
	allowed := decode[analyticsChoiceBody](t, e.put("/v1/me/analytics-choice", obj{"choice": "ALLOWED"}, consumer))
	if allowed.Choice == nil || *allowed.Choice != "ALLOWED" || *allowed.UpdatedAt == *first.UpdatedAt {
		t.Fatalf("PUT ALLOWED: %+v", allowed)
	}
	if got := send("sessionAAAAAAAAAAAAAAAA5", consumer); got.Accepted != 1 {
		t.Fatalf("after allowing: %+v", got)
	}
}
