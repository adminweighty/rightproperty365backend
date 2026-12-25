package mail

import (
	"net/url"
	"time"
)

// sampleTime is fixed so previews and golden files do not change from run to run.
var sampleTime = time.Date(2026, 11, 14, 9, 5, 0, 0, time.UTC)

// SampleData returns realistic, fixed data for a template. It is used by
// cmd/mailpreview and by the golden-file tests. The token is obviously fake.
func SampleData(name string) Data {
	d := Data{Name: "Tariro Moyo", When: sampleTime}
	const sampleToken = "SAMPLE-TOKEN-not-a-real-credential"
	const preview = "Hello, is this house still available? I would like to view it on Saturday morning if possible. My budget is around USD 250,000."
	switch name {
	case "verify-email":
		d.Path, d.Query = "/verify-email", url.Values{"token": {sampleToken}}
	case "email-change-confirm":
		d.Name, d.Path, d.Query = "Tendai Ncube", "/confirm-email-change", url.Values{"token": {"sample-token"}}
	case "email-change-notice":
		d.Name, d.Path, d.WithName, d.StatusText = "Tendai Ncube", "/account/security", "t***@example.com", "requested"
	case "reset-password":
		d.Path, d.Query = "/reset-password", url.Values{"token": {sampleToken}}
	case "password-changed", "account-exists":
		d.Path = "/sign-in"
	case "welcome":
		d.Path = "/account"
		d.Roles = []Role{{Name: "Prospective Buyer"}, {Name: "Landlord", Pending: true}, {Name: "Independent Agent", Pending: true}}
	case "sign-in-code":
		d.Path, d.Code = "/sign-in", "000000"
	case "mfa-recovery-code-used", "mfa-reset":
		d.Path = "/sign-in"
	case "admin-sign-in", "admin-mfa-recovery-code-used", "admin-mfa-reset":
		d.Name, d.Path = "Sam Admin", "/admin/sign-in"
	case "property-request-received":
		d.Path, d.Reference, d.RequestType = "/", "RP-7K2M9Q4D", RequestTypeName("STAY_REQUEST")
		d.ListingTitle, d.ListingRef = "Thatched lodge near the Falls for up to eight guests", "RP-ZW-10019"
		d.Stay = StayText("2026-12-05", "2026-12-08", 3, 2)
	case "property-request-unanswered", "property-request-escalated":
		d.Name, d.Path, d.Reference, d.RequestType = "Tendai Ncube", "/agent/requests", "RP-7K2M9Q4D", RequestTypeName("VIEWING_REQUEST")
		d.ListingTitle, d.ListingRef, d.StatusText = "Thatched lodge near the Falls for up to eight guests", "RP-ZW-10019", "3 days"
		if name == "property-request-escalated" {
			d.ActorName = "Rudo Moyo"
		}
	case "property-request-new":
		d.Name, d.Path, d.Reference, d.RequestType = "Tendai Ncube", "/agent/requests", "RP-7K2M9Q4D", RequestTypeName("STAY_REQUEST")
		d.ListingTitle, d.ListingRef, d.Preview = "Thatched lodge near the Falls for up to eight guests", "RP-ZW-10019", SafePreview(preview, 140)
		d.Stay = StayText("2026-12-05", "2026-12-08", 3, 2)
	case "business-enquiry-received":
		d.Path, d.Reference, d.ProfileName, d.Service = "/", "BE-4H8N2RXT", "Sample Plumbers", "Burst pipes and leaks"
	case "business-enquiry-new":
		d.Name, d.Path, d.Reference, d.ProfileName, d.Service = "Sample Plumbers Owner", "/agent/requests", "BE-4H8N2RXT", "Sample Plumbers", "Burst pipes and leaks"
		d.Preview = SafePreview("The geyser is leaking into the ceiling. Can someone come this week? Call me on +263 77 123 4567 or write to tariro@example.com.", 140)
	case "team-invitation":
		d.Name, d.Path = "", "/invitations/"+sampleToken
		d.OrganisationName, d.RoleName, d.JobTitle, d.ActorName = "Sample Estates", "Independent Agent", "Senior negotiator", "Rudo Moyo"
		d.ExpiresOn = sampleTime.Add(7 * 24 * time.Hour)
	case "agreement-signing-request", "agreement-reminder":
		d.Name, d.Path = "Tariro Tenant", "/sign/"+sampleToken
		d.DocumentName, d.Reference, d.ActorName, d.RoleName = "Lease RPL-2026-900002", "RPA-2026-000042", "Tendai Ncube", "Tenant 1"
		d.Message, d.ExpiresOn = "Please read the lease and sign it this week.", sampleTime.AddDate(0, 0, 30)
	case "agreement-signing-code":
		d.Name, d.Path, d.Code, d.Reference = "Tariro Tenant", "/", "000000", "RPA-2026-000042"
	case "agreement-completed":
		d.Name, d.Path, d.DocumentName, d.Reference = "Tariro Tenant", "/sign/"+sampleToken, "Lease RPL-2026-900002", "RPA-2026-000042"
		d.ExpiresOn = sampleTime.AddDate(0, 0, 90)
	case "agreement-declined":
		d.Name, d.Path, d.DocumentName, d.Reference = "Tendai Ncube", "/agent/agreements/0195c0de-0000-7000-8000-00000000e401", "Lease RPL-2026-900002", "RPA-2026-000042"
		d.ActorName, d.Reason = "Tariro Tenant", "The start date should be the first of January."
	case "property-request-assigned":
		d.Name, d.Path, d.Reference, d.RequestType = "Tendai Ncube", "/agent/requests", "RP-7K2M9Q4D", RequestTypeName("VIEWING_REQUEST")
		d.ListingTitle, d.ListingRef, d.ActorName = "Four-bedroom family home in Borrowdale", "RP-ZW-10001", "Rudo Moyo"
		d.Preview = SafePreview(preview, 140)
	case "onboarding-submitted":
		d.StatusText = "Under Review"
		d.Name, d.Path, d.RoleName = "Sample Plumbers Owner", "/onboarding", "Property Service Provider"
	case "onboarding-approved":
		d.StatusText = "Approved"
		d.Name, d.Path, d.RoleName, d.ProfileName = "Sample Plumbers Owner", "/directory/service-providers/sample-plumbers", "Property Service Provider", "Sample Plumbers"
	case "onboarding-changes-requested":
		d.StatusText = "Changes Requested"
		d.Name, d.Path, d.RoleName = "Sample Plumbers Owner", "/onboarding", "Property Service Provider"
		d.Reason = "The proof of address is older than three months. Please upload a recent one."
	case "onboarding-rejected":
		d.StatusText = "Rejected"
		d.Name, d.Path, d.RoleName = "Sample Plumbers Owner", "/account", "Property Service Provider"
		d.Reason = "We could not confirm the business registration with the documents provided."
	case "data-export-ready":
		d.Name, d.Path, d.ExpiresOn = "Tendai Ncube", "/account/data-export", sampleTime.AddDate(0, 0, 7)
	case "saved-search-alert":
		d.Name, d.Path, d.WithName = "Tendai Ncube", "/listings", "Houses to rent in Borrowdale"
		d.MatchTotal, d.MatchMore = 2, false
		d.Matches = []MatchLine{
			{Title: "Four-bedroom family home with garden", Place: "Borrowdale, Harare", Price: "USD 1500 per month", URL: "https://rightproperty365.com/listings/four-bedroom-family-home"},
			{Title: "Three-bedroom cottage", Place: "Borrowdale, Harare", Price: "USD 900 per month", URL: "https://rightproperty365.com/listings/three-bedroom-cottage"},
		}
		d.UnsubscribeURL = "https://rightproperty365.com/saved-searches/unsubscribe?token=sample-token"
	case "appointment-requested", "appointment-cancelled-by-customer", "appointment-reschedule-proposed",
		"appointment-confirmed", "appointment-new-time-proposed", "appointment-cancelled",
		"appointment-reminder", "appointment-reminder-professional":
		start := time.Date(2026, 11, 17, 8, 0, 0, 0, time.UTC)
		d.Reference, d.AppointmentType = "AP-5T8W2KXN", "Property viewing"
		d.ListingTitle, d.ListingRef = "Four-bedroom family home with garden", "RP-ZW-10001"
		d.AppointmentTime = LocalDateTime(start, "Africa/Harare")
		switch name {
		case "appointment-requested":
			d.Name, d.Path, d.StatusText = "Tendai Ncube", "/agent/appointments", "Requested"
		case "appointment-cancelled-by-customer":
			d.Name, d.Path, d.StatusText = "Tendai Ncube", "/agent/appointments", "Cancelled"
			d.Reason = "I have found another property."
		case "appointment-reschedule-proposed":
			d.Name, d.Path, d.StatusText = "Tendai Ncube", "/agent/appointments", "Reschedule Requested"
			d.ProposedTime = LocalDateTime(start.Add(26*time.Hour), "Africa/Harare")
		case "appointment-confirmed":
			d.Path, d.StatusText, d.WithName = "/account/appointments", "Confirmed", "Tendai Ncube"
			d.Location = "Meet at the main gate of the property."
		case "appointment-new-time-proposed":
			d.Path, d.StatusText, d.WithName = "/account/appointments", "Reschedule Requested", "Tendai Ncube"
			d.ProposedTime = LocalDateTime(start.Add(26*time.Hour), "Africa/Harare")
		case "appointment-reminder":
			d.Path, d.StatusText, d.WithName = "/account/appointments", "Confirmed", "Tendai Ncube"
			d.Location = "Meet at the main gate of the property."
		case "appointment-reminder-professional":
			d.Name, d.Path, d.StatusText = "Tendai Ncube", "/agent/appointments", "Confirmed"
			d.Location = "Meet at the main gate of the property."
		case "appointment-cancelled":
			d.Path, d.StatusText, d.WithName = "/account/appointments", "Cancelled", "Tendai Ncube"
			d.Reason = "The property is no longer available for viewing on that day."
		}
	case "listing-approved":
		d.Name, d.Path, d.StatusText = "Tendai Ncube", "/agent/listings", "Published"
		d.ListingTitle, d.ListingRef, d.ExpiresOn = "Four-bedroom family home with garden", "RP-ZW-482913", sampleTime.AddDate(0, 0, 90)
	case "listing-changes-requested":
		d.Name, d.Path, d.StatusText = "Tendai Ncube", "/agent/listings", "Changes requested"
		d.ListingTitle, d.ListingRef = "Four-bedroom family home with garden", "RP-ZW-482913"
		d.Reason = "The second photo shows a different property. Please replace it and describe every photo."
	case "listing-warning":
		d.Name, d.Path, d.StatusText = "Tendai Ncube", "/agent/listings", "Warning"
		d.ListingTitle, d.ListingRef = "Four-bedroom family home with garden", "RP-ZW-482913"
		d.Reason = "Customers report that the price shown is not the asking price. Please correct it."
	case "listing-rejected":
		d.Name, d.Path, d.StatusText = "Tendai Ncube", "/agent/listings", "Rejected"
		d.ListingTitle, d.ListingRef = "Four-bedroom family home with garden", "RP-ZW-482913"
		d.Reason = "The same property is already listed by your agency (RP-ZW-10001)."
	case "request-update":
		d.Name, d.Path, d.Reference, d.StatusText = "Rudo Moyo", "/account/requests/0195c0de-0000-7000-8000-00000000a001", "RP-7K2M9Q4D", "You have a new reply"
		d.ListingTitle, d.ListingRef = "Four-bedroom family home with garden", "RP-ZW-10001"
		d.Preview = SafePreview("Thank you for your interest. The house is still available and we can show it to you on Saturday morning.", 300)
	case "request-customer-replied":
		d.Name, d.Path, d.Reference, d.RequestType = "Tendai Ncube", "/agent/requests/0195c0de-0000-7000-8000-00000000a001", "RP-7K2M9Q4D", RequestTypeName("ENQUIRY")
		d.ListingTitle, d.ListingRef = "Four-bedroom family home with garden", "RP-ZW-10001"
		d.Preview = SafePreview("Saturday at ten works for me. Is parking available at the property?", 300)
	case "listing-expiring":
		d.Name, d.Path, d.Days = "Tendai Ncube", "/account", 7
		d.ListingTitle, d.ListingRef, d.ExpiresOn = "3-bedroom house in Borrowdale", "0195c0de-0000-7000-8000-000000000001", sampleTime.AddDate(0, 0, 7)
	case "listing-expired":
		d.Name, d.Path = "Tendai Ncube", "/account"
		d.ListingTitle, d.ListingRef, d.ExpiresOn = "3-bedroom house in Borrowdale", "0195c0de-0000-7000-8000-000000000001", sampleTime
	case "listing-relisted":
		d.Name, d.Path = "Tendai Ncube", "/account"
		d.ListingTitle, d.ListingRef, d.ExpiresOn = "3-bedroom house in Borrowdale", "0195c0de-0000-7000-8000-000000000001", sampleTime.AddDate(0, 0, 30)
	case "renewal-invoice":
		d.Name, d.Path, d.InvoiceNumber, d.Amount, d.DueOn = "Rudo Moyo", "/account/invoices/0195c0de-0000-7000-8000-00000000b001", "INV-ZW-2026-000042", "USD 34.50", sampleTime.AddDate(0, 0, 14)
		d.Payer, d.PlanName, d.ServicePeriod = "Sample Estates", "Agency Pro", "1 December 2026 to 28 February 2027"
		d.TaxLine, d.PayOnline = "VAT 15% (USD 4.50)", true
	case "payment-received":
		d.Name, d.Path, d.InvoiceNumber, d.Amount = "Rudo Moyo", "/account/invoices/0195c0de-0000-7000-8000-00000000b001", "INV-ZW-2026-000042", "USD 34.50"
		d.Payer, d.ReceiptNumber, d.PaidUntil = "Sample Estates", "RCT-ZW-2026-000017", sampleTime.AddDate(0, 3, 0)
	case "account-deletion-requested":
		d.Path, d.Reference = "/account-deletion/DEL-7K2M-9QXA-41TB-HW6R", "DEL-7K2M-9QXA-41TB-HW6R"
	case "account-deletion-rejected":
		d.Path, d.Reference = "/account-deletion/DEL-7K2M-9QXA-41TB-HW6R", "DEL-7K2M-9QXA-41TB-HW6R"
		d.Reason = "We could not confirm that the request came from the account holder."
	case "account-deletion-completed":
		d.Path = "/"
	case "account-suspended":
		d.Path, d.Reason = "/", "Several customers reported listings that ask for a deposit before a viewing."
	case "account-reactivated":
		d.Path = "/sign-in"
	case "application-submitted", "application-new", "application-more-info", "application-status-changed":
		d.Reference, d.ListingTitle, d.ListingRef = "RPA-APP-2026-000042", "Two-bedroom flat in Avondale", "RP-ZW-10004"
		switch name {
		case "application-submitted":
			d.Path, d.StatusText = "/account/applications", "Submitted"
		case "application-new":
			d.Name, d.Path = "Tendai Ncube", "/agent/applications"
		case "application-more-info":
			d.Path, d.StatusText = "/account/applications", "More information requested"
			d.Message = SafePreview("Please upload your two most recent payslips and tell us when you would like to move in.", 500)
		case "application-status-changed":
			d.Path, d.StatusText = "/account/applications", "Shortlisted"
		}
	case "venue-booking-sent", "venue-booking-new", "venue-booking-confirmed", "venue-booking-declined", "venue-booking-cancelled",
		"venue-booking-cancelled-by-customer", "venue-booking-reschedule-requested", "venue-booking-time-proposed", "venue-booking-accepted":
		start := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
		d.Reference, d.ListingTitle, d.ListingRef = "VB-7K3M9QXD", "Glass-fronted showroom to hire by the hour", "RP-ZW-10021"
		d.AppointmentTime, d.Amount = LocalSlot(start, start.Add(4*time.Hour), "Africa/Harare"), "USD 230.00"
		d.Path, d.StatusText = "/account/venue-bookings", "Requested"
		switch name {
		case "venue-booking-new", "venue-booking-cancelled-by-customer", "venue-booking-reschedule-requested", "venue-booking-accepted":
			d.Name, d.Path = "Tendai Ncube", "/agent/venue-bookings"
		}
		switch name {
		case "venue-booking-confirmed", "venue-booking-accepted":
			d.StatusText = "Confirmed"
		case "venue-booking-declined":
			d.StatusText, d.Reason, d.Amount = "Declined", "The showroom is being repainted that week.", ""
		case "venue-booking-cancelled", "venue-booking-cancelled-by-customer":
			d.StatusText, d.Reason, d.Amount = "Cancelled", "The launch was moved to January.", ""
		case "venue-booking-reschedule-requested", "venue-booking-time-proposed":
			d.StatusText = "New time requested"
			d.ProposedTime = LocalSlot(start.Add(48*time.Hour), start.Add(52*time.Hour), "Africa/Harare")
		}
	case "review-moderated":
		d.Path, d.ProfileName, d.StatusText = "/account/reviews", "Sample Plumbers", "Published"
	case "review-published":
		d.Name, d.Path, d.ProfileName, d.StatusText = "Tendai Ncube", "/agent/reviews", "Sample Plumbers", "Published"
	case "inspection-scheduled", "inspection-completed":
		d.Name, d.Path, d.Reference, d.RequestType = "Tendai Ncube", "/account/tenancies", "RPI-2026-000042", "Routine"
		if name == "inspection-scheduled" {
			d.AppointmentTime = LocalDateTime(time.Date(2026, 11, 26, 7, 0, 0, 0, time.UTC), "Africa/Harare")
		}
	case "maintenance-request-new", "maintenance-status-changed":
		d.Name, d.Path, d.Reference, d.Service, d.StatusText = "Tendai Ncube", "/agent/maintenance", "RPM-2026-000042", "Plumbing", "New"
		if name == "maintenance-status-changed" {
			d.StatusText = "In progress"
		}
	case "subscription-invoice", "subscription-activated", "subscription-rejected", "subscription-cancelled", "subscription-expired":
		d.Name, d.Path, d.InvoiceNumber, d.PlanName, d.Period, d.Amount = "Tendai Ncube", "/account/subscriptions", "RPS-2026-000042", "Agent Starter", "3 months", "USD 30.00"
		switch name {
		case "subscription-invoice":
			d.StatusText = "Waiting for payment"
		case "subscription-activated":
			d.ExpiresOn = sampleTime.AddDate(0, 3, 0)
		case "subscription-rejected":
			d.StatusText, d.Reason = "Not approved", "The onboarding application for this role was not approved."
		case "subscription-cancelled":
			d.StatusText, d.Reason, d.RefundDue = "Cancelled", "The plan was withdrawn before the end of the period.", true
		case "package-over-limit", "package-listings-hidden":
			d.Path, d.PlanName, d.Days, d.MatchTotal, d.ExpiresOn = "/agent/listings", "Starter", 5, 3, sampleTime.AddDate(0, 0, 14)
		case "subscription-ending-soon":
			d.StatusText, d.ExpiresOn, d.Days = "Active", sampleTime.AddDate(0, 0, 7), 7
		case "subscription-expired":
			d.StatusText, d.ExpiresOn = "Ended", sampleTime
		}
	}
	return d
}
