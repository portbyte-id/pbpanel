package autoban

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"strings"
	"time"

	"github.com/portbyte-id/server-panel/internal/firewall"
)

// Evidence is one event that led to a ban.
type Evidence struct {
	At     time.Time `json:"at"`
	Addr   string    `json:"addr"`
	Detail string    `json:"detail"`
}

// Ban is one row of fw_bans.
type Ban struct {
	ID         int64      `json:"id"`
	Addr       string     `json:"addr"`
	Family     int        `json:"family"`
	Jail       string     `json:"jail"`
	Reason     string     `json:"reason"`
	Evidence   []Evidence `json:"evidence"`
	Events     int        `json:"events"`
	Offense    int        `json:"offense"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  *time.Time `json:"expiresAt"` // nil is permanent
	LiftedAt   *time.Time `json:"liftedAt"`  // nil is active
	LiftedBy   string     `json:"liftedBy"`
	ReportedAt *time.Time `json:"reportedAt"`
	AbuseScore *int       `json:"abuseScore"`
	// Hits is how many packets the kernel has dropped for this entry.
	Hits uint64 `json:"hits"`
	// Country is filled by the API.
	Country string `json:"country,omitempty"`
}

const banColumns = `id, addr, family, jail, reason, evidence, events, offense, created_at, expires_at, lifted_at, lifted_by, reported_at, abuse_score`

func stamp(t time.Time) string { return t.UTC().Format(firewall.BanTimeLayout) }

func parseStamp(s sql.NullString) *time.Time {
	if !s.Valid {
		return nil
	}
	t, err := time.Parse(firewall.BanTimeLayout, s.String)
	if err != nil {
		return nil
	}
	return &t
}

func scanBan(row interface{ Scan(...any) error }) (Ban, error) {
	var b Ban
	var evidence, created string
	var expires, lifted, reported sql.NullString
	var score sql.NullInt64
	if err := row.Scan(&b.ID, &b.Addr, &b.Family, &b.Jail, &b.Reason, &evidence, &b.Events, &b.Offense,
		&created, &expires, &lifted, &b.LiftedBy, &reported, &score); err != nil {
		return b, err
	}
	if t := parseStamp(sql.NullString{String: created, Valid: true}); t != nil {
		b.CreatedAt = *t
	}
	b.ExpiresAt, b.LiftedAt, b.ReportedAt = parseStamp(expires), parseStamp(lifted), parseStamp(reported)
	if score.Valid {
		n := int(score.Int64)
		b.AbuseScore = &n
	}
	if err := json.Unmarshal([]byte(evidence), &b.Evidence); err != nil || b.Evidence == nil {
		b.Evidence = []Evidence{}
	}
	return b, nil
}

// Get returns one ban.
func (e *Engine) Get(ctx context.Context, id int64) (Ban, error) {
	b, err := scanBan(e.o.Store.DB().QueryRowContext(ctx, `SELECT `+banColumns+` FROM fw_bans WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrNotFound
	}
	return b, err
}

// ListQuery selects a page of bans, newest first.
type ListQuery struct {
	History bool // lifted bans instead of active ones
	Jail    string
	Search  string // part of the address
	Before  int64  // only ids below this
	Limit   int
}

