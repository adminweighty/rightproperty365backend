// Command api serves the RightProperty365 versioned REST API.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/app"
	"rightproperty365.com/backend/internal/devseed"
	"rightproperty365.com/backend/internal/modules/accounts"
	"rightproperty365.com/backend/internal/modules/agreements"
	"rightproperty365.com/backend/internal/modules/analytics"
	"rightproperty365.com/backend/internal/modules/applications"
	"rightproperty365.com/backend/internal/modules/appointments"
	"rightproperty365.com/backend/internal/modules/availability"
	"rightproperty365.com/backend/internal/modules/branches"
	"rightproperty365.com/backend/internal/modules/businessenquiries"
	"rightproperty365.com/backend/internal/modules/crm"
	"rightproperty365.com/backend/internal/modules/dataexport"
	"rightproperty365.com/backend/internal/modules/developments"
	"rightproperty365.com/backend/internal/modules/directory"
	"rightproperty365.com/backend/internal/modules/emaildelivery"
	"rightproperty365.com/backend/internal/modules/health"
	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/modules/inapp"
	"rightproperty365.com/backend/internal/modules/inspections"
	"rightproperty365.com/backend/internal/modules/invoices"
	"rightproperty365.com/backend/internal/modules/leases"
	"rightproperty365.com/backend/internal/modules/ledger"
	"rightproperty365.com/backend/internal/modules/legal"
	"rightproperty365.com/backend/internal/modules/listings"
	"rightproperty365.com/backend/internal/modules/maintenance"
	"rightproperty365.com/backend/internal/modules/markets"
	"rightproperty365.com/backend/internal/modules/notifications"
	"rightproperty365.com/backend/internal/modules/onboarding"
	"rightproperty365.com/backend/internal/modules/packages"
	"rightproperty365.com/backend/internal/modules/payments"
	"rightproperty365.com/backend/internal/modules/propertyrequests"
	"rightproperty365.com/backend/internal/modules/reference"
	"rightproperty365.com/backend/internal/modules/reports"
	"rightproperty365.com/backend/internal/modules/reviews"
	"rightproperty365.com/backend/internal/modules/saved"
	"rightproperty365.com/backend/internal/modules/savedsearches"
	"rightproperty365.com/backend/internal/modules/subscriptions"
	"rightproperty365.com/backend/internal/modules/tax"
	"rightproperty365.com/backend/internal/modules/teams"
	"rightproperty365.com/backend/internal/modules/tenancies"
	"rightproperty365.com/backend/internal/modules/uploads"
	"rightproperty365.com/backend/internal/modules/venues"
	"rightproperty365.com/backend/internal/platform/adminaudit"
	"rightproperty365.com/backend/internal/platform/config"
	"rightproperty365.com/backend/internal/platform/database"
	"rightproperty365.com/backend/internal/platform/elastic"
	"rightproperty365.com/backend/internal/platform/httpx"
	"rightproperty365.com/backend/internal/platform/ics"
	"rightproperty365.com/backend/internal/platform/logging"
	"rightproperty365.com/backend/internal/platform/mail"
	"rightproperty365.com/backend/internal/platform/malware"
	"rightproperty365.com/backend/internal/platform/metrics"
	"rightproperty365.com/backend/internal/platform/outbox"
	"rightproperty365.com/backend/internal/platform/paygateway"
	"rightproperty365.com/backend/internal/platform/push"
	"rightproperty365.com/backend/internal/platform/storage"
)

const shutdownTimeout = 20 * time.Second

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "api:", err)
		os.Exit(1)
	}
}

