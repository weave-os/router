package proxy_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions"
)

const goldenOwnSpentClaudeToken = "sk-ant-oat01-golden-own-spent"

func withSpentClaudePoolAndFreeCodexPool(svc *proxy.Service, h *goldenHarness) *proxy.Service {
	observer := usage.NewObserver([]byte("golden-salt"), time.Hour, h.clock.Now)
	observer.Record(observer.Key([]byte(goldenOwnSpentClaudeToken)), usage.Snapshot{
		Secondary: usage.Window{UsedPercent: 1.0, WindowMinutes: 10080},
	})
	claude := newGoldenSubscriptionPool(h.clock.Now, "claude-seat")
	claude.cooling["claude-seat"] = goldenClaudeSeatReset
	return svc.WithUsageObserver(observer).WithManagedSubscriptions(goldenProviderPools{
		subscriptions.ProviderClaude: claude,
		subscriptions.ProviderCodex:  newGoldenSubscriptionPool(h.clock.Now, "codex-seat"),
	})
}

func goldenSpentClaudePoolWithCodexPoolCtx(ctx context.Context) context.Context {
	models := []string{goldenAnthropicModel, goldenCodexModel}
	ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{
		ClientApp: requestcontext.ClientAppClaudeCode,
		SessionID: "golden-claude-pool-switch-session",
	})
	ctx = proxy.WithSubscriptionStateModels(ctx, models, models)
	ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{
		{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &goldenClaudeSeatReset},
		{ID: "codex-seat", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive},
	})
	ctx = credentials.WithManagedSubscriptionUsage(ctx)
	return context.WithValue(ctx, credentials.AnthropicSubscriptionContextKey{}, goldenOwnSpentClaudeToken)
}

func withSpentCodexPoolAndFreeClaudePool(svc *proxy.Service, h *goldenHarness) *proxy.Service {
	observer := usage.NewObserver([]byte("golden-salt"), time.Hour, h.clock.Now)
	observer.Record(observer.Key([]byte("eyJhbGciOiJIUzI1NiJ9.golden-codex-jwt.signature")), usage.Snapshot{
		Primary: usage.Window{UsedPercent: 1.0, WindowMinutes: 300, ResetAt: goldenCodexSeatReset},
	})
	codex := newGoldenSubscriptionPool(h.clock.Now, "codex-seat")
	codex.cooling["codex-seat"] = goldenCodexSeatReset
	return svc.WithUsageObserver(observer).WithManagedSubscriptions(goldenProviderPools{
		subscriptions.ProviderCodex:  codex,
		subscriptions.ProviderClaude: newGoldenSubscriptionPool(h.clock.Now, "claude-seat"),
	})
}

func goldenSpentCodexPoolWithClaudePoolCtx(ctx context.Context) context.Context {
	models := []string{goldenCodexModel, goldenAnthropicModel}
	ctx = goldenCodexCtx(ctx)
	ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{
		ClientApp: requestcontext.ClientAppCodex,
		SessionID: "golden-codex-pool-switch-session",
	})
	ctx = proxy.WithSubscriptionStateModels(ctx, models, models)
	ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{
		{ID: "codex-seat", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &goldenCodexSeatReset},
		{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateActive},
	})
	return credentials.WithManagedSubscriptionUsage(ctx)
}

// goldenPoolSwitchNudgeScenarios pin pool-to-pool subscription failovers: when
// the primary provider's pool is spent and another managed subscription pool
// serves the turn, the stream keeps the normal pool-switch marker instead of
// telling the caller their own plan is out of usage.
func goldenPoolSwitchNudgeScenarios() []goldenScenario {
	return []goldenScenario{
		{
			name:    ingressAnthropic + "_stream_spent_claude_pool_fails_over_to_codex_pool_without_reconnect_nudge",
			ingress: ingressAnthropic,
			decisions: []router.Decision{
				decision(providers.ProviderAnthropic, goldenAnthropicModel),
				decision(providers.ProviderOpenAI, goldenCodexModel),
			},
			upstreams: map[string][]goldenStep{
				providers.ProviderAnthropic: {anthropicOK(true, "claude unused")},
				providers.ProviderOpenAI:    {goldenResponsesOK("served on codex pool")},
			},
			requests: []goldenRequest{{
				body:            `{"model":"` + goldenAnthropicModel + `","stream":true,"max_tokens":1024,"messages":[{"role":"user","content":"fix the failing test"}]}`,
				decorateContext: goldenSpentClaudePoolWithCodexPoolCtx,
			}},
			configure: withSpentClaudePoolAndFreeCodexPool,
		},
		{
			name:    ingressOpenAI + "_stream_spent_codex_pool_fails_over_to_claude_pool_without_reconnect_nudge",
			ingress: ingressOpenAI,
			decisions: []router.Decision{
				decision(providers.ProviderOpenAI, goldenCodexModel),
				decision(providers.ProviderAnthropic, goldenAnthropicModel),
			},
			upstreams: map[string][]goldenStep{
				providers.ProviderOpenAI:    {goldenResponsesOK("codex unused")},
				providers.ProviderAnthropic: {anthropicOK(true, "served on claude pool")},
			},
			requests: []goldenRequest{{
				body:            `{"model":"` + goldenCodexModel + `","stream":true,"messages":[{"role":"user","content":"fix the failing test"}]}`,
				decorateContext: goldenSpentCodexPoolWithClaudePoolCtx,
			}},
			configure: withSpentCodexPoolAndFreeClaudePool,
		},
	}
}

