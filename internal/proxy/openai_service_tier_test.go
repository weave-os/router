package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIReportedTierBilling(t *testing.T) {
	const (
		model          = "gpt-5.6-sol"
		chat           = "/v1/chat/completions"
		responses      = "/v1/responses"
		messages       = "/v1/messages"
		gemini         = "/v1beta/models/gemini-1.5-pro:generateContent"
		prompt         = `{"model":"auto","messages":[{"role":"user","content":"hello"}]}`
		stream         = `{"model":"auto","stream":true,"messages":[{"role":"user","content":"hello"}]}`
		standard       = 31_200
		fast           = 62_400
		chatReply      = `{"choices":[{"index":0,"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10000,"prompt_tokens_details":{"cached_tokens":8000},"completion_tokens":1000}}`
		responseFields = `"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}],"usage":{"input_tokens":10000,"input_tokens_details":{"cached_tokens":8000},"output_tokens":1000}`
		response       = `{"service_tier":"default",` + responseFields + "}"
		completedEvent = "data: " + `{"type":"response.completed","response":`
		responseStream = completedEvent + response + "}\n\n"
		earlyTier      = "data: " + `{"type":"response.in_progress","response":{"service_tier":"default","status":"in_progress"}}` + "\n\n" +
			completedEvent + "{" + responseFields + "}}\n\n"
		chatStream = "data: " + `{"service_tier":"default","choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":"stop"}],"usage":null}` + "\n\n" +
			"data: " + `{"choices":[],"usage":{"prompt_tokens":10000,"prompt_tokens_details":{"cached_tokens":8000},"completion_tokens":1000}}` + "\n\ndata: [DONE]\n\n"
	)
	priority := strings.Replace(chatReply, `"choices"`, `"service_tier":"priority","choices"`, 1)
	for _, tc := range []struct {
		name, path, body, reply   string
		viaResponses, requestFast bool
		wantMicros                int64
	}{
		{"native downgrade", responses, `{"model":"auto","input":"hello"}`, response, true, true, standard},
		{"translated chat downgrade", chat, prompt, responseStream, true, true, standard},
		{"translated messages downgrade", messages, stream, responseStream, true, true, standard},
		{"translated chat early tier", chat, prompt, earlyTier, true, true, standard},
		{"translated messages early tier", messages, stream, earlyTier, true, true, standard},
		{"split chat stream", messages, stream, chatStream, false, true, standard},
		{"project priority", chat, prompt, priority, false, false, fast},
		{"gemini project priority", gemini, geminiInjectedBody, priority, false, false, fast},
		{"missing tier", chat, prompt, chatReply, false, true, fast},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
				if strings.HasPrefix(tc.reply, "data: ") {
					w.Header().Set("Content-Type", "text/event-stream")
				} else {
					w.Header().Set("Content-Type", "application/json")
				}
				_, _ = w.Write([]byte(tc.reply))
			}}
			repo := &capturingBillingRepo{}
			svc := openAIChatServiceWithDecision(upstream, router.Decision{Provider: providers.ProviderOpenAI, Model: model})
			svc = proxy.WithDeps(svc, proxy.Deps{Telemetry: proxy.TelemetryDeps{Billing: billing.NewService(repo)}}).
				WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}}).
				WithIngress(responsesBroadFormats(tc.viaResponses))
			ctx := proxyContextWithExternalID(t, "test-billing")
			if tc.requestFast {
				ctx = context.WithValue(ctx, requestcontext.InstallationFastModeModelsContextKey{}, []string{model})
			}
			serve := svc.ProxyOpenAIChatCompletion
			switch tc.path {
			case messages:
				serve = svc.ProxyMessages
			case responses:
				serve = svc.ProxyOpenAIResponses
			case gemini:
				ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppAntigravity})
				serve = svc.ProxyGeminiGenerateContent
			}
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tc.path, nil)
			require.NoError(t, serve(ctx, []byte(tc.body), rec, req))
			require.Contains(t, rec.Body.String(), "answer")
			require.Len(t, upstream.proxyBodies, 1)
			require.Equal(t, tc.viaResponses, upstream.proxyEndpoints[0] == providers.EndpointResponses)
			tier := gjson.GetBytes(upstream.proxyBodies[0], "service_tier")
			if tc.requestFast {
				require.Equal(t, "priority", tier.Str)
			} else {
				require.False(t, tier.Exists())
			}
			debits := repo.recordedDebits()
			require.Len(t, debits, 1)
			assert.Equal(t, -tc.wantMicros, debits[0].DeltaUsdMicros)
			assert.Equal(t, tc.wantMicros, debits[0].NotionalCostMicros)
			wantUSD := strconv.FormatFloat(float64(tc.wantMicros)/1e6, 'f', -1, 64)
			switch tc.path {
			case chat, gemini:
				assert.Equal(t, wantUSD, rec.Result().Header.Get(requestcontext.HeaderRouterCostUSD))
			case messages:
				assert.Equal(t, wantUSD, messageDeltaCostUSD(rec.Body.String()))
			}
		})
	}
}

func messageDeltaCostUSD(stream string) string {
	for _, line := range strings.Split(stream, "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok && gjson.Get(data, "type").Str == "message_delta" {
			return gjson.Get(data, "usage.weave_cost.usd").Raw
		}
	}
	return ""
}
