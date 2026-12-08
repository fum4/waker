package proxy

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fum4/waker/internal/config"
)

func TestWakeThenProxy(t *testing.T) {
	l := newLive(t, nil)
	resp, body := l.do(t, "GET", "/", nil, "Accept", htmlAccept)
	if resp.StatusCode != 503 || resp.Header.Get("X-Robots-Tag") != "noindex" || resp.Header.Get("Retry-After") != "10" {
		t.Fatalf("first request = %d %v", resp.StatusCode, resp.Header)
	}
	contains(t, body, "Powering up the servers")
	contains(t, body, `<p class="name">shop</p>`)
	l.waitUp(t)

	resp, body = l.do(t, "GET", "/page?q=1", nil)
	if body != "app:/page?q=1" || len(resp.Header.Values("Set-Cookie")) != 2 {
		t.Fatalf("proxied = %q, cookies %v", body, resp.Header.Values("Set-Cookie"))
	}
	big := strings.Repeat("x", 200_000)
	if _, body = l.do(t, "POST", "/echo", strings.NewReader(big)); body != big {
		t.Fatalf("200 KB echo came back as %d bytes", len(body))
	}
	if _, body = l.do(t, "POST", "/echo", io.MultiReader(strings.NewReader("ab"), strings.NewReader("cd"))); body != "abcd" {
		t.Fatalf("chunked echo = %q", body)
	}
	if _, body = l.do(t, "GET", "/stream", nil); body != "streamed-body" {
		t.Fatalf("close-delimited stream = %q", body)
	}
	if resp, _ = l.do(t, "POST", "/__waker/active", nil); resp.StatusCode != 204 {
		t.Fatalf("active = %d", resp.StatusCode)
	}
	if resp, _ = l.do(t, "GET", "/__waker/nope", nil); resp.StatusCode != 404 {
		t.Fatalf("unknown reserved = %d", resp.StatusCode)
	}
	if n := l.proc.starts.Load(); n != 1 {
		t.Fatalf("starts = %d", n)
	}
}

func TestIgnoredPathNeverWakes(t *testing.T) {
	l := newLive(t, nil)
	resp, body := l.do(t, "GET", "/poll", nil)
	if resp.StatusCode != 503 || body != `{"state":"asleep"}` || resp.Header.Get("Retry-After") != "10" {
		t.Fatalf("= %d %q", resp.StatusCode, body)
	}
	if l.proc.starts.Load() != 0 {
		t.Fatal("an ignored path woke the app")
	}
}

func TestVisitorsGetOnlyTheirAppsState(t *testing.T) {
	l := newLive(t, nil)
	resp, body := l.do(t, "GET", "/__waker/status", nil, "Accept", htmlAccept)
	if resp.StatusCode != 200 || body != `{"state":"asleep"}` || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("status = %d %q", resp.StatusCode, body)
	}
	if resp, _ = l.do(t, "GET", "/__waker/health", nil); resp.StatusCode != 404 {
		t.Fatalf("health = %d", resp.StatusCode)
	}
}

func TestAssetsAreServedWithoutWaking(t *testing.T) {
	l := newLive(t, nil)
	for path, ctype := range map[string]string{
		"/__waker/font.woff2":   "font/woff2",
		"/__waker/logo":         "image/svg+xml",
		"/__waker/heartbeat.js": "text/javascript; charset=utf-8",
		"/__waker/wait.js":      "text/javascript; charset=utf-8",
	} {
		resp, body := l.do(t, "GET", path, nil)
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != ctype || resp.Header.Get("Cache-Control") != "private, max-age=3600" || body == "" {
			t.Errorf("%s = %d %v", path, resp.StatusCode, resp.Header)
		}
		if resp, _ = l.do(t, "POST", path, nil); resp.StatusCode != 404 {
			t.Errorf("POST %s = %d", path, resp.StatusCode)
		}
	}
	if l.proc.starts.Load() != 0 {
		t.Fatal("an asset woke the app")
	}
}

func TestModeOffAnswersOffline(t *testing.T) {
	l := newLive(t, func(a *config.App) { a.Mode = config.ModeOff })
	resp, body := l.do(t, "GET", "/", nil, "Sec-Fetch-Mode", "navigate")
	if resp.StatusCode != 503 || !strings.Contains(body, "This app is offline") {
		t.Fatalf("= %d %q", resp.StatusCode, body)
	}
	if _, body = l.do(t, "GET", "/__waker/status", nil); body != `{"state":"offline"}` {
		t.Fatalf("status in mode off = %q", body)
	}
	if l.proc.starts.Load() != 0 {
		t.Fatal("mode off woke the app")
	}
}

func TestAbsoluteFormTargetIsStillReserved(t *testing.T) {
	l := newLive(t, nil)
	got := l.raw(t, "GET http://shop/__waker/status HTTP/1.1\r\nHost: shop\r\nConnection: close\r\n\r\n")
	if !strings.HasPrefix(got, "200") || !strings.Contains(got, `{"state":"asleep"}`) || l.proc.starts.Load() != 0 {
		t.Fatalf("= %q", got)
	}
}

