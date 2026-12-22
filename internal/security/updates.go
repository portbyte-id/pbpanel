package security

import (
	"context"
	"fmt"
	"time"

	"github.com/portbyte-id/server-panel/internal/osdep"
	"github.com/portbyte-id/server-panel/internal/store"
)

const (
	statePackages = "packages"
	listsStale    = 7 * 24 * time.Hour
	pendingMedium = 50
)

// PackageList is the last scan's upgradable packages.
type PackageList struct {
	ScannedAt *time.Time `json:"scanned_at,omitempty"`
	osdep.PendingUpdates
	Auto   osdep.AutoUpdates `json:"auto"`
	Reboot bool              `json:"reboot_required"`
}

type updatesScanner struct {
	up  osdep.Updates
	st  *store.Store
	now func() time.Time
}

func (u *updatesScanner) Family() Family { return FamilyUpdates }

func (u *updatesScanner) Scan(ctx context.Context) (Result, error) {
	var res Result
	// A refresh that fails still leaves the last index to judge; its age says so.
	if err := u.up.RefreshLists(ctx); err != nil {
		res.Notes = append(res.Notes, "the package index could not be refreshed: "+err.Error())
	}
	pending, err := u.up.Pending(ctx)
	if err != nil {
		return Result{}, err
	}
	auto, err := u.up.AutoUpdates(ctx)
	if err != nil {
		return Result{}, err
	}
	reboot, rebootPkgs := u.up.RebootRequired()

	var security, other []string
	for _, p := range pending.Packages {
		line := fmt.Sprintf("%s %s -> %s", p.Name, p.From, p.To)
		if p.From == "" {
			line = fmt.Sprintf("%s %s (new)", p.Name, p.To)
		}
		if p.Security {
			security = append(security, line)
		} else {
			other = append(other, line)
		}
	}
	add := func(check string, sev Severity, title string, evidence []string) {
		res.Findings = append(res.Findings, Finding{Check: check, Target: "-", Severity: sev, Title: title, Evidence: evidence})
	}
	if len(security) > 0 {
		add("updates.security", High, fmt.Sprintf("%d security update(s) are waiting", len(security)), security)
	}
	if len(other) > 0 {
		sev := Low
		if len(other) >= pendingMedium {
			sev = Medium
		}
		add("updates.pending", sev, fmt.Sprintf("%d other update(s) are waiting", len(other)), other)
	}
	if reboot {
		add("updates.reboot_required", Medium, "A reboot is needed to finish an update", rebootPkgs)
	}
	if !auto.Enabled {
		why := "unattended-upgrades is switched off"
		if !auto.Installed {
			why = "the unattended-upgrades package is not installed"
		}
		add("updates.unattended_off", Medium, "Security updates are not installed automatically", []string{why})
	}
	if at, err := u.up.ListsUpdatedAt(); err != nil {
		res.Notes = append(res.Notes, err.Error())
	} else if u.now().Sub(at) > listsStale {
		add("updates.lists_stale", Low, "The package index is more than 7 days old",
			[]string{"last refreshed " + at.UTC().Format(time.RFC3339)})
	}

	now := u.now().UTC()
	if err := setState(ctx, u.st, statePackages, PackageList{ScannedAt: &now, PendingUpdates: pending, Auto: auto, Reboot: reboot}); err != nil {
		return Result{}, err
	}
	return res, nil
}
