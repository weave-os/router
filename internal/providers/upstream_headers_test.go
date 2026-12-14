package providers_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
)

func TestCopyUpstreamHeadersDropsBrowserPolicyAndUpstreamIdentityHeaders(t *testing.T) {
	resp := &http.Response{Header: http.Header{}}
	for _, name := range []string{
		"Set-Cookie",
		"Set-Cookie2",
		"Access-Control-Allow-Origin",
		"Access-Control-Allow-Credentials",
		"Access-Control-Expose-Headers",
		"Strict-Transport-Security",
		"OpenAI-Organization",
		"OpenAI-Project",
		"Anthropic-Organization-Id",
		"Server",
		"Via",
		"CF-Ray",
	} {
		resp.Header.Set(name, "synthetic")
	}
	resp.Header["set-cookie"] = []string{"synthetic-lowercase"}

	recorder := httptest.NewRecorder()
	providers.CopyUpstreamHeaders(recorder, resp)

	assert.Empty(t, recorder.Header())
}

func TestCopyUpstreamHeadersKeepsContentRequestAndRateLimitHeaders(t *testing.T) {
	kept := map[string]string{
		"Content-Type":                           "text/event-stream",
		"Content-Encoding":                       "gzip",
		"Cache-Control":                          "no-cache",
		"Request-Id":                             "req_synthetic",
		"X-Request-Id":                           "req-synthetic",
		"Retry-After":                            "7",
		"Anthropic-Ratelimit-Requests-Remaining": "9",
		"X-Ratelimit-Remaining-Tokens":           "1000",
		"Openai-Processing-Ms":                   "12",
	}
	resp := &http.Response{Header: http.Header{}}
	for name, value := range kept {
		resp.Header.Set(name, value)
	}

	recorder := httptest.NewRecorder()
	providers.CopyUpstreamHeaders(recorder, resp)

	for name, value := range kept {
		assert.Equal(t, value, recorder.Header().Get(name), name)
	}
}
