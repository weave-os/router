package openaicompat_test

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/router"
)

type commitTrackingWriter struct {
	header          http.Header
	body            bytes.Buffer
	headerCommitted bool
	status          int
}

func (w *commitTrackingWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *commitTrackingWriter) WriteHeader(status int) {
	w.headerCommitted = true
	w.status = status
}

func (w *commitTrackingWriter) Write(p []byte) (int, error) {
	w.headerCommitted = true
	return w.body.Write(p)
}

func (w *commitTrackingWriter) Flush() {}

func TestProxy_ResponseHygieneBoundsOversizedJSON(t *testing.T) {
	largeContent := strings.Repeat("a", 4*1024*1024+1024)
	payload := `{"id":"big-1","object":"chat.completion","model":"accounts/fireworks/models/minimax-m3p1-flash","choices":[{"index":0,"message":{"role":"assistant","content":"` + largeContent + `"},"finish_reason":"stop"}]}`

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, payload)
	}))
	defer upstream.Close()

	c := openaicompat.NewClientWithModelIDMap("test-key", upstream.URL, map[string]string{
		"minimax/minimax-m3.1-flash": "accounts/fireworks/models/minimax-m3p1-flash",
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
	prep := providers.PreparedRequest{
		Body:     []byte(`{"model":"minimax/minimax-m3.1-flash","messages":[{"role":"user","content":"hi"}]}`),
		Headers:  make(http.Header),
		Endpoint: providers.EndpointChatCompletions,
	}
	err := c.Proxy(context.Background(), router.Decision{Provider: providers.ProviderFireworks, Model: "minimax/minimax-m3.1-flash"}, prep, rec, req)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, payload, rec.Body.String(), "oversized JSON must flush unmodified without truncation")
}

