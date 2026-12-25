package accounts

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"rightproperty365.com/backend/internal/platform/auth"
	"rightproperty365.com/backend/internal/platform/httpx"
)

// Account deletion as a tracked request (API 0.73.0, FR-004 / BR-017).
//
// Deleting an account stays self-service (DELETE /v1/me, with the password)
// and immediate; it now leaves a COMPLETED request with a reference. Someone
// who cannot do that (no password on the account, or the only owner of an
// organisation with other members) asks instead, and account administration
// works the request. Either way the person can look the status up with the
// reference alone, after the account is gone too, and reads there what is
// kept by law.

// Statuses of a deletion request.
const (
	DeletionRequested  = "REQUESTED"
	DeletionVerifying  = "VERIFYING"
	DeletionProcessing = "PROCESSING"
	DeletionCompleted  = "COMPLETED"
	DeletionRejected   = "REJECTED"
	DeletionWithdrawn  = "WITHDRAWN"
)

// Channels of a deletion request.
const (
	DeletionChannelSelfService = "SELF_SERVICE"
	DeletionChannelRequest     = "REQUEST"
)

// Error codes.
const (
	CodeDeletionRequestNotFound = "DELETION_REQUEST_NOT_FOUND"
	CodeDeletionRequestOpen     = "DELETION_REQUEST_OPEN"
	CodeDeletionRequestState    = "DELETION_REQUEST_STATE_CONFLICT"
)

var (
	ErrDeletionRequestNotFound = errors.New("accounts: no such deletion request")
	ErrDeletionRequestOpen     = errors.New("accounts: the account already has an open deletion request")
	ErrDeletionRequestState    = errors.New("accounts: the deletion request's status does not allow this")
)

// DeletionStatuses lists every status, in the order of the process.
func DeletionStatuses() []string {
	return []string{DeletionRequested, DeletionVerifying, DeletionProcessing, DeletionCompleted, DeletionRejected, DeletionWithdrawn}
}

func deletionOpen(status string) bool {
	return status == DeletionRequested || status == DeletionVerifying || status == DeletionProcessing
}

// RetainedAfterDeletion is the statement of what stays after an account is
// deleted, shown with every request. It describes what the system does; the
// legal wording is the Privacy Policy's.
func RetainedAfterDeletion() []string {
	return []string{
		"Invoices, receipts and payment records, for as long as tax and accounting law requires.",
		"Leases and agreements you signed, because the other parties hold them too. Your name stays on the signed document.",
		"Messages, requests and applications you already sent to other people. They keep their copy, without a link to an account.",
		"The record of this deletion and of administrators' actions on the account, for security and audit.",
		"Listings of an organisation you belonged to stay with the organisation.",
	}
}

// DeletionRequest is one request to delete an account.
type DeletionRequest struct {
	ID              uuid.UUID
	Reference       string
	UserID          uuid.UUID
	Channel         string
	Status          string
	Note            string
	RejectionReason string
	HandledBy       *uuid.UUID
	RequestedAt     time.Time
	VerifyingAt     *time.Time
	ProcessingAt    *time.Time
	ClosedAt        *time.Time
	UpdatedAt       time.Time
	// UserName and UserEmail are filled for administrators only.
	UserName  string
	UserEmail string
}

// DeletionMove is one change of status.
type DeletionMove struct {
	ID        uuid.UUID
	From      []string
	To        string
	At        time.Time
	HandledBy *uuid.UUID
	Reason    string
}

