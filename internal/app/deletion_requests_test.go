package app

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"rightproperty365.com/backend/internal/devseed"
	"rightproperty365.com/backend/internal/modules/accounts"
	"rightproperty365.com/backend/internal/modules/identity"
)

// The deletion request emails are recorded as "<kind> <address> <reference>".
func (m *captureMailer) SendDeletionRequestReceived(_ context.Context, to, _, reference string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deletions = append(m.deletions, "received "+to+" "+reference)
	return nil
}

func (m *captureMailer) SendDeletionRequestRejected(_ context.Context, to, _, reference, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deletions = append(m.deletions, "rejected "+to+" "+reference+" "+reason)
	return nil
}

func (m *captureMailer) deletionMails(prefix string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, line := range m.deletions {
		if strings.HasPrefix(line, prefix) {
			out = append(out, line)
		}
	}
	return out
}

type deletionStatus struct {
	Request struct {
		ID              string   `json:"id"`
		Reference       string   `json:"reference"`
		Status          string   `json:"status"`
		Channel         string   `json:"channel"`
		ClosedAt        *string  `json:"closed_at"`
		RejectionReason *string  `json:"rejection_reason"`
		Retained        []string `json:"retained"`
		UserEmail       string   `json:"user_email"`
		Note            string   `json:"note"`
	} `json:"request"`
}

// Self-service deletion stays immediate and leaves a completed request the
// person can look up with the reference alone (API 0.73.0, FR-004).
func TestSelfServiceDeletionLeavesARequest(t *testing.T) {
	e := newEnv(t)
	rec := e.del("/v1/me", obj{"password": seedPassword}, browser(e.loginCookie(devseed.SellerEmail, seedPassword)))
	wantStatus(t, rec, http.StatusOK)
	done := decode[struct {
		Status          string `json:"status"`
		DeletionRequest *struct {
			Reference string `json:"reference"`
			Status    string `json:"status"`
		} `json:"deletion_request"`
	}](t, rec)
	if done.Status != "DELETED" || done.DeletionRequest == nil || done.DeletionRequest.Status != accounts.DeletionCompleted ||
		!strings.HasPrefix(done.DeletionRequest.Reference, "DEL-") {
		t.Fatalf("deleted: %+v", done)
	}

	// No session: the reference is the key. It is not case sensitive.
	rec = e.get("/v1/account-deletion-requests/" + strings.ToLower(done.DeletionRequest.Reference))
	wantStatus(t, rec, http.StatusOK)
	got := decode[deletionStatus](t, rec).Request
	if got.Status != accounts.DeletionCompleted || got.Channel != accounts.DeletionChannelSelfService || got.ClosedAt == nil || len(got.Retained) == 0 {
		t.Fatalf("status: %+v", got)
	}
	if strings.Contains(rec.Body.String(), devseed.SellerEmail) || strings.Contains(rec.Body.String(), "user_") {
		t.Fatalf("the public status must not name the person: %s", rec.Body)
	}
	wantError(t, e.get("/v1/account-deletion-requests/DEL-0000-0000-0000-0000"), http.StatusNotFound, accounts.CodeDeletionRequestNotFound)
	wantError(t, e.get("/v1/account-deletion-requests/nonsense"), http.StatusNotFound, accounts.CodeDeletionRequestNotFound)
	wantStatus(t, e.get("/v1/account-deletion/retained"), http.StatusOK)
}

