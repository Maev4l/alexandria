package resolvers

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"

	"alexandria.isnan.eu/functions/api/ports"
	"github.com/corpix/uarand"
)

// get sends a GET carrying header and a random browser user agent. The context
// bounds the whole exchange, the reading of the body included.
func get(ctx context.Context, client *http.Client, url string, header http.Header) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if header != nil {
		// Cloned because one header may serve several requests at once.
		request.Header = header.Clone()
	}
	request.Header.Set("User-Agent", uarand.GetRandom())
	return client.Do(request)
}

// failed is the answer of a source that could not say whether it knows the book.
// status is 0 when no HTTP answer came.
func failed(status int, err error) ports.BookAnswer {
	return ports.BookAnswer{Outcome: ports.BookFailed, Status: status, Err: err}
}

// isTimeout checks if an error is a timeout (context deadline, http timeout, or net timeout)
func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if os.IsTimeout(err) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return false
}
