package directory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// memoryListing is one row of the Tradesmen directory in the memory store.
type memoryListing struct {
	listed   bool
	services []string
}

// TradesmanList implements TradesmanStore.
func (s *MemoryStore) TradesmanList(_ context.Context, f Filter, services []string, limit, offset int) ([]Record, int, error) {
	var found []Record
	for _, r := range s.active() {
		chosen, ok := s.listingOf(r.ID)
		if !ok || !slices.ContainsFunc(chosen, func(code string) bool { return slices.Contains(services, code) }) || !matchesPlace(r, f) {
			continue
		}
		byService := slices.ContainsFunc(chosen, func(code string) bool { return slices.Contains(f.QServices, code) })
		if matchesText(r, f.Q) || byService {
			found = append(found, r)
		}
	}
	sort.SliceStable(found, func(i, j int) bool {
		if found[i].Sponsored != found[j].Sponsored {
			return found[i].Sponsored
		}
		return found[i].Name < found[j].Name
	})
	total := len(found)
	if offset > total {
		offset = total
	}
	found = found[offset:]
	if len(found) > limit {
		found = found[:limit]
	}
	return found, total, nil
}

// listingOf returns the chosen services of a LISTED profile.
func (s *MemoryStore) listingOf(id uuid.UUID) ([]string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	l, ok := s.tradesmen[id]
	if !ok || !l.listed {
		return nil, false
	}
	return append([]string{}, l.services...), true
}

// TradesmanSelections implements TradesmanStore.
func (s *MemoryStore) TradesmanSelections(_ context.Context, ids []uuid.UUID) (map[uuid.UUID][]string, error) {
	out := map[uuid.UUID][]string{}
	for _, r := range s.active() {
		if ids != nil && !slices.Contains(ids, r.ID) {
			continue
		}
		if chosen, ok := s.listingOf(r.ID); ok {
			out[r.ID] = chosen
		}
	}
	return out, nil
}

// TradesmanListing implements TradesmanStore.
func (s *MemoryStore) TradesmanListing(_ context.Context, profileID uuid.UUID) (bool, []string, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	l, ok := s.tradesmen[profileID]
	return l.listed, append([]string{}, l.services...), ok, nil
}

// SaveTradesmanListing implements TradesmanStore.
func (s *MemoryStore) SaveTradesmanListing(_ context.Context, profileID uuid.UUID, listed bool, services []string, _ uuid.UUID, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tradesmen == nil {
		s.tradesmen = map[uuid.UUID]memoryListing{}
	}
	l := s.tradesmen[profileID]
	l.listed = listed
	if services != nil {
		l.services = append([]string{}, services...)
	}
	s.tradesmen[profileID] = l
	return nil
}

// listedWith is the condition "is listed and offers one of these services".
const listedWith = `EXISTS (SELECT 1 FROM tradesman_listings t JOIN tradesman_listing_services ts ON ts.profile_id = t.profile_id
	WHERE t.profile_id = p.id AND t.status = 'LISTED' AND ts.service_code = ANY($%d::text[]))`

// TradesmanList implements TradesmanStore.
func (s *PostgresStore) TradesmanList(ctx context.Context, f Filter, services []string, limit, offset int) ([]Record, int, error) {
	if services == nil {
		services = []string{}
	}
	conds, args := []string{fmt.Sprintf(listedWith, 1)}, []any{services}
	add := func(format string, v any) {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf(format, len(args)))
	}
	placeConds(f, add)
	if words := strings.Fields(f.Q); len(words) > 0 {
		var text []string
		for _, w := range words {
			args = append(args, "%"+likeEscaper.Replace(w)+"%")
			text = append(text, fmt.Sprintf(profileText+` ILIKE $%d`, len(args)))
		}
		byService := f.QServices
		if byService == nil {
			byService = []string{}
		}
		args = append(args, byService)
		conds = append(conds, `((`+strings.Join(text, " AND ")+`) OR `+fmt.Sprintf(listedWith, len(args))+`)`)
	}
	return s.page(ctx, conds, args, limit, offset)
}

// TradesmanSelections implements TradesmanStore.
func (s *PostgresStore) TradesmanSelections(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]string, error) {
	sql := `SELECT ts.profile_id, ts.service_code FROM tradesman_listing_services ts
		JOIN tradesman_listings t ON t.profile_id = ts.profile_id AND t.status = 'LISTED'
		JOIN directory_profiles p ON p.id = t.profile_id AND p.status = 'ACTIVE' AND p.verified`
	args := []any{}
	if ids != nil {
		sql += ` WHERE ts.profile_id = ANY($1::uuid[])`
		args = append(args, ids)
	}
	rows, err := s.pool.Query(ctx, sql+` ORDER BY ts.profile_id, ts.service_code`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]string{}
	for rows.Next() {
		var id uuid.UUID
		var code string
		if err := rows.Scan(&id, &code); err != nil {
			return nil, err
		}
		out[id] = append(out[id], code)
	}
	return out, rows.Err()
}

