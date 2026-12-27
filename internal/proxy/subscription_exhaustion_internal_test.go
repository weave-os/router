package proxy

import (
	"context"
	"net/http"
	"testing"
	"time"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/requestcontext"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const exhaustedSubToken = "sk-ant-oat01-subscription-token"

// observerWithSnapshot builds an observer pre-seeded with one snapshot for the
// given token, using a fixed clock so the reading stays fresh for the test.
func observerWithSnapshot(token string, snap usage.Snapshot) *usage.Observer {
	now := time.Unix(1_000_000, 0)
	o := usage.NewObserver([]byte("salt"), 10*time.Minute, func() time.Time { return now })
	o.Record(o.Key([]byte(token)), snap)
	return o
}

func exhaustedSnapshot() usage.Snapshot {
	return usage.Snapshot{Secondary: usage.Window{UsedPercent: 1.0, WindowMinutes: 10080}}
}

func TestExhaustedClaudeAutomaticFunding(t *testing.T) {
	svc := newServiceWithProviders(t, nil).WithUsageObserver(observerWithSnapshot(exhaustedSubToken, exhaustedSnapshot()))
	ctx := billing.WithSubscriptionOnly(t.Context(), billing.SubscriptionOnlyCreditsDepleted)
	ctx = context.WithValue(ctx, credentials.AnthropicSubscriptionContextKey{}, exhaustedSubToken)
	ctx = credentials.WithExternalKeys(ctx, []*auth.ExternalAPIKey{{Provider: providers.ProviderOpenAI, Plaintext: []byte("synthetic-openai")}}, nil)
	enabled := map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenAI: {}}
	req := router.Request{EnabledProviders: enabled}
	req.TranslationRequirements.Endpoint = router.EndpointAnthropicMessages
	headers := http.Header{"X-Api-Key": {"sk-ant-api-synthetic"}}
	require.Contains(t, automaticFundedProviders(ctx, svc, req, headers, false), providers.ProviderAnthropic)
	require.Contains(t, automaticFundedProviders(ctx, svc, req, nil, true), providers.ProviderAnthropic)
	req.Candidates.AllowedModels = map[string]struct{}{"claude-haiku-4-5": {}}
	require.Contains(t, automaticFundedProviders(ctx, svc, req, nil, false), providers.ProviderAnthropic)
	req.Candidates.AllowedModels = map[string]struct{}{"gpt-5.5": {}}
	req.TranslationRequirements.Endpoint = router.EndpointOpenAIChat
	require.NotContains(t, automaticFundedProviders(ctx, svc, req, headers, false), providers.ProviderAnthropic)
	require.Len(t, enabled, 2)
}

func TestUnfundedSiblingHonorsProviderExclusions(t *testing.T) {
	svc := newServiceWithProviders(t, nil).WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}})
	ctx := billing.WithSubscriptionOnly(t.Context(), billing.SubscriptionOnlyCreditsDepleted)
	ctx = context.WithValue(ctx, requestcontext.CredentialsContextKey{}, requestcontext.SubscriptionCredsFromToken(exhaustedSubToken))
	ctx = credentials.WithExternalKeys(ctx, []*auth.ExternalAPIKey{{Provider: providers.ProviderOpenAI, Plaintext: []byte("synthetic-openai")}}, nil)
	require.Equal(t, map[string]struct{}{providers.ProviderOpenAI: {}}, rescueKeyedProviders(ctx, svc, ReasonSiblingFailover))
	excluded := []string{providers.ProviderOpenAI}
	require.Empty(t, rescueKeyedProviders(context.WithValue(ctx, requestcontext.InstallationExcludedProvidersContextKey{}, excluded), svc, ReasonSiblingFailover))
	require.Empty(t, rescueKeyedProviders(context.WithValue(ctx, SessionDisabledProvidersContextKey{}, excluded), svc, ReasonSiblingFailover))
}

func TestResolveAndInjectCredentials_SuppressedSubscriptionFallsThroughToBYOK(t *testing.T) {
	// With the subscription suppressed (its plan window is spent), a present
	// inbound subscription bearer must be skipped so resolution falls through to
	// the BYOK Anthropic key — the turn then serves on that key, not the dead
	// token, and bills at full cost (servedOnSubscription reads non-OAuth).
	ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderAnthropic, Plaintext: []byte("sk-ant-api-byok")},
	})
	ctx = credentials.WithSuppressedClaudeSubscription(ctx)
	headers := http.Header{"Authorization": []string{"Bearer " + exhaustedSubToken}}

	out := credentials.ResolveAndInjectCredentials(ctx, providers.ProviderAnthropic, "claude-opus-4-8", headers)
	creds := credentials.CredentialsFromContext(out)
	require.NotNil(t, creds)
	assert.False(t, creds.OAuth, "the spent subscription token must be skipped")
	assert.Equal(t, []byte("sk-ant-api-byok"), creds.APIKey,
		"resolution must fall through to the BYOK Anthropic key")
	assert.False(t, credentials.ServedOnSubscription(out),
		"a suppressed-subscription turn must bill at full cost, not the subscription rate")
}

