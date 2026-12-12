package settings

// Traffic analytics keys (docs/design/traffic-analytics-plan.md §4.4), read by
// the analytics aggregator, which is wired in cmd/panel. They are returned by
// defaultKeys (settings.go) next to the core keys. The aggregator reads them on
// each request or sweep, so a change applies without a restart.
const (
	KeyAnalyticsEnabled   = "analytics.enabled"
	KeyAnalyticsRetention = "analytics.retention"
	KeyAnalyticsTopValues = "analytics.top_values"

	groupAnalytics = "Analytics"
)

func analyticsKeys() []key {
	return []key{
		{
			meta: Meta{
				Name:        KeyAnalyticsEnabled,
				Type:        TypeBool,
				Default:     "true",
				Description: "Count visitors, page views, referrers, countries, browsers and bots from the access logs into the Analytics page. Off: nothing more is counted; the stored history is kept until the retention removes it.",
				Group:       groupAnalytics,
			},
		},
		{
			meta: Meta{
				Name:        KeyAnalyticsRetention,
				Type:        TypeInt,
				Default:     "400",
				Description: "How many days of daily analytics are kept. Between 30 and 400. The backfill reads at most 400 days of rotated logs.",
				Group:       groupAnalytics,
			},
			check: rangeInt(30, 400),
		},
		{
			meta: Meta{
				Name:        KeyAnalyticsTopValues,
				Type:        TypeInt,
				Default:     "1000",
				Description: "How many distinct pages, referrers and countries are kept per site and day. Values beyond this are added to (other), so totals stay exact. Between 50 and 10000.",
				Group:       groupAnalytics,
			},
			check: rangeInt(50, 10000),
		},
	}
}
