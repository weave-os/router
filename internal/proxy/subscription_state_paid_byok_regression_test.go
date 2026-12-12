package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

type paidLaneOpenRouterFirstRouter struct{}

func (paidLaneOpenRouterFirstRouter) Route(_ context.Context, req router.Request) (router.Decision, error) {
	return router.Decision{Model: "deepseek/deepseek-v4-pro", Provider: providers.ProviderOpenRouter}, nil
}

type recordingProviderClient struct {
	name      string
	sawCreds  *requestcontext.Credentials
	callCount int
}

func (c *recordingProviderClient) Name() string { return c.name }

func (c *recordingProviderClient) Proxy(ctx context.Context, _ router.Decision, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	c.callCount++
	c.sawCreds = credentials.CredentialsFromContext(ctx)
	w.WriteHeader(http.StatusOK)
	return nil
}

func (c *recordingProviderClient) Passthrough(ctx context.Context, prep providers.PreparedRequest, w http.ResponseWriter, r *http.Request) error {
	return c.Proxy(ctx, router.Decision{}, prep, w, r)
}

func TestSubscriptionStatePaidLanePrefersCustomerBYOKBinding(t *testing.T) {
	checkPaidLaneBYOK(t, false)
}

func TestSubscriptionStatePaidLanePreservesOpenRouterOnlyOverflow(t *testing.T) {
	checkPaidLaneBYOK(t, true)
}

func checkPaidLaneBYOK(t *testing.T, overflow bool) {
	t.Helper()
	openRouter := &recordingProviderClient{name: providers.ProviderOpenRouter}
	concentrate := &recordingProviderClient{name: providers.ProviderConcentrate}

	svc := withHMMPorts(NewService(
		paidLaneOpenRouterFirstRouter{},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderOpenRouter:  openRouter,
			providers.ProviderConcentrate: concentrate,
		}),
		nil, nil, false, "", "", nil,
	))

	instID := uuid.New()
	ctx := flags.WithOverrides(t.Context(), flags.Overrides{Bools: map[flags.Key]bool{
		flags.KeySubscriptionExhaustedOpenRouterOnly: overflow,
	}})
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, instID)
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionStateModelsEnabledContextKey{}, true)
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{"deepseek/deepseek-v4-pro"})
	ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderConcentrate, Plaintext: []byte("sk-byok-concentrate-synthetic")},
	})

	req := router.Request{
		EnabledProviders: map[string]struct{}{
			providers.ProviderOpenRouter:  {},
			providers.ProviderConcentrate: {},
		},
	}
	rec := httptest.NewRecorder()
	in := dispatch.FailoverInputs{
		Purpose:                  inference.PurposeOpenAIChatCompletions,
		Writer:                   rec,
		Prelude:                  dispatch.NewPreludeBuffer(rec),
		InitialDecision:          router.Decision{Model: "claude-opus-4-8", Provider: providers.ProviderAnthropic},
		SubscriptionStateRequest: &req,
		SubscriptionStateHeaders: http.Header{},
		BuildAlternative: func(_ router.Decision) (dispatch.UpstreamAttempt, error) {
			return func(actx context.Context, d router.Decision, p dispatch.Upstream) error {
				return p.Proxy(actx, d, providers.PreparedRequest{}, rec, httptest.NewRequestWithContext(actx, http.MethodPost, "/v1/chat/completions", nil))
			}, nil
		},
	}

	if overflow {
		in.OnSubscriptionStatePaidTarget = func(d router.Decision, bindings []catalog.ProviderBinding) {
			if d.Provider != providers.ProviderOpenRouter || len(bindings) != 1 || bindings[0].Provider != providers.ProviderOpenRouter {
				t.Errorf("overflow paid target = %s with %d bindings, want OpenRouter with one binding", d.Provider, len(bindings))
			}
		}
		// A servable paid target does not pass through the fixed fallback branch.
		in.InitialDecision = router.Decision{Model: "deepseek/deepseek-v4-pro", Provider: providers.ProviderOpenRouter}
	}
	_, err := svc.dispatchSubscriptionStateModels(ctx, in)
	if err != nil {
		t.Fatalf("dispatchSubscriptionStateModels failed: %v", err)
	}
	if overflow {
		if openRouter.callCount != 1 || concentrate.callCount != 0 {
			t.Fatalf("OpenRouter-only overflow dispatched openrouter=%d concentrate=%d", openRouter.callCount, concentrate.callCount)
		}
		return
	}
	if concentrate.callCount != 1 || openRouter.callCount != 0 {
		t.Fatalf("paid lane dispatched openrouter=%d concentrate=%d; want concentrate=1 (customer BYOK) before openrouter=0 (deployment)",
			openRouter.callCount, concentrate.callCount)
	}
	if concentrate.sawCreds == nil || concentrate.sawCreds.Source != requestcontext.SourceBYOK {
		t.Fatalf("concentrate saw creds=%+v, want SourceBYOK", concentrate.sawCreds)
	}
}

