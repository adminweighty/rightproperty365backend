// Package config loads and validates process configuration from the
// environment. Nothing here reads secrets from disk in production; the optional
// .env loader exists purely for local development convenience.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"rightproperty365.com/backend/internal/platform/secretbox"
)

const (
	EnvDevelopment = "development"
	EnvStaging     = "staging"
	EnvProduction  = "production"

	// Pool modes (DB_POOL_MODE). "session" is a normal connection to
	// PostgreSQL. "transaction" is for a deployment that puts PgBouncer in
	// transaction-pooling mode in front of it.
	PoolModeSession     = "session"
	PoolModeTransaction = "transaction"

	defaultHTTPAddr     = ":8080"
	defaultDBMaxConns   = 8
	maxDBMaxConns       = 100
	defaultCORSOrigins  = "http://localhost:3000"
	defaultPublicWebURL = "http://localhost:3000"
	// DefaultEmailFrom is the confirmed sender. Its domain must be verified
	// in the Resend account before Resend will send from it.
	DefaultEmailFrom = "RightProperty365 <no-reply@rightproperty365.com>"

	// Search drivers (SEARCH_DRIVER).
	SearchDriverDatabase      = "database"
	SearchDriverElasticsearch = "elasticsearch"

	// The search target is a p95 of one second (unmeasured). A request to
	// the search engine that takes longer than this is abandoned and
	// answered from the database instead.
	defaultSearchTimeout = 800 * time.Millisecond
	maxSearchTimeout     = 5 * time.Second

	// Mail drivers (MAIL_DRIVER).
	MailDriverLog    = "log"
	MailDriverResend = "resend"

	defaultAdminSessionTTL     = 12 * time.Hour
	defaultAdminSessionIdleTTL = 30 * time.Minute
	// defaultAnalyticsRawRetentionDays is ANALYTICS_RAW_RETENTION_DAYS' default.
	defaultAnalyticsRawRetentionDays = 90
	// Hard ceiling so a typo cannot create week-long administrator sessions.
	maxAdminSessionTTL = 24 * time.Hour
)

