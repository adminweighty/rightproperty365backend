// Package adminaudit is the durable audit trail of what platform
// administrators do: suspending, reactivating and deleting accounts,
// managing subscription plans, deciding subscriptions, changing reference
// data, moderating reviews of service providers and managing listing
// packages and their assignments.
//
// The records are kept in admin_audit_events (migration 0024), written in
// the same transaction as the change they describe, and are immutable: a row
// only ever loses its actor's user ID (the name is kept). They are read by
// platform administrators through GET /v1/admin/audit and the account detail.
//
// A record never carries a password, a token or a document: the actor, the
// target named by its ID and a short label (a person's name, a plan name, an
// invoice number, a reference code), the administrator's reason, and the
// before / after values of what changed.
package adminaudit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Actions.
const (
	ActionUserSuspended        = "USER_SUSPENDED"
	ActionUserReactivated      = "USER_REACTIVATED"
	ActionUserDeleted          = "USER_DELETED"
	ActionUserSelfDeleted      = "USER_SELF_DELETED"
	ActionPlanCreated          = "PLAN_CREATED"
	ActionPlanUpdated          = "PLAN_UPDATED"
	ActionPlanRetired          = "PLAN_RETIRED"
	ActionSubscriptionApproved = "SUBSCRIPTION_APPROVED"
	ActionSubscriptionRejected = "SUBSCRIPTION_REJECTED"
	ActionSubscriptionCanceled = "SUBSCRIPTION_CANCELLED"
	ActionReferenceCreated     = "REFERENCE_ITEM_CREATED"
	ActionReferenceUpdated     = "REFERENCE_ITEM_UPDATED"
	ActionReferenceDeactivated = "REFERENCE_ITEM_DEACTIVATED"
	ActionReferenceReactivated = "REFERENCE_ITEM_REACTIVATED"
	// Review moderation (API 0.36.4): a review of a service provider
	// published, hidden or rejected, or its provider's reply removed.
	ActionReviewPublished    = "REVIEW_PUBLISHED"
	ActionReviewHidden       = "REVIEW_HIDDEN"
	ActionReviewRejected     = "REVIEW_REJECTED"
	ActionReviewReplyRemoved = "REVIEW_REPLY_REMOVED"
	// Listing packages (API 0.37.0): a package created, changed or deleted,
	// and a package assigned to (or ended for) a listing account.
	ActionPackageCreated         = "PACKAGE_CREATED"
	ActionPackageUpdated         = "PACKAGE_UPDATED"
	ActionPackageDeleted         = "PACKAGE_DELETED"
	ActionPackageAssigned        = "PACKAGE_ASSIGNED"
	ActionPackageAssignmentEnded = "PACKAGE_ASSIGNMENT_ENDED"
	// Administrator MFA (API 0.40.0): the actor is the administrator
	// themselves (target USER = own account) except for a reset, done by a
	// SUPER_ADMIN with a reason. CHALLENGE_LOCKED aggregates the failed
	// second-factor codes of one sign-in (written once, at the fifth).
	ActionAdminMFAEnrolled            = "ADMIN_MFA_ENROLLED"
	ActionAdminMFARecoveryCodeUsed    = "ADMIN_MFA_RECOVERY_CODE_USED"
	ActionAdminMFARecoveryRegenerated = "ADMIN_MFA_RECOVERY_CODES_REGENERATED"
	ActionAdminMFARemoved             = "ADMIN_MFA_REMOVED"
	ActionAdminMFAReset               = "ADMIN_MFA_RESET"
	ActionAdminMFAChallengeLocked     = "ADMIN_MFA_CHALLENGE_LOCKED"
	// ActionListingAssisted is one change an administrator made to an
	// account's listings on its behalf (API 0.69.0): the target is the
	// account, and the state after names the operation and the listing.
	ActionListingAssisted = "LISTING_ASSISTED"

	// An organisation was suspended with a reason, or reinstated (API 0.72.0).
	ActionOrganisationSuspended  = "ORGANISATION_SUSPENDED"
	ActionOrganisationReinstated = "ORGANISATION_REINSTATED"
)

// Target types.
const (
	TargetUser          = "USER"
	TargetPlan          = "SUBSCRIPTION_PLAN"
	TargetSubscription  = "SUBSCRIPTION"
	TargetReferenceItem = "REFERENCE_ITEM"
	// TargetProviderReview is one review of a service provider (labelled
	// with the provider's name).
	TargetProviderReview = "PROVIDER_REVIEW"
	// TargetListingPackage is a listing package (labelled "Starter (ZW)").
	TargetListingPackage = "LISTING_PACKAGE"
	// TargetOrganisation is an organisation (a package assigned to it).
	TargetOrganisation = "ORGANISATION"
)

// Event is one audit record.
type Event struct {
	ID          uuid.UUID
	ActorUserID *uuid.UUID
	ActorName   string
	Action      string
	TargetType  string
	// TargetID is a UUID for users, plans and subscriptions and
	// "<set>/<code>" for a reference item.
	TargetID    string
	TargetLabel string
	Reason      string
	Before      map[string]any
	After       map[string]any
	At          time.Time
}