// TradesmanListing implements TradesmanStore.
func (s *PostgresStore) TradesmanListing(ctx context.Context, profileID uuid.UUID) (bool, []string, bool, error) {
	var status string
	services := []string{}
	err := s.pool.QueryRow(ctx, `
		SELECT t.status, COALESCE((SELECT array_agg(ts.service_code ORDER BY ts.service_code) FROM tradesman_listing_services ts WHERE ts.profile_id = t.profile_id), '{}')
		FROM tradesman_listings t WHERE t.profile_id = $1`, profileID).Scan(&status, &services)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, []string{}, false, nil
	}
	if err != nil {
		return false, nil, false, err
	}
	return status == "LISTED", services, true, nil
}

// SaveTradesmanListing implements TradesmanStore.
func (s *PostgresStore) SaveTradesmanListing(ctx context.Context, profileID uuid.UUID, listed bool, services []string, by uuid.UUID, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	status := "WITHDRAWN"
	if listed {
		status = "LISTED"
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO tradesman_listings (profile_id, status, changed_by, created_at, updated_at) VALUES ($1, $2, $3, $4, $4)
		ON CONFLICT (profile_id) DO UPDATE SET status = EXCLUDED.status, changed_by = EXCLUDED.changed_by, updated_at = EXCLUDED.updated_at`,
		profileID, status, by, now); err != nil {
		return fmt.Errorf("save tradesman listing: %w", err)
	}
	if services != nil {
		if _, err := tx.Exec(ctx, `DELETE FROM tradesman_listing_services WHERE profile_id = $1`, profileID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO tradesman_listing_services (profile_id, service_code) SELECT $1, unnest($2::text[])`, profileID, services); err != nil {
			return fmt.Errorf("save tradesman services: %w", err)
		}
	}
	// The profile changed for the public: its sitemap date follows.
	if _, err := tx.Exec(ctx, `UPDATE directory_profiles SET updated_at = $2 WHERE id = $1`, profileID, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// CreateBusiness is the BusinessCreator of the Postgres store: the
// organisation, the owner's membership and the public profile, together.
func (s *PostgresStore) CreateBusiness(ctx context.Context, b NewBusiness) (Record, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Record{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var market uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM markets WHERE code = $1`, b.MarketCode).Scan(&market); err != nil {
		return Record{}, fmt.Errorf("market %q: %w", b.MarketCode, err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO organisations (id, market_id, name, kind, status, created_at, updated_at) VALUES ($1, $2, $3, $4, 'ACTIVE', $5, $5)`,
		b.OrganisationID, market, b.Name, OrganisationKindServiceProvider, b.At); err != nil {
		return Record{}, fmt.Errorf("insert organisation: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO memberships (id, organisation_id, user_id, role, status, market_id, created_at, updated_at)
		VALUES ($1, $2, $3, 'OWNER', 'ACTIVE', $4, $5, $5)`, uuid.New(), b.OrganisationID, b.UserID, market, b.At); err != nil {
		return Record{}, fmt.Errorf("insert membership: %w", err)
	}
	slug := b.Slug
	for n := 2; ; n++ {
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM directory_profiles WHERE kind = $1 AND slug = $2)`, KindServiceProviders, slug).Scan(&taken); err != nil {
			return Record{}, err
		}
		if !taken {
			break
		}
		if n > 1000 {
			return Record{}, errors.New("create business: no free profile slug")
		}
		slug = fmt.Sprintf("%s-%d", b.Slug, n)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO directory_profiles (id, market_id, kind, slug, name, organisation_id, status, about, city_code, city_name, region_name,
			verified, verified_at, sponsored, areas, services, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'ACTIVE', $7, NULLIF($8, ''), NULLIF($9, ''), NULLIF($10, ''), true, $11, false, '{}', '{}', $11, $11)`,
		b.ProfileID, market, KindServiceProviders, slug, b.Name, b.OrganisationID, b.Description, b.CityCode, b.CityName, b.RegionName, b.At); err != nil {
		return Record{}, fmt.Errorf("insert profile: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Record{}, err
	}
	return s.Find(ctx, KindServiceProviders, slug)
}
