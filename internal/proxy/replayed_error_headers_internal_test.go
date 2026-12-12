package proxy

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCopyReplayedErrorHeadersStripsProviderInternalHeaders(t *testing.T) {
	cases := []struct {
		name          string
		bodyRewritten bool
		upstream      http.Header
		wantEmpty     []string
		wantKept      map[string]string
	}{
		{
			name:          "raw replay strips fireworks, x-ratelimit, x-openrouter, hop-by-hop, and content-length",
			bodyRewritten: false,
			upstream: http.Header{
				"Content-Type":                   {"application/json"},
				"Content-Length":                 {"42"},
				"Content-Encoding":               {"deflate"},
				"Connection":                     {"keep-alive"},
				"Retry-After":                    {"10"},
				"X-Request-Id":                   {"req-err-1"},
				"Fireworks-Conversation-Options": {"reasoning_effort=max"},
				"Fireworks-Prompt-Tokens":        {"120"},
				"X-Ratelimit-Remaining-Requests": {"0"},
				"X-Openrouter-Provider":          {"subprovider-b"},
				"X-Weave-Trace":                  {"trace-1"},
				"X-Router-Model":                 {"minimax/minimax-m3.1-flash"},
			},
			wantEmpty: []string{
				"Content-Length",
				"Connection",
				"Fireworks-Conversation-Options",
				"Fireworks-Prompt-Tokens",
				"X-Ratelimit-Remaining-Requests",
				"X-Openrouter-Provider",
			},
			wantKept: map[string]string{
				"Content-Type":     "application/json",
				"Content-Encoding": "deflate",
				"Retry-After":      "10",
				"X-Request-Id":     "req-err-1",
				"X-Weave-Trace":    "trace-1",
				"X-Router-Model":   "minimax/minimax-m3.1-flash",
			},
		},
		{
			name:          "rewritten replay also strips content-type and content-encoding",
			bodyRewritten: true,
			upstream: http.Header{
				"Content-Type":                       {"text/plain"},
				"Content-Encoding":                   {"gzip"},
				"Fireworks-Sampling-Options":         {"top_p=1"},
				"X-Ratelimit-Reset-Requests":         {"3s"},
				"X-Openrouter-Error":                 {"upstream"},
				"Retry-After":                        {"3"},
				"Anthropic-Ratelimit-Unified-Status": {"rejected"},
			},
			wantEmpty: []string{
				"Content-Type",
				"Content-Encoding",
				"Fireworks-Sampling-Options",
				"X-Ratelimit-Reset-Requests",
				"X-Openrouter-Error",
			},
			wantKept: map[string]string{
				"Retry-After":                        "3",
				"Anthropic-Ratelimit-Unified-Status": "rejected",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dst := make(http.Header)
			copyReplayedErrorHeaders(dst, tc.upstream, tc.bodyRewritten)

			for _, h := range tc.wantEmpty {
				assert.Empty(t, dst.Values(h), "expected %s to be stripped", h)
			}
			for h, want := range tc.wantKept {
				assert.Equal(t, want, dst.Get(h), "expected %s to be preserved", h)
			}
		})
	}
}
