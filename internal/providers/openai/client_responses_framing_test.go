package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/require"
)

func TestProxy_ResponsesFraming(t *testing.T) {
	const failure = `{"type":"response.failed","response":{"error":{"code":"context_length_exceeded"}}}`
	const rawFailure = `{"status":"failed","error":{"code":"context_length_exceeded"}}`
	const failureData = "data: " + failure
	const frame = "event: response.failed\r\n" + failureData
	const carryCap = 1 << 20
	for _, tc := range []struct {
		name        string
		reads       []string
		failureBody string
	}{
		{"split CRLF record after another record", []string{"data: {}\n\n" + frame + "\r\n\r", "\n"}, failure},
		{"complete record on first read after carry is dropped", []string{strings.Repeat("x", carryCap+1), failureData + "\n\n"}, failure},
		{"split record after carry is dropped", []string{strings.Repeat("x", carryCap+1), failureData + "\r\n\r", "\n"}, failure},
		{"carry at limit is not dropped", []string{strings.Repeat("x", carryCap-len(frame)-1) + "\n" + frame, "\r\n\r\n"}, failure},
		{"raw JSON failure tail", []string{rawFailure[:16], rawFailure[16:]}, rawFailure},
		{"raw JSON failure tail at limit", []string{strings.Repeat(" ", carryCap-len(rawFailure)) + rawFailure}, rawFailure},
		{"raw JSON failure tail above limit is dropped", []string{strings.Repeat(" ", carryCap+1-len(rawFailure)) + rawFailure}, ""},
		{"unterminated SSE failure tail is relayed but not classified", []string{frame, "\r\n\r"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			readers := make([]io.Reader, len(tc.reads))
			for i, fragment := range tc.reads {
				readers[i] = strings.NewReader(fragment)
			}
			client := NewClient("", "http://example.invalid")
			client.http = &http.Client{Transport: creditsRoundTripper(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, "/v1/responses", r.URL.Path)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       io.NopCloser(io.MultiReader(readers...)),
				}, nil
			})}
			const model = "gpt-5.6-sol"
			rec := httptest.NewRecorder()
			err := client.Proxy(t.Context(), router.Decision{Model: model, Provider: providers.ProviderOpenAI}, providers.PreparedRequest{
				Endpoint: providers.EndpointResponses,
				Body:     []byte(`{"model":"` + model + `","input":"synthetic","stream":true}`),
			}, rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil))
			if tc.failureBody == "" {
				require.NoError(t, err)
			} else {
				var failureErr *providers.UpstreamErrorResponse
				require.ErrorAs(t, err, &failureErr)
				require.Equal(t, http.StatusBadRequest, failureErr.Status)
				require.Equal(t, tc.failureBody, string(failureErr.Body))
			}
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
			require.True(t, rec.Flushed)
			require.Equal(t, strings.Join(tc.reads, ""), rec.Body.String(), "relay changed upstream bytes")
		})
	}
}
