// Package security scans the host for what should be fixed first and keeps the
// findings (docs/design/security-checks-plan.md). A scan never changes the host;
// only an operator's click does. The package names no distribution: packages go
// through osdep.
package security

import (
	"context"
	"errors"
	"time"
)

// Severity ranks a finding and sets its weight in the score.
type Severity string

// The severities, worst first.
const (
	Critical Severity = "critical"
	High     Severity = "high"
	Medium   Severity = "medium"
	Low      Severity = "low"
	Info     Severity = "info"
)

var weights = map[Severity]int{Critical: 25, High: 10, Medium: 4, Low: 1, Info: 0}

// Family groups the checks that run together and fail together.
type Family string

// The five families.
const (
	FamilyUpdates   Family = "updates"
	FamilySSH       Family = "ssh"
	FamilyExposure  Family = "exposure"
	FamilyIntegrity Family = "integrity"
	FamilyPanel     Family = "panel"
)

// Families is every family, in the order the page shows them.
var Families = []Family{FamilyUpdates, FamilySSH, FamilyExposure, FamilyIntegrity, FamilyPanel}

// Fix names what the Fix button of a check does. Empty means there is none.
type Fix string

// The fixes. Everything not listed links to the page that owns it.
const (
	FixUpdatesAll      Fix = "updates.all"
	FixUpdatesSecurity Fix = "updates.security"
	FixUnattended      Fix = "unattended"
	FixSSH             Fix = "ssh"
	FixChmod           Fix = "chmod"
	FixChown           Fix = "chown"
	FixBaseline        Fix = "baseline"
	FixAcceptFile      Fix = "accept_file"
)

type checkInfo struct {
	family Family
	fix    Fix
	link   string
}

// catalogue is every check the panel knows (§4.1).
var catalogue = map[string]checkInfo{
	"updates.pending":         {family: FamilyUpdates, fix: FixUpdatesAll},
	"updates.security":        {family: FamilyUpdates, fix: FixUpdatesSecurity},
	"updates.reboot_required": {family: FamilyUpdates},
	"updates.unattended_off":  {family: FamilyUpdates, fix: FixUnattended},
	"updates.lists_stale":     {family: FamilyUpdates},

	"ssh.root_login":      {family: FamilySSH, fix: FixSSH},
	"ssh.password_auth":   {family: FamilySSH, fix: FixSSH},
	"ssh.empty_passwords": {family: FamilySSH, fix: FixSSH},
	"ssh.max_auth_tries":  {family: FamilySSH, fix: FixSSH},
	"ssh.default_port":    {family: FamilySSH},
	"ssh.unreadable":      {family: FamilySSH},

	"exposure.firewall_off":     {family: FamilyExposure, link: "/firewall"},
	"exposure.firewall_dirty":   {family: FamilyExposure, link: "/firewall"},
	"exposure.public_listener":  {family: FamilyExposure, link: "/firewall"},
	"exposure.docker_published": {family: FamilyExposure, link: "/docker"},
	"exposure.unused_rule":      {family: FamilyExposure, link: "/firewall"},

	"panel.default_port":        {family: FamilyPanel, link: "/settings"},
	"panel.bootstrap_cert":      {family: FamilyPanel, link: "/tls"},
	"panel.outdated":            {family: FamilyPanel, link: "/settings"},
	"panel.login_throttle_weak": {family: FamilyPanel, link: "/settings"},
	"panel.idle_timeout_long":   {family: FamilyPanel, link: "/settings"},
	"panel.cron_shell":          {family: FamilyPanel, link: "/settings"},

	"integrity.no_baseline":    {family: FamilyIntegrity, fix: FixBaseline},
	"integrity.php_changed":    {family: FamilyIntegrity, fix: FixAcceptFile},
	"integrity.php_new":        {family: FamilyIntegrity, fix: FixAcceptFile},
	"integrity.php_in_uploads": {family: FamilyIntegrity, link: "/files"},
	"integrity.world_writable": {family: FamilyIntegrity, fix: FixChmod},
	"integrity.wrong_owner":    {family: FamilyIntegrity, fix: FixChown},
	"integrity.malware":        {family: FamilyIntegrity, link: "/files"},
	"integrity.truncated":      {family: FamilyIntegrity},
	"integrity.unreadable":     {family: FamilyIntegrity},
}

// Finding is one thing a scan found.
type Finding struct {
	ID         int64       `json:"id"`
	Check      string      `json:"check"`
	Target     string      `json:"target"`
	Family     Family      `json:"family"`
	Severity   Severity    `json:"severity"`
	Status     string      `json:"status"`
	Title      string      `json:"title"`
	Evidence   []string    `json:"evidence"`
	FirstSeen  time.Time   `json:"first_seen"`
	LastSeen   time.Time   `json:"last_seen"`
	ResolvedAt *time.Time  `json:"resolved_at,omitempty"`
	Fix        Fix         `json:"fix,omitempty"`
	Link       string      `json:"link,omitempty"`
	Accepted   *Acceptance `json:"accepted,omitempty"`
}

// Acceptance is the operator's "I accept this risk", with the reason.
type Acceptance struct {
	Reason     string     `json:"reason"`
	AcceptedAt time.Time  `json:"accepted_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	// Whole is set when every finding of the check is accepted.
	Whole bool `json:"whole"`
}

// Result is what one family's scan returns.
type Result struct {
	Findings []Finding
	// Keep reports an open finding the scan could not re-examine; it stays open.
	Keep func(Finding) bool
	// Notes are lines for the job output.
	Notes []string
}

// Scanner examines one family. An error keeps that family's previous findings:
// a check that could not run has not been fixed.
type Scanner interface {
	Family() Family
	Scan(ctx context.Context) (Result, error)
}

// Event is one line of a finding's history.
type Event struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Detail string    `json:"detail,omitempty"`
}

// Run is one scan.
type Run struct {
	ID         int64             `json:"id"`
	Trigger    string            `json:"trigger"`
	Families   []Family          `json:"families"`
	StartedAt  time.Time         `json:"started_at"`
	FinishedAt *time.Time        `json:"finished_at,omitempty"`
	Score      *int              `json:"score,omitempty"`
	Errors     map[Family]string `json:"errors"`
}

// FamilySummary is one family's card.
type FamilySummary struct {
	Family Family           `json:"family"`
	Counts map[Severity]int `json:"counts"`
	// ScannedAt is nil until the family has been scanned.
	ScannedAt *time.Time `json:"scanned_at,omitempty"`
	Error     string     `json:"error,omitempty"`
}

// Overview is what the page opens with.
type Overview struct {
	// Score is nil until a scan has finished.
	Score    *int            `json:"score"`
	LastRun  *Run            `json:"last_run"`
	Families []FamilySummary `json:"families"`
	Findings []Finding       `json:"findings"`
	Scanning bool            `json:"scanning"`
}

// Errors callers match with errors.Is.
var (
	ErrBusy     = errors.New("security: a scan is already running")
	ErrNotFound = errors.New("security: no such finding")
	ErrNoFix    = errors.New("security: this finding has no automatic fix")
	ErrInvalid  = errors.New("security: invalid request")
)

// Score is 100 less the weight of every open finding nobody accepted, floor 0.
func Score(findings []Finding) int {
	score := 100
	for _, f := range findings {
		if f.Status == statusOpen && f.Accepted == nil {
			score -= weights[f.Severity]
		}
	}
	return max(score, 0)
}
