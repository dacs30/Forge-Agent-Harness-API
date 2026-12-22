package domain

type ExecRequest struct {
	Command        []string `json:"command"`
	WorkingDir     string   `json:"working_dir"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	CaptureOutput  bool     `json:"capture_output"`
}

type ExecEvent struct {
	Stream string `json:"stream"` // "stdout", "stderr", "exit"
	Data   string `json:"data"`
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