// List returns a page of bans with the kernel's hit counters.
func (e *Engine) List(ctx context.Context, q ListQuery) ([]Ban, error) {
	where := []string{"lifted_at IS NULL AND (expires_at IS NULL OR expires_at > ?)"}
	args := []any{stamp(e.now())}
	if q.History {
		where = []string{"(lifted_at IS NOT NULL OR expires_at <= ?)"}
	}
	if q.Jail != "" {
		where, args = append(where, "jail = ?"), append(args, q.Jail)
	}
	if q.Search != "" {
		where, args = append(where, "instr(addr, ?) > 0"), append(args, strings.ToLower(q.Search))
	}
	if q.Before > 0 {
		where, args = append(where, "id < ?"), append(args, q.Before)
	}
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 100
	}
	rows, err := e.o.Store.DB().QueryContext(ctx,
		`SELECT `+banColumns+` FROM fw_bans WHERE `+strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT ?`,
		append(args, q.Limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Ban{}
	for rows.Next() {
		b, err := scanBan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !q.History && len(out) > 0 && e.o.HaveIPSet() {
		set, err := firewall.ListBans(ctx, e.o.Cmd, e.o.IPv6)
		if err != nil {
			e.log.Debug("auto-ban: read the sets", "error", err)
		}
		for i := range out {
			if p, err := firewall.ParsePrefix(out[i].Addr); err == nil {
				out[i].Hits = set[p].Packets
			}
		}
	}
	return out, nil
}

// latest returns the newest ban of an address, or nil.
func (e *Engine) latest(ctx context.Context, addr netip.Prefix) (*Ban, error) {
	b, err := scanBan(e.o.Store.DB().QueryRowContext(ctx,
		`SELECT `+banColumns+` FROM fw_bans WHERE addr = ? ORDER BY id DESC LIMIT 1`, addr.String()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (e *Engine) active(b *Ban) bool {
	return b.LiftedAt == nil && (b.ExpiresAt == nil || b.ExpiresAt.After(e.now()))
}

// duration is how long the n-th ban of an address lasts in jail j; zero is
// permanent.
func (j Jail) duration(offense int) time.Duration {
	if j.PermanentAfter > 0 && offense > j.PermanentAfter {
		return 0
	}
	secs := float64(j.BanSeconds) * math.Pow(j.Factor, float64(offense-1))
	return time.Duration(math.Min(secs, float64(j.MaxBanSeconds))) * time.Second
}

// autoBan bans addr for the events in its window. It returns the events still
// worth counting: those after the address's last ban, when they alone do not reach
// the threshold.
func (e *Engine) autoBan(ctx context.Context, c *config, j Jail, addr netip.Prefix, events []sample) ([]sample, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()

	last, err := e.latest(ctx, addr)
	if err != nil {
		return events, err
	}
	if last != nil {
		if e.active(last) {
			return nil, nil
		}
		// A backfill after a restart re-reads old lines. They must not re-ban an
		// address the operator released, or count twice against one.
		floor := last.CreatedAt
		if last.LiftedBy == liftedOperator && last.LiftedAt != nil {
			floor = *last.LiftedAt
		}
		var after []sample
		for _, s := range events {
			if s.At.After(floor) {
				after = append(after, s)
			}
		}
		if len(after) < len(events) {
			return after, nil
		}
	}
	if why := e.NeverBan(ctx, addr); why != "" {
		e.log.Debug("auto-ban: spared", "address", addr, "jail", j.Name, "reason", why)
		return nil, nil
	}
	if over, err := e.overCap(ctx, c); err != nil || over {
		return nil, err
	}

	evidence := make([]Evidence, 0, maxEvidence)
	for _, s := range events[max(0, len(events)-maxEvidence):] {
		evidence = append(evidence, Evidence{s.At, s.Addr, s.Detail})
	}
	reason := fmt.Sprintf("%d %s in %s", len(events), jailEvents(j.Name), shortDuration(time.Duration(j.WindowSeconds)*time.Second))
	offense, err := e.offense(ctx, c, addr)
	if err != nil {
		return events, err
	}
	b, err := e.insert(ctx, addr, j.Name, reason, evidence, len(events), offense, j.duration(offense), nil)
	if err != nil {
		return events, err
	}
	e.recent = append(e.recent, e.now())
	e.addDigest(b)
	e.queueReport(ctx, b)
	return nil, nil
}

// overCap enforces the per-minute limit and the set's capacity. Bans over it are
// dropped, not queued. The caller holds opMu.
func (e *Engine) overCap(ctx context.Context, c *config) (bool, error) {
	cutoff := e.now().Add(-time.Minute)
	i := 0
	for i < len(e.recent) && e.recent[i].Before(cutoff) {
		i++
	}
	e.recent = e.recent[i:]
	why := ""
	if len(e.recent) >= c.maxPerMinute {
		why = fmt.Sprintf("more than %d bans in a minute", c.maxPerMinute)
	} else {
		var n int
		if err := e.o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM fw_bans WHERE lifted_at IS NULL`).Scan(&n); err != nil {
			return false, err
		}
		if n >= firewall.BanSetMax*9/10 {
			why = "the ban set is 90% full"
		}
	}
	if why == "" {
		return false, nil
	}
	e.lastDrop = e.now()
	if !e.capped {
		e.capped = true
		e.capHit(ctx, why)
	}
	return true, nil
}