// Config is the validated runtime configuration shared by the API and worker.
type Config struct {
	Env      string
	HTTPAddr string
	// DatabaseURL is the PostgreSQL connection string. It is the one required
	// database setting outside development.
	DatabaseURL string
	// DatabaseDirectURL is an OPTIONAL override used by migrations, adminctl
	// and seed. It is only needed when DatabaseURL goes through a transaction
	// pooler; otherwise leave it empty and DatabaseURL is used.
	DatabaseDirectURL string
	// DBPoolMode is PoolModeSession (default) or PoolModeTransaction and
	// describes what DatabaseURL connects to.
	DBPoolMode         string
	DBMaxConns         int32
	CORSAllowedOrigins []string
	// TrustedProxies (TRUSTED_PROXIES) are the addresses or networks of the
	// proxies in front of the API. Only a request arriving from one of them
	// has its X-Forwarded-For read; empty trusts none (httpx.ClientIP).
	TrustedProxies []netip.Prefix
	LogLevel       slog.Level
	// PublicWebURL is the public origin of the web app (PUBLIC_WEB_URL; the
	// older WEB_BASE_URL is still read as a deprecated alias). Every link and
	// image URL in an email is built from it. No trailing slash.
	PublicWebURL string
	// MailDriver is MailDriverResend or MailDriverLog, already resolved from
	// MAIL_DRIVER, RESEND_API_KEY and the environment.
	MailDriver string
	// ResendAPIKey is the Resend API key. It formats as "[redacted]"; call
	// Reveal only where the Authorization header is built.
	ResendAPIKey Secret
	// ResendWebhookSecret is RESEND_WEBHOOK_SECRET, the signing secret of
	// Resend's delivery webhooks ("whsec_…", API 0.59.0). Optional: unset,
	// POST /v1/webhooks/email/resend answers 503. Never logged.
	ResendWebhookSecret Secret
	// MetricsAddr is METRICS_ADDR, the listen address of the Prometheus
	// endpoint (API 0.61.0), e.g. ":9090". Empty: no endpoint. It is its own
	// listener, never the public API port.
	MetricsAddr string
	// SearchDriver is SearchDriverDatabase or SearchDriverElasticsearch,
	// already resolved from SEARCH_DRIVER and ELASTICSEARCH_URL.
	SearchDriver string
	// ElasticsearchURL is the cluster address; ElasticsearchAPIKey formats as
	// "[redacted]".
	ElasticsearchURL    string
	ElasticsearchAPIKey Secret
	// SearchIndexPrefix names this environment's indices: <prefix>-listings-*.
	SearchIndexPrefix string
	// SearchTimeout bounds one request to the search engine.
	SearchTimeout time.Duration
	// EmailFrom is the sender of every email; EmailReplyTo is optional.
	EmailFrom    string
	EmailReplyTo string
	// DevSeedPassword is the shared password of the development seed users.
	// It is only ever populated when Env is development and must never be logged.
	DevSeedPassword string
	// AuthDemoCode is AUTH_DEMO_CODE: a fixed sign-in code accepted, besides
	// the emailed one, for every sign-in. Only allowed when Env is development
	// or staging (Load fails otherwise). It formats as "[redacted]".
	AuthDemoCode Secret
	// AdminSessionTTL and AdminSessionIdleTTL bound administrator sessions
	// (absolute lifetime and inactivity timeout).
	AdminSessionTTL     time.Duration
	AdminSessionIdleTTL time.Duration
	// ListingPackageRequired is LISTING_PACKAGE_REQUIRED (API 0.63.0): an
	// organisation with no pricing package in force cannot make a listing
	// live. Off by default.
	ListingPackageRequired bool
	// AdminAppSessions is ADMIN_APP_SESSIONS (API 0.64.0): the administrator
	// login may hand its session to the mobile app as a bearer token. On by
	// default; false keeps administrator sessions in the website only and
	// ends the app sessions already handed out.
	AdminAppSessions bool
	// NewListingNotifications is NEW_LISTING_NOTIFICATIONS (API 0.65.0): the
	// approval of a new listing tells everybody signed in on the app. On by
	// default; false sends nothing for new listings.
	NewListingNotifications bool
	// ListingAutoApprove is LISTING_AUTO_APPROVE (API 0.65.0): a listing (or
	// the changes to one) sent for review is published at once, with no
	// reviewer. Off by default: listings wait for a reviewer.
	ListingAutoApprove bool

	// PackageGraceDays is PACKAGE_GRACE_DAYS (API 0.74.0): how long an
	// account that is over its listing package's limit (its package ended
	// or was downgraded) keeps every listing public before the ones over
	// the limit are hidden. Default 14; "off" (-1 here) never hides.
	PackageGraceDays int

	// Scheduled renewals (API 0.75.0, BR-015). RenewalInvoiceDays is
	// RENEWAL_INVOICE_DAYS: how long before a subscription ends its renewal
	// invoice is drafted for the finance administrators (default 14, 0 or
	// "off": never). RenewalInvoiceAutoIssue is RENEWAL_INVOICE_AUTO_ISSUE:
	// issue the draft at once instead of waiting for a review (default
	// false). SubscriptionReminderDays is SUBSCRIPTION_REMINDER_DAYS: how
	// long before the end the subscriber is reminded (default 7, 0 or "off").
	RenewalInvoiceDays       int
	RenewalInvoiceAutoIssue  bool
	SubscriptionReminderDays int

	// Unanswered requests (API 0.76.0). RequestReminderHours is
	// REQUEST_REMINDER_HOURS: how long a routed request waits with nobody
	// answering before whoever holds it is reminded (default 24).
	// RequestEscalationHours is REQUEST_ESCALATION_HOURS: how long before
	// the organisation's owners and managers are told (default 72). 0 or
	// "off" switches either off.
	RequestReminderHours   int
	RequestEscalationHours int
	// AdminMFARequired is ADMIN_MFA_REQUIRED: administrators without an
	// authenticator app get enrolment-only sessions. Default true in
	// production, false in development and staging.
	AdminMFARequired bool
	// MFAEncryptionKey is MFA_ENCRYPTION_KEY: 32 bytes, base64, sealing the
	// administrators' TOTP secrets (AES-256-GCM). Required outside
	// development when AdminMFARequired. It formats as "[redacted]".
	MFAEncryptionKey Secret
	// AnalyticsRawRetentionDays is ANALYTICS_RAW_RETENTION_DAYS: how long raw
	// analytics events are kept before the worker deletes them (rollups are
	// kept). Default 90, 7..3650.
	AnalyticsRawRetentionDays int
	// StorageDriver is StorageDriverLocal or StorageDriverS3 (private files:
	// onboarding documents). Local is development only.
	StorageDriver string
	// StorageLocalDir is where the local driver writes (git-ignored).
	StorageLocalDir string
	// S3 settings for an S3-compatible store such as MinIO. S3SecretKey
	// formats as "[redacted]".
	S3Endpoint     string
	S3Bucket       string
	S3AccessKey    string
	S3SecretKey    Secret
	S3Region       string
	S3UsePathStyle bool

	// Push (FCM HTTP v1, API 0.35.0). FCMProjectID is FCM_PROJECT_ID; the
	// service account is FCM_SERVICE_ACCOUNT_JSON (a secret: formats as
	// "[redacted]") or the path FCM_SERVICE_ACCOUNT_FILE (read by push.Open).
	// None is required: without them push is disabled (staging, production)
	// or logged (development); that is never a startup failure.
	FCMProjectID          string
	FCMServiceAccountJSON Secret
	FCMServiceAccountFile string

	// Malware scanning of uploads (API 0.41.0, BR-014). MalwareScanner is
	// MALWARE_SCANNER: none (the default: nothing is scanned) or clamav.
	// ClamdAddress is CLAMD_ADDRESS (host:port, required with clamav);
	// MalwareScanTimeout bounds one scan (MALWARE_SCAN_TIMEOUT, default
	// 60s); MalwareScanMaxBytes is MALWARE_SCAN_MAX_BYTES and must equal
	// clamd's StreamMaxLength (default 26214400, clamd's own default).
	MalwareScanner      string
	ClamdAddress        string
	MalwareScanTimeout  time.Duration
	MalwareScanMaxBytes int64

	// Online payment of subscription invoices (API 0.42.0, BR-015).
	// PaymentGateway is PAYMENT_GATEWAY: none (the default: not offered) or
	// fake (development and staging only; refused in production). No real
	// provider is built: one adds its name to PaymentGateways and its
	// credentials here as Secret fields. PaymentFakeWebhookSecret is
	// PAYMENT_FAKE_WEBHOOK_SECRET (optional: random per process when unset);
	// PaymentReconcileAfter is PAYMENT_RECONCILE_AFTER (default 15m): an open
	// checkout older than this is checked with the provider.
	PaymentGateway           string
	PaymentFakeWebhookSecret Secret
	PaymentReconcileAfter    time.Duration
}

