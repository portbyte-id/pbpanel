package security

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/portbyte-id/server-panel/internal/store"
)

// sshDropIn is read before every other drop-in: sshd keeps the first value it
// sees, so it has to sort before cloud-init's 50-cloud-init.conf.
const sshDropIn = "00-pbpanel.conf"

// sshUnit is the unit to reload after a change.
const sshUnit = "ssh"

const dropInHeader = "# Written by the panel. Change it on the Security page.\n"

// Errors of the sshd fix.
var (
	// ErrLockout is returned when a change could leave nobody able to log in.
	ErrLockout      = errors.New("this change could lock you out")
	ErrSSHPending   = errors.New("security: an SSH change is waiting to be confirmed")
	ErrNoSSHPending = errors.New("security: no SSH change is waiting")
	ErrSSHToken     = errors.New("security: that is not the pending SSH change")
	ErrSSHExpired   = errors.New("security: the confirmation window has passed")
)

// SSHPending is an applied change that reverts unless it is confirmed in time.
type SSHPending struct {
	Token     string    `json:"token"`
	StartedAt time.Time `json:"started_at"`
	Deadline  time.Time `json:"deadline"`
}

// sshFixer changes sshd's configuration through one panel-owned drop-in, with a
// guard against lockout and a revert unless confirmed.
type sshFixer struct {
	st     *store.Store
	cmd    Commander
	dir    string // sshd_config.d
	host   fs.FS  // for /etc/passwd, /etc/group and key files
	window func() time.Duration
	now    func() time.Time
	after  func(time.Duration, func()) (stop func())
	// keyUsers are the accounts the journal saw log in with a key lately.
	keyUsers func(ctx context.Context) (map[string]bool, error)
	// reverted runs after a change was rolled back.
	reverted func()
	logger   *slog.Logger

	mu   sync.Mutex
	stop func()
}

func (x *sshFixer) effective(ctx context.Context) (SSHConfig, error) {
	out, err := x.cmd.Output(ctx, "sshd", "-T")
	if err != nil {
		return nil, fmt.Errorf("security: read the SSH configuration: %w", err)
	}
	return ParseSSHConfig(out), nil
}

// wanted is the settings one finding's fix sets. value chooses between the two
// safe answers for root login.
func wanted(check, value string) (map[string]string, error) {
	switch check {
	case "ssh.root_login":
		if value == "" {
			value = "prohibit-password"
		}
		if value != "prohibit-password" && value != "no" {
			return nil, fmt.Errorf("%w: root login can be set to prohibit-password or no", ErrInvalid)
		}
		return map[string]string{"permitrootlogin": value}, nil
	case "ssh.password_auth":
		return map[string]string{"passwordauthentication": "no", "kbdinteractiveauthentication": "no"}, nil
	case "ssh.empty_passwords":
		return map[string]string{"permitemptypasswords": "no"}, nil
	case "ssh.max_auth_tries":
		return map[string]string{"maxauthtries": "4"}, nil
	}
	return nil, ErrNoFix
}

// sameValue compares settings the way sshd does: it prints prohibit-password as
// its older name.
func sameValue(a, b string) bool {
	norm := func(s string) string {
		if s == "without-password" {
			return "prohibit-password"
		}
		return strings.ToLower(s)
	}
	return norm(a) == norm(b)
}

type account struct {
	name, home, gid string
	groups          []string
}

func (x *sshFixer) accounts() ([]account, error) {
	passwd, err := fs.ReadFile(x.host, "etc/passwd")
	if err != nil {
		return nil, fmt.Errorf("security: read /etc/passwd: %w", err)
	}
	group, err := fs.ReadFile(x.host, "etc/group")
	if err != nil {
		return nil, fmt.Errorf("security: read /etc/group: %w", err)
	}
	var out []account
	for _, l := range strings.Split(string(passwd), "\n") {
		f := strings.Split(strings.TrimSpace(l), ":")
		if len(f) != 7 {
			continue
		}
		if sh := path.Base(f[6]); sh == "nologin" || sh == "false" {
			continue
		}
		out = append(out, account{name: f[0], gid: f[3], home: f[5]})
	}
	for _, l := range strings.Split(string(group), "\n") {
		f := strings.Split(strings.TrimSpace(l), ":")
		if len(f) != 4 {
			continue
		}
		members := strings.Split(f[3], ",")
		for i := range out {
			if out[i].gid == f[2] || slices.Contains(members, out[i].name) {
				out[i].groups = append(out[i].groups, f[0])
			}
		}
	}
	return out, nil
}

