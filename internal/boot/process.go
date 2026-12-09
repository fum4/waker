// Package boot runs an app's start and stop commands and probes its health.
//
// The start command runs without a shell in its own process group. It may
// stay in the foreground (the app itself; it is stopped by signalling the
// group) or exit 0 after handing off to a service manager (then `stop` is
// the only way down). A non-zero exit before the app is healthy fails the boot.
package boot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/fum4/waker/internal/config"
)

// groupPoll is how often a stopping process group is checked for exit.
const groupPoll = 20 * time.Millisecond

// killGrace is how long a group may take to vanish after SIGKILL before a
// stop reports it as surviving.
const killGrace = time.Second

// Process supervises one app's commands. It is safe for concurrent use.
type Process struct {
	app    config.App
	health *healthProbe

	mu     sync.Mutex
	cmd    *exec.Cmd
	exited chan struct{} // closed when cmd has been reaped
}

// New returns a supervisor for app.
func New(app config.App) *Process {
	return &Process{app: app, health: newHealthProbe(app)}
}

// Start launches the start command. The returned channel receives the
// command's exit result exactly once (nil for exit 0) and is then closed.
// It refuses while the previously started process group is still alive:
// starting over it would lose track of that group, which no stop would
// then reach.
func (p *Process) Start() (<-chan error, error) {
	p.mu.Lock()
	prev := p.cmd
	p.mu.Unlock()
	if prev != nil && groupAlive(prev.Process.Pid) {
		return nil, fmt.Errorf("start %s: the process group started before (pgid %d) is still running", p.app.Start[0], prev.Process.Pid)
	}
	cmd := p.command(p.app.Start)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", p.app.Start[0], err)
	}
	result := make(chan error, 1)
	exited := make(chan struct{})
	p.mu.Lock()
	p.cmd, p.exited = cmd, exited
	p.mu.Unlock()
	go func() {
		err := cmd.Wait()
		close(exited)
		result <- err
		close(result)
	}()
	return result, nil
}

// PID returns the start command's process id while it runs, else 0.
func (p *Process) PID() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd == nil || isClosed(p.exited) {
		return 0
	}
	return p.cmd.Process.Pid
}

// Running reports whether any process of the started group is still alive:
// the start command itself, or a child it left behind (a supervisor that
// restarts its app in place stays running while the app's port is closed).
func (p *Process) Running() bool {
	p.mu.Lock()
	cmd := p.cmd
	p.mu.Unlock()
	return cmd != nil && groupAlive(cmd.Process.Pid)
}

// Healthy probes the app once.
func (p *Process) Healthy(ctx context.Context) bool { return p.health.check(ctx) }

// Stop runs the stop command if one is configured, then signals whatever is
// left of the started process group: SIGTERM, and SIGKILL after stop_timeout.
// It fails when the stop command fails or the group survives the SIGKILL;
// a surviving group stays tracked, so the next Stop signals it again.
func (p *Process) Stop(ctx context.Context) error {
	var err error
	if len(p.app.Stop) > 0 {
		err = p.Run(ctx, p.app.Stop, p.app.StopTimeout.D())
	}
	return errors.Join(err, p.terminate())
}

// Run executes argv in the app's cwd and env, killing its process group
// when timeout passes.
func (p *Process) Run(ctx context.Context, argv []string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := p.command(argv)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		return fmt.Errorf("%s: %w after %s", argv[0], ctx.Err(), timeout)
	}
}

func (p *Process) terminate() error {
	p.mu.Lock()
	cmd, exited := p.cmd, p.exited
	p.mu.Unlock()
	if cmd == nil {
		return nil
	}
	pgid := cmd.Process.Pid
	if err := syscall.Kill(-pgid, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) {
		p.forget(cmd) // the whole group is already gone
		return nil
	}
	// Grace for the whole group, not just its leader: children orphaned by a
	// leader that already exited get the same stop_timeout before SIGKILL.
	deadline := time.Now().Add(p.app.StopTimeout.D())
	leader := exited // nil once the leader is reaped, so the loop polls, never spins
	for time.Now().Before(deadline) && groupAlive(pgid) {
		select {
		case <-leader:
			leader = nil
		case <-time.After(groupPoll):
		}
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
	<-exited
	// SIGKILL is not instant for every member (one in uninterruptible sleep
	// dies when it wakes): give the group a moment before calling it stuck.
	for end := time.Now().Add(killGrace); groupAlive(pgid) && time.Now().Before(end); {
		time.Sleep(groupPoll)
	}
	if groupAlive(pgid) {
		return fmt.Errorf("process group %d survived SIGKILL", pgid)
	}
	p.forget(cmd)
	return nil
}

// forget drops cmd once its whole group is gone, unless a newer start
// replaced it meanwhile.
func (p *Process) forget(cmd *exec.Cmd) {
	p.mu.Lock()
	if p.cmd == cmd {
		p.cmd = nil
	}
	p.mu.Unlock()
}

// groupAlive reports whether process group pgid has a member left. EPERM
// means a member exists that we may not signal.
func groupAlive(pgid int) bool {
	err := syscall.Kill(-pgid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// command builds argv with the app's cwd and env in a fresh process group,
// so a stop reaches every child it spawned.
func (p *Process) command(argv []string) *exec.Cmd {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = p.app.Cwd
	cmd.Env = os.Environ()
	keys := make([]string, 0, len(p.app.Env))
	for k := range p.app.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		cmd.Env = append(cmd.Env, k+"="+p.app.Env[k])
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

func isClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
