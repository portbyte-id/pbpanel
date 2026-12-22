package security

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/portbyte-id/server-panel/internal/notify"
	"github.com/portbyte-id/server-panel/internal/store"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

type fakeScanner struct {
	fam Family
	res Result
	err error
}

func (f *fakeScanner) Family() Family                       { return f.fam }
func (f *fakeScanner) Scan(context.Context) (Result, error) { return f.res, f.err }

type emitted struct{ events []notify.Event }

func (e *emitted) Emit(_ context.Context, ev notify.Event) { e.events = append(e.events, ev) }

func TestEngineReconcileAcceptAndScore(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	sc := &fakeScanner{fam: FamilySSH, res: Result{Findings: []Finding{
		{Check: "ssh.root_login", Target: "permitrootlogin", Severity: High, Title: "root"},
		{Check: "ssh.default_port", Target: "port", Severity: Info, Title: "port"},
	}}}
	note := &emitted{}
	e := NewEngine(EngineOptions{Store: testStore(t), Scanners: []Scanner{sc}, Notify: note, Now: func() time.Time { return now }})

	if ov, err := e.Overview(ctx); err != nil || ov.Score != nil || ov.LastRun != nil {
		t.Fatalf("before a scan: %+v, %v", ov, err)
	}
	run := func() {
		t.Helper()
		if err := e.Run(ctx, "manual", []Family{FamilySSH}, nil); err != nil {
			t.Fatal(err)
		}
	}
	score := func(want int) Overview {
		t.Helper()
		ov, err := e.Overview(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if ov.Score == nil || *ov.Score != want {
			t.Fatalf("score = %v, want %d", ov.Score, want)
		}
		return ov
	}
	run()
	ov := score(90)
	if len(ov.Findings) != 2 || ov.Findings[0].Check != "ssh.root_login" || ov.Findings[0].Fix != FixSSH {
		t.Fatalf("findings = %+v", ov.Findings)
	}
	// Info findings are not sent.
	if len(note.events) != 1 || note.events[0].Kind != notify.KindSecurityFinding || note.events[0].Resolved {
		t.Fatalf("events = %+v", note.events)
	}
	run()
	if len(note.events) != 1 {
		t.Fatalf("an unchanged scan sent %+v", note.events[1:])
	}

	id := ov.Findings[0].ID
	if err := e.Accept(ctx, id, " ", nil, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty reason: %v", err)
	}
	past := now.Add(-time.Hour)
	if err := e.Accept(ctx, id, "vpn only", &past, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("past expiry: %v", err)
	}
	until := now.Add(time.Minute)
	if err := e.Accept(ctx, id, "vpn only", &until, false); err != nil {
		t.Fatal(err)
	}
	score(100)
	now = now.Add(2 * time.Minute)
	score(90)
	if err := e.Accept(ctx, id, "vpn only", nil, true); err != nil {
		t.Fatal(err)
	}
	score(100)
	if err := e.Unaccept(ctx, id); err != nil {
		t.Fatal(err)
	}
	score(90)

	// A family that fails keeps what it found before.
	sc.err = errors.New("boom")
	if err := e.Run(ctx, "manual", []Family{FamilySSH}, nil); err == nil {
		t.Fatal("a failed family reported no error")
	}
	ov = score(90)
	if ov.Families[1].Error != "boom" {
		t.Fatalf("family = %+v", ov.Families[1])
	}

	sc.err, sc.res = nil, Result{}
	run()
	score(100)
	if last := note.events[len(note.events)-1]; !last.Resolved {
		t.Fatalf("no resolved event: %+v", last)
	}
	sc.res = Result{Findings: []Finding{{Check: "ssh.root_login", Target: "permitrootlogin", Severity: High, Title: "root"}}}
	run()
	history, err := e.History(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, ev := range history {
		kinds[ev.Kind]++
	}
	for _, k := range []string{"opened", "resolved", "reopened", "accepted", "unaccepted"} {
		if kinds[k] == 0 {
			t.Errorf("history has no %q: %v", k, kinds)
		}
	}
	if runs, err := e.Runs(ctx); err != nil || len(runs) != 5 || runs[0].Trigger != "manual" {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
}

func TestEngineKeepAndUnknownFamily(t *testing.T) {
	ctx := context.Background()
	sc := &fakeScanner{fam: FamilySSH, res: Result{Findings: []Finding{{Check: "ssh.root_login", Target: "x", Severity: High, Title: "t"}}}}
	e := NewEngine(EngineOptions{Store: testStore(t), Scanners: []Scanner{sc}})
	if err := e.Run(ctx, "manual", []Family{"nope"}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown family: %v", err)
	}
	if err := e.Run(ctx, "manual", []Family{FamilySSH}, nil); err != nil {
		t.Fatal(err)
	}
	sc.res = Result{Keep: func(Finding) bool { return true }}
	if err := e.Run(ctx, "manual", []Family{FamilySSH}, nil); err != nil {
		t.Fatal(err)
	}
	if open, err := e.Findings(ctx, "open", ""); err != nil || len(open) != 1 {
		t.Fatalf("kept = %+v, %v", open, err)
	}
}
