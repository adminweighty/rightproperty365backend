package identity

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/platform/httpx"
)

// The person's own analytics choice (API 0.80.0, FR-003 / FR-036): whether
// their visits may be counted in the listing statistics. It is stored on the
// account so that it follows them to every browser and to the app. An account
// that never chose has none: the client's own setting decides, and Do Not
// Track and Global Privacy Control always win over ALLOWED.
const (
	AnalyticsAllowed = "ALLOWED"
	AnalyticsRefused = "REFUSED"

	msgAnalyticsChoice = "Choose whether your visits may be counted: ALLOWED or REFUSED."
)

// AnalyticsChoiceStore stores the choice.
type AnalyticsChoiceStore interface {
	// SetAnalyticsChoice stores the choice and when it was made. The same
	// choice again keeps the earlier time. ErrNotFound when the user does not
	// exist.
	SetAnalyticsChoice(ctx context.Context, userID uuid.UUID, choice string, at time.Time) error
}

// AnalyticsChoiceView is the choice as the API shows it (in /v1/me, the
// sign-in answers and /v1/me/analytics-choice). Both are null for an account
// that never chose.
type AnalyticsChoiceView struct {
	Choice    *string    `json:"choice"`
	UpdatedAt *time.Time `json:"updated_at"`
}

func (u User) analyticsChoiceView() AnalyticsChoiceView {
	if u.AnalyticsChoice == "" {
		return AnalyticsChoiceView{}
	}
	choice := u.AnalyticsChoice
	return AnalyticsChoiceView{Choice: &choice, UpdatedAt: u.AnalyticsChoiceAt}
}

// SetAnalyticsChoice validates and stores the choice and returns the user.
func (s *Service) SetAnalyticsChoice(ctx context.Context, userID uuid.UUID, choice string) (User, error) {
	if choice != AnalyticsAllowed && choice != AnalyticsRefused {
		return User{}, &ValidationError{Fields: map[string]string{"choice": msgAnalyticsChoice}}
	}
	if err := s.store.SetAnalyticsChoice(ctx, userID, choice, s.clock()); err != nil {
		return User{}, err
	}
	return s.User(ctx, userID)
}

// AnalyticsChoice serves GET /v1/me/analytics-choice.
func (h *Handler) AnalyticsChoice(w http.ResponseWriter, r *http.Request) {
	p := h.signedIn(w, r)
	if p == nil {
		return
	}
	user, err := h.svc.User(r.Context(), p.UserID)
	if err != nil {
		httpx.WriteInternalError(w, r, h.logger, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, user.analyticsChoiceView())
}

// SetAnalyticsChoice serves PUT /v1/me/analytics-choice.
func (h *Handler) SetAnalyticsChoice(w http.ResponseWriter, r *http.Request) {
	p := h.signedIn(w, r)
	if p == nil {
		return
	}
	var body struct {
		Choice json.RawMessage `json:"choice"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	var choice string
	if len(body.Choice) == 0 || json.Unmarshal(body.Choice, &choice) != nil {
		h.fail(w, r, &ValidationError{Fields: map[string]string{"choice": msgAnalyticsChoice}})
		return
	}
	user, err := h.svc.SetAnalyticsChoice(r.Context(), p.UserID, choice)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, user.analyticsChoiceView())
}
