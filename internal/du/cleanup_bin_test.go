package du

import (
	"context"
	"errors"
	"testing"
)

// fakeTrash stands in for the file manager's bin.
type fakeTrash struct {
	cands  []TrashEntry
	err    error
	purged int
}

func (f *fakeTrash) PurgeCandidates(context.Context) ([]TrashEntry, error) { return f.cands, f.err }

func (f *fakeTrash) Purge(context.Context) (int, error) {
	f.purged = len(f.cands)
	return f.purged, nil
}

// fakeUploads stands in for the chunked-upload store.
type fakeUploads struct {
	stale []StaleUpload
	swept int
}

func (f *fakeUploads) StaleUploads(context.Context) ([]StaleUpload, error) { return f.stale, nil }

func (f *fakeUploads) SweepUploads(context.Context) (int, error) {
	f.swept = len(f.stale)
	return f.swept, nil
}

func hasAction(acts []Action, id string) bool {
	for _, a := range acts {
		if a.ID() == id {
			return true
		}
	}
	return false
}

func TestTrashPurgePreviewMatchesRun(t *testing.T) {
	ft := &fakeTrash{cands: []TrashEntry{{Name: "/www/a.txt", Bytes: 10}, {Name: "/www/b", Bytes: 30}}}
	a := &trashPurge{tc: ft}
	p, err := a.Preview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p.Count != 2 || p.Bytes != 40 || len(p.Items) != 2 || p.Confirm != "" {
		t.Fatalf("preview = %+v", p)
	}
	freed, err := a.Run(context.Background(), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if freed != 40 || ft.purged != 2 {
		t.Fatalf("run freed %d, purged %d; want 40 and 2", freed, ft.purged)
	}
}

func TestTrashPurgePreviewReturnsError(t *testing.T) {
	a := &trashPurge{tc: &fakeTrash{err: errors.New("database is locked")}}
	if _, err := a.Preview(context.Background()); err == nil {
		t.Fatal("preview hid the candidate error")
	}
	if _, err := a.Run(context.Background(), func(string) {}); err == nil {
		t.Fatal("run hid the candidate error")
	}
}

func TestStaleUploadsLargeSetNeedsTypedConfirm(t *testing.T) {
	fu := &fakeUploads{stale: []StaleUpload{{Name: "big.iso", Bytes: ConfirmBytes + 1}}}
	p, err := (&staleUploads{uc: fu}).Preview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p.Confirm != "stale-uploads" {
		t.Fatalf("confirm = %q, want the action ID", p.Confirm)
	}
}

func TestStaleUploadsRunSweeps(t *testing.T) {
	fu := &fakeUploads{stale: []StaleUpload{{Name: "a", Bytes: 5}, {Name: "b", Bytes: 7}}}
	freed, err := (&staleUploads{uc: fu}).Run(context.Background(), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if freed != 12 || fu.swept != 2 {
		t.Fatalf("run freed %d, swept %d; want 12 and 2", freed, fu.swept)
	}
}

func TestTuningFallsBackToConfigKeep(t *testing.T) {
	ctx := context.Background()
	if got := NewService(Config{Keep: 3}).tuning(ctx); got.KeepScans != 3 || got.MaxDepth != 0 {
		t.Fatalf("no tuning hook: %+v", got)
	}
	s := NewService(Config{Keep: 3, Tuning: func(context.Context) Tuning { return Tuning{KeepScans: 5, MaxDepth: 20} }})
	if got := s.tuning(ctx); got.KeepScans != 5 || got.MaxDepth != 20 {
		t.Fatalf("tuning hook ignored: %+v", got)
	}
	s = NewService(Config{Keep: 3, Tuning: func(context.Context) Tuning { return Tuning{} }})
	if got := s.tuning(ctx); got.KeepScans != 3 {
		t.Fatalf("zero keep from the hook must fall back to Keep, got %+v", got)
	}
}

func TestBinCleanupsOnlyOfferedWhenWired(t *testing.T) {
	ctx := context.Background()
	bare := NewService(Config{}).Actions(ctx)
	if hasAction(bare, "trash-purge") || hasAction(bare, "stale-uploads") {
		t.Fatal("bin cleanups offered without a file manager")
	}
	wired := NewService(Config{Trash: &fakeTrash{}, Uploads: &fakeUploads{}}).Actions(ctx)
	if !hasAction(wired, "trash-purge") || !hasAction(wired, "stale-uploads") {
		t.Fatal("bin cleanups missing when the file manager is wired")
	}
}