// TestSpentClaudePoolFailingOverToCodexPoolDoesNotNudgeReconnect pins the
// invariant that switching from an exhausted Claude subscription pool to an
// active Codex subscription pool must not tell the user their own Claude plan
// is out of usage or ask them to reconnect a Claude seat.
func TestSpentClaudePoolFailingOverToCodexPoolDoesNotNudgeReconnect(t *testing.T) {
	t.Parallel()
	sc := goldenPoolSwitchNudgeScenarios()[0]
	h := newGoldenHarness(t, sc)
	served := h.serve(t, sc.ingress, sc.requests[0])
	require.Equal(t, http.StatusOK, served.Response.Status, "response: %+v", served.Response.Body)
	last := served.Attempts[len(served.Attempts)-1]
	require.Equal(t, "ok", last.Outcome)
	require.Equal(t, providers.ProviderOpenAI, last.Provider)
	require.Equal(t, goldenCodexModel, last.Model)
	raw, err := json.Marshal(served.Response)
	require.NoError(t, err)
	require.Contains(t, string(raw), "served on codex pool")
	require.NotContains(t, string(raw), "your own Claude plan is out of usage")
	require.NotContains(t, string(raw), "Connect or reconnect a Claude seat")
}

// TestSpentCodexPoolFailingOverToClaudePoolDoesNotNudgeReconnect pins the
// symmetric invariant for an exhausted Codex pool failing over to Claude.
func TestSpentCodexPoolFailingOverToClaudePoolDoesNotNudgeReconnect(t *testing.T) {
	t.Parallel()
	sc := goldenPoolSwitchNudgeScenarios()[1]
	h := newGoldenHarness(t, sc)
	served := h.serve(t, sc.ingress, sc.requests[0])
	require.Equal(t, http.StatusOK, served.Response.Status, "response: %+v", served.Response.Body)
	last := served.Attempts[len(served.Attempts)-1]
	require.Equal(t, "ok", last.Outcome)
	require.Equal(t, providers.ProviderAnthropic, last.Provider)
	require.Equal(t, goldenAnthropicModel, last.Model)
	raw, err := json.Marshal(served.Response)
	require.NoError(t, err)
	require.Contains(t, string(raw), "served on claude pool")
	require.NotContains(t, string(raw), "your own ChatGPT (Codex) plan is out of usage")
	require.NotContains(t, string(raw), "Connect or reconnect a Codex seat")
}

// TestSpentCodexResponsesPaidFallbackEmitsSingleReconnectNotice pins that a
// streaming Responses turn with a spent Codex plan and no covering seat on any
// pool emits only the reconnect notice (never a separate model-selection notice
// ahead of it).
func TestSpentCodexResponsesPaidFallbackEmitsSingleReconnectNotice(t *testing.T) {
	t.Parallel()
	sc := goldenScenario{
		name:      ingressResponses + "_stream_spent_codex_paid_fallback_single_notice",
		ingress:   ingressResponses,
		decisions: []router.Decision{decision(providers.ProviderOpenAI, goldenCodexModel)},
		upstreams: map[string][]goldenStep{
			providers.ProviderOpenAI: {goldenResponsesOK("served on credits")},
		},
		requests: []goldenRequest{{
			body:    goldenResponsesBody(true),
			headers: goldenCodexHeaders,
			decorateContext: func(ctx context.Context) context.Context {
				ctx = goldenCodexCtx(ctx)
				ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{
					ClientApp: requestcontext.ClientAppCodex,
					SessionID: "golden-codex-paid-fallback-session",
				})
				ctx = proxy.WithSubscriptionStateModels(ctx, []string{goldenCodexModel}, []string{goldenCodexModel})
				ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{
					{ID: "codex-seat", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &goldenCodexSeatReset},
				})
				return credentials.WithManagedSubscriptionUsage(ctx)
			},
		}},
		configure: func(svc *proxy.Service, h *goldenHarness) *proxy.Service {
			observer := usage.NewObserver([]byte("golden-salt"), time.Hour, h.clock.Now)
			observer.Record(observer.Key([]byte("eyJhbGciOiJIUzI1NiJ9.golden-codex-jwt.signature")), usage.Snapshot{
				Primary: usage.Window{UsedPercent: 1.0, WindowMinutes: 300, ResetAt: goldenCodexSeatReset},
			})
			codex := newGoldenSubscriptionPool(h.clock.Now, "codex-seat")
			codex.cooling["codex-seat"] = goldenCodexSeatReset
			return svc.WithUsageObserver(observer).WithManagedSubscriptions(goldenProviderPools{
				subscriptions.ProviderCodex: codex,
			})
		},
	}
	h := newGoldenHarness(t, sc)
	served := h.serve(t, sc.ingress, sc.requests[0])
	require.Equal(t, http.StatusOK, served.Response.Status, "response: %+v", served.Response.Body)
	var noticeTexts []string
	for _, ev := range served.Response.Events {
		if ev.Event != "response.output_text.delta" {
			continue
		}
		data, _ := ev.Data.(map[string]any)
		if delta, _ := data["delta"].(string); strings.Contains(delta, "✦ **Weave Router** →") {
			noticeTexts = append(noticeTexts, delta)
		}
	}
	require.Len(t, noticeTexts, 1, "expected a single router notice, got: %v", noticeTexts)
	require.Contains(t, noticeTexts[0], "your own ChatGPT (Codex) plan is out of usage")
}