// A person who asks instead is taken through requested > verifying >
// processing > completed by account administration.
func TestDeletionRequestWorkedByAdministrators(t *testing.T) {
	e := newEnv(t)
	tenant := browser(e.loginCookie(devseed.TenantEmail, seedPassword))
	admin := e.asAdmin(devseed.PlatformAdminEmail)
	support := e.asAdmin(devseed.SupportEmail)

	rec := e.get("/v1/me/deletion-request", tenant)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"request":null`) || !strings.Contains(rec.Body.String(), `"retained":[`) {
		t.Fatalf("before: %s", rec.Body)
	}
	wantError(t, e.post("/v1/me/deletion-request", obj{}), http.StatusUnauthorized, "UNAUTHENTICATED")
	wantError(t, e.post("/v1/me/deletion-request", obj{}, admin), http.StatusForbidden, accounts.CodeAdminSelfDelete)

	rec = e.post("/v1/me/deletion-request", obj{"note": "I no longer rent."}, tenant)
	wantStatus(t, rec, http.StatusCreated)
	mine := decode[deletionStatus](t, rec).Request
	if mine.Status != accounts.DeletionRequested || mine.Channel != accounts.DeletionChannelRequest {
		t.Fatalf("requested: %+v", mine)
	}
	if got := e.mail.deletionMails("received " + devseed.TenantEmail + " " + mine.Reference); len(got) != 1 {
		t.Fatalf("the person must be emailed the reference: %v", got)
	}
	wantError(t, e.post("/v1/me/deletion-request", obj{}, tenant), http.StatusConflict, accounts.CodeDeletionRequestOpen)

	// The queue: read by SUPPORT, worked by those who manage accounts.
	rec = e.get("/v1/admin/deletion-requests", support)
	wantStatus(t, rec, http.StatusOK)
	queue := decode[struct {
		Items []struct {
			ID        string `json:"id"`
			Reference string `json:"reference"`
			UserEmail string `json:"user_email"`
			Note      string `json:"note"`
		} `json:"items"`
		Total int `json:"total"`
	}](t, rec)
	if queue.Total != 1 || queue.Items[0].Reference != mine.Reference || queue.Items[0].UserEmail != devseed.TenantEmail || queue.Items[0].Note != "I no longer rent." {
		t.Fatalf("queue: %+v", queue)
	}
	base := "/v1/admin/deletion-requests/" + queue.Items[0].ID
	wantError(t, e.get("/v1/admin/deletion-requests?status=GONE", support), http.StatusBadRequest, "VALIDATION_FAILED")
	wantError(t, e.post(base+"/verify", nil, support), http.StatusForbidden, "FORBIDDEN")
	wantError(t, e.get("/v1/admin/deletion-requests", tenant), http.StatusForbidden, "FORBIDDEN")
	// Not before the request was verified.
	wantError(t, e.post(base+"/approve", nil, admin), http.StatusConflict, accounts.CodeDeletionRequestState)

	rec = e.post(base+"/verify", nil, admin)
	wantStatus(t, rec, http.StatusOK)
	if got := decode[deletionStatus](t, rec).Request; got.Status != accounts.DeletionVerifying {
		t.Fatalf("verifying: %+v", got)
	}
	wantError(t, e.post(base+"/verify", nil, admin), http.StatusConflict, accounts.CodeDeletionRequestState)

	rec = e.post(base+"/approve", nil, admin)
	wantStatus(t, rec, http.StatusOK)
	if got := decode[deletionStatus](t, rec).Request; got.Status != accounts.DeletionCompleted || got.ClosedAt == nil {
		t.Fatalf("completed: %+v", got)
	}
	wantError(t, e.get("/v1/me", tenant), http.StatusUnauthorized, "UNAUTHENTICATED")
	wantError(t, e.post("/v1/auth/login", obj{"email": devseed.TenantEmail, "password": seedPassword}), http.StatusUnauthorized, identity.CodeInvalidCredentials)
	rec = e.get("/v1/account-deletion-requests/" + mine.Reference)
	wantStatus(t, rec, http.StatusOK)
	if got := decode[deletionStatus](t, rec).Request; got.Status != accounts.DeletionCompleted {
		t.Fatalf("lookup: %+v", got)
	}
	wantError(t, e.post(base+"/reject", obj{"reason": "Too late"}, admin), http.StatusConflict, accounts.CodeDeletionRequestState)
	rec = e.get("/v1/admin/deletion-requests?status=COMPLETED", support)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), mine.Reference) {
		t.Fatalf("completed filter: %s", rec.Body)
	}
}

// A request can be withdrawn by the person or rejected with a reason; a
// deletion the rules refuse leaves the request in processing.
func TestDeletionRequestWithdrawnRejectedAndRefused(t *testing.T) {
	e := newEnv(t)
	admin := e.asAdmin(devseed.PlatformAdminEmail)
	consumer := browser(e.loginCookie(identity.SeedConsumerEmail, seedPassword))

	wantError(t, e.deleteReq("/v1/me/deletion-request", consumer), http.StatusNotFound, accounts.CodeDeletionRequestNotFound)
	wantStatus(t, e.post("/v1/me/deletion-request", obj{}, consumer), http.StatusCreated)
	rec := e.deleteReq("/v1/me/deletion-request", consumer)
	wantStatus(t, rec, http.StatusOK)
	if got := decode[deletionStatus](t, rec).Request; got.Status != accounts.DeletionWithdrawn {
		t.Fatalf("withdrawn: %+v", got)
	}
	wantError(t, e.deleteReq("/v1/me/deletion-request", consumer), http.StatusConflict, accounts.CodeDeletionRequestState)

	// Asked again, then rejected.
	rec = e.post("/v1/me/deletion-request", obj{}, consumer)
	wantStatus(t, rec, http.StatusCreated)
	second := decode[deletionStatus](t, rec).Request
	id := func(reference string) string {
		t.Helper()
		items := decode[struct {
			Items []struct {
				ID        string `json:"id"`
				Reference string `json:"reference"`
			} `json:"items"`
		}](t, e.get("/v1/admin/deletion-requests", admin)).Items
		for _, item := range items {
			if item.Reference == reference {
				return item.ID
			}
		}
		t.Fatalf("%s is not in the queue", reference)
		return ""
	}
	base := "/v1/admin/deletion-requests/" + id(second.Reference)
	wantError(t, e.post(base+"/reject", obj{"reason": ""}, admin), http.StatusBadRequest, "VALIDATION_FAILED")
	rec = e.post(base+"/reject", obj{"reason": "We could not confirm the request was yours."}, admin)
	wantStatus(t, rec, http.StatusOK)
	rec = e.get("/v1/account-deletion-requests/" + second.Reference)
	wantStatus(t, rec, http.StatusOK)
	got := decode[deletionStatus](t, rec).Request
	if got.Status != accounts.DeletionRejected || got.RejectionReason == nil || *got.RejectionReason != "We could not confirm the request was yours." {
		t.Fatalf("rejected: %+v", got)
	}
	if mails := e.mail.deletionMails("rejected " + identity.SeedConsumerEmail); len(mails) != 1 {
		t.Fatalf("the person must be emailed the reason: %v", mails)
	}
	// The account is untouched.
	wantStatus(t, e.get("/v1/me", consumer), http.StatusOK)

	// The only owner of an agency with members: the deletion is refused and
	// the request waits in processing until that is settled.
	owner := browser(e.loginCookie(devseed.EstatesOwnerEmail, seedPassword))
	rec = e.post("/v1/me/deletion-request", obj{}, owner)
	wantStatus(t, rec, http.StatusCreated)
	base = "/v1/admin/deletion-requests/" + id(decode[deletionStatus](t, rec).Request.Reference)
	wantStatus(t, e.post(base+"/verify", nil, admin), http.StatusOK)
	wantError(t, e.post(base+"/approve", nil, admin), http.StatusConflict, accounts.CodeSoleOwner)
	rec = e.get("/v1/admin/deletion-requests?status=PROCESSING", admin)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), devseed.EstatesOwnerEmail) {
		t.Fatalf("the refused request must wait in processing: %s", rec.Body)
	}
	wantStatus(t, e.get("/v1/me", owner), http.StatusOK)
}
