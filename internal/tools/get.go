package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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

// httpsRedirect refuses a redirect that is not https, and the sixth redirect.
// The url it names is printed with no userinfo.
func httpsRedirect(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("refused a redirect to %s, which is not https", shown(req.URL))
	}
	if len(via) > maxRedirects {
		return fmt.Errorf("more than %d redirects", maxRedirects)
	}
	return nil
}

// download is the body at u, fetched with client: https only, a 200 answer,
// and at most maxBytes. An error never carries u's userinfo: the error the
// client gives names the url it asked for, so only its cause is kept.
func download(ctx context.Context, client *http.Client, u *url.URL) (body []byte, err error) {
	if u.Scheme != "https" {
		return nil, fmt.Errorf("refused %s, which is not https", shown(u))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("the request could not be made")
	}
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, err
	}
	defer func() { err = errors.Join(err, resp.Body.Close()) }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the answer was %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err == nil && len(b) > maxBytes {
		return nil, fmt.Errorf("refused: more than %d bytes", maxBytes)
	}
	return b, err
}
