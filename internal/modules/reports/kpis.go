package reports

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"rightproperty365.com/backend/internal/modules/listings"
)

// KPIs are the BRD section 9 figures the summary did not have (API 0.82.0).
//
// Listings: a publication period that ended in the range counts as expired;
// it is relisted when the listing was published again afterwards. The median
// is over the listings on the site now, whatever the range.
//
// Invoices: issued and paid count the invoices issued and fully paid in the
// range; overdue is as of now, whatever the range.
type KPIs struct {
	Expired  int
	Relisted int
	// PublishedNow is how many listings are on the site now, and
	// MedianDaysPublished the median number of days since each was last
	// published (nil with none).
	PublishedNow        int
	MedianDaysPublished *float64

	InvoicesIssued  int
	InvoicesPaid    int
	InvoicesOverdue int
}

// RelistRate is Relisted / Expired, nil when nothing expired.
func (k KPIs) RelistRate() *float64 {
	if k.Expired == 0 {
		return nil
	}
	rate := math.Round(float64(k.Relisted)/float64(k.Expired)*10000) / 10000
	return &rate
}

// median of days, rounded to one decimal; nil for none.
func median(days []float64) *float64 {
	if len(days) == 0 {
		return nil
	}
	sort.Float64s(days)
	m := days[len(days)/2]
	if len(days)%2 == 0 {
		m = (days[len(days)/2-1] + m) / 2
	}
	m = math.Round(m*10) / 10
	return &m
}

// InvoiceRow is one invoice as the memory store counts it.
type InvoiceRow struct {
	MarketCode string
	IssuedAt   *time.Time
	PaidAt     *time.Time
	Overdue    bool
}

// KPIs implements Store. The memory listings have no publication history, so
// nothing counts as relisted there.
func (s *MemoryStore) KPIs(_ context.Context, r Range) (KPIs, error) {
	var k KPIs
	now := s.src.Now()
	if s.src.Listings != nil {
		var days []float64
		for _, l := range s.src.Listings(now) {
			if !r.HasMarket(l.MarketCode) {
				continue
			}
			switch {
			case l.Status == listings.StatusExpired && l.ExpiresAt != nil && r.Contains(*l.ExpiresAt):
				k.Expired++
			case l.Status == listings.StatusPublished && l.PublishedAt != nil:
				k.PublishedNow++
				days = append(days, now.Sub(*l.PublishedAt).Hours()/24)
			}
		}
		k.MedianDaysPublished = median(days)
	}
	if s.src.Invoices != nil {
		for _, i := range s.src.Invoices() {
			if !r.HasMarket(i.MarketCode) {
				continue
			}
			if i.IssuedAt != nil && r.Contains(*i.IssuedAt) {
				k.InvoicesIssued++
			}
			if i.PaidAt != nil && r.Contains(*i.PaidAt) {
				k.InvoicesPaid++
			}
			if i.Overdue {
				k.InvoicesOverdue++
			}
		}
	}
	return k, nil
}

// KPIs implements Store.
func (s *PostgresStore) KPIs(ctx context.Context, r Range) (KPIs, error) {
	var k KPIs
	now := s.now()
	// A period that ended: a publication cycle whose end is in the range and
	// in the past, or the listing's own end when it has no cycle row (the
	// first publication of older listings). It is relisted when a later
	// cycle exists; one that was withdrawn instead (no later cycle, and the
	// listing is no longer published) did not expire.
	err := s.pool.QueryRow(ctx, `
		WITH ended AS (
			SELECT pc.listing_id, pc.relist_no, l.status
			FROM publication_cycles pc JOIN listings l ON l.id = pc.listing_id JOIN markets mk ON mk.id = l.market_id
			WHERE pc.expires_at >= $1 AND pc.expires_at < $2 AND pc.expires_at <= $4 AND `+where("mk.code")+`
			UNION ALL
			SELECT l.id, 0, l.status
			FROM listings l JOIN markets mk ON mk.id = l.market_id
			WHERE l.expires_at >= $1 AND l.expires_at < $2 AND l.expires_at <= $4 AND `+where("mk.code")+`
			  AND NOT EXISTS (SELECT 1 FROM publication_cycles pc WHERE pc.listing_id = l.id)),
		marked AS (
			SELECT e.status, EXISTS (SELECT 1 FROM publication_cycles n WHERE n.listing_id = e.listing_id AND n.relist_no > e.relist_no) AS relisted
			FROM ended e)
		SELECT count(*) FILTER (WHERE relisted OR status = 'PUBLISHED'), count(*) FILTER (WHERE relisted) FROM marked`,
		r.From, r.To, markets(r), now).Scan(&k.Expired, &k.Relisted)
	if err != nil {
		return KPIs{}, fmt.Errorf("report relists: %w", err)
	}
	err = s.pool.QueryRow(ctx, `
		SELECT count(*), (percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM ($2::timestamptz - l.published_at)) / 86400.0))::float8
		FROM listings l JOIN markets mk ON mk.id = l.market_id
		WHERE l.status = 'PUBLISHED' AND l.expires_at > $2 AND l.published_at IS NOT NULL
		  AND ($1::text[] IS NULL OR mk.code = ANY($1))`, markets(r), now).Scan(&k.PublishedNow, &k.MedianDaysPublished)
	if err != nil {
		return KPIs{}, fmt.Errorf("report days published: %w", err)
	}
	if k.MedianDaysPublished != nil {
		m := math.Round(*k.MedianDaysPublished*10) / 10
		k.MedianDaysPublished = &m
	}
	err = s.pool.QueryRow(ctx, `
		SELECT
			(SELECT count(DISTINCT e.invoice_id) FROM invoice_events e JOIN invoices i ON i.id = e.invoice_id
			  WHERE e.action = 'ISSUED' AND e.at >= $1 AND e.at < $2 AND i.status <> 'VOID' AND `+where("i.market_code")+`),
			(SELECT count(DISTINCT e.invoice_id) FROM invoice_events e JOIN invoices i ON i.id = e.invoice_id
			  WHERE e.action = 'PAID' AND e.at >= $1 AND e.at < $2 AND i.status = 'PAID' AND `+where("i.market_code")+`),
			(SELECT count(*) FROM invoices i
			  WHERE (i.status = 'OVERDUE' OR (i.status IN ('ISSUED', 'PART_PAID') AND i.due_on < $4::date)) AND `+where("i.market_code")+`)`,
		r.From, r.To, markets(r), now).Scan(&k.InvoicesIssued, &k.InvoicesPaid, &k.InvoicesOverdue)
	if err != nil {
		return KPIs{}, fmt.Errorf("report invoices: %w", err)
	}
	return k, nil
}