func TestResolveAndInjectCredentials_SuppressedSubscriptionFallsThroughToDeployment(t *testing.T) {
	// No BYOK, subscription credential present, subscription suppressed:
	// resolution resolves to NO credential, so the Anthropic provider client uses
	// its own deployment key (the Weave key).
	ctx := context.WithValue(context.Background(), credentials.AnthropicSubscriptionContextKey{}, exhaustedSubToken)
	ctx = credentials.WithSuppressedClaudeSubscription(ctx)

	out := credentials.ResolveAndInjectCredentials(ctx, providers.ProviderAnthropic, "claude-opus-4-8", http.Header{})
	assert.Nil(t, credentials.CredentialsFromContext(out),
		"with the subscription suppressed and no BYOK, no credential is set so the deployment key serves the turn")
}

func TestResolveAndInjectCredentials_SuppressedInboundBearerNotReResolved(t *testing.T) {
	// Self-hosted (no router key, no BYOK): the spent subscription arrives as an
	// inbound Authorization bearer. With suppression on, neither the
	// subscription-first block NOR the later ExtractClientCredentials fallback may
	// re-resolve it — resolution must end with no credential so the deployment
	// Anthropic key serves the turn.
	ctx := credentials.WithSuppressedClaudeSubscription(context.Background())
	headers := http.Header{"Authorization": []string{"Bearer " + exhaustedSubToken}}

	out := credentials.ResolveAndInjectCredentials(ctx, providers.ProviderAnthropic, "claude-opus-4-8", headers)
	assert.Nil(t, credentials.CredentialsFromContext(out),
		"a suppressed inbound subscription bearer must not be re-resolved via client extraction")
}

func TestResolveAndInjectCredentials_SuppressedKeepsRealClientApiKey(t *testing.T) {
	// Suppression targets the spent OAuth subscription only. A self-hosted caller
	// supplying a real Anthropic API key (sk-ant-api-, non-OAuth) must still have
	// it resolved — it is a valid non-subscription credential, not the dead token.
	ctx := credentials.WithSuppressedClaudeSubscription(context.Background())
	headers := http.Header{"X-Api-Key": []string{"sk-ant-api-real-client-key"}}

	out := credentials.ResolveAndInjectCredentials(ctx, providers.ProviderAnthropic, "claude-opus-4-8", headers)
	creds := credentials.CredentialsFromContext(out)
	require.NotNil(t, creds, "a real client API key is not the suppressed subscription and must be kept")
	assert.False(t, creds.OAuth)
	assert.Equal(t, []byte("sk-ant-api-real-client-key"), creds.APIKey)
}

func TestResolveAndInjectCredentials_ClaudeSuppressionLeavesCodexIntact(t *testing.T) {
	// A caller with BOTH a healthy Codex subscription and an exhausted Claude
	// subscription, routed to an OpenAI model: the Claude-scoped suppression must
	// NOT touch the Codex token — the OpenAI turn still bills the customer's Codex
	// plan. (Regression: the flag previously suppressed both families.)
	ctx := context.WithValue(context.Background(), credentials.OpenAISubscriptionContextKey{}, codexTestJWT)
	ctx = context.WithValue(ctx, credentials.OpenAIAccountIDContextKey{}, "acct-1")
	ctx = credentials.WithSuppressedClaudeSubscription(ctx)

	out := credentials.ResolveAndInjectCredentials(ctx, providers.ProviderOpenAI, "gpt-5.6-sol", http.Header{})
	creds := credentials.CredentialsFromContext(out)
	require.NotNil(t, creds)
	assert.True(t, creds.OAuth, "the Codex subscription must survive Claude-only suppression")
	assert.Equal(t, requestcontext.SourceCodexSubscription, creds.Source)
}

func TestResolveAndInjectCredentials_UnsuppressedSubscriptionStillWins(t *testing.T) {
	// Control: without suppression, the subscription token still wins (the steady
	// state for a plan with headroom) — the suppression carve-out must not leak
	// into the normal path.
	ctx := context.WithValue(context.Background(), credentials.AnthropicSubscriptionContextKey{}, exhaustedSubToken)

	out := credentials.ResolveAndInjectCredentials(ctx, providers.ProviderAnthropic, "claude-opus-4-8", http.Header{})
	creds := credentials.CredentialsFromContext(out)
	require.NotNil(t, creds)
	assert.True(t, creds.OAuth, "a non-suppressed subscription must still be resolved")
	assert.Equal(t, requestcontext.SourceSubscription, creds.Source)
}

