package du

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/portbyte-id/server-panel/internal/docker"
	"github.com/portbyte-id/server-panel/internal/osdep"
)

// PreviewItemLimit is how many item names a preview lists. The total is always
// counted; the names stop here so a preview of a million files stays small.
const PreviewItemLimit = 1000

// ConfirmBytes is the size above which a cleanup must be confirmed by typing
// its action ID, so one click cannot free a large amount by surprise.
const ConfirmBytes = 10 << 30

// rotatedPattern matches a rotated log: name.log.1, name.log.2.gz and so on.
var rotatedPattern = regexp.MustCompile(`\.log\.\d+(\.gz)?$`)

// Preview is what a cleanup will remove, computed without removing anything.
type Preview struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Available   bool   `json:"available"`
	Reason      string `json:"reason,omitempty"`
	Count       int64  `json:"count"`
	Bytes       int64  `json:"bytes"`
	// Exact is true when Count and Bytes describe exactly what Run removes. The
	// API refuses a run whose exact preview no longer matches what the operator saw.
	Exact bool `json:"exact"`
	// Confirm is the text the operator must type; it is set for large cleanups.
	Confirm   string   `json:"confirm,omitempty"`
	Items     []string `json:"items"`
	MoreItems int64    `json:"more_items"`
}

// Action is one cleanup the panel can offer.
type Action interface {
	ID() string
	// Preview reports what Run would remove.
	Preview(ctx context.Context) (Preview, error)
	// Run removes it and returns the bytes freed.
	Run(ctx context.Context, out func(string)) (int64, error)
}

// DockerDisk is the part of the Docker client the cleanup needs.
type DockerDisk interface {
	SystemDF(ctx context.Context) (docker.DiskUsage, error)
	ImageRemove(ctx context.Context, ref string) error
	BuildPrune(ctx context.Context) (int64, error)
}

// listing collects names up to the preview limit and counts the rest.
type listing struct {
	count, bytes int64
	items        []string
	more         int64
}

func (l *listing) add(name string, bytes int64) {
	l.count++
	l.bytes += bytes
	if len(l.items) < PreviewItemLimit {
		l.items = append(l.items, name)
	} else {
		l.more++
	}
}

func (l *listing) fill(p *Preview) {
	p.Count = l.count
	p.Bytes = l.bytes
	p.Items = l.items
	if p.Items == nil {
		p.Items = []string{}
	}
	p.MoreItems = l.more
	if l.bytes > ConfirmBytes {
		p.Confirm = p.ID
	}
}

// ---- rotated logs ----

type rotatedLogs struct {
	dir string
	age time.Duration
	now func() time.Time
}

// NewRotatedLogs returns the action that removes rotated logs under dir older
// than age. The live log of each name is never touched.
func NewRotatedLogs(dir string, age time.Duration) Action {
	return &rotatedLogs{dir: dir, age: age, now: time.Now}
}

func (a *rotatedLogs) ID() string { return "rotated-logs" }

// candidates walks dir without following links and returns the rotated logs
// past the cutoff, with their allocated sizes.
func (a *rotatedLogs) candidates() ([]string, map[string]int64, error) {
	cutoff := a.now().Add(-a.age)
	var paths []string
	sizes := map[string]int64{}
	err := filepath.WalkDir(a.dir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if p == a.dir {
				return werr
			}
			return nil
		}
		if d.IsDir() || !rotatedPattern.MatchString(d.Name()) {
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			return nil
		}
		paths = append(paths, p)
		sizes[p] = allocated(info)
		return nil
	})
	sort.Strings(paths)
	return paths, sizes, err
}

func (a *rotatedLogs) Preview(ctx context.Context) (Preview, error) {
	p := Preview{ID: a.ID(), Title: "Rotated logs",
		Description: fmt.Sprintf("Removes rotated log files under %s older than %s. The live log of each name is kept.", a.dir, humanAge(a.age)),
		Available:   true, Exact: true}
	paths, sizes, err := a.candidates()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			p.Available, p.Reason = false, "no log folder yet"
			return p, nil
		}
		return p, err
	}
	var l listing
	for _, path := range paths {
		l.add(path, sizes[path])
	}
	l.fill(&p)
	return p, ctx.Err()
}

func (a *rotatedLogs) Run(ctx context.Context, out func(string)) (int64, error) {
	paths, _, err := a.candidates()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	var freed int64
	var errs []error
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return freed, err
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue // gone, or no longer a plain file: leave it
		}
		size := allocated(info)
		if err := os.Remove(path); err != nil {
			errs = append(errs, err)
			continue
		}
		freed += size
		out("removed " + path)
	}
	return freed, errors.Join(errs...)
}

