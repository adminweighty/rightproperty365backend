package inapp

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// Memory
// ---------------------------------------------------------------------------

// DeviceUserIDs implements Store.
func (s *MemoryStore) DeviceUserIDs(_ context.Context) ([]uuid.UUID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := map[uuid.UUID]bool{}
	var out []uuid.UUID
	for _, d := range s.devices {
		if !seen[d.UserID] {
			seen[d.UserID] = true
			out = append(out, d.UserID)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out, nil
}

// CreateBroadcast implements Store.
func (s *MemoryStore) CreateBroadcast(_ context.Context, b Broadcast) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.broadcasts = append(s.broadcasts, &b)
	return nil
}

// Broadcasts implements Store.
func (s *MemoryStore) Broadcasts(_ context.Context, offset, limit int) ([]Broadcast, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := make([]Broadcast, 0, len(s.broadcasts))
	for i := len(s.broadcasts) - 1; i >= 0; i-- {
		all = append(all, *s.broadcasts[i])
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].CreatedAt.After(all[j].CreatedAt) })
	total := len(all)
	if offset >= total {
		return nil, total, nil
	}
	return all[offset:min(offset+limit, total)], total, nil
}

// QueuedBroadcasts implements Store.
func (s *MemoryStore) QueuedBroadcasts(_ context.Context, limit int) ([]Broadcast, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Broadcast
	for _, b := range s.broadcasts {
		if b.Status == BroadcastQueued && len(out) < limit {
			out = append(out, *b)
		}
	}
	return out, nil
}

// FinishBroadcast implements Store.
func (s *MemoryStore) FinishBroadcast(_ context.Context, id uuid.UUID, recipients int, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.broadcasts {
		if b.ID == id {
			b.Status, b.Recipients, b.SentAt = BroadcastSent, recipients, &at
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Postgres (migration 0066)
// ---------------------------------------------------------------------------

const broadcastColumns = `id, title, body, link, status, created_by, created_by_name, created_at, recipients, sent_at`

func scanBroadcast(row pgx.Row) (Broadcast, error) {
	var b Broadcast
	var by *uuid.UUID
	err := row.Scan(&b.ID, &b.Title, &b.Body, &b.Link, &b.Status, &by, &b.CreatedByName, &b.CreatedAt, &b.Recipients, &b.SentAt)
	if by != nil {
		b.CreatedBy = *by
	}
	return b, err
}

// DeviceUserIDs implements Store.
func (s *PostgresStore) DeviceUserIDs(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT d.user_id FROM user_devices d JOIN users u ON u.id = d.user_id
		WHERE u.status = 'ACTIVE' ORDER BY d.user_id`)
	if err != nil {
		return nil, fmt.Errorf("device users: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("device users: %w", err)
	}
	return out, nil
}

// CreateBroadcast implements Store.
func (s *PostgresStore) CreateBroadcast(ctx context.Context, b Broadcast) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO notification_broadcasts (id, title, body, link, status, created_by, created_by_name, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		b.ID, b.Title, b.Body, b.Link, b.Status, b.CreatedBy, b.CreatedByName, b.CreatedAt)
	if err != nil {
		return fmt.Errorf("create broadcast: %w", err)
	}
	return nil
}

func (s *PostgresStore) broadcasts(ctx context.Context, sql string, args ...any) ([]Broadcast, error) {
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("broadcasts: %w", err)
	}
	defer rows.Close()
	var out []Broadcast
	for rows.Next() {
		b, err := scanBroadcast(rows)
		if err != nil {
			return nil, fmt.Errorf("broadcasts: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// Broadcasts implements Store.
func (s *PostgresStore) Broadcasts(ctx context.Context, offset, limit int) ([]Broadcast, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM notification_broadcasts`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("broadcasts: %w", err)
	}
	items, err := s.broadcasts(ctx, `SELECT `+broadcastColumns+` FROM notification_broadcasts ORDER BY created_at DESC, id LIMIT $1 OFFSET $2`, limit, offset)
	return items, total, err
}

// QueuedBroadcasts implements Store.
func (s *PostgresStore) QueuedBroadcasts(ctx context.Context, limit int) ([]Broadcast, error) {
	return s.broadcasts(ctx, `SELECT `+broadcastColumns+` FROM notification_broadcasts WHERE status = 'QUEUED' ORDER BY created_at, id LIMIT $1`, limit)
}

// FinishBroadcast implements Store.
func (s *PostgresStore) FinishBroadcast(ctx context.Context, id uuid.UUID, recipients int, at time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE notification_broadcasts SET status = 'SENT', recipients = $2, sent_at = $3 WHERE id = $1`, id, recipients, at)
	if err != nil {
		return fmt.Errorf("finish broadcast: %w", err)
	}
	return nil
}
