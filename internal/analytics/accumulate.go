package analytics

import (
	"crypto/sha256"
	"encoding/binary"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/portbyte-id/server-panel/internal/analytics/hll"
	"github.com/portbyte-id/server-panel/internal/analytics/ua"
	"github.com/portbyte-id/server-panel/internal/wafmon"
)

// Dimension names as stored in an_day.dim.
const (
	dimTotal    = "total"
	dimPage     = "page"
	dimReferrer = "referrer"
	dimCountry  = "country"
	dimBrowser  = "browser"
	dimOS       = "os"
	dimDevice   = "device"
	dimStatus   = "status"
	dimBot      = "bot"

	// otherValue holds the tail beyond the top values of a dimension.
	otherValue = "(other)"
	// directValue is the referrer of a request with no Referer.
	directValue = "(direct)"
	// unknownCountry is used when the GeoIP database has no answer.
	unknownCountry = "ZZ"
	// botTotalValue is the value of the total row that holds all bot requests.
	botTotalValue = "bot"
)

// Sketch precisions (plan §4.1): the site total, countries and referrers use p14;
// the first pages use p10 so 100 of them cost about 100 KiB a day.
const (
	precisionTotal  = 14
	precisionPage   = 10
	pagesWithSketch = 100
)

// Geo answers the country of an address. *geoip.Store satisfies it.
type Geo interface {
	Country(netip.Addr) (string, bool)
}

// Rules are the per-site choices that decide how a request counts.
type Rules struct {
	Domain string
	// PageRule is RulePages (the default) or RuleAll.
	PageRule string
	// Top is the number of distinct values kept per dimension.
	Top int
	Geo Geo
}

// Page-view rules (plan D2).
const (
	RulePages = "pages"
	RuleAll   = "all"
)

// staticExt are the extensions that never count as a page view.
var staticExt = map[string]bool{
	"css": true, "js": true, "mjs": true, "map": true, "png": true, "jpg": true,
	"jpeg": true, "gif": true, "svg": true, "webp": true, "avif": true, "ico": true,
	"woff": true, "woff2": true, "ttf": true, "eot": true, "otf": true, "mp4": true,
	"webm": true, "mp3": true, "ogg": true, "pdf": true, "zip": true, "gz": true,
}

// isPageView applies plan D2: GET, a 2xx or 304 response, and not a static asset.
// The "all" rule counts every request.
func isPageView(rule string, r wafmon.Request) bool {
	if rule == RuleAll {
		return true
	}
	if r.Method != "GET" {
		return false
	}
	if r.Status/100 != 2 && r.Status != 304 {
		return false
	}
	p := pathOf(r.Path)
	if i := strings.LastIndexByte(p, '.'); i >= 0 && i > strings.LastIndexByte(p, '/') {
		if staticExt[strings.ToLower(p[i+1:])] {
			return false
		}
	}
	return true
}

// pathOf drops the query string and clips the path.
func pathOf(p string) string {
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	if p == "" {
		p = "/"
	}
	if len(p) > 200 {
		p = strings.ToValidUTF8(p[:200], "") + "…"
	}
	return p
}

// searchEngines maps a referrer host fragment to the engine's name.
var searchEngines = []struct{ needle, name string }{
	{"google.", "Google"},
	{"bing.com", "Bing"},
	{"duckduckgo.com", "DuckDuckGo"},
	{"yahoo.", "Yahoo"},
	{"baidu.com", "Baidu"},
	{"yandex.", "Yandex"},
	{"ecosia.org", "Ecosia"},
	{"brave.com", "Brave Search"},
}

// referrerValue names a Referer header for the referrer dimension. ok is false
// for a referrer on the site itself, which is not counted (plan D4).
func referrerValue(referer, domain string) (string, bool) {
	ref := strings.TrimSpace(referer)
	if ref == "" || ref == "-" {
		return directValue, true
	}
	host := refHost(ref)
	if host == "" {
		return directValue, true
	}
	if host == domain || strings.HasSuffix(host, "."+domain) {
		return "", false
	}
	for _, e := range searchEngines {
		if strings.Contains(host, e.needle) {
			return e.name, true
		}
	}
	return host, true
}