// Payment gateways (PAYMENT_GATEWAY).
const (
	PaymentGatewayNone = "none"
	PaymentGatewayFake = "fake"

	defaultPaymentReconcileAfter = 15 * time.Minute
)

// PaymentGateways returns the accepted PAYMENT_GATEWAY values.
func PaymentGateways() []string { return []string{PaymentGatewayNone, PaymentGatewayFake} }

// Malware scanners (MALWARE_SCANNER).
const (
	MalwareScannerNone   = "none"
	MalwareScannerClamAV = "clamav"

	defaultMalwareScanTimeout        = 60 * time.Second
	defaultMalwareScanMaxBytes int64 = 25 << 20
	// The largest upload the API accepts is 20 MB (an agreement PDF): a
	// smaller limit would refuse it.
	minMalwareScanMaxBytes int64 = 20 << 20
)

// Storage drivers (STORAGE_DRIVER).
const (
	StorageDriverLocal = "local"
	StorageDriverS3    = "s3"

	defaultStorageLocalDir = "tmp/uploads"
	defaultS3Region        = "us-east-1"
)

// ToolDatabase returns the connection string and pool mode that one-off
// administrative commands (migrate, adminctl, seed) should use: the direct URL
// when one is configured (always a plain session connection), otherwise the
// runtime URL with its configured pool mode. url is "" when neither is set.
func ToolDatabase(get func(string) string) (url, poolMode string, err error) {
	if direct := strings.TrimSpace(get("DATABASE_DIRECT_URL")); direct != "" {
		return direct, PoolModeSession, nil
	}
	poolMode, err = parsePoolMode(strings.TrimSpace(get("DB_POOL_MODE")))
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(get("DATABASE_URL")), poolMode, nil
}

func parsePoolMode(raw string) (string, error) {
	switch strings.ToLower(raw) {
	case "", PoolModeSession:
		return PoolModeSession, nil
	case PoolModeTransaction:
		return PoolModeTransaction, nil
	}
	return "", fmt.Errorf("DB_POOL_MODE must be %q or %q", PoolModeSession, PoolModeTransaction)
}

// DatabaseTLSWarning returns a human-readable warning when databaseURL would
// let the connection run without TLS to a host that is not this machine, or
// "" when there is nothing to say. It never includes the URL, the host or any
// credential, and it changes nothing about how the connection is made.
//
// PostgreSQL clients default to sslmode=prefer, which silently falls back to
// an unencrypted connection; only require, verify-ca and verify-full insist
// on TLS.
func DatabaseTLSWarning(databaseURL string) string {
	u, err := url.Parse(databaseURL)
	if err != nil || databaseURL == "" {
		return ""
	}
	switch u.Hostname() {
	case "", "localhost", "127.0.0.1", "::1":
		return "" // same machine (or a Unix socket): nothing travels over a network
	}
	switch mode := strings.ToLower(u.Query().Get("sslmode")); mode {
	case "require", "verify-ca", "verify-full":
		return ""
	case "":
		return "the database is on another host and its connection string has no sslmode, so it defaults to \"prefer\" and can fall back to an UNENCRYPTED connection; add sslmode=require (or verify-full)"
	default:
		return "the database is on another host and its connection string uses sslmode=" + mode + ", which allows an UNENCRYPTED connection; use sslmode=require (or verify-full)"
	}
}

var searchPrefixRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// Secret is a configuration value that must never be printed. Every
// formatting path (%s, %v, %+v, %#v, slog) yields "[redacted]".
type Secret string

// Reveal returns the secret. Use it only at the point of use.
func (s Secret) Reveal() string { return string(s) }

// IsSet reports whether a value is present.
func (s Secret) IsSet() bool { return s != "" }