// DeletionRequestStore persists deletion requests.
type DeletionRequestStore interface {
	// CreateDeletionRequest adds one; ErrDeletionRequestOpen when the
	// account already has an open one.
	CreateDeletionRequest(ctx context.Context, r DeletionRequest) error
	DeletionRequest(ctx context.Context, id uuid.UUID) (DeletionRequest, error)
	DeletionRequestByReference(ctx context.Context, reference string) (DeletionRequest, error)
	// LatestDeletionRequest is the account's newest request.
	LatestDeletionRequest(ctx context.Context, userID uuid.UUID) (DeletionRequest, error)
	// ListDeletionRequests: open ones oldest first when status is "",
	// otherwise that status, newest first.
	ListDeletionRequests(ctx context.Context, status string, limit, offset int) ([]DeletionRequest, int, error)
	// MoveDeletionRequest changes the status; ErrDeletionRequestState when
	// it is not one of From.
	MoveDeletionRequest(ctx context.Context, m DeletionMove) (DeletionRequest, error)
}

// DeletionRequestMailer is the optional part of Mailer for requests.
type DeletionRequestMailer interface {
	SendDeletionRequestReceived(ctx context.Context, to, name, reference string) error
	SendDeletionRequestRejected(ctx context.Context, to, name, reference, reason string) error
}

const referenceAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// newDeletionReference is "DEL-" and 16 random characters (80 bits): the
// reference alone opens the status, so it must not be guessable.
func newDeletionReference() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		panic(err)
	}
	out := make([]byte, 16)
	for i, b := range raw {
		out[i] = referenceAlphabet[int(b)%len(referenceAlphabet)]
	}
	return "DEL-" + string(out[:4]) + "-" + string(out[4:8]) + "-" + string(out[8:12]) + "-" + string(out[12:])
}

func normaliseDeletionReference(raw string) (string, bool) {
	ref := strings.ToUpper(strings.TrimSpace(raw))
	if len(ref) != 23 || !strings.HasPrefix(ref, "DEL-") {
		return "", false
	}
	for i, c := range ref[4:] {
		if (i+1)%5 == 0 {
			if c != '-' {
				return "", false
			}
			continue
		}
		if !strings.ContainsRune(referenceAlphabet, c) {
			return "", false
		}
	}
	return ref, true
}

func (s *Service) deletionRequests() (DeletionRequestStore, error) {
	if s.d.DeletionRequests == nil {
		return nil, errors.New("accounts: no deletion request store")
	}
	return s.d.DeletionRequests, nil
}

// recordSelfDeletion leaves the COMPLETED request of a self-service
// deletion. The account is already gone, so a failure is logged, not returned.
func (s *Service) recordSelfDeletion(ctx context.Context, userID uuid.UUID, at time.Time) *DeletionRequest {
	if s.d.DeletionRequests == nil {
		return nil
	}
	// A request the person had open is closed by their own deletion.
	if open, err := s.d.DeletionRequests.LatestDeletionRequest(ctx, userID); err == nil && deletionOpen(open.Status) {
		if done, err := s.d.DeletionRequests.MoveDeletionRequest(ctx, DeletionMove{ID: open.ID, From: []string{open.Status}, To: DeletionCompleted, At: at}); err == nil {
			return &done
		}
	}
	r := DeletionRequest{ID: uuid.New(), Reference: newDeletionReference(), UserID: userID, Channel: DeletionChannelSelfService,
		Status: DeletionCompleted, RequestedAt: at, VerifyingAt: &at, ProcessingAt: &at, ClosedAt: &at, UpdatedAt: at}
	if err := s.d.DeletionRequests.CreateDeletionRequest(ctx, r); err != nil {
		s.d.Logger.ErrorContext(ctx, "deletion request record failed", slog.String("user_id", userID.String()), slog.String("error", err.Error()))
		return nil
	}
	return &r
}

