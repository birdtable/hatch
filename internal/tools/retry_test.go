package tools

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

// flaky answers each request by the next of turns, the last one for every request after it, and counts them.
func flaky(t *testing.T, turns ...http.HandlerFunc) *server {
	t.Helper()
	s := &server{}
	var next atomic.Int64
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		turns[min(int(next.Add(1)), len(turns))-1](w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

// cut writes head, if any, and then resets the connection.
func cut(t *testing.T, head string) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		_, _ = buf.WriteString(head)
		_ = buf.Flush()
		if tc, ok := conn.(*tls.Conn); ok && head == "" {
			if tcp, ok := tc.NetConn().(*net.TCPConn); ok {
				_ = tcp.SetLinger(0)
				_ = tcp.Close()
				return
			}
		}
		_ = conn.Close()
	}
}

// A download that meets a broken connection or a 5xx is tried again, three times in all; a 404 and a wrong sha256
// are not.
//
// What it costs when this fails: a reset costs a CI job, or a wrong program is asked for again.
func TestAPassingFailureIsTriedAgainAndNoOther(t *testing.T) {
	t.Parallel()
	archive := tarGz(t, entry{name: "dist/zizmor", body: program})
	right := func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive) }
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	for name, c := range map[string]struct {
		turns []http.HandlerFunc
		hits  int64
		code  int
		want  string
	}{
		"a reset":          {[]http.HandlerFunc{cut(t, ""), right}, 2, exitGreen, "trying again (2 of 3)"},
		"a body cut short": {[]http.HandlerFunc{cut(t, "HTTP/1.1 200 OK\r\nContent-Length: 9999\r\n\r\nhalf"), right}, 2, exitGreen, "trying again"},
		"a 503":            {[]http.HandlerFunc{status(503), right}, 2, exitGreen, "503 Service Unavailable; trying again"},
		"a 503 each time":  {[]http.HandlerFunc{status(503)}, 3, exitRed, "503 Service Unavailable (3 tries)"},
		"a redirect to http": {[]http.HandlerFunc{func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://example.invalid/z", http.StatusFound)
		}, right}, 1, exitRed, "not https"},
		"a 404":          {[]http.HandlerFunc{status(404), right}, 1, exitRed, "404 Not Found"},
		"a 429":          {[]http.HandlerFunc{status(429), right}, 1, exitRed, "429"},
		"a wrong sha256": {[]http.HandlerFunc{func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("other")) }, right}, 1, exitRed, "the pin is"},
	} {
		s := flaky(t, c.turns...)
		j := setup(t, s, false, pinsYAML(rightRow("dist/zizmor")(s.URL+"/z.tar.gz", archive)), "zizmor")
		j.waits = []time.Duration{0, 0}
		code, _, errOut := runJob(t, j)
		if code != c.code || s.hits.Load() != c.hits || !strings.Contains(errOut, c.want) {
			t.Errorf("%s: code %d after %d requests, want %d after %d with %q\n%s", name, code, s.hits.Load(), c.code, c.hits, c.want, errOut)
		}
	}
}

// resetting answers every request with half a body and then a reset, without a server.
type resetting struct {
	tries *int
	reset error
}

func (r resetting) RoundTrip(*http.Request) (*http.Response, error) {
	*r.tries++
	body := io.MultiReader(strings.NewReader("half"), iotest.ErrReader(&net.OpError{Op: "read", Net: "tcp", Err: r.reset}))
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}, nil
}

// A reset in the middle of the body is tried again to the limit, and no bytes are handed on.
//
// What it costs when this fails: a reset costs a CI job, or half a program is kept.
func TestAResetInTheBodyIsTriedAgain(t *testing.T) {
	t.Parallel()
	var tries int
	var said strings.Builder
	reset := errors.New("connection reset by peer")
	j := job{client: &http.Client{Transport: resetting{&tries, reset}}, waits: []time.Duration{0, 0}, stderr: &said}
	body, err := downloaded(t.Context(), j, mustParse(t, "https://example.invalid/z"))
	if body != nil || tries != 3 || !errors.Is(err, reset) || !strings.Contains(err.Error(), "(3 tries)") {
		t.Fatalf("%d tries, %q, %v", tries, body, err)
	}
}

// refusing fails every request as it does when no connection could be made.
type refusing struct {
	tries *int
	said  string
}

func (r refusing) RoundTrip(*http.Request) (*http.Response, error) {
	*r.tries++
	return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New(r.said)}
}

// A connection reset while it is being made is tried again; a refused one is not.
//
// What it costs when this fails: a reset costs a CI job.
func TestAResetWhileConnectingIsTriedAgain(t *testing.T) {
	t.Parallel()
	for said, want := range map[string]int{
		"connect: connection reset by peer":                                         3,
		"connectex: An existing connection was forcibly closed by the remote host.": 3,
		"connect: connection refused":                                               1,
	} {
		var tries int
		var out strings.Builder
		j := job{client: &http.Client{Transport: refusing{&tries, said}}, waits: []time.Duration{0, 0}, stderr: &out}
		if _, err := downloaded(t.Context(), j, mustParse(t, "https://example.invalid/z")); err == nil || tries != want {
			t.Errorf("%s: %d tries, want %d: %v", said, tries, want, err)
		}
	}
}

// A try that times out is tried again; a certificate that does not verify is not.
//
// What it costs when this fails: a slow host costs a CI job, or a false host is asked again.
func TestATimeoutIsTriedAgainAndABadCertificateIsNot(t *testing.T) {
	t.Parallel()
	var slow atomic.Bool
	slow.Store(true)
	s := flaky(t, func(w http.ResponseWriter, r *http.Request) {
		if slow.Load() {
			<-r.Context().Done()
			// A return would answer 200 with no body, which a client that is still closing can read.
			panic(http.ErrAbortHandler)
		}
		_, _ = w.Write([]byte("ok"))
	})
	client := s.client()
	client.Timeout = 200 * time.Millisecond
	var said strings.Builder
	// The line about the next try is written before it starts: from there the server answers and the limit is long.
	j := job{client: client, waits: []time.Duration{0, 0}, stderr: writer(func(p []byte) (int, error) {
		slow.Store(false)
		client.Timeout = time.Minute
		return said.Write(p)
	})}
	body, err := downloaded(t.Context(), j, mustParse(t, s.URL+"/z"))
	if err != nil || string(body) != "ok" || !strings.Contains(said.String(), "(2 of 3)") || strings.Contains(said.String(), "(3 of 3)") {
		t.Fatalf("%q, %v\n%s", body, err, said.String())
	}
	said.Reset()
	j.client = newClient() // it does not trust the test server
	if _, err := downloaded(t.Context(), j, mustParse(t, s.URL+"/z")); err == nil || said.Len() != 0 {
		t.Fatalf("%v\n%s", err, said.String())
	}
}

// The end of the context ends the wait, and no further try is made.
//
// What it costs when this fails: a cancelled fetch goes on asking.
func TestTheContextsEndEndsTheTries(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := flaky(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	var said strings.Builder
	j := job{client: s.client(), waits: []time.Duration{time.Hour, time.Hour}, stderr: writer(func(p []byte) (int, error) {
		cancel()
		return said.Write(p)
	})}
	_, err := downloaded(ctx, j, mustParse(t, s.URL+"/z"))
	if err == nil || s.hits.Load() != 1 {
		t.Fatalf("%d requests, %v\n%s", s.hits.Load(), err, said.String())
	}
}

type writer func([]byte) (int, error)

func (w writer) Write(p []byte) (int, error) { return w(p) }
