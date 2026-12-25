package listings

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore is the Postgres Store and Search adapter (the listing columns
// are added by migrations/0008_listings_directory.up.sql). Search is done
// with ILIKE and GROUP BY, which is adequate for the first markets; the
// Search port is where a dedicated engine plugs in later.
//
// NOTE: compiled but not yet exercised against a real database.
type PostgresStore struct{ pool *pgxpool.Pool }

// NewPostgresStore returns the Postgres adapter.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

// advertiserVerifiedCondition is true for a listing whose advertiser is
// verified: the owning organisation is ACTIVE and has a published, verified
// profile of its own (never an agent's), or — for a direct owner — the
// owner's account is ACTIVE and their PRIVATE_SELLER or LANDLORD role is
// approved. It is self-contained (sub-queries on l only), so every query can
// use it; scanRecord computes the same thing from the joins of recordFrom.
const advertiserVerifiedCondition = `(CASE WHEN l.organisation_id IS NOT NULL THEN EXISTS (
		SELECT 1 FROM organisations vo JOIN directory_profiles vp ON vp.organisation_id = vo.id
		WHERE vo.id = l.organisation_id AND vo.status = 'ACTIVE' AND vp.kind <> 'agents' AND vp.status = 'ACTIVE' AND vp.verified)
	ELSE EXISTS (
		SELECT 1 FROM user_account_roles vr JOIN users vu ON vu.id = vr.user_id
		WHERE vr.user_id = l.seller_user_id AND vu.status = 'ACTIVE' AND vr.role IN ('PRIVATE_SELLER', 'LANDLORD') AND vr.status = 'ACTIVE') END)`

// publishedCondition is status and expiry alone (FR-006).
//
// A listing hidden for being over its account's package limit (API 0.74.0,
// packages.SweepOverQuota) is not published in this sense: the mark counts
// for the publication it was set in (Record.QuotaHidden).
const publishedCondition = `l.status = 'PUBLISHED' AND l.expires_at > $1 AND l.slug IS NOT NULL
	AND (l.quota_hidden_at IS NULL OR l.quota_hidden_at < l.published_at)`

// publicCondition is the rule of everything public: PUBLISHED, unexpired AND
// advertised by a verified advertiser. It appears in every query that can
// return a listing to the public.
const publicCondition = publishedCondition + ` AND ` + advertiserVerifiedCondition

const recordColumns = `
	l.id, l.slug, COALESCE(l.reference, ''), l.title, COALESCE(l.deal, ''), COALESCE(l.category, ''), COALESCE(l.property_type, ''),
	COALESCE(l.price_amount::text, ''), l.currency_code, COALESCE(l.price_period, ''), COALESCE(l.suburb_code, ''), COALESCE(l.city_code, ''), m.code,
	l.bedrooms, l.bathrooms, l.floor_area_m2, l.land_area_m2, l.max_guests, l.min_nights, COALESCE(l.summary, ''), COALESCE(l.description, ''), l.featured, COALESCE(l.placement_kind, ''), l.branch_id,
	l.status::text, l.published_at, l.expires_at, l.updated_at, l.organisation_id, l.agent_user_id, l.seller_user_id,
	COALESCE(l.private_seller_name, '` + DefaultSellerName + `'), COALESCE(l.city_name, ''), COALESCE(l.region_name, ''),
	ag.kind, ag.slug, ag.name, ag.verified, at.slug, at.name, at.verified,
	COALESCE((SELECT array_agg(f.feature_code ORDER BY f.position) FROM listing_features f WHERE f.listing_id = l.id), '{}'),
	COALESCE((SELECT jsonb_agg(jsonb_build_object('id', p.id, 'url', p.url, 'alt', p.alt, 'width', p.width, 'height', p.height,
	                                              'checksum', p.checksum, 'variants', p.variants) ORDER BY p.position, p.created_at)
	          FROM listing_photos p WHERE p.listing_id = l.id AND p.approved_at IS NOT NULL), '[]'::jsonb)::text,
	o.name, COALESCE(o.kind::text, ''), COALESCE(o.status = 'ACTIVE', false),
	ag.verified_at, COALESCE(ag.logo_checksum, ''), COALESCE(ag.logo_width, 0), COALESCE(ag.logo_height, 0),
	COALESCE(at.specialism, ''), COALESCE(at.logo_checksum, ''), COALESCE(at.logo_width, 0), COALESCE(at.logo_height, 0),
	su.full_name, sr.approved_at, l.reviewed_at, l.reviewed_by, COALESCE(l.youtube_video_id, ''), l.youtube_start_seconds,
	l.latitude::float8, l.longitude::float8, l.location_precision,
	COALESCE((SELECT max(pc.relist_no) + 1 FROM publication_cycles pc WHERE pc.listing_id = l.id), 0),
	l.quota_hidden_at`

// recordFrom joins who advertises the listing, read with the listing every
// time: the organisation and its own profile, the assigned agent's profile,
// and — for a direct owner — the owner's name and approved role. Profiles
// have no contact columns; of the owner only the name is read.
const recordFrom = `
	FROM listings l
	JOIN markets m ON m.id = l.market_id
	LEFT JOIN organisations o ON o.id = l.organisation_id
	LEFT JOIN LATERAL (
		-- The organisation's own published profile: an agency's, or a host's,
		-- property manager's, developer's or law firm's (never an agent's).
		-- A verified one first, so "verified" here means what
		-- advertiserVerifiedCondition means.
		SELECT p.kind, p.slug, p.name, p.verified, p.verified_at, p.logo_checksum, p.logo_width, p.logo_height
		FROM directory_profiles p
		WHERE p.kind <> 'agents' AND p.organisation_id = l.organisation_id AND p.status = 'ACTIVE'
		ORDER BY p.verified DESC, (p.kind = 'agencies') DESC, p.created_at, p.id
		LIMIT 1) ag ON true
	LEFT JOIN directory_profiles at ON at.kind = 'agents' AND at.agent_user_id = l.agent_user_id AND at.status = 'ACTIVE'
	LEFT JOIN users su ON su.id = l.seller_user_id AND su.status = 'ACTIVE'
	LEFT JOIN LATERAL (
		-- When the direct owner's role was approved; NULL when it is not.
		SELECT max(r.updated_at) AS approved_at FROM user_account_roles r
		WHERE r.user_id = l.seller_user_id AND r.role IN ('PRIVATE_SELLER', 'LANDLORD') AND r.status = 'ACTIVE') sr ON true`

func scanRecord(row pgx.CollectableRow) (Record, error) {
	var (
		r                            Record
		priceText, sellerName        string
		publishedAt, expiresAt       *time.Time
		agSlug, agName, atSlug, atNm *string
		agKind                       *string
		agVerified, atVerified       *bool
		photos                       string

		orgName, ownerName                 *string
		orgKind, agChecksum, atChecksum    string
		atSpecialism                       string
		orgActive                          bool
		agVerifiedAt, ownerApprovedAt      *time.Time
		agWidth, agHeight, atWidth, atHigh int
		err                                error
	)
	if err = row.Scan(&r.ID, &r.Slug, &r.Reference, &r.Title, &r.Deal, &r.Category, &r.PropertyType,
		&priceText, &r.Price.Currency, &r.PricePeriod, &r.Suburb, &r.City, &r.MarketCode,
		&r.Bedrooms, &r.Bathrooms, &r.FloorArea, &r.LandArea, &r.MaxGuests, &r.MinNights, &r.Summary, &r.Description, &r.Featured, &r.PlacementKind, &r.BranchID,
		&r.Status, &publishedAt, &expiresAt, &r.UpdatedAt, &r.OrganisationID, &r.AgentUserID, &r.SellerUserID,
		&sellerName, &r.CityName, &r.RegionName, &agKind, &agSlug, &agName, &agVerified, &atSlug, &atNm, &atVerified, &r.Features, &photos,
		&orgName, &orgKind, &orgActive, &agVerifiedAt, &agChecksum, &agWidth, &agHeight,
		&atSpecialism, &atChecksum, &atWidth, &atHigh, &ownerName, &ownerApprovedAt, &r.ReviewedAt, &r.ReviewedBy,
		&r.YouTubeVideoID, &r.YouTubeStartSeconds, &r.Latitude, &r.Longitude, &r.LocationPrecision, &r.Cycles,
		&r.QuotaHiddenAt); err != nil {
		return Record{}, err
	}
	if v, ok := new(big.Rat).SetString(priceText); priceText != "" && ok {
		r.Price.Amount = FormatAmount(v)
	}
	if publishedAt != nil {
		r.PublishedAt = publishedAt.UTC()
	}
	if expiresAt != nil {
		r.ExpiresAt = expiresAt.UTC()
	}
	if r.Photos, err = decodePublicPhotos(photos); err != nil {
		return Record{}, err
	}
	var agent *ProfileRef
	if atSlug != nil && atNm != nil {
		agent = &ProfileRef{Kind: "agents", Slug: *atSlug, Name: *atNm, Verified: atVerified != nil && *atVerified, Specialism: atSpecialism}
		if agent.Verified { // only a public profile serves its logo
			agent.Logo = NewLogo(agent.Kind, agent.Slug, atChecksum, atWidth, atHigh)
		}
	}
	switch {
	case r.OrganisationID != nil:
		// A business. It is verified when the organisation is ACTIVE and its
		// own published profile is verified.
		verified := orgActive && agVerified != nil && *agVerified
		r.Advertiser = Advertiser{Type: AdvertiserAgency, Verified: verified, OrganisationKind: orgKind, Agent: agent}
		if orgName != nil {
			r.Advertiser.Name = *orgName
		}
		if verified {
			r.Advertiser.VerifiedAt = agVerifiedAt
		}
		if agSlug != nil && agName != nil {
			ref := &ProfileRef{Kind: "agencies", Slug: *agSlug, Name: *agName, Verified: verified}
			if agKind != nil {
				ref.Kind = *agKind
			}
			if verified {
				ref.Logo = NewLogo(ref.Kind, ref.Slug, agChecksum, agWidth, agHeight)
			}
			r.Advertiser.Agency, r.Advertiser.Name = ref, ref.Name
		}
	case r.SellerUserID == nil && agent != nil:
		// An agent without a business: nobody verified stands behind it.
		r.Advertiser = Advertiser{Type: AdvertiserAgency, Agent: agent}
	default:
		// A direct owner: their account name, and whether their role is approved.
		r.Advertiser = Advertiser{Type: AdvertiserPrivateSeller, Name: sellerName}
		if ownerName != nil {
			r.Advertiser.Name = *ownerName
			if ownerApprovedAt != nil {
				r.Advertiser.Verified, r.Advertiser.VerifiedAt = true, ownerApprovedAt
			}
		}
	}
	return r, nil
}

// PublicCounts implements Store.
func (s *PostgresStore) PublicCounts(ctx context.Context, now time.Time) (PublicCounts, error) {
	var c PublicCounts
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE `+advertiserVerifiedCondition+`),
		       count(*) FILTER (WHERE `+advertiserVerifiedCondition+` AND l.reviewed_at IS NOT NULL)
		FROM listings l WHERE `+publishedCondition, now).Scan(&c.VerifiedAdvertiser, &c.Reviewed)
	if err != nil {
		return PublicCounts{}, err
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM listings l WHERE `+publicCondition, now).Scan(&c.Public); err != nil {
		return PublicCounts{}, err
	}
	return c, nil
}

