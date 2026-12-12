package httpapi

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/portbyte-id/server-panel/internal/du"
)

// fakeDisk answers from its fields, so a test controls what the explorer reports.
type fakeDisk struct {
	mounts   []du.Mount
	history  []du.ScanInfo
	previews []du.Preview
	growth   error
	node     *du.Node
	scanErr  error
	runCalls []string
}

func (f *fakeDisk) Mounts() ([]du.Mount, error) { return f.mounts, nil }
func (f *fakeDisk) Scan(context.Context, string, func(string)) (int64, error) {
	return 1, f.scanErr
}
func (f *fakeDisk) History(context.Context, string, int) ([]du.ScanInfo, error) {
	return f.history, nil
}
func (f *fakeDisk) Info(_ context.Context, id int64) (du.ScanInfo, error) {
	if id == 404 {
		return du.ScanInfo{}, du.ErrNotFound
	}
	return du.ScanInfo{ID: id, Root: "/"}, nil
}
func (f *fakeDisk) TreeOf(_ context.Context, id int64, _ string, _ int) (*du.Node, du.ScanInfo, error) {
	if id == 404 {
		return nil, du.ScanInfo{}, du.ErrNotFound
	}
	return f.node, du.ScanInfo{ID: id}, nil
}
func (f *fakeDisk) LargestOf(context.Context, int64) ([]du.FileEntry, du.ScanInfo, error) {
	return nil, du.ScanInfo{}, nil
}
func (f *fakeDisk) OwnersOf(context.Context, int64) (map[string]du.Usage, du.ScanInfo, error) {
	return map[string]du.Usage{"site:a.test": {Bytes: 10}, "docker": {Bytes: 30}}, du.ScanInfo{}, nil
}
func (f *fakeDisk) GrowthOf(context.Context, string, int) ([]du.Growth, du.ScanInfo, error) {
	return nil, du.ScanInfo{}, f.growth
}
func (f *fakeDisk) Previews(context.Context) []du.Preview { return f.previews }
func (f *fakeDisk) PreviewOf(_ context.Context, id string) (du.Preview, error) {
	for _, p := range f.previews {
		if p.ID == id {
			return p, nil
		}
	}
	return du.Preview{}, du.ErrUnknownAction
}
func (f *fakeDisk) RunCleanup(_ context.Context, id string, _ func(string)) (int64, error) {
	f.runCalls = append(f.runCalls, id)
	return 0, nil
}

// diskHarness is a panel whose disk explorer is fake.
func diskHarness(t *testing.T, fake DiskService) (*harness, session) {
	t.Helper()
	h := newHarness(t)
	h.deps.Disk = fake
	handler, err := New(h.deps)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h.handler = handler
	return h, h.login()
}

func TestDiskRoutesUnavailableWithoutService(t *testing.T) {
	h, s := diskHarness(t, nil)
	for _, p := range []string{"/api/disk/mounts", "/api/disk/scans", "/api/disk/cleanup"} {
		if rec := h.do(http.MethodGet, p, s.cookie, s.csrf, nil); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("GET %s = %d, want 503", p, rec.Code)
		}
	}
}

func TestDiskRoutesNeedLogin(t *testing.T) {
	h, _ := diskHarness(t, &fakeDisk{})
	if rec := h.do(http.MethodGet, "/api/disk/mounts", "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("got %d, want 401", rec.Code)
	}
}

func TestDiskMountsCarryTheLastFinishedScan(t *testing.T) {
	fake := &fakeDisk{
		mounts:  []du.Mount{{Path: "/", Total: 100, Used: 60}},
		history: []du.ScanInfo{{ID: 7, Mount: "/", Status: du.StatusDone}},
	}
	h, s := diskHarness(t, fake)
	rec := h.do(http.MethodGet, "/api/disk/mounts", s.cookie, s.csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mounts: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Mounts []struct {
			Path     string `json:"path"`
			LastScan *struct {
				ID int64 `json:"id"`
			} `json:"last_scan"`
		} `json:"mounts"`
	}
	h.decode(rec, &body)
	if len(body.Mounts) != 1 || body.Mounts[0].LastScan == nil || body.Mounts[0].LastScan.ID != 7 {
		t.Fatalf("mounts = %+v", body.Mounts)
	}
}

func TestDiskScanRefusesBadRoots(t *testing.T) {
	h, s := diskHarness(t, &fakeDisk{})
	for _, root := range []string{"relative", "/proc", "/run/x"} {
		rec := h.do(http.MethodPost, "/api/disk/scans", s.cookie, s.csrf, map[string]string{"root": root})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("scan of %q = %d, want 422", root, rec.Code)
		}
	}
}

