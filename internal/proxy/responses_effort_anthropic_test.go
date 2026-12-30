package proxy_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
)

func TestProxyOpenAIResponses_CodexEffortReachesAnthropic(t *testing.T) {
	for _, tt := range []struct{ name, reasoning, want string }{
		{name: "medium", reasoning: `,"reasoning":{"effort":"medium"}`, want: "medium"},
		{name: "high", reasoning: `,"reasoning":{"effort":"high"}`, want: "high"},
		{name: "unset", want: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			anthropic := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
			}}
			fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-5", Reason: "test"}}
			svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{
				providers.ProviderAnthropic: anthropic,
				providers.ProviderOpenAI:    &fakeProvider{},
			}), nil, nil, false, providers.ProviderAnthropic, "claude-opus-5", nil), hmm.ServingPorts())

			body := `{"model":"auto","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"synthetic task"}]}]` + tt.reasoning + `}`
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(""))
			require.NoError(t, svc.ProxyOpenAIResponses(codexClientCtx(), []byte(body), httptest.NewRecorder(), req))

			require.Len(t, anthropic.proxyBodies, 1)
			assert.Equal(t, tt.want, gjson.GetBytes(anthropic.proxyBodies[0], "output_config.effort").String())
		})
	}
}
