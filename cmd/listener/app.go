package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"

	"github.com/ChetanThapliyal/dirty-pages/internal/wire"
)

// The default runner group always has this id.
const defaultRunnerGroupID = 1

type options struct {
	concurrency    int           // runner requests in flight
	requestTimeout time.Duration // each runner request and acknowledgement
	startTimeout   time.Duration // each request made while starting
	retryMin       time.Duration // first wait after a session conflict
	retryMax       time.Duration // longest wait between retries
	conflictLimit  time.Duration // how long a session conflict is retried
	closeTimeout   time.Duration // closing the message session
	stopTimeout    time.Duration // waiting for work to end when stopping
}

var defaultOptions = options{
	concurrency:    4,
	requestTimeout: 30 * time.Second,
	startTimeout:   time.Minute,
	retryMin:       2 * time.Second,
	retryMax:       5 * time.Second,
	conflictLimit:  5 * time.Minute,
	closeTimeout:   5 * time.Second,
	stopTimeout:    10 * time.Second,
}

type app struct {
	gh     github
	name   string // of the scale set
	owner  string // of the message session
	opts   options
	logger *slog.Logger
	out    *output

	ready      chan struct{} // closed once scaleSetID is set
	scaleSetID int
	capacity   chan struct{} // closed by the first capacity line
	slots      chan struct{}
	requests   sync.WaitGroup
	// The last request for each runner name, so that a remove_runner cannot
	// overtake the new_runner before it. Used only by the dispatching goroutine.
	last map[string]<-chan struct{}

	mu       sync.Mutex
	max      int
	listener *listener.Listener
}

// run serves until stdin ends or ctx is cancelled, and returns the exit code.
func run(ctx context.Context, stdin io.Reader, stdout io.Writer, logger *slog.Logger, gh github, name, owner string, opts options) int {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	a := &app{
		gh:       gh,
		name:     name,
		owner:    owner,
		opts:     opts,
		logger:   logger,
		ready:    make(chan struct{}),
		capacity: make(chan struct{}),
		slots:    make(chan struct{}, opts.concurrency),
		last:     map[string]<-chan struct{}{},
	}
	a.out = newOutput(stdout, logger, cancel)

	commands := make(chan wire.Command)
	go readCommands(ctx, stdin, commands, logger)

	served := make(chan error, 1)
	go func() { served <- a.serve(ctx) }()

	var err error
	finished := false
loop:
	for {
		select {
		case cmd, ok := <-commands:
			if !ok {
				logger.Info("standard input closed")
				break loop
			}
			a.dispatch(ctx, cmd)
		case err = <-served:
			finished = true
			break loop
		case <-ctx.Done():
			break loop
		}
	}

	// An error that arrives after a stop was asked for is only its echo.
	fatal := finished && ctx.Err() == nil
	cancel()

	deadline := time.After(opts.stopTimeout)
	if !finished {
		select {
		case <-served:
		case <-deadline:
			logger.Warn("the message session did not end in time")
		}
	}
	answered := make(chan struct{})
	go func() { a.requests.Wait(); close(answered) }()
	select {
	case <-answered:
	case <-deadline:
		logger.Warn("runner requests did not end in time")
	}
	a.out.close(opts.closeTimeout)

	if fatal {
		logger.Error("stopped by an error", "error", reason(err))
		return 1
	}
	logger.Info("stopped")
	return 0
}

func (a *app) dispatch(ctx context.Context, cmd wire.Command) {
	switch cmd.Type {
	case "capacity":
		if cmd.Max == nil || *cmd.Max < 0 || *cmd.Max > math.MaxInt32 {
			a.logger.Warn("ignored a capacity line without a usable max")
			return
		}
		a.setCapacity(*cmd.Max)
	case "new_runner":
		a.request(cmd.Name, func() { a.newRunner(ctx, cmd.Name) })
	case "remove_runner":
		a.request(cmd.Name, func() { a.removeRunner(ctx, cmd.Name) })
	default:
		a.logger.Warn("ignored an unknown command", "type", truncate(cmd.Type, 64))
	}
}

// request runs fn beside the long poll, after earlier requests for name.
func (a *app) request(name string, fn func()) {
	prev := a.last[name]
	done := make(chan struct{})
	a.last[name] = done
	a.requests.Add(1)
	go func() {
		defer a.requests.Done()
		defer close(done)
		if prev != nil {
			<-prev
		}
		fn()
	}()
}

// call runs one GitHub request once the scale set is known and a slot is free.
func (a *app) call(ctx context.Context, name string, fn func(context.Context) error) error {
	if name == "" {
		return errors.New("the command has no name")
	}
	stopping := errors.New("the listener is stopping")
	select {
	case <-a.ready:
	case <-ctx.Done():
		return stopping
	}
	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	case <-ctx.Done():
		return stopping
	}
	if ctx.Err() != nil {
		return stopping
	}

	requestCtx, cancel := context.WithTimeout(ctx, a.opts.requestTimeout)
	defer cancel()
	err := fn(requestCtx)
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return stopping
	case errors.Is(requestCtx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("timed out after %s", a.opts.requestTimeout)
	}
	return err
}