func (s *PostgresStore) records(ctx context.Context, where string, args ...any) ([]Record, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+recordColumns+recordFrom+` WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanRecord)
}

func idStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

// PublishedByIDs implements Store.
func (s *PostgresStore) PublishedByIDs(ctx context.Context, ids []uuid.UUID, now time.Time) ([]Record, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return s.records(ctx, publicCondition+` AND l.id IN (SELECT unnest($2::text[])::uuid)`, now, idStrings(ids))
}

// ByIDs implements Store.
func (s *PostgresStore) ByIDs(ctx context.Context, ids []uuid.UUID) ([]Record, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return s.records(ctx, `l.slug IS NOT NULL AND l.id IN (SELECT unnest($1::text[])::uuid)`, idStrings(ids))
}

// AllPublished implements Store.
func (s *PostgresStore) AllPublished(ctx context.Context, now time.Time) ([]Record, error) {
	return s.records(ctx, publicCondition+` ORDER BY l.published_at DESC, l.id`, now)
}

// BySlug implements Store. It returns the record whatever its status; the
// Service decides between "found", "no longer available" and "not found".
func (s *PostgresStore) BySlug(ctx context.Context, slug string) (Record, error) {
	records, err := s.records(ctx, `l.slug = $1`, slug)
	if err != nil {
		return Record{}, err
	}
	if len(records) == 0 {
		return Record{}, ErrNotFound
	}
	return records[0], nil
}

// PublishedByOwner implements Store.
func (s *PostgresStore) PublishedByOwner(ctx context.Context, organisationID, agentUserID *uuid.UUID, now time.Time) ([]Record, error) {
	switch {
	case agentUserID != nil:
		return s.records(ctx, publicCondition+` AND l.agent_user_id = $2 ORDER BY l.published_at DESC, l.id`, now, *agentUserID)
	case organisationID != nil:
		return s.records(ctx, publicCondition+` AND l.organisation_id = $2 ORDER BY l.published_at DESC, l.id`, now, *organisationID)
	}
	return nil, nil
}

// CountByCountry implements Store.
func (s *PostgresStore) CountByCountry(ctx context.Context, now time.Time) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.code, count(*) FROM listings l JOIN markets m ON m.id = l.market_id
		WHERE `+publicCondition+` GROUP BY m.code`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var code string
		var n int
		if err := rows.Scan(&code, &n); err != nil {
			return nil, err
		}
		out[code] = n
	}
	return out, rows.Err()
}