type echoed struct {
	Headers [][2]string    `json:"headers"`
	Body    string         `json:"body"`
	Framing map[string]any `json:"framing"`
}

func (e echoed) values(name string) []string {
	var out []string
	for _, p := range e.Headers {
		if p[0] == name {
			out = append(out, p[1])
		}
	}
	return out
}

func rawEcho(t *testing.T, l *live, req string) echoed {
	t.Helper()
	got := l.raw(t, req)
	var e echoed
	if err := json.Unmarshal([]byte(got[strings.Index(got, "\n")+1:]), &e); err != nil {
		t.Fatalf("%v: %q", err, got)
	}
	return e
}

func TestHeadersReachTheAppMinusHopByHop(t *testing.T) {
	l := newLive(t, nil)
	l.app.Wake(t.Context())
	l.waitUp(t)
	e := rawEcho(t, l, "GET /headers HTTP/1.1\r\nHost: shop\r\nCookie: a=1\r\nCookie: b=2\r\n"+
		"Connection: close, X-Secret\r\nX-Secret: 1\r\nKeep-Alive: 5\r\nProxy-Authorization: x\r\nTE: trailers\r\n\r\n")
	if c := e.values("cookie"); len(c) != 2 || c[0] != "a=1" || c[1] != "b=2" {
		t.Fatalf("cookies = %v", c)
	}
	for _, hop := range []string{"x-secret", "keep-alive", "proxy-authorization", "connection"} {
		if v := e.values(hop); len(v) > 0 {
			t.Errorf("%s reached the app: %v", hop, v)
		}
	}
}

func TestChunkedWinsOverContentLength(t *testing.T) {
	l := newLive(t, nil)
	l.app.Wake(t.Context())
	l.waitUp(t)
	e := rawEcho(t, l, "POST /headers HTTP/1.1\r\nHost: shop\r\nConnection: close\r\nTransfer-Encoding: chunked\r\nContent-Length: 999\r\n\r\n3\r\nabc\r\n0\r\n\r\n")
	if e.Body != "abc" || len(e.values("content-length")) > 0 {
		t.Fatalf("= %+v", e)
	}
}

func TestMalformedContentLengthIs400(t *testing.T) {
	l := newLive(t, nil)
	got := l.raw(t, "POST /x HTTP/1.1\r\nHost: shop\r\nContent-Length: abc\r\n\r\n")
	if !strings.HasPrefix(got, "400") || l.proc.starts.Load() != 0 {
		t.Fatalf("= %q", got)
	}
}

func TestConnectionCapAnswers503(t *testing.T) {
	tests := []struct {
		name string
		bare bool
		want func([]byte) bool
	}{
		{"busy JSON", false, func(b []byte) bool { return bytes.HasSuffix(b, []byte(`{"state":"busy"}`)) }},
		{"bare: headers only", true, func(b []byte) bool {
			return bytes.HasSuffix(b, []byte("\r\n\r\n")) && bytes.Contains(b, []byte("Content-Length: 0\r\n")) &&
				!bytes.Contains(b, []byte("Content-Type"))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := overCap(t, tt.bare)
			if !bytes.HasPrefix(got, []byte("HTTP/1.1 503")) || !bytes.Contains(got, []byte("Retry-After: 10\r\n")) || !tt.want(got) {
				t.Fatalf("= %q", got)
			}
		})
	}
}

// overCap fills a cap of one connection and returns what a second one reads.
func overCap(t *testing.T, bare bool) []byte {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.NotFoundHandler()}
	go func() { _ = srv.Serve(LimitListener(ln, 1, bare)) }()
	defer srv.Close()
	hold, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	// No wait needed: Dial returns once the handshake is done, and the accept
	// queue is FIFO, so Accept takes the holder (and the one slot) first.
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	got, _ := io.ReadAll(c)
	return got
}

func TestASlowRequestIsInFlightUntilItEnds(t *testing.T) {
	release := make(chan struct{})
	l := newLiveProc(t, nil, func(p *liveProcess) { p.slow = release })
	l.app.Wake(t.Context())
	l.waitUp(t)
	done := make(chan int)
	go func() {
		resp, _ := l.do(t, "GET", "/slow", nil)
		done <- resp.StatusCode
	}()
	l.waitInflight(t, 1) // /slow answers only once released
	close(release)
	if code := <-done; code != http.StatusOK {
		t.Fatalf("slow = %d", code)
	}
	// The client has the body before the proxy's handler returns and ends
	// the request, so wait for the count to drop rather than read it once.
	l.waitInflight(t, 0)
}