// RequestDeletion opens a deletion request for the signed-in person.
func (s *Service) RequestDeletion(ctx context.Context, p *auth.Principal, rawNote string) (DeletionRequest, error) {
	store, err := s.deletionRequests()
	if err != nil {
		return DeletionRequest{}, err
	}
	note, err := reasonOf("note", rawNote, false)
	if err != nil {
		return DeletionRequest{}, err
	}
	a, err := s.d.Store.Account(ctx, p.UserID)
	if err != nil {
		return DeletionRequest{}, err
	}
	if a.Administrator() {
		return DeletionRequest{}, ErrAdminSelfDelete
	}
	if a.Status != StatusActive {
		return DeletionRequest{}, ErrState
	}
	now := s.now()
	r := DeletionRequest{ID: uuid.New(), Reference: newDeletionReference(), UserID: a.ID, Channel: DeletionChannelRequest,
		Status: DeletionRequested, Note: note, RequestedAt: now, UpdatedAt: now}
	if err := store.CreateDeletionRequest(ctx, r); err != nil {
		return DeletionRequest{}, err
	}
	s.d.Logger.InfoContext(ctx, "audit", slog.Bool("audit", true), slog.String("event", "account.deletion_requested"),
		slog.String("user_id", a.ID.String()), slog.String("request_id", r.ID.String()))
	if m, ok := s.d.Mailer.(DeletionRequestMailer); ok && a.Email != "" {
		if err := m.SendDeletionRequestReceived(ctx, a.Email, a.Name, r.Reference); err != nil {
			s.d.Logger.ErrorContext(ctx, "deletion request email failed", slog.String("request_id", r.ID.String()), slog.String("error", err.Error()))
		}
	}
	return r, nil
}

