package gh

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-github/v90/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failing serves the given statuses in turn, then 200, counting requests.
func failing(t *testing.T, statuses ...int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		i := int(n.Add(1)) - 1
		if i < len(statuses) {
			w.WriteHeader(statuses[i])
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

// do sends one request through a retry with millisecond delays and returns
// the final status.
func do(t *testing.T, method, url string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, nil)
	require.NoError(t, err)
	tr := retry{next: http.DefaultTransport, delays: []time.Duration{time.Millisecond, time.Millisecond}}
	resp, err := tr.RoundTrip(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return resp.StatusCode
}

func TestRetry_ReadsRetryTransientErrors(t *testing.T) {
	srv, n := failing(t, http.StatusBadGateway, http.StatusServiceUnavailable)
	assert.Equal(t, http.StatusOK, do(t, http.MethodGet, srv.URL))
	assert.Equal(t, int32(3), n.Load())
}

func TestRetry_GivesUpAfterTheLastDelay(t *testing.T) {
	srv, n := failing(t, http.StatusBadGateway, http.StatusBadGateway, http.StatusBadGateway)
	assert.Equal(t, http.StatusBadGateway, do(t, http.MethodGet, srv.URL), "the last failure is the caller's to report")
	assert.Equal(t, int32(3), n.Load())
}

func TestRetry_LeavesOtherStatusesAlone(t *testing.T) {
	srv, n := failing(t, http.StatusNotFound)
	assert.Equal(t, http.StatusNotFound, do(t, http.MethodGet, srv.URL))
	assert.Equal(t, int32(1), n.Load())
}

func TestRetry_NeverRetriesWrites(t *testing.T) {
	srv, n := failing(t, http.StatusBadGateway)
	assert.Equal(t, http.StatusBadGateway, do(t, http.MethodPost, srv.URL))
	assert.Equal(t, int32(1), n.Load(), "a write may have taken effect")
}

func TestRetry_StopsWhenCancelled(t *testing.T) {
	srv, n := failing(t, http.StatusBadGateway, http.StatusBadGateway)
	ctx, cancel := context.WithCancel(t.Context())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	tr := retry{next: http.DefaultTransport, delays: []time.Duration{time.Hour}}
	go func() {
		for n.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	resp, err := tr.RoundTrip(req) //nolint:bodyclose // no response on cancellation
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, resp)
}

// The client's retries use the real delays: one retry waits a second.
func TestNewClient_RetriesReads(t *testing.T) {
	srv, n := failing(t, http.StatusBadGateway)
	base := srv.URL + "/"
	c, err := NewClient("tok", github.WithURLs(&base, &base))
	require.NoError(t, err)
	_, _, err = c.Repositories.Get(t.Context(), "o", "r")
	require.Error(t, err, "the fake serves no JSON, but it was asked twice")
	assert.Equal(t, int32(2), n.Load())
}
