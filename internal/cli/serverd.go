package cli

// The server of this machine in the background. stend server -d runs stend
// server again in a session of its own, with its output in server.log of
// stend's home, and returns once it answers. Every stend server, of -d or
// in a terminal, records itself in server.json of the home once it
// answers, so that stend server stop, status and restart find it from any
// directory. server.json stays after the server ends, so that restart
// starts the last server again: a server runs while the process it names
// answers GET /health at its address.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	serverStateName = "server.json"
	serverLogName   = "server.log"
	// startWait is how long stend server -d waits for the server to answer.
	startWait = 15 * time.Second
	// stopWait is how long stend server stop waits for the server to end
	// before it kills it: more than the server takes to shut down.
	stopWait = 30 * time.Second
	// healthWait is how long a request to /health waits.
	healthWait = time.Second
	// pollEvery is how often the start and the stop look again.
	pollEvery = 50 * time.Millisecond
	// logTail is how many lines of the log a server that did not start
	// shows.
	logTail = 20
)

// serverState is server.json: where the server of this machine listens and
// which process it is.
type serverState struct {
	Addr string `json:"addr"`
	PID  int    `json:"pid"`
	// Args is the command line of stend that starts the server again with
	// its flags and address, for stend server restart.
	Args    []string  `json:"args"`
	Started time.Time `json:"started"`
	// Log is the file of its output, of a server of -d; "" in a terminal.
	Log string `json:"log,omitempty"`
}

// serverHealth is the answer of GET /health of stend server.
type serverHealth struct {
	PID int `json:"pid"`
}

// selfCommand returns the program that runs stend and the arguments that
// go before those of its command line: a test runs its own binary as
// stend.
var selfCommand = func() (string, []string, error) {
	exe, err := os.Executable()
	return exe, nil, err
}

func statePath(home string) string {
	return filepath.Join(home, serverStateName)
}

func readState(home string) (*serverState, error) {
	b, err := os.ReadFile(statePath(home))
	if err != nil {
		return nil, err
	}
	var st serverState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("parse %s: %w", statePath(home), err)
	}
	return &st, nil
}

// writeState writes server.json of the home at once: a reader never sees
// half of it.
func writeState(home string, st *serverState) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(home, serverStateName+".*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(b, '\n'))
	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), statePath(home))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// answers tells whether the server of st runs: GET /health at its address
// names its process.
func (st *serverState) answers(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, healthWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://"+st.Addr+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	var h serverHealth
	return resp.StatusCode == http.StatusOK &&
		json.NewDecoder(resp.Body).Decode(&h) == nil &&
		h.PID != 0 && h.PID == st.PID
}

// findServer returns the server of server.json of the home when it runs (see
// answers).
func findServer(ctx context.Context, home string) (*serverState, bool) {
	st, err := readState(home)
	if err != nil || !st.answers(ctx) {
		return nil, false
	}
	return st, true
}

// recordServer writes st into server.json of the home once the server of
// this process answers at st.Addr: a server that never answered leaves the
// last one there.
func recordServer(ctx context.Context, home string, st *serverState, log *slog.Logger) {
	deadline := time.Now().Add(startWait)
	for !st.answers(ctx) {
		if time.Now().After(deadline) {
			log.WarnContext(ctx, "stend server does not answer: not "+
				"recorded in "+serverStateName, "addr", st.Addr)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pollEvery):
		}
	}
	if err := writeState(home, st); err != nil {
		log.WarnContext(ctx, "record stend server", "error", err)
	}
}

// startDetached starts stend with args, a command line of stend server, in
// the background, in a session of its own with its output in server.log
// of the home, and returns its state once it answers. It runs with the
// environment stend started with, before ./.env, in this directory: it
// loads ./.env itself, as this process did. ctx bounds only the requests to
// the server: its end does not cut the wait of startWait short.
func startDetached(ctx context.Context, home string, args []string) (*serverState, error) {
	if err := os.MkdirAll(home, 0o755); err != nil {
		return nil, err
	}
	logPath := filepath.Join(home, serverLogName)
	// The log of the server running now: each start begins it again.
	logFile, err := os.OpenFile(logPath,
		os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() { _ = logFile.Close() }()
	exe, prefix, err := selfCommand()
	if err != nil {
		return nil, fmt.Errorf("find the stend binary: %w", err)
	}
	argv := slices.Concat(prefix, args, []string{"--log", logPath})
	cmd := exec.Command(exe, argv...)
	cmd.Env = startEnviron
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = detachAttr()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exited := make(chan struct{})
	// It ends with the server, or with this process, which exits once the
	// server answers. How the server exited is in its log.
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	deadline := time.Now().Add(startWait)
	for {
		if st, ok := findServer(ctx, home); ok && st.PID == cmd.Process.Pid {
			return st, nil
		}
		select {
		case <-exited:
			return nil, fmt.Errorf("stend server exited at once:\n%s",
				tail(logPath, logTail))
		case <-time.After(pollEvery):
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("stend server, pid %d, does not answer "+
				"after %s: see %s", cmd.Process.Pid, startWait, logPath)
		}
	}
}

// stopServer stops the server of server.json of the home: SIGTERM, then
// SIGKILL when it has not ended in stopWait. It returns the state of the
// server it stopped; ok is false when none runs. ctx bounds only the request
// that looks for the server: its end does not cut the wait short.
func stopServer(ctx context.Context, home string) (st *serverState, ok bool, err error) {
	st, ok = findServer(ctx, home)
	if !ok {
		return nil, false, nil
	}
	p, err := os.FindProcess(st.PID)
	if err != nil {
		return nil, false, err
	}
	if err := terminate(p); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return nil, false, fmt.Errorf("stop stend server, pid %d: %w", st.PID, err)
	}
	deadline := time.Now().Add(stopWait)
	for processAlive(st.PID) {
		if time.Now().After(deadline) {
			// terminate reached the process, so only one that has ended
			// since is not killed
			_ = p.Kill()
			break
		}
		time.Sleep(pollEvery)
	}
	return st, true, nil
}

// tail returns the last n lines of the file at path, indented, or the error
// reading it.
func tail(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	return "  " + strings.Join(lines[max(0, len(lines)-n):], "\n  ")
}
