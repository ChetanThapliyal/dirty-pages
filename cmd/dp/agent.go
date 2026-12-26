package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/ChetanThapliyal/dirty-pages/internal/wire"
)

const (
	pidPath  = "/run/dp/agent.pid"
	jobGroup = "runner" // may ask for splits, besides root
)

// agent passes lines between `dp split`, on a socket, and the controller, on
// standard input and output. It decides nothing.
type agent struct {
	outMu sync.Mutex
	out   io.Writer

	mu     sync.Mutex
	splits map[string]net.Conn
}

func serveAgent(stdin io.Reader, stdout, stderr io.Writer) error {
	group, err := user.LookupGroup(jobGroup)
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(group.Gid)
	if err != nil {
		return err
	}
	dir := filepath.Dir(socketPath)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	if err := os.Chown(dir, 0, gid); err != nil {
		return err
	}
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		return err
	}
	_ = os.Remove(socketPath) // of an agent that ended
	l, err := net.Listen("unix", socketPath)
	if err != nil {
		return err
	}
	defer l.Close()
	if err := errors.Join(os.Chown(socketPath, 0, gid), os.Chmod(socketPath, 0o660)); err != nil {
		return err
	}
	return newAgent(stdout).serve(l, stdin)
}

func newAgent(stdout io.Writer) *agent {
	return &agent{out: stdout, splits: map[string]net.Conn{}}
}

// serve runs until the controller closes standard input. A controller that
// merely dies does not: virtax holds the input open for the next one.
func (a *agent) serve(l net.Listener, stdin io.Reader) error {
	go func() {
		for {
			conn, err := l.Accept()
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			go a.split(conn.(*net.UnixConn))
		}
	}()
	in := bufio.NewReaderSize(stdin, 64*1024)
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			a.reset()
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		a.pass(line)
	}
}

// pass hands a line of the controller's to the split it is about.
func (a *agent) pass(line []byte) {
	var about struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	if json.Unmarshal(line, &about) != nil {
		return
	}
	if about.Type == "reset" {
		a.reset()
		a.tell(wire.Event{Type: "hello"})
		return
	}
	a.mu.Lock()
	conn := a.splits[about.ID]
	last := about.Type == "split_done" || about.Type == "refused"
	if last {
		delete(a.splits, about.ID) // so that its end is no cancel
	}
	a.mu.Unlock()
	if conn == nil {
		return
	}
	_ = conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	if _, err := conn.Write(line); err != nil || last {
		_ = conn.Close()
	}
}

// reset ends every split: a new controller knows nothing of them.
func (a *agent) reset() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, conn := range a.splits {
		delete(a.splits, id)
		_ = conn.Close()
	}
}

func (a *agent) tell(v any) {
	line, err := wire.Line(v)
	if err != nil {
		return
	}
	a.outMu.Lock()
	defer a.outMu.Unlock()
	_, _ = a.out.Write(line)
}

// split serves one `dp split` until it goes away.
func (a *agent) split(conn *net.UnixConn) {
	defer conn.Close()
	refuse := func(why string) {
		line, _ := wire.Line(wire.Event{Type: "refused", Error: why})
		_, _ = conn.Write(line)
	}
	pid, name, err := caller(conn)
	if err != nil {
		refuse(err.Error())
		return
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	in := bufio.NewReader(io.LimitReader(conn, wire.MaxLine))
	line, err := in.ReadBytes('\n')
	if err != nil {
		return
	}
	var request wire.Split
	if json.Unmarshal(line, &request) != nil || request.Type != "split" {
		refuse("the request could not be read")
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	var random [4]byte
	_, _ = rand.Read(random[:])
	request.ID, request.PID, request.User = hex.EncodeToString(random[:]), pid, name

	a.mu.Lock()
	a.splits[request.ID] = conn
	a.mu.Unlock()
	a.tell(request)

	_, _ = io.Copy(io.Discard, conn) // it says no more; this ends when it goes away
	a.mu.Lock()
	_, ours := a.splits[request.ID]
	delete(a.splits, request.ID)
	a.mu.Unlock()
	if ours {
		a.tell(wire.Event{Type: "cancel", ID: request.ID})
	}
}

// caller says who is at the other end, from the kernel and not from them.
func caller(conn *net.UnixConn) (pid int, name string, err error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, "", err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, "", err
	}
	if credErr != nil {
		return 0, "", credErr
	}
	who, err := user.LookupId(strconv.Itoa(int(cred.Uid)))
	if err != nil {
		return 0, "", fmt.Errorf("user %d has no name", cred.Uid)
	}
	return int(cred.Pid), who.Username, nil
}
