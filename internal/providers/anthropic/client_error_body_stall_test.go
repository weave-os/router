package anthropic_test

// A buffered upstream error must not hang when the upstream sends error
// headers and then stops sending the body: the read is bounded by the idle
// watchdog so failover to the next binding can start.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const errorBodyStallDeadline = 3 * time.Second

// writeStalledErrorBody promises a 4 KiB body after the status line, then
// sends nothing until release closes or the client goes away.
func writeStalledErrorBody(w http.ResponseWriter, r *http.Request, status int, release <-chan struct{}) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", "4096")
	w.WriteHeader(status)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	select {
	case <-release:
	case <-r.Context().Done():
	}
}

func TestProxy_StalledErrorBodyDoesNotHang(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeStalledErrorBody(w, r, http.StatusServiceUnavailable, release)
	}))
	defer upstream.Close()
	defer close(release)

	c := anthropic.NewClientWithStallTimeouts("test-key", upstream.URL, 100*time.Millisecond, 0)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	ctx, cancel := context.WithTimeout(context.Background(), errorBodyStallDeadline)
	defer cancel()

	start := time.Now()
	err := c.Proxy(ctx, router.Decision{Model: catalog.ModelIDClaudeHaiku45.String()}, messagesPrep(), rec, clientReq)
	elapsed := time.Since(start)

	var upstreamErr *providers.UpstreamErrorResponse
	require.ErrorAs(t, err, &upstreamErr)
	assert.Equal(t, http.StatusServiceUnavailable, upstreamErr.Status)
	assert.True(t, providers.IsRetryable(err))
	assert.Less(t, elapsed, time.Second, "the error-body read must end at the idle threshold, not the request deadline")
	assert.Zero(t, rec.Body.Len(), "buffered upstream errors must not touch the client writer")
}

func TestProxy_StalledNotFoundBodyStillTriesAlternateGatewayURL(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	var paths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/v1/v1/messages" {
			// gzip makes the transport read the gzip header under a lock
			// that Body.Close also takes, so closing the body cannot
			// unblock this read; only cancelling the attempt can.
			w.Header().Set("Content-Encoding", "gzip")
			writeStalledErrorBody(w, r, http.StatusNotFound, release)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg_1","type":"message"}`)
	}))
	defer upstream.Close()
	defer close(release)

	c := anthropic.NewClientWithStallTimeouts("test-key", upstream.URL+"/v1", 100*time.Millisecond, 0)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	ctx, cancel := context.WithTimeout(context.Background(), errorBodyStallDeadline)
	defer cancel()

	start := time.Now()
	err := c.Proxy(ctx, router.Decision{Model: catalog.ModelIDClaudeHaiku45.String()}, messagesPrep(), rec, clientReq)
	elapsed := time.Since(start)

	require.NoError(t, err, "a stalled 404 body must not poison the context the alternate URL is tried with")
	mu.Lock()
	assert.Equal(t, []string{"/v1/v1/messages", "/v1/messages"}, paths)
	mu.Unlock()
	assert.Equal(t, `{"id":"msg_1","type":"message"}`, rec.Body.String())
	assert.Less(t, elapsed, time.Second)
}
