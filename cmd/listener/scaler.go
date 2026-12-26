package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"

	"github.com/ChetanThapliyal/dirty-pages/internal/wire"
)

// scaler turns scale set messages into lines. The library never calls it
// concurrently.
type scaler struct {
	client listener.Client
	out    *output
	logger *slog.Logger

	assigned int
	known    bool
}

func (s *scaler) Scale(ctx context.Context, msg *scaleset.RunnerScaleSetMessage) error {
	if msg == nil {
		s.demand()
		return nil
	}

	if len(msg.JobAvailableMessages) > 0 {
		ids := make([]int64, 0, len(msg.JobAvailableMessages))
		for _, job := range msg.JobAvailableMessages {
			ids = append(ids, job.RunnerRequestID)
		}
		if _, err := s.client.AcquireJobs(ctx, ids); err != nil {
			return fmt.Errorf("acquire jobs: %w", err)
		}
	}

	for _, job := range msg.JobStartedMessages {
		s.out.send(wire.JobStarted{
			Type:       "job_started",
			Name:       job.RunnerName,
			JobID:      job.JobID,
			Repository: repository(job.JobMessageBase),
			RunID:      job.WorkflowRunID,
			Job:        truncate(job.JobDisplayName, 1024),
		})
	}
	for _, job := range msg.JobCompletedMessages {
		// A job cancelled before any runner took it has no runner to report.
		if job.RunnerName == "" {
			s.logger.Info("a job ended without a runner", "jobId", job.JobID, "result", job.Result)
			continue
		}
		s.out.send(wire.JobCompleted{Type: "job_completed", Name: job.RunnerName, JobID: job.JobID, Result: job.Result})
	}

	if msg.Statistics != nil {
		s.assigned, s.known = msg.Statistics.TotalAssignedJobs, true
	}
	s.demand()
	return nil
}

func (s *scaler) demand() {
	if s.known {
		s.out.send(wire.Demand{Type: "demand", Assigned: s.assigned})
	}
}

func repository(job scaleset.JobMessageBase) string {
	if job.OwnerName == "" {
		return job.RepositoryName
	}
	return job.OwnerName + "/" + job.RepositoryName
}