type paidLaneStaticRouter struct {
	decision router.Decision
}

func (r paidLaneStaticRouter) Route(_ context.Context, _ router.Request) (router.Decision, error) {
	return r.decision, nil
}

func TestSubscriptionStatePaidLaneHonouredPolicyPinSkipsBYOKReselection(t *testing.T) {
	openRouter := &recordingProviderClient{name: providers.ProviderOpenRouter}
	concentrate := &recordingProviderClient{name: providers.ProviderConcentrate}

	svc := withHMMPorts(NewService(
		paidLaneStaticRouter{decision: router.Decision{
			Model:    "deepseek/deepseek-v4-pro",
			Provider: providers.ProviderOpenRouter,
			Metadata: &router.RoutingMetadata{PolicyPinHonoured: true},
		}},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderOpenRouter:  openRouter,
			providers.ProviderConcentrate: concentrate,
		}),
		nil, nil, false, "", "", nil,
	))

	instID := uuid.New()
	ctx := context.Background()
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, instID)
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionStateModelsEnabledContextKey{}, true)
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{"deepseek/deepseek-v4-pro"})
	ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderConcentrate, Plaintext: []byte("sk-byok-concentrate-synthetic")},
	})

	req := router.Request{
		EnabledProviders: map[string]struct{}{
			providers.ProviderOpenRouter:  {},
			providers.ProviderConcentrate: {},
		},
	}
	rec := httptest.NewRecorder()
	in := dispatch.FailoverInputs{
		Purpose:                  inference.PurposeOpenAIChatCompletions,
		Writer:                   rec,
		Prelude:                  dispatch.NewPreludeBuffer(rec),
		InitialDecision:          router.Decision{Model: "claude-opus-4-8", Provider: providers.ProviderAnthropic},
		SubscriptionStateRequest: &req,
		SubscriptionStateHeaders: http.Header{},
		BuildAlternative: func(_ router.Decision) (dispatch.UpstreamAttempt, error) {
			return func(actx context.Context, d router.Decision, p dispatch.Upstream) error {
				return p.Proxy(actx, d, providers.PreparedRequest{}, rec, httptest.NewRequestWithContext(actx, http.MethodPost, "/v1/chat/completions", nil))
			}, nil
		},
	}

	_, err := svc.dispatchSubscriptionStateModels(ctx, in)
	if err != nil {
		t.Fatalf("dispatchSubscriptionStateModels failed: %v", err)
	}
	if openRouter.callCount != 1 || concentrate.callCount != 0 {
		t.Fatalf("honoured policy pin dispatched openrouter=%d concentrate=%d; want openrouter=1 concentrate=0",
			openRouter.callCount, concentrate.callCount)
	}
}

