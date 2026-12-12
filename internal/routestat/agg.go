package routestat

import (
	"container/heap"
	"sync"
	"time"

	"github.com/portbyte-id/server-panel/internal/hist"
)

// Defaults from the plan (D4, D5, D6).
const (
	DefaultRoutes   = 300
	DefaultSlowKeep = 50
	DefaultSlowMS   = 1000.0
	hourSec         = 3600
	daySec          = 86400
)

// Sample is one parsed access-log request, as the metrics package hands it in.
// Times are in milliseconds, as wafmon parses them.
type Sample struct {
	Site   string
	Time   time.Time
	Method string
	Path   string // the request target, query included
	Status int
	Bytes  int64
	RID    string
	IP     string
	RTMS   float64
	HasRT  bool
	URTMS  float64
	HasURT bool
}

// SlowRequest is one entry of the slowest-requests list. Path has no query
// string unless KeepQuery was set; IP is truncated unless FullIP was set.
type SlowRequest struct {
	Site   string
	Time   int64
	Method string
	Route  string
	Path   string
	Status int
	Bytes  int64
	RID    string
	IP     string
	RTMS   float64
	URTMS  float64
	HasURT bool
}

// Options configure an Aggregator. The function fields are optional.
type Options struct {
	Routes    int  // routes kept per site per hour; 0 means DefaultRoutes
	SlowKeep  int  // slowest requests kept per site per day; 0 means DefaultSlowKeep
	KeepQuery bool // keep the query string in stored paths
	FullIP    bool // keep full client addresses

	// Threshold is the slow threshold in ms for a site. Nil means DefaultSlowMS.
	Threshold func(site string) float64
	// Patterns are the operator's route rules for a site. Nil means none.
	Patterns func(site string) []Pattern
	// Watermark is the newest hour (unix start) already written for a site. Nil
	// means nothing was written before: every hour is kept.
	Watermark func(site string) int64
	// SeedSlow returns the slowest requests already stored for a site and day,
	// so a restart merges into them instead of replacing them. Nil means none.
	SeedSlow func(site string, day int64) []SlowRequest
}

// RouteAgg is one route's totals within one hour.
type RouteAgg struct {
	Count, Slow, S5xx int64
	RT, URT           hist.H
	RTSum, URTSum     float64
	RTMax             float64
}

func (a *RouteAgg) observe(s Sample, slowMS float64) {
	a.Count++
	if s.Status >= 500 {
		a.S5xx++
	}
	if s.HasRT {
		a.RTSum += s.RTMS
		a.RTMax = max(a.RTMax, s.RTMS)
		if s.RTMS >= slowMS {
			a.Slow++
		}
		a.RT.Add(s.RTMS / 1000)
	}
	if s.HasURT {
		a.URTSum += s.URTMS
		a.URT.Add(s.URTMS / 1000)
	}
}

func (a *RouteAgg) merge(o *RouteAgg) {
	a.Count += o.Count
	a.Slow += o.Slow
	a.S5xx += o.S5xx
	a.RT.Merge(o.RT)
	a.URT.Merge(o.URT)
	a.RTSum += o.RTSum
	a.URTSum += o.URTSum
	a.RTMax = max(a.RTMax, o.RTMax)
}

type hourKey struct {
	site  string
	start int64
}

type hourState struct {
	routes map[string]*RouteAgg
	other  RouteAgg
	sealed bool
}

type dayKey struct {
	site string
	day  int64
}

type dayState struct {
	heap   slowHeap
	keys   map[slowKey]bool
	sealed bool
}

type slowKey struct {
	ts        int64
	rid, path string
}

// Aggregator folds requests into the open hour's route table and the day's
// slowest-request list. Callers take a Batch with Snapshot, write it, and then
// call Commit so the closed parts are dropped. Nothing is dropped on a failed
// write.
type Aggregator struct {
	mu    sync.Mutex
	o     Options
	hours map[hourKey]*hourState
	days  map[dayKey]*dayState
	wm    map[string]int64
	late  uint64
}

// New builds an Aggregator.
func New(o Options) *Aggregator {
	if o.Routes <= 0 {
		o.Routes = DefaultRoutes
	}
	if o.SlowKeep <= 0 {
		o.SlowKeep = DefaultSlowKeep
	}
	return &Aggregator{
		o:     o,
		hours: map[hourKey]*hourState{},
		days:  map[dayKey]*dayState{},
		wm:    map[string]int64{},
	}
}

// Late is how many samples arrived for an hour that had already closed.
func (a *Aggregator) Late() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.late
}

func (a *Aggregator) watermark(site string) (int64, bool) {
	if v, ok := a.wm[site]; ok {
		return v, true
	}
	if a.o.Watermark == nil {
		return 0, false
	}
	v := a.o.Watermark(site)
	a.wm[site] = v
	return v, true
}

func (a *Aggregator) threshold(site string) float64 {
	if a.o.Threshold == nil {
		return DefaultSlowMS
	}
	return a.o.Threshold(site)
}

// Add folds one request in.
func (a *Aggregator) Add(s Sample) {
	a.mu.Lock()
	defer a.mu.Unlock()
	hour := s.Time.Unix() / hourSec * hourSec
	hk := hourKey{s.Site, hour}

	skip := false
	if wm, ok := a.watermark(s.Site); ok && hour <= wm {
		skip = true // already written by an earlier run; the log backfill replays it
	}
	if hs := a.hours[hk]; hs != nil && hs.sealed {
		skip = true
		a.late++
	}
	if !skip {
		var patterns []Pattern
		if a.o.Patterns != nil {
			patterns = a.o.Patterns(s.Site)
		}
		a.addRoute(hk, Route(s.Path, patterns), s)
	}
	if s.HasRT {
		a.addSlow(s)
	}
}

