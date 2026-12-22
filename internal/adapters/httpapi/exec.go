package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"haas/internal/environment"
	"haas/internal/execution"
	"haas/internal/platform/auth"
)

type ExecHandler struct {
	envs    *environment.Service
	service *execution.Service
}

func NewExecHandler(envs *environment.Service, svc *execution.Service) *ExecHandler {
	return &ExecHandler{envs: envs, service: svc}
}

// ExecEvent is one line of the response to a command. Stream is "stdout",
// "stderr", or "exit" with the exit code as Data.
type ExecEvent struct {
	Stream string `json:"stream"`
	Data   string `json:"data"`
}

// Exec runs a command and streams its output as newline-delimited JSON.
// POST /v1/environments/{id}/exec
func (h *ExecHandler) Exec(w http.ResponseWriter, r *http.Request) {
	env, err := h.envs.Running(r.Context(), chi.URLParam(r, "id"), auth.UserIDFromContext(r.Context()))
	if err != nil {
		writeRunningEnvironmentError(w, err)
		return
	}
	var req execution.Request
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}
	if err := h.service.Run(r.Context(), env, req, &eventStream{w: w, flusher: flusher, encoder: json.NewEncoder(w)}); err != nil {
		writeStartExecError(w, err)
	}
}

// eventStream writes the output of a command as newline-delimited JSON.
type eventStream struct {
	w       http.ResponseWriter
	flusher http.Flusher
	encoder *json.Encoder
}

func (s *eventStream) Started() {
	s.w.Header().Set("Content-Type", "application/x-ndjson")
	s.w.Header().Set("Transfer-Encoding", "chunked")
	s.w.Header().Set("Cache-Control", "no-cache")
	s.w.WriteHeader(http.StatusOK)
}

func (s *eventStream) Write(stream string, data []byte) error {
	if err := s.encoder.Encode(ExecEvent{Stream: stream, Data: string(data)}); err != nil {
		return err
	}
	s.flusher.Flush()
	return nil
}

func (s *eventStream) Exited(code int) error { return s.Write("exit", []byte(strconv.Itoa(code))) }

func writeRunningEnvironmentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, environment.ErrNotFound):
		writeError(w, http.StatusNotFound, "environment not found")
	case errors.Is(err, environment.ErrNotRunning):
		writeError(w, http.StatusConflict, "environment is not running")
	default:
		writeError(w, http.StatusInternalServerError, "failed to get environment")
	}
}

func writeStartExecError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, environment.ErrNotRunning):
		writeError(w, http.StatusConflict, "environment is not running")
	case errors.Is(err, execution.ErrCommandRequired):
		writeError(w, http.StatusBadRequest, "command is required")
	default:
		writeError(w, http.StatusInternalServerError, "exec failed")
	}
}