func (a *app) newRunner(ctx context.Context, name string) {
	var jit wire.Secret
	err := a.call(ctx, name, func(ctx context.Context) error {
		config, err := a.gh.GenerateJitRunnerConfig(ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: name}, a.scaleSetID)
		if err != nil {
			return err
		}
		if config == nil || config.EncodedJITConfig == "" {
			return errors.New("GitHub returned an empty runner configuration")
		}
		jit = wire.NewSecret(config.EncodedJITConfig)
		return nil
	})
	if err != nil {
		a.logger.Warn("new_runner failed", "name", name, "error", reason(err))
		a.out.send(wire.RunnerFailed{Type: "runner_failed", Name: name, Error: reason(err)})
		return
	}
	a.out.sendRunner(wire.Runner{Name: name, JIT: jit})
}

func (a *app) removeRunner(ctx context.Context, name string) {
	err := a.call(ctx, name, func(ctx context.Context) error {
		runner, err := a.gh.GetRunnerByName(ctx, name)
		if err == nil && runner != nil {
			err = a.gh.RemoveRunner(ctx, int64(runner.ID))
			// Deleted meanwhile is as good as removed. A 404 from the lookup is
			// not: a runner that does not exist is an empty list there.
			if errors.Is(err, scaleset.NotFoundError) {
				return nil
			}
		}
		if errors.Is(err, scaleset.RunnerNotFoundError) {
			return nil
		}
		return err
	})
	answer := wire.RunnerRemoved{Type: "runner_removed", Name: name, Removed: err == nil}
	if err != nil {
		answer.Error = reason(err)
		if errors.Is(err, scaleset.JobStillRunningError) {
			answer.Error = "the runner is running a job"
		}
		a.logger.Warn("remove_runner failed", "name", name, "error", answer.Error)
	}
	a.out.send(answer)
}

func (a *app) setCapacity(max int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.max = max
	if a.listener != nil {
		a.listener.SetMaxRunners(max) // used from the next poll on
	}
	select {
	case <-a.capacity:
	default:
		close(a.capacity)
	}
}

// serve connects to GitHub and handles messages until ctx ends or a request
// fails. It returns only after the session is closed.
func (a *app) serve(ctx context.Context) error {
	set, err := a.scaleSet(ctx)
	if err != nil {
		return fmt.Errorf("scale set %q: %w", a.name, err)
	}
	a.scaleSetID = set.ID
	close(a.ready)
	a.out.send(wire.Ready{Type: "ready", ScaleSetID: set.ID, Name: a.name})

	select {
	case <-a.capacity:
	case <-ctx.Done():
		return ctx.Err()
	}

	s, err := a.openSession(ctx)
	if err != nil {
		return fmt.Errorf("message session: %w", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), a.opts.closeTimeout)
		defer cancel()
		if err := s.Close(closeCtx); err != nil {
			a.logger.Warn("cannot close the message session", "error", reason(err))
		}
	}()

	client := boundedClient{s, a.opts.requestTimeout}
	l, err := a.newListener(client)
	if err != nil {
		return err
	}
	return l.Run(ctx, &scaler{client: client, out: a.out, logger: a.logger})
}

func (a *app) newListener(client listener.Client) (*listener.Listener, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	l, err := listener.New(client, listener.Config{ScaleSetID: a.scaleSetID, MaxRunners: a.max})
	a.listener = l
	return l, err
}

// scaleSet finds or creates the scale set, with runner self-update disabled.
func (a *app) scaleSet(ctx context.Context) (*scaleset.RunnerScaleSet, error) {
	ctx, cancel := context.WithTimeout(ctx, a.opts.startTimeout)
	defer cancel()

	set, err := a.gh.GetRunnerScaleSet(ctx, defaultRunnerGroupID, a.name)
	if err != nil {
		return nil, fmt.Errorf("look up: %w", err)
	}
	if set == nil {
		a.logger.Info("creating the scale set", "name", a.name)
		set, err = a.gh.CreateRunnerScaleSet(ctx, &scaleset.RunnerScaleSet{
			Name:          a.name,
			RunnerGroupID: defaultRunnerGroupID,
			RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true},
		})
		if err != nil {
			return nil, fmt.Errorf("create: %w", err)
		}
		return set, nil
	}
	if !set.RunnerSetting.DisableUpdate {
		change := *set
		change.RunnerSetting.DisableUpdate = true
		change.Statistics = nil
		if _, err := a.gh.UpdateRunnerScaleSet(ctx, set.ID, &change); err != nil {
			return nil, fmt.Errorf("disable runner self-update: %w", err)
		}
	}
	return set, nil
}

// openSession retries while GitHub still holds an earlier session open.
func (a *app) openSession(ctx context.Context) (session, error) {
	giveUp := time.Now().Add(a.opts.conflictLimit)
	wait := a.opts.retryMin
	for {
		attempt, cancel := context.WithTimeout(ctx, a.opts.startTimeout)
		s, err := a.gh.openSession(attempt, a.scaleSetID, a.owner)
		cancel()
		if err == nil || !isSessionConflict(err) || time.Now().Add(wait).After(giveUp) {
			return s, err
		}
		a.logger.Warn("another message session is still open; retrying", "wait", wait, "error", reason(err))
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		wait = min(2*wait, a.opts.retryMax)
	}
}

func isSessionConflict(err error) bool {
	return errors.Is(err, scaleset.ConflictError) || strings.Contains(err.Error(), "SessionConflict")
}

// boundedClient limits the requests the library makes without a deadline of
// their own. The long poll has the library's.
type boundedClient struct {
	session
	timeout time.Duration
}

func (c boundedClient) DeleteMessage(ctx context.Context, id int) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	return c.session.DeleteMessage(ctx, id)
}

func (c boundedClient) AcquireJobs(ctx context.Context, ids []int64) ([]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	return c.session.AcquireJobs(ctx, ids)
}
