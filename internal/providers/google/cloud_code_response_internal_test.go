package google

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/timing"
)

type commitTrackingResponseWriter struct {
	header        http.Header
	headerWritten bool
	status        int
	body          []byte
}

func newCommitTrackingResponseWriter() *commitTrackingResponseWriter {
	return &commitTrackingResponseWriter{header: make(http.Header)}
}

func (w *commitTrackingResponseWriter) Header() http.Header { return w.header }

func (w *commitTrackingResponseWriter) WriteHeader(code int) {
	if !w.headerWritten {
		w.headerWritten = true
		w.status = code
	}
}

func (w *commitTrackingResponseWriter) Write(p []byte) (int, error) {
	if !w.headerWritten {
		w.WriteHeader(http.StatusOK)
	}
	w.body = append(w.body, p...)
	return len(p), nil
}

func cloudCodeOAuthCtx() context.Context {
	return requestcontext.WithCredentials(context.Background(), &requestcontext.Credentials{
		APIKey: []byte("google-oauth-token"),
		Source: requestcontext.SourceGoogleSubscription,
		OAuth:  true,
	})
}

func TestProxyCloudCode_NonStreamingMissingResponseObjectDoesNotCommitHeaders(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "empty object", body: `{}`},
		{name: "non-object response", body: `{"response":"unexpected"}`},
		{name: "malformed json", body: `{"response":{`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Upstream-Trace", "trace-1")
				_, _ = io.WriteString(w, tc.body)
			}))
			defer upstream.Close()

			client := NewNativeClient("deployment-key", "http://unused.invalid").WithCloudCodeBaseURL(upstream.URL)
			ctx := cloudCodeOAuthCtx()
			prep := providers.PreparedRequest{
				Body:    []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`),
				Headers: make(http.Header),
			}
			inbound := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1beta/models/gemini-3.8-flash:generateContent", nil)
			w := newCommitTrackingResponseWriter()

			err := client.Proxy(ctx, router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3.8-flash"}, prep, w, inbound)
			require.Error(t, err)
			assert.False(t, w.headerWritten, "response headers must not be committed before the envelope is validated")
			assert.Empty(t, w.Header().Values("X-Upstream-Trace"))
			assert.Empty(t, w.body)
		})
	}
}

func TestProxyCloudCode_NonStreamingTruncatedBodyDoesNotCommitHeaders(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "1024")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"response":{"candidates":`)
	}))
	defer upstream.Close()

	client := NewNativeClient("deployment-key", "http://unused.invalid").WithCloudCodeBaseURL(upstream.URL)
	ctx := cloudCodeOAuthCtx()
	prep := providers.PreparedRequest{
		Body:    []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`),
		Headers: make(http.Header),
	}
	inbound := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1beta/models/gemini-3.8-flash:generateContent", nil)
	w := newCommitTrackingResponseWriter()

	err := client.Proxy(ctx, router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3.8-flash"}, prep, w, inbound)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.False(t, w.headerWritten, "response headers must not be committed when reading the upstream body fails")
	assert.Empty(t, w.body)
}

func TestWriteCloudCodeNonStreamingResponse_OverCapBodyRejectedBeforeCommit(t *testing.T) {
	validPrefix := `{"response":{"candidates":[]}}`
	padded := validPrefix + strings.Repeat(" ", 16)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"X-Upstream-Trace": []string{"trace-over-cap"}},
		Body:       io.NopCloser(strings.NewReader(padded)),
	}
	w := newCommitTrackingResponseWriter()

	err := writeCloudCodeNonStreamingResponseWithLimit(w, resp, timing.TimingFrom(context.Background()), int64(len(validPrefix)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds")
	assert.False(t, w.headerWritten, "over-cap response must not commit headers")
	assert.Empty(t, w.Header().Values("X-Upstream-Trace"))
	assert.Empty(t, w.body)
}

func TestProxyCloudCode_NonStreamingUnwrapsValidResponseObject(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]},"traceId":"t1"}`)
	}))
	defer upstream.Close()

	client := NewNativeClient("deployment-key", "http://unused.invalid").WithCloudCodeBaseURL(upstream.URL)
	ctx := cloudCodeOAuthCtx()
	prep := providers.PreparedRequest{
		Body:    []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`),
		Headers: make(http.Header),
	}
	inbound := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1beta/models/gemini-3.8-flash:generateContent", nil)
	w := newCommitTrackingResponseWriter()

	err := client.Proxy(ctx, router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3.8-flash"}, prep, w, inbound)
	require.NoError(t, err)
	assert.True(t, w.headerWritten)
	assert.Equal(t, http.StatusOK, w.status)
	assert.JSONEq(t, `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`, string(w.body))
}

type errAfterBytesReader struct {
	payload []byte
	err     error
	reads   int
}

func (r *errAfterBytesReader) Read(p []byte) (int, error) {
	r.reads++
	if r.reads == 1 {
		n := copy(p, r.payload)
		return n, r.err
	}
	return 0, io.EOF
}

func TestCloudCodeResponseUnwrapper_PreservesReadErrorReturnedWithTrailingBytes(t *testing.T) {
	sentinel := errors.New("synthetic mid-line read failure")
	src := &errAfterBytesReader{
		payload: []byte(`data: {"response":{"candidates":[]}}`),
		err:     sentinel,
	}
	u := newCloudCodeResponseUnwrapper(src)

	got, err := io.ReadAll(u)
	require.ErrorIs(t, err, sentinel)
	assert.Equal(t, `data: {"candidates":[]}`, string(got))
	assert.Equal(t, 1, src.reads, "unwrapper must not re-read after the underlying reader returned an error")
}
