package appointments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"rightproperty365.com/backend/internal/modules/propertyrequests"
	"rightproperty365.com/backend/internal/platform/auth"
	"rightproperty365.com/backend/internal/platform/httpx"
)

// Proposing a time from a request (API 0.77.0, FR-063). A request that came
// without a preferred time has no appointment; the side that received it
// may propose one. The appointment starts as RESCHEDULE_REQUESTED with
// proposed_by PROFESSIONAL, so everything after that is the flow that
// already exists: the customer accepts (POST /v1/me/appointments/{id}/accept),
// proposes another time (.../reschedule) or declines (.../cancel).
//
// A request has at most one appointment for its whole life (the unique
// index appointments_property_request_key). The customer needs an account:
// a guest could not answer the proposal.

// Errors of this file.
var (
	// ErrRequestHasAppointment: the request already has its appointment.
	ErrRequestHasAppointment = errors.New("the request already has an appointment")
	// ErrCustomerHasNoAccount: the request was sent without an account.
	ErrCustomerHasNoAccount = errors.New("the customer has no account to answer a proposal with")
	// ErrRequestClosed: the request is closed, converted or was never routed.
	ErrRequestClosed = errors.New("the request no longer accepts a proposal")
	// ErrRequestNotFound: no such request in the caller's inbox.
	ErrRequestNotFound = errors.New("request not found")
)

// Error codes of this file.
const (
	CodeRequestNotFound       = "PROPERTY_REQUEST_NOT_FOUND"
	CodeRequestHasAppointment = "REQUEST_HAS_APPOINTMENT"
	CodeCustomerHasNoAccount  = "CUSTOMER_HAS_NO_ACCOUNT"
	CodeRequestClosed         = "REQUEST_CLOSED"
)

const requestConstraint = "appointments_property_request_key"

// Requests is the part of the property request service this file needs.
type Requests interface {
	MayOpenInbox(ctx context.Context, p *auth.Principal) (bool, error)
	Received(ctx context.Context, scope propertyrequests.InboxScope, id uuid.UUID) (propertyrequests.StoredRequest, error)
	MoveStage(ctx context.Context, scope propertyrequests.InboxScope, actor propertyrequests.Actor, id uuid.UUID, to string) (propertyrequests.StoredRequest, error)
}

// SetRequests enables the proposal routes.
func (h *Handler) SetRequests(r Requests) { h.requests = r }

// ProposeInput is the body of a proposal.
type ProposeInput struct {
	StartUTC        string `json:"start_utc"`
	DurationMinutes *int   `json:"duration_minutes"`
	LocationNote    string `json:"location_note"`
	Note            string `json:"note"`
}

// proposable reports why a request cannot get a proposal (nil: it can).
func proposable(req propertyrequests.StoredRequest) error {
	switch {
	case req.Status != propertyrequests.StatusReceived || req.Recipient == nil,
		req.Stage == propertyrequests.StageClosed, req.Stage == propertyrequests.StageConverted:
		return ErrRequestClosed
	case req.CustomerUserID == nil:
		return ErrCustomerHasNoAccount
	}
	return nil
}

// ForRequest returns the appointment of a request, or ErrNotFound.
func (s *Service) ForRequest(ctx context.Context, requestID uuid.UUID) (Appointment, error) {
	return s.d.Store.ForRequest(ctx, requestID)
}

