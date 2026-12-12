package proxy

import (
	"context"
	"testing"
	"time"
	"weave-os/router/internal/routingpolicy"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/requestcontext"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func siblingService(keyed ...string) *Service {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), credentials: credentials.Brokerage{KeyedProviders: map[string]struct{}{}}}
	for _, p := range keyed {
		s.credentials.KeyedProviders[p] = struct{}{}
	}
	return s
}

func overloadedDecision(md *router.RoutingMetadata) router.Decision {
	return router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-opus-5",
		Metadata: md,
	}
}

// firstSibling is the head of the rescue walk: the candidate the turn tries first.
func firstSibling(s *Service, ctx context.Context, failed router.Decision, est, outputReserve int) (router.Decision, bool) {
	decisions := s.siblingFailoverDecisions(ctx, failed, est, 0, outputReserve)
	if len(decisions) == 0 {
		return router.Decision{}, false
	}
	return decisions[0], true
}

func siblingModels(decisions []router.Decision) []string {
	models := make([]string, 0, len(decisions))
	for _, d := range decisions {
		models = append(models, d.Model)
	}
	return models
}

func TestSiblingFailoverSelectsImageCompatibleBinding(t *testing.T) {
	const model = "xiaomi/mimo-v2.6-pro"
	s := siblingService(providers.ProviderDeepInfra, providers.ProviderOpenRouter)
	failed := overloadedDecision(&router.RoutingMetadata{
		CandidateModels: []string{"claude-opus-5", model},
		CandidateProviders: map[string]string{
			model: providers.ProviderDeepInfra,
		},
	})

	for _, tc := range []struct {
		name         string
		imageCount   int
		wantProvider string
	}{
		{name: "over DeepInfra cap", imageCount: 17, wantProvider: providers.ProviderOpenRouter},
		{name: "within DeepInfra cap", imageCount: 3, wantProvider: providers.ProviderDeepInfra},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := requestcontext.WithRequestImageCount(context.Background(), tc.imageCount)
			got, ok := firstSibling(s, ctx, failed, 1_000, 0)
			require.True(t, ok)
			assert.Equal(t, model, got.Model)
			assert.Equal(t, tc.wantProvider, got.Provider)
		})
	}
}

func TestSiblingProviderPreservesCompatibleResolvedBinding(t *testing.T) {
	for _, tc := range []struct {
		name         string
		model        string
		resolved     map[string]string
		available    map[string]struct{}
		imageCount   int
		wantProvider string
	}{
		{
			name:         "resolved OpenRouter wins over catalog order",
			model:        "moonshotai/kimi-k3",
			resolved:     map[string]string{"moonshotai/kimi-k3": providers.ProviderOpenRouter},
			available:    map[string]struct{}{providers.ProviderFireworks: {}, providers.ProviderOpenRouter: {}},
			imageCount:   17,
			wantProvider: providers.ProviderOpenRouter,
		},
		{
			name:         "capped resolved binding falls back",
			model:        "xiaomi/mimo-v2.6-pro",
			resolved:     map[string]string{"xiaomi/mimo-v2.6-pro": providers.ProviderDeepInfra},
			available:    map[string]struct{}{providers.ProviderDeepInfra: {}, providers.ProviderOpenRouter: {}},
			imageCount:   17,
			wantProvider: providers.ProviderOpenRouter,
		},
		{
			name:         "compatible resolved binding stays selected",
			model:        "xiaomi/mimo-v2.6-pro",
			resolved:     map[string]string{"xiaomi/mimo-v2.6-pro": providers.ProviderDeepInfra},
			available:    map[string]struct{}{providers.ProviderDeepInfra: {}, providers.ProviderOpenRouter: {}},
			imageCount:   3,
			wantProvider: providers.ProviderDeepInfra,
		},
		{
			name:         "unknown binding has no known image cap",
			model:        "custom-model",
			resolved:     map[string]string{"custom-model": providers.ProviderAnthropicGateway},
			available:    map[string]struct{}{providers.ProviderAnthropicGateway: {}},
			imageCount:   17,
			wantProvider: providers.ProviderAnthropicGateway,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider, ok := siblingProvider(tc.model, tc.resolved, tc.available, tc.imageCount)
			require.True(t, ok)
			assert.Equal(t, tc.wantProvider, provider)
		})
	}
}

