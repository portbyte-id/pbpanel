//go:build linux

package du

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/portbyte-id/server-panel/internal/docker"
	"github.com/portbyte-id/server-panel/internal/store"
)

// fakeDocker is the Engine's disk accounting and its prune calls, in memory.
type fakeDocker struct {
	df       docker.DiskUsage
	removed  []string
	pruned   bool
	reclaim  int64
	removeFn func(ref string) error
}

func (f *fakeDocker) SystemDF(context.Context) (docker.DiskUsage, error) { return f.df, nil }

func (f *fakeDocker) ImageRemove(_ context.Context, ref string) error {
	if f.removeFn != nil {
		if err := f.removeFn(ref); err != nil {
			return err
		}
	}
	f.removed = append(f.removed, ref)
	return nil
}

func (f *fakeDocker) BuildPrune(context.Context) (int64, error) {
	f.pruned = true
	return f.reclaim, nil
}

func openRepo(t *testing.T) *Repo {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return NewRepo(st)
}

func TestScanStoresTheTreeAndKeepsTwo(t *testing.T) {
	repo := openRepo(t)
	svc := NewService(Config{Repo: repo, Layout: Layout{Root: "/www"}})
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.bin"), mib)

	var lines []string
	id1, err := svc.Scan(context.Background(), root, func(s string) { lines = append(lines, s) })
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(lines) == 0 {
		t.Error("progress lines were not reported")
	}
	writeFile(t, filepath.Join(root, "b.bin"), 3*mib)
	id2, err := svc.Scan(context.Background(), root, nil)
	if err != nil {
		t.Fatalf("second Scan: %v", err)
	}
	if _, err := svc.Scan(context.Background(), root, nil); err != nil {
		t.Fatalf("third Scan: %v", err)
	}

	hist, err := svc.History(context.Background(), root, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 2 {
		t.Fatalf("history has %d scans, want 2 (the two newest kept)", len(hist))
	}
	if _, err := svc.Info(context.Background(), id1); err == nil {
		t.Error("the oldest scan was not removed")
	}
	if info, err := svc.Info(context.Background(), id2); err != nil || info.Status != StatusDone {
		t.Errorf("kept scan = %+v, %v", info, err)
	}
}

func TestScanRefusesABadRootAndASecondScan(t *testing.T) {
	svc := NewService(Config{Repo: openRepo(t), Layout: Layout{Root: "/www"}})
	if _, err := svc.Scan(context.Background(), "/proc", nil); !errors.Is(err, ErrBadRoot) {
		t.Fatalf("scan of /proc = %v, want ErrBadRoot", err)
	}
	svc.scanMu.Lock()
	defer svc.scanMu.Unlock()
	if _, err := svc.Scan(context.Background(), t.TempDir(), nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("scan while one runs = %v, want ErrBusy", err)
	}
}

func TestGrowthNeedsTwoScansAndShowsTheDifference(t *testing.T) {
	svc := NewService(Config{Repo: openRepo(t), Layout: Layout{Root: "/www"}})
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "logs", "a.log"), mib)
	if _, err := svc.Scan(context.Background(), root, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.GrowthOf(context.Background(), root, 10); !errors.Is(err, ErrNotEnough) {
		t.Fatalf("growth with one scan = %v, want ErrNotEnough", err)
	}
	writeFile(t, filepath.Join(root, "logs", "b.log"), 5*mib)
	if _, err := svc.Scan(context.Background(), root, nil); err != nil {
		t.Fatal(err)
	}
	grown, _, err := svc.GrowthOf(context.Background(), root, 10)
	if err != nil {
		t.Fatal(err)
	}
	// On a large mount the 0.1% prune threshold drops the small logs folder,
	// so the root itself is what grew, by the 5 MiB written.
	if len(grown) == 0 || grown[0].Path != root || grown[0].Delta < 5*mib {
		t.Fatalf("growth = %+v, want the root first with +5 MiB", grown)
	}
	_ = strings.HasSuffix
}

