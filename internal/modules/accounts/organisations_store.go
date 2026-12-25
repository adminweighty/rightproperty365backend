package accounts

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rightproperty365.com/backend/internal/modules/listings"
	"rightproperty365.com/backend/internal/platform/adminaudit"
)

// Postgres.

const organisationColumns = `
	o.id, o.name, o.kind, COALESCE(mk.code, ''), o.status, o.created_at,
	(SELECT count(*) FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.organisation_id = o.id AND m.status = 'ACTIVE' AND u.status = 'ACTIVE'),
	(SELECT count(*) FROM listings l WHERE l.organisation_id = o.id AND l.status = 'PUBLISHED' AND l.expires_at > now()),
	(SELECT count(*) FROM directory_profiles p WHERE p.organisation_id = o.id AND p.status = 'ACTIVE' AND p.verified),
	o.suspended_at, COALESCE(o.suspension_reason, ''), COALESCE(su.full_name, '')
	FROM organisations o LEFT JOIN markets mk ON mk.id = o.market_id LEFT JOIN users su ON su.id = o.suspended_by `

func scanOrganisation(row pgx.Row) (Organisation, error) {
	var o Organisation
	err := row.Scan(&o.ID, &o.Name, &o.Kind, &o.MarketCode, &o.Status, &o.CreatedAt, &o.Members, &o.LiveListings, &o.PublicProfiles,
		&o.SuspendedAt, &o.SuspensionReason, &o.SuspendedBy)
	return o, err
}

var organisationLike = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// SearchOrganisations implements OrganisationStore.
func (s *PostgresStore) SearchOrganisations(ctx context.Context, f OrganisationFilter) ([]Organisation, int, error) {
	where := `WHERE ($1 = '' OR o.name ILIKE '%' || $1 || '%') AND ($2 = '' OR o.status = $2) AND ($3 = '' OR o.kind = $3) AND ($4 = '' OR mk.code = $4)`
	args := []any{organisationLike.Replace(f.Q), f.Status, f.Kind, f.Market}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM organisations o LEFT JOIN markets mk ON mk.id = o.market_id `+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count organisations: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+organisationColumns+where+` ORDER BY lower(o.name), o.id LIMIT $5 OFFSET $6`, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list organisations: %w", err)
	}
	defer rows.Close()
	var out []Organisation
	for rows.Next() {
		o, err := scanOrganisation(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, o)
	}
	return out, total, rows.Err()
}

type organisationQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func loadOrganisation(ctx context.Context, q organisationQuerier, id uuid.UUID) (Organisation, error) {
	o, err := scanOrganisation(q.QueryRow(ctx, `SELECT `+organisationColumns+`WHERE o.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Organisation{}, ErrOrganisationNotFound
	}
	if err != nil {
		return Organisation{}, fmt.Errorf("load organisation: %w", err)
	}
	return o, nil
}

// Organisation implements OrganisationStore.
func (s *PostgresStore) Organisation(ctx context.Context, id uuid.UUID) (Organisation, error) {
	return loadOrganisation(ctx, s.pool, id)
}

// changeOrganisation moves the organisation from one status to the other
// inside one transaction, with the audit record.
func (s *PostgresStore) changeOrganisation(ctx context.Context, c OrganisationChange, from string, apply func(tx pgx.Tx) error) (Organisation, error) {
	var out Organisation
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM organisations WHERE id = $1 FOR UPDATE`, c.OrganisationID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOrganisationNotFound
		}
		if err != nil {
			return fmt.Errorf("lock organisation: %w", err)
		}
		if status != from {
			return ErrOrganisationState
		}
		if err := apply(tx); err != nil {
			return err
		}
		// The listings stay as they are: the public rule reads the
		// organisation's status. The search index is told about each.
		if _, err := listings.RefreshOrganisationListingsTx(ctx, tx, c.OrganisationID, c.At); err != nil {
			return err
		}
		if err := adminaudit.Insert(ctx, tx, c.Audit); err != nil {
			return err
		}
		out, err = loadOrganisation(ctx, tx, c.OrganisationID)
		return err
	})
	return out, err
}

// SuspendOrganisation implements OrganisationStore.
func (s *PostgresStore) SuspendOrganisation(ctx context.Context, c OrganisationChange) (Organisation, error) {
	return s.changeOrganisation(ctx, c, OrganisationActive, func(tx pgx.Tx) error {
		var by *uuid.UUID
		if c.Actor.UserID != uuid.Nil {
			by = &c.Actor.UserID
		}
		if _, err := tx.Exec(ctx, `
			UPDATE organisations SET status = 'SUSPENDED', suspended_at = $2, suspension_reason = $3, suspended_by = $4, updated_at = $2
			WHERE id = $1`, c.OrganisationID, c.At, c.Reason, by); err != nil {
			return fmt.Errorf("suspend organisation: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE directory_profiles SET status = 'SUSPENDED', suspended_with_organisation = true, updated_at = $2
			WHERE organisation_id = $1 AND status = 'ACTIVE'`, c.OrganisationID, c.At); err != nil {
			return fmt.Errorf("hide the organisation's profiles: %w", err)
		}
		return nil
	})
}

