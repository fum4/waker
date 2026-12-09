// Package proxy is the HTTP front of one app: it forwards to the upstream
// when the app is up, wakes it on a refused connection, and answers with a
// page (browsers) or {"state": …} JSON (everything else) while it is not up.
//
// Forwarding is httputil.ReverseProxy: streaming both ways, hop-by-hop and
// Connection-named headers stripped, multi-value headers kept, chunked and
// Content-Length bodies handled by net/http, WebSocket upgrades tunnelled.
package proxy

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/fum4/waker/internal/app"
	"github.com/fum4/waker/internal/config"
	"github.com/fum4/waker/internal/pages"
)

// ReservedPrefix is never forwarded: the waker answers these paths itself,
// in every mode and state.
const ReservedPrefix = "/__waker/"

// UpstreamDialTimeout bounds connecting to the app.
const UpstreamDialTimeout = 5 * time.Second

// setForwardedHeaders populates X-Forwarded-{For,Host,Proto}. ReverseProxy
// has already stripped the incoming ones from pr.Out. By default (trust
// false) pr.SetXForwarded writes fresh ones from the request: the peer's
// address, its Host and http. Only with trust_forwarded_headers and a
// loopback peer (a local reverse proxy such as cloudflared, Tailscale Serve,
// nginx, or Caddy) are the incoming headers kept, our peer appended to
// X-Forwarded-For. Trust is opt-in because a proxy that passes the client's
// own X-Forwarded-Host through (cloudflared does) makes it client-controlled.
func setForwardedHeaders(pr *httputil.ProxyRequest, trust bool) {
	if !trust || !isLoopbackPeer(pr.In.RemoteAddr) {
		pr.SetXForwarded()
		return
	}
	if xff := pr.In.Header["X-Forwarded-For"]; len(xff) > 0 {
		pr.Out.Header["X-Forwarded-For"] = append([]string(nil), xff...)
	}
	pr.SetXForwarded()
	if xfh := pr.In.Header.Get("X-Forwarded-Host"); xfh != "" {
		pr.Out.Header.Set("X-Forwarded-Host", xfh)
	}
	if xfp := pr.In.Header.Get("X-Forwarded-Proto"); xfp != "" {
		pr.Out.Header.Set("X-Forwarded-Proto", xfp)
	}
}

func isLoopbackPeer(remoteAddr string) bool {
	if ap, err := netip.ParseAddrPort(remoteAddr); err == nil {
		return ap.Addr().Unmap().IsLoopback()
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Unmap().IsLoopback()
}

// Handler fronts one app.
type Handler struct {
	app    *app.App
	pages  *pages.Pages
	rp     *httputil.ReverseProxy
	ignore map[string]bool
	log    *slog.Logger
}

type retriedKey struct{}

// incomingKey holds the visitor's request as the handler received it. The
// ErrorHandler is given ReverseProxy's outgoing copy, whose X-Forwarded-*
// were already rewritten: a retry must start again from the original, or
// the peer is appended to X-Forwarded-For twice.
type incomingKey struct{}

// New builds the handler for a. trustForwarded is the instance's
// trust_forwarded_headers.
func New(a *app.App, p *pages.Pages, trustForwarded bool, log *slog.Logger) (*Handler, error) {
	cfg := a.Config()
	target, err := url.Parse(cfg.Upstream)
	if err != nil {
		return nil, err
	}
	h := &Handler{app: a, pages: p, ignore: map[string]bool{}, log: log.With("app", cfg.Name)}
	for _, path := range cfg.IdleIgnore {
		h.ignore[path] = true
	}
	h.rp = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = pr.In.Host // the app sees the visitor's Host
			setForwardedHeaders(pr, trustForwarded)
			if v, _ := pr.In.Context().Value(pageLoadKey{}).(bool); v {
				pr.Out.Header.Set("Accept-Encoding", "identity") // so the page can be injected
			}
		},
		Transport: &http.Transport{
			Proxy:               nil, // never through an env proxy: the upstream is local
			DialContext:         (&net.Dialer{Timeout: UpstreamDialTimeout}).DialContext,
			DisableCompression:  true, // pass the app's encoding through untouched
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     90 * time.Second,
		},
		FlushInterval:  -1, // stream: flush every write
		ModifyResponse: injectHeartbeat,
		ErrorHandler:   h.upstreamError,
	}
	return h, nil
}

// ServeHTTP routes a visitor request.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, ReservedPrefix) {
		h.reserved(w, r)
		return
	}
	if h.app.Mode() == config.ModeOff {
		h.page(w, r, http.StatusServiceUnavailable, pages.Offline)
		return
	}
	h.forward(w, r, false)
}

// forward proxies r, counting it as activity unless its path is ignored.
func (h *Handler) forward(w http.ResponseWriter, r *http.Request, retried bool) {
	// Stream both ways: without this, HTTP/1 stops reading the request body
	// once the response starts, truncating uploads to echo-style apps.
	_ = http.NewResponseController(w).EnableFullDuplex()
	if !h.ignore[r.URL.Path] {
		act := h.app.Activity()
		act.Begin()
		defer act.End()
	}
	if !retried && r.Body != nil && r.Body != http.NoBody {
		r.Body = &replayableBody{rc: r.Body}
	}
	ctx := context.WithValue(r.Context(), retriedKey{}, retried)
	ctx = context.WithValue(ctx, incomingKey{}, r)
	if h.isPageLoad(r) {
		ctx = markPageLoad(ctx)
	}
	h.rp.ServeHTTP(w, r.WithContext(ctx))
}

// upstreamError runs before anything was written to w. A refused connection
// means the app is down: wake it (unless the path is ignored) and answer
// with its state; it may have just come up, then forward once more.
func (h *Handler) upstreamError(w http.ResponseWriter, r *http.Request, err error) {
	if in, ok := r.Context().Value(incomingKey{}).(*http.Request); ok {
		r = in.WithContext(r.Context())
	}
	var op *net.OpError
	if !errors.As(err, &op) || op.Op != "dial" {
		if !errors.Is(err, context.Canceled) {
			h.log.Warn("upstream error", "method", r.Method, "path", r.URL.Path, "err", err)
		}
		h.page(w, r, http.StatusBadGateway, pages.Down)
		return
	}
	// The request may have waited out a mode-off stop: never wake an off app.
	if h.app.Mode() == config.ModeOff {
		h.page(w, r, http.StatusServiceUnavailable, pages.Offline)
		return
	}
	if h.ignore[r.URL.Path] {
		st := app.Down
		if h.app.Mode() == config.ModeOnDemand {
			st = app.Asleep
		}
		h.page(w, r, http.StatusServiceUnavailable, string(st))
		return
	}
	st := h.app.Wake(r.Context())
	if st == app.Starting && h.holds(r) {
		var ok bool
		if st, ok = h.hold(w, r); !ok {
			return
		}
	}
	if st != app.Up {
		h.page(w, r, http.StatusServiceUnavailable, string(st))
		return
	}
	// Forward once more, unless a body was already (partly) sent.
	if retried, _ := r.Context().Value(retriedKey{}).(bool); retried || !replayable(r) {
		h.page(w, r, http.StatusBadGateway, pages.Down)
		return
	}
	h.forward(w, r, true)
}
