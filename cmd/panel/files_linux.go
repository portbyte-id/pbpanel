//go:build linux

package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/portbyte-id/server-panel/internal/du"
	"github.com/portbyte-id/server-panel/internal/fm"
	"github.com/portbyte-id/server-panel/internal/httpapi"
	"github.com/portbyte-id/server-panel/internal/install"
	"github.com/portbyte-id/server-panel/internal/secretbox"
	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/store"
)

// newFileManager builds the file manager over the panel tree. Its limits are
// read from the settings registry on every operation, so a change on the
// Settings page applies at once. A failure leaves the /api/fm routes at 503.
func newFileManager(ctx context.Context, st *store.Store, reg *settings.Registry, layout install.Layout, logger *slog.Logger, stack *nginxStack) httpapi.FileManager {
	svc, err := fm.New(fm.Options{
		Store:    st,
		PanelDir: layout.PanelDir(),
		Owner:    siteOwner(stack),
		Box:      shareBox(layout, logger),
		Limits: func(c context.Context) fm.Limits {
			d := fm.DefaultLimits()
			get := func(key string, into *int64) {
				if v, err := reg.Int(c, key); err == nil {
					*into = int64(v)
				}
			}
			get(settings.KeyFMEditorMaxBytes, &d.EditorMaxBytes)
			get(settings.KeyFMChunkMaxBytes, &d.ChunkMaxBytes)
			get(settings.KeyFMTrashMaxBytes, &d.TrashMaxBytes)
			get(settings.KeyFMArchiveMaxBytes, &d.ArchiveMaxBytes)
			if v, err := reg.Int(c, settings.KeyFMTrashRetentionDays); err == nil {
				d.TrashRetentionDays = v
			}
			if v, err := reg.Int(c, settings.KeyFMArchiveMaxEntries); err == nil {
				d.ArchiveMaxEntries = v
			}
			if v, err := reg.Duration(c, settings.KeyFMUploadSweepAge); err == nil {
				d.UploadSweepAge = v
			}
			return d
		},
	})
	if err != nil {
		logger.Error("file manager is not available", "error", err)
		return nil
	}
	go svc.RunPurgeLoop(ctx, func(err error) { logger.Warn("file manager housekeeping", "error", err) })
	return svc
}

// shareBox seals share-link tokens. A host without a usable secret key still
// has the file manager; only making a link is refused.
func shareBox(layout install.Layout, logger *slog.Logger) *secretbox.Box {
	key, err := os.ReadFile(layout.SecretKeyPath())
	if err == nil {
		var box *secretbox.Box
		if box, err = secretbox.New(key); err == nil {
			return box
		}
	}
	logger.Warn("file manager: share links are not available", "error", err)
	return nil
}

// siteOwner is the file manager's owner hook: a path inside an isolated site's
// web root belongs to that site's user (site-isolation plan D8). Without the
// nginx stack there are no sites to ask, so the hook is nil.
func siteOwner(stack *nginxStack) fm.OwnerFunc {
	if stack == nil || stack.Sites == nil {
		return nil
	}
	return func(real string) (int, int, bool, error) {
		return stack.Sites.OwnerOf(context.Background(), real)
	}
}

// diskCleanups returns the file manager's bin and upload store for the disk
// explorer's cleanups. Both are nil when the file manager is not running.
func diskCleanups(files httpapi.FileManager) (du.TrashCleaner, du.UploadCleaner) {
	svc, ok := files.(*fm.Service)
	if !ok || svc == nil {
		return nil, nil
	}
	return fmTrash{svc: svc}, fmUploads{svc: svc}
}

// fmTrash adapts the file manager's bin to the disk explorer's trash cleanup.
type fmTrash struct{ svc *fm.Service }

func (t fmTrash) PurgeCandidates(ctx context.Context) ([]du.TrashEntry, error) {
	items, err := t.svc.PurgeCandidates(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]du.TrashEntry, 0, len(items))
	for _, it := range items {
		out = append(out, du.TrashEntry{Name: it.OrigPath, Bytes: it.Size})
	}
	return out, nil
}

func (t fmTrash) Purge(ctx context.Context) (int, error) { return t.svc.Purge(ctx) }

// fmUploads adapts the chunked-upload store to the disk explorer's stale-upload cleanup.
type fmUploads struct{ svc *fm.Service }

func (u fmUploads) StaleUploads(ctx context.Context) ([]du.StaleUpload, error) {
	items, err := u.svc.StaleUploads(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]du.StaleUpload, 0, len(items))
	for _, it := range items {
		out = append(out, du.StaleUpload{Name: it.Name, Bytes: it.Bytes})
	}
	return out, nil
}

func (u fmUploads) SweepUploads(ctx context.Context) (int, error) { return u.svc.SweepUploads(ctx) }
