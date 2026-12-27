package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions"
)

// fixedRouter routes every request to one decision.
type fixedRouter struct{ decision router.Decision }

func (f fixedRouter) Route(context.Context, router.Request) (router.Decision, error) {
	return f.decision, nil
}

// TestProxyOpenAIChatCompletion_ManagedPoolFailureIsRenderedOnce: the held
// upstream error must not be written alongside a second pool failure. Rotation
// preserves the original throttle, and the client receives that failure once.
func TestProxyOpenAIChatCompletion_ManagedPoolFailureIsRenderedOnce(t *testing.T) {
	leaser := &scriptedSubscriptionLeaser{leases: []subscriptions.Lease{{AccountID: "opaque-a", AccessToken: "token-a"}}}
	openAI := &fakeClient{name: providers.ProviderOpenAI, outcomes: []fakeOutcome{
		{err: &providers.UpstreamErrorResponse{
			Status: http.StatusTooManyRequests,
			Body:   []byte(`{"error":{"type":"rate_limit_error","message":"quota exhausted"}}`),
		}},
	}}
	svc := withHMMPorts(NewService(
		fixedRouter{decision: router.Decision{
			Provider: providers.ProviderOpenAI,
			Model:    "gpt-5.6-sol",
			Metadata: &router.RoutingMetadata{CandidateModels: []string{"gpt-5.6-sol"}},
		}},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderOpenAI:    openAI,
			providers.ProviderAnthropic: &fakeClient{name: providers.ProviderAnthropic},
		}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithManagedSubscriptions(leaser).
		WithDeploymentKeyedProviders(map[string]struct{}{
			providers.ProviderOpenAI:    {},
			providers.ProviderAnthropic: {},
		})

	ctx := context.WithValue(managedSubscriptionContext(auth.SubscriptionProviderCodex),
		requestcontext.InstallationIDContextKey{}, "33333333-3333-3333-3333-333333333333")
	ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppCodex})
	ctx = billing.WithSubscriptionOnly(ctx, billing.SubscriptionOnlyCreditsDepleted)
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	body := []byte(`{"model":"gpt-5.6-sol","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	err := svc.ProxyOpenAIChatCompletion(ctx, body, rec, req)

	require.ErrorIs(t, err, credentials.ErrSubscriptionPoolExhausted,
		"the pool sentinel must survive for the handler to classify")
	assert.Equal(t, 1, strings.Count(rec.Body.String(), "rate_limit_error"),
		"the client sees the pool failure exactly once")
	assert.Equal(t, 0, strings.Count(rec.Body.String(), `"code":"upstream_error"`))
}
