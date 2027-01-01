package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions"
)

type winnerProviderStubClient struct{}

func (winnerProviderStubClient) Proxy(_ context.Context, _ router.Decision, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	w.WriteHeader(http.StatusOK)
	_, err := io.WriteString(w, "ok")
	return err
}

func (winnerProviderStubClient) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return nil
}

func (winnerProviderStubClient) SupportsSubscriptions() bool { return true }

func TestDispatchSubscriptionStateTarget_IncludedSubscriptionReadsActualBindingProvider(t *testing.T) {
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic:  winnerProviderStubClient{},
		providers.ProviderOpenRouter: winnerProviderStubClient{},
	}), nil, nil, false, "", "", nil)).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenRouter: {}}).
		WithManagedSubscriptions(&scriptedSubscriptionLeaser{
			leases: []subscriptions.Lease{{AccountID: "seat-sub", AccessToken: "sk-ant-oat01-sub", State: auth.SubscriptionAccountStateActive}},
		})
	// With OpenRouter-only overflow enabled, subscriptionStateTargetBindings
	// returns nil for Anthropic targets, while usesIncludedSubscription builds
	// in.Bindings = [{Provider: anthropic}].
	ctx := flags.WithOverrides(
		credentials.WithManagedSubscriptionCandidates(credentials.WithManagedSubscriptionUsage(context.Background()), []*auth.SubscriptionAccount{{
			ID: "seat-sub", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateActive,
		}}),
		flags.Overrides{Bools: map[flags.Key]bool{flags.KeySubscriptionExhaustedOpenRouterOnly: true}},
	)
	rec := httptest.NewRecorder()
	buffer := newPreludeBuffer(rec)
	winnerProvider := new(string)
	target := router.Decision{Model: stateClaudeModel, Provider: providers.ProviderAnthropic}
	winner, err := svc.dispatchSubscriptionStateTarget(ctx, dispatch.FailoverInputs{
		Writer:                          rec,
		Prelude:                         buffer,
		InitialDecision:                 target,
		SubscriptionStateWinnerProvider: winnerProvider,
		Purpose:                         inference.PurposeAnthropicMessages,
		BuildAlternative: func(router.Decision) (dispatch.UpstreamAttempt, error) {
			return func(attemptCtx context.Context, decision router.Decision, client dispatch.Upstream) error {
				buffer.Seal()
				return client.Proxy(attemptCtx, decision, providers.PreparedRequest{}, buffer, httptest.NewRequestWithContext(attemptCtx, http.MethodPost, "/v1/messages", nil))
			}, nil
		},
	}, target, true)
	require.NoError(t, err)
	assert.Equal(t, 0, winner)
	assert.Equal(t, providers.ProviderAnthropic, *winnerProvider, "included-subscription target must record in.Bindings[winner].Provider rather than resolvedTargetBindings")
}