func TestClaudeSubscriptionExhausted(t *testing.T) {
	headers := func() http.Header {
		return http.Header{"Authorization": []string{"Bearer " + exhaustedSubToken}}
	}
	deploymentKeyed := map[string]struct{}{providers.ProviderAnthropic: {}}

	t.Run("exhausted snapshot + deployment key", func(t *testing.T) {
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(),
			credentials: credentials.Brokerage{UsageObserver: observerWithSnapshot(exhaustedSubToken, exhaustedSnapshot()), KeyedProviders: deploymentKeyed},
		}
		assert.True(t, s.claudeSubscriptionExhausted(context.Background(), headers()))
	})

	t.Run("exhausted without fallback key is unavailable", func(t *testing.T) {
		// Without a deployment / BYOK Anthropic key, a spent plan is still
		// unavailable: the turn is refused rather than billing overage or 429ing.
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(),
			credentials: credentials.Brokerage{UsageObserver: observerWithSnapshot(exhaustedSubToken, exhaustedSnapshot()), KeyedProviders: map[string]struct{}{}},
		}
		assert.True(t, s.claudeSubscriptionExhausted(context.Background(), headers()))
	})

	t.Run("subscription has headroom", func(t *testing.T) {
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(),
			credentials: credentials.Brokerage{UsageObserver: observerWithSnapshot(exhaustedSubToken, usage.Snapshot{
				Secondary: usage.Window{UsedPercent: 0.80, WindowMinutes: 10080},
			}), KeyedProviders: deploymentKeyed},
		}
		assert.False(t, s.claudeSubscriptionExhausted(context.Background(), headers()))
	})

	t.Run("no subscription token present", func(t *testing.T) {
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(),
			credentials: credentials.Brokerage{UsageObserver: observerWithSnapshot(exhaustedSubToken, exhaustedSnapshot()), KeyedProviders: deploymentKeyed},
		}
		assert.False(t, s.claudeSubscriptionExhausted(context.Background(), http.Header{}))
	})

	t.Run("observer not wired", func(t *testing.T) {
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), credentials: credentials.Brokerage{KeyedProviders: deploymentKeyed}}
		assert.False(t, s.claudeSubscriptionExhausted(context.Background(), headers()))
	})

	t.Run("token present but never observed", func(t *testing.T) {
		now := time.Unix(1_000_000, 0)
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(),
			credentials: credentials.Brokerage{UsageObserver: usage.NewObserver([]byte("salt"), time.Minute, func() time.Time { return now }), KeyedProviders: deploymentKeyed},
		}
		assert.False(t, s.claudeSubscriptionExhausted(context.Background(), headers()),
			"a never-observed credential is cold-start slack, not exhausted")
	})
}

func TestAnthropicFallbackKeyAvailable(t *testing.T) {
	t.Run("deployment key present", func(t *testing.T) {
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), credentials: credentials.Brokerage{KeyedProviders: map[string]struct{}{providers.ProviderAnthropic: {}}}}
		assert.True(t, s.credentials.AnthropicFallbackKeyAvailable(context.Background()))
	})
	t.Run("BYOK present", func(t *testing.T) {
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}
		ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
			{Provider: providers.ProviderAnthropic, Plaintext: []byte("sk-ant-api-byok")},
		})
		assert.True(t, s.credentials.AnthropicFallbackKeyAvailable(ctx))
	})
	t.Run("neither", func(t *testing.T) {
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), credentials: credentials.Brokerage{KeyedProviders: map[string]struct{}{providers.ProviderOpenAI: {}}}}
		assert.False(t, s.credentials.AnthropicFallbackKeyAvailable(context.Background()))
	})
	t.Run("nil deploymentKeyedProviders, no BYOK", func(t *testing.T) {
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}
		assert.False(t, s.credentials.AnthropicFallbackKeyAvailable(context.Background()))
	})
}

// TestBaselineFailoverCtxSuppression covers the baseline-failover path: the
// primary dispatch went to a non-Anthropic provider, so no Anthropic
// credential is on ctx, and the exhausted subscription arrives only as the
// inbound OAuth bearer. Suppression must be stamped on ctx (not just
// baselineCtx) so the later re-resolution drops the bearer and the turn does
// not bill against the spent subscription.
func TestBaselineFailoverCtxSuppression(t *testing.T) {
	headers := http.Header{"Authorization": []string{"Bearer " + exhaustedSubToken}}
	base := context.Background()

	t.Run("unsuppressed ctx resolves the inbound bearer", func(t *testing.T) {
		out := credentials.ResolveAndInjectCredentials(base, providers.ProviderAnthropic, "claude-opus-4-8", headers)
		assert.True(t, credentials.ServedOnSubscription(out),
			"without suppression the OAuth bearer is injected and the turn bills the subscription")
	})

	t.Run("suppressed ctx drops the bearer", func(t *testing.T) {
		suppressed := credentials.WithSuppressedClaudeSubscription(base)
		out := credentials.ResolveAndInjectCredentials(suppressed, providers.ProviderAnthropic, "claude-opus-4-8", headers)
		assert.False(t, credentials.ServedOnSubscription(out),
			"with suppression the OAuth bearer is dropped and the turn bills at full cost")
		creds := credentials.CredentialsFromContext(out)
		assert.True(t, creds == nil || !creds.OAuth,
			"no Anthropic OAuth credential must be present: deployment key serves the turn")
	})
}
