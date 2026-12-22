package sshauth

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

type scriptRunner struct {
	out   []string
	err   []error
	calls [][]string
}

func (r *scriptRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	i := len(r.calls)
	r.calls = append(r.calls, args)
	return []byte(r.out[i]), r.err[i]
}

func TestFollowerResumesFromItsCursor(t *testing.T) {
	line := `{"__CURSOR":"c1","__REALTIME_TIMESTAMP":"1767225600000000","SYSLOG_IDENTIFIER":"sshd-session","MESSAGE":"Failed password for root from 203.0.113.9 port 4000 ssh2"}` + "\n"
	other := `{"__CURSOR":"c2","__REALTIME_TIMESTAMP":"1767225601000000","SYSLOG_IDENTIFIER":"sshd","MESSAGE":"something else"}` + "\n"
	r := &scriptRunner{out: []string{line + other, "", "", ""}, err: []error{nil, nil, errors.New("Failed to seek to cursor"), nil}}
	f := &Follower{Journal: Journalctl{Run: r}, Now: func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }}
	ctx := context.Background()

	got, err := f.Poll(ctx, 10*time.Minute)
	if err != nil || len(got) != 1 || got[0].IP != "203.0.113.9" {
		t.Fatalf("first poll = %+v %v", got, err)
	}
	if !slices.Contains(r.calls[0], "2025-12-31 23:50:00 UTC") || slices.Contains(r.calls[0], "--after-cursor") {
		t.Fatalf("first args = %v", r.calls[0])
	}
	if _, err := f.Poll(ctx, 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	// The cursor moves past records that are not attempts, and excludes --since.
	if a := strings.Join(r.calls[1], " "); !strings.Contains(a, "--after-cursor c2") || strings.Contains(a, "--since") {
		t.Fatalf("second args = %v", r.calls[1])
	}
	if _, err := f.Poll(ctx, 10*time.Minute); err == nil {
		t.Fatal("want the seek error")
	}
	if _, err := f.Poll(ctx, 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.calls[3], "--since") {
		t.Fatalf("a lost cursor must fall back to --since: %v", r.calls[3])
	}
}

func TestAcceptedWithNoMatchIsEmpty(t *testing.T) {
	r := &scriptRunner{out: []string{""}, err: []error{errors.New("exit status 1")}}
	got, err := Journalctl{Run: r}.Accepted(context.Background(), nil, time.Hour)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v %v", got, err)
	}
}