// OwnDeletionRequest is the signed-in person's newest request (nil: none).
func (s *Service) OwnDeletionRequest(ctx context.Context, p *auth.Principal) (*DeletionRequest, error) {
	store, err := s.deletionRequests()
	if err != nil {
		return nil, err
	}
	r, err := store.LatestDeletionRequest(ctx, p.UserID)
	if errors.Is(err, ErrDeletionRequestNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// WithdrawDeletionRequest closes the signed-in person's open request.
func (s *Service) WithdrawDeletionRequest(ctx context.Context, p *auth.Principal) (DeletionRequest, error) {
	store, err := s.deletionRequests()
	if err != nil {
		return DeletionRequest{}, err
	}
	r, err := store.LatestDeletionRequest(ctx, p.UserID)
	if err != nil {
		return DeletionRequest{}, err
	}
	if !deletionOpen(r.Status) {
		return DeletionRequest{}, ErrDeletionRequestState
	}
	return store.MoveDeletionRequest(ctx, DeletionMove{ID: r.ID, From: []string{DeletionRequested, DeletionVerifying, DeletionProcessing},
		To: DeletionWithdrawn, At: s.now()})
}

// DeletionStatus is the public lookup by reference.
func (s *Service) DeletionStatus(ctx context.Context, rawReference string) (DeletionRequest, error) {
	store, err := s.deletionRequests()
	if err != nil {
		return DeletionRequest{}, err
	}
	ref, ok := normaliseDeletionReference(rawReference)
	if !ok {
		return DeletionRequest{}, ErrDeletionRequestNotFound
	}
	return store.DeletionRequestByReference(ctx, ref)
}

func (s *Service) withPerson(ctx context.Context, r DeletionRequest) DeletionRequest {
	if a, err := s.d.Store.Account(ctx, r.UserID); err == nil {
		r.UserName, r.UserEmail = a.Name, a.Email
	}
	return r
}

// ListDeletionRequests is the administrators' queue.
func (s *Service) ListDeletionRequests(ctx context.Context, status string, page, size int) ([]DeletionRequest, int, error) {
	store, err := s.deletionRequests()
	if err != nil {
		return nil, 0, err
	}
	if status != "" && !slices.Contains(DeletionStatuses(), status) {
		return nil, 0, &ValidationError{Fields: map[string]string{"status": "is not a status of a deletion request"}}
	}
	items, total, err := store.ListDeletionRequests(ctx, status, size, (page-1)*size)
	if err != nil {
		return nil, 0, err
	}
	for i := range items {
		items[i] = s.withPerson(ctx, items[i])
	}
	return items, total, nil
}

// StartDeletionVerification: an administrator starts checking that the
// request is the account holder's (REQUESTED > VERIFYING).
func (s *Service) StartDeletionVerification(ctx context.Context, p *auth.Principal, id uuid.UUID) (DeletionRequest, error) {
	store, err := s.deletionRequests()
	if err != nil {
		return DeletionRequest{}, err
	}
	r, err := store.MoveDeletionRequest(ctx, DeletionMove{ID: id, From: []string{DeletionRequested}, To: DeletionVerifying, At: s.now(), HandledBy: &p.UserID})
	if err != nil {
		return DeletionRequest{}, err
	}
	s.auditDeletionRequest(ctx, p, r, "account.deletion_request_verifying")
	return s.withPerson(ctx, r), nil
}

// ApproveDeletionRequest: the request is the account holder's, so the
// account is deleted now (VERIFYING > PROCESSING > COMPLETED). When the
// deletion is refused (the person is the only owner of an organisation with
// other members) the request stays PROCESSING and the refusal is returned;
// approve again once that is settled.
func (s *Service) ApproveDeletionRequest(ctx context.Context, p *auth.Principal, id uuid.UUID) (DeletionRequest, error) {
	store, err := s.deletionRequests()
	if err != nil {
		return DeletionRequest{}, err
	}
	now := s.now()
	r, err := store.MoveDeletionRequest(ctx, DeletionMove{ID: id, From: []string{DeletionVerifying, DeletionProcessing}, To: DeletionProcessing, At: now, HandledBy: &p.UserID})
	if err != nil {
		return DeletionRequest{}, err
	}
	a, err := s.target(ctx, p, r.UserID)
	if err != nil {
		return DeletionRequest{}, err
	}
	if a.Status != StatusDeleted {
		if _, err := s.d.Store.Delete(ctx, s.deletion(a, Actor{UserID: p.UserID, Name: p.Name}, false, "Deletion request "+r.Reference+".", now)); err != nil {
			return DeletionRequest{}, err
		}
		s.d.Logger.InfoContext(ctx, "audit", slog.Bool("audit", true), slog.String("event", "account.deleted"),
			slog.String("actor_user_id", p.UserID.String()), slog.String("user_id", a.ID.String()), slog.String("request_id", r.ID.String()))
		s.notifyDeleted(ctx, a)
	}
	done, err := store.MoveDeletionRequest(ctx, DeletionMove{ID: id, From: []string{DeletionProcessing}, To: DeletionCompleted, At: s.now(), HandledBy: &p.UserID})
	if err != nil {
		return DeletionRequest{}, err
	}
	return s.withPerson(ctx, done), nil
}

// RejectDeletionRequest closes an open request with a reason, which the
// person is emailed and reads on the status page.
func (s *Service) RejectDeletionRequest(ctx context.Context, p *auth.Principal, id uuid.UUID, rawReason string) (DeletionRequest, error) {
	store, err := s.deletionRequests()
	if err != nil {
		return DeletionRequest{}, err
	}
	reason, err := reasonOf("reason", rawReason, true)
	if err != nil {
		return DeletionRequest{}, err
	}
	r, err := store.MoveDeletionRequest(ctx, DeletionMove{ID: id, From: []string{DeletionRequested, DeletionVerifying, DeletionProcessing},
		To: DeletionRejected, At: s.now(), HandledBy: &p.UserID, Reason: reason})
	if err != nil {
		return DeletionRequest{}, err
	}
	s.auditDeletionRequest(ctx, p, r, "account.deletion_request_rejected")
	r = s.withPerson(ctx, r)
	if m, ok := s.d.Mailer.(DeletionRequestMailer); ok && r.UserEmail != "" && !strings.HasSuffix(r.UserEmail, "@"+DeletedEmailDomain) {
		if err := m.SendDeletionRequestRejected(ctx, r.UserEmail, r.UserName, r.Reference, reason); err != nil {
			s.d.Logger.ErrorContext(ctx, "deletion request email failed", slog.String("request_id", r.ID.String()), slog.String("error", err.Error()))
		}
	}
	return r, nil
}

func (s *Service) auditDeletionRequest(ctx context.Context, p *auth.Principal, r DeletionRequest, event string) {
	s.d.Logger.InfoContext(ctx, "audit", slog.Bool("audit", true), slog.String("event", event),
		slog.String("actor_user_id", p.UserID.String()), slog.String("user_id", r.UserID.String()), slog.String("request_id", r.ID.String()))
}

// Views.

// DeletionStatusView is what the person sees: no personal detail, so the
// reference alone may open it.
type DeletionStatusView struct {
	Reference       string     `json:"reference"`
	Status          string     `json:"status"`
	Channel         string     `json:"channel"`
	RequestedAt     time.Time  `json:"requested_at"`
	VerifyingAt     *time.Time `json:"verifying_at"`
	ProcessingAt    *time.Time `json:"processing_at"`
	ClosedAt        *time.Time `json:"closed_at"`
	RejectionReason *string    `json:"rejection_reason"`
	// Retained says what is kept after the account is deleted.
	Retained []string `json:"retained"`
}

func deletionStatusView(r DeletionRequest) DeletionStatusView {
	v := DeletionStatusView{Reference: r.Reference, Status: r.Status, Channel: r.Channel, RequestedAt: r.RequestedAt,
		VerifyingAt: r.VerifyingAt, ProcessingAt: r.ProcessingAt, ClosedAt: r.ClosedAt, Retained: RetainedAfterDeletion()}
	if r.Status == DeletionRejected {
		v.RejectionReason = &r.RejectionReason
	}
	return v
}

// AdminDeletionRequestView is one request in the administrators' queue.
type AdminDeletionRequestView struct {
	ID uuid.UUID `json:"id"`
	DeletionStatusView
	UserID    uuid.UUID `json:"user_id"`
	UserName  string    `json:"user_name"`
	UserEmail string    `json:"user_email"`
	Note      string    `json:"note"`
}

func adminDeletionRequestView(r DeletionRequest) AdminDeletionRequestView {
	return AdminDeletionRequestView{ID: r.ID, DeletionStatusView: deletionStatusView(r), UserID: r.UserID, UserName: r.UserName,
		UserEmail: r.UserEmail, Note: r.Note}
}

// Handlers.

// DeletionStatus handles GET /v1/account-deletion-requests/{reference}
// (public: the reference is the key).
func (h *Handler) DeletionStatus(w http.ResponseWriter, r *http.Request) {
	out, err := h.svc.DeletionStatus(r.Context(), chi.URLParam(r, "reference"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"request": deletionStatusView(out)})
}

// DeletionRetention handles GET /v1/account-deletion/retained (public).
func (h *Handler) DeletionRetention(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"retained": RetainedAfterDeletion()})
}

