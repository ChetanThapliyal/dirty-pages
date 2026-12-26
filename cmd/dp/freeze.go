package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	cgroups    = "/sys/fs/cgroup"
	frozen     = cgroups + "/dp-frozen"
	cameFrom   = "/run/dp/came-from" // where each frozen process was before
	runnerHome = "/home/runner"
)

// freeze stops the runner, the step that waits for the split, and the agent.
// Everything else in the machine runs on. A copy wakes with them still frozen.
func freeze(args []string) error {
	flags := flag.NewFlagSet("dp freeze", flag.ContinueOnError)
	step := flags.Int("pid", 0, "the `dp split` that waits")
	if err := flags.Parse(args); err != nil {
		return err
	}
	pids, err := chain(*step, process)
	if err != nil {
		return err
	}
	agentPID, err := readInt(pidPath)
	if err != nil {
		return fmt.Errorf("the agent: %w", err)
	}
	pids = append(pids, agentPID)

	if err := os.Mkdir(frozen, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	var origins strings.Builder
	for _, pid := range pids {
		origin, err := cgroupOf(pid)
		if err != nil {
			return err
		}
		fmt.Fprintf(&origins, "%d %s\n", pid, origin)
	}
	if err := os.WriteFile(cameFrom, []byte(origins.String()), 0o600); err != nil {
		return err
	}
	for _, pid := range pids {
		if err := put(frozen+"/cgroup.procs", strconv.Itoa(pid)); err != nil {
			return err
		}
	}
	if err := put(frozen+"/cgroup.freeze", "1"); err != nil {
		return err
	}
	if err := waitEvent("frozen 1"); err != nil {
		return err
	}
	return everyRunner(func(pid int, name string) error {
		if in, err := cgroupOf(pid); err == nil && in != "/dp-frozen" {
			return fmt.Errorf("%s (process %d) is not above the waiting step, so it would run on in the copies", name, pid)
		}
		return nil
	})
}

// chain is the process and its parents, up to but not including the machine's
// first process. The runner has to be among them.
func chain(pid int, process func(int) (name string, parent int, state string, err error)) ([]int, error) {
	var pids []int
	runner := false
	for pid > 1 {
		name, parent, _, err := process(pid)
		if err != nil {
			return nil, fmt.Errorf("the step that asked is gone: %w", err)
		}
		runner = runner || isRunner(name)
		pids = append(pids, pid)
		pid = parent
	}
	if !runner {
		return nil, errors.New("the command that asked was not started by GitHub's runner")
	}
	return pids, nil
}

// thaw lets them run and puts them back where they were. If they stayed, what
// a later step starts would be born in the group, and be killed in the copies.
func thaw() error {
	if _, err := os.Stat(frozen); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := put(frozen+"/cgroup.freeze", "0"); err != nil {
		return err
	}
	origins := map[string]string{}
	if data, err := os.ReadFile(cameFrom); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if pid, origin, ok := strings.Cut(line, " "); ok {
				origins[pid] = origin
			}
		}
	}
	for range 100 {
		data, err := os.ReadFile(frozen + "/cgroup.procs")
		if err != nil {
			return err
		}
		pids := strings.Fields(string(data))
		if len(pids) == 0 {
			return nil
		}
		for _, pid := range pids {
			// A process that ended meanwhile cannot be moved, and need not be.
			if put(filepath.Join(cgroups, origins[pid], "cgroup.procs"), pid) != nil {
				_ = put(cgroups+"/cgroup.procs", pid)
			}
		}
		time.Sleep(time.Millisecond)
	}
	return errors.New("the processes run again, but do not leave the group")
}

// cleanCopy makes a fresh copy safe to use: the runner and the agent in it are
// duplicates and must never run.
func cleanCopy() error {
	events, err := os.ReadFile(frozen + "/cgroup.events")
	if err != nil {
		return err
	}
	if !strings.Contains(string(events), "frozen 1") {
		return errors.New("the runner in the copy was not frozen")
	}
	if err := put(frozen+"/cgroup.kill", "1"); err != nil {
		return err
	}
	// The list of processes empties earlier than they are gone.
	if err := waitEvent("populated 0"); err != nil {
		return err
	}
	if err := everyRunner(func(pid int, name string) error {
		return fmt.Errorf("%s (process %d) is alive in the copy", name, pid)
	}); err != nil {
		return err
	}
	temp := runnerHome + "/_work/_temp"
	secrets := []string{
		runnerHome + "/.credentials", runnerHome + "/.credentials_rsaparams", runnerHome + "/.runner",
		runnerHome + "/_diag", temp + "/_runner_file_commands", socketPath, pidPath, cameFrom,
	}
	for _, pattern := range []string{temp + "/*.sh", temp + "/git-credentials-*"} {
		found, _ := filepath.Glob(pattern)
		secrets = append(secrets, found...)
	}
	for _, path := range secrets {
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	return os.WriteFile("/etc/machine-id", []byte(hex.EncodeToString(id[:])+"\n"), 0o444)
}

func waitEvent(want string) error {
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		events, err := os.ReadFile(frozen + "/cgroup.events")
		if err != nil {
			return err
		}
		if strings.Contains(string(events), want) {
			return nil
		}
		if time.Now().After(end) {
			return fmt.Errorf("the group of frozen processes did not reach %q within 10 s", want)
		}
	}
}

func isRunner(name string) bool { return strings.HasPrefix(name, "Runner.") }

// everyRunner calls do for each living process of GitHub's runner.
func everyRunner(do func(pid int, name string) error) error {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		name, _, state, err := process(pid)
		if err != nil || !isRunner(name) || state == "Z" || state == "X" {
			continue
		}
		if err := do(pid, name); err != nil {
			return err
		}
	}
	return nil
}

func process(pid int) (name string, parent int, state string, err error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", 0, "", err
	}
	return parseStat(string(data))
}

// parseStat reads "12 (a name) S 1 ...". The name may hold brackets and spaces.
func parseStat(stat string) (name string, parent int, state string, err error) {
	open, end := strings.IndexByte(stat, '('), strings.LastIndexByte(stat, ')')
	if open < 0 || end < open {
		return "", 0, "", errors.New("unreadable process entry")
	}
	rest := strings.Fields(stat[end+1:])
	if len(rest) < 2 {
		return "", 0, "", errors.New("unreadable process entry")
	}
	parent, err = strconv.Atoi(rest[1])
	return stat[open+1 : end], parent, rest[0], err
}

func cgroupOf(pid int) (string, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if path, ok := strings.CutPrefix(line, "0::"); ok {
			return path, nil
		}
	}
	return "", fmt.Errorf("process %d has no cgroup", pid)
}

func readInt(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(data)))
}

// put writes to a control file, which must exist already.
func put(path, value string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(value)
	return errors.Join(err, f.Close())
}
