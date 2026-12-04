package google_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/google"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// slowGeminiPrefillUpstream mimics Gemini holding response headers until
// prefill completes on a large prompt.
func slowGeminiPrefillUpstream(t *testing.T, delay time.Duration) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func geminiBody(promptBytes int) []byte {
	var b bytes.Buffer
	b.WriteString(`{"contents":[{"role":"user","parts":[{"text":"`)
	b.WriteString(strings.Repeat("a", promptBytes))
	b.WriteString(`"}]}]}`)
	return b.Bytes()
}

func proxySlowGemini(t *testing.T, promptBytes int) (*httptest.ResponseRecorder, error) {
	t.Helper()
	upstream := slowGeminiPrefillUpstream(t, 300*time.Millisecond)
	c := google.NewNativeClientWithHeaderTimeouts("test-key", upstream.URL, 50*time.Millisecond, 5*time.Second)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	prep := providers.PreparedRequest{Body: geminiBody(promptBytes), Headers: make(http.Header)}
	err := c.Proxy(context.Background(), router.Decision{Model: "gemini-4-neon"}, prep, rec, clientReq)
	return rec, err
}

func TestNativeProxy_LargePromptSurvivesSlowPrefill(t *testing.T) {
	rec, err := proxySlowGemini(t, 2<<20)

	require.NoError(t, err, "a near-window prompt must ride the wider first-byte guard while Gemini prefills")
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestNativeProxy_SmallPromptKeepsDefaultHeaderTimeout(t *testing.T) {
	_, err := proxySlowGemini(t, 1024)

	require.Error(t, err, "a small prompt must still fail fast on the default first-byte guard")
	assert.Contains(t, err.Error(), "timeout awaiting response headers")
	assert.True(t, providers.IsRetryable(err), "a small-prompt header timeout stays a failover-eligible upstream fault")
}

func TestNativePassthrough_LargePromptSurvivesSlowPrefill(t *testing.T) {
	upstream := slowGeminiPrefillUpstream(t, 300*time.Millisecond)
	c := google.NewNativeClientWithHeaderTimeouts("test-key", upstream.URL, 50*time.Millisecond, 5*time.Second)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-4-neon:generateContent", strings.NewReader(""))
	prep := providers.PreparedRequest{Body: geminiBody(2 << 20), Headers: make(http.Header)}

	err := c.Passthrough(context.Background(), prep, rec, clientReq)

	require.NoError(t, err, "passthrough must select the first-byte guard by body size like Proxy does")
	assert.Equal(t, http.StatusOK, rec.Code)
}