func TestSubscriptionStatePaidLaneSkipsUnservableBYOKSwitch(t *testing.T) {
	openRouter := &recordingProviderClient{name: providers.ProviderOpenRouter}

	svc := withHMMPorts(NewService(
		paidLaneOpenRouterFirstRouter{},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderOpenRouter: openRouter,
		}),
		nil, nil, false, "", "", nil,
	))

	instID := uuid.New()
	ctx := context.Background()
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, instID)
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionStateModelsEnabledContextKey{}, true)
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{"deepseek/deepseek-v4-pro"})
	ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderConcentrate, Plaintext: []byte("sk-byok-concentrate-synthetic")},
	})

	req := router.Request{
		EnabledProviders: map[string]struct{}{
			providers.ProviderOpenRouter:  {},
			providers.ProviderConcentrate: {},
		},
	}
	rec := httptest.NewRecorder()
	in := dispatch.FailoverInputs{
		Purpose:                  inference.PurposeOpenAIChatCompletions,
		Writer:                   rec,
		Prelude:                  dispatch.NewPreludeBuffer(rec),
		InitialDecision:          router.Decision{Model: "claude-opus-4-8", Provider: providers.ProviderAnthropic},
		SubscriptionStateRequest: &req,
		SubscriptionStateHeaders: http.Header{},
		BuildAlternative: func(_ router.Decision) (dispatch.UpstreamAttempt, error) {
			return func(actx context.Context, d router.Decision, p dispatch.Upstream) error {
				return p.Proxy(actx, d, providers.PreparedRequest{}, rec, httptest.NewRequestWithContext(actx, http.MethodPost, "/v1/chat/completions", nil))
			}, nil
		},
	}

	_, err := svc.dispatchSubscriptionStateModels(ctx, in)
	if err != nil {
		t.Fatalf("dispatchSubscriptionStateModels failed: %v", err)
	}
	if openRouter.callCount != 1 {
		t.Fatalf("unconfigured BYOK provider should keep openrouter=1, got %d", openRouter.callCount)
	}
}

func TestDispatchPaidLaneTargetSkipsBYOKSwitchWhenFixedTarget(t *testing.T) {
	openRouter := &recordingProviderClient{name: providers.ProviderOpenRouter}
	concentrate := &recordingProviderClient{name: providers.ProviderConcentrate}

	svc := withHMMPorts(NewService(
		paidLaneOpenRouterFirstRouter{},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderOpenRouter:  openRouter,
			providers.ProviderConcentrate: concentrate,
		}),
		nil, nil, false, "", "", nil,
	))

	paidCtx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderConcentrate, Plaintext: []byte("sk-byok-concentrate-synthetic")},
	})

	rec := httptest.NewRecorder()
	var dispatchedProvider string
	in := dispatch.FailoverInputs{
		Purpose:                  inference.PurposeOpenAIChatCompletions,
		Writer:                   rec,
		Prelude:                  dispatch.NewPreludeBuffer(rec),
		SubscriptionStateHeaders: http.Header{},
		BuildAlternative: func(d router.Decision) (dispatch.UpstreamAttempt, error) {
			dispatchedProvider = d.Provider
			return func(actx context.Context, dec router.Decision, p dispatch.Upstream) error {
				return p.Proxy(actx, dec, providers.PreparedRequest{}, rec, httptest.NewRequestWithContext(actx, http.MethodPost, "/v1/chat/completions", nil))
			}, nil
		},
	}

	enabled := map[string]struct{}{
		providers.ProviderOpenRouter:  {},
		providers.ProviderConcentrate: {},
	}
	target := router.Decision{Model: "deepseek/deepseek-v4-pro", Provider: providers.ProviderOpenRouter}
	_, err := dispatchPaidLaneTarget(paidCtx, paidCtx, svc, enabled, in, target, true)
	if err != nil {
		t.Fatalf("dispatchPaidLaneTarget failed: %v", err)
	}
	if dispatchedProvider != providers.ProviderOpenRouter {
		t.Fatalf("fixed target should stay on %q, got %q", providers.ProviderOpenRouter, dispatchedProvider)
	}
}