func (s Secret) String() string {
	if s == "" {
		return ""
	}
	return "[redacted]"
}

// GoString implements fmt.GoStringer (%#v).
func (s Secret) GoString() string { return s.String() }

// LogValue implements slog.LogValuer.
func (s Secret) LogValue() slog.Value { return slog.StringValue(s.String()) }

// MarshalText keeps the value out of JSON and other encoders.
func (s Secret) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// resolveSearchDriver decides which search engine answers GET /v1/listings.
//
//	SEARCH_DRIVER=elasticsearch  Elasticsearch; ELASTICSEARCH_URL is required
//	                             (startup fails without it, like DATABASE_URL).
//	SEARCH_DRIVER=database       the database adapter, even when
//	                             ELASTICSEARCH_URL is set.
//	SEARCH_DRIVER unset          elasticsearch when ELASTICSEARCH_URL is set,
//	(or empty)                   otherwise database.
func resolveSearchDriver(raw string, urlSet bool) (string, error) {
	switch strings.ToLower(raw) {
	case SearchDriverElasticsearch:
		if !urlSet {
			return "", errors.New("SEARCH_DRIVER=elasticsearch requires ELASTICSEARCH_URL")
		}
		return SearchDriverElasticsearch, nil
	case SearchDriverDatabase:
		return SearchDriverDatabase, nil
	case "":
		if urlSet {
			return SearchDriverElasticsearch, nil
		}
		return SearchDriverDatabase, nil
	}
	return "", fmt.Errorf("SEARCH_DRIVER must be %q or %q", SearchDriverDatabase, SearchDriverElasticsearch)
}

// resolveMailDriver decides which mailer runs.
//
//	MAIL_DRIVER=resend  Resend; RESEND_API_KEY is required.
//	MAIL_DRIVER=log     the development log mailer, even when a key is set.
//	                    Refused outside development: it prints links that
//	                    are credentials and delivers nothing.
//	MAIL_DRIVER unset   resend when RESEND_API_KEY is set; otherwise log in
//	(or empty)          development and an error elsewhere.
func resolveMailDriver(raw, env string, keySet bool) (string, error) {
	switch strings.ToLower(raw) {
	case MailDriverResend:
		if !keySet {
			return "", errors.New("MAIL_DRIVER=resend requires RESEND_API_KEY")
		}
		return MailDriverResend, nil
	case MailDriverLog:
		if env != EnvDevelopment {
			return "", fmt.Errorf("MAIL_DRIVER=log is only allowed when APP_ENV=development (got %s): it sends nothing and logs sign-in links", env)
		}
		return MailDriverLog, nil
	case "":
		if keySet {
			return MailDriverResend, nil
		}
		if env == EnvDevelopment {
			return MailDriverLog, nil
		}
		return "", fmt.Errorf("RESEND_API_KEY is required when APP_ENV=%s: without it no email (verification, password reset) can be sent", env)
	}
	return "", fmt.Errorf("MAIL_DRIVER must be %q or %q", MailDriverLog, MailDriverResend)
}

// UseMemoryStore reports whether the process should run on the in-memory
// development stores. Load guarantees this is only ever true in development.
func (c Config) UseMemoryStore() bool { return c.DatabaseURL == "" }

// Load reads configuration from the process environment.
func Load() (Config, error) { return FromLookup(os.Getenv) }

