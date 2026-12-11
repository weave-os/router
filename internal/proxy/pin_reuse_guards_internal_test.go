package proxy

import (
	"context"
	"testing"
	"time"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/subscriptions/entitlement"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fixedDecisionRouter struct {
	available   map[string]struct{}
	decision    router.Decision
	lastRequest router.Request
}

func (f *fixedDecisionRouter) Route(_ context.Context, req router.Request) (router.Decision, error) {
	f.lastRequest = req
	return f.decision, nil
}

func (f *fixedDecisionRouter) Strategy() router.Strategy { return router.StrategyHMMEmbedding }
func (f *fixedDecisionRouter) AvailableModels() map[string]struct{} {
	return f.available
}

func TestTurnLoop_StickyPinDroppedWhenOutsideInstallationAllowlist(t *testing.T) {
	const pinnedModel = testOpus
	const allowedModel = "claude-haiku-4-5"

	toolResultEnv, err := translate.ParseAnthropic([]byte(`{
		"model":"claude-sonnet-4-5",
		"max_tokens":4096,
		"tools":[{"name":"Bash","description":"run","input_schema":{"type":"object","properties":{"command":{"type":"string"}}}}],
		"messages":[
			{"role":"user","content":"run a check"},
			{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"ls"}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}
		]
	}`))
	require.NoError(t, err)

	cases := []struct {
		name           string
		env            *translate.RequestEnvelope
		wantType       turntype.TurnType
		pinModel       string
		excluded       map[string]struct{}
		plannerEnabled bool
	}{
		{name: "main_loop_planner_disabled_reuse", env: forceCommandEnv(t), wantType: turntype.MainLoop, pinModel: pinnedModel, plannerEnabled: false},
		{name: "tool_result_sticky_turn", env: toolResultEnv, wantType: turntype.ToolResult, pinModel: pinnedModel, plannerEnabled: true},
		{name: "off_roster_pin_absent_from_excluded_models", env: toolResultEnv, wantType: turntype.ToolResult, pinModel: "legacy-off-roster-model", excluded: map[string]struct{}{}, plannerEnabled: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &overwritingPinStore{pin: sessionpin.Pin{
				Provider:    providers.ProviderAnthropic,
				Model:       tc.pinModel,
				Reason:      "cluster:v0.2",
				PinnedUntil: time.Now().Add(time.Hour),
			}, found: true}
			fr := &tierProbeRouter{available: map[string]struct{}{pinnedModel: {}, allowedModel: {}}}
			svc := withHMMPorts(NewService(fr, dispatch.NewClients(nil), nil, store, false,
				providers.ProviderAnthropic, allowedModel, nil)).
				WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic)).
				EditContinuityConfig(func(c *continuity.Config) {
					c.ScoreToolResultTurns = false
					c.PlannerEnabled = tc.plannerEnabled
				})

			ctx := context.WithValue(context.Background(), requestcontext.InstallationAllowedModelsContextKey{}, []string{allowedModel})
			feats := tc.env.RoutingFeatures()
			excluded := tc.excluded
			if excluded == nil {
				excluded = svc.excludedModelsForRequest(ctx)
			}
			res, err := svc.runTurnLoop(ctx, tc.env, feats, testTurnRequest(ctx, "key-1", uuid.New()), "", nil,
				router.Request{
					RequestedModel: feats.Model,
					Candidates: router.Candidates{
						ExcludedModels: excluded,
						AllowedModels:  allowedModelsForRequest(ctx),
					},
				})

			require.NoError(t, err)
			require.Equal(t, tc.wantType, res.TurnType)
			assert.False(t, res.StickyHit, "disallowed automatic session pin must not be reused")
			assert.Equal(t, allowedModel, res.Decision.Model)
			assert.Equal(t, providers.ProviderAnthropic, res.Decision.Provider)
			assert.NotEqual(t, tc.pinModel, res.Decision.Model)
		})
	}
}