// ---- nginx and PHP builds ----

// buildFamily is one set of builds: a versions folder and the current symlink.
type buildFamily struct {
	id, title   string
	versionsDir string
	currentLink string
}

type oldBuilds struct {
	fam buildFamily
}

// buildCandidates applies the keep rule: the current build and the newest other
// build (the rollback target) are kept; every other build is offered.
func (a *oldBuilds) buildCandidates() ([]string, error) {
	entries, err := os.ReadDir(a.fam.versionsDir)
	if err != nil {
		return nil, err
	}
	current := ""
	if target, err := os.Readlink(a.fam.currentLink); err == nil {
		current = filepath.Base(target)
	}
	type build struct {
		path string
		mod  time.Time
	}
	var builds []build
	for _, e := range entries {
		if !e.IsDir() || e.Name() == current {
			continue
		}
		info, err := os.Lstat(filepath.Join(a.fam.versionsDir, e.Name()))
		if err != nil || !info.IsDir() {
			continue
		}
		builds = append(builds, build{path: filepath.Join(a.fam.versionsDir, e.Name()), mod: info.ModTime()})
	}
	sort.Slice(builds, func(i, j int) bool { return builds[i].mod.After(builds[j].mod) })
	var out []string
	for i, b := range builds {
		if i == 0 {
			continue // the rollback target
		}
		out = append(out, b.path)
	}
	sort.Strings(out)
	return out, nil
}

func (a *oldBuilds) ID() string { return a.fam.id }

func (a *oldBuilds) Preview(ctx context.Context) (Preview, error) {
	p := Preview{ID: a.ID(), Title: a.fam.title,
		Description: "Removes builds beyond the current one and the newest rollback target. Nothing in use is removed.",
		Available:   true, Exact: true}
	paths, err := a.buildCandidates()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			p.Available, p.Reason = false, "no builds installed"
			return p, nil
		}
		return p, err
	}
	var l listing
	for _, path := range paths {
		u, err := Scan(ctx, path, Options{MaxDepth: -1, TopFiles: 1})
		if err != nil {
			return p, err
		}
		l.add(path, u.Bytes)
	}
	l.fill(&p)
	return p, nil
}

func (a *oldBuilds) Run(ctx context.Context, out func(string)) (int64, error) {
	paths, err := a.buildCandidates()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	var freed int64
	var errs []error
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return freed, err
		}
		// Only a real folder inside the versions folder is removed, never a link.
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || filepath.Dir(path) != a.fam.versionsDir {
			continue
		}
		u, err := Scan(ctx, path, Options{MaxDepth: -1, TopFiles: 1})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			errs = append(errs, err)
			continue
		}
		freed += u.Bytes
		out("removed build " + path)
	}
	return freed, errors.Join(errs...)
}

// ---- Docker ----

type dockerImages struct {
	dc DockerDisk
}

func (a *dockerImages) ID() string { return "docker-images" }

// unusedImages returns the images no container uses, that the panel does not
// own. The panel's own images are never offered.
func (a *dockerImages) unusedImages(ctx context.Context) ([]docker.ImageUsage, error) {
	df, err := a.dc.SystemDF(ctx)
	if err != nil {
		return nil, err
	}
	var out []docker.ImageUsage
	for _, im := range df.Images {
		if im.Containers != 0 || panelOwned(im) {
			continue
		}
		out = append(out, im)
	}
	return out, nil
}

func panelOwned(im docker.ImageUsage) bool {
	for _, t := range im.Tags {
		if strings.HasPrefix(t, "panel/") {
			return true
		}
	}
	return false
}

func (a *dockerImages) Preview(ctx context.Context) (Preview, error) {
	p := Preview{ID: a.ID(), Title: "Unused Docker images",
		Description: "Removes images that no container uses. Images the panel manages are never offered.",
		Available:   true, Exact: true}
	imgs, err := a.unusedImages(ctx)
	if err != nil {
		return p, err
	}
	var l listing
	for _, im := range imgs {
		name := im.ID
		if len(im.Tags) > 0 {
			name = im.Tags[0]
		}
		// The bytes an image frees are the part no other image shares.
		l.add(name, im.Size-im.SharedSize)
	}
	l.fill(&p)
	return p, nil
}

func (a *dockerImages) Run(ctx context.Context, out func(string)) (int64, error) {
	imgs, err := a.unusedImages(ctx)
	if err != nil {
		return 0, err
	}
	var freed int64
	var errs []error
	for _, im := range imgs {
		if err := ctx.Err(); err != nil {
			return freed, err
		}
		if err := a.dc.ImageRemove(ctx, im.ID); err != nil {
			errs = append(errs, err)
			continue
		}
		freed += im.Size - im.SharedSize
		out("removed image " + im.ID)
	}
	return freed, errors.Join(errs...)
}

