package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/actions/scaleset"
)

func TestMessagesAndDemandRepeated(t *testing.T) {
	h := started(t, &fakeGitHub{}, testOptions())

	base := scaleset.JobMessageBase{JobID: "j1", OwnerName: "o", RepositoryName: "r", WorkflowRunID: 9, JobDisplayName: "test"}
	h.poll(&scaleset.RunnerScaleSetMessage{
		MessageID:            5,
		Statistics:           &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 3},
		JobAvailableMessages: []*scaleset.JobAvailable{{JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: 11}}, {JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: 12}}},
		JobStartedMessages:   []*scaleset.JobStarted{{RunnerName: "a", JobMessageBase: base}},
		JobCompletedMessages: []*scaleset.JobCompleted{{RunnerName: "a", Result: "succeeded", JobMessageBase: base}, {Result: "canceled"}},
	}, nil)

	got := fmt.Sprint(h.expect("job_started"))
	want := "map[job:test jobId:j1 name:a repository:o/r runId:9 type:job_started]"
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if m := h.expect("job_completed"); m["result"] != "succeeded" || m["name"] != "a" {
		t.Fatal(m)
	}
	if m := h.expect("demand"); m["assigned"] != 3.0 {
		t.Fatal(m)
	}
	h.poll(nil, nil)
	if m := h.expect("demand"); m["assigned"] != 3.0 {
		t.Fatal(m)
	}

	h.stdin.Close()
	h.end(0)
	s := h.session
	s.mu.Lock()
	defer s.mu.Unlock()
	if fmt.Sprint(s.acquired, s.deleted, s.closed) != "[11 12] [5] 1" {
		t.Fatal(s.acquired, s.deleted, s.closed)
	}
}

func TestCapacityWaitedForAndApplied(t *testing.T) {
	h := startApp(t, &fakeGitHub{}, testOptions())
	h.expect("ready")
	select {
	case <-h.session.capacities:
		t.Fatal("polled before capacity")
	case <-time.After(50 * time.Millisecond):
	}
	h.send(`{"type":"capacity","max":0}`)
	h.expect("demand")
	h.capacity(0)
	h.send(`{"type":"capacity","max":6}`)
	h.send(`{"type":"capacity","max":-1}`)
	h.send(`{"type":"capacity"}`)
	h.send(`{"type":"new_runner","name":"sync"}`) // the lines before it are applied once answered
	h.expect("runner")
	h.poll(nil, nil)
	h.capacity(6)
}

func TestScaleSetCreatedOrUpdated(t *testing.T) {
	gh := &fakeGitHub{}
	h := startApp(t, gh, testOptions())
	if m := h.expect("ready"); m["scaleSetId"] != 7.0 || m["name"] != "dp" {
		t.Fatal(m)
	}
	h.stdin.Close()
	h.end(0)
	if gh.created == nil || !gh.created.RunnerSetting.DisableUpdate || gh.created.Name != "dp" || gh.opened != 0 {
		t.Fatal(gh.created, gh.opened)
	}

	gh = &fakeGitHub{existing: &scaleset.RunnerScaleSet{ID: 8, Name: "dp"}}
	h = startApp(t, gh, testOptions())
	h.expect("ready")
	h.stdin.Close()
	h.end(0)
	if gh.created != nil || gh.updated == nil || !gh.updated.RunnerSetting.DisableUpdate {
		t.Fatal(gh.created, gh.updated)
	}
}

func TestRunnerRequestsDoNotWaitForPoll(t *testing.T) {
	h := started(t, &fakeGitHub{}, testOptions())
	h.send(`{"type":"new_runner","name":"a"}`)
	if m := h.expect("runner"); m["name"] != "a" || m["jit"] != secretJIT {
		t.Fatal("wrong runner line")
	}
	h.send(`{"type":"remove_runner","name":"a"}`)
	h.expect("runner_removed")
}

