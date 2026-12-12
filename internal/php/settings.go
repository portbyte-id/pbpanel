package php

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"strings"
	"text/template"
)

// InputError is a rejected form value, for a 422 that names the field.
type InputError struct {
	Field string
	Msg   string
}

func (e *InputError) Error() string { return e.Field + ": " + e.Msg }

func bad(field, format string, args ...any) error {
	return &InputError{Field: field, Msg: fmt.Sprintf(format, args...)}
}

// Settings are the php.ini directives the form owns. They are written to
// conf.d/zz-panel.ini, which is read last; php.ini itself stays raw text.
type Settings struct {
	MemoryLimit       string `json:"memory_limit"`
	UploadMaxFilesize string `json:"upload_max_filesize"`
	PostMaxSize       string `json:"post_max_size"`
	// MaxExecutionTime is in seconds; 0 means no limit.
	MaxExecutionTime int    `json:"max_execution_time"`
	DateTimezone     string `json:"date_timezone"`
}

// DefaultSettings are what a freshly installed version renders.
func DefaultSettings() Settings {
	return Settings{
		MemoryLimit:       "256M",
		UploadMaxFilesize: "64M",
		PostMaxSize:       "64M",
		MaxExecutionTime:  60,
		DateTimezone:      "UTC",
	}
}

