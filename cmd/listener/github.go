package main

import (
	"context"
	"regexp"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
)

// github is what the listener needs from GitHub. *scaleset.Client provides all
// of it but openSession.
type github interface {
	GetRunnerScaleSet(ctx context.Context, runnerGroupID int, name string) (*scaleset.RunnerScaleSet, error)
	CreateRunnerScaleSet(ctx context.Context, set *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error)
	UpdateRunnerScaleSet(ctx context.Context, id int, set *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error)
	GenerateJitRunnerConfig(ctx context.Context, setting *scaleset.RunnerScaleSetJitRunnerSetting, scaleSetID int) (*scaleset.RunnerScaleSetJitRunnerConfig, error)
	GetRunnerByName(ctx context.Context, name string) (*scaleset.RunnerReference, error)
	RemoveRunner(ctx context.Context, id int64) error
	openSession(ctx context.Context, scaleSetID int, owner string) (session, error)
}

type session interface {
	listener.Client
	Close(ctx context.Context) error
}

type scalesetGitHub struct{ *scaleset.Client }

func (g scalesetGitHub) openSession(ctx context.Context, scaleSetID int, owner string) (session, error) {
	info := systemInfo()
	info.ScaleSetID = scaleSetID
	g.SetSystemInfo(info)
	s, err := g.MessageSessionClient(ctx, scaleSetID, owner)
	if err != nil {
		return nil, err // not s: a nil pointer in the interface would not be nil
	}
	return s, nil
}

func systemInfo() scaleset.SystemInfo {
	return scaleset.SystemInfo{System: "dirty-pages", Subsystem: "listener"}
}

var urlQuery = regexp.MustCompile(`(https?://[^\s"?]*)\?[^\s"]*`)

// reason is an error as it may be logged or sent: without URL queries, which
// can carry credentials, and short.
func reason(err error) string {
	const limit = 1024
	return truncate(urlQuery.ReplaceAllString(err.Error(), "$1"), limit)
}

func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "..."
}