type deletionRequestBody struct {
	Note string `json:"note"`
}

// RequestDeletion handles POST /v1/me/deletion-request.
func (h *Handler) RequestDeletion(w http.ResponseWriter, r *http.Request) {
	p := principal(w, r)
	if p == nil {
		return
	}
	var body deletionRequestBody
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	out, err := h.svc.RequestDeletion(r.Context(), p, body.Note)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"request": deletionStatusView(out)})
}

// OwnDeletionRequest handles GET /v1/me/deletion-request: the newest
// request, or null.
func (h *Handler) OwnDeletionRequest(w http.ResponseWriter, r *http.Request) {
	p := principal(w, r)
	if p == nil {
		return
	}
	out, err := h.svc.OwnDeletionRequest(r.Context(), p)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	var view any
	if out != nil {
		view = deletionStatusView(*out)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"request": view, "retained": RetainedAfterDeletion()})
}

// WithdrawDeletionRequest handles DELETE /v1/me/deletion-request.
func (h *Handler) WithdrawDeletionRequest(w http.ResponseWriter, r *http.Request) {
	p := principal(w, r)
	if p == nil {
		return
	}
	out, err := h.svc.WithdrawDeletionRequest(r.Context(), p)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"request": deletionStatusView(out)})
}

type deletionRequestPage struct {
	Items    []AdminDeletionRequestView `json:"items"`
	Page     int                        `json:"page"`
	PageSize int                        `json:"page_size"`
	Total    int                        `json:"total"`
}

