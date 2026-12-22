package wafmon

import "sync"

// observerBuffer is how many parsed requests a subscriber may fall behind before
// the surplus is dropped. The collector never waits for a subscriber.
const observerBuffer = 4096

// observers is the fan-out behind Collector.Observe (roadmap X2). Each subscriber
// has its own buffered channel and goroutine, so a slow subscriber costs its own
// drops and nothing else.
type observers struct {
	mu      sync.RWMutex
	chans   []chan Request
	events  []chan Event
	dropped uint64
}

// Observe registers fn to receive every access-log request the collector parses,
// in the order it parsed them, on a goroutine of its own. fn runs outside the
// collector's lock. A subscriber that falls more than observerBuffer requests
// behind loses the surplus, counted by ObserverDropped. Subscribers are kept for
// the life of the collector.
func (c *Collector) Observe(fn func(Request)) {
	ch := make(chan Request, observerBuffer)
	c.obs.mu.Lock()
	c.obs.chans = append(c.obs.chans, ch)
	c.obs.mu.Unlock()
	go func() {
		for r := range ch {
			fn(r)
		}
	}()
}

// ObserverDropped is how many requests subscribers missed because they were
// behind, since the collector started.
func (c *Collector) ObserverDropped() uint64 {
	c.obs.mu.RLock()
	defer c.obs.mu.RUnlock()
	return c.obs.dropped
}

// emit hands reqs to every subscriber without blocking.
func (c *Collector) emit(reqs []Request) {
	if len(reqs) == 0 {
		return
	}
	c.obs.mu.Lock()
	defer c.obs.mu.Unlock()
	for _, ch := range c.obs.chans {
		for _, r := range reqs {
			select {
			case ch <- r:
			default:
				c.obs.dropped++
			}
		}
	}
}

// ObserveEvents is Observe for WAF events, from either engine.
func (c *Collector) ObserveEvents(fn func(Event)) {
	ch := make(chan Event, observerBuffer)
	c.obs.mu.Lock()
	c.obs.events = append(c.obs.events, ch)
	c.obs.mu.Unlock()
	go func() {
		for e := range ch {
			fn(e)
		}
	}()
}

// emitEvents hands events to every subscriber without blocking.
func (c *Collector) emitEvents(events []Event) {
	if len(events) == 0 {
		return
	}
	c.obs.mu.Lock()
	defer c.obs.mu.Unlock()
	for _, ch := range c.obs.events {
		for _, e := range events {
			select {
			case ch <- e:
			default:
				c.obs.dropped++
			}
		}
	}
}
