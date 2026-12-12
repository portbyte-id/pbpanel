package du

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/portbyte-id/server-panel/internal/docker"
	"github.com/portbyte-id/server-panel/internal/osdep"
)

// Errors the API maps to status codes.
var (
	ErrBusy          = errors.New("du: a scan is already running")
	ErrUnknownAction = errors.New("du: no such cleanup")
	ErrNotEnough     = errors.New("du: growth needs two finished scans of this folder")
	ErrBadRoot       = errors.New("du: the scan root must be an absolute folder path outside the system's virtual filesystems")
)

// dockerRoot is skipped by the walk: the Docker API accounts for it instead.
const dockerRoot = "/var/lib/docker"

// Layout names the panel's own folders.
type Layout struct {
	// Root is the install root (`/www` in production).
	Root string
	// Extra are owner rules for panel data outside Root, such as the database
	// and the backup folder.
	Extra []Rule
}

// Config wires the service. Only Repo and Layout are required; a nil Docker
// leaves the Docker owner and the Docker cleanups out.
type Config struct {
	Repo   *Repo
	Layout Layout
	Docker DockerDisk
	// SiteRules returns the owner rules of the sites (`site:<domain>`).
	SiteRules func(ctx context.Context) ([]Rule, error)
	// Journalctl and AptGet name the binaries; empty means the defaults.
	Journalctl string
	AptGet     string
	// AptDir is the package download cache; empty means the osdep default.
	AptDir string
	// LogAge is how old a rotated log must be to be offered; zero means 7 days.
	LogAge time.Duration
	// JournalKeep is how much journal history is kept; empty means "7d".
	JournalKeep string
	// Keep is how many finished scans per mount are kept; zero means 2.
	Keep int
	// Trash is the file manager's bin; nil leaves the trash cleanup out.
	Trash TrashCleaner
	// Uploads is the chunked-upload store; nil leaves the stale-upload cleanup out.
	Uploads UploadCleaner
	// Tuning is read at the start of each scan, so a change in the settings
	// applies to the next one. Nil means the Config defaults.
	Tuning func(ctx context.Context) Tuning
}

// Tuning is what a scan reads from the settings.
type Tuning struct {
	// KeepScans is how many finished scans per mount are kept. Zero means the Config's Keep.
	KeepScans int
	// MaxDepth bounds the stored tree. Zero means the scan default (12).
	MaxDepth int
}

// tuning returns the settings a scan uses now.
func (s *Service) tuning(ctx context.Context) Tuning {
	t := Tuning{KeepScans: s.cfg.Keep}
	if s.cfg.Tuning != nil {
		got := s.cfg.Tuning(ctx)
		if got.KeepScans > 0 {
			t.KeepScans = got.KeepScans
		}
		t.MaxDepth = got.MaxDepth
	}
	return t
}

// Service is the disk explorer: scans, the stored trees, growth, owners and
// cleanup previews. A scan takes the one scan lock; a second one is refused.
type Service struct {
	cfg    Config
	scanMu sync.Mutex
}

// NewService returns the explorer with defaults filled in.
func NewService(cfg Config) *Service {
	if cfg.Journalctl == "" {
		cfg.Journalctl = "journalctl"
	}
	if cfg.AptGet == "" {
		cfg.AptGet = osdep.AptBinary()
	}
	if cfg.AptDir == "" {
		cfg.AptDir = osdep.AptCacheDir()
	}
	if cfg.LogAge == 0 {
		cfg.LogAge = 7 * 24 * time.Hour
	}
	if cfg.JournalKeep == "" {
		cfg.JournalKeep = "7d"
	}
	if cfg.Keep == 0 {
		cfg.Keep = 2
	}
	if cfg.Layout.Root == "" {
		cfg.Layout.Root = "/www"
	}
	return &Service{cfg: cfg}
}

// Mounts lists the disks with their use.
func (s *Service) Mounts() ([]Mount, error) { return Mounts() }

// ValidRoot checks a scan root: absolute, a clean path, and not under the
// kernel's virtual filesystems.
func ValidRoot(root string) (string, error) {
	if !strings.HasPrefix(root, "/") || strings.Contains(root, "\x00") {
		return "", ErrBadRoot
	}
	clean := path.Clean(root)
	for _, bad := range []string{"/proc", "/sys", "/dev", "/run"} {
		if containsPath(bad, clean) {
			return "", ErrBadRoot
		}
	}
	return clean, nil
}