func TestRescueBasisForTurnKeepsHeldPrimaryIdentity(t *testing.T) {
	primary := router.Decision{Provider: providers.ProviderOpenAIGateway, Model: "gpt-6-luna", Reason: "held_pin"}
	fresh := &router.RoutingMetadata{
		RescueModels:        []string{"claude-opus-5-5"},
		SelectedArmID:       "fresh-arm",
		SelectedRosterArmID: "fresh-arm:high",
	}
	turn := routingpolicy.TurnRoute{StickyHit: true, Fresh: router.Decision{Model: "claude-opus-5-5", Metadata: fresh}}

	basis := rescueBasisForTurn(primary, rescueTurnOf(turn))

	assert.Equal(t, primary.Model, basis.Model)
	assert.Equal(t, primary.Provider, basis.Provider)
	assert.Equal(t, primary.Reason, basis.Reason)
	assert.Nil(t, primary.Metadata, "the selected primary must retain its own dispatch identity")
	assert.NotSame(t, fresh, basis.Metadata)
	assert.Equal(t, []string{"claude-opus-5-5"}, basis.Metadata.RescueModels, "the held pin must retain eligible rescue models")
	assert.Equal(t, []string{"claude-opus-5-5"}, fresh.RescueModels, "fresh policy metadata must remain unchanged")
	assert.Nil(t, rescueBasisForTurn(primary, rescueTurnOf(routingpolicy.TurnRoute{Fresh: turn.Fresh})).Metadata)
	turn.HardPinned = true
	assert.Nil(t, rescueBasisForTurn(primary, rescueTurnOf(turn)).Metadata)
}

func TestRescueBasisForHeldPinPreservesTierAndPolicyOrder(t *testing.T) {
	primary := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-5", Reason: "held_pin"}
	freshMetadata := &router.RoutingMetadata{
		RosterFailover: true,
		RescueModels:   []string{"claude-haiku-4-5", "claude-opus-5-5", "gpt-6-astra", "claude-sonnet-5"},
		CandidateModels: []string{
			"claude-haiku-4-5", "claude-opus-5-5", "gpt-6-astra", "claude-sonnet-5",
		},
		PairedModel: "claude-haiku-4-5",
	}
	turn := routingpolicy.TurnRoute{
		StickyHit: true,
		Fresh:     router.Decision{Model: "claude-sonnet-5", Metadata: freshMetadata},
	}

	basis := rescueBasisForTurn(primary, rescueTurnOf(turn))
	service := siblingService(providers.ProviderAnthropic, providers.ProviderOpenAI)
	decisions := service.siblingFailoverDecisions(context.Background(), basis, 1_000, 0, 0)

	require.Equal(t, []string{"claude-opus-5-5", "gpt-6-astra"}, siblingModels(decisions))
	for _, decision := range decisions {
		assert.GreaterOrEqual(t, catalog.TierFor(decision.Model), catalog.TierFor(primary.Model))
	}
	assert.Equal(t, "claude-haiku-4-5", freshMetadata.PairedModel, "fresh metadata remains unchanged")
	assert.Equal(t, []string{"claude-haiku-4-5", "claude-opus-5-5", "gpt-6-astra", "claude-sonnet-5"}, freshMetadata.RescueModels)
}

