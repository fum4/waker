package app

import (
	"context"
	"fmt"
	"time"
)

// start brings the app up and polls health until it answers, the start
// command fails, or deadline (boot_timeout from the boot's start) passes. It
// returns an error message or "".
//
// While the process group started before is still alive (a supervisor
// restarting its app in place closes the port but keeps running), it starts
// nothing and only waits for health: a second start would run the app twice
// and lose track of the first group, which no idle stop would then reach.
// If that group dies meanwhile, it starts the app afresh.
func (a *App) start(deadline time.Time) (problem string) {
	exit, attached, err := a.launch()
	if err != nil {
		return err.Error()
	}
	defer func() {
		if a.cfg.Worker() && problem != "" {
			a.Stop("worker boot failed")
		}
	}()
	ctx := context.Background()
	handedOff := false
	for {
		if a.Healthy(ctx) {
			return ""
		}
		if attached && !a.d.Process.Running() {
			a.d.Log.Info("the running process exited before it answered; starting it")
			if exit, attached, err = a.launch(); err != nil {
				return err.Error()
			}
			continue
		}
		select {
		case err, ok := <-exit:
			if ok && err != nil {
				return fmt.Sprintf("start command exited: %v", err)
			}
			exit, handedOff = nil, true // exited 0: handed off to a service manager; keep polling
		default:
		}
		if handedOff && a.d.UnitDown != nil {
			if reason, down := a.d.UnitDown(ctx); down {
				return reason
			}
		}
		if !a.d.Clock.Now().Before(deadline) {
			return fmt.Sprintf("no answer on %s after %s", a.healthTarget(), a.cfg.BootTimeout)
		}
		if err := a.d.Clock.Sleep(ctx, a.cfg.Health.Interval.D()); err != nil {
			return err.Error()
		}
	}
}

// launch runs the start command, unless the group started before is still
// alive: then it returns attached=true and starts nothing. The lifecycle
// lock makes the check and the start one step against a concurrent stop.
func (a *App) launch() (exit <-chan error, attached bool, err error) {
	a.life.Lock()
	defer a.life.Unlock()
	if a.d.Process.Running() {
		a.d.Log.Info("process still running but not answering; waiting for it instead of starting another")
		return nil, true, nil
	}
	exit, err = a.d.Process.Start()
	return exit, false, err
}

func (a *App) healthTarget() string {
	if a.cfg.Health.Path != "" {
		return a.cfg.Health.Path
	}
	return a.cfg.Health.Command[0]
}
