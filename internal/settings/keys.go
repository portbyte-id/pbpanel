package settings

import (
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/portbyte-id/server-panel/internal/cache"
	"github.com/portbyte-id/server-panel/internal/cron"
	"github.com/portbyte-id/server-panel/internal/webroots"
)

// KeyPanelDomain is the host name the panel is bound to. Empty means no binding.
// The HTTP layer reads it on every request, so a change applies without a restart.
const KeyPanelDomain = "panel.domain"

// Groups shown on the Settings page, in this order.
const (
	groupPanel    = "Panel"
	groupSites    = "Sites"
	groupLogin    = "Login"
	groupSession  = "Session"
	groupPHP      = "PHP"
	groupFiles    = "Files"
	groupTLS      = "TLS"
	groupFirewall = "Firewall"
	groupCron     = "Cron"
	groupLogs     = "Logs"
	groupRuntimes = "Runtimes"
	groupNotify   = "Notifications"
	groupMetrics  = "Metrics"
)

// Prebuilt runtime settings. nginx can be taken from a build a CI job already
// compiled instead of being compiled on this host. Both are read at the start of
// every build, so a change applies to the next one.
const (
	// KeyRuntimesPrebuilt turns the shortcut on. Off by default: it makes the
	// panel download a program it then runs as root, so it is an operator's choice.
	KeyRuntimesPrebuilt = "runtimes.prebuilt"
	// KeyRuntimesURL is where the index and the packages are published.
	KeyRuntimesURL = "runtimes.url"
	// DefaultRuntimesURL is the rolling release the project's CI publishes to.
	DefaultRuntimesURL = "https://github.com/portbyte-id/pbpanel/releases/download/runtimes"
)

// validateRuntimesURL accepts an https URL, or http on a loopback address. A
// package is unpacked as root, so it never travels in clear.
func validateRuntimesURL(value string) error {
	u, err := url.Parse(value)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("must be a plain URL such as https://example.com/runtimes")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if h := u.Hostname(); h == "localhost" || h == "127.0.0.1" || h == "::1" {
			return nil
		}
	}
	return errors.New("must start with https://")
}

// Firewall settings. The Turnstile keys are shared by every site whose challenge
// page uses Turnstile; the site key is public and the secret is checked on each
// visitor's token, so both are read on every request.
const (
	// KeyWAFTurnstileSiteKey is the Turnstile site key the challenge page loads.
	KeyWAFTurnstileSiteKey = "waf.turnstile.site_key"
	// KeyWAFTurnstileSecret is the Turnstile secret key tokens are checked with.
	KeyWAFTurnstileSecret = "waf.turnstile.secret"
)

// Cron and log settings.
const (
	// KeyCronAllowShell permits cron jobs of kind "shell". It is read on every
	// create, update and run, so it applies without a restart.
	KeyCronAllowShell = "cron.allow_shell"
	// KeyLogsRotateMaxBytes is the size at which a panel-owned log is rotated.
	KeyLogsRotateMaxBytes = "logs.rotate.max_bytes"
	// KeyLogsRotateMaxAge is how long a log may go unwritten before it is cut
	// whatever its size is.
	KeyLogsRotateMaxAge = "logs.rotate.max_age"
	// KeyLogsRotateKeep is how many rotated files are kept per log.
	KeyLogsRotateKeep = "logs.rotate.keep"
	// KeyLogsRotateRetainAge is how long a rotated file is kept, independently
	// of the count.
	KeyLogsRotateRetainAge = "logs.rotate.retain_age"
)

// File manager settings. Sizes are bytes.
const (
	KeyFMEditorMaxBytes     = "fm.editor.max_bytes"
	KeyFMChunkMaxBytes      = "fm.upload.chunk_max_bytes"
	KeyFMUploadSweepAge     = "fm.upload.sweep_age"
	KeyFMTrashMaxBytes      = "fm.trash.max_bytes"
	KeyFMTrashRetentionDays = "fm.trash.retention_days"
	KeyFMArchiveMaxBytes    = "fm.archive.max_bytes"
	KeyFMArchiveMaxEntries  = "fm.archive.max_entries"
)