func TestSiblingFailoverDecision(t *testing.T) {
	ctx := context.Background()

	t.Run("prefers a candidate off the failed provider", func(t *testing.T) {
		s := siblingService(providers.ProviderAnthropic, providers.ProviderFireworks)
		got, ok := firstSibling(s, ctx, overloadedDecision(&router.RoutingMetadata{
			CandidateModels: []string{"claude-opus-5", "claude-sonnet-5", "deepseek/deepseek-v4-pro"},
			CandidateProviders: map[string]string{
				"claude-sonnet-5":          providers.ProviderAnthropic,
				"deepseek/deepseek-v4-pro": providers.ProviderFireworks,
			},
		}), 1_000, 0)
		require.True(t, ok)
		assert.Equal(t, "deepseek/deepseek-v4-pro", got.Model)
		assert.Equal(t, providers.ProviderFireworks, got.Provider)
		assert.Equal(t, ReasonSiblingFailover, got.Reason)
	})

	t.Run("walks the ranked group fallback before the rest of the scored pool", func(t *testing.T) {
		s := siblingService(providers.ProviderAnthropic, providers.ProviderOpenAI)
		failed := router.Decision{
			Provider: providers.ProviderOpenAI,
			Model:    "gpt-6-astra",
			Metadata: &router.RoutingMetadata{
				// Catalog order puts haiku first; the roster's fallback is opus.
				CandidateModels: []string{"claude-haiku-4-5", "claude-opus-5", "gpt-6-astra", "gpt-5"},
				RescueModels:    []string{"gpt-6-astra", "claude-opus-5", "gpt-5"},
				CandidateProviders: map[string]string{
					"claude-haiku-4-5": providers.ProviderAnthropic,
					"claude-opus-5":    providers.ProviderAnthropic,
					"gpt-5":            providers.ProviderOpenAI,
				},
			},
		}
		got := s.siblingFailoverDecisions(ctx, failed, 1_000, 0, 0)
		assert.Equal(t, []string{"claude-opus-5", "claude-haiku-4-5", "gpt-5"}, siblingModels(got),
			"ranked fallback first, then the pool, with same-provider candidates last")
		for _, d := range got {
			assert.Equal(t, ReasonSiblingFailover, d.Reason)
		}
	})

	t.Run("returns every eligible candidate so a failed rescuer hands off to the next", func(t *testing.T) {
		s := siblingService(providers.ProviderAnthropic, providers.ProviderFireworks)
		got := s.siblingFailoverDecisions(ctx, overloadedDecision(&router.RoutingMetadata{
			CandidateModels: []string{"claude-opus-5", "claude-sonnet-5", "deepseek/deepseek-v4-pro"},
			CandidateProviders: map[string]string{
				"claude-sonnet-5":          providers.ProviderAnthropic,
				"deepseek/deepseek-v4-pro": providers.ProviderFireworks,
			},
			PairedModel: "claude-sonnet-5",
		}), 1_000, 0, 0)
		assert.Equal(t, []string{"deepseek/deepseek-v4-pro", "claude-sonnet-5"}, siblingModels(got),
			"the failed model is dropped and the paired-model duplicate collapses")
	})

	t.Run("falls back to a same-provider candidate when nothing else is keyed", func(t *testing.T) {
		s := siblingService(providers.ProviderAnthropic)
		got, ok := firstSibling(s, ctx, overloadedDecision(&router.RoutingMetadata{
			CandidateModels: []string{"claude-sonnet-5", "deepseek/deepseek-v4-pro"},
			CandidateProviders: map[string]string{
				"claude-sonnet-5":          providers.ProviderAnthropic,
				"deepseek/deepseek-v4-pro": providers.ProviderFireworks,
			},
		}), 1_000, 0)
		require.True(t, ok)
		assert.Equal(t, "claude-sonnet-5", got.Model)
		assert.Equal(t, providers.ProviderAnthropic, got.Provider)
	})

	t.Run("uses the pin's runner-up when the pin carries no candidate vector", func(t *testing.T) {
		s := siblingService(providers.ProviderAnthropic)
		got, ok := firstSibling(s, ctx, overloadedDecision(&router.RoutingMetadata{
			PairedModel: "claude-sonnet-5",
		}), 1_000, 0)
		require.True(t, ok)
		assert.Equal(t, "claude-sonnet-5", got.Model)
	})

	t.Run("drops the arm selection so binding resolution re-resolves", func(t *testing.T) {
		s := siblingService(providers.ProviderAnthropic)
		md := &router.RoutingMetadata{
			CandidateModels:     []string{"claude-sonnet-5"},
			SelectedArmID:       "arm-opus",
			SelectedRosterArmID: "arm-opus:high",
			SelectedUpstreamID:  "claude-opus-5-20260101",
			BindingIndex:        2,
		}
		got, ok := firstSibling(s, ctx, overloadedDecision(md), 1_000, 0)
		require.True(t, ok)
		assert.Empty(t, got.Metadata.SelectedArmID)
		assert.Empty(t, got.Metadata.SelectedRosterArmID)
		assert.Empty(t, got.Metadata.SelectedUpstreamID)
		assert.Zero(t, got.Metadata.BindingIndex)
		assert.Equal(t, "arm-opus", md.SelectedArmID, "the source decision's metadata is not mutated")
	})

	t.Run("skips candidates whose context window can't hold the turn", func(t *testing.T) {
		s := siblingService(providers.ProviderAnthropic)
		_, ok := firstSibling(s, ctx, overloadedDecision(&router.RoutingMetadata{
			CandidateModels: []string{"claude-sonnet-5"},
		}), 1_100_000, 0)
		assert.False(t, ok, "claude-sonnet-5's extended window still can't serve a 1.1M-token turn")
	})

	t.Run("counts the output reserve against the candidate window", func(t *testing.T) {
		s := siblingService(providers.ProviderAnthropic)
		md := &router.RoutingMetadata{CandidateModels: []string{"claude-sonnet-5"}}
		_, ok := firstSibling(s, ctx, overloadedDecision(md), 990_000, 32_000)
		assert.False(t, ok, "990K of history plus a 32K reserve overflows the window")

		_, ok = firstSibling(s, ctx, overloadedDecision(md), 990_000, 4_000)
		assert.True(t, ok)
	})

	t.Run("skips the failed model and installation-excluded candidates", func(t *testing.T) {
		s := siblingService(providers.ProviderAnthropic)
		excluded := context.WithValue(ctx, requestcontext.InstallationExcludedModelsContextKey{}, []string{"claude-sonnet-5"})
		_, ok := firstSibling(s, excluded, overloadedDecision(&router.RoutingMetadata{
			CandidateModels: []string{"claude-opus-5", "claude-sonnet-5"},
		}), 1_000, 0)
		assert.False(t, ok)
	})

	t.Run("skips a model this session demoted after a committed stream failure", func(t *testing.T) {
		s := siblingService(providers.ProviderAnthropic, providers.ProviderFireworks)
		md := &router.RoutingMetadata{
			CandidateModels: []string{"claude-opus-5", "claude-sonnet-5", "deepseek/deepseek-v4-pro"},
			CandidateProviders: map[string]string{
				"claude-sonnet-5":          providers.ProviderAnthropic,
				"deepseek/deepseek-v4-pro": providers.ProviderFireworks,
			},
		}
		demoted := context.WithValue(ctx, SessionDemotedModelsContextKey{}, []string{"deepseek/deepseek-v4-pro"})
		got, ok := firstSibling(s, demoted, overloadedDecision(md), 1_000, 0)
		require.True(t, ok)
		assert.Equal(t, "claude-sonnet-5", got.Model, "the demoted arm is skipped even though it ranks first")
	})

	t.Run("gateway BYOK rescues via a sibling behind a held gateway key", func(t *testing.T) {
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}
		gwCtx := context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
			{
				Provider:     providers.ProviderOpenAIGateway,
				Plaintext:    []byte("pat"),
				ModelAliases: map[string]string{"grok-4.6": "grok-4.6"},
			},
			{
				Provider:     providers.ProviderAnthropicGateway,
				Plaintext:    []byte("pat"),
				ModelAliases: map[string]string{"claude-opus-5": "claude-opus-5"},
			},
		})
		failed := router.Decision{
			Provider: providers.ProviderOpenAIGateway,
			Model:    "grok-4.6",
			Metadata: &router.RoutingMetadata{
				CandidateModels: []string{"grok-4.6", "claude-opus-5"},
			},
		}
		got, ok := firstSibling(s, gwCtx, failed, 1_000, 0)
		require.True(t, ok)
		assert.Equal(t, "claude-opus-5", got.Model)
		assert.Equal(t, providers.ProviderAnthropicGateway, got.Provider)
		assert.Equal(t, ReasonSiblingFailover, got.Reason)
		assert.True(t, s.gatewaySiblingAllowed(gwCtx, got))
	})

	t.Run("gateway BYOK walks the ranked fallback before other gateway aliases", func(t *testing.T) {
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}
		gwCtx := context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
			{
				Provider:     providers.ProviderOpenAIGateway,
				Plaintext:    []byte("pat"),
				ModelAliases: map[string]string{"gpt-6-astra": "gpt-6-astra", "gpt-5": "gpt-5"},
			},
			{
				Provider:     providers.ProviderAnthropicGateway,
				Plaintext:    []byte("pat"),
				ModelAliases: map[string]string{"claude-haiku-4-5": "claude-haiku-4-5", "claude-opus-5": "claude-opus-5"},
			},
		})
		failed := router.Decision{
			Provider: providers.ProviderOpenAIGateway,
			Model:    "gpt-6-astra",
			Metadata: &router.RoutingMetadata{
				CandidateModels: []string{"claude-haiku-4-5", "claude-opus-5", "gpt-6-astra", "gpt-5"},
				RescueModels:    []string{"gpt-6-astra", "claude-opus-5", "gpt-5"},
			},
		}
		got := s.siblingFailoverDecisions(gwCtx, failed, 1_000, 0, 0)
		assert.Equal(t, []string{"claude-opus-5", "claude-haiku-4-5", "gpt-5"}, siblingModels(got))
		assert.Equal(t, providers.ProviderAnthropicGateway, got[0].Provider)
	})

	t.Run("gateway BYOK never rescues onto a provider without a held gateway key", func(t *testing.T) {
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), credentials: credentials.Brokerage{KeyedProviders: map[string]struct{}{providers.ProviderAnthropic: {}}}}
		gwCtx := context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
			{
				Provider:     providers.ProviderOpenAIGateway,
				Plaintext:    []byte("pat"),
				ModelAliases: map[string]string{"grok-4.6": "grok-4.6"},
			},
		})
		failed := router.Decision{
			Provider: providers.ProviderOpenAIGateway,
			Model:    "grok-4.6",
			Metadata: &router.RoutingMetadata{
				// opus is deployment-keyed on the vendor binding, but the tenant
				// mandated its gateway: no alias, no rescue.
				CandidateModels: []string{"claude-opus-5"},
			},
		}
		_, ok := firstSibling(s, gwCtx, failed, 1_000, 0)
		assert.False(t, ok)
		assert.False(t, s.gatewaySiblingAllowed(gwCtx, router.Decision{Provider: providers.ProviderAnthropic}))
	})

	t.Run("gateway BYOK rescues on the same gateway when it aliases a sibling", func(t *testing.T) {
		s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}
		gwCtx := context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
			{
				Provider:     providers.ProviderOpenAIGateway,
				Plaintext:    []byte("pat"),
				ModelAliases: map[string]string{"grok-4.6": "grok-4.6", "gpt-5": "gpt-5"},
			},
		})
		failed := router.Decision{
			Provider: providers.ProviderOpenAIGateway,
			Model:    "grok-4.6",
			Metadata: &router.RoutingMetadata{
				CandidateModels: []string{"gpt-5"},
			},
		}
		got, ok := firstSibling(s, gwCtx, failed, 1_000, 0)
		require.True(t, ok)
		assert.Equal(t, "gpt-5", got.Model)
		assert.Equal(t, providers.ProviderOpenAIGateway, got.Provider)
	})

	t.Run("no metadata and legacy unkeyed deploys have no candidate", func(t *testing.T) {
		s := siblingService(providers.ProviderAnthropic)
		_, ok := firstSibling(s, ctx, overloadedDecision(nil), 1_000, 0)
		assert.False(t, ok)

		legacy := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}
		_, ok = firstSibling(legacy, ctx, overloadedDecision(&router.RoutingMetadata{
			CandidateModels: []string{"claude-sonnet-5"},
		}), 1_000, 0)
		assert.False(t, ok, "an unset keyed-provider set can't prove a candidate is dispatchable")
	})
}

