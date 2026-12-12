// Package ua classifies a User-Agent header into the few things the traffic
// analytics shows: browser family, operating system, device class and whether
// the request came from a crawler or script. It is written in-house (plan D6):
// a short pattern table covers the families that matter, and anything else is
// "Other", which the analytics page shows as it is.
package ua

import "strings"

// Info is the classification of one User-Agent.
type Info struct {
	// Browser is a family name such as "Chrome", or "Other".
	Browser string
	// OS is "Windows", "macOS", "iOS", "Android", "ChromeOS", "Linux" or "Other".
	OS string
	// Device is "desktop", "mobile" or "tablet".
	Device string
	// Bot is "" for a human-looking client, the crawler's name for a known
	// crawler, and "generic" for any other script, library or headless browser.
	Bot string
}

// Bot names used by the analytics page.
const (
	BotGeneric = "generic"
	BotNone    = ""
	Other      = "Other"
)

// namedBots are checked first, in order, so a specific crawler wins over the
// generic markers below. The key is a lowercase substring.
var namedBots = []struct{ needle, name string }{
	{"googlebot", "Googlebot"},
	{"google-inspectiontool", "Googlebot"},
	{"adsbot-google", "Googlebot"},
	{"bingbot", "Bingbot"},
	{"msnbot", "Bingbot"},
	{"yandexbot", "YandexBot"},
	{"yandeximages", "YandexBot"},
	{"baiduspider", "Baiduspider"},
	{"duckduckbot", "DuckDuckBot"},
	{"applebot", "Applebot"},
	{"facebookexternalhit", "Facebook"},
	{"facebot", "Facebook"},
	{"twitterbot", "Twitterbot"},
	{"linkedinbot", "LinkedInBot"},
	{"slackbot", "Slackbot"},
	{"ahrefsbot", "AhrefsBot"},
	{"semrushbot", "SemrushBot"},
	{"mj12bot", "MJ12bot"},
	{"dotbot", "DotBot"},
	{"petalbot", "PetalBot"},
	{"gptbot", "GPTBot"},
	{"claudebot", "ClaudeBot"},
	{"bytespider", "Bytespider"},
	{"seznambot", "SeznamBot"},
	{"ia_archiver", "Alexa"},
	{"sogou", "Sogou"},
	{"exabot", "Exabot"},
}

// genericBots are the markers of a script, a library, a headless browser or a
// crawler this table does not name. Any one of them makes the request a bot.
var genericBots = []string{
	"bot", "crawl", "spider", "slurp", "scrape", "fetch",
	"curl/", "wget/", "python-requests", "python-urllib", "go-http-client",
	"okhttp", "axios/", "node-fetch", "java/", "libwww", "httpclient",
	"headlesschrome", "phantomjs", "scrapy", "postman", "masscan", "zgrab",
	"httpx", "aiohttp",
}

// Parse classifies one User-Agent header. An empty header is a generic bot: a
// browser always sends one.
func Parse(agent string) Info {
	return Info{
		Browser: browser(agent),
		OS:      operatingSystem(agent),
		Device:  device(agent),
		Bot:     bot(agent),
	}
}

func bot(agent string) string {
	if strings.TrimSpace(agent) == "" {
		return BotGeneric
	}
	l := strings.ToLower(agent)
	for _, b := range namedBots {
		if strings.Contains(l, b.needle) {
			return b.name
		}
	}
	for _, m := range genericBots {
		if strings.Contains(l, m) {
			return BotGeneric
		}
	}
	return BotNone
}

// browser checks the families that embed another family's token (Edge, Opera
// and Samsung all say "Chrome") before the ones they embed.
func browser(s string) string {
	switch {
	case strings.Contains(s, "Edg/"), strings.Contains(s, "EdgA/"), strings.Contains(s, "EdgiOS/"), strings.Contains(s, "Edge/"):
		return "Edge"
	case strings.Contains(s, "OPR/"), strings.Contains(s, "Opera"):
		return "Opera"
	case strings.Contains(s, "SamsungBrowser/"):
		return "Samsung Internet"
	case strings.Contains(s, "Vivaldi/"):
		return "Vivaldi"
	case strings.Contains(s, "YaBrowser/"):
		return "Yandex Browser"
	case strings.Contains(s, "UCBrowser/"):
		return "UC Browser"
	case strings.Contains(s, "Firefox/"), strings.Contains(s, "FxiOS/"):
		return "Firefox"
	case strings.Contains(s, "Chromium/"):
		return "Chromium"
	case strings.Contains(s, "Chrome/"), strings.Contains(s, "CriOS/"):
		return "Chrome"
	case strings.Contains(s, "MSIE "), strings.Contains(s, "Trident/"):
		return "Internet Explorer"
	case strings.Contains(s, "Safari/") && strings.Contains(s, "Version/"):
		return "Safari"
	case strings.Contains(s, "Safari/") && (strings.Contains(s, "iPhone") || strings.Contains(s, "iPad")):
		return "Safari"
	}
	return Other
}

func operatingSystem(s string) string {
	switch {
	case strings.Contains(s, "iPhone"), strings.Contains(s, "iPad"), strings.Contains(s, "iPod"):
		return "iOS"
	case strings.Contains(s, "Android"):
		return "Android"
	case strings.Contains(s, "Windows"):
		return "Windows"
	case strings.Contains(s, "CrOS"):
		return "ChromeOS"
	case strings.Contains(s, "Macintosh"), strings.Contains(s, "Mac OS X"):
		return "macOS"
	case strings.Contains(s, "Linux"):
		return "Linux"
	}
	return Other
}

func device(s string) string {
	switch {
	case strings.Contains(s, "iPad"), strings.Contains(s, "Tablet"):
		return "tablet"
	case strings.Contains(s, "Android") && !strings.Contains(s, "Mobile"):
		return "tablet"
	case strings.Contains(s, "Mobile"), strings.Contains(s, "iPhone"), strings.Contains(s, "iPod"),
		strings.Contains(s, "Windows Phone"), strings.Contains(s, "Android"):
		return "mobile"
	}
	return "desktop"
}