// Owned implements Store.
func (s *PostgresStore) Owned(ctx context.Context, organisationIDs []uuid.UUID, sellerUserID *uuid.UUID) ([]Record, error) {
	if len(organisationIDs) == 0 && sellerUserID == nil {
		return nil, nil
	}
	return s.records(ctx, `l.slug IS NOT NULL AND (l.organisation_id = ANY($1::uuid[]) OR l.seller_user_id = $2)
		ORDER BY l.published_at DESC NULLS LAST, l.id`, idStrings(organisationIDs), sellerUserID)
}

// SetStayRules implements Store. The change and the event that tells the
// search index about it are written in one transaction.
func (s *PostgresStore) SetStayRules(ctx context.Context, id uuid.UUID, minNights, maxGuests *int, now time.Time) (Record, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Record{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	tag, err := tx.Exec(ctx, `
		UPDATE listings SET min_nights = COALESCE($2, min_nights), max_guests = COALESCE($3, max_guests), updated_at = $4
		WHERE id = $1 AND category = 'short-stay'`, id, minNights, maxGuests, now)
	if err != nil {
		return Record{}, fmt.Errorf("set stay rules: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return Record{}, ErrNotFound
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, event_type, aggregate_type, aggregate_id, payload, created_at, available_at)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6, $6)`,
		uuid.New(), EventListingUpdated, AggregateListing, id, fmt.Sprintf(`{"listing_id":%q}`, id), now); err != nil {
		return Record{}, fmt.Errorf("set stay rules event: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Record{}, err
	}
	records, err := s.ByIDs(ctx, []uuid.UUID{id})
	if err != nil {
		return Record{}, err
	}
	if len(records) == 0 {
		return Record{}, ErrNotFound
	}
	return records[0], nil
}

// PublishedSlugs implements Store.
func (s *PostgresStore) PublishedSlugs(ctx context.Context, now time.Time) ([]SlugEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT l.slug, l.updated_at FROM listings l WHERE `+publicCondition+` ORDER BY l.published_at DESC, l.id`, now)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (SlugEntry, error) {
		var e SlugEntry
		err := row.Scan(&e.Slug, &e.UpdatedAt)
		e.UpdatedAt = e.UpdatedAt.UTC()
		return e, err
	})
}