var (
	iniSizeRe  = regexp.MustCompile(`^[0-9]{1,7}[KMG]?$`)
	timezoneRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+){0,2}$`)
)

// Validate checks every field. A value that passes is safe to write after `=`
// in an ini file.
func (s Settings) Validate() error {
	const sizeHelp = "must be digits with an optional K, M or G, for example 256M"
	if s.MemoryLimit != "-1" && !iniSizeRe.MatchString(s.MemoryLimit) {
		return bad("memory_limit", "%s (-1 removes the limit)", sizeHelp)
	}
	if !iniSizeRe.MatchString(s.UploadMaxFilesize) {
		return bad("upload_max_filesize", "%s", sizeHelp)
	}
	if !iniSizeRe.MatchString(s.PostMaxSize) {
		return bad("post_max_size", "%s", sizeHelp)
	}
	if s.MaxExecutionTime < 0 || s.MaxExecutionTime > 86400 {
		return bad("max_execution_time", "must be from 0 (no limit) to 86400 seconds")
	}
	if len(s.DateTimezone) > 64 || !timezoneRe.MatchString(s.DateTimezone) {
		return bad("date_timezone", "must be a timezone name such as UTC or Europe/Rome")
	}
	return nil
}

// PoolSettings are the process-manager options of one site's pool.
type PoolSettings struct {
	// PM is static, dynamic or ondemand.
	PM          string `json:"pm"`
	MaxChildren int    `json:"max_children"`
	// StartServers, MinSpareServers and MaxSpareServers apply to dynamic only.
	StartServers    int `json:"start_servers"`
	MinSpareServers int `json:"min_spare_servers"`
	MaxSpareServers int `json:"max_spare_servers"`
	// MaxRequests recycles a child after that many requests; 0 never does.
	MaxRequests int `json:"max_requests"`
	// IdleTimeout is how long an ondemand child lives without work, in seconds.
	IdleTimeout int `json:"idle_timeout"`
	// SlowlogTimeout writes a stack trace to the pool's slow log for a request
	// that runs longer than this many seconds. 0 turns the slow log off. A pool
	// saved before this field existed reads 0 until its settings are saved.
	SlowlogTimeout int `json:"slowlog_timeout"`
}

// DefaultPoolSettings suit a small site.
func DefaultPoolSettings() PoolSettings {
	return PoolSettings{
		PM: "dynamic", MaxChildren: 5, StartServers: 2, MinSpareServers: 1, MaxSpareServers: 3,
		MaxRequests: 500, IdleTimeout: 10, SlowlogTimeout: 5,
	}
}

// Validate checks the fields, including the relations FPM itself insists on,
// so the form says which field is wrong instead of relaying `php-fpm -t`.
func (s PoolSettings) Validate() error {
	switch s.PM {
	case "static", "dynamic", "ondemand":
	default:
		return bad("pm", "must be static, dynamic or ondemand")
	}
	if s.MaxChildren < 1 || s.MaxChildren > 1000 {
		return bad("max_children", "must be from 1 to 1000")
	}
	if s.MaxRequests < 0 || s.MaxRequests > 1000000 {
		return bad("max_requests", "must be from 0 (never recycle) to 1000000")
	}
	if s.IdleTimeout < 1 || s.IdleTimeout > 3600 {
		return bad("idle_timeout", "must be from 1 to 3600 seconds")
	}
	if s.SlowlogTimeout < 0 || s.SlowlogTimeout > 3600 {
		return bad("slowlog_timeout", "must be from 0 (off) to 3600 seconds")
	}
	if s.PM == "dynamic" {
		switch {
		case s.MinSpareServers < 1 || s.MinSpareServers > s.MaxChildren:
			return bad("min_spare_servers", "must be from 1 to max_children")
		case s.MaxSpareServers < s.MinSpareServers || s.MaxSpareServers > s.MaxChildren:
			return bad("max_spare_servers", "must be from min_spare_servers to max_children")
		case s.StartServers < s.MinSpareServers || s.StartServers > s.MaxSpareServers:
			return bad("start_servers", "must be from min_spare_servers to max_spare_servers")
		}
	}
	return nil
}

// maxPoolName keeps the socket path well inside the 108 bytes a Unix socket
// address may be.
const maxPoolName = 48

// PoolName maps a domain to an FPM pool name: dots and dashes become
// underscores. A name that would be too long is cut and given a short hash of
// the whole domain, so two long domains with the same beginning stay apart.
// Different domains can still map to one name (`a-b.test`, `a.b.test`); the
// caller rejects that collision rather than letting two sites share a socket.
func PoolName(domain string) string {
	name := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return '_'
	}, domain)
	if len(name) > maxPoolName {
		sum := sha256.Sum256([]byte(domain))
		name = name[:maxPoolName-9] + "_" + hex.EncodeToString(sum[:4])
	}
	return name
}

var poolNameRe = regexp.MustCompile(`^[a-z0-9_]{1,48}$`)

// Pool is everything a pool file is rendered from.
type Pool struct {
	Name     string
	Domain   string
	Version  string
	Root     string
	Settings PoolSettings
	// Isolation makes the pool run as its site's own user, with its own temp,
	// session and upload directories. The zero value is the shared pool every
	// site had before isolation: it runs as www and renders exactly as it did.
	Isolation Isolation
}

// Isolation is what a pool needs to run as its site's own user (docs/design/
// site-isolation-plan.md, D4 and D5).
type Isolation struct {
	// User is the site's system user. Empty means the pool is not isolated.
	User string
	// DataDir is the site's data directory, outside its web root. Its tmp,
	// sessions and uploads subdirectories are where PHP writes its own files.
	DataDir string
	// Hardened adds the disable_functions preset: the functions that run a
	// command. Off by default, because many apps need some of them.
	Hardened bool
}

// HardenedDisabledFunctions is the disable_functions preset of a hardened site.
const HardenedDisabledFunctions = "exec,passthru,shell_exec,system,proc_open,popen,pcntl_exec"

// Isolated reports whether the pool runs as its own user.
func (i Isolation) Isolated() bool { return i.User != "" }

// idlePool is the pool php-fpm.conf itself defines. FPM refuses to run with no
// pool at all, and the master must stay up after its last site is removed
// (step 2.7), so one pool that serves nothing always exists. It listens on a
// Unix socket, never on TCP.
const idlePool = "panel_idle"

const fpmConfTemplate = `; Managed by PB panel. Rewritten when it differs; edit pools and php.ini instead.
[global]
; A real file, not /proc/self/fd/2 or /dev/stderr: under systemd neither is
; openable and FPM exits 78 before it reads a pool. The unit lists this file in
; ReadWritePaths and the panel creates it before the first start.
error_log = {{.ErrorLog}}
daemonize = no