// ListDeletionRequests handles GET /v1/admin/deletion-requests.
func (h *Handler) ListDeletionRequests(w http.ResponseWriter, r *http.Request) {
	if principal(w, r) == nil {
		return
	}
	fields := map[string]string{}
	page, size := paging(r, fields)
	if len(fields) > 0 {
		h.fail(w, r, &ValidationError{Fields: fields})
		return
	}
	items, total, err := h.svc.ListDeletionRequests(r.Context(), r.URL.Query().Get("status"), page, size)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := deletionRequestPage{Items: make([]AdminDeletionRequestView, 0, len(items)), Page: page, PageSize: size, Total: total}
	for _, item := range items {
		out.Items = append(out.Items, adminDeletionRequestView(item))
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) moveDeletionRequest(w http.ResponseWriter, r *http.Request, needBody bool,
	do func(ctx context.Context, p *auth.Principal, id uuid.UUID, reason string) (DeletionRequest, error)) {
	p := principal(w, r)
	if p == nil {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, ErrDeletionRequestNotFound)
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if needBody && !httpx.DecodeJSON(w, r, &body) {
		return
	}
	out, err := do(r.Context(), p, id, body.Reason)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"request": adminDeletionRequestView(out)})
}

// VerifyDeletionRequest handles POST /v1/admin/deletion-requests/{id}/verify.
func (h *Handler) VerifyDeletionRequest(w http.ResponseWriter, r *http.Request) {
	h.moveDeletionRequest(w, r, false, func(ctx context.Context, p *auth.Principal, id uuid.UUID, _ string) (DeletionRequest, error) {
		return h.svc.StartDeletionVerification(ctx, p, id)
	})
}

// ApproveDeletionRequest handles POST /v1/admin/deletion-requests/{id}/approve.
func (h *Handler) ApproveDeletionRequest(w http.ResponseWriter, r *http.Request) {
	h.moveDeletionRequest(w, r, false, func(ctx context.Context, p *auth.Principal, id uuid.UUID, _ string) (DeletionRequest, error) {
		return h.svc.ApproveDeletionRequest(ctx, p, id)
	})
}

// RejectDeletionRequest handles POST /v1/admin/deletion-requests/{id}/reject.
func (h *Handler) RejectDeletionRequest(w http.ResponseWriter, r *http.Request) {
	h.moveDeletionRequest(w, r, true, h.svc.RejectDeletionRequest)
}

// Memory store.

// MemoryDeletionRequests keeps deletion requests in memory.
type MemoryDeletionRequests struct {
	mu    sync.Mutex
	items []DeletionRequest
}

// NewMemoryDeletionRequests returns an empty store.
func NewMemoryDeletionRequests() *MemoryDeletionRequests { return &MemoryDeletionRequests{} }

// CreateDeletionRequest implements DeletionRequestStore.
func (s *MemoryDeletionRequests) CreateDeletionRequest(_ context.Context, r DeletionRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.items {
		if x.UserID == r.UserID && deletionOpen(x.Status) && deletionOpen(r.Status) {
			return ErrDeletionRequestOpen
		}
	}
	s.items = append(s.items, r)
	return nil
}

func (s *MemoryDeletionRequests) find(match func(DeletionRequest) bool) (DeletionRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found, ok := DeletionRequest{}, false
	for _, x := range s.items {
		if match(x) && (!ok || x.RequestedAt.After(found.RequestedAt)) {
			found, ok = x, true
		}
	}
	if !ok {
		return DeletionRequest{}, ErrDeletionRequestNotFound
	}
	return found, nil
}

