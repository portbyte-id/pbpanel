package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/portbyte-id/server-panel/internal/cron"
	"github.com/portbyte-id/server-panel/internal/notify"
	"github.com/portbyte-id/server-panel/internal/sites"
)

// maintScheduler is the part of the sites manager the maintenance built-in needs.
type maintScheduler interface {
	ApplyDueMaint(ctx context.Context, now time.Time) ([]sites.MaintTransition, error)
}

// siteMaintBuiltin is the cron built-in site.maint: it switches on the scheduled
// windows whose start has come and off those whose end has come (plan D6). Only
// scheduled windows are announced (plan D11): each start and end is a notice, a
// manual switch is not.
func siteMaintBuiltin(sc maintScheduler, em notify.Emitter) cron.BuiltinFunc {
	return func(ctx context.Context, out io.Writer) error {
		if sc == nil {
			return errors.New("the site store is not available; see the daemon log")
		}
		now := time.Now()
		trs, err := sc.ApplyDueMaint(ctx, now)
		for _, tr := range trs {
			verb, kind := "ended", notify.KindSiteMaintEnded
			if tr.Started {
				verb, kind = "started", notify.KindSiteMaintStarted
			}
			_, _ = fmt.Fprintf(out, "%s: scheduled maintenance %s\n", tr.Domain, verb)
			if em != nil {
				em.Emit(ctx, notify.Event{
					Kind: kind, Key: kind + ":" + tr.Domain, Source: "sites",
					Subject: "Maintenance " + verb + ": " + tr.Domain,
					Link:    "/sites/" + tr.Domain, At: now,
				})
			}
		}
		_, _ = fmt.Fprintf(out, "%d scheduled window(s) changed\n", len(trs))
		return err
	}
}
