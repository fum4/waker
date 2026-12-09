package proxy

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"testing"
)

// spoofed is what a client sends through a proxy that passes its headers on.
const spoofed = "X-Forwarded-For: 100.64.0.5\r\nX-Forwarded-Proto: https\r\nX-Forwarded-Host: public.example.test\r\n"

type forwarded struct{ xff, host, proto string }

func (e echoed) forwarded(t *testing.T) forwarded {
	t.Helper()
	one := func(name string) string {
		v := e.values(name)
		if len(v) != 1 {
			t.Fatalf("%s = %v, want exactly one value", name, v)
		}
		return v[0]
	}
	return forwarded{one("x-forwarded-for"), one("x-forwarded-host"), one("x-forwarded-proto")}
}

var (
	// trusted: the loopback proxy's headers kept, our peer appended once.
	trusted = forwarded{"100.64.0.5, 127.0.0.1", "public.example.test", "https"}
	// own: waker's own, from the request; the incoming ones ignored.
	own = forwarded{"127.0.0.1", "app.example.test", "http"}
)

func TestForwardedHeadersOfAnUpApp(t *testing.T) {
	for _, tt := range []struct {
		trust bool
		want  forwarded
	}{{false, own}, {true, trusted}} {
		l := newLiveTrust(t, tt.trust, nil, func(*liveProcess) {})
		l.app.Wake(t.Context())
		l.waitUp(t)
		e := rawEcho(t, l, "GET /headers HTTP/1.1\r\nHost: app.example.test\r\n"+spoofed+"Connection: close\r\n\r\n")
		if got := e.forwarded(t); got != tt.want {
			t.Errorf("trust %v: forwarded = %+v, want %+v", tt.trust, got, tt.want)
		}
	}
}

// The held request is forwarded a second time once the app is up: it must
// carry the same headers as a request to an up app, the peer appended once.
func TestForwardedHeadersOfAHeldRequest(t *testing.T) {
	for _, tt := range []struct {
		trust bool
		want  forwarded
	}{{false, own}, {true, trusted}} {
		l := newLiveTrust(t, tt.trust, nil, func(*liveProcess) {})
		e := rawEcho(t, l, "GET /headers HTTP/1.1\r\nHost: app.example.test\r\n"+spoofed+"Connection: close\r\n\r\n")
		if got := e.forwarded(t); got != tt.want {
			t.Errorf("trust %v: forwarded = %+v, want %+v", tt.trust, got, tt.want)
		}
		if n := l.proc.starts.Load(); n != 1 {
			t.Fatalf("trust %v: starts = %d", tt.trust, n)
		}
	}
}

func TestSetForwardedHeaders(t *testing.T) {
	target, _ := url.Parse("http://127.0.0.1:9999")
	run := func(trust bool, remoteAddr string, in http.Header) http.Header {
		req, _ := http.NewRequest("GET", "http://app.example.test/", nil)
		req.RemoteAddr, req.Host, req.Header = remoteAddr, "app.example.test", in
		out := req.Clone(t.Context())
		// Match httputil.ReverseProxy's pre-Rewrite strip of incoming X-Forwarded-*.
		out.Header.Del("X-Forwarded-For")
		out.Header.Del("X-Forwarded-Host")
		out.Header.Del("X-Forwarded-Proto")
		pr := &httputil.ProxyRequest{In: req, Out: out}
		pr.SetURL(target)
		pr.Out.Host = pr.In.Host
		setForwardedHeaders(pr, trust)
		return pr.Out.Header
	}
	sent := func() http.Header {
		return http.Header{
			"X-Forwarded-For":   {"100.64.0.5"},
			"X-Forwarded-Proto": {"https"},
			"X-Forwarded-Host":  {"public.example.test"},
		}
	}
	got := func(h http.Header) forwarded {
		return forwarded{h.Get("X-Forwarded-For"), h.Get("X-Forwarded-Host"), h.Get("X-Forwarded-Proto")}
	}
	tests := []struct {
		name  string
		trust bool
		peer  string
		in    http.Header
		want  forwarded
	}{
		{"off: a loopback proxy's headers are ignored", false, "127.0.0.1:5", sent(), own},
		{"off: IPv6 loopback too", false, "[::1]:5", sent(), forwarded{"::1", "app.example.test", "http"}},
		{"off: a remote peer", false, "203.0.113.9:5", sent(), forwarded{"203.0.113.9", "app.example.test", "http"}},
		{"on: a remote peer is never trusted", true, "203.0.113.9:5", sent(), forwarded{"203.0.113.9", "app.example.test", "http"}},
		{"on: IPv6 remote peer", true, "[2001:db8::1]:5", sent(), forwarded{"2001:db8::1", "app.example.test", "http"}},
		{"on: IPv4 loopback", true, "127.0.0.1:5", sent(), trusted},
		{"on: IPv6 loopback", true, "[::1]:5", sent(), forwarded{"100.64.0.5, ::1", "public.example.test", "https"}},
		{"on: IPv4-mapped loopback", true, "[::ffff:127.0.0.1]:5", sent(), forwarded{"100.64.0.5, ::ffff:127.0.0.1", "public.example.test", "https"}},
		{"on: loopback sending none gets waker's own", true, "127.0.0.1:5", http.Header{}, own},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if g := got(run(tt.trust, tt.peer, tt.in)); g != tt.want {
				t.Errorf("forwarded = %+v, want %+v", g, tt.want)
			}
		})
	}
}
