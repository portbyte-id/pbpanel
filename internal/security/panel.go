package security

import (
	"context"
	"fmt"
	"time"
)

// Settings reads the panel's settings. *settings.Registry implements it.
type Settings interface {
	Str(ctx context.Context, name string) (string, error)
	Int(ctx context.Context, name string) (int, error)
	Bool(ctx context.Context, name string) (bool, error)
	Duration(ctx context.Context, name string) (time.Duration, error)
}

type panelScanner struct {
	set Settings
	// bootstrapCert reports that the panel still serves its first-run certificate.
	bootstrapCert func() (bootstrap, known bool)
	// latest is the panel's cached release check.
	latest func(ctx context.Context) (current, latest string, available bool)
}

func (p *panelScanner) Family() Family { return FamilyPanel }

const defaultPanelPort = 8443

func (p *panelScanner) Scan(ctx context.Context) (Result, error) {
	port, err := p.set.Int(ctx, "panel.port")
	if err != nil {
		return Result{}, err
	}
	attempts, err := p.set.Int(ctx, "login.max_attempts")
	if err != nil {
		return Result{}, err
	}
	lockout, err := p.set.Duration(ctx, "login.lockout")
	if err != nil {
		return Result{}, err
	}
	idle, err := p.set.Duration(ctx, "session.idle_timeout")
	if err != nil {
		return Result{}, err
	}
	shell, err := p.set.Bool(ctx, "cron.allow_shell")
	if err != nil {
		return Result{}, err
	}
	var res Result
	add := func(check, target string, sev Severity, title, evidence string) {
		res.Findings = append(res.Findings, Finding{Check: check, Target: target, Severity: sev, Title: title, Evidence: []string{evidence}})
	}
	if port == defaultPanelPort {
		add("panel.default_port", "panel.port", Info, "The panel listens on its default port", fmt.Sprintf("panel.port is %d", port))
	}
	if p.bootstrapCert != nil {
		if boot, known := p.bootstrapCert(); known && boot {
			add("panel.bootstrap_cert", "-", Medium, "The panel still uses its first-run certificate",
				"browsers cannot tell this server from an impostor")
		}
	}
	if p.latest != nil {
		if cur, latest, newer := p.latest(ctx); newer {
			add("panel.outdated", "-", Medium, "A newer panel release is available", cur+" is installed, "+latest+" is available")
		}
	}
	if attempts > 10 || lockout < 5*time.Minute {
		add("panel.login_throttle_weak", "login", Low, "The login throttle is weak",
			fmt.Sprintf("login.max_attempts %d, login.lockout %s", attempts, lockout))
	}
	if idle > 12*time.Hour {
		add("panel.idle_timeout_long", "session.idle_timeout", Low, "Idle sessions stay signed in for a long time",
			"session.idle_timeout is "+idle.String())
	}
	if shell {
		add("panel.cron_shell", "cron.allow_shell", Info, "Cron jobs may run shell scripts", "cron.allow_shell is on")
	}
	return res, nil
}