// searchFrom adds the labels that free-text search matches against.
const searchFrom = `
	FROM listings l
	LEFT JOIN reference_items sb ON sb.set_code = 'suburbs' AND sb.code = l.suburb_code
	LEFT JOIN reference_items ct ON ct.set_code = 'cities' AND ct.code = l.city_code
	LEFT JOIN reference_items pt ON pt.set_code = 'property_types' AND pt.code = l.property_type
	LEFT JOIN markets mk ON mk.id = l.market_id
	LEFT JOIN reference_items pc ON pc.set_code = 'property_categories' AND pc.code = l.category`

// regionColumn is a listing's region: the parent of its city in the
// reference data. The hierarchy has one source, so nothing is stored twice.
const regionColumn = `ct.parent_code`

// publicLatitude and publicLongitude are the coordinates the public sees:
// rounded to two decimals (half away from zero, like RoundCoordinate) for
// an APPROXIMATE listing.
const (
	publicLatitude  = `(CASE WHEN l.location_precision = 'APPROXIMATE' THEN round(l.latitude, 2) ELSE l.latitude END)`
	publicLongitude = `(CASE WHEN l.location_precision = 'APPROXIMATE' THEN round(l.longitude, 2) ELSE l.longitude END)`
)

// builder accumulates a WHERE clause and its arguments.
type builder struct {
	conds []string
	args  []any
}

