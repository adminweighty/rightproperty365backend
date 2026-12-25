package accounts

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func deletionStoreContract(t *testing.T, s DeletionRequestStore, user func(t *testing.T) uuid.UUID) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	a, b := user(t), user(t)
	first := DeletionRequest{ID: uuid.New(), Reference: newDeletionReference(), UserID: a, Channel: DeletionChannelRequest,
		Status: DeletionRequested, Note: "Please", RequestedAt: now, UpdatedAt: now}
	if err := s.CreateDeletionRequest(ctx, first); err != nil {
		t.Fatal(err)
	}
	again := first
	again.ID, again.Reference = uuid.New(), newDeletionReference()
	if err := s.CreateDeletionRequest(ctx, again); !errors.Is(err, ErrDeletionRequestOpen) {
		t.Fatalf("a second open request: %v", err)
	}
	other := DeletionRequest{ID: uuid.New(), Reference: newDeletionReference(), UserID: b, Channel: DeletionChannelSelfService,
		Status: DeletionCompleted, RequestedAt: now, ClosedAt: &now, UpdatedAt: now}
	if err := s.CreateDeletionRequest(ctx, other); err != nil {
		t.Fatal(err)
	}

	got, err := s.DeletionRequestByReference(ctx, first.Reference)
	if err != nil || got.ID != first.ID || got.Note != "Please" || got.Status != DeletionRequested {
		t.Fatalf("by reference: %+v %v", got, err)
	}
	if _, err := s.DeletionRequestByReference(ctx, "DEL-0000-0000-0000-0000"); !errors.Is(err, ErrDeletionRequestNotFound) {
		t.Fatalf("unknown reference: %v", err)
	}
	if got, err := s.LatestDeletionRequest(ctx, b); err != nil || got.ID != other.ID {
		t.Fatalf("latest: %+v %v", got, err)
	}

	admin := user(t)
	if _, err := s.MoveDeletionRequest(ctx, DeletionMove{ID: first.ID, From: []string{DeletionVerifying}, To: DeletionProcessing, At: now}); !errors.Is(err, ErrDeletionRequestState) {
		t.Fatalf("a move from the wrong status: %v", err)
	}
	got, err = s.MoveDeletionRequest(ctx, DeletionMove{ID: first.ID, From: []string{DeletionRequested}, To: DeletionVerifying, At: now.Add(time.Minute), HandledBy: &admin})
	if err != nil || got.Status != DeletionVerifying || got.VerifyingAt == nil || got.HandledBy == nil || *got.HandledBy != admin {
		t.Fatalf("verifying: %+v %v", got, err)
	}
	open, total, err := s.ListDeletionRequests(ctx, "", 10, 0)
	if err != nil || total < 1 {
		t.Fatalf("queue: %d %v", total, err)
	}
	var seen bool
	for _, r := range open {
		seen = seen || r.ID == first.ID
		if r.ID == other.ID {
			t.Fatal("a closed request is not in the queue")
		}
	}
	if !seen {
		t.Fatal("the open request is not in the queue")
	}
	got, err = s.MoveDeletionRequest(ctx, DeletionMove{ID: first.ID, From: []string{DeletionVerifying}, To: DeletionRejected, At: now.Add(2 * time.Minute), Reason: "Not yours"})
	if err != nil || got.Status != DeletionRejected || got.RejectionReason != "Not yours" || got.ClosedAt == nil {
		t.Fatalf("rejected: %+v %v", got, err)
	}
	got, err = s.DeletionRequest(ctx, first.ID)
	if err != nil || got.RejectionReason != "Not yours" || got.HandledBy == nil {
		t.Fatalf("read back: %+v %v", got, err)
	}
	// Closed, so the person may ask again.
	if err := s.CreateDeletionRequest(ctx, again); err != nil {
		t.Fatalf("a new request after the first closed: %v", err)
	}
	if _, total, err := s.ListDeletionRequests(ctx, DeletionRejected, 10, 0); err != nil || total < 1 {
		t.Fatalf("rejected filter: %d %v", total, err)
	}
	if _, err := s.MoveDeletionRequest(ctx, DeletionMove{ID: uuid.New(), From: []string{DeletionRequested}, To: DeletionVerifying, At: now}); !errors.Is(err, ErrDeletionRequestNotFound) {
		t.Fatalf("unknown request: %v", err)
	}
}

func TestMemoryDeletionRequests(t *testing.T) {
	deletionStoreContract(t, NewMemoryDeletionRequests(), func(*testing.T) uuid.UUID { return uuid.New() })
}

func TestPostgresDeletionRequests(t *testing.T) {
	pool := openTestDatabase(t)
	ctx := context.Background()
	var users []uuid.UUID
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = ANY($1)`, users) })
	deletionStoreContract(t, NewPostgresDeletionRequests(pool), func(t *testing.T) uuid.UUID {
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, full_name, status) VALUES ($1, $2, 'Deletion Contract', 'ACTIVE')`,
			id, "deletion-"+id.String()[:8]+"@example.test"); err != nil {
			t.Fatal(err)
		}
		users = append(users, id)
		return id
	})
}

func TestDeletionReference(t *testing.T) {
	ref := newDeletionReference()
	if got, ok := normaliseDeletionReference(" " + ref + " "); !ok || got != ref {
		t.Fatalf("%q does not survive: %q %v", ref, got, ok)
	}
	for _, bad := range []string{"", "DEL-", "DEL-0000-0000-0000-000", "XXX-0000-0000-0000-0000", "DEL-0000-0000-0000-000I", "DEL-0000000000000000000"} {
		if _, ok := normaliseDeletionReference(bad); ok {
			t.Fatalf("%q must not be a reference", bad)
		}
	}
}
