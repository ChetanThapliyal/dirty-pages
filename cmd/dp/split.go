package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ChetanThapliyal/dirty-pages/internal/wire"
)

const socketPath = "/run/dp/agent.sock"

// Variables that are secrets of the job, or name files a copy cannot use.
var withheld = []string{"GITHUB_TOKEN", "GITHUB_ENV", "GITHUB_OUTPUT", "GITHUB_PATH", "GITHUB_STATE", "GITHUB_STEP_SUMMARY"}

func environment(all, allowed []string) map[string]string {
	env := map[string]string{}
	for _, entry := range all {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		secret := strings.HasPrefix(name, "ACTIONS_") || slices.Contains(withheld, name)
		if !secret || slices.Contains(allowed, name) {
			env[name] = value
		}
	}
	return env
}

func split(args []string, socket string, environ []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("dp split", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	copies := flags.Int("copies", 2, "")
	timeout := flags.Duration("timeout", time.Hour, "")
	var allowed []string
	flags.Func("env", "", func(name string) error { allowed = append(allowed, name); return nil })
	err := flags.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, usage)
		return 0
	case err == nil && *copies < 1:
		err = errors.New("--copies must be at least 1")
	case err == nil && *timeout < time.Second:
		err = errors.New("--timeout must be at least 1s")
	case err == nil && flags.NArg() == 0:
		err = errors.New("there is no command to run")
	}
	if err != nil {
		fmt.Fprintf(stderr, "dp split: %v\n\n%s", err, usage)
		return 2
	}

	none := func(why any) int {
		fmt.Fprintf(stderr, "dp: no split was made: %v\n", why)
		return 3
	}
	cwd, err := os.Getwd()
	if err != nil {
		return none(err)
	}
	line, err := wire.Line(wire.Split{
		Type: "split", Copies: *copies, Command: flags.Args(), Cwd: cwd,
		Env: environment(environ, allowed), Timeout: int(timeout.Seconds()),
	})
	if err != nil {
		return none(err)
	}
	if len(line) > wire.MaxLine-1024 { // the agent adds a little
		return none("the command and the environment are too large together")
	}
	conn, err := net.Dial("unix", socket)
	if err != nil {
		return none("this machine has no Dirty Pages agent, or is itself a copy")
	}
	defer conn.Close()
	if _, err := conn.Write(line); err != nil {
		return none(err)
	}
	return follow(conn, *copies, stdout, stderr)
}

// follow shows what the copies do until the split is over.
func follow(events io.Reader, copies int, stdout, stderr io.Writer) int {
	show := newPrinter(stdout, stderr)
	started := false
	passed := 0
	in := bufio.NewReaderSize(events, 64*1024)
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			show.flushAll()
			if !started {
				fmt.Fprintln(stderr, "dp: no split was made: the controller went away")
				return 3
			}
			fmt.Fprintln(stderr, "dp: lost touch with the copies: the controller went away")
			return 1
		}
		var e wire.Event
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		switch e.Type {
		case "refused":
			fmt.Fprintf(stderr, "dp: no split was made: %s\n", e.Error)
			return 3
		case "started":
			started = true
			fmt.Fprintf(stdout, "dp: split into %d copies; this job stood still for %s\n", copies, seconds(e.Ms))
		case "output":
			show.write(e.Copy, e.Stream, e.Data)
		case "copy_done":
			show.flush(e.Copy)
			if e.Outcome == "passed" {
				passed++
			}
			fmt.Fprintf(stdout, "dp: copy %d %s\n", e.Copy, describe(e))
		case "split_done":
			show.flushAll()
			fmt.Fprintf(stdout, "dp: %d of %d copies passed\n", passed, copies)
			// Both must say so: the count here, and the controller's word.
			if e.Outcome == "passed" && passed == copies {
				return 0
			}
			return 1
		}
	}
}

func describe(e wire.Event) string {
	what := strings.ReplaceAll(e.Outcome, "_", " ")
	if e.Outcome == "failed" {
		what = fmt.Sprintf("failed with exit code %d", e.Code)
	}
	what += " after " + seconds(e.Ms)
	if e.Error != "" {
		what += ": " + e.Error
	}
	return what
}

func seconds(ms int64) string { return fmt.Sprintf("%.1f s", float64(ms)/1000) }

// printer puts the copy's number before each line. A line is shown once it is
// whole, so that lines of different copies do not mix.
type printer struct {
	to   map[string]io.Writer
	held map[source][]byte
}

type source struct {
	copy   int
	stream string
}

const longestHeld = 64 * 1024

func newPrinter(stdout, stderr io.Writer) *printer {
	return &printer{to: map[string]io.Writer{"out": stdout, "err": stderr}, held: map[source][]byte{}}
}

func (p *printer) write(copy int, stream string, data []byte) {
	if p.to[stream] == nil {
		return
	}
	from := source{copy, stream}
	held := append(p.held[from], data...)
	for {
		end := bytes.IndexByte(held, '\n')
		if end < 0 {
			break
		}
		p.line(from, held[:end])
		held = held[end+1:]
	}
	if len(held) > longestHeld {
		p.line(from, held)
		held = nil
	}
	p.held[from] = bytes.Clone(held)
}

func (p *printer) line(from source, line []byte) {
	fmt.Fprintf(p.to[from.stream], "[%d] %s\n", from.copy, line)
}

func (p *printer) flush(copy int) {
	for _, stream := range []string{"out", "err"} {
		from := source{copy, stream}
		if len(p.held[from]) > 0 {
			p.line(from, p.held[from])
		}
		delete(p.held, from)
	}
}

func (p *printer) flushAll() {
	var copies []int
	for from := range p.held {
		copies = append(copies, from.copy)
	}
	slices.Sort(copies)
	for _, copy := range slices.Compact(copies) {
		p.flush(copy)
	}
}