func (b *builder) arg(v any) string {
	b.args = append(b.args, v)
	return fmt.Sprintf("$%d", len(b.args))
}

func (b *builder) add(format string, v any) { b.conds = append(b.conds, fmt.Sprintf(format, b.arg(v))) }

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func likePattern(word string) string { return "%" + likeEscaper.Replace(word) + "%" }

// where builds the conditions of a query, leaving out the filter named by
// skip (used for that filter's facet). The public condition is always first.
func where(q Query, now time.Time, skip string) *builder {
	b := &builder{conds: []string{publicCondition}, args: []any{now}}
	for _, w := range terms(q.Q) {
		p := b.arg(likePattern(w))
		b.conds = append(b.conds, fmt.Sprintf(
			`(l.title ILIKE %[1]s OR sb.label ILIKE %[1]s OR ct.label ILIKE %[1]s OR l.city_name ILIKE %[1]s OR l.region_name ILIKE %[1]s OR pt.label ILIKE %[1]s OR l.summary ILIKE %[1]s OR l.description ILIKE %[1]s OR l.reference ILIKE %[1]s OR pc.label ILIKE %[1]s OR pc.description ILIKE %[1]s)`, p))
	}
	eq := func(name, column, value string) {
		if skip != name && value != "" {
			b.add(column+` = %s`, value)
		}
	}
	eq("deal", "l.deal", q.Deal)
	eq("category", "l.category", q.Category)
	eq("property_type", "l.property_type", q.PropertyType)
	eq("city", "l.city_code", q.City)
	eq("suburb", "l.suburb_code", q.Suburb)
	eq("country", "mk.code", q.Country)
	eq("region", regionColumn, q.Region)
	if skip != "bedrooms" && q.BedroomsMax != nil {
		b.add(`l.bedrooms <= %s`, *q.BedroomsMax)
	}
	for _, r := range []struct {
		column string
		min    *int
		max    *int
	}{
		{"l.bathrooms", nil, q.BathroomsMax},
		{"l.floor_area_m2", q.FloorAreaMin, q.FloorAreaMax},
		{"l.land_area_m2", q.LandAreaMin, q.LandAreaMax},
	} {
		if r.min != nil {
			b.add(r.column+` >= %s`, *r.min)
		}
		if r.max != nil {
			b.add(r.column+` <= %s`, *r.max)
		}
	}
	if q.ListedWithinDays != nil {
		b.add(`l.published_at >= %s`, listedSince(now, *q.ListedWithinDays))
	}
	switch q.AdvertiserType {
	case AdvertiserFilterAgency:
		b.conds = append(b.conds, `l.organisation_id IS NOT NULL`)
	case AdvertiserFilterPrivate:
		b.conds = append(b.conds, `l.organisation_id IS NULL`)
	}
	if q.Reference != "" {
		b.add(`upper(l.reference) = upper(%s)`, q.Reference)
	}
	if q.GuestsMin != nil {
		b.add(`l.max_guests >= %s`, *q.GuestsMin)
	}
	// The kind of rental (API 0.68.0): not a facet, so never skipped.
	hourlyTypes := q.HourlyTypes
	if hourlyTypes == nil {
		hourlyTypes = []string{}
	}
	if q.Rental != "" {
		venueIDs := q.VenueIDs
		if venueIDs == nil {
			venueIDs = []uuid.UUID{}
		}
		// A venue: its type can be hired by the hour and its lister switched that on.
		venue := fmt.Sprintf(`(l.property_type = ANY(%s::text[]) AND l.id = ANY(%s::uuid[]))`, b.arg(hourlyTypes), b.arg(venueIDs))
		switch q.Rental {
		case RentalLong:
			b.conds = append(b.conds, `(l.category <> '`+CategoryShortStay+`' AND NOT `+venue+`)`)
		case RentalShort:
			b.conds = append(b.conds, `(l.category = '`+CategoryShortStay+`' AND NOT `+venue+`)`)
		case RentalVenue:
			b.conds = append(b.conds, venue)
		case RentalLet:
			b.conds = append(b.conds, `NOT `+venue)
		}
	}
	if q.HasPhotos {
		b.conds = append(b.conds, `EXISTS (SELECT 1 FROM listing_photos lp WHERE lp.listing_id = l.id AND lp.approved_at IS NOT NULL)`)
	}
	if q.Featured != nil {
		b.add(`l.featured = %s`, *q.Featured)
	}
	if q.BathroomsMin != nil {
		b.add(`l.bathrooms >= %s`, *q.BathroomsMin)
	}
	if skip != "bedrooms" && q.BedroomsMin != nil {
		b.add(`l.bedrooms >= %s`, *q.BedroomsMin)
	}
	for _, f := range q.Features {
		b.add(`EXISTS (SELECT 1 FROM listing_features lf WHERE lf.listing_id = l.id AND lf.feature_code = %s)`, f)
	}
	// A stay: never skipped, so every facet is counted with it applied.
	if q.Stay != nil {
		b.add(`COALESCE(l.min_nights, 1) <= %s`, q.Stay.Nights)
		if len(q.Stay.ExcludeIDs) > 0 {
			b.add(`l.id <> ALL(%s::uuid[])`, idStrings(q.Stay.ExcludeIDs))
		}
		if len(q.Stay.ExcludeCountries) > 0 {
			b.add(`mk.code <> ALL(%s::text[])`, q.Stay.ExcludeCountries)
		}
	}
	// The map: has_location and bbox, never skipped, so every facet is
	// counted with them applied.
	if q.HasLocation || q.BBox != nil {
		b.conds = append(b.conds, `l.latitude IS NOT NULL AND l.longitude IS NOT NULL`)
	}
	if box := q.BBox; box != nil {
		// A range the btree index (latitude, longitude) can use, widened by
		// half the rounding of an APPROXIMATE listing, then the exact test
		// on the public coordinates (rounded for APPROXIMATE), so the box
		// finds a listing where the public sees it and nowhere else.
		const slack = 0.005
		b.add(`l.latitude >= %s::numeric`, box.South-slack)
		b.add(`l.latitude <= %s::numeric`, box.North+slack)
		b.add(`l.longitude >= %s::numeric`, box.West-slack)
		b.add(`l.longitude <= %s::numeric`, box.East+slack)
		b.add(publicLatitude+` >= %s::numeric`, box.South)
		b.add(publicLatitude+` <= %s::numeric`, box.North)
		b.add(publicLongitude+` >= %s::numeric`, box.West)
		b.add(publicLongitude+` <= %s::numeric`, box.East)
	}
	if skip != "price" && q.priced() {
		b.add(`l.currency_code = %s`, currencyOf(q))
		if q.MinPrice != nil {
			b.add(`l.price_amount >= %s::text::numeric`, q.MinPrice.FloatString(4))
		}
		if q.MaxPrice != nil {
			b.add(`l.price_amount <= %s::text::numeric`, q.MaxPrice.FloatString(4))
		}
	}
	return b
}