func run() error {
	if err := config.LoadDotEnv(".env"); err != nil {
		return fmt.Errorf("read .env: %w", err)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := logging.New(os.Stdout, cfg.LogLevel, "api", cfg.Env)
	slog.SetDefault(logger)
	if cfg.AuthDemoCode.IsSet() {
		// config.Load refused it outside development and staging. Never the code itself.
		logger.Warn(config.DemoCodeWarning, slog.String("app_env", cfg.Env))
	}

	// Whose X-Forwarded-For is believed: rate limits and audit lines are keyed
	// on the client's address (httpx.ClientIP).
	httpx.SetTrustedProxies(cfg.TrustedProxies)
	if len(cfg.TrustedProxies) > 0 {
		logger.Info("trusted proxies set", slog.Int("networks", len(cfg.TrustedProxies)))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Prometheus metrics (API 0.61.0) on their own listener, METRICS_ADDR;
	// never on the public port.
	metricsProc := metrics.NewProcess(logger)
	go metrics.Serve(ctx, cfg.MetricsAddr, metricsProc.Handler(), logger)

	// Email transport. This logs which mailer is in use before anything can
	// trigger an email. MAIL_DRIVER=log forces the development log mailer
	// even when RESEND_API_KEY is set.
	sender, err := notifications.NewSender(cfg, logger)
	if err != nil {
		return err
	}
	renderer, err := mail.NewRenderer(cfg.PublicWebURL)
	if err != nil {
		return err
	}
	var deliveryLog mail.DeliveryLog
	// emailDeliveryStore holds delivery states and suppressions (API 0.59.0).
	var emailDeliveryStore emaildelivery.Store

	// Push (API 0.35.0): one line names the pusher (fcm, log in development,
	// or disabled). Without a service account push is off; that is never a
	// startup failure, and the key is never logged. With a database the
	// worker sends the pushes; this process queues them for the invitations
	// it sends from the request path and reports the provider to the
	// health endpoint.
	pusher := push.Open(cfg, logger)
	pushProvider := ""
	if pusher != nil {
		pushProvider = pusher.Name()
	}
	var inboxSvc *inapp.Service

	// Object storage: onboarding documents (private) and profile logos
	// (public, but only ever served by the API).
	baseFiles, err := storage.Open(cfg, logger)
	if err != nil {
		return err
	}
	// Malware scanning of uploads (API 0.41.0): off (none) unless
	// MALWARE_SCANNER=clamav. The guard wraps the storage either way, so a
	// file quarantined while scanning was on is never served. Its scan
	// records are set below (memory or Postgres).
	scanner := malware.Open(ctx, cfg, logger)
	fileGuard := malware.NewGuard(baseFiles, scanner, logger)
	fileGuard.SetUnscannedPrefixes(app.UnscannedKeyPrefixes()...)
	var files storage.Storage = fileGuard
	// onboardingInfo loads the data behind an onboarding email. It is set
	// once the router's service exists; events only arrive after that.
	var onboardingStore onboarding.Store

	var (
		appointmentStore appointments.Store
		marketStore      markets.Store
		requestStore     propertyrequests.Store
		identityStore    identity.Store
		enquiryStore     businessenquiries.Store
		referenceStore   reference.Store
		listingStore     listings.Store
		// availabilityStore holds the calendars of the short stays.
		availabilityStore availability.Store
		listingSearch     listings.Search
		directoryStore    directory.Store
		// tradesmanBusiness: the in-memory process only (app.Deps).
		tradesmanBusiness directory.BusinessCreator
		healthH           *health.Handler
		// teamStore holds invitations and the team audit trail.
		teamStore teams.Store
		// leaseStore holds the lease templates and the leases.
		leaseStore leases.Store
		// agreementStore holds the agreements (signing).
		agreementStore agreements.Store
		// The administrators' area: accounts, subscriptions, reports and
		// the administrators' audit trail.
		accountStore accounts.Store
		// nil without a database: the app then keeps deletion requests in memory.
		deletionRequests  accounts.DeletionRequestStore
		subscriptionStore subscriptions.Store
		reportStore       reports.Store
		adminAuditLog     adminaudit.Log
		// savedStore holds the listings customers saved.
		savedStore saved.Store
		// savedSearchStore holds saved searches (API 0.52.0).
		savedSearchStore savedsearches.Store
		// dataExportStore holds personal data export requests (API 0.55.0).
		dataExportStore dataexport.Store
		// uploadStore holds upload intents (API 0.60.0).
		uploadStore uploads.Store
		// branchStore holds organisation branches (API 0.57.0).
		branchStore branches.Store
		// analyticsStore holds the raw analytics events and the rollups.
		analyticsStore analytics.Store
		// crmStore holds the contact books; crmItems reads what contacts link to.
		crmStore crm.Store
		crmItems crm.Items
		// applicationStore holds the questionnaires, intakes and applications.
		applicationStore applications.Store
		// venueStore holds the hourly settings, quotes and hourly bookings.
		venueStore venues.Store
		// ledgerStore holds the agent books.
		ledgerStore      ledger.Store
		tenancyStore     tenancies.Store
		maintenanceStore maintenance.Store
		inspectionStore  inspections.Store
		reviewStore      reviews.Store
		// packageStore holds the listing packages and their assignments.
		packageStore packages.Store
		// memSubscriptions is set without a database (its expiry sweep runs here).
		memSubscriptions *subscriptions.MemoryStore
		// paymentStore holds the online payments (API 0.42.0).
		paymentStore payments.Store
		// Legal documents, acceptances and tax rules (API 0.43.0).
		legalStore       legal.Store
		legalAcceptances legal.AcceptanceStore
		taxStore         tax.Store
		// developmentStore holds the development showcase (API 0.44.0).
		developmentStore developments.Store
		// invoiceStore holds the renewal invoices (API 0.47.0); nil: memory.
		invoiceStore invoices.Store
	)
	if cfg.UseMemoryStore() {
		// config.Load guarantees this branch is only reachable in development.
		logger.Warn("DATABASE_URL is not set: using IN-MEMORY stores. Data is lost on restart and the worker cannot see it. Development only.")
		marketStore = markets.NewMemoryStore()
		memReference := devseed.NewMemoryReferenceStore()
		referenceStore = memReference
		// The public catalogue: the web's 18 sample listings and 29 profiles.
		memListings := listings.NewMemoryStore(reference.NewService(referenceStore, nil))
		memDirectory := directory.NewMemoryStore()
		devseed.SeedMemoryContent(memListings, memDirectory, time.Now())
		// ...whose logos are drawn at start-up and kept in the file storage.
		if err := devseed.SeedLogoFiles(ctx, files); err != nil {
			return fmt.Errorf("seed sample logos: %w", err)
		}
		listingStore, listingSearch, directoryStore = memListings, memListings, memDirectory
		memRequests := propertyrequests.NewMemoryStore()
		// Development sample data: 18 published listings, each with its
		// organisation and assigned agent (or its direct seller).
		devseed.SeedMemoryListings(memRequests)
		// ...and 24 received requests with their stage histories over the
		// last four weeks, for the lead funnel report (API 0.38.0).
		if err := devseed.SeedMemoryLeadFunnel(ctx, memRequests, time.Now()); err != nil {
			return fmt.Errorf("seed sample requests: %w", err)
		}
		requestStore = memRequests
		// ...and the 29 directory profiles that can be sent an enquiry.
		memEnquiries := businessenquiries.NewMemoryStore()
		devseed.SeedMemoryProfiles(memEnquiries)
		enquiryStore = memEnquiries
		// Appointments: a request with a preferred slot stores its
		// appointment together with itself. A few sample ones are seeded.
		memAppointments := appointments.NewMemoryStore()
		memRequests.SetAppointmentWriter(memAppointments.CreateLinked)
		devseed.SeedMemoryAppointments(memAppointments, time.Now())
		appointmentStore = memAppointments
		// Availability of the sample short stays: a booked week, a blocked weekend.
		memAvailability := availability.NewMemoryStore()
		devseed.SeedMemoryAvailability(memAvailability, time.Now())
		availabilityStore = memAvailability
		healthH = health.NewHandler(health.StoreMemory, nil, logger)

		memIdentity := identity.NewMemoryStore()
		identityStore = memIdentity
		// Who advertises a listing — and whether they are verified — is read
		// from the profiles and accounts every time, never from a copy.
		memListings.SetAdvertisers(app.MemoryAdvertisers(memDirectory, memIdentity))
		tradesmanBusiness = app.MemoryTradesmanBusiness(memIdentity, memDirectory, memEnquiries, func(code string) (uuid.UUID, bool) {
			all, err := marketStore.List(ctx)
			if err != nil {
				return uuid.Nil, false
			}
			for _, m := range all {
				if m.Code == code {
					return m.ID, true
				}
			}
			return uuid.Nil, false
		})
		memOnboarding := onboarding.NewMemoryStore(onboarding.MemoryDeps{
			Identity: memIdentity, Directory: memDirectory, Enquiries: memEnquiries,
			MarketID: func(code string) (uuid.UUID, bool) {
				all, err := marketStore.List(ctx)
				if err != nil {
					return uuid.Nil, false
				}
				for _, m := range all {
					if m.Code == code {
						return m.ID, true
					}
				}
				return uuid.Nil, false
			},
		})
		onboardingStore = memOnboarding
		// Teams: invitations, member changes and the audit trail, applied to
		// the stores above (memberships, profiles, requests, appointments).
		memTeams := teams.NewMemoryStore(teams.MemoryDeps{
			Identity: memIdentity, Directory: memDirectory, Enquiries: memEnquiries, Requests: memRequests,
			Appointments: memAppointments, Onboarding: memOnboarding,
			MarketID: func(code string) (uuid.UUID, bool) {
				all, err := marketStore.List(ctx)
				if err != nil {
					return uuid.Nil, false
				}
				for _, m := range all {
					if m.Code == code {
						return m.ID, true
					}
				}
				return uuid.Nil, false
			},
		})
		teamStore = memTeams
		memLeases := leases.NewMemoryStore()
		leaseStore = memLeases
		// The sample templates (approved) and a draft lease, with its PDF.
		if err := devseed.SeedMemoryLeases(ctx, memLeases, files, time.Now()); err != nil {
			return fmt.Errorf("seed sample leases: %w", err)
		}
		// Saved listings: the sample tenant has two, one of them expired.
		memSaved := saved.NewMemoryStore()
		devseed.SeedMemorySaved(memSaved, time.Now())
		savedStore = memSaved
		memSavedSearches := savedsearches.NewMemoryStore()
		savedSearchStore = memSavedSearches
		dataExportStore = dataexport.NewMemoryStore()
		uploadStore = uploads.NewMemoryStore()
		memAnalytics := analytics.NewMemoryStore()
		analyticsStore = memAnalytics
		// Contact books: the sample ones, audited into the team audit trail.
		memCRM := crm.NewMemoryStore()
		memCRM.SetAuditSink(memTeams.AuditSink())
		devseed.SeedMemoryCRM(memCRM, time.Now())
		crmStore = memCRM
		// Questionnaires and applications: the sample form (two versions),
		// attached to two rent listings, and the sample tenant's applications.
		// Views are audited into the team audit trail.
		memApplications := applications.NewMemoryStore()
		memApplications.SetAuditSink(memTeams.AuditSink())
		memApplications.SetListingTitles(app.MemoryListingTitles(memListings))
		devseed.SeedMemoryApplications(memApplications, time.Now())
		if err := devseed.SeedApplicationFiles(ctx, files); err != nil {
			return fmt.Errorf("seed sample application file: %w", err)
		}
		applicationStore = memApplications
		// Hourly rental: the sample showroom's settings and bookings; host
		// decisions are audited into the team audit trail.
		memVenues := venues.NewMemoryStore()
		memVenues.SetAuditSink(memTeams.AuditSink())
		devseed.SeedMemoryVenues(memVenues, time.Now())
		venueStore = memVenues
		// The agent books: the sample ones; every post, reversal, correction,
		// reconciliation, attachment and export is audited into the team audit trail.
		memLedger := ledger.NewMemoryStore()
		memLedger.SetAuditSink(memTeams.AuditSink())
		if err := devseed.SeedMemoryLedger(memLedger, time.Now()); err != nil {
			return fmt.Errorf("seed sample books: %w", err)
		}
		ledgerStore = memLedger
		branchStore = app.MemoryBranches(memIdentity, memListings, memRequests, memLedger, memTeams.AuditSink())
		// Properties and tenancies: the samples; creating, activating, ending and
		// deleting a tenancy is audited into the team audit trail.
		memTenancies := tenancies.NewMemoryStore()
		memTenancies.SetAuditSink(memTeams.AuditSink())
		devseed.SeedMemoryTenancies(memTenancies, time.Now())
		// Rent: the active tenancies' schedules and receipts (with their ledger entries).
		if err := devseed.SeedMemoryRent(memTenancies, memLedger, time.Now()); err != nil {
			return err
		}
		tenancyStore = memTenancies
		// Maintenance requests: the samples (one assigned to Sample Plumbers,
		// with its enquiry and a cost in the books); assignments, costs and
		// cancellations are audited into the team audit trail.
		memMaintenance := maintenance.NewMemoryStore()
		memMaintenance.SetAuditSink(memTeams.AuditSink())
		if err := devseed.SeedMemoryMaintenance(ctx, memMaintenance, memLedger, memEnquiries, time.Now()); err != nil {
			return fmt.Errorf("seed sample maintenance requests: %w", err)
		}
		maintenanceStore = memMaintenance
		// Inspections: Flat 1's completed move-in and upcoming routine
		// inspection; completions and cancellations are audited.
		memInspections := inspections.NewMemoryStore()
		memInspections.SetAuditSink(memTeams.AuditSink())
		if err := devseed.SeedMemoryInspections(memInspections, time.Now()); err != nil {
			return fmt.Errorf("seed sample inspections: %w", err)
		}
		inspectionStore = memInspections
		// Reviews of Sample Plumbers: a closed drain job, replied enquiries,
		// two published reviews (one reported) and one awaiting moderation.
		memReviews := reviews.NewMemoryStore()
		if err := devseed.SeedMemoryReviews(ctx, memReviews, memMaintenance, memEnquiries, time.Now()); err != nil {
			return fmt.Errorf("seed sample reviews: %w", err)
		}
		reviewStore = memReviews
		crmItems = app.MemoryCRMItems{Requests: memRequests, Enquiries: memEnquiries, Appointments: memAppointments,
			Identity: memIdentity, Listings: memListings, Applications: memApplications}
		// The notification centre, and its push sender in this process.
		memInbox := inapp.NewMemoryStore()
		inboxSvc = inapp.NewService(memInbox, pushProvider, logger, nil)
		// Without a database there is no worker: the announcements are sent here.
		go app.RunBroadcasts(ctx, inboxSvc)
		// Scan records in memory; the scans run in this process (below).
		fileGuard.SetStore(malware.NewMemoryStore())
		if pusher != nil {
			go inapp.NewSender(memInbox, pusher, logger, nil).Run(ctx)
		}
		memAgreements := agreements.NewMemoryStore()
		agreementStore = memAgreements
		if err := devseed.SeedMemoryAgreements(ctx, memAgreements, memLeases, files, time.Now()); err != nil {
			return fmt.Errorf("seed sample agreements: %w", err)
		}

		// The administrators' area: one audit log for every store that
		// records administrators' actions.
		memAudit := &adminaudit.MemoryLog{}
		adminAuditLog = memAudit
		memReference.SetAuditLog(memAudit)
		memListings.SetPlacementAudit(memAudit)
		if ms, ok := marketStore.(*markets.MemoryStore); ok {
			ms.SetAudit(memAudit)
		}
		memReviews.SetAuditLog(memAudit)
		// Administrator MFA records (API 0.40.0).
		memIdentity.SetAuditLog(memAudit)
		// Listing packages (API 0.37.0): Starter (the default), Business and
		// Professional in ZW and GB with SAMPLE prices; Sample Estates holds
		// Business in ZW. The listing store checks the quota on approval.
		memPackages := app.MemoryPackages(memListings, memIdentity, memAudit)
		devseed.SeedMemoryPackages(memPackages, time.Now())
		packageStore = memPackages
		memSubscriptions = subscriptions.NewMemoryStore(memAudit)
		memSubscriptions.SetActiveListings(app.MemoryActiveListings(memListings))
		subscriptionStore = memSubscriptions
		memPayments := payments.NewMemoryStore(memAudit)
		paymentStore = memPayments
		// Legal documents (the migration 0045 placeholders) and SAMPLE tax rules.
		memLegal := legal.NewMemoryStore(legal.SeedVersions(time.Now()), memAudit)
		legalStore = memLegal
		legalAcceptances = app.MemoryLegalAcceptances{Identity: memIdentity}
		taxStore = tax.NewMemoryStore(tax.SeedRules(time.Now()), memAudit)
		// The development showcase's samples, with their linked listing.
		memDevelopments := developments.NewMemoryStore()
		devseed.SeedMemoryDevelopments(memDevelopments, memListings, time.Now())
		developmentStore = memDevelopments
		accountStore = accounts.NewMemoryStore(accounts.MemoryDeps{Identity: memIdentity, Listings: memListings, Teams: memTeams,
			Directory: memDirectory, Audit: memAudit, CancelSubscriptions: memSubscriptions.CancelForDeletedUser,
			DeleteSignature: memAgreements.DeleteSavedSignature, DeleteSavedListings: memSaved.DeleteUser, DeleteSavedSearches: memSavedSearches.DeleteUser,
			EraseApplications:   func(userID uuid.UUID, at time.Time) { memApplications.EraseApplicant(userID, at) },
			DeleteVenueBookings: memVenues.DeleteCustomer, DeleteNotifications: memInbox.DeleteUser,
			ForgetTenancies: memTenancies.ForgetUser, ForgetMaintenance: memMaintenance.ForgetUser,
			ForgetInspections: memInspections.ForgetUser,
			ForgetReviews: func(userID uuid.UUID, deletedName string) {
				memReviews.ForgetUser(userID, deletedName)
				memEnquiries.ForgetUser(userID)
			},
			ForgetPackages: memPackages.ForgetUser, ForgetPayments: memPayments.ForgetUser,
			ForgetLegal: memLegal.ForgetUser, ForgetDevelopments: memDevelopments.ForgetUser})
		reportStore = app.MemoryReports(app.MemoryReportStores{Identity: memIdentity, Onboarding: memOnboarding, Listings: memListings,
			Requests: memRequests, Enquiries: memEnquiries, Leases: memLeases, Agreements: memAgreements, Subscriptions: memSubscriptions,
			Markets: marketStore})

		// Without a database there is no outbox table for the worker to poll,
		// so notification emails are handled in this process, straight from
		// the in-memory stores. Development only: no retries, nothing durable.
		memDeliveries := mail.NewMemoryDeliveryLog()
		deliveryLog = memDeliveries
		memEmail := emaildelivery.NewMemoryStore(memDeliveries.Records, memAudit)
		emailDeliveryStore = memEmail
		memMail := mail.NewService(sender, memDeliveries, logger)
		memMail.SetSuppression(memEmail.IsSuppressed)
		handlers := notifications.NewHandlers(memMail, renderer,
			notifications.NewMemorySource(memIdentity, memRequests, memEnquiries), logger)
		handlers.SetListingLookup(func(ctx context.Context, id uuid.UUID) (string, string, bool) {
			records, err := memListings.ByIDs(ctx, []uuid.UUID{id})
			if err != nil || len(records) == 0 {
				return "", "", false
			}
			return records[0].Title, records[0].Reference, true
		})
		handlers.SetRoleLabels(func(ctx context.Context) (map[string]string, error) {
			return reference.NewService(referenceStore, nil).Labels(ctx, reference.SetAccountRoles)
		})
		handlers.SetOnboardingSource(app.OnboardingNotifications(memOnboarding, files, referenceStore, logger))
		handlers.SetAppointmentSource(memAppointments.Get)
		// Calendar invitations on the appointment and venue booking emails (API 0.39.0).
		handlers.SetCalendar(ics.Organizer(cfg.EmailFrom), memAppointments.Timeline)
		handlers.SetListingSource(app.ListingRecord(memListings))
		handlers.SetRequestMessageSource(memRequests.Messages)
		handlers.SetSuspensionReasons(app.SuspensionReasons(accountStore))
		handlers.SetSubscriptionSource(memSubscriptions.Subscription)
		handlers.SetApplicationSource(app.ApplicationNotices(memApplications, memListings, referenceStore, memIdentity, logger))
		handlers.SetVenueSource(app.VenueNotices(memVenues, memListings, marketStore, referenceStore, logger))
		handlers.SetMaintenanceSource(app.MaintenanceNotices(memMaintenance, memTenancies, memCRM, memIdentity))
		handlers.SetInspectionSource(app.InspectionNotices(memInspections, memTenancies, memCRM, memIdentity, marketStore))
		handlers.SetReviewSource(reviews.Notices(memReviews))
		// In-app notifications (and their pushes) for the same recipients,
		// and the preferences the emails consult.
		handlers.SetInbox(inboxSvc)
		handlers.SetPlaceLookup(app.ListingPlace(memListings, referenceStore, logger))
		// Server-side analytics events (saves, enquiries, viewing requests,
		// confirmations, relists) are recorded here too, and the rollups run
		// in this process.
		memAnalyticsSvc := app.AnalyticsService(memAnalytics, memListings, marketStore, cfg.AnalyticsRawRetentionDays, logger, nil)
		recorder := analytics.NewRecorder(memAnalyticsSvc, app.AppointmentListing(memAppointments))
		record := func(ev outbox.Event) {
			if !slices.Contains(analytics.OutboxEventTypes(), ev.Type) {
				return
			}
			go func() {
				hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
				defer cancel()
				if err := recorder.Handle(hctx, ev); err != nil {
					logger.Error("in-process analytics recording failed (development; not retried)",
						slog.String("event_type", ev.Type), slog.String("error", err.Error()))
				}
			}()
		}
		go app.RunAnalyticsJobs(ctx, memAnalyticsSvc, logger)
		// New requests, enquiries and appointments are linked to the
		// contacts that share their email or phone; due reminders are swept.
		memCRMSvc := app.CRMService(memCRM, crmItems, memListings, memIdentity, referenceStore, memTeams, logger, nil)
		go app.RunCRMJobs(ctx, memCRMSvc)
		link := func(ev outbox.Event) {
			if !slices.Contains(crm.OutboxEventTypes(), ev.Type) {
				return
			}
			go func() {
				hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
				defer cancel()
				if err := memCRMSvc.HandleOutbox(hctx, ev); err != nil {
					logger.Error("in-process contact linking failed (development; not retried)",
						slog.String("event_type", ev.Type), slog.String("error", err.Error()))
				}
			}()
		}
		sink := func(ev outbox.Event) {
			record(ev)
			link(ev)
			go func() {
				hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
				defer cancel()
				if err := handlers.Handle(hctx, ev); err != nil {
					logger.Error("in-process notification failed (development; not retried)",
						slog.String("event_type", ev.Type), slog.String("error", err.Error()))
				}
			}()
		}
		memIdentity.SetOutboxSink(sink)
		memRequests.SetOutboxSink(sink)
		memEnquiries.SetOutboxSink(sink)
		memOnboarding.SetOutboxSink(sink)
		memAppointments.SetOutboxSink(sink)
		memSubscriptions.SetOutboxSink(sink)
		memApplications.SetOutboxSink(sink)
		memVenues.SetOutboxSink(sink)
		memMaintenance.SetOutboxSink(sink)
		memInspections.SetOutboxSink(sink)
		memReviews.SetOutboxSink(sink)
		// The application retention job (and the purge of deleted files).
		go app.RunApplicationJobs(ctx, app.ApplicationsService(memApplications, files,
			listings.NewService(memListings, memListings, reference.NewService(referenceStore, nil)), memListings, memIdentity, logger, nil))
		// The listing store also writes search-index events; without a worker
		// only the review and expiry emails are handled.
		memListings.SetOutboxSink(func(ev outbox.Event) {
			if slices.Contains(listings.ReviewEventTypes(), ev.Type) || slices.Contains(listings.ExpiryEventTypes(), ev.Type) {
				sink(ev)
			}
			record(ev)
		})
		// The listing expiry sweep (API 0.45.0; the worker runs it with a database).
		go app.RunListingExpirySweeps(ctx, memListings, logger, nil)
		// Saves only matter to analytics.
		memSaved.SetOutboxSink(record)
		if cfg.DevSeedPassword == "" {
			logger.Warn("DEV_SEED_PASSWORD is not set: development seed users were NOT created (copy .env.example to .env to get them)")
		} else {
			if err := devseed.SeedMemoryUsers(ctx, memIdentity, identity.DefaultHasher(), cfg.DevSeedPassword, time.Now()); err != nil {
				return fmt.Errorf("seed development users: %w", err)
			}
			// admin.mfa@example.test is enrolled in MFA with the fixed
			// development secret (API 0.40.0), sealed with the same key
			// the router uses (the router logs about the key).
			mfaBox, err := app.AdminMFABox(cfg, slog.New(slog.DiscardHandler))
			if err != nil {
				return err
			}
			if err := devseed.SeedMemoryAdminMFA(memIdentity, mfaBox, identity.DefaultHasher(), time.Now()); err != nil {
				return err
			}
			if err := devseed.SeedMemoryOnboarding(ctx, memIdentity, memOnboarding, files, identity.DefaultHasher(), cfg.DevSeedPassword, time.Now()); err != nil {
				return fmt.Errorf("seed onboarding demo accounts: %w", err)
			}
			if err := devseed.SeedMemoryTeams(ctx, memIdentity, memOnboarding, memTeams, files, identity.DefaultHasher(), cfg.DevSeedPassword, time.Now()); err != nil {
				return fmt.Errorf("seed the sample team's invitation and join request: %w", err)
			}
			if err := devseed.SeedMemorySubscriptions(ctx, memSubscriptions, time.Now()); err != nil {
				return fmt.Errorf("seed sample subscription plans: %w", err)
			}
			logger.Info("development seed users created (password from DEV_SEED_PASSWORD)",
				slog.Any("emails", append(devseed.Emails(), devseed.PendingProviderEmail, devseed.PendingAgentEmail, devseed.JoiningAgentEmail)))
		}
	} else {
		if warning := config.DatabaseTLSWarning(cfg.DatabaseURL); warning != "" {
			logger.Warn("DATABASE_URL: " + warning)
		}
		pool, err := database.NewPool(ctx, cfg.DatabaseURL, cfg.DBMaxConns, cfg.DBPoolMode)
		if err != nil {
			return err
		}
		defer pool.Close()
		logger.Info("database pool ready", slog.Int("max_conns", int(cfg.DBMaxConns)), slog.String("pool_mode", cfg.DBPoolMode))
		marketStore = markets.NewPostgresStore(pool)
		pgRequests := propertyrequests.NewPostgresStore(pool)
		// The request and its appointment commit in one transaction.
		pgRequests.SetAppointmentWriter(appointments.InsertLinkedTx)
		requestStore = pgRequests
		appointmentStore = appointments.NewPostgresStore(pool)
		availabilityStore = availability.NewPostgresStore(pool)
		identityStore = identity.NewPostgresStore(pool)
		enquiryStore = businessenquiries.NewPostgresStore(pool)
		referenceStore = reference.NewPostgresStore(pool)
		pgListings := listings.NewPostgresStore(pool)
		listingStore, listingSearch, directoryStore = pgListings, pgListings, directory.NewPostgresStore(pool)
		healthH = health.NewHandler(health.StorePostgres, pool.Ping, logger)
		deliveryLog = mail.NewPostgresDeliveryLog(pool)
		emailDeliveryStore = emaildelivery.NewPostgresStore(pool)
		app.RegisterQueueGauges(metricsProc, pool)
		onboardingStore = onboarding.NewPostgresStore(pool)
		teamStore = teams.NewPostgresStore(pool)
		leaseStore = leases.NewPostgresStore(pool)
		agreementStore = agreements.NewPostgresStore(pool)
		accountStore = accounts.NewPostgresStore(pool)
		deletionRequests = accounts.NewPostgresDeletionRequests(pool)
		subscriptionStore = subscriptions.NewPostgresStore(pool)
		reportStore = reports.NewPostgresStore(pool)
		savedStore = saved.NewPostgresStore(pool)
		savedSearchStore = savedsearches.NewPostgresStore(pool)
		dataExportStore = dataexport.NewPostgresStore(pool)
		uploadStore = uploads.NewPostgresStore(pool)
		branchStore = branches.NewPostgresStore(pool)
		analyticsStore = analytics.NewPostgresStore(pool)
		crmStore, crmItems = crm.NewPostgresStore(pool), crm.NewPostgresItems(pool)
		applicationStore = applications.NewPostgresStore(pool)
		venueStore = venues.NewPostgresStore(pool)
		ledgerStore = ledger.NewPostgresStore(pool)
		tenancyStore = tenancies.NewPostgresStore(pool)
		maintenanceStore = maintenance.NewPostgresStore(pool)
		inspectionStore = inspections.NewPostgresStore(pool)
		reviewStore = reviews.NewPostgresStore(pool)
		packageStore = packages.NewPostgresStore(pool)
		paymentStore = payments.NewPostgresStore(pool)
		pgLegal := legal.NewPostgresStore(pool)
		legalStore, legalAcceptances = pgLegal, pgLegal
		taxStore = tax.NewPostgresStore(pool)
		developmentStore = developments.NewPostgresStore(pool)
		invoiceStore = invoices.NewPostgresStore(pool)
		adminAuditLog = adminaudit.PostgresLog{Q: pool}
		inboxSvc = inapp.NewService(inapp.NewPostgresStore(pool), pushProvider, logger, nil)
		// Scan records; the worker scans the quarantined documents.
		fileGuard.SetStore(malware.NewPostgresStore(pool))
	}
	// Without a database there is no worker: quarantined documents are
	// scanned in this process (development only).
	if cfg.UseMemoryStore() && fileGuard.Enabled() {
		go malware.NewWorker(fileGuard.Store(), baseFiles, scanner, app.FileScanNotifier(inboxSvc), logger, fileGuard.Metrics()).Run(ctx, fileGuard.Wake())
	}

	// Search engine. Elasticsearch only proposes listing IDs: every hit is
	// re-read from the source of truth, and if Elasticsearch fails the same
	// request is answered by the database adapter.
	switch cfg.SearchDriver {
	case config.SearchDriverElasticsearch:
		es, err := elastic.New(elastic.Config{URL: cfg.ElasticsearchURL, APIKey: cfg.ElasticsearchAPIKey.Reveal(), Timeout: cfg.SearchTimeout})
		if err != nil {
			return err
		}
		listingSearch = listings.NewFallbackSearch(listings.NewElasticSearch(es, cfg.SearchIndexPrefix, cfg.SearchTimeout), listingSearch, logger)
		logger.Info("search driver selected: elasticsearch (falls back to the database adapter on error)",
			slog.String("search_driver", config.SearchDriverElasticsearch), slog.String("search_alias", listings.IndexAlias(cfg.SearchIndexPrefix)),
			slog.Duration("search_timeout", cfg.SearchTimeout), slog.Bool("api_key_set", cfg.ElasticsearchAPIKey.IsSet()))
	default:
		store := "postgres"
		if cfg.UseMemoryStore() {
			store = "memory"
		}
		logger.Info("search driver selected: database ("+store+" adapter; Elasticsearch is not used)",
			slog.String("search_driver", config.SearchDriverDatabase), slog.String("search_store", store))
	}

	// Verification and password-reset emails are sent from the request path
	// (their links are credentials and never go through the outbox).
	accountMail := mail.NewService(sender, deliveryLog, logger)
	accountMail.SetSuppression(emailDeliveryStore.IsSuppressed)
	mailer := notifications.NewAccountMailer(accountMail, renderer)
	// An invitation to an existing account is also an in-app notification.
	mailer.SetInbox(inboxSvc, func(ctx context.Context, email string) (uuid.UUID, bool) {
		u, err := identityStore.UserByEmail(ctx, identity.NormalizeEmail(email))
		if err != nil || u.Status != identity.StatusActive {
			return uuid.Nil, false
		}
		return u.ID, true
	}, logger)

	// Online payment (API 0.42.0): off (none) unless PAYMENT_GATEWAY names a
	// driver; only the fake one exists (never in production).
	gateway, err := paygateway.Open(cfg, logger, nil)
	if err != nil {
		return err
	}

	handler, err := app.NewRouter(app.Deps{
		Config:            cfg,
		Logger:            logger,
		Health:            healthH,
		Markets:           marketStore,
		Requests:          requestStore,
		Enquiries:         enquiryStore,
		Reference:         referenceStore,
		Listings:          listingStore,
		ListingSearch:     listingSearch,
		Directory:         directoryStore,
		TradesmanBusiness: tradesmanBusiness,
		Identity:          identityStore,
		Mailer:            mailer,
		Onboarding:        onboardingStore,
		Appointments:      appointmentStore,
		Availability:      availabilityStore,
		Teams:             teamStore,
		Leases:            leaseStore,
		Agreements:        agreementStore,
		Files:             files,
		Accounts:          accountStore,
		DeletionRequests:  deletionRequests,
		Subscriptions:     subscriptionStore,
		Reports:           reportStore,
		AdminAudit:        adminAuditLog,
		Saved:             savedStore,
		SavedSearches:     savedSearchStore,
		DataExports:       dataExportStore,
		Uploads:           uploadStore,
		Metrics:           metricsProc,
		EmailDelivery: emaildelivery.NewService(emaildelivery.Deps{Store: emailDeliveryStore,
			Secret: cfg.ResendWebhookSecret.Reveal(), Logger: logger}),
		Branches:         branchStore,
		Analytics:        analyticsStore,
		CRM:              crmStore,
		CRMItems:         crmItems,
		Applications:     applicationStore,
		Venues:           venueStore,
		Ledger:           ledgerStore,
		Tenancies:        tenancyStore,
		Maintenance:      maintenanceStore,
		Inspections:      inspectionStore,
		Reviews:          reviewStore,
		Packages:         packageStore,
		Payments:         paymentStore,
		PaymentGateway:   gateway,
		Legal:            legalStore,
		LegalAcceptances: legalAcceptances,
		Tax:              taxStore,
		Inbox:            inboxSvc,
		Developments:     developmentStore,
		Invoices:         invoiceStore,
	})
	if err != nil {
		return err
	}

	// Without a database there is no worker: this process expires
	// agreements and sends their reminders (development only).
	if cfg.UseMemoryStore() {
		go app.RunAgreementSweeps(ctx, agreements.NewService(agreements.Deps{Store: agreementStore, Files: files, Mailer: mailer, Logger: logger,
			PublicWebURL: cfg.PublicWebURL}), nil, logger)
		go app.RunSubscriptionSweeps(ctx, subscriptions.NewService(subscriptions.Deps{Store: memSubscriptions, Logger: logger}), logger)
	}
	// Payment reconciliation: here without a database (no worker), and with
	// the fake gateway, whose checkouts live in this process. The worker runs
	// it too; it is idempotent.
	if _, fake := gateway.(*paygateway.Fake); cfg.UseMemoryStore() || fake {
		go app.RunPaymentReconciliation(ctx, payments.NewService(payments.Deps{Store: paymentStore, Gateway: gateway,
			Subscriptions:  subscriptions.NewService(subscriptions.Deps{Store: subscriptionStore, Logger: logger}),
			PublicWebURL:   cfg.PublicWebURL,
			ReconcileAfter: cfg.PaymentReconcileAfter, Logger: logger}), logger)
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("api listening", slog.String("addr", cfg.HTTPAddr), slog.Any("cors_allowed_origins", cfg.CORSAllowedOrigins))
		serveErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	logger.Info("shutdown signal received, draining connections")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	logger.Info("api stopped")
	return nil
}