// DeletionRequest implements DeletionRequestStore.
func (s *MemoryDeletionRequests) DeletionRequest(_ context.Context, id uuid.UUID) (DeletionRequest, error) {
	return s.find(func(x DeletionRequest) bool { return x.ID == id })
}

// DeletionRequestByReference implements DeletionRequestStore.
func (s *MemoryDeletionRequests) DeletionRequestByReference(_ context.Context, reference string) (DeletionRequest, error) {
	return s.find(func(x DeletionRequest) bool { return x.Reference == reference })
}

// LatestDeletionRequest implements DeletionRequestStore.
func (s *MemoryDeletionRequests) LatestDeletionRequest(_ context.Context, userID uuid.UUID) (DeletionRequest, error) {
	return s.find(func(x DeletionRequest) bool { return x.UserID == userID })
}

// ListDeletionRequests implements DeletionRequestStore.
func (s *MemoryDeletionRequests) ListDeletionRequests(_ context.Context, status string, limit, offset int) ([]DeletionRequest, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found []DeletionRequest
	for _, x := range s.items {
		if (status == "" && deletionOpen(x.Status)) || x.Status == status {
			found = append(found, x)
		}
	}
	sort.SliceStable(found, func(i, j int) bool {
		if status == "" {
			return found[i].RequestedAt.Before(found[j].RequestedAt)
		}
		return found[i].RequestedAt.After(found[j].RequestedAt)
	})
	total := len(found)
	if offset >= total {
		return nil, total, nil
	}
	return found[offset:min(total, offset+limit)], total, nil
}

func applyDeletionMove(r *DeletionRequest, m DeletionMove) {
	at := m.At
	r.Status, r.UpdatedAt = m.To, at
	if m.HandledBy != nil {
		r.HandledBy = m.HandledBy
	}
	switch m.To {
	case DeletionVerifying:
		r.VerifyingAt = &at
	case DeletionProcessing:
		if r.ProcessingAt == nil {
			r.ProcessingAt = &at
		}
	case DeletionCompleted, DeletionRejected, DeletionWithdrawn:
		r.ClosedAt = &at
		if m.To == DeletionRejected {
			r.RejectionReason = m.Reason
		}
	}
}

// MoveDeletionRequest implements DeletionRequestStore.
func (s *MemoryDeletionRequests) MoveDeletionRequest(_ context.Context, m DeletionMove) (DeletionRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.items {
		if s.items[i].ID != m.ID {
			continue
		}
		if !slices.Contains(m.From, s.items[i].Status) {
			return DeletionRequest{}, ErrDeletionRequestState
		}
		applyDeletionMove(&s.items[i], m)
		return s.items[i], nil
	}
	return DeletionRequest{}, ErrDeletionRequestNotFound
}

// Postgres store.

// PostgresDeletionRequests keeps deletion requests in account_deletion_requests.
type PostgresDeletionRequests struct{ pool *pgxpool.Pool }

// NewPostgresDeletionRequests builds the store.
func NewPostgresDeletionRequests(pool *pgxpool.Pool) *PostgresDeletionRequests {
	return &PostgresDeletionRequests{pool: pool}
}

const deletionRequestColumns = `id, reference, user_id, channel, status, note, COALESCE(rejection_reason, ''), handled_by,
	requested_at, verifying_at, processing_at, closed_at, updated_at`

func scanDeletionRequest(row pgx.Row) (DeletionRequest, error) {
	var r DeletionRequest
	err := row.Scan(&r.ID, &r.Reference, &r.UserID, &r.Channel, &r.Status, &r.Note, &r.RejectionReason, &r.HandledBy,
		&r.RequestedAt, &r.VerifyingAt, &r.ProcessingAt, &r.ClosedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return DeletionRequest{}, ErrDeletionRequestNotFound
	}
	if err != nil {
		return DeletionRequest{}, fmt.Errorf("read deletion request: %w", err)
	}
	return r, nil
}

