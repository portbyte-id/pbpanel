package analytics

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/portbyte-id/server-panel/internal/analytics/hll"
	"github.com/portbyte-id/server-panel/internal/metrics"
	"github.com/portbyte-id/server-panel/internal/wafmon"
)

// MaxRangeDays bounds one query: a year and a little more.
const MaxRangeDays = 400

var dayPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// ErrBadRange is returned for a range that is malformed, reversed or too long.
var ErrBadRange = errors.New("analytics: the range must be two days YYYY-MM-DD, from before to, at most 400 days")

// ErrBadDimension is returned for a dimension the analytics does not keep.
var ErrBadDimension = errors.New("analytics: unknown dimension")

// Dimensions the top lists accept.
var topDims = map[string]bool{
	dimPage: true, dimReferrer: true, dimCountry: true, dimBrowser: true,
	dimOS: true, dimDevice: true, dimStatus: true, dimBot: true,
}

// Totals are the counts of one period.
type Totals struct {
	// Visitors is the estimate of unique visitors: the sum of each day's estimate.
	Visitors float64 `json:"visitors"`
	Views    int64   `json:"views"`
	Requests int64   `json:"requests"`
	Bytes    int64   `json:"bytes"`
	// BotRequests counts the bot requests of the period, whether or not Views
	// includes them.
	BotRequests int64 `json:"bot_requests"`
}

// Summary is the headline of a range and the range before it, of the same length.
type Summary struct {
	From     string  `json:"from"`
	To       string  `json:"to"`
	Current  Totals  `json:"current"`
	Previous Totals  `json:"previous"`
	BotShare float64 `json:"bot_share"`
	Bots     bool    `json:"bots"`
	// Oldest is the first day the analytics has for the site (empty when none).
	Oldest string `json:"oldest"`
}

// Point is one step of a series.
type Point struct {
	// Time is the day (YYYY-MM-DD) or the hour (RFC 3339) the point is for.
	Time     string  `json:"time"`
	Views    int64   `json:"views"`
	Visitors float64 `json:"visitors"`
	Requests int64   `json:"requests"`
	Bytes    int64   `json:"bytes"`
}

// TopRow is one value of a dimension over a range.
type TopRow struct {
	Value    string `json:"value"`
	Views    int64  `json:"views"`
	Requests int64  `json:"requests"`
	Bytes    int64  `json:"bytes"`
	// Visitors is set when HasVisitors is true; a value past the sketch limit has none.
	Visitors    float64 `json:"visitors"`
	HasVisitors bool    `json:"has_visitors"`
	ViewsShare  float64 `json:"views_share"`
}

func parseRange(from, to string) (time.Time, time.Time, error) {
	if !dayPattern.MatchString(from) || !dayPattern.MatchString(to) {
		return time.Time{}, time.Time{}, ErrBadRange
	}
	f, err1 := time.Parse(dayLayout, from)
	t, err2 := time.Parse(dayLayout, to)
	if err1 != nil || err2 != nil || t.Before(f) || int(t.Sub(f).Hours()/24)+1 > MaxRangeDays {
		return time.Time{}, time.Time{}, ErrBadRange
	}
	return f, t, nil
}

// visitorsOf is the day estimate from a stored sketch blob.
func visitorsOf(blob []byte) (float64, bool) {
	if blob == nil {
		return 0, false
	}
	s, err := hll.Unmarshal(blob)
	if err != nil {
		return 0, false
	}
	return s.Estimate(), true
}