// Disk explorer settings. The daily scan, the scan's stored depth and the number
// of kept scans read them.
const (
	KeyDUSchedule   = "du.schedule"
	KeyDUMinUsedPct = "du.min_used_pct"
	KeyDUKeepScans  = "du.keep_scans"
	KeyDUMaxDepth   = "du.max_depth"
)

// DefaultDUMinUsedPct is the registry default of du.min_used_pct, used where no
// registry is wired.
const DefaultDUMinUsedPct = 50

// validateDUSchedule accepts a five-field cron schedule the scheduler can parse.
func validateDUSchedule(value string) error {
	if _, err := cron.ParseSchedule(strings.TrimSpace(value)); err != nil {
		return fmt.Errorf("must be a five-field cron schedule such as 23 4 * * *: %w", err)
	}
	return nil
}

// TLS settings. The certificate issuer and the renewal job read them; the
// defaults cannot burn the production rate limits on a fresh install.
const (
	// KeyTLSACMEDirectory is the ACME directory URL new orders go to.
	KeyTLSACMEDirectory = "tls.acme.directory"
	// KeyTLSRenewDaysBefore is how many days before expiry a certificate is renewed.
	KeyTLSRenewDaysBefore = "tls.renew.days_before"
	// KeyTLSPanelAutoIP turns on the automatic IP-address certificate for the
	// panel's own listener on a host with a public IP.
	KeyTLSPanelAutoIP = "tls.panel.auto_ip"

	// KeyTLSACMEEABKid and KeyTLSACMEEABHMACKey are the External Account
	// Binding credentials a CA such as Google Public CA requires at account
	// registration. They are read when an account is first registered.
	KeyTLSACMEEmail      = "tls.acme.email"
	KeyTLSACMEEABKid     = "tls.acme.eab_kid"
	KeyTLSACMEEABHMACKey = "tls.acme.eab_hmac_key"

	// KeyTLSACMEKeyType is the private key every new certificate is made with.
	// It is read on each order, renewals included, so a change applies to the
	// next renewal.
	KeyTLSACMEKeyType = "tls.acme.key_type"

	// DefaultACMEDirectory is Let's Encrypt staging. Staging certificates are
	// not trusted by browsers; switching to production is a deliberate act.
	DefaultACMEDirectory = "https://acme-staging-v02.api.letsencrypt.org/directory"

	// ACMEDirectoryLetsEncrypt is Let's Encrypt production.
	ACMEDirectoryLetsEncrypt = "https://acme-v02.api.letsencrypt.org/directory"
	// ACMEDirectoryGoogle is Google Public CA production. It needs EAB.
	ACMEDirectoryGoogle = "https://dv.acme-v02.api.pki.goog/directory"
	// ACMEDirectoryGoogleStaging is Google Public CA's test endpoint. It needs EAB.
	ACMEDirectoryGoogleStaging = "https://dv.acme-v02.test-api.pki.goog/directory"
)

// nonNegativeDuration accepts a duration, zero included: for the log-rotation
// keys, zero is not a missing value but "this half of the policy is off", which
// is what keeps a key able to restore the size-only behaviour exactly.
func nonNegativeDuration(value string) error {
	d, err := time.ParseDuration(value)
	if err != nil {
		return errors.New("must be a duration such as 24h, or 0s to turn it off")
	}
	if d < 0 {
		return errors.New("must not be negative")
	}
	return nil
}

func validateOptionalEmail(value string) error {
	if value == "" {
		return nil
	}
	if _, err := mail.ParseAddress(value); err != nil || strings.ContainsAny(value, "<> ,;") {
		return errors.New("must be an email address such as ops@example.com")
	}
	return nil
}

// acmeDirectoryLabels names each offered CA endpoint on the Settings page.
var acmeDirectoryLabels = map[string]string{
	DefaultACMEDirectory:       "Let's Encrypt (staging, not trusted by browsers)",
	ACMEDirectoryLetsEncrypt:   "Let's Encrypt (production)",
	ACMEDirectoryGoogle:        "Google Public CA (production, needs EAB)",
	ACMEDirectoryGoogleStaging: "Google Public CA (staging, needs EAB)",
}