func (b *builder) sql() string { return strings.Join(b.conds, " AND ") }

func (s *PostgresStore) countBy(ctx context.Context, column string, b *builder) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+column+`, count(*) `+searchFrom+` WHERE `+b.sql()+` AND `+column+` IS NOT NULL AND `+column+` <> '' GROUP BY 1`, b.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var code string
		var n int
		if err := rows.Scan(&code, &n); err != nil {
			return nil, err
		}
		out[code] = n
	}
	return out, rows.Err()
}

// Search implements Search.
func (s *PostgresStore) Search(ctx context.Context, q Query, now time.Time) (Hits, error) {
	all := where(q, now, "")
	hits := Hits{IDs: []uuid.UUID{}, Facets: RawFacets{Bedrooms: map[int]int{}}}
	if err := s.pool.QueryRow(ctx, `SELECT count(*), count(l.latitude) `+searchFrom+` WHERE `+all.sql(), all.args...).Scan(&hits.Total, &hits.Mappable); err != nil {
		return Hits{}, fmt.Errorf("count: %w", err)
	}

	// Order. Relevance scores each term: title, place, type, then the rest.
	order := `l.published_at DESC, l.id`
	page := where(q, now, "")
	switch q.Sort {
	case SortPriceAsc:
		order = `l.price_amount ASC, ` + order
	case SortPriceDesc:
		order = `l.price_amount DESC, ` + order
	case SortOldest:
		order = `l.published_at ASC, l.id`
	case SortAreaDesc:
		order = `l.floor_area_m2 DESC NULLS LAST, ` + order
	case SortRelevance:
		var parts []string
		for _, w := range terms(q.Q) {
			p := page.arg(likePattern(w))
			parts = append(parts, fmt.Sprintf(
				`(CASE WHEN l.title ILIKE %[1]s THEN 4 ELSE 0 END + CASE WHEN sb.label ILIKE %[1]s OR ct.label ILIKE %[1]s OR l.city_name ILIKE %[1]s OR l.region_name ILIKE %[1]s THEN 3 ELSE 0 END + CASE WHEN pt.label ILIKE %[1]s THEN 2 ELSE 0 END + CASE WHEN l.summary ILIKE %[1]s OR l.description ILIKE %[1]s OR l.reference ILIKE %[1]s OR pc.label ILIKE %[1]s OR pc.description ILIKE %[1]s THEN 1 ELSE 0 END)`, p))
		}
		if len(parts) > 0 {
			order = `(` + strings.Join(parts, " + ") + `) DESC, l.featured DESC, ` + order
		} else {
			order = `l.featured DESC, ` + order
		}
	}
	limit, offset := page.arg(q.PageSize), page.arg((q.Page-1)*q.PageSize)
	rows, err := s.pool.Query(ctx, `SELECT l.id `+searchFrom+` WHERE `+page.sql()+` ORDER BY `+order+` LIMIT `+limit+` OFFSET `+offset, page.args...)
	if err != nil {
		return Hits{}, fmt.Errorf("page: %w", err)
	}
	if hits.IDs, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil {
		return Hits{}, fmt.Errorf("page: %w", err)
	}
	if hits.IDs == nil {
		hits.IDs = []uuid.UUID{}
	}

	// Facets: each one leaves out its own filter.
	for _, f := range []struct {
		name, column string
		dst          *map[string]int
	}{
		{"deal", "l.deal", &hits.Facets.Deal}, {"category", "l.category", &hits.Facets.Category},
		{"property_type", "l.property_type", &hits.Facets.PropertyType},
		{"city", "l.city_code", &hits.Facets.City}, {"suburb", "l.suburb_code", &hits.Facets.Suburb},
		{"country", "mk.code", &hits.Facets.Country}, {"region", regionColumn, &hits.Facets.Region},
	} {
		if *f.dst, err = s.countBy(ctx, f.column, where(q, now, f.name)); err != nil {
			return Hits{}, fmt.Errorf("facet %s: %w", f.name, err)
		}
	}
	beds, err := s.countBy(ctx, "l.bedrooms::text", where(q, now, "bedrooms"))
	if err != nil {
		return Hits{}, fmt.Errorf("facet bedrooms: %w", err)
	}
	for code, n := range beds {
		var bedrooms int
		if _, err := fmt.Sscanf(code, "%d", &bedrooms); err == nil {
			hits.Facets.Bedrooms[bedrooms] = n
		}
	}
	featureRows, err := s.pool.Query(ctx, `SELECT lf2.feature_code, count(*) `+searchFrom+
		` JOIN listing_features lf2 ON lf2.listing_id = l.id WHERE `+all.sql()+` GROUP BY 1`, all.args...)
	if err != nil {
		return Hits{}, fmt.Errorf("facet features: %w", err)
	}
	hits.Facets.Features = map[string]int{}
	for featureRows.Next() {
		var code string
		var n int
		if err := featureRows.Scan(&code, &n); err != nil {
			featureRows.Close()
			return Hits{}, err
		}
		hits.Facets.Features[code] = n
	}
	featureRows.Close()
	if err := featureRows.Err(); err != nil {
		return Hits{}, err
	}

	// Prices per currency, without the price filter: nothing is converted,
	// and the Service decides which currency the search is in.
	price := where(q, now, "price")
	priceRows, err := s.pool.Query(ctx, `SELECT l.currency_code, count(*), min(l.price_amount)::text, max(l.price_amount)::text `+
		searchFrom+` WHERE `+price.sql()+` GROUP BY 1`, price.args...)
	if err != nil {
		return Hits{}, fmt.Errorf("facet price: %w", err)
	}
	defer priceRows.Close()
	hits.Facets.Prices = map[string]PriceStat{}
	for priceRows.Next() {
		var currency, lo, hi string
		var stat PriceStat
		if err := priceRows.Scan(&currency, &stat.Count, &lo, &hi); err != nil {
			return Hits{}, fmt.Errorf("facet price: %w", err)
		}
		stat.Min, _ = new(big.Rat).SetString(lo)
		stat.Max, _ = new(big.Rat).SetString(hi)
		hits.Facets.Prices[currency] = stat
	}
	if err := priceRows.Err(); err != nil {
		return Hits{}, fmt.Errorf("facet price: %w", err)
	}
	return hits, nil
}

