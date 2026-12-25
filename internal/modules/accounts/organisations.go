package accounts

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/platform/adminaudit"
	"rightproperty365.com/backend/internal/platform/auth"
	"rightproperty365.com/backend/internal/platform/httpx"
)

// Organisations for administrators (API 0.72.0, BR-018): the list of
// businesses, and suspending one with a reason.
//
// Suspending an organisation is one action. Its listings leave the public
// catalogue (the public rule requires an ACTIVE organisation with a published
// profile), its directory profiles — the business's own and its agents' —
// leave the directory, and it stops receiving requests. Nothing is deleted
// and nobody is signed out: the members still see their own work. Reinstating
// brings back the profiles that were public when it was suspended, and with
// them the listings.

const (
	OrganisationActive    = "ACTIVE"
	OrganisationSuspended = "SUSPENDED"
	OrganisationClosed    = "CLOSED"

	CodeOrganisationNotFound = "ORGANISATION_NOT_FOUND"
	CodeOrganisationState    = "ORGANISATION_STATE_CONFLICT"
)

var (
	ErrOrganisationNotFound = errors.New("organisation not found")
	ErrOrganisationState    = errors.New("the organisation's status does not allow this")
)

// Organisation is a business as account administration sees it.
type Organisation struct {
	ID         uuid.UUID
	Name       string
	Kind       string
	MarketCode string
	Status     string
	CreatedAt  time.Time
	// Members are its ACTIVE members; LiveListings its PUBLISHED, unexpired
	// listings (public only while the organisation is ACTIVE); PublicProfiles
	// its directory profiles that are published.
	Members        int
	LiveListings   int
	PublicProfiles int
	// The suspension in force; nil and empty otherwise.
	SuspendedAt      *time.Time
	SuspensionReason string
	SuspendedBy      string
}

// OrganisationFilter selects organisations. Empty fields match everything.
type OrganisationFilter struct {
	Q, Status, Kind, Market string
	Limit, Offset           int
}

// OrganisationChange is a suspension (Reason required) or a reinstatement.
type OrganisationChange struct {
	OrganisationID uuid.UUID
	Reason         string
	Actor          Actor
	At             time.Time
	Audit          adminaudit.Event
}

// OrganisationStore is the organisations part of Store.
type OrganisationStore interface {
	// SearchOrganisations returns one page, by name, and the total.
	SearchOrganisations(ctx context.Context, f OrganisationFilter) ([]Organisation, int, error)
	// Organisation returns one organisation, or ErrOrganisationNotFound.
	Organisation(ctx context.Context, id uuid.UUID) (Organisation, error)
	// SuspendOrganisation makes an ACTIVE organisation SUSPENDED
	// (ErrOrganisationState otherwise), hides its published directory
	// profiles, tells the search index about its listings and writes the
	// audit record.
	SuspendOrganisation(ctx context.Context, c OrganisationChange) (Organisation, error)
	// ReinstateOrganisation makes a SUSPENDED organisation ACTIVE again and
	// publishes the profiles its suspension hid.
	ReinstateOrganisation(ctx context.Context, c OrganisationChange) (Organisation, error)
}

// Service.

// ListOrganisations returns one page of organisations.
func (s *Service) ListOrganisations(ctx context.Context, f OrganisationFilter) ([]Organisation, int, error) {
	fields := map[string]string{}
	f.Q, f.Kind, f.Market = strings.TrimSpace(f.Q), strings.ToUpper(strings.TrimSpace(f.Kind)), strings.ToUpper(strings.TrimSpace(f.Market))
	switch f.Status {
	case "", OrganisationActive, OrganisationSuspended, OrganisationClosed:
	default:
		fields["status"] = "must be ACTIVE, SUSPENDED or CLOSED"
	}
	if len(f.Q) > 200 {
		fields["q"] = "must be at most 200 characters"
	}
	if len(fields) > 0 {
		return nil, 0, &ValidationError{Fields: fields}
	}
	return s.d.Store.SearchOrganisations(ctx, f)
}

// Organisation returns one organisation.
func (s *Service) Organisation(ctx context.Context, id uuid.UUID) (Organisation, error) {
	return s.d.Store.Organisation(ctx, id)
}

func organisationState(o Organisation) map[string]any {
	return map[string]any{"status": o.Status, "live_listings": o.LiveListings, "public_profiles": o.PublicProfiles}
}

// SuspendOrganisation suspends an ACTIVE organisation with a reason.
func (s *Service) SuspendOrganisation(ctx context.Context, p *auth.Principal, id uuid.UUID, rawReason string) (Organisation, error) {
	reason, err := reasonOf("reason", rawReason, true)
	if err != nil {
		return Organisation{}, err
	}
	o, err := s.d.Store.Organisation(ctx, id)
	if err != nil {
		return Organisation{}, err
	}
	if o.Status != OrganisationActive {
		return Organisation{}, ErrOrganisationState
	}
	now := s.d.Now()
	audit := adminaudit.New(p.UserID, p.Name, adminaudit.ActionOrganisationSuspended, adminaudit.TargetOrganisation, id.String(), o.Name, reason,
		organisationState(o), map[string]any{"status": OrganisationSuspended}, now)
	out, err := s.d.Store.SuspendOrganisation(ctx, OrganisationChange{OrganisationID: id, Reason: reason, Actor: Actor{UserID: p.UserID, Name: p.Name}, At: now, Audit: audit})
	if err != nil {
		return Organisation{}, err
	}
	s.d.Logger.InfoContext(ctx, "audit", slog.Bool("audit", true), slog.String("event", "organisation.suspended"),
		slog.String("actor_user_id", p.UserID.String()), slog.String("organisation_id", id.String()))
	return out, nil
}