func (e *Engine) offense(ctx context.Context, c *config, addr netip.Prefix) (int, error) {
	var n int
	err := e.o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM fw_bans WHERE addr = ? AND created_at > ?`,
		addr.String(), stamp(e.now().Add(-c.history))).Scan(&n)
	return n + 1, err
}

// insert stores a ban and adds it to the kernel set. The caller holds opMu and has
// checked that the address has no active ban. A zero duration is permanent.
func (e *Engine) insert(ctx context.Context, addr netip.Prefix, jail, reason string, evidence []Evidence,
	events, offense int, d time.Duration, score *int) (Ban, error) {
	now := e.now().UTC()
	// An expired row the sweeper has not reached yet would break the unique index.
	if _, err := e.o.Store.DB().ExecContext(ctx,
		`UPDATE fw_bans SET lifted_at = expires_at, lifted_by = ? WHERE addr = ? AND lifted_at IS NULL AND expires_at <= ?`,
		liftedExpired, addr.String(), stamp(now)); err != nil {
		return Ban{}, err
	}
	raw, err := json.Marshal(evidence)
	if err != nil {
		return Ban{}, err
	}
	family := 4
	if addr.Addr().Is6() {
		family = 6
	}
	var expires any
	if d > 0 {
		expires = stamp(now.Add(d))
	}
	res, err := e.o.Store.DB().ExecContext(ctx,
		`INSERT INTO fw_bans (addr, family, jail, reason, evidence, events, offense, created_at, expires_at, abuse_score)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		addr.String(), family, jail, reason, string(raw), events, offense, stamp(now), expires, score)
	if err != nil {
		return Ban{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Ban{}, err
	}
	e.log.Info("address banned", "address", addr, "jail", jail, "reason", reason, "duration", d)
	e.kernelAdd(ctx, firewall.SetEntry{Prefix: addr, Timeout: d})
	return e.Get(ctx, id)
}

// ManualRequest is a ban the operator asks for.
type ManualRequest struct {
	Addr      string
	Duration  time.Duration
	Permanent bool
	Reason    string
}

// Ban bans an address the operator named. The never-ban list applies.
func (e *Engine) Ban(ctx context.Context, r ManualRequest) (Ban, error) {
	c := e.config(ctx)
	p, err := firewall.ParsePrefix(r.Addr)
	if err != nil {
		return Ban{}, fieldErr("addr", "enter an IP address or CIDR")
	}
	if !strings.Contains(r.Addr, "/") {
		p = banPrefix(p.Addr(), c.v6Prefix)
	}
	if p.Bits() == 0 {
		return Ban{}, fieldErr("addr", "that covers every address")
	}
	if !r.Permanent && (r.Duration < time.Minute || r.Duration > 365*24*time.Hour) {
		return Ban{}, fieldErr("duration", "must be between a minute and a year")
	}
	reason := strings.TrimSpace(r.Reason)
	if reason == "" {
		reason = "banned by the operator"
	}
	if len(reason) > maxDetail {
		return Ban{}, fieldErr("reason", "at most %d characters", maxDetail)
	}
	if why := e.NeverBan(ctx, p); why != "" {
		return Ban{}, &FieldError{Field: "addr", Msg: fmt.Sprintf("%s cannot be banned: %s", p, why), Refused: true}
	}
	if r.Permanent {
		r.Duration = 0
	}

	e.opMu.Lock()
	defer e.opMu.Unlock()
	last, err := e.latest(ctx, p)
	if err != nil {
		return Ban{}, err
	}
	if last != nil && e.active(last) {
		return Ban{}, ErrAlreadyBanned
	}
	offense, err := e.offense(ctx, c, p)
	if err != nil {
		return Ban{}, err
	}
	return e.insert(ctx, p, JailManual, reason, []Evidence{}, 0, offense, r.Duration, nil)
}

// activeBan returns an active ban by id. The caller holds opMu.
func (e *Engine) activeBan(ctx context.Context, id int64) (Ban, netip.Prefix, error) {
	b, err := e.Get(ctx, id)
	if err != nil {
		return b, netip.Prefix{}, err
	}
	if !e.active(&b) {
		return b, netip.Prefix{}, ErrNotActive
	}
	p, err := firewall.ParsePrefix(b.Addr)
	return b, p, err
}

func (e *Engine) lift(ctx context.Context, id int64, p netip.Prefix, by string) error {
	if _, err := e.o.Store.DB().ExecContext(ctx, `UPDATE fw_bans SET lifted_at = ?, lifted_by = ? WHERE id = ?`,
		stamp(e.now()), by, id); err != nil {
		return err
	}
	e.kernelDel(ctx, p)
	return nil
}

// Unban lifts a ban now.
func (e *Engine) Unban(ctx context.Context, id int64) error {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	_, p, err := e.activeBan(ctx, id)
	if err != nil {
		return err
	}
	return e.lift(ctx, id, p, liftedOperator)
}