func (a *Aggregator) addRoute(hk hourKey, route string, s Sample) {
	hs := a.hours[hk]
	if hs == nil {
		hs = &hourState{routes: map[string]*RouteAgg{}}
		a.hours[hk] = hs
	}
	agg := hs.routes[route]
	if agg == nil {
		if len(hs.routes) >= a.o.Routes {
			// Evict the route with the least total time into (other), so the
			// rest of the table stays exact and a rare slow route still ranks.
			var min string
			var minSum float64
			first := true
			for name, r := range hs.routes {
				if first || r.RTSum < minSum || (r.RTSum == minSum && name < min) {
					min, minSum, first = name, r.RTSum, false
				}
			}
			hs.other.merge(hs.routes[min])
			delete(hs.routes, min)
		}
		agg = &RouteAgg{}
		hs.routes[route] = agg
	}
	agg.observe(s, a.threshold(s.Site))
}

func (a *Aggregator) addSlow(s Sample) {
	day := s.Time.Unix() / daySec * daySec
	dk := dayKey{s.Site, day}
	ds := a.days[dk]
	if ds == nil {
		ds = &dayState{keys: map[slowKey]bool{}}
		a.days[dk] = ds
		if a.o.SeedSlow != nil {
			for _, it := range a.o.SeedSlow(s.Site, day) {
				ds.offer(it, a.o.SlowKeep)
			}
		}
	}
	var patterns []Pattern
	if a.o.Patterns != nil {
		patterns = a.o.Patterns(s.Site)
	}
	path := s.Path
	if !a.o.KeepQuery {
		path = StripQuery(path)
	}
	ip := s.IP
	if !a.o.FullIP {
		ip = TruncateIP(ip)
	}
	ds.offer(SlowRequest{
		Site: s.Site, Time: s.Time.Unix(), Method: s.Method,
		Route: Route(s.Path, patterns), Path: path, Status: s.Status, Bytes: s.Bytes,
		RID: s.RID, IP: ip, RTMS: s.RTMS, URTMS: s.URTMS, HasURT: s.HasURT,
	}, a.o.SlowKeep)
}

// offer keeps the n slowest requests seen. Duplicates (the same time, request id
// and path) are ignored, so a seeded or replayed request is not counted twice.
func (ds *dayState) offer(it SlowRequest, n int) {
	k := slowKey{it.Time, it.RID, it.Path}
	if ds.keys[k] {
		return
	}
	if len(ds.heap) < n {
		heap.Push(&ds.heap, it)
		ds.keys[k] = true
		return
	}
	if it.RTMS <= ds.heap[0].RTMS {
		return
	}
	old := ds.heap[0]
	delete(ds.keys, slowKey{old.Time, old.RID, old.Path})
	ds.heap[0] = it
	heap.Fix(&ds.heap, 0)
	ds.keys[k] = true
}

// HourSnap is one hour's route table, copied.
type HourSnap struct {
	Site   string
	Start  int64
	Closed bool
	Rows   map[string]RouteAgg
}

// SlowSnap is one day's slowest requests, copied, slowest first.
type SlowSnap struct {
	Site   string
	Day    int64
	Closed bool
	Items  []SlowRequest
}

// Batch is what a writer stores in one transaction.
type Batch struct {
	Hours []HourSnap
	Slow  []SlowSnap
}

// Snapshot copies the current state. An hour or day that ended by now is sealed:
// later samples for it are counted as late, and Commit drops it once written.
func (a *Aggregator) Snapshot(now time.Time) Batch {
	a.mu.Lock()
	defer a.mu.Unlock()
	nowS := now.Unix()
	var b Batch
	for hk, hs := range a.hours {
		if hk.start+hourSec <= nowS {
			hs.sealed = true
		}
		rows := make(map[string]RouteAgg, len(hs.routes)+1)
		for name, r := range hs.routes {
			rows[name] = *r
		}
		if hs.other.Count > 0 {
			rows[OtherRoute] = hs.other
		}
		b.Hours = append(b.Hours, HourSnap{Site: hk.site, Start: hk.start, Closed: hs.sealed, Rows: rows})
	}
	for dk, ds := range a.days {
		if dk.day+daySec <= nowS {
			ds.sealed = true
		}
		items := make([]SlowRequest, len(ds.heap))
		copy(items, ds.heap)
		b.Slow = append(b.Slow, SlowSnap{Site: dk.site, Day: dk.day, Closed: ds.sealed, Items: items})
	}
	return b
}

// Commit is called after b was written. wrote maps each site to the newest
// closed hour that was stored for it; those hours are kept as the watermark. The
// closed parts of b are dropped from memory.
func (a *Aggregator) Commit(b Batch, wrote map[string]int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for site, h := range wrote {
		if cur, ok := a.wm[site]; !ok || h > cur {
			a.wm[site] = h
		}
	}
	for _, h := range b.Hours {
		if h.Closed {
			delete(a.hours, hourKey{h.Site, h.Start})
		}
	}
	for _, d := range b.Slow {
		if d.Closed {
			delete(a.days, dayKey{d.Site, d.Day})
		}
	}
}

// slowHeap is a min-heap on RTMS: the root is the fastest of the kept requests,
// the first to go when a slower one arrives.
type slowHeap []SlowRequest

func (h slowHeap) Len() int           { return len(h) }
func (h slowHeap) Less(i, j int) bool { return h[i].RTMS < h[j].RTMS }
func (h slowHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *slowHeap) Push(x any)        { *h = append(*h, x.(SlowRequest)) }
func (h *slowHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}