func TestOneAnswerOnErrorAndTimeout(t *testing.T) {
	gh := &fakeGitHub{generate: func(ctx context.Context, name string) (string, error) {
		if name == "slow" {
			<-ctx.Done()
			return "", ctx.Err()
		}
		return "", fmt.Errorf("request https://x.test/p?token=QUERYSECRET failed: %w", scaleset.RunnerExistsError)
	}}
	opts := testOptions()
	opts.requestTimeout = 20 * time.Millisecond
	h := started(t, gh, opts)

	h.send(`{"type":"new_runner","name":"taken"}`)
	m := h.expect("runner_failed")
	if m["name"] != "taken" || !strings.Contains(m["error"].(string), "runner exists") || strings.Contains(m["error"].(string), "QUERYSECRET") {
		t.Fatal(m)
	}
	h.send(`{"type":"new_runner","name":"slow"}`)
	if m := h.expect("runner_failed"); m["name"] != "slow" || !strings.Contains(m["error"].(string), "timed out") {
		t.Fatal(m)
	}
	h.send(`{"type":"new_runner"}`)
	h.expect("runner_failed")
	h.stdin.Close()
	for _, m := range h.end(0) {
		if m["type"] != "demand" {
			t.Fatal("a second answer:", m)
		}
	}
	if strings.Contains(h.log.String(), "QUERYSECRET") {
		t.Fatal("URL query logged")
	}
}

func TestRemoveRunner(t *testing.T) {
	found := func(context.Context, string) (*scaleset.RunnerReference, error) {
		return &scaleset.RunnerReference{ID: 3}, nil
	}
	block := func(ctx context.Context, _ int64) error { <-ctx.Done(); return ctx.Err() }
	fail := func(err error) func(context.Context, int64) error {
		return func(context.Context, int64) error { return fmt.Errorf("request failed: %w", err) }
	}
	for _, c := range []struct {
		name    string
		gh      *fakeGitHub
		removed bool
		reason  string
	}{
		{name: "removed", gh: &fakeGitHub{lookup: found}, removed: true},
		{name: "never existed", removed: true, gh: &fakeGitHub{
			lookup: func(context.Context, string) (*scaleset.RunnerReference, error) { return nil, nil },
			remove: fail(errors.New("must not be called")),
		}},
		{name: "gone meanwhile", gh: &fakeGitHub{remove: fail(scaleset.RunnerNotFoundError)}, removed: true},
		{name: "404 on delete", gh: &fakeGitHub{remove: fail(scaleset.NotFoundError)}, removed: true},
		{name: "404 on lookup", reason: "not found", gh: &fakeGitHub{
			lookup: func(context.Context, string) (*scaleset.RunnerReference, error) { return nil, scaleset.NotFoundError },
		}},
		{name: "busy", gh: &fakeGitHub{remove: fail(scaleset.JobStillRunningError)}, reason: "running a job"},
		{name: "failed", gh: &fakeGitHub{remove: fail(errors.New("boom"))}, reason: "boom"},
		{name: "timeout", gh: &fakeGitHub{remove: block}, reason: "timed out"},
	} {
		t.Run(c.name, func(t *testing.T) {
			opts := testOptions()
			opts.requestTimeout = 20 * time.Millisecond
			h := started(t, c.gh, opts)
			h.send(`{"type":"remove_runner","name":"a"}`)
			m := h.expect("runner_removed")
			reason, _ := m["error"].(string)
			if m["name"] != "a" || m["removed"] != c.removed || !strings.Contains(reason, c.reason) || (c.removed && m["error"] != nil) {
				t.Fatal(m)
			}
			h.stdin.Close()
			if rest := h.end(0); len(rest) != 0 {
				t.Fatal("more lines:", rest)
			}
		})
	}
}

func TestRemoveWaitsForNewRunner(t *testing.T) {
	release := make(chan struct{})
	gh := &fakeGitHub{generate: func(context.Context, string) (string, error) { <-release; return secretJIT, nil }}
	h := started(t, gh, testOptions())
	h.send(`{"type":"new_runner","name":"a"}`)
	h.send(`{"type":"remove_runner","name":"a"}`)
	h.send(`{"type":"remove_runner","name":"other"}`)
	if m := h.expect("runner_removed"); m["name"] != "other" {
		t.Fatal(m)
	}
	close(release)
	h.expect("runner")
	h.expect("runner_removed")
}

