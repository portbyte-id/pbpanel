package sites

import (
	"testing"
	"time"
)

// Scheduled maintenance windows (plan D6): the rules for a window's times, the
// cron job's transitions, and a whole window on the test rig, whose clock is
// 2026-11-17 12:00 UTC. Behaviour under test: internal/sites/maint.go. The
// existing maint_test.go covers the switch itself.

var (
	schedNow   = time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	schedStart = "2026-11-17T13:00:00Z"
	schedEnd   = "2026-11-17T14:00:00Z"
)

func TestMaintWindowRules(t *testing.T) {
	cases := []struct {
		name            string
		in              MaintInput
		wantStart       string
		wantEnd         string
		wantPending     bool
		wantErrorFields string
	}{
		{name: "off drops the schedule", in: MaintInput{Active: false, StartsAt: schedStart, EndsAt: schedEnd}},
		{name: "on now", in: MaintInput{Active: true, EndsAt: schedEnd}, wantEnd: schedEnd},
		{name: "past start is on now", in: MaintInput{Active: true, StartsAt: "2026-11-17T11:00:00Z"}},
		{name: "future start waits", in: MaintInput{Active: true, StartsAt: schedStart, EndsAt: schedEnd},
			wantStart: schedStart, wantEnd: schedEnd, wantPending: true},
		{name: "end not later than now", in: MaintInput{Active: true, EndsAt: "2026-11-17T11:59:00Z"}, wantErrorFields: "ends_at"},
		{name: "end not later than start", in: MaintInput{Active: true, StartsAt: schedStart, EndsAt: schedStart}, wantErrorFields: "ends_at"},
		{name: "bad start", in: MaintInput{Active: true, StartsAt: "tomorrow"}, wantErrorFields: "starts_at"},
		{name: "bad end", in: MaintInput{Active: true, EndsAt: "13:00"}, wantErrorFields: "ends_at"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			start, end, pending, err := maintWindow(c.in, schedNow)
			if c.wantErrorFields != "" {
				if err == nil {
					t.Fatalf("want an error on %s, got start=%q end=%q", c.wantErrorFields, start, end)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if start != c.wantStart || end != c.wantEnd || pending != c.wantPending {
				t.Fatalf("got start=%q end=%q pending=%v; want %q %q %v", start, end, pending, c.wantStart, c.wantEnd, c.wantPending)
			}
		})
	}
}

func TestMaintDueTransitions(t *testing.T) {
	at := mustParse

	// A waiting window whose start has come turns on and keeps its bypass link.
	waiting := MaintSettings{StartsAt: schedStart, EndsAt: schedEnd, Token: "tok"}
	next, tr, due := maintDue(waiting, at(t, schedStart))
	if !due || !tr.Started || !next.Active || next.StartsAt != "" || next.EndsAt != schedEnd || next.Token != "tok" {
		t.Fatalf("start: due=%v tr=%+v next=%+v", due, tr, next)
	}

	// A window that is on and whose end has come turns off, cleared with its link.
	on := MaintSettings{Active: true, EndsAt: schedEnd, Token: "tok"}
	next, tr, due = maintDue(on, at(t, schedEnd))
	if !due || tr.Started || next.Active || next.EndsAt != "" || next.StartsAt != "" || next.Token != "" {
		t.Fatalf("end: due=%v tr=%+v next=%+v", due, tr, next)
	}

	// Nothing is due before the start, or for an open-ended window.
	if _, _, due := maintDue(waiting, at(t, schedStart).Add(-time.Minute)); due {
		t.Fatal("a window fired before its start")
	}
	if _, _, due := maintDue(MaintSettings{Active: true, Token: "tok"}, schedNow); due {
		t.Fatal("an open-ended window fired")
	}
}

func TestScheduledWindowLifecycle(t *testing.T) {
	r, _ := maintRig(t)
	st, err := r.m.SetMaint(ctx, "a.test", MaintInput{Active: true, StartsAt: schedStart, EndsAt: schedEnd})
	if err != nil {
		t.Fatal(err)
	}
	if st.Effective != "scheduled" || st.Active || len(st.Token) != 32 || !st.Attached {
		t.Fatalf("state while waiting: %+v", st)
	}
	waitingToken := st.Token

	// Before the start, the cron job changes nothing.
	trs, err := r.m.ApplyDueMaint(ctx, mustParse(t, schedStart).Add(-time.Minute))
	if err != nil || len(trs) != 0 {
		t.Fatalf("before start: trs=%v err=%v", trs, err)
	}

	// At the start the window turns on, with the same bypass link.
	trs, err = r.m.ApplyDueMaint(ctx, mustParse(t, schedStart))
	if err != nil || len(trs) != 1 || trs[0].Domain != "a.test" || !trs[0].Started {
		t.Fatalf("at start: trs=%v err=%v", trs, err)
	}
	st, _ = r.m.Maint(ctx, "a.test")
	if st.Effective != "on" || st.Token != waitingToken {
		t.Fatalf("state after start: %+v", st)
	}

	// At the end the window turns off by itself and the schedule is cleared.
	trs, err = r.m.ApplyDueMaint(ctx, mustParse(t, schedEnd))
	if err != nil || len(trs) != 1 || trs[0].Started {
		t.Fatalf("at end: trs=%v err=%v", trs, err)
	}
	st, _ = r.m.Maint(ctx, "a.test")
	if st.Effective != "off" || st.EndsAt != "" || st.Token != "" {
		t.Fatalf("state after end: %+v", st)
	}
}

func TestPastEndIsRefused(t *testing.T) {
	r, _ := maintRig(t)
	if _, err := r.m.SetMaint(ctx, "a.test", MaintInput{Active: true, EndsAt: "2026-11-17T11:00:00Z"}); err == nil {
		t.Fatal("an end in the past was accepted")
	}
}

func mustParse(t *testing.T, s string) time.Time {
	t.Helper()
	tm, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return tm
}