func TestSiblingFailover_RosterOrderBeatsProviderPreferenceAndExcludesUnlistedModels(t *testing.T) {
	s := siblingService(providers.ProviderAnthropic, providers.ProviderFireworks)
	failed := overloadedDecision(&router.RoutingMetadata{
		PolicyGroup:    "low",
		RosterFailover: true,
		RescueModels:   []string{"claude-opus-5", "claude-sonnet-5", "deepseek/deepseek-v4-pro"},
		CandidateModels: []string{
			"claude-opus-5", "deepseek/deepseek-v4-pro", "claude-sonnet-5", "claude-haiku-4-5",
		},
		CandidateProviders: map[string]string{
			"claude-sonnet-5":          providers.ProviderAnthropic,
			"deepseek/deepseek-v4-pro": providers.ProviderFireworks,
			"claude-haiku-4-5":         providers.ProviderAnthropic,
		},
	})

	got := s.siblingFailoverDecisions(context.Background(), failed, 1_000, 0, 0)
	assert.Equal(t, []string{"claude-sonnet-5", "deepseek/deepseek-v4-pro"}, siblingModels(got))
}

// A gateway session that has struck out both of its arms (prod 2026-10:
// Cortex header timeouts demoted gpt-6-luna and claude-opus-5-5 in turn)
// still rescues onto the other arm instead of surfacing the 502: with no
// eligible or cooling candidate left, the session-lifetime demotion is
// lifted for the walk, and the arm that just failed is never re-served.
func TestGatewayRescueDecisions_AllArmsStruckOutReadmitsDemotedSibling(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}
	ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderOpenAIGateway, Plaintext: []byte("pat"), ModelAliases: map[string]string{catalog.ModelGPT6Luna: catalog.ModelGPT6Luna}},
		{Provider: providers.ProviderAnthropicGateway, Plaintext: []byte("pat"), ModelAliases: map[string]string{"claude-opus-5-5": "claude-opus-5-5"}},
	})
	struck := []string{catalog.ModelGPT6Luna, "claude-opus-5-5"}
	ctx = context.WithValue(ctx, SessionDemotedModelsContextKey{}, struck)
	ctx = context.WithValue(ctx, SessionStrikeReadmitModelsContextKey{}, struck)
	failed := router.Decision{
		Provider: providers.ProviderOpenAIGateway,
		Model:    catalog.ModelGPT6Luna,
		Metadata: &router.RoutingMetadata{
			RosterFailover:    true,
			RescueModels:      []string{catalog.ModelGPT6Luna},
			SidecarRescuePool: []string{"claude-opus-5-5"},
		},
	}

	got := s.siblingFailoverDecisions(ctx, failed, 1_000, 0, 0)

	assert.Equal(t, []string{"claude-opus-5-5"}, siblingModels(got))
	assert.Equal(t, providers.ProviderAnthropicGateway, got[0].Provider)
}