// FromLookup builds a Config using get to resolve variables (injectable for tests).
func FromLookup(get func(string) string) (Config, error) {
	var errs []error
	val := func(key, def string) string {
		if v := strings.TrimSpace(get(key)); v != "" {
			return v
		}
		return def
	}

	cfg := Config{
		Env:               strings.ToLower(val("APP_ENV", EnvDevelopment)),
		HTTPAddr:          val("HTTP_ADDR", defaultHTTPAddr),
		DatabaseURL:       val("DATABASE_URL", ""),
		DatabaseDirectURL: val("DATABASE_DIRECT_URL", ""),
		DBMaxConns:        defaultDBMaxConns,
	}

	switch cfg.Env {
	case EnvDevelopment, EnvStaging, EnvProduction:
	default:
		errs = append(errs, fmt.Errorf("APP_ENV must be one of development, staging, production (got %q)", cfg.Env))
	}

	poolMode, err := parsePoolMode(val("DB_POOL_MODE", ""))
	if err != nil {
		errs = append(errs, err)
	}
	cfg.DBPoolMode = poolMode

	if raw := val("DB_MAX_CONNS", ""); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxDBMaxConns {
			errs = append(errs, fmt.Errorf("DB_MAX_CONNS must be an integer between 1 and %d", maxDBMaxConns))
		} else {
			cfg.DBMaxConns = int32(n)
		}
	}

	// Connection strings carry credentials: validate them without ever echoing the value.
	for _, kv := range []struct{ key, value string }{
		{"DATABASE_URL", cfg.DatabaseURL},
		{"DATABASE_DIRECT_URL", cfg.DatabaseDirectURL},
	} {
		if kv.value != "" && !strings.HasPrefix(kv.value, "postgres://") && !strings.HasPrefix(kv.value, "postgresql://") {
			errs = append(errs, fmt.Errorf("%s must start with postgres:// or postgresql://", kv.key))
		}
	}
	if cfg.DatabaseURL == "" && cfg.Env != EnvDevelopment {
		errs = append(errs, fmt.Errorf("DATABASE_URL is required when APP_ENV=%s (in-memory stores are development only)", cfg.Env))
	}

	origins, err := parseOrigins(val("CORS_ALLOWED_ORIGINS", defaultCORSOrigins))
	if err != nil {
		errs = append(errs, err)
	}
	cfg.CORSAllowedOrigins = origins

	proxies, err := parseTrustedProxies(val("TRUSTED_PROXIES", ""))
	if err != nil {
		errs = append(errs, err)
	}
	cfg.TrustedProxies = proxies

	// PUBLIC_WEB_URL is the setting; WEB_BASE_URL is its deprecated alias and
	// is only read when PUBLIC_WEB_URL is not set.
	cfg.PublicWebURL = strings.TrimRight(val("PUBLIC_WEB_URL", val("WEB_BASE_URL", defaultPublicWebURL)), "/")
	if u, err := url.Parse(cfg.PublicWebURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		errs = append(errs, errors.New("PUBLIC_WEB_URL must be an http(s) URL such as https://app.example.com"))
	}

	// Search. The address is validated without being echoed; the key never is.
	cfg.ElasticsearchURL = strings.TrimRight(val("ELASTICSEARCH_URL", ""), "/")
	if cfg.ElasticsearchURL != "" {
		if u, err := url.Parse(cfg.ElasticsearchURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			errs = append(errs, errors.New("ELASTICSEARCH_URL must be an http(s) URL without credentials, such as https://search.internal:9200"))
		}
	}
	cfg.ElasticsearchAPIKey = Secret(val("ELASTICSEARCH_API_KEY", ""))
	searchDriver, err := resolveSearchDriver(val("SEARCH_DRIVER", ""), cfg.ElasticsearchURL != "")
	if err != nil {
		errs = append(errs, err)
	}
	cfg.SearchDriver = searchDriver
	cfg.SearchIndexPrefix = strings.ToLower(val("SEARCH_INDEX_PREFIX", "rp365-"+cfg.Env))
	if !searchPrefixRe.MatchString(cfg.SearchIndexPrefix) {
		errs = append(errs, errors.New("SEARCH_INDEX_PREFIX must be 1-40 lower-case letters, digits or dashes, starting with a letter"))
	}
	cfg.SearchTimeout = defaultSearchTimeout
	if raw := val("SEARCH_TIMEOUT", ""); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil || v < 50*time.Millisecond || v > maxSearchTimeout {
			errs = append(errs, fmt.Errorf("SEARCH_TIMEOUT must be a Go duration between 50ms and %s, for example 800ms", maxSearchTimeout))
		} else {
			cfg.SearchTimeout = v
		}
	}

	// Email. The API key is never echoed, not even in an error.
	cfg.ResendAPIKey = Secret(val("RESEND_API_KEY", ""))
	cfg.ResendWebhookSecret = Secret(val("RESEND_WEBHOOK_SECRET", ""))
	cfg.MetricsAddr = strings.TrimSpace(val("METRICS_ADDR", ""))
	driver, err := resolveMailDriver(val("MAIL_DRIVER", ""), cfg.Env, cfg.ResendAPIKey.IsSet())
	if err != nil {
		errs = append(errs, err)
	}
	cfg.MailDriver = driver
	cfg.EmailFrom = val("EMAIL_FROM", DefaultEmailFrom)
	if _, err := mail.ParseAddress(cfg.EmailFrom); err != nil {
		errs = append(errs, errors.New("EMAIL_FROM must be an address such as \"RightProperty365 <no-reply@rightproperty365.com>\""))
	}
	cfg.EmailReplyTo = val("EMAIL_REPLY_TO", "")
	if cfg.EmailReplyTo != "" {
		if _, err := mail.ParseAddress(cfg.EmailReplyTo); err != nil {
			errs = append(errs, errors.New("EMAIL_REPLY_TO must be an email address"))
		}
	}

	// Seed users exist only in development; elsewhere the variable is ignored
	// so a stray value can never create known-password accounts.
	if cfg.Env == EnvDevelopment {
		cfg.DevSeedPassword = get("DEV_SEED_PASSWORD")
	}

	// The demo sign-in code. Refused (startup fails) anywhere but development
	// and staging, so a stray value can never weaken a production sign-in.
	// The value is never echoed.
	if code := val("AUTH_DEMO_CODE", ""); code != "" {
		switch {
		case cfg.Env != EnvDevelopment && cfg.Env != EnvStaging:
			errs = append(errs, fmt.Errorf("AUTH_DEMO_CODE is set but APP_ENV=%s: a demo sign-in code is only allowed in development or staging; remove AUTH_DEMO_CODE", cfg.Env))
		case !validDemoCode(code):
			errs = append(errs, fmt.Errorf("AUTH_DEMO_CODE must be %d to %d digits", minDemoCodeDigits, maxDemoCodeDigits))
		default:
			cfg.AuthDemoCode = Secret(code)
		}
	}

	cfg.AdminSessionTTL, cfg.AdminSessionIdleTTL = defaultAdminSessionTTL, defaultAdminSessionIdleTTL
	for _, d := range []struct {
		key string
		dst *time.Duration
	}{
		{"ADMIN_SESSION_TTL", &cfg.AdminSessionTTL},
		{"ADMIN_SESSION_IDLE_TTL", &cfg.AdminSessionIdleTTL},
	} {
		raw := val(d.key, "")
		if raw == "" {
			continue
		}
		v, err := time.ParseDuration(raw)
		if err != nil || v < time.Minute || v > maxAdminSessionTTL {
			errs = append(errs, fmt.Errorf("%s must be a Go duration between 1m and %s, for example 12h or 30m", d.key, maxAdminSessionTTL))
			continue
		}
		*d.dst = v
	}
	if cfg.AdminSessionIdleTTL > cfg.AdminSessionTTL {
		errs = append(errs, errors.New("ADMIN_SESSION_IDLE_TTL must not be longer than ADMIN_SESSION_TTL"))
	}

	// Administrator MFA (API 0.40.0). The key is validated without being echoed.
	if raw := val("LISTING_PACKAGE_REQUIRED", ""); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			errs = append(errs, errors.New("LISTING_PACKAGE_REQUIRED must be true or false"))
		} else {
			cfg.ListingPackageRequired = v
		}
	}
	cfg.PackageGraceDays = 14
	if raw := strings.ToLower(val("PACKAGE_GRACE_DAYS", "")); raw == "off" {
		cfg.PackageGraceDays = -1
	} else if raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 365 {
			errs = append(errs, errors.New("PACKAGE_GRACE_DAYS must be a whole number from 0 to 365, or off"))
		} else {
			cfg.PackageGraceDays = n
		}
	}
	days := func(key string, def int) int {
		raw := strings.ToLower(val(key, ""))
		if raw == "" {
			return def
		}
		if raw == "off" {
			return 0
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 90 {
			errs = append(errs, errors.New(key+" must be a whole number from 0 to 90, or off"))
			return def
		}
		return n
	}
	hours := func(key string, def int) int {
		raw := strings.ToLower(val(key, ""))
		if raw == "" {
			return def
		}
		if raw == "off" {
			return 0
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 720 {
			errs = append(errs, errors.New(key+" must be a whole number of hours from 0 to 720, or off"))
			return def
		}
		return n
	}
	cfg.RequestReminderHours = hours("REQUEST_REMINDER_HOURS", 24)
	cfg.RequestEscalationHours = hours("REQUEST_ESCALATION_HOURS", 72)
	cfg.RenewalInvoiceDays = days("RENEWAL_INVOICE_DAYS", 14)
	cfg.SubscriptionReminderDays = days("SUBSCRIPTION_REMINDER_DAYS", 7)
	if raw := val("RENEWAL_INVOICE_AUTO_ISSUE", ""); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			errs = append(errs, errors.New("RENEWAL_INVOICE_AUTO_ISSUE must be true or false"))
		} else {
			cfg.RenewalInvoiceAutoIssue = v
		}
	}
	if raw := val("LISTING_AUTO_APPROVE", ""); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			errs = append(errs, errors.New("LISTING_AUTO_APPROVE must be true or false"))
		} else {
			cfg.ListingAutoApprove = v
		}
	}
	cfg.NewListingNotifications = true
	if raw := val("NEW_LISTING_NOTIFICATIONS", ""); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			errs = append(errs, errors.New("NEW_LISTING_NOTIFICATIONS must be true or false"))
		} else {
			cfg.NewListingNotifications = v
		}
	}
	cfg.AdminAppSessions = true
	if raw := val("ADMIN_APP_SESSIONS", ""); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			errs = append(errs, errors.New("ADMIN_APP_SESSIONS must be true or false"))
		} else {
			cfg.AdminAppSessions = v
		}
	}
	cfg.AdminMFARequired = cfg.Env == EnvProduction
	if raw := val("ADMIN_MFA_REQUIRED", ""); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			errs = append(errs, errors.New("ADMIN_MFA_REQUIRED must be true or false"))
		} else {
			cfg.AdminMFARequired = v
		}
	}
	cfg.MFAEncryptionKey = Secret(val("MFA_ENCRYPTION_KEY", ""))
	if cfg.MFAEncryptionKey.IsSet() {
		if _, err := secretbox.ParseKey(cfg.MFAEncryptionKey.Reveal()); err != nil {
			errs = append(errs, errors.New("MFA_ENCRYPTION_KEY must be 32 random bytes in base64, for example the output of: openssl rand -base64 32"))
		}
	} else if cfg.AdminMFARequired && cfg.Env != EnvDevelopment {
		errs = append(errs, fmt.Errorf("MFA_ENCRYPTION_KEY is required when ADMIN_MFA_REQUIRED is true and APP_ENV=%s (generate one with: openssl rand -base64 32)", cfg.Env))
	}

	cfg.AnalyticsRawRetentionDays = defaultAnalyticsRawRetentionDays
	if raw := val("ANALYTICS_RAW_RETENTION_DAYS", ""); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 7 || n > 3650 {
			errs = append(errs, errors.New("ANALYTICS_RAW_RETENTION_DAYS must be a whole number of days from 7 to 3650"))
		} else {
			cfg.AnalyticsRawRetentionDays = n
		}
	}

	level, err := parseLevel(val("LOG_LEVEL", "info"))
	if err != nil {
		errs = append(errs, err)
	}
	cfg.LogLevel = level

	// Private file storage. The local driver writes to this machine's disk,
	// which is lost with the container and not shared between replicas, so it
	// is refused outside development.
	cfg.StorageDriver = strings.ToLower(val("STORAGE_DRIVER", ""))
	if cfg.StorageDriver == "" && cfg.Env == EnvDevelopment {
		cfg.StorageDriver = StorageDriverLocal
	}
	cfg.StorageLocalDir = val("STORAGE_LOCAL_DIR", defaultStorageLocalDir)
	cfg.S3Endpoint = val("S3_ENDPOINT", "")
	cfg.S3Bucket = val("S3_BUCKET", "")
	cfg.S3AccessKey = val("S3_ACCESS_KEY", "")
	cfg.S3SecretKey = Secret(val("S3_SECRET_KEY", ""))
	cfg.S3Region = val("S3_REGION", defaultS3Region)
	cfg.S3UsePathStyle = true
	if raw := val("S3_USE_PATH_STYLE", ""); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			errs = append(errs, errors.New("S3_USE_PATH_STYLE must be true or false"))
		}
		cfg.S3UsePathStyle = v
	}
	switch cfg.StorageDriver {
	case StorageDriverLocal:
		if cfg.Env != EnvDevelopment {
			errs = append(errs, fmt.Errorf("STORAGE_DRIVER=local is development only; APP_ENV=%s must use STORAGE_DRIVER=s3", cfg.Env))
		}
	case StorageDriverS3:
		if u, err := url.Parse(cfg.S3Endpoint); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			errs = append(errs, errors.New("S3_ENDPOINT must be an http(s) URL without credentials, such as https://minio.internal:9000"))
		}
		if cfg.S3Bucket == "" || cfg.S3AccessKey == "" || !cfg.S3SecretKey.IsSet() {
			errs = append(errs, errors.New("STORAGE_DRIVER=s3 needs S3_BUCKET, S3_ACCESS_KEY and S3_SECRET_KEY"))
		}
	case "":
		errs = append(errs, fmt.Errorf("STORAGE_DRIVER is required when APP_ENV=%s and must be s3", cfg.Env))
	default:
		errs = append(errs, errors.New("STORAGE_DRIVER must be local or s3"))
	}

	// Push: nothing here can fail; push.Open decides and logs one line.
	cfg.FCMProjectID = val("FCM_PROJECT_ID", "")
	cfg.FCMServiceAccountJSON = Secret(val("FCM_SERVICE_ACCOUNT_JSON", ""))
	cfg.FCMServiceAccountFile = val("FCM_SERVICE_ACCOUNT_FILE", "")

	// Malware scanning: off unless MALWARE_SCANNER=clamav (the ClamAV host
	// is the operator's to provide).
	cfg.MalwareScanner = strings.ToLower(val("MALWARE_SCANNER", MalwareScannerNone))
	cfg.ClamdAddress = val("CLAMD_ADDRESS", "")
	cfg.MalwareScanTimeout = defaultMalwareScanTimeout
	if raw := val("MALWARE_SCAN_TIMEOUT", ""); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil || v < time.Second || v > 10*time.Minute {
			errs = append(errs, errors.New("MALWARE_SCAN_TIMEOUT must be a Go duration between 1s and 10m, for example 60s"))
		} else {
			cfg.MalwareScanTimeout = v
		}
	}
	cfg.MalwareScanMaxBytes = defaultMalwareScanMaxBytes
	if raw := val("MALWARE_SCAN_MAX_BYTES", ""); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < minMalwareScanMaxBytes || v > 4<<30 {
			errs = append(errs, fmt.Errorf("MALWARE_SCAN_MAX_BYTES must be a number of bytes from %d (the largest upload) to 4294967296, and equal clamd's StreamMaxLength", minMalwareScanMaxBytes))
		} else {
			cfg.MalwareScanMaxBytes = v
		}
	}
	switch cfg.MalwareScanner {
	case MalwareScannerNone:
	case MalwareScannerClamAV:
		if host, port, err := net.SplitHostPort(cfg.ClamdAddress); err != nil || host == "" || port == "" {
			errs = append(errs, errors.New("MALWARE_SCANNER=clamav needs CLAMD_ADDRESS as host:port, for example clamav.internal:3310"))
		}
	default:
		errs = append(errs, errors.New("MALWARE_SCANNER must be none or clamav"))
	}

	// Online payment: off unless PAYMENT_GATEWAY names a driver. Only the
	// fake one exists, and never in production.
	cfg.PaymentGateway = strings.ToLower(val("PAYMENT_GATEWAY", PaymentGatewayNone))
	cfg.PaymentFakeWebhookSecret = Secret(val("PAYMENT_FAKE_WEBHOOK_SECRET", ""))
	cfg.PaymentReconcileAfter = defaultPaymentReconcileAfter
	if raw := val("PAYMENT_RECONCILE_AFTER", ""); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil || v < time.Minute || v > 24*time.Hour {
			errs = append(errs, errors.New("PAYMENT_RECONCILE_AFTER must be a Go duration between 1m and 24h, for example 15m"))
		} else {
			cfg.PaymentReconcileAfter = v
		}
	}
	switch cfg.PaymentGateway {
	case PaymentGatewayNone:
	case PaymentGatewayFake:
		if cfg.Env == EnvProduction {
			errs = append(errs, errors.New("PAYMENT_GATEWAY=fake is refused when APP_ENV=production: it charges nothing and activates subscriptions for free"))
		}
		if s := cfg.PaymentFakeWebhookSecret; s.IsSet() && len(s.Reveal()) < 16 {
			errs = append(errs, errors.New("PAYMENT_FAKE_WEBHOOK_SECRET must be at least 16 characters (or unset for a random one)"))
		}
	default:
		errs = append(errs, fmt.Errorf("PAYMENT_GATEWAY must be one of %s (no real provider is built yet)", strings.Join(PaymentGateways(), ", ")))
	}

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}
	return cfg, nil
}

