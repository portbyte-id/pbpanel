package httpapi

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"

	"github.com/portbyte-id/server-panel/internal/backup"
	"github.com/portbyte-id/server-panel/internal/jobs"
)

// BackupService is the panel configuration backups. *backup.Service implements
// it. There is no restore here: a restore runs from the console with the daemon
// stopped.
type BackupService interface {
	Dir(ctx context.Context) (string, error)
	CurrentKey(ctx context.Context) (backup.Key, error)
	SetPassphrase(ctx context.Context, passphrase string) (backup.Key, error)
	CheckPassphrase(ctx context.Context, passphrase string) error
	Plan(ctx context.Context) (backup.Plan, error)
	SetPlan(ctx context.Context, p backup.Plan) (backup.Plan, error)
	Run(ctx context.Context, jobID string, out func(string)) (backup.Archive, error)
	List(ctx context.Context) ([]backup.Archive, error)
	Verify(ctx context.Context, id int64, out func(string)) error
	Open(ctx context.Context, id int64) (*os.File, backup.Archive, error)
	Delete(ctx context.Context, id int64) error
}

func (s *server) backupRoutes(mux *http.ServeMux) {
	h := func(fn func(BackupService, http.ResponseWriter, *http.Request)) http.Handler {
		return s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.deps.Backups == nil {
				writeError(w, http.StatusServiceUnavailable, errUnavailable,
					"backups are not available; see the daemon log")
				return
			}
			fn(s.deps.Backups, w, r)
		}))
	}
	mux.Handle("GET /api/backups/key", h(s.backupKey))
	mux.Handle("PUT /api/backups/key", h(s.backupSetKey))
	mux.Handle("POST /api/backups/key/check", h(s.backupCheckKey))
	mux.Handle("GET /api/backups/plan", h(s.backupPlan))
	mux.Handle("PUT /api/backups/plan", h(s.backupSetPlan))
	mux.Handle("POST /api/backups/run", h(s.backupRun))
	mux.Handle("GET /api/backups/archives", h(s.backupArchives))
	mux.Handle("POST /api/backups/archives/{id}/verify", h(s.backupVerify))
	mux.Handle("GET /api/backups/archives/{id}/download", h(s.backupDownload))
	mux.Handle("DELETE /api/backups/archives/{id}", h(s.backupDelete))
}

func (s *server) backupFail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, backup.ErrNotFound):
		writeError(w, http.StatusNotFound, errNotFound, "no such backup")
	case errors.Is(err, backup.ErrNoKey):
		writeError(w, http.StatusConflict, errConflict, "set a backup passphrase first")
	case errors.Is(err, backup.ErrBusy):
		writeError(w, http.StatusConflict, errConflict, "another backup or check is running")
	case errors.Is(err, backup.ErrPassphrase):
		writeJSON(w, http.StatusUnprocessableEntity, errorEnvelope{Error: errInvalidInput,
			Detail: "that passphrase does not open the backup key", Field: "passphrase"})
	case errors.Is(err, backup.ErrInvalid):
		writeError(w, http.StatusUnprocessableEntity, errInvalidInput, err.Error())
	default:
		s.writeInternal(w, r, err)
	}
}

type backupKeyResponse struct {
	Set bool        `json:"set"`
	Key *backup.Key `json:"key,omitempty"`
}

func (s *server) backupKey(b BackupService, w http.ResponseWriter, r *http.Request) {
	key, err := b.CurrentKey(r.Context())
	if errors.Is(err, backup.ErrNoKey) {
		writeJSON(w, http.StatusOK, backupKeyResponse{})
		return
	}
	if err != nil {
		s.backupFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, backupKeyResponse{Set: true, Key: &key})
}

type passphraseRequest struct {
	Passphrase string `json:"passphrase"`
	Confirm    string `json:"confirm"`
}

