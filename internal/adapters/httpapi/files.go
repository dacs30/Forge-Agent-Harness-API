package httpapi

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"path/filepath"

	"github.com/go-chi/chi/v5"

	"haas/internal/environment"
	"haas/internal/file"
	"haas/internal/platform/auth"
)

type FilesHandler struct {
	service *file.Service
}

func NewFilesHandler(svc *file.Service) *FilesHandler {
	return &FilesHandler{service: svc}
}

func (h *FilesHandler) List(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	userID := auth.UserIDFromContext(r.Context())
	raw := r.URL.Query().Get("path")

	files, err := h.service.List(r.Context(), id, userID, raw)
	if err != nil {
		writeListFilesError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, files)
}

func (h *FilesHandler) Read(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	userID := auth.UserIDFromContext(r.Context())
	raw := r.URL.Query().Get("path")

	path, reader, err := h.service.Read(r.Context(), id, userID, raw)
	if err != nil {
		writeReadFileError(w, err)
		return
	}
	defer reader.Close()

	fileName := filepath.Base(path)
	contentType := mime.TypeByExtension(filepath.Ext(fileName))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": fileName}))
	io.Copy(w, reader)
}

func (h *FilesHandler) Write(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	userID := auth.UserIDFromContext(r.Context())
	raw := r.URL.Query().Get("path")

	if err := h.service.Write(r.Context(), id, userID, raw, r.Body); err != nil {
		writeWriteFileError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func writeListFilesError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, environment.ErrNotFound):
		writeError(w, http.StatusNotFound, "environment not found")
	case errors.Is(err, environment.ErrGet):
		writeError(w, http.StatusInternalServerError, "failed to get environment")
	case errors.Is(err, environment.ErrNotRunning):
		writeError(w, http.StatusConflict, "environment is not running")
	case errors.Is(err, file.ErrInvalidPath):
		writeError(w, http.StatusBadRequest, "invalid path")
	case errors.Is(err, file.ErrListingTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "directory listing is too large")
	default:
		writeError(w, http.StatusInternalServerError, "failed to list files")
	}
}

func writeReadFileError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, environment.ErrNotFound):
		writeError(w, http.StatusNotFound, "environment not found")
	case errors.Is(err, environment.ErrGet):
		writeError(w, http.StatusInternalServerError, "failed to get environment")
	case errors.Is(err, environment.ErrNotRunning):
		writeError(w, http.StatusConflict, "environment is not running")
	case errors.Is(err, file.ErrPathRequired):
		writeError(w, http.StatusBadRequest, "path query parameter is required")
	case errors.Is(err, file.ErrInvalidPath):
		writeError(w, http.StatusBadRequest, "invalid path")
	case errors.Is(err, file.ErrNotFound):
		writeError(w, http.StatusNotFound, "file not found")
	case errors.Is(err, file.ErrNotRegular):
		writeError(w, http.StatusBadRequest, "path is not a regular file")
	case errors.Is(err, file.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "file is larger than the download limit")
	case errors.Is(err, file.ErrDenied):
		writeError(w, http.StatusForbidden, "permission denied")
	case errors.Is(err, environment.ErrHelperUnavailable):
		writeError(w, http.StatusNotImplemented, environment.ErrHelperUnavailable.Error())
	default:
		writeError(w, http.StatusInternalServerError, "failed to read file")
	}
}

func writeWriteFileError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, environment.ErrNotFound):
		writeError(w, http.StatusNotFound, "environment not found")
	case errors.Is(err, environment.ErrGet):
		writeError(w, http.StatusInternalServerError, "failed to get environment")
	case errors.Is(err, environment.ErrNotRunning):
		writeError(w, http.StatusConflict, "environment is not running")
	case errors.Is(err, file.ErrPathRequired):
		writeError(w, http.StatusBadRequest, "path query parameter is required")
	case errors.Is(err, file.ErrInvalidPath):
		writeError(w, http.StatusBadRequest, "invalid path")
	case errors.Is(err, file.ErrReadBody):
		writeError(w, http.StatusBadRequest, "failed to read request body")
	default:
		writeError(w, http.StatusInternalServerError, "failed to write file")
	}
}