type dockerBuildCache struct {
	dc DockerDisk
}

func (a *dockerBuildCache) ID() string { return "docker-build-cache" }

func (a *dockerBuildCache) Preview(ctx context.Context) (Preview, error) {
	p := Preview{ID: a.ID(), Title: "Docker build cache",
		Description: "Removes build cache records no build uses. The Engine decides the exact set when it runs, so the size is an estimate.",
		Available:   true, Exact: false}
	df, err := a.dc.SystemDF(ctx)
	if err != nil {
		return p, err
	}
	var l listing
	for _, b := range df.BuildCache {
		if b.InUse {
			continue
		}
		l.add(b.ID, b.Size)
	}
	l.fill(&p)
	return p, nil
}

func (a *dockerBuildCache) Run(ctx context.Context, out func(string)) (int64, error) {
	freed, err := a.dc.BuildPrune(ctx)
	if err == nil {
		out(fmt.Sprintf("build cache pruned, %d bytes reclaimed", freed))
	}
	return freed, err
}

// ---- journal and apt cache ----

type journalVacuum struct {
	bin  string
	keep string
}

func (a *journalVacuum) ID() string { return "journal" }

// journalUsage runs `journalctl --disk-usage` and parses the size it reports.
func journalUsage(ctx context.Context, bin string) (int64, error) {
	raw, err := exec.CommandContext(ctx, bin, "--disk-usage").Output()
	if err != nil {
		return 0, fmt.Errorf("du: journalctl --disk-usage: %w", err)
	}
	return parseJournalSize(string(raw))
}

// parseJournalSize reads "Archived and active journals take up 1.2G in the file system."
func parseJournalSize(s string) (int64, error) {
	i := strings.Index(s, "take up ")
	if i < 0 {
		return 0, errors.New("du: journal size not reported")
	}
	fields := strings.Fields(s[i+len("take up "):])
	if len(fields) == 0 {
		return 0, errors.New("du: journal size not reported")
	}
	return parseHuman(fields[0])
}

// parseHuman reads a size such as 512.0M or 1.2G as bytes.
func parseHuman(s string) (int64, error) {
	if s == "" {
		return 0, errors.New("du: empty size")
	}
	unit := map[byte]float64{'K': 1 << 10, 'M': 1 << 20, 'G': 1 << 30, 'T': 1 << 40}
	mul := 1.0
	if m, ok := unit[s[len(s)-1]]; ok {
		mul = m
		s = s[:len(s)-1]
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, err
	}
	return int64(f * mul), nil
}

func (a *journalVacuum) Preview(ctx context.Context) (Preview, error) {
	p := Preview{ID: a.ID(), Title: "System journal",
		Description: fmt.Sprintf("Trims the systemd journal to the last %s. The size shown is the journal now; the amount freed depends on what is older.", a.keep),
		Available:   true, Exact: false}
	if _, err := exec.LookPath(a.bin); err != nil {
		p.Available, p.Reason = false, "journalctl is not installed"
		return p, nil
	}
	cur, err := journalUsage(ctx, a.bin)
	if err != nil {
		return p, err
	}
	var l listing
	l.add("journal now "+strconv.FormatInt(cur, 10)+" bytes", cur)
	l.fill(&p)
	p.Confirm = ""
	return p, nil
}

func (a *journalVacuum) Run(ctx context.Context, out func(string)) (int64, error) {
	before, err := journalUsage(ctx, a.bin)
	if err != nil {
		return 0, err
	}
	out("journalctl --vacuum-time=" + a.keep)
	cmd := exec.CommandContext(ctx, a.bin, "--vacuum-time="+a.keep)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("du: journal vacuum: %w: %s", err, strings.TrimSpace(buf.String()))
	}
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line != "" {
			out(line)
		}
	}
	after, err := journalUsage(ctx, a.bin)
	if err != nil {
		return 0, err
	}
	return before - after, nil
}

type aptCache struct {
	dir string
	bin string
}

func (a *aptCache) ID() string { return "apt-cache" }