// Length bounds of AUTH_DEMO_CODE. Real sign-in codes have 6 digits.
const (
	minDemoCodeDigits = 4
	maxDemoCodeDigits = 6
)

func validDemoCode(code string) bool {
	if len(code) < minDemoCodeDigits || len(code) > maxDemoCodeDigits {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

// DemoCodeWarning is the startup warning logged once when a demo sign-in code
// is active. It never contains the code.
const DemoCodeWarning = "AUTH_DEMO_CODE is set: a DEMO sign-in code is accepted for every sign-in in this environment (development/staging only; never in production)"

func parseOrigins(raw string) ([]string, error) {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		o := strings.TrimRight(strings.TrimSpace(part), "/")
		if o == "" {
			continue
		}
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			return nil, fmt.Errorf("CORS_ALLOWED_ORIGINS entry %q must be an exact origin such as https://app.example.com (wildcards are not allowed)", o)
		}
		if strings.Contains(u.Host, "*") {
			return nil, fmt.Errorf("CORS_ALLOWED_ORIGINS entry %q must not contain wildcards", o)
		}
		out = append(out, o)
	}
	if len(out) == 0 {
		return nil, errors.New("CORS_ALLOWED_ORIGINS must contain at least one origin")
	}
	return out, nil
}

func parseLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(raw) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return slog.LevelInfo, fmt.Errorf("LOG_LEVEL must be one of debug, info, warn, error (got %q)", raw)
}

