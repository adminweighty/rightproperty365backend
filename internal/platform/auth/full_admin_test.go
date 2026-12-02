package auth

import "testing"

// A PLATFORM_ADMIN has the access of a SUPER_ADMIN (API 0.66.0): it passes
// every role check, a finance-only one included; other roles pass only their
// own; and no role counts on a customer session or an enrolment-only one.
func TestPlatformAdminIsFullAdmin(t *testing.T) {
	admin := func(role string) *Principal {
		return &Principal{SessionScope: ScopeAdmin, PlatformRoles: []PlatformRole{{Role: role}}}
	}
	for _, role := range []string{PlatformSuperAdmin, PlatformAdmin} {
		if p := admin(role); !p.HasPlatformRole(PlatformFinanceAdmin) || !p.HasPlatformRole(PlatformSuperAdmin) || !p.HasPlatformRole() {
			t.Fatalf("%s does not pass every check", role)
		}
	}
	if p := admin(PlatformSupport); p.HasPlatformRole(PlatformFinanceAdmin, PlatformSuperAdmin) || !p.HasPlatformRole(PlatformSupport) {
		t.Fatal("SUPPORT passes a check that is not its own")
	}
	customer := admin(PlatformAdmin)
	customer.SessionScope = ScopeCustomer
	enrolling := admin(PlatformAdmin)
	enrolling.MFAEnrolmentOnly = true
	if customer.HasPlatformRole(PlatformAdmin) || enrolling.HasPlatformRole(PlatformAdmin) {
		t.Fatal("a platform role counted outside a full administrator session")
	}
}
