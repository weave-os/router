package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/openai"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions"
)

// Exercise the production adapter rather than a fixture that advertises a
// billing guarantee the real provider does not expose.
func TestNativeCodexSubscriptionWithDepletedCredits(t *testing.T) {
	for _, managed := range []bool{false, true} {
		name := "direct"
		if managed {
			name = "managed"
		}
		t.Run(name, func(t *testing.T) {
			var authorizations, accountIDs, paths []string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if serveSyntheticCodexQuota(w, r) {
					return
				}
				authorizations = append(authorizations, r.Header.Get("Authorization"))
				accountIDs = append(accountIDs, r.Header.Get("ChatGPT-Account-ID"))
				paths = append(paths, r.URL.Path)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"subscription answer\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"synthetic\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":11,\"output_tokens\":7}}}\n\n")
			}))
			defer upstream.Close()
			client := openai.NewClient("synthetic-paid-key", upstream.URL)
			client.SetCodexBaseURL(upstream.URL)
			svc := withHMMPorts(NewService(staticRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: codexCoveredModel, Reason: "test"}}, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: client}), nil, nil, false, providers.ProviderOpenAI, codexCoveredModel, nil)).
				WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}})
			ctx := codexSubscriptionTestCtx()
			expectedBearer := "Bearer " + codexTestToken
			if managed {
				ctx = context.WithValue(managedSubscriptionContext(auth.SubscriptionProviderCodex), requestcontext.InstallationIDContextKey{}, "11111111-1111-1111-1111-111111111111")
				svc.WithManagedSubscriptions(&scriptedSubscriptionLeaser{leases: []subscriptions.Lease{{AccountID: "synthetic-seat", AccessToken: "synthetic-linked-token", ProviderAccount: codexTestAccountID}}})
				expectedBearer = "Bearer synthetic-linked-token"
			}
			ctx = credentials.WithManagedSubscriptionUsage(billing.WithSubscriptionOnly(ctx, billing.SubscriptionOnlyCreditsDepleted))
			body := `{"model":"auto","stream":true,"messages":[{"role":"user","content":"inspect synthetic input"}],"tools":[{"type":"function","function":{"name":"read_file","parameters":{"type":"object"}}}]}`
			recorder := httptest.NewRecorder()
			err := svc.ProxyOpenAIChatCompletion(ctx, []byte(body), recorder, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
			require.NoError(t, err)
			require.Equal(t, []string{expectedBearer}, authorizations)
			require.Equal(t, []string{codexTestAccountID}, accountIDs)
			require.Equal(t, []string{"/responses"}, paths)
			require.Contains(t, recorder.Body.String(), "subscription answer")
			require.True(t, svc.costNeutralSubscriptionServed(ctx))
		})
	}
}

func TestBufferedCodex_FallbackDependsOnFailureCode(t *testing.T) {
	const frame = "event: response.failed\ndata: " + `{"type":"response.failed","response":{"status":"failed","error":{"code":"context_length_exceeded"}}}`
	// The old parallel failure detector discarded incomplete frames above 1 MiB.
	large := strings.Replace(frame, `"error":`, `"padding":"`+strings.Repeat("x", 1100000)+`","error":`, 1)
	for _, tc := range []struct {
		name, event string
		fallback    bool
	}{
		{"framed", frame + "\n\n", false},
		{"clean_eof", frame, false},
		{"single_lf", frame + "\n", false},
		{"single_crlf", frame + "\r\n", false},
		{"large_framed", large + "\n\n", false},
		{"server_error", "data: " + `{"type":"error","code":"server_error"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if serveSyntheticCodexQuota(w, r) {
					return
				}
				calls.Add(1)
				if r.URL.Path == "/v1/responses" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"id":"resp_retry","object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"synthetic fallback"}]}],"usage":{"input_tokens":11,"output_tokens":7}}`)
					return
				}
				if r.URL.Path != "/responses" {
					t.Errorf("unexpected fallback to %s", r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.event)
			}))
			defer server.Close()
			client := openai.NewClient("synthetic", server.URL)
			client.SetCodexBaseURL(server.URL)
			decision := router.Decision{Provider: providers.ProviderOpenAI, Model: codexCoveredModel, Reason: "test"}
			clients := dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: client})
			svc := withHMMPorts(NewService(staticRouter{decision: decision}, clients, nil, nil, false, decision.Provider, decision.Model, nil)).
				WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}})
			repo := &auxBillingRepo{}
			svc.billing = billing.NewService(repo)
			const body = `{"model":"auto","input":"fixture","stream":false}`
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(body))
			err := svc.ProxyOpenAIResponses(outOfRosterBillingCtx(codexSubscriptionTestCtx()), []byte(body), rec, req)
			if tc.fallback {
				require.NoError(t, err)
				require.Equal(t, http.StatusOK, rec.Code)
				require.Equal(t, int32(2), calls.Load())
				require.Eventually(t, func() bool { return len(repo.snapshot()) > 0 }, 2*time.Second, 10*time.Millisecond)
				rows := repo.snapshot()
				require.Len(t, rows, 1)
				require.Negative(t, rows[0].DeltaUsdMicros)
				return
			}
			require.Error(t, err)
			require.Empty(t, repo.snapshot())
			require.Equal(t, int32(1), calls.Load())
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Contains(t, rec.Body.String(), "context_length_exceeded")
		})
	}
}