func TestLoopbackProxyPreservesForwardedHeaders(t *testing.T) {
	l := newLive(t, nil)
	l.app.Wake(t.Context())
	l.waitUp(t)
	e := rawEcho(t, l, "GET /headers HTTP/1.1\r\nHost: app.example.test\r\n"+
		"X-Forwarded-For: 100.64.0.5\r\n"+
		"X-Forwarded-Proto: https\r\n"+
		"X-Forwarded-Host: public.example.test\r\n"+
		"Connection: close\r\n\r\n")
	if got := e.values("x-forwarded-for"); len(got) != 1 || got[0] != "100.64.0.5, 127.0.0.1" {
		t.Errorf("X-Forwarded-For = %v, want [100.64.0.5, 127.0.0.1]", got)
	}
	if got := e.values("x-forwarded-proto"); len(got) != 1 || got[0] != "https" {
		t.Errorf("X-Forwarded-Proto = %v, want [https]", got)
	}
	if got := e.values("x-forwarded-host"); len(got) != 1 || got[0] != "public.example.test" {
		t.Errorf("X-Forwarded-Host = %v, want [public.example.test]", got)
	}
}

func TestSetForwardedHeadersTrustsOnlyLoopbackPeers(t *testing.T) {
	target, _ := url.Parse("http://127.0.0.1:9999")
	run := func(remoteAddr string, inHeaders http.Header) http.Header {
		in, _ := http.NewRequest("GET", "http://app.example.test/", nil)
		in.RemoteAddr = remoteAddr
		in.Host = "app.example.test"
		in.Header = inHeaders
		out := in.Clone(t.Context())
		// Match httputil.ReverseProxy's pre-Rewrite strip of incoming X-Forwarded-*.
		out.Header.Del("X-Forwarded-For")
		out.Header.Del("X-Forwarded-Host")
		out.Header.Del("X-Forwarded-Proto")
		pr := &httputil.ProxyRequest{In: in, Out: out}
		pr.SetURL(target)
		pr.Out.Host = pr.In.Host
		setForwardedHeaders(pr)
		return pr.Out.Header
	}

	t.Run("non-loopback IPv4 cannot spoof", func(t *testing.T) {
		h := run("203.0.113.9:54321", http.Header{
			"X-Forwarded-For":   {"1.2.3.4"},
			"X-Forwarded-Proto": {"https"},
			"X-Forwarded-Host":  {"evil.example"},
		})
		if got := h.Get("X-Forwarded-For"); got != "203.0.113.9" {
			t.Errorf("X-Forwarded-For = %q, want 203.0.113.9", got)
		}
		if got := h.Get("X-Forwarded-Proto"); got != "http" {
			t.Errorf("X-Forwarded-Proto = %q, want http", got)
		}
		if got := h.Get("X-Forwarded-Host"); got != "app.example.test" {
			t.Errorf("X-Forwarded-Host = %q, want app.example.test", got)
		}
	})

	t.Run("non-loopback IPv6 cannot spoof", func(t *testing.T) {
		h := run("[2001:db8::1]:54321", http.Header{
			"X-Forwarded-For":   {"1.2.3.4"},
			"X-Forwarded-Proto": {"https"},
		})
		if got := h.Get("X-Forwarded-For"); got != "2001:db8::1" {
			t.Errorf("X-Forwarded-For = %q, want 2001:db8::1", got)
		}
		if got := h.Get("X-Forwarded-Proto"); got != "http" {
			t.Errorf("X-Forwarded-Proto = %q, want http", got)
		}
	})

	t.Run("IPv6 and IPv4-mapped loopback preserve headers", func(t *testing.T) {
		for _, peer := range []string{"[::1]:54321", "[::ffff:127.0.0.1]:54321"} {
			h := run(peer, http.Header{
				"X-Forwarded-For":   {"100.64.0.5"},
				"X-Forwarded-Proto": {"https"},
			})
			if !strings.HasPrefix(h.Get("X-Forwarded-For"), "100.64.0.5, ") {
				t.Errorf("%s: X-Forwarded-For = %q", peer, h.Get("X-Forwarded-For"))
			}
			if got := h.Get("X-Forwarded-Proto"); got != "https" {
				t.Errorf("%s: X-Forwarded-Proto = %q, want https", peer, got)
			}
			if got := h.Get("X-Forwarded-Host"); got != "app.example.test" {
				t.Errorf("%s: X-Forwarded-Host = %q, want app.example.test", peer, got)
			}
		}
	})

	t.Run("loopback without incoming X-Forwarded-Proto defaults to http", func(t *testing.T) {
		h := run("127.0.0.1:54321", http.Header{})
		if got := h.Get("X-Forwarded-For"); got != "127.0.0.1" {
			t.Errorf("X-Forwarded-For = %q, want 127.0.0.1", got)
		}
		if got := h.Get("X-Forwarded-Proto"); got != "http" {
			t.Errorf("X-Forwarded-Proto = %q, want http", got)
		}
	})
}
