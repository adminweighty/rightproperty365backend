package packages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Over-quota grace (API 0.74.0, FR-008).
//
// A go-live is refused at the limit (EnforceTx), so an account is over its
// limit only when the limit dropped: its package ended or was replaced by a
// smaller one. From the sweep that first sees it, the account has a grace
// period (GraceDays, PACKAGE_GRACE_DAYS) and its owners are told the date.
// When the grace ends and it is still over, the listings over the limit
// leave public view: paused ones first, then the ones published longest
// ago. Nothing is deleted. They come back, newest first, as soon as there is
// room (a listing archived or expired, or a larger package). The owners are
// told at the start and when listings are hidden.

// DefaultGraceDays is the grace period when PACKAGE_GRACE_DAYS is not set.
const DefaultGraceDays = 14

// OverQuotaSweepInterval is how often the worker runs SweepOverQuota.
const OverQuotaSweepInterval = time.Hour

// Outbox events of the sweep (aggregate: the account).
const (
	EventOverQuotaStarted   = "PACKAGE_OVER_QUOTA_STARTED"
	EventOverQuotaEnforced  = "PACKAGE_OVER_QUOTA_ENFORCED"
	AggregateListingAccount = "listing_account"
)

// OverQuotaEventTypes lists the sweep's events (the notification worker's).
func OverQuotaEventTypes() []string { return []string{EventOverQuotaStarted, EventOverQuotaEnforced} }

// OverQuotaPayload is the payload of both events.
type OverQuotaPayload struct {
	AccountKind string    `json:"account_kind"`
	AccountID   uuid.UUID `json:"account_id"`
	Market      string    `json:"market"`
	PackageName string    `json:"package_name"`
	Limit       int       `json:"limit"`
	// Live is how many listings counted when the event was written.
	Live int `json:"live"`
	// OverBy is how many are over the limit (STARTED) or were hidden (ENFORCED).
	OverBy      int       `json:"over_by"`
	GraceEndsAt time.Time `json:"grace_ends_at"`
}

// OverQuotaState is an account's grace in one market.
type OverQuotaState struct {
	Since       time.Time
	GraceEndsAt time.Time
	EnforcedAt  *time.Time
	// Hidden is how many of its listings are hidden now.
	Hidden int
}

// OverQuotaReader is the optional part of Store behind the usage view.
type OverQuotaReader interface {
	OverQuotaState(ctx context.Context, acct Account, market string, now time.Time) (OverQuotaState, bool, error)
}

// OverQuotaResult counts what one sweep did.
type OverQuotaResult struct {
	Accounts, Started, Enforced, Hidden, Restored, Cleared int
}

// ListingIndexEvent is the outbox event written for each listing hidden or
// restored, so the search index follows (the listings module's
// EventListingUpdated and AggregateListing; packages cannot import it).
type ListingIndexEvent struct{ Type, Aggregate string }

func ownerCondition(acct Account) string {
	if acct.Kind == KindDirectOwner {
		return `l.organisation_id IS NULL AND l.seller_user_id = $1`
	}
	return `l.organisation_id = $1`
}

// quotaHidden is the SQL of "hidden for being over quota, in this publication".
const quotaHidden = `(l.quota_hidden_at IS NOT NULL AND (l.published_at IS NULL OR l.quota_hidden_at >= l.published_at))`

