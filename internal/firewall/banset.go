package firewall

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/portbyte-id/server-panel/internal/store"
)

// The kernel sets automatic bans live in. PANEL-BLOCK matches each with one static
// line, so adding or lifting a ban never touches iptables.
const (
	BanSet4 = "panel-ban4"
	BanSet6 = "panel-ban6"
)

// BanSetMax is the capacity of each set.
const BanSetMax = 262144

// maxSetTimeout is the longest timeout an entry is given. ipset refuses much larger
// values, so a longer ban is added with this and refreshed by the next sync.
const maxSetTimeout = 2_000_000 * time.Second

// BanTimeLayout is how fw_bans stores times: fixed width, so text order is time order.
const BanTimeLayout = "2006-01-02T15:04:05.000000000Z"

// SetEntry is one banned prefix. A zero Timeout never expires.
type SetEntry struct {
	Prefix  netip.Prefix
	Timeout time.Duration
}

// HaveIPSet reports whether the ipset tool is on this host.
func HaveIPSet() bool {
	_, err := exec.LookPath("ipset")
	return err == nil
}

func setName(p netip.Prefix) string {
	if p.Addr().Is4() {
		return BanSet4
	}
	return BanSet6
}

func setSeconds(d time.Duration) string {
	if d <= 0 {
		return "0"
	}
	d = min(d, maxSetTimeout)
	return strconv.FormatInt(max(1, int64(d/time.Second)), 10)
}

func setNames(ipv6 bool) []string {
	if ipv6 {
		return []string{BanSet4, BanSet6}
	}
	return []string{BanSet4}
}

// EnsureSets creates the ban sets when they are missing.
func EnsureSets(ctx context.Context, cmd Cmd, ipv6 bool) error {
	for _, name := range setNames(ipv6) {
		fam := "inet"
		if name == BanSet6 {
			fam = "inet6"
		}
		if err := cmd.RunStdin(ctx, "", "ipset", "create", name, "hash:net", "family", fam,
			"timeout", "0", "counters", "maxelem", strconv.Itoa(BanSetMax), "-exist"); err != nil {
			return err
		}
	}
	return nil
}

// AddBan puts one prefix in its set, replacing the timeout of an entry already there.
func AddBan(ctx context.Context, cmd Cmd, e SetEntry) error {
	return cmd.RunStdin(ctx, "", "ipset", "add", setName(e.Prefix), e.Prefix.String(),
		"timeout", setSeconds(e.Timeout), "-exist")
}

// DelBan takes one prefix out of its set. A missing entry is not an error.
func DelBan(ctx context.Context, cmd Cmd, p netip.Prefix) error {
	return cmd.RunStdin(ctx, "", "ipset", "del", setName(p), p.String(), "-exist")
}

// SetState is what the kernel holds for one entry.
type SetState struct {
	// Timeout is the time left; zero means the entry never expires.
	Timeout time.Duration
	// Packets is how many packets the entry has dropped.
	Packets uint64
}

// ListBans reads both sets. A set that does not exist reads as empty.
func ListBans(ctx context.Context, cmd Cmd, ipv6 bool) (map[netip.Prefix]SetState, error) {
	out := map[netip.Prefix]SetState{}
	for _, name := range setNames(ipv6) {
		b, err := cmd.Output(ctx, "ipset", "save", name)
		if err != nil {
			if strings.Contains(err.Error(), "does not exist") {
				continue
			}
			return nil, err
		}
		for l := range strings.SplitSeq(string(b), "\n") {
			f := strings.Fields(l)
			if len(f) < 3 || f[0] != "add" {
				continue
			}
			p, err := ParsePrefix(f[2])
			if err != nil {
				continue
			}
			var st SetState
			for i := 3; i+1 < len(f); i += 2 {
				n, err := strconv.ParseUint(f[i+1], 10, 64)
				if err != nil {
					continue
				}
				switch f[i] {
				case "timeout":
					st.Timeout = time.Duration(n) * time.Second
				case "packets":
					st.Packets = n
				}
			}
			out[p] = st
		}
	}
	return out, nil
}

