package inapp

import (
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/platform/auth"
	"rightproperty365.com/backend/internal/platform/httpx"
)

// BroadcastRoles may read and send announcements: support may not.
func BroadcastRoles() []string {
	return []string{auth.PlatformSuperAdmin, auth.PlatformAdmin}
}

type broadcastView struct {
	ID            uuid.UUID  `json:"id"`
	Title         string     `json:"title"`
	Body          string     `json:"body"`
	Link          string     `json:"link"`
	Status        string     `json:"status"`
	CreatedByName string     `json:"created_by_name"`
	CreatedAt     time.Time  `json:"created_at"`
	Recipients    int        `json:"recipients"`
	SentAt        *time.Time `json:"sent_at"`
}

func viewBroadcast(b Broadcast) broadcastView {
	return broadcastView{ID: b.ID, Title: b.Title, Body: b.Body, Link: b.Link, Status: b.Status, CreatedByName: b.CreatedByName,
		CreatedAt: b.CreatedAt, Recipients: b.Recipients, SentAt: b.SentAt}
}

// ListBroadcasts serves GET /v1/admin/notifications/broadcasts?page=.
func (h *Handler) ListBroadcasts(w http.ResponseWriter, r *http.Request) {
	page := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100000 {
			h.fail(w, r, &ValidationError{Fields: map[string]string{"page": "must be an integer of at least 1"}})
			return
		}
		page = n
	}
	res, err := h.svc.Broadcasts(r.Context(), page)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	items := make([]broadcastView, 0, len(res.Items))
	for _, b := range res.Items {
		items = append(items, viewBroadcast(b))
	}
	provider := h.svc.PushProvider()
	private(w)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "page": res.Page, "page_size": PageSize, "total": res.Total,
		"push_enabled": provider != "disabled", "limits": map[string]int{"title": MaxTitleRunes, "body": MaxBodyRunes, "link": MaxLinkLength}})
}

// CreateBroadcast serves POST /v1/admin/notifications/broadcasts.
func (h *Handler) CreateBroadcast(w http.ResponseWriter, r *http.Request) {
	p := h.principal(w, r)
	if p == nil {
		return
	}
	var in struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		Link  string `json:"link"`
	}
	if !httpx.DecodeJSON(w, r, &in) {
		return
	}
	b, err := h.svc.Announce(r.Context(), p.UserID, p.Name, BroadcastInput{Title: in.Title, Body: in.Body, Link: in.Link})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	httpx.WriteJSON(w, http.StatusCreated, viewBroadcast(b))
}
