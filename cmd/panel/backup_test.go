package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/portbyte-id/server-panel/internal/install"
)

type runnerFunc func(name string, args []string) error

func (f runnerFunc) Run(_ context.Context, name string, args ...string) error { return f(name, args) }

func TestRestoreArgs(t *testing.T) {
	o, err := restoreArgs([]string{"a.pbk", "--keyring", "k.age", "--keep-network"})
	if err != nil || o.Archive != "a.pbk" || o.Keyring != "k.age" || !o.KeepNetwork {
		t.Fatalf("%+v, %v", o, err)
	}
	for _, bad := range [][]string{{}, {"--keep-network"}, {"a.pbk", "b.pbk"}, {"a.pbk", "--keyring"}, {"--force", "a.pbk"}} {
		if _, err := restoreArgs(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestRestoreRefusesWhileThePanelRuns(t *testing.T) {
	asked := false
	host := restoreHost{
		run:        runnerFunc(func(string, []string) error { return nil }), // is-active succeeds
		passphrase: func() (string, bool) { asked = true; return "x", true },
	}
	err := restorePanel(context.Background(), &bytes.Buffer{}, install.Layout{Root: t.TempDir()}, []string{"a.pbk"}, host)
	if err == nil || !strings.Contains(err.Error(), "running") || asked {
		t.Fatalf("err = %v, asked = %v", err, asked)
	}
}

func TestRestoreNeedsAPassphrase(t *testing.T) {
	host := restoreHost{
		run:        runnerFunc(func(string, []string) error { return errors.New("inactive") }),
		passphrase: func() (string, bool) { return "", false },
	}
	err := restorePanel(context.Background(), &bytes.Buffer{}, install.Layout{Root: t.TempDir()}, []string{"a.pbk"}, host)
	if err == nil || !strings.Contains(err.Error(), "passphrase") {
		t.Fatalf("err = %v", err)
	}
}