func TestProxy_ResponseHygieneBoundsOversizedSSEFrame(t *testing.T) {
	bigDelta := strings.Repeat("z", 70*1024)
	oversizedFrame := `data: {"id":"big-sse","model":"deepseek-ai/DeepSeek-V4.1-Flash","choices":[{"index":0,"delta":{"content":"` + bigDelta + `"},"finish_reason":null}]}` + "\n\n"
	trailingFrame := `data: {"id":"big-sse","model":"deepseek-ai/DeepSeek-V4.1-Flash","choices":[{"index":0,"delta":{"content":"tail"},"finish_reason":"stop"}]}` + "\n\n"

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		half := len(oversizedFrame) / 2
		_, _ = io.WriteString(w, oversizedFrame[:half])
		flusher.Flush()
		_, _ = io.WriteString(w, oversizedFrame[half:])
		flusher.Flush()
		_, _ = io.WriteString(w, trailingFrame+"data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer upstream.Close()

	c := openaicompat.NewClientWithModelIDMap("test-key", upstream.URL, map[string]string{
		"deepseek/deepseek-v4.1-flash": "deepseek-ai/DeepSeek-V4.1-Flash",
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
	prep := providers.PreparedRequest{
		Body:     []byte(`{"model":"deepseek/deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
		Headers:  make(http.Header),
		Endpoint: providers.EndpointChatCompletions,
	}
	err := c.Proxy(context.Background(), router.Decision{Provider: providers.ProviderFireworks, Model: "deepseek/deepseek-v4.1-flash"}, prep, rec, req)
	require.NoError(t, err)

	chunks := extractSSEDataJSON(rec.Body.String())
	require.Len(t, chunks, 2)
	assert.Equal(t, bigDelta, gjson.Get(chunks[0], "choices.0.delta.content").String())
	assert.Equal(t, "deepseek/deepseek-v4.1-flash", gjson.Get(chunks[1], "model").String())
	assert.Equal(t, "tail", gjson.Get(chunks[1], "choices.0.delta.content").String())
}

func TestProxy_ResponseHygieneMidBodyJSONErrorDoesNotCommit200(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hj, ok := w.(http.Hijacker)
		require.True(t, ok)
		conn, rw, err := hj.Hijack()
		require.NoError(t, err)
		_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 500\r\n\r\n{\"id\":\"partial\"")
		_ = rw.Flush()
		_ = conn.Close()
	}))
	defer upstream.Close()

	c := openaicompat.NewClientWithModelIDMap("test-key", upstream.URL, map[string]string{
		"minimax/minimax-m3.1-flash": "accounts/fireworks/models/minimax-m3p1-flash",
	})
	w := &commitTrackingWriter{}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
	prep := providers.PreparedRequest{
		Body:     []byte(`{"model":"minimax/minimax-m3.1-flash","messages":[{"role":"user","content":"hi"}]}`),
		Headers:  make(http.Header),
		Endpoint: providers.EndpointChatCompletions,
	}
	err := c.Proxy(context.Background(), router.Decision{Provider: providers.ProviderFireworks, Model: "minimax/minimax-m3.1-flash"}, prep, w, req)
	require.Error(t, err)
	assert.False(t, w.headerCommitted, "non-stream JSON read error must not commit HTTP 200 before EOF")
	assert.Empty(t, w.body.String())
}

func TestProxy_ResponseHygieneMidStreamSSEErrorFlushesBufferedTail(t *testing.T) {
	tail := `data: {"id":"cut","model":"deepseek-ai/DeepSeek-V4.1-Flash","choices":[{"index":0,"delta":{"content":"partial"}}]}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hj, ok := w.(http.Hijacker)
		require.True(t, ok)
		conn, rw, err := hj.Hijack()
		require.NoError(t, err)
		_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n")
		_, _ = rw.WriteString(strconv.FormatInt(int64(len(tail)), 16) + "\r\n" + tail + "\r\n")
		_ = rw.Flush()
		_ = conn.Close()
	}))
	defer upstream.Close()

	c := openaicompat.NewClientWithModelIDMap("test-key", upstream.URL, map[string]string{
		"deepseek/deepseek-v4.1-flash": "deepseek-ai/DeepSeek-V4.1-Flash",
	})
	w := &commitTrackingWriter{}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
	prep := providers.PreparedRequest{
		Body:     []byte(`{"model":"deepseek/deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
		Headers:  make(http.Header),
		Endpoint: providers.EndpointChatCompletions,
	}
	err := c.Proxy(context.Background(), router.Decision{Provider: providers.ProviderFireworks, Model: "deepseek/deepseek-v4.1-flash"}, prep, w, req)
	require.Error(t, err)
	assert.True(t, w.headerCommitted)
	assert.Equal(t, tail, w.body.String(), "buffered undelimited SSE tail must be flushed on stream error")
}

func TestProxy_ResponseHygieneHandlesEncodedChatResponses(t *testing.T) {
	rawJSON := `{"id":"gz-1","object":"chat.completion","model":"moonshotai/kimi-k3.1-pro","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"cost":0.0002,"cost_details":{"upstream_inference_cost":0.0002}}}`
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, err := io.WriteString(gzw, rawJSON)
	require.NoError(t, err)
	require.NoError(t, gzw.Close())
	gzBytes := gzBuf.Bytes()

	t.Run("strips prep Accept-Encoding so Go transport negotiates gzip and hygiene rewrites JSON", func(t *testing.T) {
		var gotAcceptEncoding string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAcceptEncoding = r.Header.Get("Accept-Encoding")
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Length", strconv.Itoa(len(gzBytes)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(gzBytes)
		}))
		defer upstream.Close()

		c := openaicompat.NewClientWithModelIDMap("test-key", upstream.URL, map[string]string{
			"moonshotai/kimi-k3.1": "moonshotai/kimi-k3.1-pro",
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
		prep := providers.PreparedRequest{
			Body:     []byte(`{"model":"moonshotai/kimi-k3.1","messages":[{"role":"user","content":"hi"}]}`),
			Headers:  http.Header{"Accept-Encoding": {"br, gzip"}},
			Endpoint: providers.EndpointChatCompletions,
		}
		err := c.Proxy(context.Background(), router.Decision{Provider: providers.ProviderOpenRouter, Model: "moonshotai/kimi-k3.1"}, prep, rec, req)
		require.NoError(t, err)
		assert.Equal(t, "gzip", gotAcceptEncoding, "hygiene-eligible request must strip caller Accept-Encoding")
		assert.Empty(t, rec.Header().Get("Content-Encoding"))
		assert.Empty(t, rec.Header().Get("Content-Length"))
		require.True(t, json.Valid(rec.Body.Bytes()), "body=%s", rec.Body.String())
		assert.Equal(t, "moonshotai/kimi-k3.1", gjson.GetBytes(rec.Body.Bytes(), "model").String())
		assert.False(t, gjson.GetBytes(rec.Body.Bytes(), "usage.cost").Exists())
		assert.False(t, gjson.GetBytes(rec.Body.Bytes(), "usage.cost_details").Exists())
	})

	t.Run("decodes explicit deflate upstream response so hygiene still rewrites JSON", func(t *testing.T) {
		var zlBuf bytes.Buffer
		zw := zlib.NewWriter(&zlBuf)
		_, zErr := io.WriteString(zw, rawJSON)
		require.NoError(t, zErr)
		require.NoError(t, zw.Close())
		zlBytes := zlBuf.Bytes()

		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "deflate")
			w.Header().Set("Content-Length", strconv.Itoa(len(zlBytes)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zlBytes)
		}))
		defer upstream.Close()

		c := openaicompat.NewClientWithModelIDMap("test-key", upstream.URL, map[string]string{
			"moonshotai/kimi-k3.1": "moonshotai/kimi-k3.1-pro",
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
		prep := providers.PreparedRequest{
			Body:     []byte(`{"model":"moonshotai/kimi-k3.1","messages":[{"role":"user","content":"hi"}]}`),
			Headers:  make(http.Header),
			Endpoint: providers.EndpointChatCompletions,
		}
		err := c.Proxy(context.Background(), router.Decision{Provider: providers.ProviderOpenRouter, Model: "moonshotai/kimi-k3.1"}, prep, rec, req)
		require.NoError(t, err)
		assert.Empty(t, rec.Header().Get("Content-Encoding"))
		assert.Empty(t, rec.Header().Get("Content-Length"))
		require.True(t, json.Valid(rec.Body.Bytes()), "body=%s", rec.Body.String())
		assert.Equal(t, "moonshotai/kimi-k3.1", gjson.GetBytes(rec.Body.Bytes(), "model").String())
		assert.False(t, gjson.GetBytes(rec.Body.Bytes(), "usage.cost").Exists())
	})
}

func TestProxy_ResponseHygienePreservesIdenticalSSEComment(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, ": {\"id\":\"c1\",\"model\":\"deepseek-ai/DeepSeek-V4.1-Flash\"}\ndata: {\"id\":\"c1\",\"model\":\"deepseek-ai/DeepSeek-V4.1-Flash\"}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()

	c := openaicompat.NewClientWithModelIDMap("test-key", upstream.URL, map[string]string{
		"deepseek/deepseek-v4.1-flash": "deepseek-ai/DeepSeek-V4.1-Flash",
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
	prep := providers.PreparedRequest{
		Body:     []byte(`{"model":"deepseek/deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
		Headers:  make(http.Header),
		Endpoint: providers.EndpointChatCompletions,
	}
	err := c.Proxy(context.Background(), router.Decision{Provider: providers.ProviderFireworks, Model: "deepseek/deepseek-v4.1-flash"}, prep, rec, req)
	require.NoError(t, err)
	assert.Contains(t, rec.Body.String(), ": {\"id\":\"c1\",\"model\":\"deepseek-ai/DeepSeek-V4.1-Flash\"}\n")
	chunks := extractSSEDataJSON(rec.Body.String())
	require.Len(t, chunks, 1)
	assert.Equal(t, "deepseek/deepseek-v4.1-flash", gjson.Get(chunks[0], "model").String())
}

func TestProxy_MalformedDeflateDoesNotLeakUpstreamHeaders(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "deflate")
		w.Header().Set("Content-Length", "11")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "not-deflate")
	}))
	defer upstream.Close()

	c := openaicompat.NewClientWithModelIDMap("test-key", upstream.URL, map[string]string{
		"moonshotai/kimi-k3.1": "moonshotai/kimi-k3.1-pro",
	})
	w := &commitTrackingWriter{}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
	prep := providers.PreparedRequest{
		Body:     []byte(`{"model":"moonshotai/kimi-k3.1","messages":[{"role":"user","content":"hi"}]}`),
		Headers:  make(http.Header),
		Endpoint: providers.EndpointChatCompletions,
	}
	err := c.Proxy(context.Background(), router.Decision{Provider: providers.ProviderOpenRouter, Model: "moonshotai/kimi-k3.1"}, prep, w, req)
	require.Error(t, err)
	assert.False(t, w.headerCommitted)
	assert.Empty(t, w.Header().Get("Content-Encoding"))
	assert.Empty(t, w.Header().Get("Content-Length"))
}

func TestProxy_ResponseHygieneSSEOverflowPreservesSplitDelimiter(t *testing.T) {
	cases := []struct {
		name  string
		head  string
		tail  string
		delim string
	}{
		{name: "LF split across overflow", head: "\n", tail: "\n", delim: "\n\n"},
		{name: "CRLF split after CRLFCR", head: "\r\n\r", tail: "\n", delim: "\r\n\r\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bigDelta := strings.Repeat("z", 70*1024)
			oversized := `data: {"id":"big-split","model":"deepseek-ai/DeepSeek-V4.1-Flash","choices":[{"index":0,"delta":{"content":"` + bigDelta + `"},"finish_reason":null}]}`
			trailing := `data: {"id":"big-split","model":"deepseek-ai/DeepSeek-V4.1-Flash","choices":[{"index":0,"delta":{"content":"after"},"finish_reason":"stop"}]}`

			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				flusher := w.(http.Flusher)
				_, _ = io.WriteString(w, oversized+tc.head)
				flusher.Flush()
				_, _ = io.WriteString(w, tc.tail+trailing+tc.delim+"data: [DONE]"+tc.delim)
				flusher.Flush()
			}))
			defer upstream.Close()

			c := openaicompat.NewClientWithModelIDMap("test-key", upstream.URL, map[string]string{
				"deepseek/deepseek-v4.1-flash": "deepseek-ai/DeepSeek-V4.1-Flash",
			})
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
			prep := providers.PreparedRequest{
				Body:     []byte(`{"model":"deepseek/deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
				Headers:  make(http.Header),
				Endpoint: providers.EndpointChatCompletions,
			}
			err := c.Proxy(context.Background(), router.Decision{Provider: providers.ProviderFireworks, Model: "deepseek/deepseek-v4.1-flash"}, prep, rec, req)
			require.NoError(t, err)

			body := strings.ReplaceAll(rec.Body.String(), "\r\n", "\n")
			chunks := extractSSEDataJSON(body)
			require.Len(t, chunks, 2)
			assert.Equal(t, "deepseek/deepseek-v4.1-flash", gjson.Get(chunks[1], "model").String())
			assert.Equal(t, "after", gjson.Get(chunks[1], "choices.0.delta.content").String())
			assert.Contains(t, rec.Body.String(), "data: [DONE]"+tc.delim)
		})
	}
}
