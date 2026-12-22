package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"strings"
	"time"
)

// retryWaits are the waits between the tries of one download: three tries in all.
func retryWaits() []time.Duration { return []time.Duration{time.Second, 3 * time.Second} }

// passing is a download's failure that another try may not meet: a connection that broke, a timeout or a 5xx answer.
type passing struct{ error }

func (p passing) Unwrap() error { return p.error }

// broke is err as passing when it says the connection broke or a try timed out, and err itself otherwise: a
// certificate that does not verify, a refused redirect or a header that cannot be parsed is the same next time.
func broke(err, as error) error {
	var ne net.Error
	var op *net.OpError
	switch {
	case errors.As(err, &ne) && ne.Timeout(),
		errors.As(err, &op) && (op.Op == "read" || op.Op == "write"),
		errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF),
		errors.As(err, &op) && op.Op == "dial" && wasReset(op.Err),
		// The standard library exports no type for what HTTP/2 says of a stream or connection it lost.
		strings.Contains(err.Error(), "http2: client connection lost"), strings.Contains(err.Error(), "http2: server sent GOAWAY"),
		strings.Contains(err.Error(), "stream error: "):
		return passing{as}
	}
	return as
}

// wasReset is whether err says the other end reset the connection while it was being made, as a refused one does
// not. The words are the system's own: macOS and Linux have the first, Windows the second.
func wasReset(err error) bool {
	said := err.Error()
	return strings.Contains(said, "connection reset by peer") || strings.Contains(said, "forcibly closed by the remote host")
}

// downloaded is download, tried again after each of waits for a failure that may pass, while ctx lasts. A try that is
// repeated says so on stderr, and the last failure says how many tries there were.
func downloaded(ctx context.Context, j job, u *url.URL) ([]byte, error) {
	for tries := 1; ; tries++ {
		body, err := download(ctx, j.client, u)
		if err == nil {
			return body, nil
		}
		var p passing
		again := errors.As(err, &p) && tries <= len(j.waits) && ctx.Err() == nil
		if again {
			log.New(j.stderr, "hatch tools: ", 0).Printf("%s: %v; trying again (%d of %d)\n", shown(u), err, tries+1, len(j.waits)+1)
			select {
			case <-ctx.Done():
			case <-time.After(j.waits[tries-1]):
				continue
			}
		}
		if tries > 1 {
			err = fmt.Errorf("%w (%d tries)", err, tries)
		}
		return nil, err
	}
}