; FPM does not start without a pool. This one serves no site; it keeps the
; version up when the last PHP site on it is removed.
[` + idlePool + `]
user = {{.User}}
group = {{.User}}
listen = {{.IdleSocket}}
listen.owner = {{.User}}
listen.group = {{.User}}
listen.mode = 0600
pm = ondemand
pm.max_children = 1

include = {{.PoolGlob}}
`

const formIniTemplate = `; Managed by PB panel (PHP settings). Rewritten on every save; edit it there.
memory_limit = {{.MemoryLimit}}
upload_max_filesize = {{.UploadMaxFilesize}}
post_max_size = {{.PostMaxSize}}
max_execution_time = {{.MaxExecutionTime}}
date.timezone = {{.DateTimezone}}
`

const poolTemplate = `; Managed by PB panel for {{.Domain}} (PHP pool). Rewritten on every save.
[{{.Name}}]
user = {{.RunAs}}
group = {{.RunAs}}
listen = {{.Socket}}
listen.owner = {{.RunAs}}
listen.group = {{.ListenGroup}}
listen.mode = 0660
chdir = {{.Root}}

pm = {{.S.PM}}
pm.max_children = {{.S.MaxChildren}}
{{- if eq .S.PM "dynamic"}}
pm.start_servers = {{.S.StartServers}}
pm.min_spare_servers = {{.S.MinSpareServers}}
pm.max_spare_servers = {{.S.MaxSpareServers}}
{{- end}}
{{- if eq .S.PM "ondemand"}}
pm.process_idle_timeout = {{.S.IdleTimeout}}s
{{- end}}
pm.max_requests = {{.S.MaxRequests}}
request_slowlog_timeout = {{.S.SlowlogTimeout}}s
slowlog = {{.SlowLog}}

