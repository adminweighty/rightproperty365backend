package packages

import (
	"strings"
	"testing"
	"time"
)

func TestOverQuotaUsageWording(t *testing.T) {
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	live := []time.Time{now.AddDate(0, 0, 5), now.AddDate(0, 0, 9), now.AddDate(0, 0, 30)}
	r := Resolved{Basis: BasisAssigned, Package: &Package{Name: "Starter", ListingLimit: 2}}

	u := usageOf(MarketView{Code: "ZW", Name: "Zimbabwe"}, r, live)
	applyOverQuota(&u, OverQuotaState{GraceEndsAt: now.AddDate(0, 0, 10)}, true, 14, now)
	if u.HideOn == nil || !u.HideOn.Equal(now.AddDate(0, 0, 10)) || !strings.Contains(u.Message, "2027-01-04") || !strings.Contains(u.Message, "Nothing is deleted") {
		t.Fatalf("during the grace: %+v", u)
	}

	// Before the first sweep the date is the grace from today.
	u = usageOf(MarketView{Code: "ZW"}, r, live)
	applyOverQuota(&u, OverQuotaState{}, false, 14, now)
	if u.HideOn == nil || !u.HideOn.Equal(now.AddDate(0, 0, 14)) {
		t.Fatalf("before the sweep: %+v", u.HideOn)
	}

	// Hiding off: the old wording stays.
	u = usageOf(MarketView{Code: "ZW"}, r, live)
	applyOverQuota(&u, OverQuotaState{}, false, -1, now)
	if u.HideOn != nil || !strings.Contains(u.Message, "stay live until they expire") {
		t.Fatalf("hiding off: %+v", u)
	}

	// After enforcement: at the limit, with hidden listings named.
	enforced := now
	u = usageOf(MarketView{Code: "ZW"}, r, live[:2])
	applyOverQuota(&u, OverQuotaState{EnforcedAt: &enforced, Hidden: 1}, true, 14, now)
	if u.HideOn != nil || u.Hidden != 1 || !strings.Contains(u.Message, "1 of your listings is hidden") {
		t.Fatalf("after enforcement: %+v", u)
	}
}