// Without the readmission list the struck-out pool stays empty, as before.
func TestRescueDecisions_StruckOutPoolWithoutReadmitListStaysEmpty(t *testing.T) {
	s := siblingService(providers.ProviderAnthropic)
	md := &router.RoutingMetadata{
		CandidateModels:    []string{"claude-opus-5", "claude-sonnet-5"},
		CandidateProviders: map[string]string{"claude-sonnet-5": providers.ProviderAnthropic},
	}
	ctx := context.WithValue(context.Background(), SessionDemotedModelsContextKey{}, []string{"claude-sonnet-5"})

	assert.Empty(t, s.siblingFailoverDecisions(ctx, overloadedDecision(md), 1_000, 0, 0))
}

// Struck-out arms are a last resort behind everything else: an eligible
// candidate keeps them out of the walk entirely, and so does a cooling arm.
func TestRescueDecisions_StruckOutArmsOnlyWhenNothingElseIsLeft(t *testing.T) {
	s := siblingService(providers.ProviderAnthropic)
	md := &router.RoutingMetadata{
		CandidateModels: []string{"claude-opus-5", "claude-sonnet-5", "claude-haiku-4-5"},
		CandidateProviders: map[string]string{
			"claude-sonnet-5":  providers.ProviderAnthropic,
			"claude-haiku-4-5": providers.ProviderAnthropic,
		},
	}
	ctx := context.WithValue(context.Background(), SessionDemotedModelsContextKey{}, []string{"claude-sonnet-5"})
	ctx = context.WithValue(ctx, SessionStrikeReadmitModelsContextKey{}, []string{"claude-sonnet-5"})

	assert.Equal(t, []string{"claude-haiku-4-5"}, siblingModels(s.siblingFailoverDecisions(ctx, overloadedDecision(md), 1_000, 0, 0)))

	ctx = context.WithValue(context.Background(), SessionDemotedModelsContextKey{}, []string{"claude-sonnet-5", "claude-haiku-4-5"})
	ctx = context.WithValue(ctx, SessionStrikeReadmitModelsContextKey{}, []string{"claude-sonnet-5"})
	ctx = context.WithValue(ctx, SessionCooldownModelsContextKey{}, map[string]time.Time{"claude-haiku-4-5": time.Now().Add(time.Minute)})

	assert.Equal(t, []string{"claude-haiku-4-5"}, siblingModels(s.siblingFailoverDecisions(ctx, overloadedDecision(md), 1_000, 0, 0)))
}