catch_workers_output = yes
php_admin_flag[log_errors] = on
php_admin_value[error_log] = {{.ErrorLog}}
{{- if .Iso.Isolated}}
; Isolated: PHP sees its web root and its own data directory only, and keeps
; its temp files, sessions and uploads there, not in a place another site uses.
php_admin_value[open_basedir] = {{.OpenBasedir}}
php_admin_value[sys_temp_dir] = {{.Tmp}}
php_admin_value[upload_tmp_dir] = {{.Uploads}}
php_admin_value[session.save_path] = {{.Sessions}}
env[TMPDIR] = {{.Tmp}}
{{- if .Iso.Hardened}}
php_admin_value[disable_functions] = {{.Disabled}}
{{- end}}
{{- end}}
`

var tmpl = template.Must(template.New("php").Option("missingkey=error").Parse(""))

func init() {
	for name, text := range map[string]string{
		"php-fpm.conf": fpmConfTemplate,
		"zz-panel.ini": formIniTemplate,
		"pool":         poolTemplate,
	} {
		template.Must(tmpl.New(name).Parse(text))
	}
}

func execute(name string, data any) ([]byte, error) {
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		return nil, fmt.Errorf("php: render %s: %w", name, err)
	}
	return buf.Bytes(), nil
}

// RenderFPMConf renders php-fpm.conf for a version.
func (p Paths) RenderFPMConf(ver string) ([]byte, error) {
	if err := CheckVersion(ver); err != nil {
		return nil, err
	}
	return execute("php-fpm.conf", struct{ User, IdleSocket, PoolGlob, ErrorLog string }{
		WWWUser, p.Socket(ver, idlePool), path.Join(p.PoolDir(ver), "*.conf"), p.FPMErrorLog(ver),
	})
}

// RenderFormIni renders conf.d/zz-panel.ini.
func RenderFormIni(s Settings) ([]byte, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return execute("zz-panel.ini", s)
}

// RenderPool renders a site's pool file.
func (p Paths) RenderPool(pool Pool) ([]byte, error) {
	if err := CheckVersion(pool.Version); err != nil {
		return nil, err
	}
	if !poolNameRe.MatchString(pool.Name) || pool.Name == idlePool {
		return nil, fmt.Errorf("php: %q is not a usable pool name", pool.Name)
	}
	if err := pool.Settings.Validate(); err != nil {
		return nil, err
	}
	// An ini value ends at a newline and `;` starts a comment; the sites
	// package validates both values, this is the second line.
	for what, v := range map[string]string{"domain": pool.Domain, "web root": pool.Root} {
		if v == "" || strings.ContainsAny(v, " \t\r\n;\"'\\#[]=$\x00") {
			return nil, fmt.Errorf("php: %s %q cannot be written into a pool file", what, v)
		}
	}
	if !p.ServesRoot(pool.Root) || path.Clean(pool.Root) != pool.Root {
		return nil, fmt.Errorf("php: web root %q is outside %s and the allowed web roots, where FPM cannot be given it", pool.Root, p.SitesRoot())
	}
	iso := pool.Isolation
	view := poolView{
		Name: pool.Name, Domain: pool.Domain, Socket: p.Socket(pool.Version, pool.Name), Root: pool.Root,
		ErrorLog: p.ErrorLog(pool.Domain), SlowLog: p.SlowLog(pool.Name), S: pool.Settings,
		RunAs: WWWUser, ListenGroup: WWWUser, Iso: iso,
	}
	if iso.Isolated() {
		if err := p.checkIsolation(iso); err != nil {
			return nil, err
		}
		view.RunAs = iso.User
		view.OpenBasedir = strings.Join([]string{pool.Root, iso.DataDir + "/tmp", iso.DataDir + "/sessions", iso.DataDir + "/uploads"}, ":")
		view.Tmp = iso.DataDir + "/tmp"
		view.Uploads = iso.DataDir + "/uploads"
		view.Sessions = iso.DataDir + "/sessions"
		view.Disabled = HardenedDisabledFunctions
	}
	return execute("pool", view)
}

// poolView is the data the pool template is rendered from.
type poolView struct {
	Name, Domain, Socket, Root, ErrorLog string
	SlowLog                              string
	RunAs, ListenGroup                   string
	S                                    PoolSettings
	Iso                                  Isolation
	OpenBasedir, Tmp, Uploads, Sessions  string
	Disabled                             string
}

// checkIsolation refuses an isolated pool whose user or data directory could not
// be written into a pool file safely, or that sits outside the site data root.
func (p Paths) checkIsolation(iso Isolation) error {
	if !isolatedUserRe.MatchString(iso.User) {
		return fmt.Errorf("php: %q is not a site user name", iso.User)
	}
	if iso.DataDir == "" || path.Clean(iso.DataDir) != iso.DataDir || !strings.HasPrefix(iso.DataDir, p.SiteDataRoot()+"/") {
		return fmt.Errorf("php: data directory %q is not under %s", iso.DataDir, p.SiteDataRoot())
	}
	if strings.ContainsAny(iso.DataDir, " \t\r\n;\"'\\#[]=$:\x00") {
		return fmt.Errorf("php: data directory %q cannot be written into a pool file", iso.DataDir)
	}
	return nil
}

var isolatedUserRe = regexp.MustCompile(`^s_[a-z0-9_]{1,30}$`)

// SiteDataRoot is the directory holding each isolated site's data directory. It
// is outside every web root, and the unit lists it as writable.
func (p Paths) SiteDataRoot() string { return path.Join(p.Root, "services", "site-data") }

// SiteDataDir is one site's data directory: tmp, sessions and uploads live under it.
func (p Paths) SiteDataDir(domain string) string { return path.Join(p.SiteDataRoot(), domain) }