// refHost extracts the lowercase host of an absolute URL, without a leading www.
func refHost(ref string) string {
	i := strings.Index(ref, "://")
	if i < 0 {
		return ""
	}
	s := ref[i+3:]
	if j := strings.IndexAny(s, "/?#"); j >= 0 {
		s = s[:j]
	}
	if j := strings.LastIndexByte(s, '@'); j >= 0 {
		s = s[j+1:]
	}
	if j := strings.IndexByte(s, ':'); j >= 0 {
		s = s[:j]
	}
	return strings.TrimPrefix(strings.ToLower(s), "www.")
}

// statusValue is the status dimension: the exact code for 4xx and 5xx, the class
// otherwise.
func statusValue(code int) string {
	if code >= 400 {
		return strconv.Itoa(code)
	}
	return strconv.Itoa(code/100) + "xx"
}

// visitorHash is the 64-bit id of a visitor for one day: SHA-256 over the daily
// salt, the site, the address and the user agent (plan D3, roadmap X3). Nothing
// of the address or the agent is kept; only this hash reaches a sketch.
func visitorHash(salt []byte, domain, ip, agent string) uint64 {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(domain))
	h.Write([]byte{0})
	h.Write([]byte(ip))
	h.Write([]byte{0})
	h.Write([]byte(agent))
	return binary.BigEndian.Uint64(h.Sum(nil)[:8])
}

type rowKey struct{ dim, value string }

// cell is the counts of one row. hll is nil where the row keeps no sketch.
type cell struct {
	views, requests, bytes int64
	hll                    *hll.Sketch
}

func (c *cell) addCounts(pv bool, r wafmon.Request) {
	c.requests++
	c.bytes += r.Bytes
	if pv {
		c.views++
	}
}

// dayAcc is the in-memory accumulation of one site's day. The live aggregator
// keeps one per site for today; backfill keeps one per historic day.
type dayAcc struct {
	site   int64
	day    string
	salt   []byte
	cells  map[rowKey]*cell
	counts map[string]int // distinct kept values per dimension, not counting (other)
	hours  map[int64]*cell
	// wm is the newest request time (unix seconds) counted; the live path skips
	// anything older, so a replayed line is not counted twice after a restart.
	wm int64
}

func newDayAcc(site int64, day string, salt []byte) *dayAcc {
	return &dayAcc{site: site, day: day, salt: salt,
		cells: map[rowKey]*cell{}, counts: map[string]int{}, hours: map[int64]*cell{}}
}

// cellFor returns the cell of (dim, value), creating it. When a dimension is
// full, the least-viewed kept value gives its counts to (other), so the day's
// totals stay exact while the table stays bounded (plan D5).
func (d *dayAcc) cellFor(dim, value string, top int, sketchP uint8) *cell {
	k := rowKey{dim, value}
	if c, ok := d.cells[k]; ok {
		return c
	}
	if value == otherValue {
		c := &cell{}
		d.cells[k] = c
		return c
	}
	if top > 0 && d.counts[dim] >= top {
		d.evictLeast(dim)
	}
	c := &cell{}
	if sketchP > 0 {
		if s, err := hll.New(sketchP); err == nil {
			c.hll = s
		}
	}
	d.cells[k] = c
	d.counts[dim]++
	return c
}