func TestOwnersAddTheDockerEngineTotal(t *testing.T) {
	repo := openRepo(t)
	fd := &fakeDocker{df: docker.DiskUsage{
		Images:  []docker.ImageUsage{{ID: "sha256:a", Size: 10 * mib, Containers: 1}},
		Volumes: []docker.VolumeUsage{{Name: "v", Size: 2 * mib}},
	}}
	svc := NewService(Config{Repo: repo, Layout: Layout{Root: "/www"}, Docker: fd})
	id, err := svc.Scan(context.Background(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	owners, _, err := svc.OwnersOf(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if owners["docker"].Bytes != 12*mib {
		t.Fatalf("docker owner = %d, want 12 MiB from the Engine", owners["docker"].Bytes)
	}
}

func TestRotatedLogsPreviewMatchesWhatRunRemoves(t *testing.T) {
	logs := t.TempDir()
	old := time.Now().Add(-30 * 24 * time.Hour)
	mk := func(name string, n int, mod time.Time) {
		p := filepath.Join(logs, name)
		writeFile(t, p, n)
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	mk("site.log", mib, old)          // live log: never offered
	mk("site.log.1", 2*mib, old)      // rotated and old: offered
	mk("site.log.2.gz", mib, old)     // rotated and old: offered
	mk("site.log.3", mib, time.Now()) // rotated but recent: kept

	act := NewRotatedLogs(logs, 7*24*time.Hour)
	p, err := act.Preview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p.Count != 2 || !p.Exact {
		t.Fatalf("preview = %+v, want 2 exact files", p)
	}
	freed, err := act.Run(context.Background(), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if freed != p.Bytes {
		t.Fatalf("run freed %d, preview said %d", freed, p.Bytes)
	}
	if _, err := os.Stat(filepath.Join(logs, "site.log")); err != nil {
		t.Fatal("the live log was removed")
	}
	if _, err := os.Stat(filepath.Join(logs, "site.log.3")); err != nil {
		t.Fatal("a recent rotated log was removed")
	}
}

func TestOldBuildsKeepCurrentAndRollback(t *testing.T) {
	base := t.TempDir()
	versions := filepath.Join(base, "versions")
	now := time.Now()
	for i, id := range []string{"b-old", "b-mid", "b-cur", "b-new"} {
		dir := filepath.Join(versions, id)
		writeFile(t, filepath.Join(dir, "sbin", "nginx"), mib)
		mod := now.Add(time.Duration(-10+i) * time.Hour)
		if err := os.Chtimes(dir, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	current := filepath.Join(base, "current")
	if err := os.Symlink(filepath.Join(versions, "b-cur"), current); err != nil {
		t.Fatal(err)
	}
	act := &oldBuilds{fam: buildFamily{id: "nginx-builds", versionsDir: versions, currentLink: current}}
	p, err := act.Preview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// b-cur is current; b-new is the newest other build (rollback); b-old and
	// b-mid are offered.
	if p.Count != 2 {
		t.Fatalf("offered %d builds, want 2: %+v", p.Count, p.Items)
	}
	for _, it := range p.Items {
		if strings.HasSuffix(it, "b-cur") || strings.HasSuffix(it, "b-new") {
			t.Fatalf("the current or rollback build was offered: %s", it)
		}
	}
	if _, err := act.Run(context.Background(), func(string) {}); err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{"b-cur", "b-new"} {
		if _, err := os.Stat(filepath.Join(versions, keep)); err != nil {
			t.Fatalf("%s was removed: %v", keep, err)
		}
	}
	if _, err := os.Stat(filepath.Join(versions, "b-old")); !os.IsNotExist(err) {
		t.Fatal("an old build was not removed")
	}
}

func TestDockerImagesSkipUsedAndPanelImages(t *testing.T) {
	fd := &fakeDocker{df: docker.DiskUsage{Images: []docker.ImageUsage{
		{ID: "sha256:used", Tags: []string{"nginx:1"}, Size: 100, Containers: 1},
		{ID: "sha256:panel", Tags: []string{"panel/php:8.4-x"}, Size: 100, Containers: 0},
		{ID: "sha256:idle", Tags: []string{"alpine:3"}, Size: 50, SharedSize: 10, Containers: 0},
	}}}
	act := &dockerImages{dc: fd}
	p, err := act.Preview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p.Count != 1 || p.Bytes != 40 {
		t.Fatalf("preview = %+v, want only the idle non-panel image, 40 unique bytes", p)
	}
	freed, err := act.Run(context.Background(), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if freed != 40 || len(fd.removed) != 1 || fd.removed[0] != "sha256:idle" {
		t.Fatalf("run freed %d and removed %v", freed, fd.removed)
	}
}

func TestDockerRemovalErrorIsReportedAndOthersStillRun(t *testing.T) {
	fd := &fakeDocker{
		df: docker.DiskUsage{Images: []docker.ImageUsage{
			{ID: "sha256:one", Size: 1, Containers: 0},
			{ID: "sha256:two", Size: 2, Containers: 0},
		}},
		removeFn: func(ref string) error {
			if ref == "sha256:one" {
				return errors.New("image is busy")
			}
			return nil
		},
	}
	freed, err := (&dockerImages{dc: fd}).Run(context.Background(), func(string) {})
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("error = %v, want the busy image reported", err)
	}
	if freed != 2 {
		t.Fatalf("freed = %d, want 2 from the image that went", freed)
	}
}

func TestUnknownCleanupIsRefused(t *testing.T) {
	svc := NewService(Config{Repo: openRepo(t), Layout: Layout{Root: t.TempDir()}})
	if _, err := svc.PreviewOf(context.Background(), "no-such-action"); !errors.Is(err, ErrUnknownAction) {
		t.Fatalf("PreviewOf unknown = %v", err)
	}
	if _, err := svc.RunCleanup(context.Background(), "no-such-action", nil); !errors.Is(err, ErrUnknownAction) {
		t.Fatalf("RunCleanup unknown = %v", err)
	}
}
