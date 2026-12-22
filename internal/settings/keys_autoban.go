package settings

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// Automatic IP ban keys (docs/design/auto-ban-plan.md §4.6). The engine reads them
// while it runs, so a change applies without a restart.
const (
	KeyAutobanEnabled      = "autoban.enabled"
	KeyAutobanMaxPerMinute = "autoban.max_per_minute"
	KeyAutobanIgnore       = "autoban.ignore"
	KeyAutobanBanPrivate   = "autoban.ban_private"
	KeyAutobanTrustLogins  = "autoban.trust_recent_logins"
	KeyAutobanIPv6Prefix   = "autoban.ipv6_prefix"
	KeyAutobanHistory      = "autoban.history"

	KeyAbuseIPDBAPIKey = "abuseipdb.api_key"
	KeyAbuseIPDBBudget = "abuseipdb.daily_budget"
	KeyAbuseIPDBReport = "abuseipdb.report"
)

// CIDRList splits a comma or space separated list of addresses and CIDRs into
// prefixes. A bare address is a /32 or /128.
func CIDRList(value string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' || r == '\t' }) {
		if p, err := netip.ParsePrefix(f); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(f)
		if err != nil || a.Zone() != "" {
			return nil, fmt.Errorf("%q is not an address or CIDR", f)
		}
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

func validateCIDRList(value string) error {
	if len(value) > 4096 {
		return errors.New("must be at most 4096 characters")
	}
	_, err := CIDRList(value)
	return err
}

func autobanKeys() []key {
	return []key{
		{meta: Meta{
			Name:        KeyAutobanEnabled,
			Type:        TypeBool,
			Default:     "false",
			Description: "Ban abusive addresses automatically. Bans are enforced by the panel firewall, so turning this on needs the firewall change to be applied and kept once.",
			Group:       groupFirewall,
		}},
		{meta: Meta{
			Name:        KeyAutobanMaxPerMinute,
			Type:        TypeInt,
			Default:     "30",
			Description: "The most new automatic bans in one minute. Bans over the limit are dropped and reported.",
			Group:       groupFirewall,
		}, check: rangeInt(1, 1000)},
		{meta: Meta{
			Name:        KeyAutobanIgnore,
			Type:        TypeString,
			Optional:    true,
			Description: "Addresses and CIDRs that are never banned, separated by commas or spaces. The firewall allow list is never banned either.",
			Group:       groupFirewall,
		}, check: validateCIDRList},
		{meta: Meta{
			Name:        KeyAutobanBanPrivate,
			Type:        TypeBool,
			Default:     "false",
			Description: "Also ban private, carrier-grade NAT and link-local addresses.",
			Group:       groupFirewall,
		}},
		{meta: Meta{
			Name:        KeyAutobanTrustLogins,
			Type:        TypeDuration,
			Default:     "168h",
			Description: "An address that logged in over SSH within this time is never banned. 0s turns this off.",
			Group:       groupFirewall,
		}, check: nonNegativeDuration},
		{meta: Meta{
			Name:        KeyAutobanIPv6Prefix,
			Type:        TypeInt,
			Default:     "64",
			Description: "The IPv6 prefix length an automatic ban covers. One host usually owns a whole /64.",
			Group:       groupFirewall,
		}, check: rangeInt(48, 128)},
		{meta: Meta{
			Name:        KeyAutobanHistory,
			Type:        TypeDuration,
			Default:     "2160h",
			Description: "How long a lifted ban is kept. Repeat offenders within this time are banned for longer.",
			Group:       groupFirewall,
		}, check: positiveDuration},
		{meta: Meta{
			Name:        KeyAbuseIPDBAPIKey,
			Type:        TypeString,
			Optional:    true,
			Secret:      true,
			Description: "AbuseIPDB API key. Empty means the panel never contacts AbuseIPDB.",
			Group:       groupFirewall,
		}},
		{meta: Meta{
			Name:        KeyAbuseIPDBBudget,
			Type:        TypeInt,
			Default:     "900",
			Description: "The most AbuseIPDB score lookups in one day. The free tier allows 1000.",
			Group:       groupFirewall,
		}, check: rangeInt(0, 100000)},
		{meta: Meta{
			Name:        KeyAbuseIPDBReport,
			Type:        TypeBool,
			Default:     "false",
			Description: "Report every automatic ban to AbuseIPDB. Needs the API key.",
			Group:       groupFirewall,
		}},
	}
}
