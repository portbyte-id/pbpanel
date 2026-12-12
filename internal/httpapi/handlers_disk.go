package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/portbyte-id/server-panel/internal/du"
	"github.com/portbyte-id/server-panel/internal/jobs"
)

// DiskService is the disk explorer: mounts, scans and their stored trees, growth,
// owners and cleanups. *du.Service implements it; tests substitute a fake.
type DiskService interface {
	Mounts() ([]du.Mount, error)
	Scan(ctx context.Context, root string, out func(string)) (int64, error)
	History(ctx context.Context, root string, limit int) ([]du.ScanInfo, error)
	Info(ctx context.Context, id int64) (du.ScanInfo, error)
	TreeOf(ctx context.Context, id int64, path string, depth int) (*du.Node, du.ScanInfo, error)
	LargestOf(ctx context.Context, id int64) ([]du.FileEntry, du.ScanInfo, error)
	OwnersOf(ctx context.Context, id int64) (map[string]du.Usage, du.ScanInfo, error)
	GrowthOf(ctx context.Context, root string, limit int) ([]du.Growth, du.ScanInfo, error)
	Previews(ctx context.Context) []du.Preview
	PreviewOf(ctx context.Context, id string) (du.Preview, error)
	RunCleanup(ctx context.Context, id string, out func(string)) (int64, error)
}

// Limits on the disk routes.
const (
	diskTreeDepthMax = 6
	diskTreeDepthDef = 1
	diskGrowthLimit  = 50
)

func (s *server) diskRoutes(mux *http.ServeMux) {
	h := func(fn func(DiskService, http.ResponseWriter, *http.Request)) http.Handler {
		return s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.deps.Disk == nil {
				writeError(w, http.StatusServiceUnavailable, errUnavailable,
					"the disk explorer is not available; see the daemon log")
				return
			}
			fn(s.deps.Disk, w, r)
		}))
	}
	mux.Handle("GET /api/disk/mounts", h(s.diskMounts))
	mux.Handle("GET /api/disk/scans", h(s.diskScans))
	mux.Handle("POST /api/disk/scans", h(s.diskStartScan))
	mux.Handle("GET /api/disk/scans/{id}/tree", h(s.diskTree))
	mux.Handle("GET /api/disk/scans/{id}/largest", h(s.diskLargest))
	mux.Handle("GET /api/disk/scans/{id}/owners", h(s.diskOwners))
	mux.Handle("GET /api/disk/growth", h(s.diskGrowth))
	mux.Handle("GET /api/disk/cleanup", h(s.diskCleanups))
	mux.Handle("POST /api/disk/cleanup/{action}", h(s.diskRunCleanup))
}

// diskMountRow is a mount with the newest finished scan of it, if any.
type diskMountRow struct {
	du.Mount
	LastScan *du.ScanInfo `json:"last_scan,omitempty"`
}

func (s *server) diskMounts(d DiskService, w http.ResponseWriter, r *http.Request) {
	mounts, err := d.Mounts()
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	hist, err := d.History(r.Context(), "", 500)
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	rows := make([]diskMountRow, 0, len(mounts))
	for _, m := range mounts {
		row := diskMountRow{Mount: m}
		for i := range hist {
			if hist[i].Mount == m.Path && hist[i].Status == du.StatusDone {
				row.LastScan = &hist[i]
				break
			}
		}
		rows = append(rows, row)
	}
	writeJSON(w, http.StatusOK, struct {
		Mounts []diskMountRow `json:"mounts"`
	}{rows})
}

func (s *server) diskScans(d DiskService, w http.ResponseWriter, r *http.Request) {
	root := r.URL.Query().Get("root")
	if root != "" {
		clean, err := du.ValidRoot(root)
		if err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, errorEnvelope{Error: errInvalidInput, Detail: err.Error(), Field: "root"})
			return
		}
		root = clean
	}
	scans, err := d.History(r.Context(), root, 100)
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Scans []du.ScanInfo `json:"scans"`
	}{scans})
}

