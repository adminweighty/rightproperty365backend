package listings

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/platform/auth"
)

// Automatic approval (LISTING_AUTO_APPROVE, API 0.65.0).
//
// With it on, a listing sent for review, the changes to a published listing
// and a relist are approved at once, by the system, exactly as a reviewer's
// approval would: the same status, publication cycle, package check, search
// index event and LISTING_APPROVED event (so the advertiser's notice and
// the new-listing notice are sent). Two things differ:
//
//   - The timeline says SYSTEM approved it, not a person.
//   - reviewed_at and reviewed_by are left alone: the "reviewed by
//     RightProperty365" mark is only ever earned by a person's review.
//
// When the approval cannot be saved (the advertiser's package is full, or
// the listing changed meanwhile) the listing stays waiting for review, as if
// automatic approval were off, and a reviewer can still decide.

// SetAutoApprove switches automatic approval on or off.
func (mg *Manager) SetAutoApprove(on bool) { mg.autoApprove = on }

// approveAutomatically approves the listing's waiting review, when automatic
// approval is on. p is who sent it for review (the audit line names them).
func (mg *Manager) approveAutomatically(ctx context.Context, p *auth.Principal, id uuid.UUID) {
	if !mg.autoApprove {
		return
	}
	m, err := mg.store.Managed(ctx, id)
	if err != nil {
		mg.warnAuto(ctx, id, err)
		return
	}
	kind := m.ReviewKind()
	if kind == "" {
		return
	}
	now := mg.clock()
	expect := m.UpdatedAt
	from := m.Status
	ch := Change{}
	if kind == ReviewKindNew {
		approved := reviewEvent(EventListingApproved, m, kind, "", now)
		if !m.PublishedAt.IsZero() {
			approved = relistApproval(m, now)
			ch.MinRelistNo = 1
		}
		m.Status, m.PublishedAt, m.ExpiresAt = StatusPublished, now, now.Add(PublicationPeriod)
		m.ReviewReason, m.Revision = "", nil
		ch.NewCycle = true
		ch.Quota = quotaCheck(m, now)
		ch.Events = []ChangeEvent{indexEvent(EventListingPublished, m.ID), approved}
	} else {
		mergeRevision(&m)
		ch.Events = []ChangeEvent{indexEvent(EventListingUpdated, m.ID), reviewEvent(EventListingApproved, m, kind, "", now)}
	}
	for i := range m.AllPhotos {
		if m.AllPhotos[i].ApprovedAt == nil {
			m.AllPhotos[i].ApprovedAt = &now
		}
	}
	ch.Entry = &TimelineEntry{ID: uuid.New(), ListingID: m.ID, ActorKind: ActorSystem, Action: ActionApproved,
		FromStatus: from, ToStatus: m.Status, ReviewKind: kind, CreatedAt: now}
	m.UpdatedAt = now
	if err := mg.save(ctx, m, expect, ch); err != nil {
		mg.warnAuto(ctx, id, err)
		return
	}
	mg.audit(ctx, "listing.auto_approved", p, m.ID, slog.String("review_kind", kind))
}

func (mg *Manager) warnAuto(ctx context.Context, id uuid.UUID, err error) {
	if mg.logger != nil {
		mg.logger.WarnContext(ctx, "automatic approval not applied: the listing waits for a reviewer",
			slog.String("listing_id", id.String()), slog.String("error", err.Error()))
	}
}