// Lifting a session strike never lifts the deployment-wide exclusion or a
// hard (org) exclusion on the same model.
func TestRescueDecisions_StruckOutReadmissionKeepsGlobalExclusion(t *testing.T) {
	s := siblingService(providers.ProviderAnthropic).
		WithGlobalAutomaticExclusions(&stubGlobalExclusionStore{byModel: map[string]string{"claude-sonnet-5": "disabled"}})
	md := &router.RoutingMetadata{
		CandidateModels: []string{"claude-opus-5", "claude-sonnet-5", "claude-haiku-4-5"},
		CandidateProviders: map[string]string{
			"claude-sonnet-5":  providers.ProviderAnthropic,
			"claude-haiku-4-5": providers.ProviderAnthropic,
		},
	}
	struck := []string{"claude-sonnet-5", "claude-haiku-4-5"}
	ctx := context.WithValue(context.Background(), SessionDemotedModelsContextKey{}, struck)
	ctx = context.WithValue(ctx, SessionStrikeReadmitModelsContextKey{}, struck)

	assert.Equal(t, []string{"claude-haiku-4-5"}, siblingModels(s.siblingFailoverDecisions(ctx, overloadedDecision(md), 1_000, 0, 0)))
}

// Dispatching a readmitted struck-out arm is recorded as rescue-pool
// exhaustion on the completion line.
func TestNoteRescueReadmission_RecordsStruckOutArm(t *testing.T) {
	s := siblingService(providers.ProviderAnthropic)
	ctx := context.WithValue(context.Background(), SessionStrikeReadmitModelsContextKey{}, []string{"claude-sonnet-5"})
	ctx, turn := dispatch.WithThrottleLedger(ctx)
	failed := overloadedDecision(&router.RoutingMetadata{})

	s.noteRescueReadmission(ctx, failed, router.Decision{Model: "claude-haiku-4-5"})
	assert.NotContains(t, turn.CompletionLogFields(), true)

	s.noteRescueReadmission(ctx, failed, router.Decision{Model: "claude-sonnet-5"})
	fields := turn.CompletionLogFields()
	assert.Contains(t, fields, "rescue_pool_exhausted")
	assert.Contains(t, fields, true)
	assert.Contains(t, fields, []string{"claude-sonnet-5"})
}