// Extend adds d to the time a ban has left.
func (e *Engine) Extend(ctx context.Context, id int64, d time.Duration) (Ban, error) {
	if d < time.Minute || d > 365*24*time.Hour {
		return Ban{}, fieldErr("duration", "must be between a minute and a year")
	}
	e.opMu.Lock()
	defer e.opMu.Unlock()
	b, p, err := e.activeBan(ctx, id)
	if err != nil {
		return b, err
	}
	if b.ExpiresAt == nil {
		return b, fieldErr("duration", "the ban is already permanent")
	}
	return e.setExpiry(ctx, id, p, b.ExpiresAt.Add(d).Sub(e.now()))
}

// MakePermanent removes a ban's expiry.
func (e *Engine) MakePermanent(ctx context.Context, id int64) (Ban, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	b, p, err := e.activeBan(ctx, id)
	if err != nil {
		return b, err
	}
	return e.setExpiry(ctx, id, p, 0)
}

func (e *Engine) setExpiry(ctx context.Context, id int64, p netip.Prefix, d time.Duration) (Ban, error) {
	var expires any
	if d > 0 {
		expires = stamp(e.now().Add(d))
	}
	if _, err := e.o.Store.DB().ExecContext(ctx, `UPDATE fw_bans SET expires_at = ? WHERE id = ?`, expires, id); err != nil {
		return Ban{}, err
	}
	e.kernelAdd(ctx, firewall.SetEntry{Prefix: p, Timeout: d})
	return e.Get(ctx, id)
}

