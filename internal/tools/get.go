package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync/atomic"
	"time"
)

// maxRedirects is the most redirects a fetch follows.
const maxRedirects = 5

// fetchTimeout is how long one download may take, redirects included.
const fetchTimeout = 10 * time.Minute

// newClient is the client a fetch uses: the standard library's transport,
// which reads the proxy from the environment as it always does and nothing
// more, with every redirect held to https and to at most maxRedirects.
func newClient() *http.Client {
	return &http.Client{Timeout: fetchTimeout, CheckRedirect: httpsRedirect}
}

// redirectRefused is hatch's own refusal of a redirect: its words are hatch's, and the url in them
// went through shown, so it is printed as it is.
type redirectRefused struct{ why string }

func (r *redirectRefused) Error() string { return r.why }

// errLocationUnread is every other error from a redirect step. net/http names the raw Location
// header when it cannot parse it, query and all, so nothing of that error is printed.
var errLocationUnread = errors.New("a redirect was refused: its Location could not be read")

// errAnswerUnread is an error from reading an answer's head: net/http quotes a header line it
// cannot read, a Location with a control byte among them, so nothing of that error is printed.
var errAnswerUnread = errors.New("the answer was refused: its header could not be read")

// httpsRedirect refuses a redirect that is not https, and the sixth redirect.
// The url it names is printed by shown.
func httpsRedirect(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return &redirectRefused{fmt.Sprintf("refused a redirect to %s, which is not https", shown(req.URL))}
	}
	if len(via) > maxRedirects {
		return &redirectRefused{fmt.Sprintf("more than %d redirects", maxRedirects)}
	}
	return nil
}

// lastAnswer is a transport that keeps, for the last request it carried, whether a byte of the
// answer arrived and whether the answer was a redirect. An error after an answer arrived can quote
// its headers; an error after a redirect is from the redirect step.
type lastAnswer struct {
	base       http.RoundTripper
	answered   atomic.Bool
	redirected bool
}

func (l *lastAnswer) RoundTrip(req *http.Request) (*http.Response, error) {
	l.answered.Store(false)
	trace := &httptrace.ClientTrace{GotFirstResponseByte: func() { l.answered.Store(true) }}
	resp, err := l.base.RoundTrip(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	l.redirected = err == nil && resp.StatusCode >= 300 && resp.StatusCode < 400
	return resp, err
}

// answerWas is the error for an answer that is not 200: its code and the standard library's
// words for it, never the server's own reason phrase, which can carry terminal escapes or an
// echoed query.
func answerWas(code int) error {
	if text := http.StatusText(code); text != "" {
		return fmt.Errorf("the answer was %d %s", code, text)
	}
	return fmt.Errorf("the answer was %d", code)
}

// download is the body at u, fetched with client: https only, a 200 answer,
// and at most maxBytes. An error never carries u's userinfo or query: the error
// the client gives names the url it asked for, so only its cause is kept, and
// an error once an answer has arrived (a redirect step that is not hatch's own
// refusal, or a head that cannot be read) is one fixed line, since its cause
// can quote the raw Location header.
func download(ctx context.Context, client *http.Client, u *url.URL) (body []byte, err error) {
	if u.Scheme != "https" {
		return nil, fmt.Errorf("refused %s, which is not https", shown(u))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("the request could not be made")
	}
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	last := &lastAnswer{base: base}
	c := *client
	c.Transport = last
	resp, err := c.Do(req)
	if err != nil {
		var refused *redirectRefused
		var ue *url.Error
		switch {
		case errors.As(err, &refused):
			return nil, refused
		case last.redirected:
			return nil, errLocationUnread
		case last.answered.Load():
			return nil, broke(err, errAnswerUnread)
		case errors.As(err, &ue):
			return nil, broke(err, ue.Err)
		}
		return nil, broke(err, err)
	}
	defer func() { err = errors.Join(err, resp.Body.Close()) }()
	if resp.StatusCode >= http.StatusInternalServerError {
		return nil, passing{answerWas(resp.StatusCode)}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, answerWas(resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		// A body cut short is thrown away whole.
		return nil, passing{err}
	}
	if len(b) > maxBytes {
		return nil, fmt.Errorf("refused: more than %d bytes", maxBytes)
	}
	return b, nil
}