// New returns an event with a fresh ID.
func New(actorID uuid.UUID, actorName, action, targetType, targetID, targetLabel, reason string, before, after map[string]any, at time.Time) Event {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	var actor *uuid.UUID
	if actorID != uuid.Nil {
		a := actorID
		actor = &a
	}
	return Event{ID: id, ActorUserID: actor, ActorName: actorName, Action: action, TargetType: targetType, TargetID: targetID,
		TargetLabel: targetLabel, Reason: reason, Before: before, After: after, At: at.UTC()}
}

// Execer is a pgx pool or transaction.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func encode(m map[string]any) (*string, error) {
	if m == nil {
		return nil, nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	s := string(raw)
	return &s, nil
}

// Insert writes the event (inside the caller's transaction).
func Insert(ctx context.Context, q Execer, e Event) error {
	before, err := encode(e.Before)
	if err != nil {
		return err
	}
	after, err := encode(e.After)
	if err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `
		INSERT INTO admin_audit_events (id, actor_user_id, actor_name, action, target_type, target_id, target_label, reason,
			before_state, after_state, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10::jsonb, $11)`,
		e.ID, e.ActorUserID, e.ActorName, e.Action, e.TargetType, e.TargetID, e.TargetLabel, e.Reason, before, after, e.At); err != nil {
		return fmt.Errorf("insert admin audit event: %w", err)
	}
	return nil
}

// Filter selects events. Empty fields match everything.
type Filter struct {
	TargetType string
	TargetID   string
	ActorID    *uuid.UUID
	Action     string
	Limit      int
	Offset     int
}

// Querier reads events.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// List returns one page of events, newest first, and the total.
func List(ctx context.Context, q Querier, f Filter) ([]Event, int, error) {
	where := `($1 = '' OR target_type = $1) AND ($2 = '' OR target_id = $2) AND ($3::uuid IS NULL OR actor_user_id = $3) AND ($4 = '' OR action = $4)`
	args := []any{f.TargetType, f.TargetID, f.ActorID, f.Action}
	var total int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM admin_audit_events WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count admin audit events: %w", err)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	rows, err := q.Query(ctx, `
		SELECT id, actor_user_id, actor_name, action, target_type, target_id, target_label, reason, before_state, after_state, created_at
		FROM admin_audit_events WHERE `+where+`
		ORDER BY created_at DESC, id DESC LIMIT $5 OFFSET $6`, append(args, limit, max(f.Offset, 0))...)
	if err != nil {
		return nil, 0, fmt.Errorf("list admin audit events: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Event, error) {
		var e Event
		var before, after []byte
		if err := row.Scan(&e.ID, &e.ActorUserID, &e.ActorName, &e.Action, &e.TargetType, &e.TargetID, &e.TargetLabel, &e.Reason,
			&before, &after, &e.At); err != nil {
			return Event{}, err
		}
		if len(before) > 0 {
			if err := json.Unmarshal(before, &e.Before); err != nil {
				return Event{}, err
			}
		}
		if len(after) > 0 {
			if err := json.Unmarshal(after, &e.After); err != nil {
				return Event{}, err
			}
		}
		e.At = e.At.UTC()
		return e, nil
	})
	if err != nil {
		return nil, 0, fmt.Errorf("list admin audit events: %w", err)
	}
	if out == nil {
		out = []Event{}
	}
	return out, total, nil
}

// Log reads the trail; both the Postgres reader and MemoryLog implement it.
type Log interface {
	List(ctx context.Context, f Filter) ([]Event, int, error)
}

// Recorder writes one event on its own, outside any other change. Record is
// for an action that has already happened through another module's routes
// (an administrator assisting an account, API 0.69.0); everything else
// writes its event with Insert in the same transaction as the change.
type Recorder interface {
	Record(ctx context.Context, e Event) error
}

// PostgresLog reads admin_audit_events.
type PostgresLog struct{ Q Querier }

// Record implements Recorder when Q can also execute (a pool can).
func (l PostgresLog) Record(ctx context.Context, e Event) error {
	x, ok := l.Q.(Execer)
	if !ok {
		return errors.New("admin audit: the log cannot write")
	}
	return Insert(ctx, x, e)
}

// List implements Log.
func (l PostgresLog) List(ctx context.Context, f Filter) ([]Event, int, error) {
	return List(ctx, l.Q, f)
}

// MemoryLog keeps events in memory (development and tests). One log is
// shared by every in-memory store that writes administrator actions.
type MemoryLog struct {
	mu     sync.Mutex
	events []Event
}

// Record implements Recorder.
func (l *MemoryLog) Record(_ context.Context, e Event) error {
	l.Append(e)
	return nil
}

// Append adds an event.
func (l *MemoryLog) Append(e Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}

// List implements Log.
func (l *MemoryLog) List(_ context.Context, f Filter) ([]Event, int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Event
	for _, e := range l.events {
		if (f.TargetType != "" && e.TargetType != f.TargetType) || (f.TargetID != "" && !strings.EqualFold(e.TargetID, f.TargetID)) ||
			(f.Action != "" && e.Action != f.Action) || (f.ActorID != nil && (e.ActorUserID == nil || *e.ActorUserID != *f.ActorID)) {
			continue
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.After(out[j].At)
		}
		return out[i].ID.String() > out[j].ID.String()
	})
	total := len(out)
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	start := min(max(f.Offset, 0), total)
	end := min(start+limit, total)
	return append([]Event{}, out[start:end]...), total, nil
}

// All returns a copy of every event (test helper).
func (l *MemoryLog) All() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Event(nil), l.events...)
}