// LiftAllowed lifts the active bans that overlap a new allow-list entry.
func (e *Engine) LiftAllowed(ctx context.Context, addr string) error {
	allowed, err := firewall.ParsePrefix(addr)
	if err != nil {
		return err
	}
	e.opMu.Lock()
	defer e.opMu.Unlock()
	rows, err := e.o.Store.DB().QueryContext(ctx, `SELECT id, addr FROM fw_bans WHERE lifted_at IS NULL`)
	if err != nil {
		return err
	}
	hit := map[int64]netip.Prefix{}
	for rows.Next() {
		var id int64
		var a string
		if err := rows.Scan(&id, &a); err != nil {
			_ = rows.Close()
			return err
		}
		if p, err := firewall.ParsePrefix(a); err == nil && p.Overlaps(allowed) {
			hit[id] = p
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var errs []error
	for id, p := range hit {
		errs = append(errs, e.lift(ctx, id, p, liftedAllowlist))
	}
	return errors.Join(errs...)
}

// kernelLive reports whether the sets should hold the bans: ipset is there and the
// firewall is on, or being turned on.
func (e *Engine) kernelLive(ctx context.Context) bool {
	if !e.o.HaveIPSet() {
		return false
	}
	var n int
	err := e.o.Store.DB().QueryRowContext(ctx,
		`SELECT (SELECT enabled FROM fw_state WHERE id = 1) + (SELECT count(*) FROM fw_pending)`).Scan(&n)
	return err == nil && n > 0
}

// kernelAdd and kernelDel log failures rather than return them: the row is stored,
// and the next sweep brings the set in line with it.
func (e *Engine) kernelAdd(ctx context.Context, s firewall.SetEntry) {
	if !e.kernelLive(ctx) || (!e.o.IPv6 && s.Prefix.Addr().Is6()) {
		return
	}
	err := firewall.AddBan(ctx, e.o.Cmd, s)
	if err != nil {
		if err = firewall.EnsureSets(ctx, e.o.Cmd, e.o.IPv6); err == nil {
			err = firewall.AddBan(ctx, e.o.Cmd, s)
		}
	}
	if err != nil {
		e.log.Error("auto-ban: add to the kernel set", "address", s.Prefix, "error", err)
	}
}

func (e *Engine) kernelDel(ctx context.Context, p netip.Prefix) {
	if !e.kernelLive(ctx) || (!e.o.IPv6 && p.Addr().Is6()) {
		return
	}
	if err := firewall.DelBan(ctx, e.o.Cmd, p); err != nil {
		e.log.Error("auto-ban: remove from the kernel set", "address", p, "error", err)
	}
}

// Sweep marks expired bans, drops old history, brings the sets in line with the
// table and sends the notifications that are due.
func (e *Engine) Sweep(ctx context.Context) {
	c := e.config(ctx)
	e.opMu.Lock()
	defer e.opMu.Unlock()
	now := e.now()
	db := e.o.Store.DB()
	if _, err := db.ExecContext(ctx,
		`UPDATE fw_bans SET lifted_at = expires_at, lifted_by = ? WHERE lifted_at IS NULL AND expires_at <= ?`,
		liftedExpired, stamp(now)); err != nil {
		e.log.Error("auto-ban: expire bans", "error", err)
	}
	if c.history > 0 {
		if _, err := db.ExecContext(ctx, `DELETE FROM fw_bans WHERE lifted_at < ?`, stamp(now.Add(-c.history))); err != nil {
			e.log.Error("auto-ban: prune history", "error", err)
		}
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM fw_abuse_cache WHERE checked_at < ?`, stamp(now.Add(-48*time.Hour))); err != nil {
		e.log.Error("auto-ban: prune the reputation cache", "error", err)
	}
	if e.kernelLive(ctx) {
		want, err := firewall.ActiveBans(ctx, e.o.Store, now)
		if err == nil {
			err = firewall.SyncSets(ctx, e.o.Cmd, e.o.IPv6, want)
		}
		if err != nil {
			e.log.Error("auto-ban: sync the kernel sets", "error", err)
		}
	}
	e.flushNotices(ctx)
}

// Summary is the state above the ban table.
type Summary struct {
	Enabled bool `json:"enabled"`
	// Enforced is true when packets from banned addresses are being dropped.
	// Reason says why not: off, ipset_missing, firewall_off or apply_needed.
	// apply_needed is also set when auto-ban is off but its rule is still live.
	Enforced bool           `json:"enforced"`
	Reason   string         `json:"reason"`
	Active   map[string]int `json:"active"`
	Total    int            `json:"total"`
	Last24h  int            `json:"last24h"`
	CapHit   bool           `json:"capHit"`
	// Dropped counts events lost because the engine was behind.
	Dropped uint64 `json:"dropped"`
}

// Summary reads the counts and whether bans are enforced.
func (e *Engine) Summary(ctx context.Context) (Summary, error) {
	e.invalidate() // a settings change should show at once
	c := e.config(ctx)
	s := Summary{Enabled: c.enabled, Active: map[string]int{}, Dropped: e.dropped.Load()}
	e.opMu.Lock()
	s.CapHit = e.capped
	e.opMu.Unlock()

	rows, err := e.o.Store.DB().QueryContext(ctx,
		`SELECT jail, count(*) FROM fw_bans WHERE lifted_at IS NULL AND (expires_at IS NULL OR expires_at > ?) GROUP BY jail`,
		stamp(e.now()))
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var jail string
		var n int
		if err := rows.Scan(&jail, &n); err != nil {
			_ = rows.Close()
			return s, err
		}
		s.Active[jail], s.Total = n, s.Total+n
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return s, err
	}
	if err := e.o.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM fw_bans WHERE created_at > ?`,
		stamp(e.now().Add(-24*time.Hour))).Scan(&s.Last24h); err != nil {
		return s, err
	}

	var on int
	var confirmed string
	if err := e.o.Store.DB().QueryRowContext(ctx, `SELECT enabled, confirmed_v4 FROM fw_state WHERE id = 1`).
		Scan(&on, &confirmed); err != nil {
		return s, err
	}
	live := on == 1 && strings.Contains(confirmed, "--match-set "+firewall.BanSet4)
	switch {
	case !e.o.HaveIPSet():
		s.Reason = "ipset_missing"
	case !c.enabled && !live:
		s.Reason = "off"
	case on != 1:
		s.Reason = "firewall_off"
	case c.enabled != live:
		s.Reason = "apply_needed"
		s.Enforced = live
	default:
		s.Enforced = true
	}
	return s, nil
}

// Flush lifts every active ban and empties the sets. It needs only the database
// and ipset, for `pbp ban flush` on a console.
func (e *Engine) Flush(ctx context.Context) (int64, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	res, err := e.o.Store.DB().ExecContext(ctx,
		`UPDATE fw_bans SET lifted_at = ?, lifted_by = ? WHERE lifted_at IS NULL`, stamp(e.now()), liftedOperator)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if e.o.HaveIPSet() {
		err = firewall.FlushSets(ctx, e.o.Cmd)
	}
	return n, err
}

// UnbanAddr lifts the active bans covering an address, for `pbp unban`.
func (e *Engine) UnbanAddr(ctx context.Context, addr string) (int, error) {
	want, err := firewall.ParsePrefix(addr)
	if err != nil {
		return 0, fieldErr("addr", "enter an IP address or CIDR")
	}
	bans, err := e.List(ctx, ListQuery{Limit: 500})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, b := range bans {
		if p, err := firewall.ParsePrefix(b.Addr); err == nil && p.Overlaps(want) {
			if err := e.Unban(ctx, b.ID); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}