func TestTurnLoop_StickyPinDroppedWhenExcludedByInstallation(t *testing.T) {
	const fallbackModel = "claude-haiku-4-5"

	cases := []struct {
		name        string
		pinnedModel string
		excludedID  string
	}{
		{name: "canonical_model_id", pinnedModel: testOpus, excludedID: testOpus},
		{name: "date_qualified_pin_against_canonical_exclusion", pinnedModel: "claude-sonnet-4-5-20250929", excludedID: "claude-sonnet-4-5"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &overwritingPinStore{pin: sessionpin.Pin{
				Provider:    providers.ProviderAnthropic,
				Model:       tc.pinnedModel,
				Reason:      "cluster:v0.2",
				PinnedUntil: time.Now().Add(time.Hour),
			}, found: true}
			fr := &tierProbeRouter{available: map[string]struct{}{tc.excludedID: {}, fallbackModel: {}}}
			svc := withHMMPorts(NewService(fr, dispatch.NewClients(nil), nil, store, false,
				providers.ProviderAnthropic, fallbackModel, nil)).
				WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic)).
				EditContinuityConfig(func(c *continuity.Config) {
					c.PlannerEnabled = false
				})

			ctx := context.WithValue(context.Background(), requestcontext.InstallationExcludedModelsContextKey{}, []string{tc.excludedID})
			env := forceCommandEnv(t)
			feats := env.RoutingFeatures()
			res, err := svc.runTurnLoop(ctx, env, feats, testTurnRequest(ctx, "key-1", uuid.New()), "", nil,
				router.Request{RequestedModel: feats.Model, Candidates: router.Candidates{ExcludedModels: svc.excludedModelsForRequest(ctx)}})

			require.NoError(t, err)
			require.Equal(t, turntype.MainLoop, res.TurnType)
			assert.False(t, res.StickyHit)
			assert.Equal(t, fallbackModel, res.Decision.Model)
			assert.Equal(t, providers.ProviderAnthropic, res.Decision.Provider)
		})
	}
}

func TestTurnLoop_StickyPinDroppedWhenProductIneligible(t *testing.T) {
	const eligibleOpenModel = catalog.ModelMiMoV26Flash

	cases := []struct {
		name        string
		pinnedModel string
	}{
		{name: "canonical_closed_source_pin", pinnedModel: testOpus},
		{name: "date_qualified_closed_source_pin", pinnedModel: "claude-sonnet-4-5-20250929"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &overwritingPinStore{pin: sessionpin.Pin{
				Provider:    providers.ProviderAnthropic,
				Model:       tc.pinnedModel,
				Reason:      "cluster:v0.2",
				PinnedUntil: time.Now().Add(time.Hour),
			}, found: true}
			fr := &fixedDecisionRouter{
				available: map[string]struct{}{testOpus: {}, eligibleOpenModel: {}},
				decision:  router.Decision{Provider: providers.ProviderOpenRouter, Model: eligibleOpenModel, Reason: "synthetic"},
			}
			svc := withHMMPorts(NewService(fr, dispatch.NewClients(nil), nil, store, false,
				providers.ProviderOpenRouter, eligibleOpenModel, nil)).
				WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic, providers.ProviderOpenRouter)).
				EditContinuityConfig(func(c *continuity.Config) {
					c.PlannerEnabled = false
				})

			ctx := entitlement.WithProductScope(context.Background(), entitlement.PlanMax)
			excluded := svc.excludedModelsForRequest(ctx)
			require.NotContains(t, excluded, eligibleOpenModel)

			env := forceCommandEnv(t)
			feats := env.RoutingFeatures()
			res, err := svc.runTurnLoop(ctx, env, feats, testTurnRequest(ctx, "key-1", uuid.New()), "", nil,
				router.Request{
					RequestedModel:     feats.Model,
					ProductEligibility: entitlement.ModelBoundaryFromContext(ctx),
					Candidates:         router.Candidates{ExcludedModels: excluded},
				})

			require.NoError(t, err)
			require.Equal(t, turntype.MainLoop, res.TurnType)
			assert.False(t, res.StickyHit)
			assert.Equal(t, eligibleOpenModel, res.Decision.Model)
			assert.Equal(t, providers.ProviderOpenRouter, res.Decision.Provider)
		})
	}
}

func newPinScreenService(available ...string) *Service {
	return &Service{
		engine:          dispatch.NewEngine(nil),
		strategyServing: hmmPorts(),
		routing:         routingpolicy.New(nil).WithAvailableModels(candidates.ModelSet(available)),
	}
}

