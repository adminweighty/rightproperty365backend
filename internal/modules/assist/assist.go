// Package assist lets an administrator manage an account's listings on its
// behalf (API 0.69.0): an advertiser who needs help has a listing uploaded
// for them by a SUPER_ADMIN, PLATFORM_ADMIN or FINANCE_ADMIN.
//
// Nothing here knows how a listing is created. Middleware swaps the request's
// Principal for the account's own (marked with Principal.AssistedBy) and the
// routes underneath are the account's own listing routes, so every rule of
// those routes applies unchanged: who the account may list for, its quota,
// validation, and the review a listing goes through before it is public. An
// administrator can therefore do for the account only what the account could
// do itself.
//
// Every change made this way is written to the administrators' audit trail
// (LISTING_ASSISTED, target USER = the account).
package assist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/platform/adminaudit"
	"rightproperty365.com/backend/internal/platform/auth"
	"rightproperty365.com/backend/internal/platform/httpx"
)

// Error codes.
const (
	CodeAccountNotFound  = "ASSISTED_ACCOUNT_NOT_FOUND"
	CodeAccountNotActive = "ASSISTED_ACCOUNT_NOT_ACTIVE"
	CodeAccountIsAdmin   = "ASSISTED_ACCOUNT_IS_ADMIN"
	CodeAccountCannot    = "ASSISTED_ACCOUNT_CANNOT_LIST"
)

// StatusActive is the status of an account that may be assisted.
const StatusActive = "ACTIVE"

// Page sizes of the account search.
const (
	DefaultPageSize = 20
	MaxPageSize     = 50
)

// ErrNotFound is what Lookup returns for an account that does not exist.
var ErrNotFound = errors.New("assist: account not found")

// Roles may manage listings for an account (SUPER_ADMIN always qualifies).
func Roles() []string {
	return []string{auth.PlatformSuperAdmin, auth.PlatformAdmin, auth.PlatformFinanceAdmin}
}

// Lookup returns the Principal an account would have when signed in and the
// account's status, or ErrNotFound.
type Lookup func(ctx context.Context, id uuid.UUID) (*auth.Principal, string, error)

// Account is one row of the account search.
type Account struct {
	ID            uuid.UUID
	Name          string
	Email         string
	AccountRoles  []string
	PlatformRoles []string
}

// Search finds ACTIVE accounts by name or email address, newest first.
type Search func(ctx context.Context, q string, limit, offset int) ([]Account, int, error)

// Handler serves the assisted routes.
type Handler struct {
	lookup Lookup
	search Search
	audit  adminaudit.Recorder
	logger *slog.Logger
	now    func() time.Time
}

// NewHandler builds the handler. audit may be nil (nothing is recorded; only
// a test double runs without it).
func NewHandler(lookup Lookup, search Search, audit adminaudit.Recorder, logger *slog.Logger, now func() time.Time) *Handler {
	if now == nil {
		now = time.Now
	}
	return &Handler{lookup: lookup, search: search, audit: audit, logger: logger, now: now}
}