// ReinstateOrganisation implements OrganisationStore.
func (s *PostgresStore) ReinstateOrganisation(ctx context.Context, c OrganisationChange) (Organisation, error) {
	return s.changeOrganisation(ctx, c, OrganisationSuspended, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE organisations SET status = 'ACTIVE', suspended_at = NULL, suspension_reason = NULL, suspended_by = NULL, updated_at = $2
			WHERE id = $1`, c.OrganisationID, c.At); err != nil {
			return fmt.Errorf("reinstate organisation: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE directory_profiles SET status = 'ACTIVE', suspended_with_organisation = false, updated_at = $2
			WHERE organisation_id = $1 AND suspended_with_organisation`, c.OrganisationID, c.At); err != nil {
			return fmt.Errorf("publish the organisation's profiles: %w", err)
		}
		return nil
	})
}

// Memory.

func (s *MemoryStore) organisationOf(id uuid.UUID) (Organisation, bool) {
	o, ok := s.deps.Identity.Organisation(id)
	if !ok {
		return Organisation{}, false
	}
	out := Organisation{ID: o.ID, Name: o.Name, Kind: o.Kind, MarketCode: o.MarketCode, Status: o.Status, CreatedAt: o.CreatedAt,
		Members: s.deps.Identity.ActiveMemberCount(id), SuspendedAt: o.SuspendedAt, SuspensionReason: o.SuspensionReason, SuspendedBy: o.SuspendedBy}
	if out.Status == "" {
		out.Status = OrganisationActive
	}
	if s.deps.Listings != nil {
		out.LiveListings = s.deps.Listings.OrganisationLiveListings(id, s.deps.Now())
	}
	if s.deps.Directory != nil {
		out.PublicProfiles = s.deps.Directory.PublicProfilesOf(id)
	}
	return out, true
}

// SearchOrganisations implements OrganisationStore.
func (s *MemoryStore) SearchOrganisations(_ context.Context, f OrganisationFilter) ([]Organisation, int, error) {
	q := strings.ToLower(f.Q)
	var found []Organisation
	for _, raw := range s.deps.Identity.Organisations() {
		o, _ := s.organisationOf(raw.ID)
		if (q != "" && !strings.Contains(strings.ToLower(o.Name), q)) || (f.Status != "" && o.Status != f.Status) ||
			(f.Kind != "" && o.Kind != f.Kind) || (f.Market != "" && o.MarketCode != f.Market) {
			continue
		}
		found = append(found, o)
	}
	sort.Slice(found, func(i, j int) bool {
		a, b := strings.ToLower(found[i].Name), strings.ToLower(found[j].Name)
		if a != b {
			return a < b
		}
		return found[i].ID.String() < found[j].ID.String()
	})
	total := len(found)
	if f.Offset >= total {
		return nil, total, nil
	}
	end := min(total, f.Offset+f.Limit)
	return found[f.Offset:end], total, nil
}

// Organisation implements OrganisationStore.
func (s *MemoryStore) Organisation(_ context.Context, id uuid.UUID) (Organisation, error) {
	o, ok := s.organisationOf(id)
	if !ok {
		return Organisation{}, ErrOrganisationNotFound
	}
	return o, nil
}

// SuspendOrganisation implements OrganisationStore.
func (s *MemoryStore) SuspendOrganisation(ctx context.Context, c OrganisationChange) (Organisation, error) {
	o, err := s.Organisation(ctx, c.OrganisationID)
	if err != nil {
		return Organisation{}, err
	}
	if o.Status != OrganisationActive {
		return Organisation{}, ErrOrganisationState
	}
	raw, _ := s.deps.Identity.Organisation(c.OrganisationID)
	at := c.At
	raw.Status, raw.SuspendedAt, raw.SuspensionReason, raw.SuspendedBy = OrganisationSuspended, &at, c.Reason, c.Actor.Name
	if s.deps.Directory != nil {
		raw.SuspendedProfiles = s.deps.Directory.SuspendProfilesOf(c.OrganisationID, c.At)
	}
	s.deps.Identity.PutOrganisation(raw)
	if s.deps.Listings != nil {
		s.deps.Listings.RefreshOrganisationListings(c.OrganisationID, c.At)
	}
	s.deps.Audit.Append(c.Audit)
	return s.Organisation(ctx, c.OrganisationID)
}

// ReinstateOrganisation implements OrganisationStore.
func (s *MemoryStore) ReinstateOrganisation(ctx context.Context, c OrganisationChange) (Organisation, error) {
	o, err := s.Organisation(ctx, c.OrganisationID)
	if err != nil {
		return Organisation{}, err
	}
	if o.Status != OrganisationSuspended {
		return Organisation{}, ErrOrganisationState
	}
	raw, _ := s.deps.Identity.Organisation(c.OrganisationID)
	if s.deps.Directory != nil {
		s.deps.Directory.RestoreProfiles(raw.SuspendedProfiles, c.At)
	}
	raw.Status, raw.SuspendedAt, raw.SuspensionReason, raw.SuspendedBy, raw.SuspendedProfiles = OrganisationActive, nil, "", "", nil
	s.deps.Identity.PutOrganisation(raw)
	if s.deps.Listings != nil {
		s.deps.Listings.RefreshOrganisationListings(c.OrganisationID, c.At)
	}
	s.deps.Audit.Append(c.Audit)
	return s.Organisation(ctx, c.OrganisationID)
}
