// Package wire holds the JSON lines spoken between the listener and the
// controller (docs/protocol.md, section 1).
package wire

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
)

// MaxLine is the longest line either side may send, newline not counted.
const MaxLine = 256 * 1024

// Command is a line from the controller.
type Command struct {
	Type string `json:"type"`
	Max  *int   `json:"max"`
	Name string `json:"name"`
}

type Ready struct {
	Type       string `json:"type"`
	ScaleSetID int    `json:"scaleSetId"`
	Name       string `json:"name"`
}

type Demand struct {
	Type     string `json:"type"`
	Assigned int    `json:"assigned"`
}

type RunnerFailed struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Error string `json:"error"`
}

type RunnerRemoved struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Removed bool   `json:"removed"`
	Error   string `json:"error,omitempty"`
}

type JobStarted struct {
	Type       string `json:"type"`
	Name       string `json:"name"`
	JobID      string `json:"jobId"`
	Repository string `json:"repository"`
	RunID      int64  `json:"runId"`
	Job        string `json:"job"`
}

type JobCompleted struct {
	Type   string `json:"type"`
	Name   string `json:"name"`
	JobID  string `json:"jobId"`
	Result string `json:"result"`
}

const redacted = "[redacted]"

// Secret is a value that must reach only the "jit" field of a runner line.
// The value sits behind a func so that reflection, for example fmt printing a
// struct with an unexported Secret field, finds only an address.
type Secret struct{ reveal func() string }

func NewSecret(value string) Secret { return Secret{func() string { return value }} }

func (Secret) String() string               { return redacted }
func (Secret) GoString() string             { return redacted }
func (Secret) LogValue() slog.Value         { return slog.StringValue(redacted) }
func (Secret) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, redacted) }
func (Secret) MarshalJSON() ([]byte, error) { return json.Marshal(redacted) }

// Runner answers new_runner. Marshalling it redacts JIT; only Line reveals it.
type Runner struct {
	Name string
	JIT  Secret
}

// Line is the runner line, the one place where the secret is written out.
func (r Runner) Line() ([]byte, error) {
	var jit string
	if r.JIT.reveal != nil {
		jit = r.JIT.reveal()
	}
	return json.Marshal(struct {
		Type string `json:"type"`
		Name string `json:"name"`
		JIT  string `json:"jit"`
	}{"runner", r.Name, jit})
}