func (a *aptCache) Preview(ctx context.Context) (Preview, error) {
	p := Preview{ID: a.ID(), Title: "Package download cache",
		Description: "Removes the packages the package manager keeps for reinstalling. Installed software is not affected.",
		Available:   true, Exact: false}
	if _, err := exec.LookPath(a.bin); err != nil {
		p.Available, p.Reason = false, "the package manager is not installed"
		return p, nil
	}
	u, err := Scan(ctx, a.dir, Options{MaxDepth: -1, TopFiles: 1})
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			p.Available, p.Reason = false, "the package cache is empty"
			return p, nil
		}
		return p, err
	}
	var l listing
	l.add(a.dir, u.Bytes)
	l.fill(&p)
	p.Count = u.Files
	return p, nil
}

func (a *aptCache) Run(ctx context.Context, out func(string)) (int64, error) {
	before, err := Scan(ctx, a.dir, Options{MaxDepth: -1, TopFiles: 1})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	args := osdep.AptCleanArgs()
	out(a.bin + " " + strings.Join(args, " "))
	cmd := exec.CommandContext(ctx, a.bin, args...)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("du: %s: %w: %s", a.bin, err, strings.TrimSpace(buf.String()))
	}
	after, err := Scan(ctx, a.dir, Options{MaxDepth: -1, TopFiles: 1})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	return before.Bytes - after.Bytes, nil
}

// ---- file manager trash and stale uploads ----

// TrashEntry is one file manager bin entry a purge would delete.
type TrashEntry struct {
	Name  string
	Bytes int64
}

// TrashCleaner is the file manager's bin, as the trash cleanup needs it. The
// preview and the run read the same rule: retention first, then the size limit.
type TrashCleaner interface {
	// PurgeCandidates lists the entries Purge would delete now. It removes nothing.
	PurgeCandidates(ctx context.Context) ([]TrashEntry, error)
	// Purge deletes the entries past retention or over the size limit.
	Purge(ctx context.Context) (int, error)
}

// StaleUpload is one unfinished chunked upload the sweep would delete.
type StaleUpload struct {
	Name  string
	Bytes int64
}

// UploadCleaner is the chunked-upload store, as the stale-upload cleanup needs it.
type UploadCleaner interface {
	// StaleUploads lists the uploads SweepUploads would delete now. It removes nothing.
	StaleUploads(ctx context.Context) ([]StaleUpload, error)
	// SweepUploads deletes them and returns how many it removed.
	SweepUploads(ctx context.Context) (int, error)
}

type trashPurge struct {
	tc TrashCleaner
}

func (a *trashPurge) ID() string { return "trash-purge" }

func (a *trashPurge) Preview(ctx context.Context) (Preview, error) {
	p := Preview{ID: a.ID(), Title: "File manager trash",
		Description: "Empties the file manager's trash of entries past the retention period, then the oldest entries until the trash fits its size limit. Entries are removed for good.",
		Available:   true, Exact: true}
	cands, err := a.tc.PurgeCandidates(ctx)
	if err != nil {
		return p, err
	}
	var l listing
	for _, c := range cands {
		l.add(c.Name, c.Bytes)
	}
	l.fill(&p)
	return p, nil
}

func (a *trashPurge) Run(ctx context.Context, out func(string)) (int64, error) {
	cands, err := a.tc.PurgeCandidates(ctx)
	if err != nil {
		return 0, err
	}
	var want int64
	for _, c := range cands {
		want += c.Bytes
	}
	n, err := a.tc.Purge(ctx)
	out(fmt.Sprintf("purged %d trash entries", n))
	return want, err
}

type staleUploads struct {
	uc UploadCleaner
}

func (a *staleUploads) ID() string { return "stale-uploads" }

func (a *staleUploads) Preview(ctx context.Context) (Preview, error) {
	p := Preview{ID: a.ID(), Title: "Stale uploads",
		Description: "Deletes unfinished chunked uploads idle longer than the upload sweep age, and part files with no record. Uploads in progress are skipped.",
		Available:   true, Exact: false}
	ups, err := a.uc.StaleUploads(ctx)
	if err != nil {
		return p, err
	}
	var l listing
	for _, u := range ups {
		l.add(u.Name, u.Bytes)
	}
	l.fill(&p)
	return p, nil
}

func (a *staleUploads) Run(ctx context.Context, out func(string)) (int64, error) {
	ups, err := a.uc.StaleUploads(ctx)
	if err != nil {
		return 0, err
	}
	var want int64
	for _, u := range ups {
		want += u.Bytes
	}
	n, err := a.uc.SweepUploads(ctx)
	out(fmt.Sprintf("removed %d stale uploads", n))
	return want, err
}

func humanAge(d time.Duration) string {
	days := int(d.Hours() / 24)
	if days >= 1 && d == time.Duration(days)*24*time.Hour {
		return strconv.Itoa(days) + " days"
	}
	return d.String()
}