func (s *server) diskStartScan(d DiskService, w http.ResponseWriter, r *http.Request) {
	var req struct {
		Root string `json:"root"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	root, err := du.ValidRoot(req.Root)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, errorEnvelope{Error: errInvalidInput, Detail: err.Error(), Field: "root"})
		return
	}
	job, err := s.deps.Jobs.Start(context.WithoutCancel(r.Context()), "disk.scan",
		func(ctx context.Context, out *jobs.Writer) error {
			_, err := d.Scan(ctx, root, func(line string) { _ = out.Line(line) })
			return err
		})
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		Job jobs.Job `json:"job"`
	}{job})
}

// scanIDOf reads the {id} path value, answering 400 itself when it is not one.
func scanIDOf(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, errBadRequest, "the scan id must be a positive number")
		return 0, false
	}
	return id, true
}

// diskScanFail answers a failed read of a stored scan.
func (s *server) diskScanFail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, du.ErrNotFound) {
		writeError(w, http.StatusNotFound, errNotFound, "that scan does not exist or has no stored tree")
		return
	}
	s.writeInternal(w, r, err)
}

func (s *server) diskTree(d DiskService, w http.ResponseWriter, r *http.Request) {
	id, ok := scanIDOf(w, r)
	if !ok {
		return
	}
	depth := diskTreeDepthDef
	if v := r.URL.Query().Get("depth"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > diskTreeDepthMax {
			writeJSON(w, http.StatusUnprocessableEntity, errorEnvelope{Error: errInvalidInput,
				Detail: "depth must be between 0 and 6", Field: "depth"})
			return
		}
		depth = n
	}
	node, info, err := d.TreeOf(r.Context(), id, r.URL.Query().Get("path"), depth)
	if err != nil {
		s.diskScanFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Scan du.ScanInfo `json:"scan"`
		Node *du.Node    `json:"node"`
	}{info, node})
}

func (s *server) diskLargest(d DiskService, w http.ResponseWriter, r *http.Request) {
	id, ok := scanIDOf(w, r)
	if !ok {
		return
	}
	files, info, err := d.LargestOf(r.Context(), id)
	if err != nil {
		s.diskScanFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Scan  du.ScanInfo    `json:"scan"`
		Files []du.FileEntry `json:"files"`
	}{info, files})
}

// diskOwnerRow is one owner's totals. Kind is the part of the owner before the
// colon, so "site:example.com" groups under "site".
type diskOwnerRow struct {
	Owner string `json:"owner"`
	Kind  string `json:"kind"`
	du.Usage
}

func (s *server) diskOwners(d DiskService, w http.ResponseWriter, r *http.Request) {
	id, ok := scanIDOf(w, r)
	if !ok {
		return
	}
	owners, info, err := d.OwnersOf(r.Context(), id)
	if err != nil {
		s.diskScanFail(w, r, err)
		return
	}
	rows := make([]diskOwnerRow, 0, len(owners))
	for name, u := range owners {
		kind, _, _ := strings.Cut(name, ":")
		rows = append(rows, diskOwnerRow{Owner: name, Kind: kind, Usage: u})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Bytes > rows[j].Bytes })
	writeJSON(w, http.StatusOK, struct {
		Scan   du.ScanInfo    `json:"scan"`
		Owners []diskOwnerRow `json:"owners"`
	}{info, rows})
}

func (s *server) diskGrowth(d DiskService, w http.ResponseWriter, r *http.Request) {
	root, err := du.ValidRoot(r.URL.Query().Get("root"))
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, errorEnvelope{Error: errInvalidInput, Detail: err.Error(), Field: "root"})
		return
	}
	growth, info, err := d.GrowthOf(r.Context(), root, diskGrowthLimit)
	if errors.Is(err, du.ErrNotEnough) {
		writeError(w, http.StatusConflict, errConflict, "growth needs two finished scans of this folder; scan it again later")
		return
	}
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Scan   du.ScanInfo `json:"scan"`
		Growth []du.Growth `json:"growth"`
	}{info, growth})
}

func (s *server) diskCleanups(d DiskService, w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, struct {
		Cleanups []du.Preview `json:"cleanups"`
	}{d.Previews(r.Context())})
}

// diskCleanupRequest is what the operator confirms. The counts and bytes are the
// ones the preview showed; a run is refused when they no longer match.
type diskCleanupRequest struct {
	ExpectCount *int64 `json:"expect_count"`
	ExpectBytes *int64 `json:"expect_bytes"`
	Confirm     string `json:"confirm"`
}

func (s *server) diskRunCleanup(d DiskService, w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	var req diskCleanupRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	p, err := d.PreviewOf(r.Context(), action)
	if errors.Is(err, du.ErrUnknownAction) {
		writeError(w, http.StatusNotFound, errNotFound, "no such cleanup")
		return
	}
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	if !p.Available {
		writeError(w, http.StatusConflict, errConflict, p.Reason)
		return
	}
	if p.Exact && (req.ExpectCount == nil || req.ExpectBytes == nil ||
		*req.ExpectCount != p.Count || *req.ExpectBytes != p.Bytes) {
		// The operator saw other numbers. The current preview goes back so they
		// can look again before anything is removed.
		writeJSON(w, http.StatusConflict, struct {
			Error   string     `json:"error"`
			Detail  string     `json:"detail"`
			Preview du.Preview `json:"preview"`
		}{errConflict, "what this cleanup removes has changed since the preview; review it again", p})
		return
	}
	if p.Confirm != "" && req.Confirm != p.Confirm {
		writeJSON(w, http.StatusUnprocessableEntity, errorEnvelope{Error: errInvalidInput,
			Detail: "type the cleanup's id (" + p.Confirm + ") to confirm removing more than 10 GiB", Field: "confirm"})
		return
	}
	job, err := s.deps.Jobs.Start(context.WithoutCancel(r.Context()), "disk.cleanup",
		func(ctx context.Context, out *jobs.Writer) error {
			freed, err := d.RunCleanup(ctx, action, func(line string) { _ = out.Line(line) })
			if err != nil {
				return err
			}
			return out.Printf("freed %d bytes", freed)
		})
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		Job jobs.Job `json:"job"`
	}{job})
}