func TestImageSafeModels_DropsTextOnlyArmsOnImageTurns(t *testing.T) {
	models := []string{"claude-opus-5", "z-ai/glm-5.1"}
	assert.Equal(t, models, imageSafeModels(models, 0))
	assert.Equal(t, []string{"claude-opus-5"}, imageSafeModels(models, 1))
}

// Strike readmission belongs to sibling failover only: the cyber-refusal
// retry walks its own runner-up then configured fallback, and a struck arm
// must not jump ahead of that fallback.
func TestRescueDecision_CyberRefusalRetryNeverReadmitsStruckArm(t *testing.T) {
	s := siblingService(providers.ProviderAnthropic)
	failed := overloadedDecision(&router.RoutingMetadata{})
	ctx := context.WithValue(context.Background(), SessionDemotedModelsContextKey{}, []string{"claude-sonnet-5"})
	ctx = context.WithValue(ctx, SessionStrikeReadmitModelsContextKey{}, []string{"claude-sonnet-5"})

	_, found := s.rescueDecision(ctx, failed, []string{"claude-sonnet-5"}, ReasonCyberRefusalRetry, 1_000, 0, 0)
	assert.False(t, found)

	got := s.rescueDecisions(ctx, failed, []string{"claude-sonnet-5"}, ReasonSiblingFailover, 1_000, 0, 0)
	assert.Equal(t, []string{"claude-sonnet-5"}, siblingModels(got))
}