// ReinstateOrganisation makes a SUSPENDED organisation ACTIVE again.
func (s *Service) ReinstateOrganisation(ctx context.Context, p *auth.Principal, id uuid.UUID, rawNote string) (Organisation, error) {
	note, err := reasonOf("note", rawNote, false)
	if err != nil {
		return Organisation{}, err
	}
	o, err := s.d.Store.Organisation(ctx, id)
	if err != nil {
		return Organisation{}, err
	}
	if o.Status != OrganisationSuspended {
		return Organisation{}, ErrOrganisationState
	}
	now := s.d.Now()
	audit := adminaudit.New(p.UserID, p.Name, adminaudit.ActionOrganisationReinstated, adminaudit.TargetOrganisation, id.String(), o.Name, note,
		organisationState(o), map[string]any{"status": OrganisationActive}, now)
	out, err := s.d.Store.ReinstateOrganisation(ctx, OrganisationChange{OrganisationID: id, Reason: note, Actor: Actor{UserID: p.UserID, Name: p.Name}, At: now, Audit: audit})
	if err != nil {
		return Organisation{}, err
	}
	s.d.Logger.InfoContext(ctx, "audit", slog.Bool("audit", true), slog.String("event", "organisation.reinstated"),
		slog.String("actor_user_id", p.UserID.String()), slog.String("organisation_id", id.String()))
	return out, nil
}

// HTTP.

// OrganisationView is an organisation in the administrators' answers.
type OrganisationView struct {
	ID             uuid.UUID `json:"id"`
	Name           string    `json:"name"`
	Kind           string    `json:"kind"`
	MarketCode     string    `json:"market_code"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`
	Members        int       `json:"members"`
	LiveListings   int       `json:"live_listings"`
	PublicProfiles int       `json:"public_profiles"`
	// Suspension is null unless the organisation is suspended.
	Suspension *organisationSuspensionView `json:"suspension"`
}

type organisationSuspensionView struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
	// By is the administrator's name; "" when the account no longer exists.
	By string `json:"by"`
}

// organisationChangeBody is the body of suspend (reason) and reinstate (note).
type organisationChangeBody struct {
	Reason string `json:"reason"`
	Note   string `json:"note"`
}

type organisationPageView struct {
	Items    []OrganisationView `json:"items"`
	Page     int                `json:"page"`
	PageSize int                `json:"page_size"`
	Total    int                `json:"total"`
}

func organisationView(o Organisation) OrganisationView {
	v := OrganisationView{ID: o.ID, Name: o.Name, Kind: o.Kind, MarketCode: o.MarketCode, Status: o.Status, CreatedAt: o.CreatedAt.UTC(),
		Members: o.Members, LiveListings: o.LiveListings, PublicProfiles: o.PublicProfiles}
	if o.Status == OrganisationSuspended && o.SuspendedAt != nil {
		v.Suspension = &organisationSuspensionView{At: o.SuspendedAt.UTC(), Reason: o.SuspensionReason, By: o.SuspendedBy}
	}
	return v
}

func (h *Handler) organisationID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, ErrOrganisationNotFound)
		return uuid.Nil, false
	}
	return id, true
}

// ListOrganisations handles GET /v1/admin/organisations.
func (h *Handler) ListOrganisations(w http.ResponseWriter, r *http.Request) {
	if principal(w, r) == nil {
		return
	}
	fields := map[string]string{}
	page, size := paging(r, fields)
	if len(fields) > 0 {
		h.fail(w, r, &ValidationError{Fields: fields})
		return
	}
	q := r.URL.Query()
	items, total, err := h.svc.ListOrganisations(r.Context(), OrganisationFilter{Q: q.Get("q"), Status: strings.ToUpper(q.Get("status")),
		Kind: q.Get("kind"), Market: q.Get("market"), Limit: size, Offset: (page - 1) * size})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := organisationPageView{Items: make([]OrganisationView, 0, len(items)), Page: page, PageSize: size, Total: total}
	for _, o := range items {
		out.Items = append(out.Items, organisationView(o))
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, out)
}

// GetOrganisation handles GET /v1/admin/organisations/{id}.
func (h *Handler) GetOrganisation(w http.ResponseWriter, r *http.Request) {
	if principal(w, r) == nil {
		return
	}
	id, ok := h.organisationID(w, r)
	if !ok {
		return
	}
	o, err := h.svc.Organisation(r.Context(), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"organisation": organisationView(o)})
}

// SuspendOrganisation handles POST /v1/admin/organisations/{id}/suspend.
func (h *Handler) SuspendOrganisation(w http.ResponseWriter, r *http.Request) {
	h.changeOrganisation(w, r, func(ctx context.Context, p *auth.Principal, id uuid.UUID, body organisationChangeBody) (Organisation, error) {
		return h.svc.SuspendOrganisation(ctx, p, id, body.Reason)
	})
}

// ReinstateOrganisation handles POST /v1/admin/organisations/{id}/reinstate.
func (h *Handler) ReinstateOrganisation(w http.ResponseWriter, r *http.Request) {
	h.changeOrganisation(w, r, func(ctx context.Context, p *auth.Principal, id uuid.UUID, body organisationChangeBody) (Organisation, error) {
		return h.svc.ReinstateOrganisation(ctx, p, id, body.Note)
	})
}

func (h *Handler) changeOrganisation(w http.ResponseWriter, r *http.Request, do func(context.Context, *auth.Principal, uuid.UUID, organisationChangeBody) (Organisation, error)) {
	p := principal(w, r)
	if p == nil {
		return
	}
	id, ok := h.organisationID(w, r)
	if !ok {
		return
	}
	var body organisationChangeBody
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	o, err := do(r.Context(), p, id, body)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"organisation": organisationView(o)})
}