// OverQuotaState implements OverQuotaReader.
func (s *PostgresStore) OverQuotaState(ctx context.Context, acct Account, market string, now time.Time) (OverQuotaState, bool, error) {
	var st OverQuotaState
	err := s.pool.QueryRow(ctx, `SELECT since, grace_ends_at, enforced_at FROM package_over_quota
		WHERE account_kind = $1 AND account_id = $2 AND market_code = $3`, acct.Kind, acct.ID, market).Scan(&st.Since, &st.GraceEndsAt, &st.EnforcedAt)
	found := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return OverQuotaState{}, false, fmt.Errorf("read over-quota state: %w", err)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM listings l JOIN markets m ON m.id = l.market_id
		WHERE `+ownerCondition(acct)+` AND m.code = $2 AND l.status IN ('PUBLISHED', 'PAUSED') AND l.expires_at > $3 AND `+quotaHidden,
		acct.ID, market, now).Scan(&st.Hidden); err != nil {
		return OverQuotaState{}, false, fmt.Errorf("count hidden listings: %w", err)
	}
	return st, found || st.Hidden > 0, nil
}

// SweepOverQuota starts, enforces and ends the over-quota grace of every
// account with active listings. grace is the grace period; a negative one
// turns hiding off (grace starts are still not recorded, and listings that
// were hidden are restored when there is room).
func (s *PostgresStore) SweepOverQuota(ctx context.Context, now time.Time, grace time.Duration, index ListingIndexEvent) (OverQuotaResult, error) {
	var out OverQuotaResult
	type target struct {
		acct   Account
		market string
	}
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT CASE WHEN l.organisation_id IS NOT NULL THEN 'ORGANISATION' ELSE 'DIRECT_OWNER' END,
		       COALESCE(l.organisation_id, l.seller_user_id), m.code
		FROM listings l JOIN markets m ON m.id = l.market_id
		WHERE l.status IN ('PUBLISHED', 'PAUSED') AND l.expires_at > $1 AND COALESCE(l.organisation_id, l.seller_user_id) IS NOT NULL
		UNION
		SELECT account_kind, account_id, market_code FROM package_over_quota`, now)
	if err != nil {
		return out, fmt.Errorf("list listing accounts: %w", err)
	}
	targets, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (target, error) {
		var t target
		err := row.Scan(&t.acct.Kind, &t.acct.ID, &t.market)
		return t, err
	})
	if err != nil {
		return out, fmt.Errorf("list listing accounts: %w", err)
	}
	for _, t := range targets {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		err := s.inTx(ctx, func(tx pgx.Tx) error { return sweepAccount(ctx, tx, t.acct, t.market, now, grace, index, &out) })
		if err != nil {
			return out, fmt.Errorf("over-quota sweep of %s: %w", t.acct.key(t.market), err)
		}
		out.Accounts++
	}
	return out, nil
}

func listingIDs(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// setHidden hides (at set) or restores (at nil) the listings and tells the
// search index about each.
func setHidden(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, at *time.Time, now time.Time, index ListingIndexEvent) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE listings SET quota_hidden_at = $2, updated_at = $3 WHERE id = ANY($1)`, ids, at, now); err != nil {
		return fmt.Errorf("mark listings: %w", err)
	}
	if index.Type == "" {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, event_type, aggregate_type, aggregate_id, payload, created_at, available_at)
		SELECT gen_random_uuid(), $2, $3, x, jsonb_build_object('listing_id', x), $4, $4 FROM unnest($1::uuid[]) x`,
		ids, index.Type, index.Aggregate, now); err != nil {
		return fmt.Errorf("queue index events: %w", err)
	}
	return nil
}

