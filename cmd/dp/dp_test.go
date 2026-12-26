package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/ChetanThapliyal/dirty-pages/internal/wire"
)

// world is an agent on a socket, with the test as its controller.
type world struct {
	t      *testing.T
	socket string
	to     *io.PipeWriter
	from   *bufio.Reader
}

func newWorld(t *testing.T) *world {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ended := make(chan error, 1)
	go func() { ended <- newAgent(outW).serve(l, inR) }()
	t.Cleanup(func() {
		_ = inW.Close()
		if err := <-ended; err != nil {
			t.Error(err)
		}
		_ = l.Close()
		_ = outR.Close()
	})
	return &world{t, socket, inW, bufio.NewReader(outR)}
}

func (w *world) send(events ...wire.Event) {
	w.t.Helper()
	for _, e := range events {
		line, _ := wire.Line(e)
		if _, err := w.to.Write(line); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *world) read(into any) {
	w.t.Helper()
	line, err := w.from.ReadBytes('\n')
	if err == nil {
		err = json.Unmarshal(line, into)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

type result struct {
	code     int
	out, err string
}

func (w *world) split(environ []string, args ...string) <-chan result {
	done := make(chan result, 1)
	go func() {
		var out, err bytes.Buffer
		code := split(args, w.socket, environ, &out, &err)
		done <- result{code, out.String(), err.String()}
	}()
	return done
}

func TestSplit(t *testing.T) {
	w := newWorld(t)
	done := w.split([]string{"PATH=/bin", "A=b=c", "GITHUB_TOKEN=x", "GITHUB_SHA=1", "ACTIONS_RUNTIME_TOKEN=x", "ACTIONS_OK=1"},
		"--copies", "2", "--timeout", "90s", "--env", "ACTIONS_OK", "--", "./t.sh", "--shard", "{index}/{total}")
	var got wire.Split
	w.read(&got)

	me, _ := user.Current()
	if got.PID != os.Getpid() || got.User != me.Username {
		t.Errorf("caller: %d %s", got.PID, got.User)
	}
	if want := map[string]string{"PATH": "/bin", "A": "b=c", "GITHUB_SHA": "1", "ACTIONS_OK": "1"}; !reflect.DeepEqual(got.Env, want) {
		t.Errorf("environment: %v", got.Env)
	}
	if got.Copies != 2 || got.Timeout != 90 || strings.Join(got.Command, " ") != "./t.sh --shard {index}/{total}" || got.Cwd == "" {
		t.Errorf("request: %+v", got)
	}

	w.send(
		wire.Event{Type: "started", ID: got.ID, Ms: 420},
		wire.Event{Type: "output", ID: got.ID, Copy: 1, Stream: "out", Data: []byte("one\ntw")},
		wire.Event{Type: "output", ID: got.ID, Copy: 2, Stream: "out", Data: []byte("other\n")},
		wire.Event{Type: "output", ID: got.ID, Copy: 1, Stream: "out", Data: []byte("o\nlast")},
		wire.Event{Type: "copy_done", ID: got.ID, Copy: 1, Outcome: "passed", Ms: 1000},
		wire.Event{Type: "copy_done", ID: got.ID, Copy: 2, Outcome: "passed", Ms: 1500},
		wire.Event{Type: "split_done", ID: got.ID, Outcome: "passed"},
	)
	want := "dp: split into 2 copies; this job stood still for 0.4 s\n[1] one\n[2] other\n[1] two\n[1] last\n" +
		"dp: copy 1 passed after 1.0 s\ndp: copy 2 passed after 1.5 s\ndp: 2 of 2 copies passed\n"
	if r := <-done; r.code != 0 || r.out != want {
		t.Errorf("%d %q", r.code, r.out)
	}
}

func TestExitCodes(t *testing.T) {
	const id = "ID"
	done := func(copy int, outcome string, code int) wire.Event {
		return wire.Event{Type: "copy_done", ID: id, Copy: copy, Outcome: outcome, Code: code}
	}
	started, end := wire.Event{Type: "started", ID: id}, func(outcome string) wire.Event { return wire.Event{Type: "split_done", ID: id, Outcome: outcome} }
	for name, c := range map[string]struct {
		events []wire.Event
		code   int
		says   string
	}{
		"one failed":            {[]wire.Event{started, done(1, "passed", 0), done(2, "failed", 7), end("failed")}, 1, "copy 2 failed with exit code 7"},
		"one lost":              {[]wire.Event{started, done(1, "passed", 0), done(2, "lost", 0), end("failed")}, 1, "copy 2 lost"},
		"one not accounted for": {[]wire.Event{started, done(1, "passed", 0), end("passed")}, 1, "1 of 2 copies passed"},
		"refused":               {[]wire.Event{{Type: "refused", ID: id, Error: "no room"}}, 3, "no split was made: no room"},
		"controller restarted":  {[]wire.Event{started, {Type: "reset"}}, 1, "lost touch"},
		"restarted before":      {[]wire.Event{{Type: "reset"}}, 3, "no split was made"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			result := w.split(nil, "--copies", "2", "--", "true")
			var got wire.Split
			w.read(&got)
			go func() { _, _ = io.Copy(io.Discard, w.from) }()
			for _, e := range c.events {
				if e.ID != "" {
					e.ID = got.ID
				}
				w.send(e)
			}
			if r := <-result; r.code != c.code || !strings.Contains(r.out+r.err, c.says) {
				t.Errorf("%d %q %q", r.code, r.out, r.err)
			}
		})
	}
}

func TestWrongArguments(t *testing.T) {
	for _, args := range [][]string{{}, {"--copies", "0", "x"}, {"--copies", "x", "y"}, {"--copies", "2"}, {"--timeout", "1ms", "x"}, {"--wat", "x"}} {
		var out, err bytes.Buffer
		if code := split(args, "/nowhere", nil, &out, &err); code != 2 {
			t.Errorf("%q: %d", args, code)
		}
	}
	var out, err bytes.Buffer
	if code := split([]string{"x"}, "/nowhere", nil, &out, &err); code != 3 || !strings.Contains(err.String(), "agent") {
		t.Errorf("without an agent: %d %s", code, err.String())
	}
	if code := split([]string{"x"}, "/nowhere", []string{"BIG=" + strings.Repeat("x", wire.MaxLine)}, &out, &err); code != 3 {
		t.Errorf("a large environment: %d", code)
	}
}

func TestCallerGoneIsACancel(t *testing.T) {
	w := newWorld(t)
	conn, err := net.Dial("unix", w.socket)
	if err != nil {
		t.Fatal(err)
	}
	line, _ := wire.Line(wire.Split{Type: "split", Copies: 1, Command: []string{"x"}})
	_, _ = conn.Write(line)
	var request wire.Split
	w.read(&request)
	_ = conn.Close()
	var e wire.Event
	w.read(&e)
	if e.Type != "cancel" || e.ID != request.ID {
		t.Errorf("%+v", e)
	}
	w.send(wire.Event{Type: "output", ID: request.ID, Data: []byte("late")}) // for nobody: no harm
	go w.send(wire.Event{Type: "reset"})
	w.read(&e)
	if e.Type != "hello" {
		t.Errorf("%+v", e)
	}
}

func TestSplitsDoNotMix(t *testing.T) {
	w := newWorld(t)
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		done := w.split(nil, "--copies", "1", "--", "x")
		var got wire.Split
		w.read(&got)
		go func() {
			defer wg.Done()
			w.send(wire.Event{Type: "started", ID: got.ID},
				wire.Event{Type: "output", ID: got.ID, Copy: 1, Stream: "out", Data: []byte(got.ID)},
				wire.Event{Type: "copy_done", ID: got.ID, Copy: 1, Outcome: "passed"}, wire.Event{Type: "split_done", ID: got.ID, Outcome: "passed"})
			if r := <-done; r.code != 0 || strings.Count(r.out, "[1]") != 1 || !strings.Contains(r.out, got.ID) {
				t.Errorf("%+v", r)
			}
		}()
	}
	wg.Wait()
}

func TestParseStat(t *testing.T) {
	name, parent, state, err := parseStat("12 (a (b) c) S 7 12 12 0 -1")
	if name != "a (b) c" || parent != 7 || state != "S" || err != nil {
		t.Error(name, parent, state, err)
	}
	if _, _, _, err := parseStat("12"); err == nil {
		t.Error("no error")
	}
}

func TestChainNeedsTheRunner(t *testing.T) {
	// The numbers and parents of a job's processes. 50 is a program some step left behind.
	table := map[int]struct {
		name   string
		parent int
	}{10: {"run.sh", 1}, 20: {"Runner.Listener", 10}, 30: {"Runner.Worker", 20}, 40: {"bash", 30}, 41: {"dp", 40}, 50: {"bash", 1}, 51: {"dp", 50}}
	look := func(pid int) (string, int, string, error) {
		p, ok := table[pid]
		if !ok {
			return "", 0, "", os.ErrNotExist
		}
		return p.name, p.parent, "S", nil
	}
	if pids, err := chain(41, look); err != nil || !reflect.DeepEqual(pids, []int{41, 40, 30, 20, 10}) {
		t.Error(pids, err)
	}
	if _, err := chain(51, look); err == nil || !strings.Contains(err.Error(), "GitHub's runner") {
		t.Error(err)
	}
	if _, err := chain(99, look); err == nil {
		t.Error("a process that does not exist")
	}
}
