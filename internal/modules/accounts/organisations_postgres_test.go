package accounts

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/platform/adminaudit"
)

func TestPostgresOrganisationSuspension(t *testing.T) {
	pool := openTestDatabase(t)
	ctx := context.Background()
	s := NewPostgresStore(pool)
	now := time.Now().UTC().Truncate(time.Microsecond)
	org, own, hidden := uuid.New(), uuid.New(), uuid.New()
	name := "Suspension Agency " + org.String()[:8]
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM directory_profiles WHERE organisation_id = $1`, org)
		_, _ = pool.Exec(context.Background(), `DELETE FROM organisations WHERE id = $1`, org)
	})
	if _, err := pool.Exec(ctx, `INSERT INTO organisations (id, market_id, name, kind, status) SELECT $1, id, $2, 'AGENCY', 'ACTIVE' FROM markets WHERE code = 'ZW'`, org, name); err != nil {
		t.Fatal(err)
	}
	for _, p := range []struct {
		id     uuid.UUID
		status string
	}{{own, "ACTIVE"}, {hidden, "PENDING_VERIFICATION"}} {
		if _, err := pool.Exec(ctx, `INSERT INTO directory_profiles (id, kind, slug, name, market_id, organisation_id, status, verified)
			SELECT $1, 'agencies', $2, $3, market_id, $4, $5, true FROM organisations WHERE id = $4`, p.id, "suspension-"+p.id.String()[:8], name, org, p.status); err != nil {
			t.Fatal(err)
		}
	}
	status := func(id uuid.UUID) string {
		t.Helper()
		var st string
		if err := pool.QueryRow(ctx, `SELECT status FROM directory_profiles WHERE id = $1`, id).Scan(&st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	change := func(action, reason string) OrganisationChange {
		return OrganisationChange{OrganisationID: org, Reason: reason, At: now,
			Audit: adminaudit.New(uuid.Nil, "Tester", action, adminaudit.TargetOrganisation, org.String(), name, reason, nil, nil, now)}
	}

	list, total, err := s.SearchOrganisations(ctx, OrganisationFilter{Q: name, Status: OrganisationActive, Kind: "AGENCY", Market: "ZW", Limit: 5})
	if err != nil || total != 1 || len(list) != 1 || list[0].PublicProfiles != 1 {
		t.Fatalf("search: %+v %d %v", list, total, err)
	}
	if _, err := s.Organisation(ctx, uuid.New()); !errors.Is(err, ErrOrganisationNotFound) {
		t.Fatalf("unknown organisation: %v", err)
	}
	if _, err := s.ReinstateOrganisation(ctx, change(adminaudit.ActionOrganisationReinstated, "")); !errors.Is(err, ErrOrganisationState) {
		t.Fatalf("reinstating an active organisation: %v", err)
	}

	o, err := s.SuspendOrganisation(ctx, change(adminaudit.ActionOrganisationSuspended, "Fake listings"))
	if err != nil || o.Status != OrganisationSuspended || o.SuspensionReason != "Fake listings" || o.SuspendedAt == nil || o.PublicProfiles != 0 {
		t.Fatalf("suspend: %+v %v", o, err)
	}
	if status(own) != "SUSPENDED" || status(hidden) != "PENDING_VERIFICATION" {
		t.Fatalf("profiles after suspending: %s %s", status(own), status(hidden))
	}
	if _, err := s.SuspendOrganisation(ctx, change(adminaudit.ActionOrganisationSuspended, "Again")); !errors.Is(err, ErrOrganisationState) {
		t.Fatalf("suspending twice: %v", err)
	}

	o, err = s.ReinstateOrganisation(ctx, change(adminaudit.ActionOrganisationReinstated, "Cleared"))
	if err != nil || o.Status != OrganisationActive || o.SuspendedAt != nil || o.SuspensionReason != "" || o.PublicProfiles != 1 {
		t.Fatalf("reinstate: %+v %v", o, err)
	}
	// Only what the suspension hid comes back.
	if status(own) != "ACTIVE" || status(hidden) != "PENDING_VERIFICATION" {
		t.Fatalf("profiles after reinstating: %s %s", status(own), status(hidden))
	}
}
