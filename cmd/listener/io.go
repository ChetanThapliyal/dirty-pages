package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/ChetanThapliyal/dirty-pages/internal/wire"
)

// output is the only writer of standard output.
type output struct {
	lines  chan []byte
	stop   chan struct{}
	done   chan struct{}
	logger *slog.Logger
}

// newOutput starts the writer. failed is called once if w stops accepting lines.
func newOutput(w io.Writer, logger *slog.Logger, failed func()) *output {
	o := &output{
		lines:  make(chan []byte, 64),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
		logger: logger,
	}
	go o.run(w, failed)
	return o
}

func (o *output) run(w io.Writer, failed func()) {
	defer close(o.done)
	write := func(line []byte) bool {
		// One unbuffered Write per line, so there is nothing left to flush.
		if _, err := w.Write(line); err != nil {
			o.logger.Error("cannot write to standard output", "error", err)
			failed()
			return false
		}
		return true
	}
	for {
		select {
		case line := <-o.lines:
			if !write(line) {
				return
			}
		case <-o.stop:
			for {
				select {
				case line := <-o.lines:
					if !write(line) {
						return
					}
				default:
					return
				}
			}
		}
	}
}

func (o *output) send(v any) {
	line, err := json.Marshal(v)
	o.sendLine(line, err)
}

func (o *output) sendRunner(r wire.Runner) {
	line, err := r.Line()
	o.sendLine(line, err)
}

func (o *output) sendLine(line []byte, err error) {
	if err != nil || len(line) > wire.MaxLine {
		o.logger.Error("dropped a line that cannot be sent", "bytes", len(line), "error", err)
		return
	}
	select {
	case o.lines <- append(line, '\n'):
	case <-o.done:
	}
}

// close writes what is queued, waiting at most timeout.
func (o *output) close(timeout time.Duration) {
	close(o.stop)
	select {
	case <-o.done:
	case <-time.After(timeout):
		o.logger.Warn("standard output is blocked; giving up")
	}
}

// readCommands sends every command on r to out and closes out at the end of r.
// A bad or oversized line is skipped. Line contents are never logged.
func readCommands(ctx context.Context, r io.Reader, out chan<- wire.Command, logger *slog.Logger) {
	defer close(out)
	br := bufio.NewReaderSize(r, wire.MaxLine+1) // +1 for the newline
	tooLong := false
	for {
		line, err := br.ReadSlice('\n')
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			tooLong = true
			continue
		case tooLong:
			logger.Warn("skipped a line longer than the limit", "limit", wire.MaxLine)
			tooLong = false
		case len(line) > 0:
			var cmd wire.Command
			if jsonErr := json.Unmarshal(line, &cmd); jsonErr != nil {
				logger.Warn("skipped a line that is not a command", "bytes", len(line), "error", jsonErr)
				break
			}
			select {
			case out <- cmd:
			case <-ctx.Done():
				return
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				logger.Warn("cannot read standard input", "error", err)
			}
			return
		}
	}
}
