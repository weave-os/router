package openaicompat_test

// A buffered upstream error must not hang when the upstream sends error
// headers and then stops sending the body: the read is bounded by the idle
// watchdog so failover to the next binding can start.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProxy_StalledErrorBodyDoesNotHang(t *testing.T) {
	// Upstream promises a 4 KiB body after the 502 status line, then sends
	// nothing until release closes or the client goes away.
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(http.StatusBadGateway)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()
	defer close(release)

	c := openaicompat.NewClientWithStallTimeouts("test-key", upstream.URL, 100*time.Millisecond, 0)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	prep := providers.PreparedRequest{Body: []byte(`{"model":"m","stream":true}`), Headers: make(http.Header)}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	start := time.Now()
	err := c.Proxy(ctx, router.Decision{Model: "m"}, prep, rec, clientReq)
	elapsed := time.Since(start)

	var upstreamErr *providers.UpstreamErrorResponse
	require.ErrorAs(t, err, &upstreamErr)
	assert.Equal(t, http.StatusBadGateway, upstreamErr.Status)
	assert.True(t, providers.IsRetryable(err))
	assert.Less(t, elapsed, time.Second, "the error-body read must end at the idle threshold, not the request deadline")
	assert.Zero(t, rec.Body.Len(), "buffered upstream errors must not touch the client writer")
}