// acmeKeyTypes is what tls.acme.key_type offers, in Settings page order, and
// acmeKeyTypeLabels names each one. The values are spelled out rather than
// imported: settings must not depend on the ACME client. A test in internal/tls
// keeps the two lists in agreement.
var (
	acmeKeyTypes = []string{"ec256", "ec384", "ec521", "rsa2048", "rsa4096"}

	acmeKeyTypeDefault = "ec256"

	acmeKeyTypeLabels = map[string]string{
		"ec256":   "ECDSA P-256 (fastest, the default)",
		"ec384":   "ECDSA P-384 (a stronger EC key)",
		"ec521":   "ECDSA P-521 (largest EC key; some old clients do not accept it)",
		"rsa2048": "RSA 2048 (works with the oldest clients)",
		"rsa4096": "RSA 4096 (largest RSA key; slower handshakes)",
	}
)

// KeyPHPVersions names the versions offered on the PHP page.
const KeyPHPVersions = "php.versions"

var phpVersionsRe = regexp.MustCompile(`^[0-9]\.[0-9]{1,2}(\s*,\s*[0-9]\.[0-9]{1,2})*$`)

func validatePHPVersions(value string) error {
	if !phpVersionsRe.MatchString(strings.TrimSpace(value)) {
		return errors.New("must be PHP versions separated by commas, for example 8.3,8.4")
	}
	return nil
}

// KeySitesWebRoots is the folders outside the sites tree that a site may use as
// its web root. Changing it recreates the running nginx and PHP containers, which
// is why the registry's subscribers apply it (see cmd/panel).
const KeySitesWebRoots = "sites.web_roots"

// KeySitesIsolateNew gives every new PHP site its own user (site-isolation plan
// D12). It is read on every create, so a change applies to the next site. Off
// until the isolation host gate has passed on a release.
const KeySitesIsolateNew = "sites.isolate_new"

// Page cache defaults (caching plan 4.4). A cache setting saved without a size or
// zone takes these; the site's own values are stored with it.
const (
	// KeyCacheDefaultMaxSize is the size cap of a new site cache, such as "1g".
	KeyCacheDefaultMaxSize = "cache.default_max_size"
	// KeyCacheZoneMB is the key index size of a new site cache, in megabytes.
	KeyCacheZoneMB = "cache.zone_mb"
)

// validateCacheDefaultSize accepts a size the cache can use: megabytes or
// gigabytes inside the cache package's bounds.
func validateCacheDefaultSize(value string) error {
	mb, err := cache.ParseSizeMB(value)
	if err != nil {
		return err
	}
	if mb < cache.MinMaxSizeMB || mb > cache.MaxMaxSizeMB {
		return fmt.Errorf("must be %dm to %dm", cache.MinMaxSizeMB, cache.MaxMaxSizeMB)
	}
	return nil
}

// webRootsInstallRoot is the install root the allowlist is checked against,
// written out because install imports settings. install.DefaultRoot is the same
// value; the apply path checks again against the installed root.
const webRootsInstallRoot = "/www"

func validateWebRoots(value string) error {
	roots, err := webroots.Parse(value, webRootsInstallRoot)
	if err != nil {
		return err
	}
	// Docker creates a missing bind-mount source, as root, so a typo would leave
	// an empty folder behind the moment the containers are recreated.
	for _, r := range roots {
		if fi, err := os.Stat(r); err != nil || !fi.IsDir() {
			return fmt.Errorf("%q is not an existing folder; create it first", r)
		}
	}
	return nil
}

// defaultKeys is the panel's key table. Every key here is a setting the panel
// actually reads; a key nobody reads is a dead setting on the Settings page.
func defaultKeys() []key {
	return append(coreKeys(), analyticsKeys()...)
}

