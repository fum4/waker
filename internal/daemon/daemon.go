// Package daemon is `waker serve`: it builds every app from the config,
// binds each app's listener and the control socket, boots on-mode apps and
// runs the idle loop until its context ends.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/fum4/waker/internal/app"
	"github.com/fum4/waker/internal/boot"
	"github.com/fum4/waker/internal/clock"
	"github.com/fum4/waker/internal/config"
	"github.com/fum4/waker/internal/control"
	"github.com/fum4/waker/internal/idle"
	"github.com/fum4/waker/internal/memory"
	"github.com/fum4/waker/internal/pages"
	"github.com/fum4/waker/internal/proxy"
	"github.com/fum4/waker/internal/state"
)

// ShutdownTimeout bounds draining visitor connections on exit.
const ShutdownTimeout = 5 * time.Second

// Daemon is a running waker.
type Daemon struct {
	cfg   *config.Config
	log   *slog.Logger
	pages map[string]*pages.Pages // per app: each has its own branding and page files
	sig   idle.Signal
	all   []*app.App
	// stopOrder is every app, dependents before their dependencies.
	stopOrder []*app.App
	procs     map[string]*boot.Process

	avail   memory.Available
	budget  *memory.Budget
	sampler *memory.Sampler

	mu        sync.Mutex
	overrides map[string]state.Override
	peaks     map[string]state.Peak
	listening []*app.App // apps whose listener bound, in config order
	managed   []*app.App
	skipped   map[string]string

	// ready runs once the listeners and the control socket are up.
	ready func()
}

// OnReady sets f to run once Run is serving (the listeners and the
// control socket are up); serve clears an update's marker there.
func (d *Daemon) OnReady(f func()) { d.ready = f }

// New builds the apps; it binds nothing yet.
func New(cfg *config.Config, log *slog.Logger) (*Daemon, error) {
	return newWithClock(cfg, log, clock.Real{})
}

// newWithClock is New with the apps' clock injected (tests use a Fake).
func newWithClock(cfg *config.Config, log *slog.Logger, clk clock.Clock) (*Daemon, error) {
	d := &Daemon{cfg: cfg, log: log, pages: map[string]*pages.Pages{}, sig: idle.NewSignal(), skipped: map[string]string{},
		procs: map[string]*boot.Process{}}
	avail, err := memory.ForSource(cfg.Resources.AvailableSource)
	if err != nil {
		return nil, err
	}
	d.avail = avail
	for _, ac := range cfg.Apps {
		if ac.Worker() {
			continue
		}
		pg, err := pages.New(ac)
		if err != nil {
			return nil, fmt.Errorf("app %s: %w", ac.Name, err)
		}
		d.pages[ac.Name] = pg
	}
	d.overrides = d.loadOverrides()
	gate := d.newGate()
	for _, ac := range cfg.Apps {
		var o *state.Override
		if v, ok := d.overrides[ac.Name]; ok {
			o = &v
		}
		proc := boot.New(ac)
		d.procs[ac.Name] = proc
		var unitDown func(context.Context) (string, bool)
		if ac.SystemdUnit != "" {
			unit := ac.SystemdUnit
			unitDown = func(ctx context.Context) (string, bool) {
				return boot.SystemdUnitDown(ctx, unit)
			}
		}
		d.all = append(d.all, app.New(ac, app.Deps{
			Clock:    clk,
			Process:  proc,
			Gate:     gate,
			Notify:   d.sig.Notify,
			Persist:  d.persist,
			OnStop:   d.recordPeak,
			UnitDown: unitDown,
			Log:      log,
		}, o))
	}
	d.stopOrder = wireDependencies(d.all)
	return d, nil
}

// Run serves until ctx ends, then drains connections and stops every app
// this waker started (its children would otherwise be orphaned).
func (d *Daemon) Run(ctx context.Context) error {
	servers := d.listen()
	if len(d.managed) == 0 {
		return errors.New("no app listener could bind")
	}
	ctl, err := control.Listen(d.cfg.ControlSocket)
	if err != nil {
		return err
	}
	ctlSrv := &http.Server{Handler: control.Handler(d, d.log), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = ctlSrv.Serve(ctl) }()
	servers = append(servers, ctlSrv)
	d.log.Info("waker serving", "apps", len(d.managed), "listeners", len(d.listening), "control", d.cfg.ControlSocket)
	for _, a := range d.managed {
		if a.Mode() == config.ModeOn {
			a.Wake(ctx)
		}
	}
	if d.ready != nil {
		d.ready()
	}
	go d.sample(ctx)
	idle.Loop(ctx, d.sig, d.step)

	shutdown, cancel := context.WithTimeout(context.Background(), ShutdownTimeout)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shutdown)
	}
	// A dependent may still need its dependencies while it stops.
	for _, a := range d.stopOrder {
		a.Wait()
		if a.Started() {
			a.Stop("waker shutting down")
		}
	}
	return nil
}

func (d *Daemon) listen() []*http.Server {
	var servers []*http.Server
	for _, a := range d.all {
		ac := a.Config()
		if ac.Worker() {
			d.managed = append(d.managed, a)
			continue
		}
		ln, err := net.Listen("tcp", ac.Listen)
		if err != nil {
			d.log.Warn("listener skipped: the app stays unmanaged", "app", ac.Name, "err", err)
			d.skipped[ac.Name] = err.Error()
			continue
		}
		h, err := proxy.New(a, d.pages[ac.Name], d.cfg.TrustForwardedHeaders, d.log)
		if err != nil {
			ln.Close()
			d.skipped[ac.Name] = err.Error()
			continue
		}
		srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
		go func() { _ = srv.Serve(proxy.LimitListener(ln, proxy.MaxConnections, ac.Pages.Bare)) }()
		servers = append(servers, srv)
		d.listening = append(d.listening, a)
		d.managed = append(d.managed, a)
	}
	return servers
}

// step stops whatever is due, follows schedule windows, and returns the
// time to the next deadline or window boundary.
func (d *Daemon) step() time.Duration {
	next := idle.MaxSleep
	for _, a := range d.ticked() {
		func() {
			defer func() {
				if r := recover(); r != nil {
					d.log.Error("idle tick crashed", "app", a.Name(), "panic", r)
				}
			}()
			a.Tick()
		}()
		if left, ok := a.NextEventIn(); ok {
			next = min(next, left)
		}
	}
	return next
}
