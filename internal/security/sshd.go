package security

import (
	"bufio"
	"bytes"
	"context"
	"slices"
	"strconv"
	"strings"
)

// SSHConfig is sshd's effective configuration as `sshd -T` prints it: lower-case
// keys, every value of a repeated key kept.
type SSHConfig map[string][]string

// Get returns the first value of a key.
func (c SSHConfig) Get(key string) string {
	if v := c[key]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// ParseSSHConfig reads `sshd -T` output.
func ParseSSHConfig(out []byte) SSHConfig {
	c := SSHConfig{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		k, v, _ := strings.Cut(strings.TrimSpace(sc.Text()), " ")
		if k != "" {
			k = strings.ToLower(k)
			c[k] = append(c[k], strings.TrimSpace(v))
		}
	}
	return c
}

// Commander runs a command and returns its output.
type Commander interface {
	Output(ctx context.Context, name string, args ...string) ([]byte, error)
}

type sshScanner struct{ cmd Commander }

func (s *sshScanner) Family() Family { return FamilySSH }

func (s *sshScanner) Scan(ctx context.Context) (Result, error) {
	out, err := s.cmd.Output(ctx, "sshd", "-T")
	cfg := ParseSSHConfig(out)
	if err != nil || len(cfg["port"]) == 0 {
		why := "sshd -T printed no configuration"
		if err != nil {
			why = err.Error()
		}
		// What was found before is still true until sshd says otherwise.
		return Result{
			Findings: []Finding{{Check: "ssh.unreadable", Target: "-", Severity: Medium,
				Title: "The SSH server's configuration could not be read", Evidence: []string{why}}},
			Keep: func(f Finding) bool { return f.Check != "ssh.unreadable" },
		}, nil
	}
	return Result{Findings: sshFindings(cfg)}, nil
}

// passwordLogin reports whether sshd accepts a typed password, directly or
// through PAM's keyboard-interactive prompt.
func passwordLogin(c SSHConfig) bool {
	return c.Get("passwordauthentication") == "yes" ||
		(c.Get("kbdinteractiveauthentication") == "yes" && c.Get("usepam") == "yes")
}

func sshFindings(c SSHConfig) []Finding {
	var out []Finding
	add := func(check, target string, sev Severity, title string, keys ...string) {
		ev := make([]string, 0, len(keys))
		for _, k := range keys {
			ev = append(ev, k+" "+c.Get(k))
		}
		out = append(out, Finding{Check: check, Target: target, Severity: sev, Title: title, Evidence: ev})
	}
	root := c.Get("permitrootlogin")
	if root == "yes" {
		sev, title := High, "root can log in over SSH with a password"
		if !passwordLogin(c) {
			// Keys only for now; "yes" would let a password in again the day
			// password logins are turned back on.
			sev, title = Low, "root login would accept a password if password logins were turned on"
		}
		add("ssh.root_login", "permitrootlogin", sev, title, "permitrootlogin", "passwordauthentication")
	}
	if passwordLogin(c) {
		sev := Medium
		if root == "yes" {
			sev = High
		}
		add("ssh.password_auth", "passwordauthentication", sev, "SSH accepts password logins",
			"passwordauthentication", "kbdinteractiveauthentication", "usepam")
	}
	if c.Get("permitemptypasswords") == "yes" {
		add("ssh.empty_passwords", "permitemptypasswords", Critical, "SSH allows accounts with an empty password", "permitemptypasswords")
	}
	if n, err := strconv.Atoi(c.Get("maxauthtries")); err == nil && n > 4 {
		add("ssh.max_auth_tries", "maxauthtries", Low, "SSH allows many password guesses per connection", "maxauthtries")
	}
	if slices.Contains(c["port"], "22") {
		out = append(out, Finding{Check: "ssh.default_port", Target: "port", Severity: Info,
			Title: "SSH listens on the default port 22", Evidence: []string{
				"port 22",
				"Moving it cuts log noise. Change Port in sshd_config and open the new port on the Firewall page first.",
			}})
	}
	return out
}
