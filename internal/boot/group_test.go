package boot

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// supervisor restarts its child in place, the way a bash supervisor does:
// the child's pid is written to ./child each time.
const supervisor = "while :; do sleep 30 & echo $! > child.tmp; mv child.tmp child; wait; done"

// waitForNewPID waits until path names a pid other than old.
func waitForNewPID(t *testing.T, path string, old int) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid != old {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never named a new pid", path)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStartRefusesWhileTheStartedGroupRuns(t *testing.T) {
	a := testApp(t, "sh", "-c", supervisor)
	p := New(a)
	if _, err := p.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop(context.Background()) })
	pgid := p.PID()
	if !p.Running() {
		t.Fatal("not running after start")
	}
	if _, err := p.Start(); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("second Start = %v", err)
	}
	if p.PID() != pgid {
		t.Fatalf("the tracked group changed: %d → %d", pgid, p.PID())
	}
}

func TestStopAfterARestartInPlaceEndsTheWholeGroup(t *testing.T) {
	a := testApp(t, "sh", "-c", supervisor)
	p := New(a)
	if _, err := p.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := p.PID()
	childFile := filepath.Join(a.Cwd, "child")
	first := waitForNewPID(t, childFile, 0)
	if err := syscall.Kill(first, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	second := waitForNewPID(t, childFile, first) // the supervisor restarted it
	if !p.Running() {
		t.Fatal("the supervisor's group counts as not running")
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if groupAlive(pgid) {
		t.Fatal("the process group survived the stop")
	}
	if err := syscall.Kill(second, 0); err == nil {
		t.Fatalf("the restarted child %d survived the stop", second)
	}
	if p.Running() {
		t.Fatal("running after stop")
	}
	if _, err := p.Start(); err != nil { // a stopped group may be started anew
		t.Fatal(err)
	}
	_ = p.Stop(context.Background())
}
