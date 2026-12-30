package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/telemetry/spans"
)

type winningSubAttributionClient struct {
	onServe func(ctx context.Context, decision router.Decision) error
}

func (*winningSubAttributionClient) SupportsSubscriptions() bool { return true }

func (c *winningSubAttributionClient) Proxy(ctx context.Context, decision router.Decision, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	if err := c.onServe(ctx, decision); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, frame := range []string{
		`{"type":"response.output_text.delta","output_index":0,"delta":"served"}`,
		`{"type":"response.completed","response":{"id":"resp_win_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"served"}]}],"usage":{"input_tokens":120,"output_tokens":45}}}`,
	} {
		_, _ = io.WriteString(w, "data: "+frame+"\n\n")
	}
	return nil
}

func (*winningSubAttributionClient) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return providers.ErrNotImplemented
}

// The second request receives a model rejection while the first request is
// still in flight. The rejection affects future routing, but the subscription
// already funded the first request.
func TestChatTurnFinishPreservesWinningCodexSubscriptionAttribution(t *testing.T) {
	repo := &auxBillingRepo{}
	ctx := context.WithValue(t.Context(), ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppCodex})
	ctx = outOfRosterBillingCtx(ctx)
	body := `{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"synthetic"}]}]}`
	var svc *Service
	serve := func(turnCtx context.Context) error {
		return svc.ProxyOpenAIResponses(turnCtx, []byte(body), httptest.NewRecorder(), codexSubHTTPRequest(turnCtx, "/v1/responses", body))
	}
	calls := 0
	client := &winningSubAttributionClient{
		onServe: func(attemptCtx context.Context, decision router.Decision) error {
			calls++
			require.True(t, credentials.ServedOnCodexSubscription(attemptCtx))
			if calls > 1 {
				return credentials.CodexSubscriptionModelUnavailable(decision.Model)
			}
			require.Error(t, serve(billing.WithWeaveCreditsDenied(ctx)))
			creds := credentials.CredentialsFromContext(attemptCtx)
			require.True(t, svc.credentials.SubscriptionModels.DeniedForProvider(creds.APIKey, decision.Provider, decision.Model, svc.clock.Now()))
			return nil
		},
	}

	svc = withHMMPorts(NewService(
		staticRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "hmm"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: client}),
		nil, nil, false, providers.ProviderOpenAI, "gpt-5.6-sol", nil)).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}})
	svc.billing = billing.NewService(repo)
	svc.engine.SetRetrySleep(noopSleep)

	require.NoError(t, serve(ctx))
	require.Equal(t, 2, calls)
	debits := repo.snapshot()
	require.Len(t, debits, 1)
	debit := debits[0]
	assert.Positive(t, debit.NotionalCostMicros, "served turn usage must still be accounted")
	assert.Zero(t, debit.DeltaUsdMicros, "subscription-served turn must not bill Weave credits even if the token is denied before finish")
}

func TestSettlementCredentialsContext(t *testing.T) {
	winningBYOK := &requestcontext.Credentials{APIKey: []byte("sk-byok-win"), Source: requestcontext.SourceBYOK}
	staleOAuth := &requestcontext.Credentials{APIKey: []byte("sk-ant-oat01-stale"), OAuth: true, Source: requestcontext.SourceSubscription}
	fallbackCreds := &requestcontext.Credentials{APIKey: []byte("sk-fallback"), Source: requestcontext.SourceBYOK}

	t.Run("cleared primary context does not hide finished fallback winner", func(t *testing.T) {
		ctx := credentials.ClearCredentials(context.Background())
		ctx = context.WithValue(ctx, credentials.ManagedSubscriptionUsageContextKey{}, &credentials.ManagedSubscriptionUsage{
			Finished:           true,
			WinningCredentials: winningBYOK,
		})
		fallbackCalled := false
		got := settlementCredentialsContext(ctx, func(c context.Context) context.Context {
			fallbackCalled = true
			return c
		})
		assert.False(t, fallbackCalled)
		require.Same(t, winningBYOK, credentials.CredentialsFromContext(got))
	})

	t.Run("finished deployment winner clears stale primary credentials", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), requestcontext.CredentialsContextKey{}, staleOAuth)
		ctx = context.WithValue(ctx, credentials.ManagedSubscriptionUsageContextKey{}, &credentials.ManagedSubscriptionUsage{
			Finished:           true,
			WinningCredentials: nil,
		})
		fallbackCalled := false
		got := settlementCredentialsContext(ctx, func(c context.Context) context.Context {
			fallbackCalled = true
			return c
		})
		assert.False(t, fallbackCalled)
		assert.Nil(t, credentials.CredentialsFromContext(got))
	})

	t.Run("unfinished usage delegates to fallback", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), credentials.ManagedSubscriptionUsageContextKey{}, &credentials.ManagedSubscriptionUsage{
			Finished:           false,
			WinningCredentials: winningBYOK,
		})
		fallbackCalled := false
		got := settlementCredentialsContext(ctx, func(c context.Context) context.Context {
			fallbackCalled = true
			return context.WithValue(c, requestcontext.CredentialsContextKey{}, fallbackCreds)
		})
		assert.True(t, fallbackCalled)
		require.Same(t, fallbackCreds, credentials.CredentialsFromContext(got))
	})

	t.Run("missing usage delegates to fallback", func(t *testing.T) {
		fallbackCalled := false
		got := settlementCredentialsContext(context.Background(), func(c context.Context) context.Context {
			fallbackCalled = true
			return context.WithValue(c, requestcontext.CredentialsContextKey{}, fallbackCreds)
		})
		assert.True(t, fallbackCalled)
		require.Same(t, fallbackCreds, credentials.CredentialsFromContext(got))
	})
}

func TestMessagesTurnSettlePreservesWinningCredentials(t *testing.T) {
	now := time.Now()
	svc := &Service{clock: func() time.Time { return now }}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	winningSub := &requestcontext.Credentials{APIKey: []byte("sk-ant-oat01-win"), OAuth: true, Source: requestcontext.SourceSubscription}

	makeDispatch := func(ctx context.Context) *messagesTurnDispatch {
		decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6"}
		_, span := spans.StartInferenceSpan(ctx, decision, "")
		return &messagesTurnDispatch{
			s:                  svc,
			r:                  req,
			finalProvider:      providers.ProviderAnthropic,
			decision:           decision,
			proxyStart:         now,
			rescue:             &dispatch.MessagesRescue{},
			inferenceSpan:      span,
			inferenceParentCtx: ctx,
		}
	}

	t.Run("cleared primary still settles to winning subscription", func(t *testing.T) {
		ctx := credentials.ClearCredentials(context.Background())
		ctx = context.WithValue(ctx, credentials.ManagedSubscriptionUsageContextKey{}, &credentials.ManagedSubscriptionUsage{
			Finished:           true,
			WinningCredentials: winningSub,
		})
		settled := makeDispatch(ctx).settle(ctx)
		require.Same(t, winningSub, credentials.CredentialsFromContext(settled))
	})

	t.Run("deployment winner clears stale subscription", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), requestcontext.CredentialsContextKey{}, winningSub)
		ctx = context.WithValue(ctx, credentials.ManagedSubscriptionUsageContextKey{}, &credentials.ManagedSubscriptionUsage{
			Finished:           true,
			WinningCredentials: nil,
		})
		settled := makeDispatch(ctx).settle(ctx)
		assert.Nil(t, credentials.CredentialsFromContext(settled))
	})
}
