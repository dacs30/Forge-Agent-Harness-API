package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"haas/internal/environment"
	"haas/internal/job"
	"haas/internal/platform/auth"
)

type JobsHandler struct {
	service *job.Service
}

func NewJobsHandler(svc *job.Service) *JobsHandler {
	return &JobsHandler{service: svc}
}

func (h *JobsHandler) Start(w http.ResponseWriter, r *http.Request) {
	var req job.StartRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	j, err := h.service.Start(r.Context(), chi.URLParam(r, "id"), auth.UserIDFromContext(r.Context()), req)
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, j)
}

func (h *JobsHandler) List(w http.ResponseWriter, r *http.Request) {
	jobs, err := h.service.List(r.Context(), chi.URLParam(r, "id"), auth.UserIDFromContext(r.Context()))
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, jobs)
}

func (h *JobsHandler) Get(w http.ResponseWriter, r *http.Request) {
	j, err := h.service.Get(r.Context(), chi.URLParam(r, "id"), auth.UserIDFromContext(r.Context()), chi.URLParam(r, "jobID"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (h *JobsHandler) Cancel(w http.ResponseWriter, r *http.Request) {
	j, err := h.service.Cancel(r.Context(), chi.URLParam(r, "id"), auth.UserIDFromContext(r.Context()), chi.URLParam(r, "jobID"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	code := http.StatusAccepted
	if j.State.Terminal() {
		code = http.StatusOK
	}
	writeJSON(w, code, j)
}

func (h *JobsHandler) Logs(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	stream, offset, limit := "stdout", int64(0), job.DefaultLogRead
	if v := query.Get("stream"); v != "" {
		stream = v
	}
	var err error
	if v := query.Get("offset"); v != "" {
		if offset, err = strconv.ParseInt(v, 10, 64); err != nil {
			writeError(w, http.StatusBadRequest, "offset must be an integer")
			return
		}
	}
	if v := query.Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil {
			writeError(w, http.StatusBadRequest, "limit must be an integer")
			return
		}
	}
	logs, err := h.service.Logs(r.Context(), chi.URLParam(r, "id"), auth.UserIDFromContext(r.Context()), chi.URLParam(r, "jobID"), stream, offset, limit)
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, logs)
}

func writeJobError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, environment.ErrNotFound):
		writeError(w, http.StatusNotFound, "environment not found")
	case errors.Is(err, job.ErrNotFound):
		writeError(w, http.StatusNotFound, "job not found")
	case errors.Is(err, environment.ErrNotRunning):
		writeError(w, http.StatusConflict, "environment is not running")
	case errors.Is(err, job.ErrCommandRequired):
		writeError(w, http.StatusBadRequest, "command is required")
	case errors.Is(err, job.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, job.ErrLimit):
		writeError(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, environment.ErrHelperUnavailable):
		writeError(w, http.StatusNotImplemented, err.Error())
	case errors.Is(err, job.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, "job state is temporarily unavailable; retry")
	case errors.Is(err, job.ErrStart):
		writeError(w, http.StatusInternalServerError, "failed to start job")
	default:
		writeError(w, http.StatusInternalServerError, "failed to access job")
	}
}
