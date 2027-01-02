package main

import (
	"context"
	"strings"
	"sync"

	"github.com/docker/docker-agent/pkg/runtime"
	"github.com/docker/docker-agent/pkg/session"
)

// runFailure remembers whether the last run of a session failed, for the
// one-shot commands (up, destroy) on a terminal. Piped, they go through cli.Run,
// which returns a run's error, so the command exits 1. On a terminal they go
// through the lean TUI, which draws the error ("✗ model failed: …") and whose
// Run returns nil however the run ended, so the same failure used to exit 0.
// The runtime reports a failed run as an ErrorEvent on either path; this
// observer (runtime.WithEventObserver, see agentOpts.observers) keeps it so the
// command can exit non-zero after the TUI has closed.
type runFailure struct {
	mu  sync.Mutex
	msg string
}

// OnRunStart forgets an earlier run's failure: a message typed while the first
// run was going starts another, and the command's outcome is the last one's.
func (f *runFailure) OnRunStart(_ context.Context, sess *session.Session) {
	if sess.IsSubSession() {
		return
	}
	f.mu.Lock()
	f.msg = ""
	f.mu.Unlock()
}

// OnEvent keeps a run's error. A cancelled run (Ctrl+C, Esc) is the user's own
// doing and not a failure, as in cli.Run.
func (f *runFailure) OnEvent(_ context.Context, _ *session.Session, event runtime.Event) {
	e, ok := event.(*runtime.ErrorEvent)
	if !ok {
		return
	}
	if strings.Contains(strings.ToLower(e.Error), "context cancel") {
		return
	}
	f.mu.Lock()
	f.msg = e.Error
	f.mu.Unlock()
}

// failed returns the last run's error text, or "".
func (f *runFailure) failed() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.msg
}

// oneShotExit is what a one-shot command returns after its TUI closed: the
// TUI's own error, else exit code 1 when the run failed. The TUI has already
// drawn the run's error in the terminal's scrollback, so nothing is printed
// a second time.
func oneShotExit(tuiErr error, f *runFailure) error {
	if tuiErr != nil {
		return tuiErr
	}
	if f != nil && f.failed() != "" {
		return &exitError{code: 1}
	}
	return nil
}