func coreKeys() []key {
	return []key{
		{
			meta: Meta{
				Name:            "panel.port",
				Type:            TypePort,
				Default:         "8443",
				RestartRequired: true,
				Description:     "HTTPS port the panel listens on.",
				Group:           groupPanel,
			},
		},
		{
			meta: Meta{
				Name:            "panel.bind",
				Type:            TypeString,
				Default:         "0.0.0.0",
				RestartRequired: true,
				Description:     "Address the panel listens on. Use 127.0.0.1 to keep it off the network.",
				Group:           groupPanel,
			},
			check: validateAddr,
		},
		{
			meta: Meta{
				Name:     KeyPanelDomain,
				Type:     TypeString,
				Default:  "",
				Optional: true,
				Description: "Domain the panel answers on. When set, a request for any other host name, " +
					"an IP address included, is refused. Empty turns the binding off. Open the panel at this " +
					"domain to set it. From a console, `pbp domain-binding remove` clears it.",
				Group: groupPanel,
			},
			check: validateBindingDomain,
		},
		{
			meta: Meta{
				Name:        "login.max_attempts",
				Type:        TypeInt,
				Default:     "5",
				Description: "Failed logins allowed from one address before it is locked out.",
				Group:       groupLogin,
			},
			check: rangeInt(1, 1000),
		},
		{
			meta: Meta{
				Name:        "login.lockout",
				Type:        TypeDuration,
				Default:     "15m",
				Description: "How long an address stays locked out after too many failed logins.",
				Group:       groupLogin,
			},
			check: positiveDuration,
		},
		{
			meta: Meta{
				Name:        "session.idle_timeout",
				Type:        TypeDuration,
				Default:     "30m",
				Description: "A session with no request for this long is logged out.",
				Group:       groupSession,
			},
			check: positiveDuration,
		},
		{
			meta: Meta{
				Name:        KeyPHPVersions,
				Type:        TypeString,
				Default:     "8.3,8.4,8.5",
				Description: "PHP versions offered on the PHP page, separated by commas. Each needs an official php:<version>-fpm image.",
				Group:       groupPHP,
			},
			check: validatePHPVersions,
		},
		{
			meta: Meta{
				Name:        KeySitesWebRoots,
				Type:        TypeString,
				Optional:    true,
				Description: "Folders outside /www/services/sites that a site may use as its web root, separated by commas, for example /www/wwwroot. nginx reads them read-only and PHP reads and writes them. A change recreates the running nginx and PHP containers. Remove a folder only after no site uses it.",
				Group:       groupSites,
			},
			check: validateWebRoots,
		},
		{
			meta: Meta{
				Name:        KeySitesIsolateNew,
				Type:        TypeBool,
				Default:     "false",
				Description: "Give each new PHP site its own system user, so its PHP cannot read or change another site's files. Existing sites are not changed; isolate them from their Isolation section. A site whose isolation fails is still created, and the failure is reported as a warning.",
				Group:       groupSites,
			},
		},
		{
			meta: Meta{
				Name:        KeyCacheDefaultMaxSize,
				Type:        TypeString,
				Default:     "1g",
				Description: "Largest size on disk a new site cache may use, such as 1g or 512m. Each site's own size is saved with its cache settings, so a change applies to the sites saved after it.",
				Group:       groupSites,
			},
			check: validateCacheDefaultSize,
		},
		{
			meta: Meta{
				Name:        KeyCacheZoneMB,
				Type:        TypeInt,
				Default:     "10",
				Description: "Shared memory, in megabytes, for the index of each site's cache. About 80 000 cached responses fit in 10 MB. Applies when the site's cache is saved.",
				Group:       groupSites,
			},
			check: rangeInt(1, 1024),
		},
		{
			meta: Meta{
				Name:        KeyFMEditorMaxBytes,
				Type:        TypeInt,
				Default:     "2097152",
				Description: "Largest file, in bytes, the text editor opens or saves.",
				Group:       groupFiles,
			},
			check: rangeInt(1024, 256<<20),
		},
		{
			meta: Meta{
				Name:        KeyFMChunkMaxBytes,
				Type:        TypeInt,
				Default:     "8388608",
				Description: "Largest upload chunk, in bytes, the server accepts. The browser sends smaller ones.",
				Group:       groupFiles,
			},
			check: rangeInt(64<<10, 64<<20),
		},
		{
			meta: Meta{
				Name:        KeyFMUploadSweepAge,
				Type:        TypeDuration,
				Default:     "24h",
				Description: "An unfinished upload idle for this long is deleted.",
				Group:       groupFiles,
			},
			check: positiveDuration,
		},
		{
			meta: Meta{
				Name:        KeyFMTrashMaxBytes,
				Type:        TypeInt,
				Default:     "10737418240",
				Description: "Size limit of the recycle bin in bytes. The oldest entries are purged past it, and one item larger than this must be deleted permanently. 0 means no limit.",
				Group:       groupFiles,
			},
			check: rangeInt(0, 1<<50),
		},
		{
			meta: Meta{
				Name:        KeyFMTrashRetentionDays,
				Type:        TypeInt,
				Default:     "30",
				Description: "Days a deleted item stays in the recycle bin before the daily purge removes it. 0 keeps items until the size limit evicts them.",
				Group:       groupFiles,
			},
			check: rangeInt(0, 3650),
		},
		{
			meta: Meta{
				Name:        KeyFMArchiveMaxBytes,
				Type:        TypeInt,
				Default:     "21474836480",
				Description: "Most bytes one archive extraction may write. Guards against decompression bombs.",
				Group:       groupFiles,
			},
			check: rangeInt(1<<20, 1<<50),
		},
		{
			meta: Meta{
				Name:        KeyFMArchiveMaxEntries,
				Type:        TypeInt,
				Default:     "200000",
				Description: "Most entries one archive extraction may contain.",
				Group:       groupFiles,
			},
			check: rangeInt(1, 10_000_000),
		},
		{
			meta: Meta{
				Name:        KeyDUSchedule,
				Type:        TypeString,
				Default:     "23 4 * * *",
				Description: "When the disk-scan job scans the mounts that are filling up. Applied on each start, so a schedule set on the Cron page holds until the next restart.",
				Group:       groupFiles,
			},
			check: validateDUSchedule,
		},
		{
			meta: Meta{
				Name:        KeyDUMinUsedPct,
				Type:        TypeInt,
				Default:     "50",
				Description: "A mount at least this percent full is scanned by the daily disk scan. Zero scans every mount.",
				Group:       groupFiles,
			},
			check: rangeInt(0, 100),
		},
		{
			meta: Meta{
				Name:        KeyDUKeepScans,
				Type:        TypeInt,
				Default:     "2",
				Description: "How many finished disk scans are kept per mount. The growth view compares the two newest.",
				Group:       groupFiles,
			},
			check: rangeInt(2, 30),
		},
		{
			meta: Meta{
				Name:        KeyDUMaxDepth,
				Type:        TypeInt,
				Default:     "12",
				Description: "How many folder levels a disk scan stores. Deeper folders are counted into their parent.",
				Group:       groupFiles,
			},
			check: rangeInt(1, 64),
		},
		{
			meta: Meta{
				Name:    KeyTLSACMEDirectory,
				Type:    TypeEnum,
				Default: DefaultACMEDirectory,
				Allowed: []string{
					DefaultACMEDirectory, ACMEDirectoryLetsEncrypt,
					ACMEDirectoryGoogle, ACMEDirectoryGoogleStaging,
				},
				Labels:      acmeDirectoryLabels,
				Description: "Certificate authority certificates are ordered from. The default is the Let's Encrypt staging endpoint, whose certificates browsers do not trust; choose a production CA to issue real ones. Google Public CA needs the two EAB settings below and does not issue IP-address certificates.",
				Group:       groupTLS,
			},
		},
		{
			meta: Meta{
				Name:        KeyTLSACMEEmail,
				Type:        TypeString,
				Optional:    true,
				Description: "Contact email registered with the CA when the panel creates an account. Required by Google Public CA; optional for Let's Encrypt. An email typed on a single certificate order takes precedence.",
				Group:       groupTLS,
			},
			check: validateOptionalEmail,
		},
		{
			meta: Meta{
				Name:        KeyTLSACMEEABKid,
				Type:        TypeString,
				Optional:    true,
				Description: "External Account Binding key ID, from `gcloud publicca external-account-keys create`. Required by Google Public CA, ignored by Let's Encrypt. Used when the panel first registers an account at that CA.",
				Group:       groupTLS,
			},
		},
		{
			meta: Meta{
				Name:        KeyTLSACMEEABHMACKey,
				Type:        TypeString,
				Optional:    true,
				Secret:      true,
				Description: "External Account Binding HMAC key (base64url, as Google prints it). Pair with the key ID above.",
				Group:       groupTLS,
			},
		},
		{
			meta: Meta{
				Name:        KeyTLSACMEKeyType,
				Type:        TypeEnum,
				Default:     acmeKeyTypeDefault,
				Allowed:     acmeKeyTypes,
				Labels:      acmeKeyTypeLabels,
				Description: "The private key a certificate is made with when the panel issues one, for sites and for the panel itself. It is read on every order, renewals included, so a change here re-keys the certificates already in place on their next renewal; one that chose its own key on issue keeps it.",
				Group:       groupTLS,
			},
		},
		{
			meta: Meta{
				Name:        KeyTLSRenewDaysBefore,
				Type:        TypeInt,
				Default:     "30",
				Description: "A certificate is renewed when it has this many days or fewer left.",
				Group:       groupTLS,
			},
			check: rangeInt(1, 60),
		},
		{
			meta: Meta{
				Name:        KeyTLSPanelAutoIP,
				Type:        TypeBool,
				Default:     "true",
				Description: "When this host has a public IPv4 address on one of its own interfaces (not behind NAT), request an IP-address certificate for the panel from the ACME directory and keep it renewed. It never replaces a certificate you uploaded or one issued for a host name. Port 80 must be reachable from the internet.",
				Group:       groupTLS,
			},
		},
		{
			meta: Meta{
				Name:        KeyWAFTurnstileSiteKey,
				Type:        TypeString,
				Optional:    true,
				Description: "Cloudflare Turnstile site key the challenge page of every site that uses Turnstile loads. Leave empty until a site uses Turnstile. Changes apply to the next visitor, with no reload.",
				Group:       groupFirewall,
			},
			check: validateOptionalTurnstileSiteKey,
		},
		{
			meta: Meta{
				Name:        KeyWAFTurnstileSecret,
				Type:        TypeString,
				Optional:    true,
				Secret:      true,
				Description: "Cloudflare Turnstile secret key the panel checks each visitor's token with. Read on every check, so a change needs no reload.",
				Group:       groupFirewall,
			},
			check: validateOptionalTurnstileSecret,
		},
		{
			meta: Meta{
				Name:        KeyCronAllowShell,
				Type:        TypeBool,
				Default:     "false",
				Description: "Allow cron jobs that run a shell script. Off by default: a shell job runs whatever text it holds as the account it names. Argv and script-file jobs are always allowed.",
				Group:       groupCron,
			},
		},
		{
			meta: Meta{
				Name:            KeyLogsRotateMaxBytes,
				Type:            TypeInt,
				Default:         "52428800",
				RestartRequired: true,
				Description:     "A panel-owned log (site, audit, supervisor) is rotated once it reaches this many bytes. Checked hourly.",
				Group:           groupLogs,
			},
			check: rangeInt(1<<20, 1<<40),
		},
		{
			meta: Meta{
				Name:            KeyLogsRotateKeep,
				Type:            TypeInt,
				Default:         "7",
				RestartRequired: true,
				Description:     "Rotated files kept per log; the oldest is deleted when a new one is made.",
				Group:           groupLogs,
			},
			check: rangeInt(1, 365),
		},
		{
			meta: Meta{
				Name:            KeyLogsRotateMaxAge,
				Type:            TypeDuration,
				Default:         "168h",
				RestartRequired: true,
				Description:     "A panel-owned log is rotated once nothing has been written to it for this long, even if it is small, so a log that went quiet is still cut. A log that is still being written to is never rotated this way; it is cut by size instead. Checked hourly. Set 0s to rotate on size alone.",
				Group:           groupLogs,
			},
			check: nonNegativeDuration,
		},
		{
			meta: Meta{
				Name:            KeyLogsRotateRetainAge,
				Type:            TypeDuration,
				Default:         "720h",
				RestartRequired: true,
				Description:     "A rotated file is deleted once it has been rotated for this long, whatever the keep count says, so the retention is measured in days and not only in files. A rotated file's age counts from the moment it was cut. Checked hourly. Set 0s to keep by count alone.",
				Group:           groupLogs,
			},
			check: nonNegativeDuration,
		},
		{
			meta: Meta{
				Name:        KeyRuntimesPrebuilt,
				Type:        TypeBool,
				Default:     "false",
				Description: "Install nginx from a build the project's CI already compiled, instead of compiling it on this host. A package is used only when it was made for this exact distro, release and architecture, under this install root, from the recipe this panel ships, and its sha256 matches the published index; otherwise the panel compiles as before. It downloads a program that then runs as root, so it is off until you choose it.",
				Group:       groupRuntimes,
			},
		},
		{
			meta: Meta{
				Name:        KeyRuntimesURL,
				Type:        TypeString,
				Default:     DefaultRuntimesURL,
				Description: "Where prebuilt packages are published: a folder holding index.json and the packages it lists. Must be https. Change it to use a fork or a mirror.",
				Group:       groupRuntimes,
			},
			check: validateRuntimesURL,
		},
		{
			meta: Meta{
				Name:        KeyNotifyEnabled,
				Type:        TypeBool,
				Default:     "true",
				Description: "Deliver notifications to channels. Off: events still reach the bell, and nothing is sent.",
				Group:       groupNotify,
			},
		},
		{
			meta: Meta{
				Name:        KeyNotifyDedupeWindow,
				Type:        TypeDuration,
				Default:     "6h",
				Description: "A condition that is already reported on a channel is not sent again within this window. A higher severity is sent at once.",
				Group:       groupNotify,
			},
			check: positiveDuration,
		},
		{
			meta: Meta{
				Name:        KeyNotifyRatePerHour,
				Type:        TypeInt,
				Default:     "30",
				Description: "Most notifications one channel sends per hour. Above it, deliveries are logged as suppressed.",
				Group:       groupNotify,
			},
			check: rangeInt(1, 10000),
		},
		{
			meta: Meta{
				Name:        KeyNotifyEventsKeep,
				Type:        TypeInt,
				Default:     "1000",
				Description: "Newest events kept in the notification list. Older ones are removed.",
				Group:       groupNotify,
			},
			check: rangeInt(10, 100000),
		},
		{
			meta: Meta{
				Name:        KeyNotifyEventsRetainAge,
				Type:        TypeDuration,
				Default:     "720h",
				Description: "Events older than this are removed from the notification list, whatever the count.",
				Group:       groupNotify,
			},
			check: positiveDuration,
		},
		{
			meta: Meta{
				Name:        KeyNotifyPanelURL,
				Type:        TypeString,
				Default:     "",
				Optional:    true,
				Description: "Address of this panel as seen from outside, used for links in messages. Must be https. Empty uses the panel domain when one is set.",
				Group:       groupNotify,
			},
			check: validateNotifyPanelURL,
		},
		{
			meta: Meta{
				Name:        KeyNotifyLabel,
				Type:        TypeString,
				Default:     "",
				Optional:    true,
				Description: "Name of this host in messages. Empty uses the machine's host name.",
				Group:       groupNotify,
			},
		},
		{
			meta: Meta{
				Name:        KeyMetricsEnabled,
				Type:        TypeBool,
				Default:     "true",
				Description: "Keep a history of CPU, load, memory, disks, network, services and site traffic, and evaluate alert thresholds against it. Off: nothing more is recorded and no alert is evaluated; the live dashboard is unchanged and the stored history is kept until you clear it.",
				Group:       groupMetrics,
			},
		},
		{
			meta: Meta{
				Name:        KeyMetricsRawRetention,
				Type:        TypeDuration,
				Default:     "24h",
				Description: "How long the finest samples are kept: 10 seconds for the host and disks, 30 seconds for services. Between 1h and 72h.",
				Group:       groupMetrics,
			},
			check: rangeDuration(time.Hour, 72*time.Hour),
		},
		{
			meta: Meta{
				Name:        KeyMetricsMinuteRetention,
				Type:        TypeDuration,
				Default:     "168h",
				Description: "How long one-minute rows are kept (host, disks, services, and site traffic). Between 24h and 720h.",
				Group:       groupMetrics,
			},
			check: rangeDuration(24*time.Hour, 720*time.Hour),
		},
		{
			meta: Meta{
				Name:        KeyMetricsCoarseRetention,
				Type:        TypeDuration,
				Default:     "2160h",
				Description: "How long five-minute rows (15-minute for sites) are kept, which is what the 30 and 90 day charts read. Between 168h and 8760h.",
				Group:       groupMetrics,
			},
			check: rangeDuration(168*time.Hour, 8760*time.Hour),
		},
		{
			meta: Meta{
				Name:        KeyMetricsSitesEnabled,
				Type:        TypeBool,
				Default:     "true",
				Description: "Record per-site request counts, status classes, bytes and response times from the access logs.",
				Group:       groupMetrics,
			},
		},
		{
			meta: Meta{
				Name:        KeyMetricsAlertsEnabled,
				Type:        TypeBool,
				Default:     "true",
				Description: "Evaluate the alert rules after every minute of history and send a notification when one fires or clears.",
				Group:       groupMetrics,
			},
		},
		{
			meta: Meta{
				Name:        KeyMetricsRoutesRetention,
				Type:        TypeDuration,
				Default:     "720h",
				Description: "How long per-route hourly totals are kept (the slow-requests route table). Between 24h and 8760h.",
				Group:       groupMetrics,
			},
			check: rangeDuration(24*time.Hour, 8760*time.Hour),
		},
		{
			meta: Meta{
				Name:        KeyMetricsSlowRetention,
				Type:        TypeDuration,
				Default:     "168h",
				Description: "How long the slowest individual requests per site and day are kept. Between 24h and 720h.",
				Group:       groupMetrics,
			},
			check: rangeDuration(24*time.Hour, 720*time.Hour),
		},
		{
			meta: Meta{
				Name:        KeyMetricsSlowThreshold,
				Type:        TypeInt,
				Default:     "1000",
				Description: "A request slower than this many milliseconds counts as slow in the route table. Applies at once.",
				Group:       groupMetrics,
			},
			check: rangeInt(50, 600000),
		},
		{
			meta: Meta{
				Name:        KeyMetricsRoutesPerSite,
				Type:        TypeInt,
				Default:     "300",
				Description: "Routes kept per site per hour; the rest is summed into (other). Applies after a restart.",
				Group:       groupMetrics,
			},
			check: rangeInt(20, 2000),
		},
		{
			meta: Meta{
				Name:        KeyMetricsSlowKeepQuery,
				Type:        TypeBool,
				Default:     "false",
				Description: "Keep the query string of slow requests. Off by default: query strings often hold tokens and email addresses. Applies after a restart.",
				Group:       groupMetrics,
			},
		},
		{
			meta: Meta{
				Name:        KeyMetricsSlowFullIP,
				Type:        TypeBool,
				Default:     "false",
				Description: "Keep the full client address of slow requests instead of the /24 (IPv4) or /48 (IPv6) network. Applies after a restart.",
				Group:       groupMetrics,
			},
		},
	}
}

