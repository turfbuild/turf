package main

import (
	"context"
	"errors"
	"testing"

	"github.com/docker/docker-agent/pkg/runtime"
	"github.com/docker/docker-agent/pkg/session"
)

// TestOneShotExitAfterAFailedRun: `turf up` and `turf destroy` on a terminal
// exited 0 after "✗ model failed: …", because the lean TUI's Run returns nil
// however the run ended. The run's ErrorEvent now decides the exit code, as it
// does through a pipe.
func TestOneShotExitAfterAFailedRun(t *testing.T) {
	ctx := context.Background()
	sess := session.New()

	t.Run("a failed run exits 1 and prints nothing more", func(t *testing.T) {
		f := &runFailure{}
		f.OnRunStart(ctx, sess)
		f.OnEvent(ctx, sess, runtime.Error("model failed: error receiving from stream: HTTP 401"))
		f.OnEvent(ctx, sess, &runtime.StreamStoppedEvent{})

		err := oneShotExit(nil, f)
		var ee *exitError
		if !errors.As(err, &ee) {
			t.Fatalf("oneShotExit = %v, want an exitError", err)
		}
		if ee.code != 1 {
			t.Errorf("exit code = %d, want 1", ee.code)
		}
		if ee.msg != "" {
			t.Errorf("message = %q, want none: the TUI has drawn the error already", ee.msg)
		}
	})

	t.Run("a run that ended well exits 0", func(t *testing.T) {
		f := &runFailure{}
		f.OnRunStart(ctx, sess)
		f.OnEvent(ctx, sess, &runtime.StreamStoppedEvent{})
		if err := oneShotExit(nil, f); err != nil {
			t.Errorf("oneShotExit = %v, want nil", err)
		}
	})

	t.Run("a cancelled run is not a failure", func(t *testing.T) {
		f := &runFailure{}
		f.OnRunStart(ctx, sess)
		f.OnEvent(ctx, sess, runtime.Error("model failed: context canceled"))
		if err := oneShotExit(nil, f); err != nil {
			t.Errorf("oneShotExit = %v, want nil", err)
		}
	})

	t.Run("the last run decides", func(t *testing.T) {
		f := &runFailure{}
		f.OnRunStart(ctx, sess)
		f.OnEvent(ctx, sess, runtime.Error("model failed: HTTP 529"))
		f.OnRunStart(ctx, sess) // a queued message starts another run
		f.OnEvent(ctx, sess, &runtime.StreamStoppedEvent{})
		if err := oneShotExit(nil, f); err != nil {
			t.Errorf("oneShotExit = %v, want nil", err)
		}
	})

	t.Run("the TUI's own error wins", func(t *testing.T) {
		f := &runFailure{}
		f.OnEvent(ctx, sess, runtime.Error("model failed"))
		tuiErr := errors.New("terminal gone")
		if err := oneShotExit(tuiErr, f); !errors.Is(err, tuiErr) {
			t.Errorf("oneShotExit = %v, want the TUI's error", err)
		}
	})
}