func (s *server) backupSetKey(b BackupService, w http.ResponseWriter, r *http.Request) {
	var req passphraseRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	if req.Passphrase != req.Confirm {
		writeJSON(w, http.StatusUnprocessableEntity, errorEnvelope{Error: errInvalidInput,
			Detail: "the two passphrases differ", Field: "confirm"})
		return
	}
	key, err := b.SetPassphrase(r.Context(), req.Passphrase)
	if err != nil {
		s.backupFail(w, r, err)
		return
	}
	note(r, "key_id", key.ID)
	writeJSON(w, http.StatusOK, backupKeyResponse{Set: true, Key: &key})
}

func (s *server) backupCheckKey(b BackupService, w http.ResponseWriter, r *http.Request) {
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	if err := b.CheckPassphrase(r.Context(), req.Passphrase); err != nil {
		s.backupFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{true})
}

type backupPlanResponse struct {
	Plan      backup.Plan `json:"plan"`
	Directory string      `json:"directory"`
}

func (s *server) writeBackupPlan(b BackupService, w http.ResponseWriter, r *http.Request, p backup.Plan) {
	dir, err := b.Dir(r.Context())
	if err != nil {
		s.backupFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, backupPlanResponse{Plan: p, Directory: dir})
}

func (s *server) backupPlan(b BackupService, w http.ResponseWriter, r *http.Request) {
	p, err := b.Plan(r.Context())
	if err != nil {
		s.backupFail(w, r, err)
		return
	}
	s.writeBackupPlan(b, w, r, p)
}

func (s *server) backupSetPlan(b BackupService, w http.ResponseWriter, r *http.Request) {
	var req struct {
		Schedule string `json:"schedule"`
		backup.Retention
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	p, err := b.SetPlan(r.Context(), backup.Plan{Schedule: req.Schedule, Retention: req.Retention, Enabled: req.Enabled})
	if err != nil {
		s.backupFail(w, r, err)
		return
	}
	s.writeBackupPlan(b, w, r, p)
}

// startBackupJob runs fn as a background job and answers with it.
func (s *server) startBackupJob(w http.ResponseWriter, r *http.Request, kind string, fn func(context.Context, func(string)) error) {
	job, err := s.deps.Jobs.Start(context.WithoutCancel(r.Context()), kind,
		func(ctx context.Context, out *jobs.Writer) error {
			return fn(ctx, func(line string) { _ = out.Line(line) })
		})
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		Job jobs.Job `json:"job"`
	}{job})
}

func (s *server) backupRun(b BackupService, w http.ResponseWriter, r *http.Request) {
	// Refused here rather than in a job that fails a moment later.
	if _, err := b.CurrentKey(r.Context()); err != nil {
		s.backupFail(w, r, err)
		return
	}
	s.startBackupJob(w, r, "backup.run", func(ctx context.Context, out func(string)) error {
		_, err := b.Run(ctx, "", out)
		return err
	})
}

func (s *server) backupArchives(b BackupService, w http.ResponseWriter, r *http.Request) {
	list, err := b.List(r.Context())
	if err != nil {
		s.backupFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Archives []backup.Archive `json:"archives"`
	}{list})
}

func backupID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, errBadRequest, "the backup id must be a positive number")
		return 0, false
	}
	return id, true
}

func (s *server) backupVerify(b BackupService, w http.ResponseWriter, r *http.Request) {
	id, ok := backupID(w, r)
	if !ok {
		return
	}
	s.startBackupJob(w, r, "backup.verify", func(ctx context.Context, out func(string)) error {
		return b.Verify(ctx, id, out)
	})
}

func (s *server) backupDownload(b BackupService, w http.ResponseWriter, r *http.Request) {
	id, ok := backupID(w, r)
	if !ok {
		return
	}
	f, a, err := b.Open(r.Context(), id)
	if err != nil {
		s.backupFail(w, r, err)
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", contentDisposition(a.Name))
	http.ServeContent(w, r, a.Name, a.CreatedAt, f)
}

func (s *server) backupDelete(b BackupService, w http.ResponseWriter, r *http.Request) {
	id, ok := backupID(w, r)
	if !ok {
		return
	}
	if err := b.Delete(r.Context(), id); err != nil {
		s.backupFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{true})
}
