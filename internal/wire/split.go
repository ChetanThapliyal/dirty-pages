package wire

import "encoding/json"

// Split asks for copies of the job VM (docs/protocol.md, section 2). `dp split`
// leaves ID, PID and User empty; the agent fills them in from what the kernel
// says about the caller.
type Split struct {
	Type    string            `json:"type"`
	ID      string            `json:"id,omitempty"`
	PID     int               `json:"pid,omitempty"`
	User    string            `json:"user,omitempty"`
	Copies  int               `json:"copies"`
	Command []string          `json:"command"`
	Cwd     string            `json:"cwd"`
	Env     map[string]string `json:"env"`
	Timeout int               `json:"timeout"` // seconds
	Files   []string          `json:"files,omitempty"`
}

// Event is a line about a split, from the controller to `dp split`.
type Event struct {
	Type    string `json:"type"`
	ID      string `json:"id,omitempty"`
	Error   string `json:"error,omitempty"`
	Ms      int64  `json:"ms,omitempty"`
	Copy    int    `json:"copy,omitempty"`
	Stream  string `json:"stream,omitempty"`
	Data    []byte `json:"data,omitempty"` // base64 in JSON
	Outcome string `json:"outcome,omitempty"`
	Code    int    `json:"code,omitempty"`
}

// Line is v as one line of JSON with its newline.
func Line(v any) ([]byte, error) {
	line, err := json.Marshal(v)
	return append(line, '\n'), err
}