// CreateDeletionRequest implements DeletionRequestStore.
func (s *PostgresDeletionRequests) CreateDeletionRequest(ctx context.Context, r DeletionRequest) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO account_deletion_requests (id, reference, user_id, channel, status, note, handled_by,
			requested_at, verifying_at, processing_at, closed_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		r.ID, r.Reference, r.UserID, r.Channel, r.Status, r.Note, r.HandledBy, r.RequestedAt, r.VerifyingAt, r.ProcessingAt, r.ClosedAt, r.UpdatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "account_deletion_requests_open" {
		return ErrDeletionRequestOpen
	}
	if err != nil {
		return fmt.Errorf("create deletion request: %w", err)
	}
	return nil
}

// DeletionRequest implements DeletionRequestStore.
func (s *PostgresDeletionRequests) DeletionRequest(ctx context.Context, id uuid.UUID) (DeletionRequest, error) {
	return scanDeletionRequest(s.pool.QueryRow(ctx, `SELECT `+deletionRequestColumns+` FROM account_deletion_requests WHERE id = $1`, id))
}

// DeletionRequestByReference implements DeletionRequestStore.
func (s *PostgresDeletionRequests) DeletionRequestByReference(ctx context.Context, reference string) (DeletionRequest, error) {
	return scanDeletionRequest(s.pool.QueryRow(ctx, `SELECT `+deletionRequestColumns+` FROM account_deletion_requests WHERE reference = $1`, reference))
}

// LatestDeletionRequest implements DeletionRequestStore.
func (s *PostgresDeletionRequests) LatestDeletionRequest(ctx context.Context, userID uuid.UUID) (DeletionRequest, error) {
	return scanDeletionRequest(s.pool.QueryRow(ctx, `SELECT `+deletionRequestColumns+`
		FROM account_deletion_requests WHERE user_id = $1 ORDER BY requested_at DESC, id LIMIT 1`, userID))
}

// ListDeletionRequests implements DeletionRequestStore.
func (s *PostgresDeletionRequests) ListDeletionRequests(ctx context.Context, status string, limit, offset int) ([]DeletionRequest, int, error) {
	where, order := `status = $1`, `requested_at DESC, id`
	if status == "" {
		where, order = `($1 = '' AND status IN ('REQUESTED', 'VERIFYING', 'PROCESSING'))`, `requested_at, id`
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM account_deletion_requests WHERE `+where, status).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count deletion requests: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+deletionRequestColumns+` FROM account_deletion_requests WHERE `+where+` ORDER BY `+order+` LIMIT $2 OFFSET $3`,
		status, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list deletion requests: %w", err)
	}
	defer rows.Close()
	var out []DeletionRequest
	for rows.Next() {
		r, err := scanDeletionRequest(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// MoveDeletionRequest implements DeletionRequestStore.
func (s *PostgresDeletionRequests) MoveDeletionRequest(ctx context.Context, m DeletionMove) (DeletionRequest, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return DeletionRequest{}, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r, err := scanDeletionRequest(tx.QueryRow(ctx, `SELECT `+deletionRequestColumns+` FROM account_deletion_requests WHERE id = $1 FOR UPDATE`, m.ID))
	if err != nil {
		return DeletionRequest{}, err
	}
	if !slices.Contains(m.From, r.Status) {
		return DeletionRequest{}, ErrDeletionRequestState
	}
	applyDeletionMove(&r, m)
	var reason *string
	if r.Status == DeletionRejected {
		reason = &r.RejectionReason
	}
	if _, err := tx.Exec(ctx, `
		UPDATE account_deletion_requests SET status = $2, rejection_reason = $3, handled_by = $4, verifying_at = $5,
			processing_at = $6, closed_at = $7, updated_at = $8 WHERE id = $1`,
		r.ID, r.Status, reason, r.HandledBy, r.VerifyingAt, r.ProcessingAt, r.ClosedAt, r.UpdatedAt); err != nil {
		return DeletionRequest{}, fmt.Errorf("move deletion request: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return DeletionRequest{}, fmt.Errorf("commit: %w", err)
	}
	return r, nil
}