// ProposeForRequest creates the appointment of a request with the time the
// receiving side proposes. by is the person proposing; when the request sits
// in an organisation's inbox the appointment is theirs.
func (s *Service) ProposeForRequest(ctx context.Context, req propertyrequests.StoredRequest, by uuid.UUID, in ProposeInput) (Appointment, error) {
	if err := proposable(req); err != nil {
		return Appointment{}, err
	}
	now := s.now()
	fields := map[string]string{}
	start, msg := parseStart(in.StartUTC, now)
	if msg != "" {
		fields["start_utc"] = msg
	}
	duration := DefaultDurationMinutes
	if in.DurationMinutes != nil {
		duration = *in.DurationMinutes
		if duration < MinDurationMinutes || duration > MaxDurationMinutes {
			fields["duration_minutes"] = fmt.Sprintf("must be from %d to %d", MinDurationMinutes, MaxDurationMinutes)
		}
	}
	location, msg := plainText(in.LocationNote, maxLocationRunes, false)
	if msg != "" {
		fields["location_note"] = msg
	}
	note, msg := plainText(in.Note, maxReasonRunes, true)
	if msg != "" {
		fields["note"] = msg
	}
	if len(fields) > 0 {
		return Appointment{}, &ValidationError{Fields: fields}
	}
	if _, err := s.d.Store.ForRequest(ctx, req.ID); err == nil {
		return Appointment{}, ErrRequestHasAppointment
	} else if !errors.Is(err, ErrNotFound) {
		return Appointment{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Appointment{}, fmt.Errorf("generate appointment id: %w", err)
	}
	reference, err := s.newRef()
	if err != nil {
		return Appointment{}, fmt.Errorf("generate appointment reference: %w", err)
	}
	kind := TypeViewing
	if req.RequestType == propertyrequests.TypeConsultationRequest {
		kind = TypeConsultation
	}
	requestID, listingID := req.ID, req.ListingID
	assigned := req.Recipient.UserID
	if assigned == nil {
		assigned = &by
	}
	a := Appointment{
		ID: id, Reference: reference, Type: kind, Status: StatusRescheduleRequested, MarketID: req.MarketID,
		ListingID: &listingID, PropertyRequestID: &requestID, LinkedReference: req.Reference,
		CustomerUserID: req.CustomerUserID, CustomerName: req.ContactName, CustomerEmail: req.ContactEmail, CustomerPhone: req.ContactPhone,
		PreferredContactMethod: req.PreferredContactMethod,
		RecipientType:          req.Recipient.Type, OrganisationID: req.Recipient.OrganisationID, AssignedUserID: assigned,
		StartUTC: start, DurationMinutes: duration, LocationNote: location, ProposedStartUTC: &start, ProposedBy: PartyProfessional,
		CreatedAt: now, UpdatedAt: now,
	}
	if a.Timezone, err = s.timezone(ctx, a.MarketID); err != nil {
		return Appointment{}, err
	}
	if err := s.nameListing(ctx, &a); err != nil {
		return Appointment{}, err
	}
	entry := TimelineEntry{ID: uuid.New(), AppointmentID: a.ID, Event: TimelineRescheduleRequested, ActorType: PartyProfessional, ActorUserID: &by,
		ToStatus: StatusRescheduleRequested, Note: note, StartUTC: &start, At: now}
	return s.d.Store.CreateProposed(ctx, a, entry)
}

// ForRequest implements Store.
func (s *PostgresStore) ForRequest(ctx context.Context, requestID uuid.UUID) (Appointment, error) {
	a, err := scan(s.pool.QueryRow(ctx, `SELECT `+columns+` FROM appointments a WHERE a.property_request_id = $1`, requestID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Appointment{}, ErrNotFound
	}
	return a, err
}

// CreateProposed implements Store: the appointment, its first timeline entry
// and APPOINTMENT_RESCHEDULE_REQUESTED (the customer is told a time was
// proposed) in one transaction.
func (s *PostgresStore) CreateProposed(ctx context.Context, a Appointment, entry TimelineEntry) (Appointment, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Appointment{}, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := insert(ctx, tx, a); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
			switch pgErr.ConstraintName {
			case requestConstraint:
				return Appointment{}, ErrRequestHasAppointment
			case referenceConstraint:
				return Appointment{}, ErrReferenceCollision
			}
		}
		return Appointment{}, fmt.Errorf("insert proposed appointment: %w", err)
	}
	if err := insertEntry(ctx, tx, entry); err != nil {
		return Appointment{}, fmt.Errorf("insert appointment timeline: %w", err)
	}
	if err := insertEvent(ctx, tx, EventRescheduleRequested, a, entry); err != nil {
		return Appointment{}, fmt.Errorf("insert outbox event: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Appointment{}, fmt.Errorf("commit: %w", err)
	}
	return a, nil
}

// ForRequest implements Store.
func (s *MemoryStore) ForRequest(_ context.Context, requestID uuid.UUID) (Appointment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.forRequest(requestID)
}

func (s *MemoryStore) forRequest(requestID uuid.UUID) (Appointment, error) {
	for _, a := range s.byID {
		if a.PropertyRequestID != nil && *a.PropertyRequestID == requestID {
			return a, nil
		}
	}
	return Appointment{}, ErrNotFound
}

// CreateProposed implements Store.
func (s *MemoryStore) CreateProposed(_ context.Context, a Appointment, entry TimelineEntry) (Appointment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.PropertyRequestID != nil {
		if _, err := s.forRequest(*a.PropertyRequestID); err == nil {
			return Appointment{}, ErrRequestHasAppointment
		}
	}
	stored, _, err := s.create(a, entry, EventRescheduleRequested)
	return stored, err
}

// request loads the request of the path for the caller: who may open the
// inbox, and only what their inbox shows.
func (h *Handler) request(w http.ResponseWriter, r *http.Request) (*auth.Principal, propertyrequests.InboxScope, propertyrequests.StoredRequest, bool) {
	none := propertyrequests.StoredRequest{}
	p := auth.FromContext(r.Context())
	if p == nil {
		httpx.WriteError(w, r, http.StatusUnauthorized, httpx.CodeUnauthenticated, "You need to sign in to do this.", nil)
		return nil, propertyrequests.InboxScope{}, none, false
	}
	if h.requests == nil {
		h.fail(w, r, ErrRequestNotFound)
		return nil, propertyrequests.InboxScope{}, none, false
	}
	ok, err := h.requests.MayOpenInbox(r.Context(), p)
	if err != nil {
		h.fail(w, r, err)
		return nil, propertyrequests.InboxScope{}, none, false
	}
	if !ok {
		h.fail(w, r, ErrForbidden)
		return nil, propertyrequests.InboxScope{}, none, false
	}
	id, valid := pathID(r)
	if !valid {
		h.fail(w, r, ErrRequestNotFound)
		return nil, propertyrequests.InboxScope{}, none, false
	}
	scope := propertyrequests.ScopeOf(p)
	req, err := h.requests.Received(r.Context(), scope, id)
	switch {
	case errors.Is(err, propertyrequests.ErrNotFound):
		h.fail(w, r, ErrRequestNotFound)
	case errors.Is(err, propertyrequests.ErrBranchForbidden):
		h.fail(w, r, ErrForbidden)
	case err != nil:
		h.fail(w, r, err)
	default:
		return p, scope, req, true
	}
	return nil, propertyrequests.InboxScope{}, none, false
}

// viewingAnswer is the body of both routes: the request's appointment (null
// when it has none), whether a time can be proposed (with the reason when it
// cannot) and the market's time zone.
func (h *Handler) viewingAnswer(w http.ResponseWriter, r *http.Request, p *auth.Principal, req propertyrequests.StoredRequest, status int) {
	zone, err := h.svc.timezone(r.Context(), req.MarketID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	// timezone: the market's zone, in which the proposed time is entered.
	out := map[string]any{"appointment": nil, "can_propose": false, "reason": nil, "timezone": zone}
	a, err := h.svc.ForRequest(r.Context(), req.ID)
	switch {
	case errors.Is(err, ErrNotFound):
		switch err := proposable(req); {
		case errors.Is(err, ErrCustomerHasNoAccount):
			out["reason"] = CodeCustomerHasNoAccount
		case err != nil:
			out["reason"] = CodeRequestClosed
		default:
			out["can_propose"] = true
		}
	case err != nil:
		h.fail(w, r, err)
		return
	default:
		v, err := h.forProfessional(r.Context(), a, ScopeOf(p), h.svc.now(), map[uuid.UUID]string{})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		entries, err := h.svc.Timeline(r.Context(), a.ID)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		v.Timeline = timelineOf(entries, false)
		out["appointment"], out["reason"] = v, CodeRequestHasAppointment
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpx.WriteJSON(w, status, out)
}

// RequestViewing serves GET /v1/agent/property-requests/{id}/viewing.
func (h *Handler) RequestViewing(w http.ResponseWriter, r *http.Request) {
	p, _, req, ok := h.request(w, r)
	if !ok {
		return
	}
	h.viewingAnswer(w, r, p, req, http.StatusOK)
}

// ProposeViewing serves POST /v1/agent/property-requests/{id}/viewing.
func (h *Handler) ProposeViewing(w http.ResponseWriter, r *http.Request) {
	p, scope, req, ok := h.request(w, r)
	if !ok {
		return
	}
	var in ProposeInput
	if !httpx.DecodeJSON(w, r, &in) {
		return
	}
	a, err := h.svc.ProposeForRequest(r.Context(), req, p.UserID, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	// The request has been answered: an unanswered one moves to CONTACTED,
	// as a first reply does. Any other stage is left as it is.
	if req.Unanswered() {
		if _, err := h.requests.MoveStage(r.Context(), scope, propertyrequests.Actor{UserID: p.UserID, Name: p.Name}, req.ID,
			propertyrequests.StageContacted); err != nil {
			h.logger.WarnContext(r.Context(), "request stage not moved after a proposal", slog.String("property_request_id", req.ID.String()),
				slog.String("error", err.Error()))
		}
	}
	h.logger.InfoContext(r.Context(), "viewing time proposed from a request", slog.String("appointment_id", a.ID.String()),
		slog.String("property_request_id", req.ID.String()), slog.String("actor_user_id", p.UserID.String()))
	h.viewingAnswer(w, r, p, req, http.StatusCreated)
}
