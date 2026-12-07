package gh

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

// retryDelays are the waits before each retry of a GitHub API read that hit a
// transient failure.
func retryDelays() []time.Duration { return []time.Duration{time.Second, 3 * time.Second} }

// retry is a RoundTripper that retries reads (GET and HEAD) that fail with a
// network error or a 5xx GitHub gives for a passing outage, such as a 502 from
// its front end. Writes are never retried: they may have taken effect.
type retry struct {
	next   http.RoundTripper
	delays []time.Duration
}

func (t retry) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		return t.next.RoundTrip(req) //nolint:wrapcheck // a transport passes its inner transport's errors through
	}
	for _, d := range t.delays {
		resp, err := t.next.RoundTrip(req)
		if !transient(req.Context(), resp, err) {
			return resp, err //nolint:wrapcheck // as above
		}
		if resp != nil {
			discard(resp)
		}
		if !sleep(req.Context(), d) {
			return nil, fmt.Errorf("waiting to retry: %w", req.Context().Err())
		}
	}
	return t.next.RoundTrip(req) //nolint:wrapcheck // as above
}

// discard reads and closes a response that's being retried, so its connection
// can be reused. A failure only costs that reuse.
func discard(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10)) //nolint:errcheck // see above
	_ = resp.Body.Close()                                         //nolint:errcheck // see above
}

// transient reports whether a read's failure may pass if tried again.
func transient(ctx context.Context, resp *http.Response, err error) bool {
	if err != nil {
		return ctx.Err() == nil
	}
	switch resp.StatusCode {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// sleep waits d, or until ctx is done; it reports whether it waited the full d.
func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