// Rules returns the owner rules: the panel's folders, the system folders and
// the sites, longest prefix first.
func (s *Service) Rules(ctx context.Context) ([]Rule, error) {
	root := s.cfg.Layout.Root
	rules := []Rule{
		{Prefix: "/var/log/journal", Owner: "system:journal"},
		{Prefix: "/var/log", Owner: "system:logs"},
		{Prefix: "/var/cache/apt", Owner: "system:packages"},
		{Prefix: "/tmp", Owner: "system:tmp"},
		{Prefix: dockerRoot, Owner: "docker"},
		{Prefix: path.Join(root, "panel", "logs"), Owner: "panel:logs"},
		{Prefix: path.Join(root, "panel", "nginx"), Owner: "nginx"},
		{Prefix: path.Join(root, "panel", "php"), Owner: "php"},
		{Prefix: path.Join(root, "panel"), Owner: "panel"},
	}
	rules = append(rules, s.cfg.Layout.Extra...)
	if s.cfg.SiteRules != nil {
		sites, err := s.cfg.SiteRules(ctx)
		if err != nil {
			return nil, err
		}
		rules = append(rules, sites...)
	}
	return sortRules(rules), nil
}

// Scan sizes root and stores the result. out receives progress lines. It returns
// the scan's ID. A second scan while one runs returns ErrBusy.
func (s *Service) Scan(ctx context.Context, root string, out func(string)) (int64, error) {
	clean, err := ValidRoot(root)
	if err != nil {
		return 0, err
	}
	if !s.scanMu.TryLock() {
		return 0, ErrBusy
	}
	defer s.scanMu.Unlock()
	mount, err := MountOf(clean)
	if err != nil {
		return 0, err
	}
	rules, err := s.Rules(ctx)
	if err != nil {
		return 0, err
	}
	id, err := s.cfg.Repo.Begin(ctx, mount, clean)
	if err != nil {
		return 0, err
	}
	tune := s.tuning(ctx)
	res, err := Scan(ctx, clean, Options{
		Rules:    rules,
		Skip:     []string{dockerRoot},
		MaxDepth: tune.MaxDepth,
		Progress: func(p Progress) {
			if out != nil {
				out(fmt.Sprintf("%d folders, %d files, %s used so far", p.Dirs, p.Files, humanBytes(p.Bytes)))
			}
		},
	})
	// The row is written even when the scan was cancelled, so the history shows it.
	bg := context.WithoutCancel(ctx)
	if err != nil {
		status := StatusFailed
		if ctx.Err() != nil {
			status = StatusCanceled
		}
		_ = s.cfg.Repo.Fail(bg, id, status, err)
		return id, err
	}
	if err := s.cfg.Repo.Finish(bg, id, res); err != nil {
		return id, err
	}
	if err := s.cfg.Repo.Keep(bg, mount, tune.KeepScans); err != nil {
		return id, err
	}
	if out != nil {
		out(fmt.Sprintf("done: %s used in %d folders", humanBytes(res.Bytes), res.Dirs))
	}
	return id, nil
}

// History lists the scans of root, or of every root when root is empty.
func (s *Service) History(ctx context.Context, root string, limit int) ([]ScanInfo, error) {
	return s.cfg.Repo.List(ctx, root, limit)
}

// Info returns one scan's row.
func (s *Service) Info(ctx context.Context, id int64) (ScanInfo, error) {
	return s.cfg.Repo.Info(ctx, id)
}

// TreeOf returns the folder at p in scan id, with its children to depth levels.
func (s *Service) TreeOf(ctx context.Context, id int64, p string, depth int) (*Node, ScanInfo, error) {
	pl, info, err := s.cfg.Repo.Load(ctx, id)
	if err != nil {
		return nil, info, err
	}
	if p == "" {
		p = info.Root
	}
	n := Find(pl.Tree, path.Clean(p))
	if n == nil {
		return nil, info, ErrNotFound
	}
	return Subtree(n, depth), info, nil
}

// LargestOf returns the largest files a scan saw.
func (s *Service) LargestOf(ctx context.Context, id int64) ([]FileEntry, ScanInfo, error) {
	pl, info, err := s.cfg.Repo.Load(ctx, id)
	if err != nil {
		return nil, info, err
	}
	return pl.Largest, info, nil
}

// OwnersOf returns the bytes per owner for scan id. The Docker owner comes from
// the Engine, because the walk does not enter the Docker data directory.
func (s *Service) OwnersOf(ctx context.Context, id int64) (map[string]Usage, ScanInfo, error) {
	pl, info, err := s.cfg.Repo.Load(ctx, id)
	if err != nil {
		return nil, info, err
	}
	owners := map[string]Usage{}
	for k, v := range pl.Owners {
		owners[k] = v
	}
	if s.cfg.Docker != nil {
		if df, derr := s.cfg.Docker.SystemDF(ctx); derr == nil {
			owners["docker"] = dockerUsage(df)
		}
	}
	return owners, info, nil
}