func TestDiskScanStartsAJob(t *testing.T) {
	h, s := diskHarness(t, &fakeDisk{})
	rec := h.do(http.MethodPost, "/api/disk/scans", s.cookie, s.csrf, map[string]string{"root": "/www"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("scan: %d %s", rec.Code, rec.Body.String())
	}
}

func TestDiskTreeRejectsBadInputAndMissingScans(t *testing.T) {
	h, s := diskHarness(t, &fakeDisk{node: &du.Node{Path: "/"}})
	if rec := h.do(http.MethodGet, "/api/disk/scans/abc/tree", s.cookie, s.csrf, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad id = %d, want 400", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/api/disk/scans/1/tree?depth=99", s.cookie, s.csrf, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("depth 99 = %d, want 422", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/api/disk/scans/404/tree", s.cookie, s.csrf, nil); rec.Code != http.StatusNotFound {
		t.Errorf("missing scan = %d, want 404", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/api/disk/scans/2/tree?depth=1", s.cookie, s.csrf, nil); rec.Code != http.StatusOK {
		t.Errorf("tree = %d %s", rec.Code, rec.Body.String())
	}
}

func TestDiskOwnersSortedWithKind(t *testing.T) {
	h, s := diskHarness(t, &fakeDisk{})
	rec := h.do(http.MethodGet, "/api/disk/scans/2/owners", s.cookie, s.csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owners: %d", rec.Code)
	}
	var body struct {
		Owners []struct {
			Owner string `json:"owner"`
			Kind  string `json:"kind"`
			Bytes int64  `json:"bytes"`
		} `json:"owners"`
	}
	h.decode(rec, &body)
	if len(body.Owners) != 2 || body.Owners[0].Owner != "docker" || body.Owners[1].Kind != "site" {
		t.Fatalf("owners = %+v, want docker first, then the site with kind site", body.Owners)
	}
}

func TestDiskGrowthWithoutTwoScansIsAConflict(t *testing.T) {
	h, s := diskHarness(t, &fakeDisk{growth: du.ErrNotEnough})
	if rec := h.do(http.MethodGet, "/api/disk/growth?root=/www", s.cookie, s.csrf, nil); rec.Code != http.StatusConflict {
		t.Fatalf("growth = %d, want 409", rec.Code)
	}
}

func TestDiskCleanupRefusesAStalePreview(t *testing.T) {
	fake := &fakeDisk{previews: []du.Preview{{ID: "rotated-logs", Available: true, Exact: true, Count: 3, Bytes: 300}}}
	h, s := diskHarness(t, fake)

	// The operator saw 2 files; the explorer now finds 3. Nothing runs.
	stale := map[string]any{"expect_count": 2, "expect_bytes": 200}
	rec := h.do(http.MethodPost, "/api/disk/cleanup/rotated-logs", s.cookie, s.csrf, stale)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale preview = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if len(fake.runCalls) != 0 {
		t.Fatal("a cleanup ran against a preview the operator did not see")
	}
	fresh := map[string]any{"expect_count": 3, "expect_bytes": 300}
	if rec := h.do(http.MethodPost, "/api/disk/cleanup/rotated-logs", s.cookie, s.csrf, fresh); rec.Code != http.StatusAccepted {
		t.Fatalf("matching preview = %d %s, want 202", rec.Code, rec.Body.String())
	}
}

func TestDiskCleanupNeedsTheTypedIDOverTenGiB(t *testing.T) {
	big := int64(11 << 30)
	fake := &fakeDisk{previews: []du.Preview{{ID: "php-builds-8.4", Available: true, Exact: true, Count: 9, Bytes: big, Confirm: "php-builds-8.4"}}}
	h, s := diskHarness(t, fake)
	body := map[string]any{"expect_count": 9, "expect_bytes": big}
	if rec := h.do(http.MethodPost, "/api/disk/cleanup/php-builds-8.4", s.cookie, s.csrf, body); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("no typed id = %d, want 422", rec.Code)
	}
	body["confirm"] = "php-builds-8.4"
	if rec := h.do(http.MethodPost, "/api/disk/cleanup/php-builds-8.4", s.cookie, s.csrf, body); rec.Code != http.StatusAccepted {
		t.Fatalf("typed id = %d, want 202", rec.Code)
	}
}

func TestDiskCleanupUnknownAndUnavailable(t *testing.T) {
	fake := &fakeDisk{previews: []du.Preview{{ID: "docker-images", Available: false, Reason: "docker is not reachable"}}}
	h, s := diskHarness(t, fake)
	if rec := h.do(http.MethodPost, "/api/disk/cleanup/nope", s.cookie, s.csrf, map[string]any{}); rec.Code != http.StatusNotFound {
		t.Errorf("unknown cleanup = %d, want 404", rec.Code)
	}
	if rec := h.do(http.MethodPost, "/api/disk/cleanup/docker-images", s.cookie, s.csrf, map[string]any{}); rec.Code != http.StatusConflict {
		t.Errorf("unavailable cleanup = %d, want 409", rec.Code)
	}
}

func TestDiskScanFailureIsTheJobsNotTheRequests(t *testing.T) {
	// The scan runs in a job; its failure is the job's state, not the POST's.
	h, s := diskHarness(t, &fakeDisk{scanErr: errors.New("boom")})
	if rec := h.do(http.MethodPost, "/api/disk/scans", s.cookie, s.csrf, map[string]string{"root": "/www"}); rec.Code != http.StatusAccepted {
		t.Fatalf("scan = %d, want 202", rec.Code)
	}
}
