package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/actions/scaleset"
	"github.com/google/uuid"
)

const secretJIT = "SECRET-JIT-CONFIGURATION"

type fakeGitHub struct {
	existing    *scaleset.RunnerScaleSet
	generate    func(ctx context.Context, name string) (string, error)
	lookup      func(ctx context.Context, name string) (*scaleset.RunnerReference, error)
	remove      func(ctx context.Context, id int64) error
	openErrors  []error // returned by openSession before it succeeds
	sessionUsed *fakeSession

	mu               sync.Mutex
	created, updated *scaleset.RunnerScaleSet
	opened           int
}

func (f *fakeGitHub) GetRunnerScaleSet(context.Context, int, string) (*scaleset.RunnerScaleSet, error) {
	return f.existing, nil
}

func (f *fakeGitHub) CreateRunnerScaleSet(_ context.Context, set *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = set
	made := *set
	made.ID = 7
	return &made, nil
}

func (f *fakeGitHub) UpdateRunnerScaleSet(_ context.Context, _ int, set *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updated = set
	return set, nil
}

func (f *fakeGitHub) GenerateJitRunnerConfig(ctx context.Context, s *scaleset.RunnerScaleSetJitRunnerSetting, _ int) (*scaleset.RunnerScaleSetJitRunnerConfig, error) {
	jit := secretJIT
	if f.generate != nil {
		var err error
		if jit, err = f.generate(ctx, s.Name); err != nil {
			return nil, err
		}
	}
	return &scaleset.RunnerScaleSetJitRunnerConfig{EncodedJITConfig: jit}, nil
}

func (f *fakeGitHub) GetRunnerByName(ctx context.Context, name string) (*scaleset.RunnerReference, error) {
	if f.lookup != nil {
		return f.lookup(ctx, name)
	}
	return &scaleset.RunnerReference{ID: 3, Name: name}, nil
}

func (f *fakeGitHub) RemoveRunner(ctx context.Context, id int64) error {
	if f.remove != nil {
		return f.remove(ctx, id)
	}
	return nil
}

func (f *fakeGitHub) openSession(context.Context, int, string) (session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened++
	if len(f.openErrors) > 0 {
		err := f.openErrors[0]
		f.openErrors = f.openErrors[1:]
		return nil, err
	}
	return f.sessionUsed, nil
}

type poll struct {
	msg *scaleset.RunnerScaleSetMessage
	err error
}

type fakeSession struct {
	polls      chan poll // GetMessage blocks until one is sent
	capacities chan int  // the capacity of each poll

	mu       sync.Mutex
	acquired []int64
	deleted  []int
	closed   int
}

func newFakeSession() *fakeSession {
	return &fakeSession{polls: make(chan poll), capacities: make(chan int, 100)}
}

func (s *fakeSession) GetMessage(ctx context.Context, _, capacity int) (*scaleset.RunnerScaleSetMessage, error) {
	s.capacities <- capacity
	select {
	case p := <-s.polls:
		return p.msg, p.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *fakeSession) DeleteMessage(_ context.Context, id int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleted = append(s.deleted, id)
	return nil
}

func (s *fakeSession) AcquireJobs(_ context.Context, ids []int64) ([]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acquired = append(s.acquired, ids...)
	return ids, nil
}

func (s *fakeSession) Session() scaleset.RunnerScaleSetSession {
	return scaleset.RunnerScaleSetSession{
		SessionID:  uuid.MustParse("11111111-1111-1111-1111-111111111111"),
		Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 2},
	}
}

func (s *fakeSession) Close(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed++
	return nil
}

func (s *fakeSession) closes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type harness struct {
	t       *testing.T
	stdin   *io.PipeWriter
	lines   chan map[string]any
	code    chan int
	cancel  context.CancelFunc
	log     *lockedBuffer
	session *fakeSession
}

func testOptions() options {
	o := defaultOptions
	o.retryMin, o.retryMax = time.Millisecond, 4*time.Millisecond
	return o
}

func startApp(t *testing.T, gh *fakeGitHub, opts options) *harness {
	t.Helper()
	if gh.sessionUsed == nil {
		gh.sessionUsed = newFakeSession()
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	h := &harness{
		t: t, stdin: inW, cancel: cancel, session: gh.sessionUsed,
		lines: make(chan map[string]any, 1000), code: make(chan int, 1), log: &lockedBuffer{},
	}
	logger := slog.New(slog.NewTextHandler(h.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	go func() {
		code := run(ctx, inR, outW, logger, gh, "dp", "test", opts)
		outW.Close()
		h.code <- code
	}()
	go func() {
		defer close(h.lines)
		sc := bufio.NewScanner(outR)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Errorf("not one JSON object per line: %q", sc.Text())
				continue
			}
			h.lines <- m
		}
	}()
	t.Cleanup(func() { cancel(); inW.Close() })
	return h
}

// started is an app past ready, with its first poll blocked.
func started(t *testing.T, gh *fakeGitHub, opts options) *harness {
	t.Helper()
	h := startApp(t, gh, opts)
	h.send(`{"type":"capacity","max":4}`)
	h.expect("ready")
	h.expect("demand")
	h.capacity(4)
	return h
}

func (h *harness) send(line string) {
	h.t.Helper()
	if _, err := io.WriteString(h.stdin, line+"\n"); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) next() map[string]any {
	h.t.Helper()
	select {
	case m, ok := <-h.lines:
		if !ok {
			h.t.Fatalf("output ended; log:\n%s", h.log)
		}
		return m
	case <-time.After(5 * time.Second):
		h.t.Fatalf("no line; log:\n%s", h.log)
		return nil
	}
}

func (h *harness) expect(kind string) map[string]any {
	h.t.Helper()
	m := h.next()
	if m["type"] != kind {
		h.t.Fatalf("got %v, want type %q", m, kind)
	}
	return m
}

func (h *harness) capacity(want int) {
	h.t.Helper()
	select {
	case got := <-h.session.capacities:
		if got != want {
			h.t.Fatalf("polled with capacity %d, want %d", got, want)
		}
	case <-time.After(5 * time.Second):
		h.t.Fatalf("no poll; log:\n%s", h.log)
	}
}

func (h *harness) poll(msg *scaleset.RunnerScaleSetMessage, err error) {
	h.t.Helper()
	select {
	case h.session.polls <- poll{msg, err}:
	case <-time.After(5 * time.Second):
		h.t.Fatal("nothing is polling")
	}
}

// end waits for the exit code and returns the lines not yet read.
func (h *harness) end(want int) []map[string]any {
	h.t.Helper()
	select {
	case got := <-h.code:
		if got != want {
			h.t.Fatalf("exit code %d, want %d; log:\n%s", got, want, h.log)
		}
	case <-time.After(5 * time.Second):
		h.t.Fatalf("did not stop; log:\n%s", h.log)
	}
	var rest []map[string]any
	for m := range h.lines {
		rest = append(rest, m)
	}
	return rest
}
