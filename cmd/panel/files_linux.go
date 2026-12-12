//go:build linux

package main

import (
	"context"
	"log/slog"

	"github.com/portbyte-id/server-panel/internal/fm"
	"github.com/portbyte-id/server-panel/internal/httpapi"
	"github.com/portbyte-id/server-panel/internal/install"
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