func matchAny(patterns []string, name string) bool {
	for _, line := range patterns {
		for _, p := range strings.Fields(line) {
			p, _, _ = strings.Cut(p, "@")
			if ok, _ := path.Match(p, name); ok {
				return true
			}
		}
	}
	return false
}

// admitted reports whether sshd's user and group lists let the account in.
func admitted(c SSHConfig, a account) bool {
	groupMatch := func(patterns []string) bool {
		return slices.ContainsFunc(a.groups, func(g string) bool { return matchAny(patterns, g) })
	}
	if matchAny(c["denyusers"], a.name) || groupMatch(c["denygroups"]) {
		return false
	}
	if len(c["allowusers"]) > 0 && !matchAny(c["allowusers"], a.name) {
		return false
	}
	if len(c["allowgroups"]) > 0 && !groupMatch(c["allowgroups"]) {
		return false
	}
	return true
}

var keyTypes = []string{"ssh-ed25519", "ssh-rsa", "ecdsa-sha2-", "sk-ssh-ed25519", "sk-ecdsa-sha2-"}

// usableKey reports whether an authorized_keys line gives a shell. A line with a
// forced command does not: cloud images leave one on root that only prints
// "log in as ubuntu".
func usableKey(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") || strings.Contains(line, "command=") {
		return false
	}
	f := strings.Fields(line)
	for i := range len(f) - 1 {
		for _, t := range keyTypes {
			if strings.HasPrefix(f[i], t) && len(f[i+1]) > 30 {
				return true
			}
		}
	}
	return false
}

func (x *sshFixer) hasKey(c SSHConfig, a account) bool {
	files := c.Get("authorizedkeysfile")
	if files == "" {
		files = ".ssh/authorized_keys"
	}
	for _, p := range strings.Fields(files) {
		p = strings.NewReplacer("%h", a.home, "%u", a.name, "%%", "%").Replace(p)
		if !strings.HasPrefix(p, "/") {
			p = path.Join(a.home, p)
		}
		data, err := fs.ReadFile(x.host, strings.TrimPrefix(path.Clean(p), "/"))
		if err != nil {
			continue
		}
		if slices.ContainsFunc(strings.Split(string(data), "\n"), usableKey) {
			return true
		}
	}
	return false
}

// guard refuses a change that could leave no way in (D5) and returns what the
// operator should know before confirming.
func (x *sshFixer) guard(ctx context.Context, cur SSHConfig, want map[string]string) ([]string, error) {
	rootAfter := cur.Get("permitrootlogin")
	if v, ok := want["permitrootlogin"]; ok {
		rootAfter = v
	}
	dropsPasswords := want["passwordauthentication"] == "no"
	dropsRoot := want["permitrootlogin"] == "no"
	// Root keeps only key logins under prohibit-password.
	rootKeyOnly := want["permitrootlogin"] == "prohibit-password"
	if !dropsPasswords && !dropsRoot && !rootKeyOnly {
		return nil, nil
	}
	if dropsPasswords && cur.Get("pubkeyauthentication") == "no" {
		return nil, fmt.Errorf("%w: public key authentication is off, so no login would remain", ErrLockout)
	}
	accounts, err := x.accounts()
	if err != nil {
		return nil, err
	}
	var keyed []account
	for _, a := range accounts {
		if a.name == "root" && (rootAfter == "no" || rootAfter == "forced-commands-only") {
			continue
		}
		if admitted(cur, a) && x.hasKey(cur, a) {
			keyed = append(keyed, a)
		}
	}
	if (dropsPasswords || rootKeyOnly) && len(keyed) == 0 {
		return nil, fmt.Errorf("%w: no account that SSH admits has a usable key in authorized_keys; add your public key first", ErrLockout)
	}
	if dropsRoot {
		keyed = slices.DeleteFunc(keyed, func(a account) bool {
			return !slices.Contains(a.groups, "sudo") && !slices.Contains(a.groups, "admin")
		})
		if len(keyed) == 0 {
			return nil, fmt.Errorf("%w: no account in the sudo or admin group has an SSH key, so root access over SSH would be lost", ErrLockout)
		}
	}
	names := make([]string, len(keyed))
	for i, a := range keyed {
		names[i] = a.name
	}
	warnings := []string{"Accounts with a key: " + strings.Join(names, ", ") + ". Open a new SSH session with one of them before you confirm."}
	if x.keyUsers != nil {
		seen, err := x.keyUsers(ctx)
		if err == nil && !slices.ContainsFunc(names, func(n string) bool { return seen[n] }) {
			warnings = append(warnings, "None of these accounts has logged in with a key in the last 30 days.")
		}
	}
	return warnings, nil
}

