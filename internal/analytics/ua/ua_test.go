package ua

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

func TestParseKnownAgents(t *testing.T) {
	cases := []struct {
		name, agent string
		want        Info
	}{
		{"chrome windows", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
			Info{Browser: "Chrome", OS: "Windows", Device: "desktop"}},
		{"edge beats chrome", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/119.0 Safari/537.36 Edg/119.0",
			Info{Browser: "Edge", OS: "Windows", Device: "desktop"}},
		{"safari mac", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.1 Safari/605.1.15",
			Info{Browser: "Safari", OS: "macOS", Device: "desktop"}},
		{"chrome on ios", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_1 like Mac OS X) CriOS/120.0 Mobile/15E148 Safari/604.1",
			Info{Browser: "Chrome", OS: "iOS", Device: "mobile"}},
		{"ipad is tablet", "Mozilla/5.0 (iPad; CPU OS 17_1 like Mac OS X) Version/17.1 Mobile/15E148 Safari/604.1",
			Info{Browser: "Safari", OS: "iOS", Device: "tablet"}},
		{"android phone", "Mozilla/5.0 (Linux; Android 14; Pixel 8) Chrome/120.0 Mobile Safari/537.36",
			Info{Browser: "Chrome", OS: "Android", Device: "mobile"}},
		{"android tablet", "Mozilla/5.0 (Linux; Android 13; SM-X700) Chrome/120.0 Safari/537.36",
			Info{Browser: "Chrome", OS: "Android", Device: "tablet"}},
		{"samsung internet", "Mozilla/5.0 (Linux; Android 14) SamsungBrowser/23.0 Chrome/115.0 Mobile Safari/537.36",
			Info{Browser: "Samsung Internet", OS: "Android", Device: "mobile"}},
		{"firefox linux", "Mozilla/5.0 (X11; Linux x86_64; rv:121.0) Gecko/20100101 Firefox/121.0",
			Info{Browser: "Firefox", OS: "Linux", Device: "desktop"}},
		{"opera", "Mozilla/5.0 (X11; Linux x86_64) Chrome/120.0 Safari/537.36 OPR/106.0",
			Info{Browser: "Opera", OS: "Linux", Device: "desktop"}},
		{"ie11", "Mozilla/5.0 (Windows NT 10.0; Win64; x64; Trident/7.0; rv:11.0) like Gecko",
			Info{Browser: "Internet Explorer", OS: "Windows", Device: "desktop"}},
		{"chromeos", "Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) Chrome/120.0 Safari/537.36",
			Info{Browser: "Chrome", OS: "ChromeOS", Device: "desktop"}},
		{"googlebot", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)",
			Info{Browser: Other, OS: Other, Device: "desktop", Bot: "Googlebot"}},
		{"bingbot", "Mozilla/5.0 (compatible; bingbot/2.0; +http://www.bing.com/bingbot.htm)",
			Info{Browser: Other, OS: Other, Device: "desktop", Bot: "Bingbot"}},
		{"headless is generic bot", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) HeadlessChrome/120.0 Safari/537.36",
			Info{Browser: "Chrome", OS: "Windows", Device: "desktop", Bot: BotGeneric}},
		{"curl", "curl/8.4.0", Info{Browser: Other, OS: Other, Device: "desktop", Bot: BotGeneric}},
		{"python", "python-requests/2.31.0", Info{Browser: Other, OS: Other, Device: "desktop", Bot: BotGeneric}},
		{"empty header", "", Info{Browser: Other, OS: Other, Device: "desktop", Bot: BotGeneric}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Parse(c.agent); got != c.want {
				t.Fatalf("Parse(%q)\n got  %+v\n want %+v", c.agent, got, c.want)
			}
		})
	}
}

// TestCorpusCoverage keeps the parser honest on real strings: among the
// human-looking agents in testdata/corpus.txt, fewer than 2 % may be classified
// as an unknown browser or OS (the Step 0 target). Bots are counted separately
// and must be found.
func TestCorpusCoverage(t *testing.T) {
	f, err := os.Open("testdata/corpus.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var humans, unknown, bots int
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		info := Parse(line)
		if info.Bot != BotNone {
			bots++
			continue
		}
		humans++
		if info.Browser == Other || info.OS == Other {
			unknown++
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if humans == 0 || bots == 0 {
		t.Fatalf("corpus has %d humans and %d bots; both must be present", humans, bots)
	}
	if share := float64(unknown) / float64(humans); share >= 0.02 {
		t.Fatalf("unknown browser or OS on %.1f%% of %d human agents (target < 2%%)", share*100, humans)
	}
}

func TestNamedBotsAreNotHumans(t *testing.T) {
	for _, a := range []string{
		"Mozilla/5.0 (compatible; GPTBot/1.2; +https://openai.com/gptbot)",
		"Scrapy/2.11.0 (+https://scrapy.org)",
		"Wget/1.21.4",
	} {
		if Parse(a).Bot == BotNone {
			t.Errorf("%q classified as human", a)
		}
	}
}