// Metrics history keys (docs/design/metrics-history-plan.md §4.5). The recorder
// subscribes to the registry, so a change applies without a restart; shortening a
// retention deletes on the next hourly sweep.
const (
	KeyMetricsEnabled         = "metrics.enabled"
	KeyMetricsRawRetention    = "metrics.raw_retention"
	KeyMetricsMinuteRetention = "metrics.minute_retention"
	KeyMetricsCoarseRetention = "metrics.coarse_retention"
	KeyMetricsSitesEnabled    = "metrics.sites_enabled"
	KeyMetricsAlertsEnabled   = "metrics.alerts_enabled"

	// Slow-request keys (docs/design/slow-requests-plan.md §4.4). The threshold and
	// the retentions apply at once; the rest are read when the store is built.
	KeyMetricsRoutesRetention = "metrics.routes_retention"
	KeyMetricsSlowRetention   = "metrics.slow_retention"
	KeyMetricsSlowThreshold   = "metrics.slow_threshold_ms"
	KeyMetricsRoutesPerSite   = "metrics.routes_per_site"
	KeyMetricsSlowKeepQuery   = "metrics.slow_keep_query"
	KeyMetricsSlowFullIP      = "metrics.slow_full_ip"
)

// Notifications keys (docs/design/notifications-plan.md §4.4). The notify
// package reads them on each event, so a change applies without a restart.
const (
	KeyNotifyEnabled         = "notify.enabled"
	KeyNotifyDedupeWindow    = "notify.dedupe_window"
	KeyNotifyRatePerHour     = "notify.rate.per_hour"
	KeyNotifyEventsKeep      = "notify.events.keep"
	KeyNotifyEventsRetainAge = "notify.events.retain_age"
	KeyNotifyPanelURL        = "notify.panel_url"
	KeyNotifyLabel           = "notify.label"
)

// validateNotifyPanelURL accepts an empty value or a plain https URL with a host.
func validateNotifyPanelURL(value string) error {
	if value == "" {
		return nil
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("must be a plain https URL such as https://panel.example.com:8443")
	}
	return nil
}