func TestScreenPinContextWindow_ReadmissionGuards(t *testing.T) {
	env := forceCommandEnv(t)
	feats := env.RoutingFeatures()

	t.Run("context_window_only_fitting_pin_is_readmitted_and_preserved", func(t *testing.T) {
		svc := newPinScreenService(testOpus, "claude-haiku-4-5")
		ctx := context.Background()
		origSafety := candidates.ModelSet([]string{testOpus})
		req := router.Request{
			Candidates: router.Candidates{
				ExcludedModels:              candidates.ModelSet([]string{testOpus}),
				SafetyExcludedModels:        origSafety,
				ContextWindowExcludedModels: candidates.ModelSet([]string{testOpus}),
			},
		}
		tp := turnPin{found: true, pin: sessionpin.Pin{Model: testOpus, Provider: providers.ProviderAnthropic}}
		var res routingpolicy.TurnRoute

		screenPinForRequest(ctx, req, &tp)
		screenPinContextWindow(ctx, svc, env, feats, &res, &req, &tp)
		assert.NotContains(t, req.Candidates.ExcludedModels, testOpus)
		assert.NotContains(t, req.Candidates.SafetyExcludedModels, testOpus)
		assert.Contains(t, req.Candidates.ContextWindowExcludedModels, testOpus)
		assert.Contains(t, origSafety, testOpus, "readmission must not mutate original safety map")
		assert.True(t, tp.found)
		assert.Equal(t, testOpus, tp.pin.Model)
	})

	t.Run("disabled_provider_pin_is_dropped_before_context_window_readmission", func(t *testing.T) {
		svc := newPinScreenService(testOpus, "claude-haiku-4-5")
		ctx := context.Background()
		req := router.Request{
			EnabledProviders: map[string]struct{}{providers.ProviderOpenRouter: {}},
			Candidates: router.Candidates{
				ExcludedModels:              candidates.ModelSet([]string{testOpus}),
				SafetyExcludedModels:        candidates.ModelSet([]string{testOpus}),
				ContextWindowExcludedModels: candidates.ModelSet([]string{testOpus}),
			},
		}
		tp := turnPin{found: true, pin: sessionpin.Pin{Model: testOpus, Provider: providers.ProviderAnthropic}}
		var res routingpolicy.TurnRoute

		screenPinForRequest(ctx, req, &tp)
		screenPinContextWindow(ctx, svc, env, feats, &res, &req, &tp)
		assert.False(t, tp.found)
		assert.Empty(t, tp.pin.Model)
		assert.Contains(t, req.Candidates.ExcludedModels, testOpus, "dropped pin must not readmit model for other bindings")
		assert.Contains(t, req.Candidates.ContextWindowExcludedModels, testOpus)
	})

	t.Run("context_window_only_overflowing_pin_is_dropped", func(t *testing.T) {
		svc := newPinScreenService(testOpus, "claude-haiku-4-5")
		ctx := context.Background()
		req := router.Request{
			Candidates: router.Candidates{
				ExcludedModels:              candidates.ModelSet([]string{testOpus}),
				ContextWindowExcludedModels: candidates.ModelSet([]string{testOpus}),
			},
		}
		tp := turnPin{found: true, pin: sessionpin.Pin{Model: testOpus, Provider: providers.ProviderAnthropic}}
		var res routingpolicy.TurnRoute
		overFeats := feats
		overFeats.MaxTokens = 2_000_000

		screenPinForRequest(ctx, req, &tp)
		screenPinContextWindow(ctx, svc, env, overFeats, &res, &req, &tp)
		assert.False(t, tp.found)
		assert.Empty(t, tp.pin.Model)
		assert.Contains(t, req.Candidates.ExcludedModels, testOpus)
	})

	t.Run("non_context_window_admitted_pin_is_untouched_by_context_window_screen", func(t *testing.T) {
		svc := newPinScreenService(testOpus, "claude-haiku-4-5")
		ctx := context.Background()
		req := router.Request{}
		tp := turnPin{found: true, pin: sessionpin.Pin{Model: testOpus, Provider: providers.ProviderAnthropic}}
		var res routingpolicy.TurnRoute
		overFeats := feats
		overFeats.MaxTokens = 2_000_000

		screenPinContextWindow(ctx, svc, env, overFeats, &res, &req, &tp)
		assert.True(t, tp.found)
		assert.Equal(t, testOpus, tp.pin.Model)
	})
}

func TestScreenPinContextWindow_DropsPolicyOrCompatibilityExcludedPin(t *testing.T) {
	env := forceCommandEnv(t)
	feats := env.RoutingFeatures()

	cases := []struct {
		name string
		ctx  context.Context
		req  router.Request
		pin  sessionpin.Pin
	}{
		{
			name: "installation_excluded",
			ctx:  context.WithValue(context.Background(), requestcontext.InstallationExcludedModelsContextKey{}, []string{testOpus}),
			req: router.Request{Candidates: router.Candidates{
				ExcludedModels:              candidates.ModelSet([]string{testOpus}),
				ContextWindowExcludedModels: candidates.ModelSet([]string{testOpus}),
			}},
			pin: sessionpin.Pin{Model: testOpus, Provider: providers.ProviderAnthropic},
		},
		{
			name: "compatibility_custom_tools",
			ctx:  context.Background(),
			req: router.Request{
				TranslationRequirements: router.TranslationRequirements{CustomTools: true},
				Candidates: router.Candidates{
					ExcludedModels:              candidates.ModelSet([]string{catalog.ModelMiMoV26Pro}),
					ContextWindowExcludedModels: candidates.ModelSet([]string{catalog.ModelMiMoV26Pro}),
				},
			},
			pin: sessionpin.Pin{Model: catalog.ModelMiMoV26Pro, Provider: providers.ProviderOpenRouter},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newPinScreenService(testOpus, "claude-haiku-4-5", catalog.ModelMiMoV26Pro)
			req := tc.req
			tp := turnPin{found: true, pin: tc.pin}
			var res routingpolicy.TurnRoute

			screenPinForRequest(tc.ctx, req, &tp)
			screenPinContextWindow(tc.ctx, svc, env, feats, &res, &req, &tp)
			assert.Contains(t, req.Candidates.ExcludedModels, tc.pin.Model)
			assert.False(t, tp.found)
			assert.Empty(t, tp.pin.Model)
		})
	}
}