// parseTrustedProxies reads TRUSTED_PROXIES: addresses or CIDR networks,
// comma-separated. A network that covers every address is refused: it would
// let any caller choose the address it is rate limited by.
func parseTrustedProxies(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(item)
		if err != nil {
			addr, aerr := netip.ParseAddr(item)
			if aerr != nil {
				return nil, fmt.Errorf("TRUSTED_PROXIES entry %q must be an IP address or a network such as 10.42.0.0/16", item)
			}
			prefix = netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen())
		}
		if prefix.Bits() == 0 {
			return nil, fmt.Errorf("TRUSTED_PROXIES entry %q trusts every address; name the proxy's own address or network", item)
		}
		out = append(out, prefix.Masked())
	}
	return out, nil
}

// LoadDotEnv sets variables from a KEY=VALUE file for local development.
// A missing file is not an error. Deployed environments should inject real
// env vars instead.
//
// Precedence: a variable that is PRESENT in the process environment always
// wins, even when its value is empty. So `RESEND_API_KEY= go run ./cmd/api`
// runs without a key although .env has one, and `MAIL_DRIVER=log` in the
// environment overrides whatever .env says.
func LoadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(strings.TrimPrefix(key, "export "))
		value = strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); !exists {
			if err := os.Setenv(key, value); err != nil {
				return err
			}
		}
	}
	return sc.Err()
}