func emitOverQuota(ctx context.Context, tx pgx.Tx, eventType string, p OverQuotaPayload, now time.Time) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, event_type, aggregate_type, aggregate_id, payload, created_at, available_at)
		VALUES ($1, $2, $3, $4, $5, $6, $6)`, uuid.New(), eventType, AggregateListingAccount, p.AccountID, raw, now); err != nil {
		return fmt.Errorf("queue %s: %w", eventType, err)
	}
	return nil
}

func sweepAccount(ctx context.Context, tx pgx.Tx, acct Account, market string, now time.Time, grace time.Duration, index ListingIndexEvent, out *OverQuotaResult) error {
	if err := lockAccount(ctx, tx, acct, market); err != nil {
		return err
	}
	r, err := resolve(ctx, tx, acct, market, Day(now))
	if err != nil {
		return err
	}
	owner := ownerCondition(acct)
	active := ` FROM listings l JOIN markets m ON m.id = l.market_id WHERE ` + owner + ` AND m.code = $2 AND l.status IN ('PUBLISHED', 'PAUSED') AND l.expires_at > $3`
	// A mark left on a listing that is no longer active, or was published
	// again since, means nothing: clear it so it cannot linger.
	if _, err := tx.Exec(ctx, `UPDATE listings l SET quota_hidden_at = NULL FROM markets m
		WHERE m.id = l.market_id AND `+owner+` AND m.code = $2 AND l.quota_hidden_at IS NOT NULL
		  AND NOT (l.status IN ('PUBLISHED', 'PAUSED') AND l.expires_at > $3 AND `+quotaHidden+`)`, acct.ID, market, now); err != nil {
		return fmt.Errorf("clear stale marks: %w", err)
	}
	// Counted, newest go-live last to be hidden: paused first, then oldest.
	counted, err := listingIDs(ctx, tx, `SELECT l.id`+active+` AND NOT `+quotaHidden+`
		ORDER BY (l.status = 'PAUSED') DESC, l.published_at NULLS FIRST, l.id`, acct.ID, market, now)
	if err != nil {
		return fmt.Errorf("list counted listings: %w", err)
	}
	hidden, err := listingIDs(ctx, tx, `SELECT l.id`+active+` AND `+quotaHidden+`
		ORDER BY (l.status = 'PAUSED'), l.published_at DESC NULLS LAST, l.id`, acct.ID, market, now)
	if err != nil {
		return fmt.Errorf("list hidden listings: %w", err)
	}
	var st OverQuotaState
	err = tx.QueryRow(ctx, `SELECT since, grace_ends_at, enforced_at FROM package_over_quota
		WHERE account_kind = $1 AND account_id = $2 AND market_code = $3 FOR UPDATE`, acct.Kind, acct.ID, market).Scan(&st.Since, &st.GraceEndsAt, &st.EnforcedAt)
	have := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read over-quota state: %w", err)
	}
	clear := func() error {
		if !have {
			return nil
		}
		out.Cleared++
		_, err := tx.Exec(ctx, `DELETE FROM package_over_quota WHERE account_kind = $1 AND account_id = $2 AND market_code = $3`, acct.Kind, acct.ID, market)
		return err
	}

	unlimited := r.Package == nil || r.Package.Unlimited
	limit := 0
	if !unlimited {
		limit = r.Package.ListingLimit
	}
	if unlimited || len(counted) <= limit {
		// Within the limit: bring hidden listings back while there is room.
		room := len(hidden)
		if !unlimited {
			room = min(room, limit-len(counted))
		}
		if room > 0 {
			if err := setHidden(ctx, tx, hidden[:room], nil, now, index); err != nil {
				return err
			}
			out.Restored += room
		}
		if room == len(hidden) {
			return clear()
		}
		return nil
	}

	over := len(counted) - limit
	payload := OverQuotaPayload{AccountKind: acct.Kind, AccountID: acct.ID, Market: market, PackageName: r.Package.Name, Limit: limit, Live: len(counted), OverBy: over}
	if grace < 0 {
		return nil // hiding is off: the old rule (live listings stay live)
	}
	if !have || st.EnforcedAt != nil {
		// Newly over (or over again after an earlier enforcement): the grace starts now.
		ends := now.Add(grace)
		if _, err := tx.Exec(ctx, `
			INSERT INTO package_over_quota (account_kind, account_id, market_code, since, grace_ends_at, enforced_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, NULL, $4)
			ON CONFLICT (account_kind, account_id, market_code) DO UPDATE SET since = $4, grace_ends_at = $5, enforced_at = NULL, updated_at = $4`,
			acct.Kind, acct.ID, market, now, ends); err != nil {
			return fmt.Errorf("start grace: %w", err)
		}
		payload.GraceEndsAt = ends
		out.Started++
		return emitOverQuota(ctx, tx, EventOverQuotaStarted, payload, now)
	}
	if now.Before(st.GraceEndsAt) {
		return nil
	}
	if err := setHidden(ctx, tx, counted[:over], &now, now, index); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE package_over_quota SET enforced_at = $4, updated_at = $4
		WHERE account_kind = $1 AND account_id = $2 AND market_code = $3`, acct.Kind, acct.ID, market, now); err != nil {
		return fmt.Errorf("record enforcement: %w", err)
	}
	payload.GraceEndsAt = st.GraceEndsAt
	out.Enforced++
	out.Hidden += over
	return emitOverQuota(ctx, tx, EventOverQuotaEnforced, payload, now)
}