// A struck model outside this turn's scored pool is never readmitted: the last
// resort stays within the quality band the turn was scored for.
func TestRescueDecisions_StruckOutReadmissionStaysInScoredPool(t *testing.T) {
	s := siblingService(providers.ProviderAnthropic)
	md := &router.RoutingMetadata{
		CandidateModels:    []string{"claude-opus-5"},
		CandidateProviders: map[string]string{"claude-haiku-4-5": providers.ProviderAnthropic},
	}
	struck := []string{"claude-haiku-4-5"}
	ctx := context.WithValue(context.Background(), SessionDemotedModelsContextKey{}, struck)
	ctx = context.WithValue(ctx, SessionStrikeReadmitModelsContextKey{}, struck)

	assert.Empty(t, s.siblingFailoverDecisions(ctx, overloadedDecision(md), 1_000, 0, 0))

	md.SidecarRescuePool = struck
	assert.Equal(t, struck, siblingModels(s.siblingFailoverDecisions(ctx, overloadedDecision(md), 1_000, 0, 0)))
}

func TestHarnessSafeModels_DropsWeakAgenticArmsOnToolTurns(t *testing.T) {
	models := []string{"claude-opus-5", "gemini-3.5-flash-lite"}
	assert.Equal(t, models, harnessSafeModels(models, false))
	assert.Equal(t, []string{"claude-opus-5"}, harnessSafeModels(models, true))
}

func TestSiblingFailoverEnforcesModelInputLimit(t *testing.T) {
	const limited = "gpt-6.2-sol"
	const alternative = "claude-opus-4-8"
	s := siblingService(providers.ProviderOpenAI, providers.ProviderAnthropic)
	failed := overloadedDecision(&router.RoutingMetadata{
		CandidateModels: []string{limited, alternative},
		CandidateProviders: map[string]string{
			limited:     providers.ProviderOpenAI,
			alternative: providers.ProviderAnthropic,
		},
	})
	assert.Equal(t, []string{limited, alternative}, siblingModels(s.siblingFailoverDecisions(t.Context(), failed, 922_000, 0, 8_000)))
	assert.Equal(t, []string{alternative}, siblingModels(s.siblingFailoverDecisions(t.Context(), failed, 922_001, 0, 8_000)))
	assert.Equal(t, []string{limited, alternative}, siblingModels(s.siblingFailoverDecisions(t.Context(), failed, 922_001, 1, 8_000)))
}