// evictLeast moves the least-viewed kept value of dim into (other).
func (d *dayAcc) evictLeast(dim string) {
	var minKey rowKey
	var minC *cell
	for k, c := range d.cells {
		if k.dim != dim || k.value == otherValue {
			continue
		}
		if minC == nil || c.views < minC.views || (c.views == minC.views && k.value < minKey.value) {
			minKey, minC = k, c
		}
	}
	if minC == nil {
		return
	}
	delete(d.cells, minKey)
	d.counts[dim]--
	other := rowKey{dim, otherValue}
	o, ok := d.cells[other]
	if !ok {
		o = &cell{}
		d.cells[other] = o
	}
	o.views += minC.views
	o.requests += minC.requests
	o.bytes += minC.bytes
}

// hourOf is the unix start of the hour a request falls in.
func hourOf(t time.Time) int64 { return t.Unix() - t.Unix()%3600 }

func (d *dayAcc) hourCell(t time.Time) *cell {
	h := hourOf(t)
	c, ok := d.hours[h]
	if !ok {
		c = &cell{}
		d.hours[h] = c
	}
	return c
}

// add counts one request for the site. Lines older than the watermark were counted
// before a restart and are skipped.
func (d *dayAcc) add(rl Rules, r wafmon.Request) {
	if r.Time.Unix() < d.wm {
		return
	}
	d.wm = r.Time.Unix()
	info := ua.Parse(r.Agent)
	pv := isPageView(rl.PageRule, r)

	if info.Bot != ua.BotNone {
		// Bots have their own rows: a total for the bot share and one per name.
		d.cellFor(dimTotal, botTotalValue, rl.Top, 0).addCounts(pv, r)
		d.cellFor(dimBot, info.Bot, rl.Top, 0).addCounts(pv, r)
		return
	}

	visitor := visitorHash(d.salt, rl.Domain, r.IP, r.Agent)

	total := d.cellFor(dimTotal, "", rl.Top, precisionTotal)
	total.addCounts(pv, r)
	d.hourCell(r.Time).addCounts(pv, r)
	if pv {
		total.addVisitor(visitor)
		d.hourSketch(r.Time, visitor)
	}

	d.cellFor(dimStatus, statusValue(r.Status), rl.Top, 0).addCounts(pv, r)
	d.cellFor(dimBrowser, info.Browser, rl.Top, 0).addCounts(pv, r)
	d.cellFor(dimOS, info.OS, rl.Top, 0).addCounts(pv, r)
	d.cellFor(dimDevice, info.Device, rl.Top, 0).addCounts(pv, r)

	country := unknownCountry
	if rl.Geo != nil {
		if addr, err := netip.ParseAddr(r.IP); err == nil {
			if c, ok := rl.Geo.Country(addr); ok && c != "" {
				country = c
			}
		}
	}
	cc := d.cellFor(dimCountry, country, rl.Top, precisionTotal)
	cc.addCounts(pv, r)
	if pv {
		cc.addVisitor(visitor)
	}

	if !pv {
		return
	}
	pc := d.cellFor(dimPage, pathOf(r.Path), rl.Top, pagePrecision(d.counts[dimPage]))
	pc.addCounts(true, r)
	pc.addVisitor(visitor)

	if ref, ok := referrerValue(r.Referer, rl.Domain); ok {
		rc := d.cellFor(dimReferrer, ref, rl.Top, precisionTotal)
		rc.addCounts(true, r)
		rc.addVisitor(visitor)
	}
}

// addVisitor records a visitor in the cell's sketch, when the cell keeps one.
func (c *cell) addVisitor(visitor uint64) {
	if c.hll != nil {
		c.hll.Add(visitor)
	}
}

// hourSketch adds a visitor to the hour's sketch, creating it on first use.
func (d *dayAcc) hourSketch(t time.Time, visitor uint64) {
	c := d.hourCell(t)
	if c.hll == nil {
		if s, err := hll.New(precisionTotal); err == nil {
			c.hll = s
		}
	}
	c.hll.Add(visitor)
}

// pagePrecision gives a sketch to the first pagesWithSketch pages of a day.
func pagePrecision(known int) uint8 {
	if known < pagesWithSketch {
		return precisionPage
	}
	return 0
}
