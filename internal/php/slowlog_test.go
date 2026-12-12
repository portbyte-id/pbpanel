package php

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Behaviour: the FPM slow-log parser, its bounded tail reader, and the saturation
// warning watcher, in slowlog.go and saturation.go. Existing tests cover the
// rendered pool template (php_test.go golden files), not these readers.

const sampleSlowlog = `[12-Dec-2026 10:00:02]  [pool a_test] pid 4242
script_filename = /www/services/sites/a.test/slow.php
[0x00007f8e2a4b8e08] sleep() /www/services/sites/a.test/slow.php:3
[0x00007f8e2a4b8d20] main() /www/services/sites/a.test/slow.php:0

[12-Dec-2026 10:05:11]  [pool a_test] pid 4250
script_filename = /www/services/sites/a.test/slow.php
[0x00007f8e2a4b8e08] sleep() /www/services/sites/a.test/slow.php:3

garbage line that is not a header
`

func TestParseSlowlogEntries(t *testing.T) {
	got := ParseSlowlog(strings.NewReader(sampleSlowlog))
	if len(got) != 2 {
		t.Fatalf("entries = %d, want 2", len(got))
	}
	e := got[0]
	if e.Pool != "a_test" || e.PID != 4242 || e.At != "12-Dec-2026 10:00:02" {
		t.Fatalf("header = %+v", e)
	}
	if e.Script != "/www/services/sites/a.test/slow.php" || len(e.Frames) != 2 || !strings.Contains(e.Frames[0], "sleep()") {
		t.Fatalf("body = %+v", e)
	}
	if len(got[1].Frames) != 1 {
		t.Fatalf("second entry frames = %v", got[1].Frames)
	}
}

func TestParseSlowlogSkipsHalfWrittenBlock(t *testing.T) {
	got := ParseSlowlog(strings.NewReader("[12-Dec-2026 10:00:02]  [pool a_test] pid 1\n"))
	if len(got) != 0 {
		t.Fatalf("a header with no script is not an entry: %+v", got)
	}
}

func TestReadSlowlogTailAndMissing(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "php-slow-a_test.log")
	if err := os.WriteFile(file, []byte(sampleSlowlog), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadSlowlog(file, 1, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].PID != 4250 {
		t.Fatalf("newest one entry = %+v", got)
	}
	// A tail that starts in the middle of a block must not invent an entry.
	got, err = ReadSlowlog(file, 10, 60)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range got {
		if e.Script == "" {
			t.Fatalf("partial block became an entry: %+v", e)
		}
	}
	missing, err := ReadSlowlog(filepath.Join(dir, "none.log"), 10, 1<<20)
	if err != nil || len(missing) != 0 {
		t.Fatalf("missing file = %v, %v; want no entries and no error", missing, err)
	}
}

func TestParseSaturationLines(t *testing.T) {
	w, ok := ParseSaturation("[12-Dec-2026 10:00:02] WARNING: [pool a_test] server reached pm.max_children setting (5), consider raising it")
	if !ok || !w.MaxChildren || w.Busy || w.Pool != "a_test" {
		t.Fatalf("max children line = %+v, %v", w, ok)
	}
	w, ok = ParseSaturation("[12-Dec-2026 10:00:09] WARNING: [pool a_test] seems busy (you may need to increase pm.start_servers), spawning 8 children")
	if !ok || !w.Busy || w.MaxChildren {
		t.Fatalf("busy line = %+v, %v", w, ok)
	}
	if _, ok := ParseSaturation("[12-Dec-2026 10:00:09] NOTICE: fpm is running"); ok {
		t.Fatal("a notice is not a saturation warning")
	}
}

func TestSaturationWatcherFollowsAndSurvivesRotation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "php-8.3-fpm.log")
	line := "[12-Dec-2026 10:00:02] WARNING: [pool a_test] server reached pm.max_children setting (5), consider raising it\n"
	if err := os.WriteFile(file, []byte("[12-Dec-2026 09:00:00] NOTICE: old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := NewSaturationWatcher(file)
	if got, _ := w.Poll(); len(got) != 0 {
		t.Fatalf("history from before the watcher started was counted: %v", got)
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(line + "[12-Dec-2026 10:00:03] WARNING: [pool a_test] incomplete")
	_ = f.Close()
	got, err := w.Poll()
	if err != nil || len(got) != 1 || !got[0].MaxChildren {
		t.Fatalf("first poll = %+v, %v; want one max-children warning", got, err)
	}
	// The unterminated line is not a warning until it is complete.
	f, _ = os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(" line\n")
	_ = f.Close()
	if got, _ := w.Poll(); len(got) != 0 {
		t.Fatalf("an incomplete line is not a warning: %+v", got)
	}
	// Rotation: the file is replaced by a shorter one; reading starts again.
	if err := os.WriteFile(file, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.Poll(); len(got) != 1 {
		t.Fatalf("after rotation got %d warnings, want 1", len(got))
	}
}
