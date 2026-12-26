// Command listener connects to a GitHub runner scale set and speaks JSON lines
// with its parent: events on stdout, commands on stdin, logs on stderr.
// See docs/protocol.md, section 1.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/actions/scaleset"
)

type config struct {
	url      string
	app      scaleset.GitHubAppAuth
	scaleSet string
}

func loadConfig(getenv func(string) string) (config, error) {
	var missing []string
	get := func(name string) string {
		v := strings.TrimSpace(getenv(name))
		if v == "" {
			missing = append(missing, name)
		}
		return v
	}
	var (
		githubURL    = get("DP_GITHUB_URL")
		clientID     = get("DP_APP_CLIENT_ID")
		installation = get("DP_APP_INSTALLATION_ID")
		keyFile      = get("DP_APP_KEY_FILE")
		scaleSet     = get("DP_SCALE_SET")
	)
	if len(missing) > 0 {
		return config{}, fmt.Errorf("not set: %s", strings.Join(missing, ", "))
	}

	// The value is not echoed: a URL can carry a token.
	u, err := url.Parse(githubURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || strings.Trim(u.Path, "/") == "" || u.User != nil || u.RawQuery != "" {
		return config{}, errors.New("DP_GITHUB_URL must look like https://github.com/OWNER/REPO")
	}
	id, err := strconv.ParseInt(installation, 10, 64)
	if err != nil || id <= 0 {
		return config{}, errors.New("DP_APP_INSTALLATION_ID must be a positive number")
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		// Without the path: a key pasted into the variable by mistake would be in it.
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return config{}, fmt.Errorf("cannot read the file named by DP_APP_KEY_FILE: %w", err)
	}
	return config{
		url:      githubURL,
		app:      scaleset.GitHubAppAuth{ClientID: clientID, InstallationID: id, PrivateKey: string(key)},
		scaleSet: scaleSet,
	}, nil
}

// newClient checks the URL and the key. It makes no request.
func newClient(c config) (*scaleset.Client, error) {
	return scaleset.NewClientWithGitHubApp(scaleset.ClientWithGitHubAppConfig{
		GitHubConfigURL: c.url,
		GitHubAppAuth:   c.app,
		SystemInfo:      systemInfo(),
	})
}

func start(getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	cfg, err := loadConfig(getenv)
	if err != nil {
		logger.Error("bad configuration", "error", err)
		return 2
	}
	client, err := newClient(cfg)
	if err != nil {
		logger.Error("bad configuration", "error", reason(err))
		return 2
	}
	owner, err := os.Hostname()
	if err != nil || owner == "" {
		owner = "dirty-pages"
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	return run(ctx, stdin, stdout, logger, scalesetGitHub{client}, cfg.scaleSet, owner, defaultOptions)
}

func main() {
	// A parent that is gone must not kill us before the session is closed.
	signal.Ignore(syscall.SIGPIPE)
	os.Exit(start(os.Getenv, os.Stdin, os.Stdout, os.Stderr))
}
