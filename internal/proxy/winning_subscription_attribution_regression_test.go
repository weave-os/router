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
	onServe func(ctx context.Context, decision router.Decision)
}

func (*winningSubAttributionClient) SupportsSubscriptions() bool { return true }

func (c *winningSubAttributionClient) Proxy(ctx context.Context, decision router.Decision, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	if c.onServe != nil {
		c.onServe(ctx, decision)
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

// TestChatTurnFinishPreservesWinningCodexSubscriptionAttribution verifies that
// once an upstream attempt succeeds on a Codex subscription, post-dispatch
// credential settlement in chatTurnDispatch.finish preserves
// usage.WinningCredentials even if the token is concurrently marked denied in
// SubscriptionModels, and does not bill Weave credits for a subscription-served turn.
func TestChatTurnFinishPreservesWinningCodexSubscriptionAttribution(t *testing.T) {
	now := time.Now()
	repo := &auxBillingRepo{}
	var svc *Service
	var servedOAuth bool
	client := &winningSubAttributionClient{
		onServe: func(ctx context.Context, decision router.Decision) {
			creds := credentials.CredentialsFromContext(ctx)
			if creds != nil && creds.OAuth && len(creds.AccountID) > 0 {
				servedOAuth = true
				svc.credentials.SubscriptionModels.DenyForProvider(creds.APIKey, providers.ProviderOpenAI, decision.Model, now.Add(time.Hour))
			}
		},
	}

	svc = withHMMPorts(NewService(
		staticRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "hmm"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: client}),
		nil, nil, false, providers.ProviderOpenAI, "gpt-5.6-sol", nil)).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}})
	svc.billing = billing.NewService(repo)
	svc.clock = func() time.Time { return now }
	svc.engine.SetRetrySleep(noopSleep)

	ctx := context.WithValue(context.Background(), ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppCodex})
	ctx = outOfRosterBillingCtx(ctx)
	body := `{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"synthetic"}]}]}`
	rec := httptest.NewRecorder()

	err := svc.ProxyOpenAIResponses(ctx, []byte(body), rec, codexSubHTTPRequest(t.Context(), "/v1/responses", body))
	require.NoError(t, err)
	require.True(t, servedOAuth, "turn must have been served by the Codex OAuth subscription")

	require.Eventually(t, func() bool { return len(repo.snapshot()) == 1 }, 2*time.Second, 10*time.Millisecond)
	debit := repo.snapshot()[0]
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
