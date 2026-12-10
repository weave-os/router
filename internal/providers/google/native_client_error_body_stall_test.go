package google_test

// A buffered upstream error must not hang when the upstream sends error
// headers and then stops sending the body: the read is bounded by the idle
// watchdog so failover to the next binding can start. Covers both the
// Generative Language and the Cloud Code (OAuth) paths.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/google"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stalledErrorBodyServer promises a 4 KiB body after a 503 status line, then
// sends nothing until the test ends or the client goes away.
func stalledErrorBodyServer(t *testing.T) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(http.StatusServiceUnavailable)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(func() { close(release) })
	return upstream
}

func assertStalledErrorBodyReturnsPromptly(t *testing.T, ctx context.Context, c *google.NativeClient) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(""))
	prep := providers.PreparedRequest{Body: []byte(`{"contents":[]}`), Headers: make(http.Header)}

	start := time.Now()
	err := c.Proxy(ctx, router.Decision{Model: router.ModelGemini4Hydrogen}, prep, rec, clientReq)
	elapsed := time.Since(start)

	var upstreamErr *providers.UpstreamErrorResponse
	require.ErrorAs(t, err, &upstreamErr)
	assert.Equal(t, http.StatusServiceUnavailable, upstreamErr.Status)
	assert.True(t, providers.IsRetryable(err))
	assert.Less(t, elapsed, time.Second, "the error-body read must end at the idle threshold, not the request deadline")
	assert.Zero(t, rec.Body.Len(), "buffered upstream errors must not touch the client writer")
}

func TestNativeClient_StalledErrorBodyDoesNotHang(t *testing.T) {
	upstream := stalledErrorBodyServer(t)
	c := google.NewNativeClientWithStallTimeouts("test-key", upstream.URL, 100*time.Millisecond, 0)

	assertStalledErrorBodyReturnsPromptly(t, context.Background(), c)
}

func TestNativeClient_CloudCodeStalledErrorBodyDoesNotHang(t *testing.T) {
	upstream := stalledErrorBodyServer(t)
	c := google.NewNativeClientWithStallTimeouts("test-key", "http://unused.invalid", 100*time.Millisecond, 0).WithCloudCodeBaseURL(upstream.URL)
	ctx := requestcontext.WithCredentials(context.Background(), &requestcontext.Credentials{APIKey: []byte("google-oauth-token"), Source: requestcontext.SourceGoogleSubscription, OAuth: true})

	assertStalledErrorBodyReturnsPromptly(t, ctx, c)
}