// periodTotals sums the total rows of a day range.
func (a *Aggregator) periodTotals(ctx context.Context, id int64, from, to string) (Totals, error) {
	var t Totals
	rows, err := a.o.DB.SQL().QueryContext(ctx, `SELECT views, requests, bytes, hll FROM an_day
		WHERE site = ? AND dim = ? AND value = '' AND day BETWEEN ? AND ?`, id, dimTotal, from, to)
	if err != nil {
		return t, fmt.Errorf("analytics: totals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var views, requests, bytes int64
		var blob []byte
		if err := rows.Scan(&views, &requests, &bytes, &blob); err != nil {
			return t, fmt.Errorf("analytics: totals: %w", err)
		}
		t.Requests += requests
		t.Views += views
		t.Bytes += bytes
		if v, ok := visitorsOf(blob); ok {
			t.Visitors += v
		}
	}
	return t, rows.Err()
}

// botTotals returns the bot share of a range (its views and bytes too, for the
// bots switch).
func (a *Aggregator) botTotals(ctx context.Context, id int64, from, to string) (Totals, error) {
	var t Totals
	err := a.o.DB.SQL().QueryRowContext(ctx, `SELECT COALESCE(SUM(views),0), COALESCE(SUM(requests),0), COALESCE(SUM(bytes),0)
		FROM an_day WHERE site = ? AND dim = ? AND value = ? AND day BETWEEN ? AND ?`,
		id, dimTotal, botTotalValue, from, to).Scan(&t.Views, &t.BotRequests, &t.Bytes)
	return t, err
}

// siteID is the metrics key of a site, or 0 when the site has never been counted.
func (a *Aggregator) siteID(ctx context.Context, domain string) (int64, error) {
	if !wafmon.ValidDomain(domain) {
		return 0, ErrBadRange
	}
	var id int64
	err := a.o.DB.SQL().QueryRowContext(ctx, `SELECT id FROM series_keys WHERE kind = ? AND name = ?`,
		metrics.KindSite, domain).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// Summary returns the headline of a range and the range before it.
func (a *Aggregator) Summary(ctx context.Context, domain, from, to string, bots bool) (Summary, error) {
	f, t, err := parseRange(from, to)
	if err != nil {
		return Summary{}, err
	}
	out := Summary{From: from, To: to, Bots: bots}
	id, err := a.siteID(ctx, domain)
	if err != nil || id == 0 {
		return out, err
	}
	out.Oldest, err = a.oldestDay(ctx, id)
	if err != nil {
		return out, err
	}
	span := int(t.Sub(f).Hours()/24) + 1
	prevTo := f.AddDate(0, 0, -1)
	prevFrom := prevTo.AddDate(0, 0, -(span - 1))

	cur, err := a.periodWithBots(ctx, id, from, to, bots)
	if err != nil {
		return out, err
	}
	prev, err := a.periodWithBots(ctx, id, prevFrom.Format(dayLayout), prevTo.Format(dayLayout), bots)
	if err != nil {
		return out, err
	}
	out.Current, out.Previous = cur, prev
	if all := cur.Requests + cur.BotRequests; all > 0 {
		out.BotShare = float64(cur.BotRequests) / float64(all)
	}
	return out, nil
}

// periodWithBots is the human period total, plus the bot views and bytes when the
// bots switch is on.
func (a *Aggregator) periodWithBots(ctx context.Context, id int64, from, to string, bots bool) (Totals, error) {
	t, err := a.periodTotals(ctx, id, from, to)
	if err != nil {
		return t, err
	}
	b, err := a.botTotals(ctx, id, from, to)
	if err != nil {
		return t, err
	}
	t.BotRequests = b.BotRequests
	if bots {
		t.Views += b.Views
		t.Requests += b.BotRequests
		t.Bytes += b.Bytes
	}
	return t, nil
}

func (a *Aggregator) oldestDay(ctx context.Context, id int64) (string, error) {
	var d sql.NullString
	err := a.o.DB.SQL().QueryRowContext(ctx, `SELECT MIN(day) FROM an_day WHERE site = ?`, id).Scan(&d)
	return d.String, err
}

// Series returns views and visitors per day, or per hour for the last two days.
// The hourly series is human traffic only: bots are not kept by the hour.
func (a *Aggregator) Series(ctx context.Context, domain, from, to, step string, bots bool) ([]Point, error) {
	f, t, err := parseRange(from, to)
	if err != nil {
		return nil, err
	}
	id, err := a.siteID(ctx, domain)
	if err != nil || id == 0 {
		return []Point{}, err
	}
	if step == "hour" {
		return a.hourSeries(ctx, id, f, t)
	}
	points := []Point{}
	rows, err := a.o.DB.SQL().QueryContext(ctx, `SELECT day, value, views, requests, bytes, hll FROM an_day
		WHERE site = ? AND dim = ? AND day BETWEEN ? AND ? AND value IN ('', ?) ORDER BY day`,
		id, dimTotal, from, to, botTotalValue)
	if err != nil {
		return nil, fmt.Errorf("analytics: series: %w", err)
	}
	defer func() { _ = rows.Close() }()
	index := map[string]int{}
	for rows.Next() {
		var day, value string
		var views, requests, bytes int64
		var blob []byte
		if err := rows.Scan(&day, &value, &views, &requests, &bytes, &blob); err != nil {
			return nil, fmt.Errorf("analytics: series: %w", err)
		}
		i, ok := index[day]
		if !ok {
			i = len(points)
			index[day] = i
			points = append(points, Point{Time: day})
		}
		p := &points[i]
		if value == botTotalValue {
			if bots {
				p.Views += views
				p.Requests += requests
				p.Bytes += bytes
			}
			continue
		}
		p.Views += views
		p.Requests += requests
		p.Bytes += bytes
		if v, ok := visitorsOf(blob); ok {
			p.Visitors = v
		}
	}
	return points, rows.Err()
}

func (a *Aggregator) hourSeries(ctx context.Context, id int64, from, to time.Time) ([]Point, error) {
	start := from.Unix()
	end := to.AddDate(0, 0, 1).Unix()
	rows, err := a.o.DB.SQL().QueryContext(ctx, `SELECT hour, views, requests, bytes, hll FROM an_hour
		WHERE site = ? AND hour >= ? AND hour < ? ORDER BY hour`, id, start, end)
	if err != nil {
		return nil, fmt.Errorf("analytics: hourly series: %w", err)
	}
	defer func() { _ = rows.Close() }()
	points := []Point{}
	for rows.Next() {
		var h, views, requests, bytes int64
		var blob []byte
		if err := rows.Scan(&h, &views, &requests, &bytes, &blob); err != nil {
			return nil, fmt.Errorf("analytics: hourly series: %w", err)
		}
		v, _ := visitorsOf(blob)
		points = append(points, Point{
			Time:  time.Unix(h, 0).In(a.loc).Format(time.RFC3339),
			Views: views, Visitors: v, Requests: requests, Bytes: bytes,
		})
	}
	return points, rows.Err()
}

// Top returns the values of one dimension over a range, most viewed first.
func (a *Aggregator) Top(ctx context.Context, domain, dim, from, to string, limit int) ([]TopRow, error) {
	if !topDims[dim] {
		return nil, ErrBadDimension
	}
	if _, _, err := parseRange(from, to); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 50
	}
	id, err := a.siteID(ctx, domain)
	if err != nil || id == 0 {
		return []TopRow{}, err
	}
	rows, err := a.o.DB.SQL().QueryContext(ctx, `SELECT value, views, requests, bytes, hll FROM an_day
		WHERE site = ? AND dim = ? AND day BETWEEN ? AND ?`, id, dim, from, to)
	if err != nil {
		return nil, fmt.Errorf("analytics: top: %w", err)
	}
	defer func() { _ = rows.Close() }()
	byValue := map[string]*TopRow{}
	var total int64
	for rows.Next() {
		var value string
		var views, requests, bytes int64
		var blob []byte
		if err := rows.Scan(&value, &views, &requests, &bytes, &blob); err != nil {
			return nil, fmt.Errorf("analytics: top: %w", err)
		}
		r := byValue[value]
		if r == nil {
			r = &TopRow{Value: value}
			byValue[value] = r
		}
		r.Views += views
		r.Requests += requests
		r.Bytes += bytes
		total += views
		if v, ok := visitorsOf(blob); ok {
			r.Visitors += v
			r.HasVisitors = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]TopRow, 0, len(byValue))
	for _, r := range byValue {
		if total > 0 {
			r.ViewsShare = float64(r.Views) / float64(total)
		}
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Views != out[j].Views {
			return out[i].Views > out[j].Views
		}
		return out[i].Value < out[j].Value
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ExportCSV writes one line per day of the range with the headline counts. The
// bot columns are always present so the file means the same thing with the switch
// on or off.
func (a *Aggregator) ExportCSV(ctx context.Context, domain, from, to string, w io.Writer) error {
	points, err := a.Series(ctx, domain, from, to, "day", false)
	if err != nil {
		return err
	}
	botByDay, err := a.botByDay(ctx, domain, from, to)
	if err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"day", "visitors_estimate", "page_views", "requests", "bytes", "bot_requests"}); err != nil {
		return err
	}
	for _, p := range points {
		row := []string{
			p.Time,
			strconv.FormatFloat(p.Visitors, 'f', 0, 64),
			strconv.FormatInt(p.Views, 10),
			strconv.FormatInt(p.Requests, 10),
			strconv.FormatInt(p.Bytes, 10),
			strconv.FormatInt(botByDay[p.Time], 10),
		}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// botByDay returns the bot requests of each day of a range.
func (a *Aggregator) botByDay(ctx context.Context, domain, from, to string) (map[string]int64, error) {
	out := map[string]int64{}
	id, err := a.siteID(ctx, domain)
	if err != nil || id == 0 {
		return out, err
	}
	rows, err := a.o.DB.SQL().QueryContext(ctx, `SELECT day, requests FROM an_day
		WHERE site = ? AND dim = ? AND value = ? AND day BETWEEN ? AND ?`, id, dimTotal, botTotalValue, from, to)
	if err != nil {
		return nil, fmt.Errorf("analytics: bots by day: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var day string
		var n int64
		if err := rows.Scan(&day, &n); err != nil {
			return nil, fmt.Errorf("analytics: bots by day: %w", err)
		}
		out[day] = n
	}
	return out, rows.Err()
}
