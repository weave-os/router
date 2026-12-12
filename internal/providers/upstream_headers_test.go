package providers_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
)

func TestCopyUpstreamHeadersStripsProviderInternalHeaders(t *testing.T) {
	cases := []struct {
		name      string
		upstream  http.Header
		wantEmpty []string
		wantKept  map[string]string
	}{
		{
			name: "strips fireworks provider-internal headers",
			upstream: http.Header{
				"Content-Type":                   {"application/json"},
				"Fireworks-Conversation-Options": {"reasoning_effort=max"},
				"Fireworks-Sampling-Options":     {"temperature=1.0"},
				"Fireworks-Prompt-Tokens":        {"201"},
				"fireworks-speculation-tokens":   {"12"},
				"X-Request-Id":                   {"req-fw-1"},
			},
			wantEmpty: []string{
				"Fireworks-Conversation-Options",
				"Fireworks-Sampling-Options",
				"Fireworks-Prompt-Tokens",
				"Fireworks-Speculation-Tokens",
			},
			wantKept: map[string]string{
				"Content-Type": "application/json",
				"X-Request-Id": "req-fw-1",
			},
		},
		{
			name: "strips upstream x-ratelimit headers while keeping anthropic unified ratelimit",
			upstream: http.Header{
				"Content-Type":                        {"text/event-stream"},
				"X-Ratelimit-Limit-Requests":          {"1000"},
				"X-RateLimit-Remaining-Requests":      {"999"},
				"x-ratelimit-reset-tokens":            {"1s"},
				"Retry-After":                         {"5"},
				"Anthropic-Ratelimit-Unified-Status":  {"allowed"},
				"Anthropic-Ratelimit-Unified-5h-Util": {"0.25"},
			},
			wantEmpty: []string{
				"X-Ratelimit-Limit-Requests",
				"X-Ratelimit-Remaining-Requests",
				"X-Ratelimit-Reset-Tokens",
			},
			wantKept: map[string]string{
				"Content-Type":                        "text/event-stream",
				"Retry-After":                         "5",
				"Anthropic-Ratelimit-Unified-Status":  "allowed",
				"Anthropic-Ratelimit-Unified-5h-Util": "0.25",
			},
		},
		{
			name: "strips x-openrouter headers while keeping x-weave and x-router headers",
			upstream: http.Header{
				"Content-Type":          {"application/json"},
				"X-Openrouter-Provider": {"subprovider-a"},
				"X-OpenRouter-Cost":     {"0.00042"},
				"x-openrouter-trace":    {"trace-123"},
				"X-Weave-Session-Id":    {"sess-1"},
				"X-Router-Model":        {"deepseek/deepseek-v4-pro"},
				"X-Router-Cost-Usd":     {"0.00012"},
			},
			wantEmpty: []string{
				"X-Openrouter-Provider",
				"X-Openrouter-Cost",
				"X-Openrouter-Trace",
			},
			wantKept: map[string]string{
				"Content-Type":       "application/json",
				"X-Weave-Session-Id": "sess-1",
				"X-Router-Model":     "deepseek/deepseek-v4-pro",
				"X-Router-Cost-Usd":  "0.00012",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			providers.CopyUpstreamHeaders(rec, &http.Response{Header: tc.upstream})

			got := rec.Header()
			for _, h := range tc.wantEmpty {
				assert.Empty(t, got.Values(h), "expected %s to be stripped", h)
			}
			for h, want := range tc.wantKept {
				assert.Equal(t, want, got.Get(h), "expected %s to be preserved", h)
			}
		})
	}
}
