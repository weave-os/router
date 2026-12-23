package proxy_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

func TestNativeAnthropicLongThinkingCompletes(t *testing.T) {
	const model = "claude-sonnet-5"
	const outputStall = 240 * time.Millisecond
	for _, tc := range []struct {
		name, display string
		markerOff     bool
	}{
		{name: "summarized thinking", display: "summarized"},
		{name: "omitted thinking without routing marker", display: "omitted", markerOff: true},
		{name: "omitted thinking with routing marker", display: "omitted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/v1/messages", r.URL.Path)
				body, err := io.ReadAll(r.Body)
				if !assert.NoError(t, err) || !assert.Equal(t, tc.display, gjson.GetBytes(body, "thinking.display").String()) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}

				w.Header().Set("Content-Type", "text/event-stream")
				flush := assertAs[http.Flusher](t, w)
				send := func(event, fields string) bool {
					_, err := fmt.Fprintf(w, "event: %s\ndata: {\"type\":%q%s}\n\n", event, event, fields)
					flush.Flush()
					return err == nil
				}
				const thinkingStart = `,"index":0,"content_block":{"type":"thinking","thinking":"","signature":""}`
				if !send("message_start", `,"message":{"id":"msg_local","type":"message","role":"assistant","model":"claude-sonnet-5","content":[],"stop_reason":null,"usage":{"input_tokens":5,"output_tokens":0}}`) {
					return
				}
				if tc.display == "summarized" && !send("content_block_start", thinkingStart) {
					return
				}

				// Only keepalives are on the wire while omitted thinking runs.
				for range 20 {
					event, fields := "ping", ""
					if tc.display == "summarized" {
						event, fields = "content_block_delta", `,"index":0,"delta":{"type":"thinking_delta","thinking":"working "}`
					}
					if !send(event, fields) {
						return
					}
					select {
					case <-r.Context().Done():
						return
					case <-time.After(outputStall / 8):
					}
				}

				if tc.display == "omitted" && !send("content_block_start", thinkingStart) {
					return
				}
				for _, frame := range []struct{ event, fields string }{
					{"content_block_delta", `,"index":0,"delta":{"type":"signature_delta","signature":"c2ln"}`},
					{"content_block_stop", `,"index":0`},
					{"content_block_start", `,"index":1,"content_block":{"type":"text","text":""}`},
					{"content_block_delta", `,"index":1,"delta":{"type":"text_delta","text":"answer"}`},
					{"content_block_stop", `,"index":1`},
					{"message_delta", `,"delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":60}`},
					{"message_stop", ""},
				} {
					if !send(frame.event, frame.fields) {
						return
					}
				}
			}))
			defer upstream.Close()

			provider := providers.ProviderAnthropic
			client := anthropic.NewClientWithStallTimeouts("test-key", upstream.URL, time.Second, outputStall)
			svc := makeProxyService(router.Decision{Provider: provider, Model: model}, map[string]providers.Client{provider: client}).
				WithDeploymentKeyedProviders(map[string]struct{}{provider: {}})
			ctx := context.WithValue(t.Context(), requestcontext.ClientIdentityContextKey{}, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppClaudeCode})
			ctx, cancel := context.WithTimeout(ctx, 4*outputStall+time.Second)
			defer cancel()
			body := fmt.Sprintf(`{"model":"claude-sonnet-5","stream":true,"max_tokens":1024,"thinking":{"type":"adaptive","display":%q},"messages":[{"role":"user","content":"Compute the answer."}]}`, tc.display)
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(body))
			if tc.markerOff {
				req.Header.Set("X-Weave-Routing-Marker", "off")
			}
			rec := httptest.NewRecorder()
			err := svc.ProxyMessages(ctx, []byte(body), rec, req)
			require.NoError(t, err, "downstream stream:\n%s", rec.Body.String())
			assert.Equal(t, http.StatusOK, rec.Code)
			got := rec.Body.String()
			assert.Equal(t, !tc.markerOff, strings.Contains(got, "**Weave Router**"), got)
			assert.Equal(t, tc.display == "summarized", strings.Contains(got, `"type":"thinking_delta"`), got)
			assert.Contains(t, got, `"type":"signature_delta"`)
			assert.Contains(t, got, `"text":"answer"`)
			assert.Contains(t, got, "event: message_stop")
			assert.NotContains(t, got, `"type":"error"`)
		})
	}
}
