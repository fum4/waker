package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fum4/waker/internal/config"
)

// A supervisor restarting its app in place closes the port but stays alive:
// a request then must wait for it, never start a second copy (which lost
// track of the first group, so idle stops killed nothing).
func TestHealthFailingWhileRunningNeverStartsTwice(t *testing.T) {
	f := newFixture(t, nil)
	bootUp(t, f)
	f.proc.setUp(false) // the port closes; the group stays alive
	f.proc.mu.Lock()
	base := f.proc.probes
	f.proc.mu.Unlock()
	f.proc.onProbe = func(n int) {
		if n == base+5 {
			f.proc.setUp(true) // the restarted child answers again
		}
	}
	if got := f.app.Wake(ctx); got != Starting {
		t.Fatalf("Wake = %s", got)
	}
	f.app.Wait()
	assertRuns(t, f, "start")
	if got := f.app.State(ctx); got != Up {
		t.Fatalf("State = %s", got)
	}
}

func TestARunningAppThatNeverAnswersFailsTheBootWithoutASecondStart(t *testing.T) {
	f := newFixture(t, nil)
	bootUp(t, f)
	f.proc.setUp(false)
	f.app.Wake(ctx)
	f.app.Wait()
	assertRuns(t, f, "start")
	if s := f.app.Snapshot(ctx); s.State != Failed || !strings.Contains(s.Error, "no answer") {
		t.Fatalf("state %s, error %q", s.State, s.Error)
	}
}

// A group that dies while the boot waits on it is started afresh.
func TestARunningAppThatDiesWhileWaitedOnIsStarted(t *testing.T) {
	f := newFixture(t, nil)
	bootUp(t, f)
	f.proc.setUp(false)
	f.proc.mu.Lock()
	base := f.proc.probes
	f.proc.mu.Unlock()
	f.proc.onProbe = func(n int) {
		if n == base+3 {
			f.proc.setRunning(false)
		}
	}
	f.app.Wake(ctx)
	f.app.Wait()
	assertRuns(t, f, "start", "start")
	if got := f.app.State(ctx); got != Up {
		t.Fatalf("State = %s", got)
	}
}

func TestACrashedAppIsStartedAgain(t *testing.T) {
	f := newFixture(t, nil)
	bootUp(t, f)
	f.proc.setUp(false)
	f.proc.setRunning(false)
	f.app.Wake(ctx)
	f.app.Wait()
	assertRuns(t, f, "start", "start")
}

// A failed stop leaves the app started with its idle clock re-armed, so the
// idle loop tries again instead of never.
func TestAFailedIdleStopIsRetried(t *testing.T) {
	f := newFixture(t, func(a *config.App) { a.Idle = config.Duration(10 * time.Second) })
	bootUp(t, f)
	f.proc.stopErr = errors.New("group survived SIGKILL")
	f.clock.Advance(10 * time.Second)
	f.app.Tick()
	assertRuns(t, f, "start", "stop")
	if !f.app.Started() {
		t.Fatal("not started after a failed stop")
	}
	if left, ok := f.app.DeadlineIn(); !ok || left != 10*time.Second {
		t.Fatalf("DeadlineIn = %v, %v", left, ok)
	}
	f.proc.stopErr = nil
	f.clock.Advance(10 * time.Second)
	f.app.Tick()
	assertRuns(t, f, "start", "stop", "stop")
	if f.proc.Running() {
		t.Fatal("still running after the retried stop")
	}
}

// After an idle stop the clock is disarmed; an app still answering (a
// handed-off stop that left it up) must not show a stop "in 0s".
func TestStatusOfAnUpAppWithADisarmedClock(t *testing.T) {
	f := newFixture(t, func(a *config.App) { a.Idle = config.Duration(10 * time.Second) })
	bootUp(t, f)
	if s := f.app.Snapshot(ctx); s.IdleIn == nil || s.IdleUnarmed {
		t.Fatalf("armed: idle_in %v, unarmed %v", s.IdleIn, s.IdleUnarmed)
	}
	f.clock.Advance(10 * time.Second)
	f.app.Tick()
	f.proc.setUp(true)
	s := f.app.Snapshot(ctx)
	if s.State != Up || s.IdleIn != nil || !s.IdleUnarmed {
		t.Fatalf("state %s, idle_in %v, unarmed %v", s.State, s.IdleIn, s.IdleUnarmed)
	}
	f.app.Activity().Begin()
	if s := f.app.Snapshot(ctx); s.IdleIn != nil || s.IdleUnarmed {
		t.Fatalf("in flight: idle_in %v, unarmed %v", s.IdleIn, s.IdleUnarmed)
	}
	f.app.Activity().End()
	if s := f.app.Snapshot(ctx); s.IdleIn == nil || s.IdleIn.D() != 10*time.Second || s.IdleUnarmed {
		t.Fatalf("re-armed: idle_in %v, unarmed %v", s.IdleIn, s.IdleUnarmed)
	}
}
