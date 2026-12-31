package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
)

func TestService_NativeResponsesCleanupKeepsProviderBytes(t *testing.T) {
	openAI := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"resp_1","object":"response","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}]}`))
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5", Reason: "cluster"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: openAI}),
		nil, newFakePinStore(), false, providers.ProviderOpenAI, "gpt-5", nil), hmm.ServingPorts())
	ctx := context.WithValue(authedCtx(uuid.New().String()), proxy.ClientIdentityContextKey{},
		requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppCodex, SessionID: "ses_codex_1"})

	const (
		user      = `{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}`
		call      = `{"type":"function_call","call_id":"call_1","name":"exec","arguments":"{}"}`
		prefix    = `{"model":"gpt-5", "input":[ ` + user + ` , ` + call
		reasoning = `{"type":"reasoning","id":"rs_router_1","summary":[]}`
	)
	for name, tc := range map[string]struct{ body, want string }{
		"input array": {
			body: prefix + "\n, " + reasoning + `  , {"type":"function_call_output","call_id":"call_1","output":"Script completed\nOutput:\n$fm gpt-5\n<b>&"} ]}`,
			want: prefix + "\n" + `  , {"type":"function_call_output","call_id":"call_1","output":"Script completed\nOutput:\n\u003cb\u003e\u0026"} ]}`,
		},
		"lone object input": {
			body: `{"model":"gpt-5", "input":{"type":"reasoning","id":"rs_router_1", "0" : 1,"summary":[]}}`,
			want: `{"model":"gpt-5", "input":{"type":"reasoning","id":"rs_router_1","summary":[]}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			openAI.proxyBodies = nil
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", strings.NewReader(""))
			require.NoError(t, svc.ProxyOpenAIResponses(ctx, []byte(tc.body), rec, req))
			require.Len(t, openAI.proxyBodies, 1)
			assert.Equal(t, tc.want, string(openAI.proxyBodies[0]))
		})
	}
}
