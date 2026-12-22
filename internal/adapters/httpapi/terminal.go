package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"

	"haas/internal/environment"
	"haas/internal/execution"
	"haas/internal/platform/auth"
)

const (
	// wsMaxMessageBytes caps incoming WebSocket frame size. Input frames
	// (keystrokes, resize events) are tiny JSON objects; 32 KB is generous.
	// Frames exceeding this limit cause gorilla to close the connection with 1009.
	wsMaxMessageBytes = 32 * 1024

	// wsPongWait is how long the server waits for a pong before declaring the
	// client dead and closing the connection.
	wsPongWait = 60 * time.Second

	// wsPingInterval is how often the server sends a ping. Must be less than
	// wsPongWait so the client has time to reply before the deadline fires.
	wsPingInterval = (wsPongWait * 9) / 10 // 54 s

	// wsWriteWait is the per-write deadline. A stuck or slow client will be
	// disconnected after this many seconds rather than blocking indefinitely.
	wsWriteWait = 10 * time.Second
)

var upgrader = websocket.Upgrader{
	// Allow all origins — callers are authenticated via Bearer token, not origin.
	CheckOrigin: func(r *http.Request) bool { return true },
}

// WSInputMessage is sent from the client to the server over a WebSocket exec session.
type WSInputMessage struct {
	Type string `json:"type"`           // "input" or "resize"
	Data string `json:"data,omitempty"` // raw bytes to write to stdin (type=input)
	Cols uint   `json:"cols,omitempty"` // terminal width  (type=resize)
	Rows uint   `json:"rows,omitempty"` // terminal height (type=resize)
}

// WSOutputMessage is sent from the server to the client over a WebSocket exec session.
type WSOutputMessage struct {
	Stream string `json:"stream"` // "output", "exit", or "error"
	Data   string `json:"data"`
}

type TerminalHandler struct {
	envs    *environment.Service
	service *execution.Service
	logger  *slog.Logger
}

func NewTerminalHandler(envs *environment.Service, svc *execution.Service, l *slog.Logger) *TerminalHandler {
	return &TerminalHandler{envs: envs, service: svc, logger: l}
}

// Open upgrades the connection to WebSocket and runs an interactive TTY session
// inside the environment. The command defaults to ["bash"] when not specified.
// GET /v1/environments/{id}/exec/ws
//
// Query parameters:
//
//	cmd         — command argument (repeatable, e.g. ?cmd=bash or ?cmd=python3&cmd=script.py)
//	working_dir — working directory inside the container
//
// Client → Server messages (JSON):
//
//	{"type":"input",  "data":"ls -la\n"}
//	{"type":"resize", "cols":120, "rows":40}
//
// Server → Client messages (JSON):
//
//	{"stream":"output", "data":"..."}   — merged stdout/stderr (TTY mode)
//	{"stream":"exit",   "data":"0"}     — process exited; data is the exit code string
//	{"stream":"error",  "data":"..."}   — internal error before the process started
func (h *TerminalHandler) Open(w http.ResponseWriter, r *http.Request) {
	env, err := h.envs.Running(r.Context(), chi.URLParam(r, "id"), auth.UserIDFromContext(r.Context()))
	if err != nil {
		writeRunningEnvironmentError(w, err)
		return
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		h.logger.Error("websocket upgrade failed", "error", err, "env_id", env.ID)
		return // upgrader already wrote the HTTP error
	}
	client := newWSClient(conn)
	defer client.Close()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go client.ping(ctx)

	query := r.URL.Query()
	req := execution.Request{Command: query["cmd"], WorkingDir: query.Get("working_dir")}
	if err := h.service.RunTerminal(ctx, env, req, client); err != nil {
		_ = client.send(WSOutputMessage{Stream: "error", Data: "failed to start session"})
	}
}

// wsClient is a terminal client connected by WebSocket.
type wsClient struct {
	conn *websocket.Conn
	mu   sync.Mutex // gorilla requires a single writer
}

// newWSClient caps incoming frames and sets a read deadline that each pong
// extends, so that neither huge frames nor silent clients hold resources.
func newWSClient(conn *websocket.Conn) *wsClient {
	conn.SetReadLimit(wsMaxMessageBytes)
	conn.SetReadDeadline(time.Now().Add(wsPongWait)) //nolint:errcheck
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(wsPongWait))
	})
	return &wsClient{conn: conn}
}

// ping keeps connections open that are idle but alive.
func (c *wsClient) ping(ctx context.Context) {
	ticker := time.NewTicker(wsPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// WriteControl is safe to call concurrently with WriteMessage.
			if err := c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(wsWriteWait)); err != nil {
				c.Close()
				return
			}
		}
	}
}

// Receive skips messages that it does not understand.
func (c *wsClient) Receive() (execution.Input, error) {
	for {
		_, raw, err := c.conn.ReadMessage()
		if err != nil {
			return execution.Input{}, err
		}
		var msg WSInputMessage
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "input":
			return execution.Input{Data: []byte(msg.Data)}, nil
		case "resize":
			return execution.Input{Cols: msg.Cols, Rows: msg.Rows}, nil
		}
	}
}

func (c *wsClient) Write(output []byte) error {
	return c.send(WSOutputMessage{Stream: "output", Data: string(output)})
}

func (c *wsClient) Exited(code int) error {
	return c.send(WSOutputMessage{Stream: "exit", Data: strconv.Itoa(code)})
}

func (c *wsClient) Close() error { return c.conn.Close() }

// send writes a message with a deadline, so that a slow or stuck client cannot
// block forever.
func (c *wsClient) send(msg WSOutputMessage) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.conn.SetWriteDeadline(time.Now().Add(wsWriteWait)) //nolint:errcheck
	return c.conn.WriteMessage(websocket.TextMessage, data)
}