// SyncSets makes the sets hold exactly want: missing and drifted entries are added,
// extra ones removed, all in one `ipset restore`.
func SyncSets(ctx context.Context, cmd Cmd, ipv6 bool, want []SetEntry) error {
	if err := EnsureSets(ctx, cmd, ipv6); err != nil {
		return err
	}
	have, err := ListBans(ctx, cmd, ipv6)
	if err != nil {
		return err
	}
	var b strings.Builder
	keep := map[netip.Prefix]bool{}
	for _, e := range want {
		if !ipv6 && !e.Prefix.Addr().Is4() {
			continue
		}
		keep[e.Prefix] = true
		if h, ok := have[e.Prefix]; ok && !drifted(h.Timeout, e.Timeout) {
			continue
		}
		fmt.Fprintf(&b, "add %s %s timeout %s\n", setName(e.Prefix), e.Prefix, setSeconds(e.Timeout))
	}
	for p := range have {
		if !keep[p] {
			fmt.Fprintf(&b, "del %s %s\n", setName(p), p)
		}
	}
	if b.Len() == 0 {
		return nil
	}
	return cmd.RunStdin(ctx, b.String(), "ipset", "-exist", "restore")
}

// drifted reports whether a set entry's time left no longer matches the ban's.
func drifted(have, want time.Duration) bool {
	if have == 0 || want <= 0 {
		return (have == 0) != (want <= 0)
	}
	d := have - min(want, maxSetTimeout)
	return d > 2*time.Minute || d < -2*time.Minute
}

// DestroySets removes both sets. Call it only after PANEL-BLOCK stops referencing
// them; a set that does not exist is not an error.
func DestroySets(ctx context.Context, cmd Cmd) error {
	var errs []error
	for _, name := range setNames(true) {
		err := cmd.RunStdin(ctx, "", "ipset", "destroy", name)
		if err != nil && !strings.Contains(err.Error(), "does not exist") {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// FlushSets empties both sets. A set that does not exist is not an error.
func FlushSets(ctx context.Context, cmd Cmd) error {
	var errs []error
	for _, name := range setNames(true) {
		err := cmd.RunStdin(ctx, "", "ipset", "flush", name)
		if err != nil && !strings.Contains(err.Error(), "does not exist") {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ActiveBans reads the bans in force at now, each with the time it has left.
func ActiveBans(ctx context.Context, st *store.Store, now time.Time) ([]SetEntry, error) {
	rows, err := st.DB().QueryContext(ctx,
		`SELECT addr, expires_at FROM fw_bans
		  WHERE lifted_at IS NULL AND (expires_at IS NULL OR expires_at > ?)`,
		now.UTC().Format(BanTimeLayout))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SetEntry
	for rows.Next() {
		var addr string
		var expires sql.NullString
		if err := rows.Scan(&addr, &expires); err != nil {
			return nil, err
		}
		p, err := ParsePrefix(addr)
		if err != nil {
			continue
		}
		e := SetEntry{Prefix: p}
		if expires.Valid {
			at, err := time.Parse(BanTimeLayout, expires.String)
			if err != nil {
				continue
			}
			e.Timeout = at.Sub(now)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// loadBanSets creates the sets and fills them from fw_bans, ahead of a ruleset that
// references them.
func loadBanSets(ctx context.Context, st *store.Store, cmd Cmd, ipv6 bool, now time.Time) error {
	want, err := ActiveBans(ctx, st, now)
	if err != nil {
		return err
	}
	return SyncSets(ctx, cmd, ipv6, want)
}

// usesBanSets reports whether a ruleset references the ban sets.
func usesBanSets(text string) bool { return strings.Contains(text, "--match-set panel-ban") }

// stripBanSets removes the set-match lines, so a host whose sets cannot be created
// still gets the rest of its ruleset.
func stripBanSets(text string) string {
	var b strings.Builder
	for l := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if usesBanSets(l) {
			continue
		}
		b.WriteString(l + "\n")
	}
	return b.String()
}