// dockerUsage sums what the Engine reports: unique image bytes, writable layers,
// volumes and build cache.
func dockerUsage(df docker.DiskUsage) Usage {
	var u Usage
	for _, im := range df.Images {
		u.Bytes += im.Size
	}
	for _, c := range df.Containers {
		u.Bytes += c.SizeRW
	}
	for _, v := range df.Volumes {
		u.Bytes += v.Size
	}
	for _, b := range df.BuildCache {
		u.Bytes += b.Size
	}
	u.Files = int64(len(df.Images) + len(df.Containers) + len(df.Volumes) + len(df.BuildCache))
	return u
}

// GrowthOf returns the folders of root that grew most between its two latest
// finished scans.
func (s *Service) GrowthOf(ctx context.Context, root string, limit int) ([]Growth, ScanInfo, error) {
	ids, err := s.cfg.Repo.LatestDone(ctx, root, 2)
	if err != nil {
		return nil, ScanInfo{}, err
	}
	if len(ids) < 2 {
		return nil, ScanInfo{}, ErrNotEnough
	}
	newer, info, err := s.cfg.Repo.Load(ctx, ids[0])
	if err != nil {
		return nil, info, err
	}
	older, _, err := s.cfg.Repo.Load(ctx, ids[1])
	if err != nil {
		return nil, info, err
	}
	return Diff(older.Tree, newer.Tree, limit), info, nil
}

// Actions returns the cleanups this panel offers on this host. The PHP builds
// are one action per installed PHP version.
func (s *Service) Actions(ctx context.Context) []Action {
	root := s.cfg.Layout.Root
	out := []Action{
		NewRotatedLogs(path.Join(root, "panel", "logs"), s.cfg.LogAge),
		&oldBuilds{fam: buildFamily{id: "nginx-builds", title: "Old nginx builds",
			versionsDir: path.Join(root, "panel", "nginx", "versions"),
			currentLink: path.Join(root, "panel", "nginx", "current")}},
	}
	if entries, err := os.ReadDir(filepath.FromSlash(path.Join(root, "panel", "php"))); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			ver := e.Name()
			base := path.Join(root, "panel", "php", ver)
			out = append(out, &oldBuilds{fam: buildFamily{id: "php-builds-" + ver,
				title:       "Old PHP " + ver + " builds",
				versionsDir: path.Join(base, "versions"),
				currentLink: path.Join(base, "current")}})
		}
	}
	out = append(out,
		&journalVacuum{bin: s.cfg.Journalctl, keep: s.cfg.JournalKeep},
		&aptCache{dir: s.cfg.AptDir, bin: s.cfg.AptGet},
	)
	if s.cfg.Trash != nil {
		out = append(out, &trashPurge{tc: s.cfg.Trash})
	}
	if s.cfg.Uploads != nil {
		out = append(out, &staleUploads{uc: s.cfg.Uploads})
	}
	if s.cfg.Docker != nil {
		out = append(out,
			&dockerImages{dc: s.cfg.Docker},
			&dockerBuildCache{dc: s.cfg.Docker},
		)
	}
	return out
}

// Previews returns the preview of every cleanup. A preview that cannot be
// computed is returned unavailable with the reason.
func (s *Service) Previews(ctx context.Context) []Preview {
	acts := s.Actions(ctx)
	out := make([]Preview, 0, len(acts))
	for _, a := range acts {
		p, err := a.Preview(ctx)
		if err != nil {
			p.ID = a.ID()
			p.Available = false
			p.Reason = err.Error()
			p.Items = []string{}
		}
		out = append(out, p)
	}
	return out
}

// PreviewOf returns the preview of one cleanup.
func (s *Service) PreviewOf(ctx context.Context, id string) (Preview, error) {
	a, ok := s.find(ctx, id)
	if !ok {
		return Preview{}, ErrUnknownAction
	}
	return a.Preview(ctx)
}

// RunCleanup runs one cleanup and returns the bytes it freed.
func (s *Service) RunCleanup(ctx context.Context, id string, out func(string)) (int64, error) {
	a, ok := s.find(ctx, id)
	if !ok {
		return 0, ErrUnknownAction
	}
	return a.Run(ctx, out)
}

func (s *Service) find(ctx context.Context, id string) (Action, bool) {
	for _, a := range s.Actions(ctx) {
		if a.ID() == id {
			return a, true
		}
	}
	return nil, false
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
