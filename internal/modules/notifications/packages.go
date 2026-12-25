package notifications

import (
	"context"
	"encoding/json"
	"fmt"

	"rightproperty365.com/backend/internal/modules/packages"
	"rightproperty365.com/backend/internal/platform/mail"
	"rightproperty365.com/backend/internal/platform/outbox"
)

// Over-quota grace (API 0.74.0): the account's owners are told when the
// grace starts (with the date) and when listings are hidden. To an
// organisation's owners and managers, or to the direct owner.
func (h *Handlers) overQuotaNotes(ctx context.Context, ev outbox.Event, add func(template, recipient string, to Person, d mail.Data) error) error {
	var p packages.OverQuotaPayload
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		return outbox.Permanent(fmt.Errorf("notifications: unreadable %s payload: %w", ev.Type, err))
	}
	var people []Person
	var err error
	if p.AccountKind == packages.KindOrganisation {
		people, err = h.source.Recipients(ctx, nil, &p.AccountID)
	} else {
		people, err = h.source.Recipients(ctx, &p.AccountID, nil)
	}
	if err != nil {
		return err
	}
	template := "package-over-limit"
	if ev.Type == packages.EventOverQuotaEnforced {
		template = "package-listings-hidden"
	}
	// PlanName: the package; Days: its limit; MatchTotal: how many are over
	// (or were hidden); ExpiresOn: the end of the grace.
	d := mail.Data{Path: PathMyListings, PlanName: p.PackageName, Days: p.Limit, MatchTotal: p.OverBy, ExpiresOn: p.GraceEndsAt, When: occurredAt(ev)}
	for _, person := range people {
		d := d
		d.Name = person.Name
		if err := add(template, recipientKey(person), person, d); err != nil {
			return err
		}
	}
	return nil
}