// Suggest implements Search.
func (s *PostgresStore) Suggest(ctx context.Context, term string, limit int, now time.Time) ([]Suggestion, error) {
	pattern, prefix := likePattern(strings.TrimSpace(term)), likeEscaper.Replace(strings.TrimSpace(term))+"%"
	out := []Suggestion{}
	for _, query := range []string{
		`SELECT DISTINCT 'suburb', sb.label || ', ' || ct.label, l.suburb_code, sb.label ILIKE $3 ` + searchFrom + `
		 WHERE ` + publicCondition + ` AND sb.label ILIKE $2 ORDER BY 4 DESC, 2 LIMIT $4`,
		`SELECT DISTINCT 'city', ct.label, l.city_code, ct.label ILIKE $3 ` + searchFrom + `
		 WHERE ` + publicCondition + ` AND ct.label ILIKE $2 ORDER BY 4 DESC, 2 LIMIT $4`,
		`SELECT 'listing', l.title, l.slug, l.title ILIKE $3 ` + searchFrom + `
		 WHERE ` + publicCondition + ` AND l.title ILIKE $2 ORDER BY 4 DESC, l.published_at DESC, l.id LIMIT $4`,
	} {
		rows, err := s.pool.Query(ctx, query, now, pattern, prefix, limit)
		if err != nil {
			return nil, err
		}
		found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Suggestion, error) {
			var sg Suggestion
			var startsWith bool
			err := row.Scan(&sg.Type, &sg.Label, &sg.Value, &startsWith)
			return sg, err
		})
		if err != nil {
			return nil, err
		}
		out = append(out, found...)
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
