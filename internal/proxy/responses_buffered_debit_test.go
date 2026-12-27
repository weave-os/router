package proxy_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"

	"github.com/stretchr/testify/require"
)

func TestBufferedTranslatedResponsesRejectBeforeDebit(t *testing.T) {
	for _, path := range []struct{ wire, provider, model, blank, stop, filter string }{
		{"chat", providers.ProviderOpenRouter, capChatModel, `"content":null`, `"finish_reason":"stop"`, `"finish_reason":"content_filter"`},
		{"gemini", providers.ProviderGoogle, capGeminiModel, `"text":""`, `"finishReason":"STOP"`, `"finishReason":"SAFETY"`},
	} {
		for _, scenario := range []struct {
			outcome string
			status  int
		}{
			{"empty", http.StatusOK},
			{"filtered-empty", http.StatusOK},
			{"empty-created", http.StatusCreated},
			{"healthy", http.StatusOK},
		} {
			outcome := scenario.outcome
			t.Run(path.wire+"/"+outcome, func(t *testing.T) {
				wire := capWireResponse(path.wire, false, false)
				if outcome != "healthy" {
					if path.wire == "chat" {
						wire = strings.Replace(wire, `"content":"answer"`, path.blank, 1)
					} else {
						wire = strings.Replace(wire, `"text":"answer"`, path.blank, 1)
					}
				}
				if outcome == "filtered-empty" {
					wire = strings.Replace(wire, path.stop, path.filter, 1)
				}
				client := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(scenario.status)
					_, _ = w.Write([]byte(wire))
				}}
				repo := &capturingBillingRepo{}
				svc := proxy.WithStrategyPorts(proxy.NewService(&fakeRouter{decision: router.Decision{Provider: path.provider, Model: path.model, Reason: "fresh"}},
					dispatch.NewClients(map[string]providers.Client{path.provider: client}), nil, newFakePinStore(), false, path.provider, path.model, nil), hmm.ServingPorts()).
					WithIngress(responsesBroadFormats(true))
				svc = proxy.WithDeps(svc, proxy.Deps{Telemetry: proxy.TelemetryDeps{Billing: billing.NewService(repo)}})
				req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
				rec := httptest.NewRecorder()
				err := svc.ProxyOpenAIResponses(proxyContextWithExternalID(t, "fixture-billing"), []byte(`{"model":"auto","input":"Summarize"}`), rec, req)
				debits := repo.recordedDebits()
				require.Len(t, client.proxyBodies, 1)
				if outcome == "healthy" {
					require.NoError(t, err)
					require.Contains(t, rec.Body.String(), `"status":"completed"`)
					require.Len(t, debits, 1)
					require.Positive(t, debits[0].NotionalCostMicros)
					return
				}
				require.ErrorIs(t, err, providers.ErrUpstreamEmptyCompletion)
				require.Empty(t, debits)
			})
		}
	}
}
