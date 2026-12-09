package app

import (
	"context"
	"time"

	"github.com/fum4/waker/internal/config"
	"github.com/fum4/waker/internal/memory"
)

// Snapshot is an app's full status for the control socket. Visitors never
// see it; they get only State.
type Snapshot struct {
	Name          string          `json:"name"`
	Listen        string          `json:"listen"`
	Upstream      string          `json:"upstream"`
	Mode          config.Mode     `json:"mode"`
	DeclaredMode  config.Mode     `json:"declared_mode"`
	Idle          config.Duration `json:"idle"`
	DeclaredIdle  config.Duration `json:"declared_idle"`
	OverrideSince *time.Time      `json:"override_since"`
	State         State           `json:"state"`
	Error         string          `json:"error,omitempty"`
	Priority      float64         `json:"priority"`
	Heartbeat     bool            `json:"heartbeat"`
	LastActivity  time.Time       `json:"last_activity"`
	Inflight      int             `json:"inflight"`
	// IdleIn is the time left before a pending idle stop; nil when none is
	// pending.
	IdleIn *config.Duration `json:"idle_in,omitempty"`
	// IdleUnarmed marks an on-demand app that is up with no idle stop
	// pending: its clock was disarmed (it was stopped and has seen no
	// request since), so nothing stops it until the next request re-arms it.
	IdleUnarmed bool      `json:"idle_unarmed,omitempty"`
	Evicted     *Eviction `json:"evicted"`
	DependsOn   []string  `json:"depends_on,omitempty"`
	// KeptUpBy names the dependents keeping this app up (no idle stop, no
	// eviction).
	KeptUpBy []string `json:"kept_up_by,omitempty"`
	// Schedule is set only for an app with a schedule.
	Schedule *ScheduleStatus `json:"schedule,omitempty"`
	// Memory is filled in by the daemon, which owns the budget.
	Memory *memory.Breakdown `json:"memory,omitempty"`
}

// Snapshot probes health and returns the app's status. IdleIn (or
// IdleUnarmed) is set only for an on-demand app that is up and not kept up
// by a dependent.
func (a *App) Snapshot(ctx context.Context) Snapshot {
	st := a.State(ctx)
	keptUpBy := a.KeptUpBy()
	a.mu.Lock()
	s := Snapshot{
		Name:         a.cfg.Name,
		Listen:       a.cfg.Listen,
		Upstream:     a.cfg.Upstream,
		Mode:         a.modeLocked(),
		DeclaredMode: a.cfg.Mode,
		Idle:         config.Duration(a.idleLocked()),
		DeclaredIdle: a.cfg.Idle,
		State:        st,
		Error:        a.bootErr,
		Priority:     a.cfg.Priority,
		Heartbeat:    a.cfg.HeartbeatEnabled(),
		Evicted:      a.evicted,
		DependsOn:    a.cfg.DependsOn,
		KeptUpBy:     keptUpBy,
	}
	if a.override != nil {
		since := a.override.Since
		s.OverrideSince = &since
	}
	a.mu.Unlock()
	s.LastActivity = a.activity.LastActivity()
	s.Inflight = a.activity.Inflight()
	s.Schedule = a.scheduleStatus()
	if s.Mode == config.ModeOnDemand && st == Up && len(keptUpBy) == 0 {
		// Only a stop the idle loop would actually make: a disarmed clock (it
		// already stopped the app once) or a request in flight has none.
		if left, ok := a.activity.DeadlineIn(s.Idle.D()); ok {
			d := config.Duration(left)
			s.IdleIn = &d
		} else if s.Inflight == 0 {
			s.IdleUnarmed = true
		}
	}
	return s
}