func (x *sshFixer) path() string { return filepath.Join(x.dir, sshDropIn) }

func (x *sshFixer) readDropIn() (body string, present bool, err error) {
	data, err := os.ReadFile(x.path())
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("security: read %s: %w", x.path(), err)
	}
	return string(data), true, nil
}

func (x *sshFixer) writeDropIn(body string) error {
	// The leading dot keeps sshd's *.conf include from reading a half-written file.
	tmp, err := os.CreateTemp(x.dir, ".pbpanel-*")
	if err != nil {
		return fmt.Errorf("security: write %s: %w", x.path(), err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, werr := tmp.WriteString(body)
	if err := errors.Join(werr, tmp.Chmod(0o600), tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("security: write %s: %w", x.path(), err)
	}
	return os.Rename(tmp.Name(), x.path())
}

func (x *sshFixer) restore(present bool, body string) error {
	if present {
		return x.writeDropIn(body)
	}
	if err := os.Remove(x.path()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("security: remove %s: %w", x.path(), err)
	}
	return nil
}

func (x *sshFixer) reload(ctx context.Context) error {
	// try- leaves a socket-activated sshd alone; it reads the file on its next start.
	if _, err := x.cmd.Output(ctx, "systemctl", "try-reload-or-restart", sshUnit); err != nil {
		return fmt.Errorf("security: reload the SSH server: %w", err)
	}
	return nil
}

// renderDropIn merges the wanted settings into what the panel set before.
func renderDropIn(old string, want map[string]string) string {
	set := map[string]string{}
	for _, l := range strings.Split(old, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), " "); ok && !strings.HasPrefix(k, "#") {
			set[strings.ToLower(k)] = v
		}
	}
	for k, v := range want {
		set[k] = v
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	b.WriteString(dropInHeader)
	for _, k := range keys {
		b.WriteString(k + " " + set[k] + "\n")
	}
	return b.String()
}

// Apply makes the change for one finding and starts the confirmation window.
func (x *sshFixer) Apply(ctx context.Context, check, value string) (SSHPending, []string, error) {
	want, err := wanted(check, value)
	if err != nil {
		return SSHPending{}, nil, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if _, err := x.pending(ctx); err == nil {
		return SSHPending{}, nil, ErrSSHPending
	} else if !errors.Is(err, ErrNoSSHPending) {
		return SSHPending{}, nil, err
	}
	cur, err := x.effective(ctx)
	if err != nil {
		return SSHPending{}, nil, err
	}
	warnings, err := x.guard(ctx, cur, want)
	if err != nil {
		return SSHPending{}, nil, err
	}
	old, present, err := x.readDropIn()
	if err != nil {
		return SSHPending{}, nil, err
	}
	tok := make([]byte, 16)
	if _, err := rand.Read(tok); err != nil {
		return SSHPending{}, nil, err
	}
	window := x.window()
	now := x.now().UTC().Truncate(time.Second)
	p := SSHPending{Token: hex.EncodeToString(tok), StartedAt: now, Deadline: now.Add(window)}
	// The way back is stored before anything changes, so a crash reverts.
	if _, err := x.st.DB().ExecContext(ctx, `INSERT INTO security_ssh_pending (id, token, started_at, deadline, prev_present, prev_body)
		VALUES (1, ?, ?, ?, ?, ?)`, p.Token, stamp(p.StartedAt), stamp(p.Deadline), present, old); err != nil {
		return SSHPending{}, nil, fmt.Errorf("security: record the pending change: %w", err)
	}
	// From here the change finishes or is undone, whatever happens to the request.
	ctx = context.WithoutCancel(ctx)
	undo := func(cause error, reload bool) (SSHPending, []string, error) {
		errs := []error{x.restore(present, old)}
		if reload {
			errs = append(errs, x.reload(ctx))
		}
		// The row stays when the undo failed, so the next start tries again.
		if errors.Join(errs...) == nil {
			errs = append(errs, x.clearPending(ctx))
		}
		return SSHPending{}, nil, errors.Join(append([]error{cause}, errs...)...)
	}
	if err := x.writeDropIn(renderDropIn(old, want)); err != nil {
		return undo(err, false)
	}
	if _, err := x.cmd.Output(ctx, "sshd", "-t"); err != nil {
		return undo(fmt.Errorf("security: sshd rejected the new configuration, nothing was changed: %w", err), false)
	}
	if err := x.reload(ctx); err != nil {
		return undo(err, true)
	}
	after, err := x.effective(ctx)
	if err != nil {
		return undo(err, true)
	}
	for k, v := range want {
		if !sameValue(after.Get(k), v) {
			return undo(fmt.Errorf("security: sshd still has %s %s; another line in sshd_config or sshd_config.d sets it first", k, after.Get(k)), true)
		}
	}
	x.stop = x.after(window, func() { x.expire(p.Token) })
	return p, warnings, nil
}

func (x *sshFixer) pending(ctx context.Context) (SSHPending, error) {
	var p SSHPending
	var started, deadline string
	err := x.st.DB().QueryRowContext(ctx, `SELECT token, started_at, deadline FROM security_ssh_pending WHERE id = 1`).
		Scan(&p.Token, &started, &deadline)
	if errors.Is(err, sql.ErrNoRows) {
		return SSHPending{}, ErrNoSSHPending
	}
	if err != nil {
		return SSHPending{}, err
	}
	p.StartedAt, p.Deadline = parseStamp(started), parseStamp(deadline)
	return p, nil
}

func (x *sshFixer) clearPending(ctx context.Context) error {
	_, err := x.st.DB().ExecContext(ctx, `DELETE FROM security_ssh_pending`)
	return err
}

// Confirm keeps the pending change.
func (x *sshFixer) Confirm(ctx context.Context, token string) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	p, err := x.pending(ctx)
	if err != nil {
		return err
	}
	if p.Token != token {
		return ErrSSHToken
	}
	if x.now().After(p.Deadline) {
		return ErrSSHExpired
	}
	if x.stop != nil {
		x.stop()
	}
	return x.clearPending(ctx)
}

// Revert rolls the pending change back now.
func (x *sshFixer) Revert(ctx context.Context) error {
	x.mu.Lock()
	err := x.revertLocked(context.WithoutCancel(ctx))
	x.mu.Unlock()
	if err == nil && x.reverted != nil {
		x.reverted()
	}
	return err
}

func (x *sshFixer) revertLocked(ctx context.Context) error {
	var present bool
	var body string
	err := x.st.DB().QueryRowContext(ctx, `SELECT prev_present, prev_body FROM security_ssh_pending WHERE id = 1`).Scan(&present, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoSSHPending
	}
	if err != nil {
		return err
	}
	if x.stop != nil {
		x.stop()
	}
	// The row stays until both steps worked, so the next start tries again.
	if err := x.restore(present, body); err != nil {
		return err
	}
	if err := x.reload(ctx); err != nil {
		return err
	}
	return x.clearPending(ctx)
}

func (x *sshFixer) expire(token string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	x.mu.Lock()
	p, err := x.pending(ctx)
	if err != nil || p.Token != token {
		x.mu.Unlock()
		return
	}
	err = x.revertLocked(ctx)
	x.mu.Unlock()
	if err != nil {
		x.logger.Error("security: the unconfirmed SSH change could not be reverted", "error", err)
		return
	}
	x.logger.Warn("security: reverted an SSH change that was not confirmed")
	if x.reverted != nil {
		x.reverted()
	}
}

// Recover reverts a change the last run left unconfirmed.
func (x *sshFixer) Recover(ctx context.Context) error {
	if err := x.Revert(ctx); err != nil && !errors.Is(err, ErrNoSSHPending) {
		return err
	}
	return nil
}