func TestScreenPinForRequest_DropsExcludedAndSubsetViolatingPin(t *testing.T) {
	env := forceCommandEnv(t)
	feats := env.RoutingFeatures()

	t.Run("non_context_window_excluded_pin_is_never_readmitted_and_is_dropped", func(t *testing.T) {
		svc := newPinScreenService(testOpus, "claude-haiku-4-5")
		ctx := context.Background()
		req := router.Request{Candidates: router.Candidates{ExcludedModels: candidates.ModelSet([]string{testOpus})}}
		tp := turnPin{found: true, pin: sessionpin.Pin{Model: testOpus, Provider: providers.ProviderAnthropic}}
		var res routingpolicy.TurnRoute

		screenPinForRequest(ctx, req, &tp)
		screenPinContextWindow(ctx, svc, env, feats, &res, &req, &tp)
		assert.Contains(t, req.Candidates.ExcludedModels, testOpus)
		assert.False(t, tp.found)
		assert.Empty(t, tp.pin.Model)
	})

	t.Run("request_subset_drop_clears_pin_struct_so_reanchor_cannot_revive_it", func(t *testing.T) {
		ctx := ctxWithRequestSubset(context.Background(), "claude-haiku-4-5")
		req := router.Request{}
		tp := turnPin{found: true, pin: sessionpin.Pin{Model: testOpus, Provider: providers.ProviderAnthropic}}

		screenPinForRequest(ctx, req, &tp)
		assert.False(t, tp.found)
		assert.Empty(t, tp.pin.Model, "tp.drop() must clear pin fields so SessionTurn.reanchor cannot serve it")
	})

	t.Run("unexcluded_pin_is_preserved", func(t *testing.T) {
		ctx := context.Background()
		req := router.Request{Candidates: router.Candidates{ExcludedModels: candidates.ModelSet([]string{"claude-haiku-4-5"})}}
		tp := turnPin{found: true, pin: sessionpin.Pin{Model: testOpus, Provider: providers.ProviderAnthropic}}

		screenPinForRequest(ctx, req, &tp)
		assert.True(t, tp.found)
		assert.Equal(t, testOpus, tp.pin.Model)
	})
}

func TestTurnLoop_DisabledProviderPinDoesNotReadmitContextWindowModel(t *testing.T) {
	const fallbackModel = "claude-haiku-4-5"
	store := &overwritingPinStore{pin: sessionpin.Pin{
		Provider:    providers.ProviderAnthropic,
		Model:       testOpus,
		Reason:      "cluster:v0.2",
		PinnedUntil: time.Now().Add(time.Hour),
	}, found: true}
	fr := &fixedDecisionRouter{
		available: map[string]struct{}{testOpus: {}, fallbackModel: {}},
		decision:  router.Decision{Provider: providers.ProviderOpenRouter, Model: fallbackModel, Reason: "synthetic"},
	}
	svc := withHMMPorts(NewService(fr, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderOpenRouter, fallbackModel, nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderOpenRouter))

	env := forceCommandEnv(t)
	feats := env.RoutingFeatures()
	ctx := context.Background()
	res, err := svc.runTurnLoop(ctx, env, feats, testTurnRequest(ctx, "key-1", uuid.New()), "", nil,
		router.Request{
			RequestedModel:   feats.Model,
			EnabledProviders: map[string]struct{}{providers.ProviderOpenRouter: {}},
			Candidates: router.Candidates{
				ExcludedModels:              candidates.ModelSet([]string{testOpus}),
				ContextWindowExcludedModels: candidates.ModelSet([]string{testOpus}),
			},
		})

	require.NoError(t, err)
	assert.False(t, res.StickyHit)
	assert.Contains(t, fr.lastRequest.Candidates.ExcludedModels, testOpus,
		"a pin dropped for disabled provider must not readmit the model before scoring")
}