func TestStopAnswersAndClosesSession(t *testing.T) {
	for _, how := range []string{"eof", "signal"} {
		t.Run(how, func(t *testing.T) {
			begun := make(chan struct{}, 10)
			gh := &fakeGitHub{generate: func(ctx context.Context, _ string) (string, error) {
				begun <- struct{}{}
				<-ctx.Done()
				return "", ctx.Err()
			}}
			h := started(t, gh, testOptions())
			// More than the slots, so that some are still queued.
			for i := range 6 {
				h.send(fmt.Sprintf(`{"type":"new_runner","name":"r%d"}`, i))
			}
			for range defaultOptions.concurrency {
				<-begun
			}
			h.send(`{"type":"sync"}`)
			if how == "eof" {
				h.stdin.Close()
			} else {
				h.cancel() // what SIGTERM and SIGINT do
			}
			answered := map[any]int{}
			for _, m := range h.end(0) {
				if m["type"] == "runner_failed" {
					answered[m["name"]]++
				}
			}
			// A signal may arrive before the last line is read.
			if how == "eof" && len(answered) != 6 {
				t.Fatal(answered)
			}
			for _, n := range answered {
				if n != 1 {
					t.Fatal(answered)
				}
			}
			if h.session.closes() != 1 {
				t.Fatal("session closes:", h.session.closes())
			}
		})
	}
}

func TestSessionConflictRetried(t *testing.T) {
	conflict := fmt.Errorf("create: %w", scaleset.ConflictError)
	gh := &fakeGitHub{openErrors: []error{conflict, errors.New("TaskAgentSessionConflictException"), conflict}}
	h := started(t, gh, testOptions())
	h.stdin.Close()
	h.end(0)
	if gh.opened != 4 || strings.Count(h.log.String(), "still open") != 3 {
		t.Fatal(gh.opened, h.log)
	}
}

func TestFatalErrors(t *testing.T) {
	conflicts := make([]error, 1000)
	for i := range conflicts {
		conflicts[i] = scaleset.ConflictError
	}
	for name, openErrors := range map[string][]error{"conflict for too long": conflicts, "other": {errors.New("boom")}} {
		t.Run(name, func(t *testing.T) {
			opts := testOptions()
			opts.conflictLimit = 30 * time.Millisecond
			h := startApp(t, &fakeGitHub{openErrors: openErrors}, opts)
			h.send(`{"type":"capacity","max":1}`)
			h.end(1)
		})
	}
	t.Run("poll", func(t *testing.T) {
		h := started(t, &fakeGitHub{}, testOptions())
		h.poll(nil, errors.New("boom"))
		h.end(1)
		if h.session.closes() != 1 {
			t.Fatal("session not closed")
		}
	})
}

func TestLongAndUnknownLines(t *testing.T) {
	h := started(t, &fakeGitHub{}, testOptions())
	line := func(name string, size int) string {
		head := `{"type":"new_runner","name":"` + name + `","pad":"`
		return head + strings.Repeat("x", size-len(head)-2) + `"}`
	}
	h.send(line("longest", 256*1024))
	if m := h.expect("runner"); m["name"] != "longest" {
		t.Fatal("wrong name")
	}
	h.send(line("toolong", 256*1024+1))
	h.send(line("huge", 1<<20))
	h.send("not json")
	h.send("")
	h.send(`{"type":"reboot","extra":[1,2]}`)
	h.send(`{"type":"new_runner","name":"after","extra":true}`)
	if m := h.expect("runner"); m["name"] != "after" {
		t.Fatal(m["name"])
	}
	if log := h.log.String(); !strings.Contains(log, "type=reboot") || strings.Count(log, "longer than the limit") != 2 || strings.Contains(log, "xxxx") {
		t.Fatal(log)
	}
}

func TestConcurrentAnswersAndNoSecretElsewhere(t *testing.T) {
	gh := &fakeGitHub{generate: func(_ context.Context, name string) (string, error) {
		return secretJIT + strings.Repeat("j", 8000), nil
	}}
	h := started(t, gh, testOptions())
	const n = 200
	go func() {
		for range 50 {
			h.session.polls <- poll{}
			<-h.session.capacities
		}
	}()
	go func() {
		for i := range n {
			fmt.Fprintf(h.stdin, `{"type":"new_runner","name":"r%d"}`+"\n", i)
		}
	}()
	seen := map[any]bool{}
	for len(seen) < n {
		m := h.next() // fails the test if a line is not one whole object
		if m["type"] == "runner" {
			if seen[m["name"]] {
				t.Fatal("answered twice")
			}
			seen[m["name"]] = true
			delete(m, "jit")
		}
		if strings.Contains(fmt.Sprint(m), secretJIT) {
			t.Fatal("secret outside the jit field")
		}
	}
	h.stdin.Close()
	for _, m := range h.end(0) {
		if strings.Contains(fmt.Sprint(m), secretJIT) {
			t.Fatal("secret in a later line")
		}
	}
	if strings.Contains(h.log.String(), secretJIT) {
		t.Fatal("secret logged")
	}
}
