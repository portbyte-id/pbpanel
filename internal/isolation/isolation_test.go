package isolation

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeAccounts struct {
	taken map[int]bool
}

func (f fakeAccounts) IDFree(_ context.Context, id int) (bool, error)         { return !f.taken[id], nil }
func (fakeAccounts) EnsureSystemUser(context.Context, string, int, int) error { return nil }
func (fakeAccounts) AddToGroup(context.Context, string, string) error         { return nil }
func (fakeAccounts) RemoveFromGroup(context.Context, string, string) error    { return nil }
func (fakeAccounts) IsMember(context.Context, string, string) (bool, error)   { return false, nil }
func (fakeAccounts) RemoveSiteUser(context.Context, string) error             { return nil }

func TestUserNameCarriesThePrefixAndStaysWithinTheHostLimit(t *testing.T) {
	if got := UserName("example_com"); got != "s_example_com" {
		t.Fatalf("UserName = %q", got)
	}
	got := UserName(strings.Repeat("a", 48))
	if len(got) != 32 || !strings.HasPrefix(got, "s_") {
		t.Fatalf("UserName(long) = %q (len %d), want a 32-byte name with the prefix", got, len(got))
	}
	if err := ValidUserName(got); err != nil {
		t.Fatalf("a truncated name must still validate: %v", err)
	}
}

func TestValidUserNameRefusesWhatUseraddWouldRefuse(t *testing.T) {
	for _, bad := range []string{"", "s_", "www", "s_A", "s_a.b", "s_a:b", "s_a/b", strings.Repeat("s", 40)} {
		if err := ValidUserName(bad); err == nil {
			t.Errorf("ValidUserName(%q) accepted a name the host would refuse", bad)
		}
	}
	if err := ValidUserName("s_example_com"); err != nil {
		t.Fatalf("a normal name was refused: %v", err)
	}
}

func TestAllocateSkipsUsedAndTakenNumbers(t *testing.T) {
	acc := fakeAccounts{taken: map[int]bool{20000: true}}
	got, err := Allocate(context.Background(), acc, map[int]bool{20001: true})
	if err != nil {
		t.Fatal(err)
	}
	if got != 20002 {
		t.Fatalf("Allocate = %d, want 20002 (20000 is taken on the host, 20001 by the store)", got)
	}
}

func TestAllocateReportsAFullRange(t *testing.T) {
	used := map[int]bool{}
	for id := IDMin; id <= IDMax; id++ {
		used[id] = true
	}
	if _, err := Allocate(context.Background(), fakeAccounts{}, used); !errors.Is(err, ErrNoFreeID) {
		t.Fatalf("Allocate with every number used: err = %v, want ErrNoFreeID", err)
	}
}

func TestJournalRoundTripsAndToleratesATornLastLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "a.test.journal")
	j, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Path: "/www/a", UID: 0, GID: 0, Mode: 0o040755},
		{Path: "/www/a/index.php", UID: 1500, GID: 1500, Mode: 0o100644},
	}
	for _, e := range want {
		if err := j.Record(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	// A crash in the middle of a write leaves a partial last line: the complete
	// entries before it are still a valid restore.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"p":"/www/torn`); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	got, err := ReadJournal(path)
	if err != nil {
		t.Fatalf("ReadJournal: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("ReadJournal = %d entries, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestReadJournalOfAMissingFileIsEmpty(t *testing.T) {
	got, err := ReadJournal(filepath.Join(t.TempDir(), "none.journal"))
	if err != nil || len(got) != 0 {
		t.Fatalf("ReadJournal(missing) = %v, %v; want no entries and no error", got, err)
	}
}

// recordingOwners records every change a restore makes, in order.
type recordingOwners struct {
	calls []string
	miss  map[string]bool
}

func (r *recordingOwners) Lchown(path string, uid, gid int) error {
	r.calls = append(r.calls, "chown "+path)
	if r.miss[path] {
		return fs.ErrNotExist
	}
	return nil
}

func (r *recordingOwners) Chmod(path string, mode uint32) error {
	r.calls = append(r.calls, "chmod "+path)
	return nil
}

func TestRestoreReplaysNewestFirstAndSkipsSymlinkModesAndGoneInodes(t *testing.T) {
	entries := []Entry{
		{Path: "/www/dir", UID: 0, GID: 0, Mode: 0o040755},
		{Path: "/www/dir/file", UID: 0, GID: 0, Mode: 0o100644},
		{Path: "/www/dir/link", UID: 0, GID: 0, Mode: 0o120777},
		{Path: "/www/gone", UID: 0, GID: 0, Mode: 0o100600},
	}
	r := &recordingOwners{miss: map[string]bool{"/www/gone": true}}
	if err := Restore(context.Background(), entries, r); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	want := []string{
		"chown /www/gone",
		"chown /www/dir/link",
		"chown /www/dir/file", "chmod /www/dir/file",
		"chown /www/dir", "chmod /www/dir",
	}
	if strings.Join(r.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("restore order:\n got %v\nwant %v", r.calls, want)
	}
}

// failingOwners fails every owner change and counts them.
type failingOwners struct{ chowns int }

func (f *failingOwners) Lchown(string, int, int) error {
	f.chowns++
	return errors.New("denied")
}

func (f *failingOwners) Chmod(string, uint32) error { return nil }

func TestRestoreCollectsFailuresAndKeepsGoing(t *testing.T) {
	entries := []Entry{{Path: "/a", Mode: 0o100644}, {Path: "/b", Mode: 0o100644}}
	bad := &failingOwners{}
	if err := Restore(context.Background(), entries, bad); err == nil {
		t.Fatal("Restore hid a failure")
	}
	if bad.chowns != 2 {
		t.Fatalf("Restore stopped at the first failure: %d owner changes, want 2", bad.chowns)
	}
}