type organisationView struct {
	ID         uuid.UUID `json:"id"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	MarketCode string    `json:"market_code"`
	Role       string    `json:"role"`
	RoleLabel  string    `json:"role_label"`
}

type accountView struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Email string    `json:"email"`
	// CanList says whether listings can be managed for the account;
	// Reason says why not, in words for the administrator.
	CanList bool    `json:"can_list"`
	Reason  *string `json:"reason"`
	// DirectOwner: the account lists its own property (an approved landlord
	// or seller). Organisations: the ones it may manage listings for.
	DirectOwner   bool               `json:"direct_owner"`
	Organisations []organisationView `json:"organisations"`
}

// refusal says why listings cannot be managed for the account ("" when they can).
func refusal(p *auth.Principal, status string) (code, message string) {
	switch {
	case len(p.PlatformRoles) > 0:
		return CodeAccountIsAdmin, "This is an administrator's account. Listings cannot be managed for it."
	case status != StatusActive:
		return CodeAccountNotActive, "This account is not active. Reactivate it before managing its listings."
	case !p.ManagesListings():
		return CodeAccountCannot, "This account cannot list property yet. It needs an approved landlord or seller role, or a membership of an agency that lets it manage listings."
	}
	return "", ""
}

func view(p *auth.Principal, status string) accountView {
	v := accountView{ID: p.UserID, Name: p.Name, Email: p.Email, Organisations: []organisationView{}}
	if _, message := refusal(p, status); message != "" {
		v.Reason = &message
		return v
	}
	v.CanList, v.DirectOwner = true, p.IsDirectOwner()
	for _, m := range p.Memberships {
		if p.MayManageListings(m.OrganisationID) {
			v.Organisations = append(v.Organisations, organisationView{ID: m.OrganisationID, Name: m.OrganisationName, Kind: m.OrganisationKind,
				MarketCode: m.MarketCode, Role: m.Role, RoleLabel: auth.MembershipRoleLabel(m.OrganisationKind, m.Role)})
		}
	}
	return v
}

func notFound(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, http.StatusNotFound, CodeAccountNotFound, "There is no such account.", nil)
}

// load resolves {userId} into the account's Principal. It writes the error
// and returns false when the account does not exist.
func (h *Handler) load(w http.ResponseWriter, r *http.Request) (*auth.Principal, string, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "userId"))
	if err != nil {
		notFound(w, r)
		return nil, "", false
	}
	p, status, err := h.lookup(r.Context(), id)
	switch {
	case errors.Is(err, ErrNotFound):
		notFound(w, r)
		return nil, "", false
	case err != nil:
		httpx.WriteInternalError(w, r, h.logger, err)
		return nil, "", false
	}
	return p, status, true
}

func private(w http.ResponseWriter) { w.Header().Set("Cache-Control", "private, no-store") }

// Accounts handles GET /v1/admin/assisted-accounts: ACTIVE accounts by name
// or email address, each with whether listings can be managed for it.
func (h *Handler) Accounts(w http.ResponseWriter, r *http.Request) {
	fields := map[string]string{}
	page, size := 1, DefaultPageSize
	if raw := r.URL.Query().Get("page"); raw != "" {
		if n, err := strconv.Atoi(raw); err != nil || n < 1 || n > 100000 {
			fields["page"] = "must be a whole number from 1"
		} else {
			page = n
		}
	}
	if raw := r.URL.Query().Get("page_size"); raw != "" {
		if n, err := strconv.Atoi(raw); err != nil || n < 1 || n > MaxPageSize {
			fields["page_size"] = "must be a whole number between 1 and " + strconv.Itoa(MaxPageSize)
		} else {
			size = n
		}
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len([]rune(q)) > 200 {
		fields["q"] = "must be at most 200 characters"
	}
	if len(fields) > 0 {
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeValidationFailed, "Some fields are not valid.", fields)
		return
	}
	rows, total, err := h.search(r.Context(), q, size, (page-1)*size)
	if err != nil {
		httpx.WriteInternalError(w, r, h.logger, err)
		return
	}
	items := make([]accountView, 0, len(rows))
	for _, row := range rows {
		p, status, err := h.lookup(r.Context(), row.ID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			httpx.WriteInternalError(w, r, h.logger, err)
			return
		}
		items = append(items, view(p, status))
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "page": page, "page_size": size, "total": total})
}

// Account handles GET /v1/admin/assisted/{userId}: who the account is and
// who it may list for.
func (h *Handler) Account(w http.ResponseWriter, r *http.Request) {
	p, status, ok := h.load(w, r)
	if !ok {
		return
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"account": view(p, status)})
}

// recorder keeps the status and, for a created listing, the start of the body.
type recorder struct {
	http.ResponseWriter
	status int
	keep   bool
	body   bytes.Buffer
}

const keptBody = 64 << 10

func (w *recorder) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *recorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.keep && w.body.Len() < keptBody {
		w.body.Write(b[:min(len(b), keptBody-w.body.Len())])
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *recorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func mutating(method string) bool {
	return method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
}

// As is the middleware of /v1/admin/assisted/{userId}/...: the routes under
// it run as the account, and every change that succeeds is audited. Mount it
// after auth.RequirePlatformRole(Roles()...).
func (h *Handler) As(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		admin := auth.FromContext(r.Context())
		if admin == nil {
			httpx.WriteError(w, r, http.StatusUnauthorized, httpx.CodeUnauthenticated, "Sign in to continue.", nil)
			return
		}
		target, status, ok := h.load(w, r)
		if !ok {
			return
		}
		if code, message := refusal(target, status); code != "" {
			st := http.StatusConflict
			if code == CodeAccountIsAdmin {
				st = http.StatusForbidden
			}
			httpx.WriteError(w, r, st, code, message, nil)
			return
		}
		target.Via = admin.Via
		target.AssistedBy = &auth.Assistant{UserID: admin.UserID, Name: admin.Name}
		private(w)
		rec := &recorder{ResponseWriter: w, keep: r.Method == http.MethodPost}
		next.ServeHTTP(rec, r.WithContext(auth.WithPrincipal(r.Context(), target)))
		if mutating(r.Method) && rec.status >= 200 && rec.status < 300 {
			h.record(r, admin, target, rec)
		}
	})
}

// operation names the change from the route, e.g. "POST /listings/{id}/submit".
func operation(r *http.Request) string {
	pattern := chi.RouteContext(r.Context()).RoutePattern()
	if i := strings.Index(pattern, "/{userId}"); i >= 0 {
		pattern = pattern[i+len("/{userId}"):]
	}
	return r.Method + " " + strings.TrimSuffix(pattern, "/")
}

func (h *Handler) record(r *http.Request, admin, target *auth.Principal, rec *recorder) {
	after := map[string]any{"operation": operation(r)}
	if id := chi.URLParam(r, "id"); id != "" {
		after["listing_id"] = id
	} else if rec.keep {
		// A created listing: its ID is in the answer.
		var created struct {
			Listing struct {
				ID string `json:"id"`
			} `json:"listing"`
		}
		if json.Unmarshal(rec.body.Bytes(), &created) == nil && created.Listing.ID != "" {
			after["listing_id"] = created.Listing.ID
		}
	}
	label := target.Name
	if label == "" {
		label = target.Email
	}
	e := adminaudit.New(admin.UserID, admin.Name, adminaudit.ActionListingAssisted, adminaudit.TargetUser, target.UserID.String(), label, "", nil, after, h.now())
	ctx := context.WithoutCancel(r.Context())
	if h.logger != nil {
		h.logger.LogAttrs(ctx, slog.LevelInfo, "audit", slog.Bool("audit", true), slog.String("event", "listing.assisted"),
			slog.String("actor_user_id", admin.UserID.String()), slog.String("account_user_id", target.UserID.String()),
			slog.String("operation", after["operation"].(string)))
	}
	if h.audit == nil {
		return
	}
	if err := h.audit.Record(ctx, e); err != nil && h.logger != nil {
		h.logger.ErrorContext(ctx, "assisted change could not be written to the audit trail", slog.String("error", err.Error()))
	}
}
