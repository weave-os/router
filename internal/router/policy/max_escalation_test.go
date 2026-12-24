package policy_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/armid"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/escalation"
	"weave-os/router/internal/router/hmm/selection"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/rosterdata"
	"weave-os/router/internal/subscriptions/entitlement"
)

func TestManagedMaxEscalation(t *testing.T) {
	const flash = "deepseek/deepseek-v4.1-flash"
	const kimi = "moonshotai/kimi-k3.1"
	roster := &rosterdata.Roster{
		SchemaVersion: rosterdata.SchemaVersionV6,
		Clusters: map[string]rosterdata.Cluster{
			"high":    {Arms: []string{flash}},
			"maximum": {Arms: []string{flash + ":max"}},
		},
	}
	available := set(providers.ProviderFireworks)
	resolver := policy.NewResolver(catalog.HMMRoutingTargetSet(available), available, armid.ForModel, policy.ManagedProviderPolicy())
	ctx := flags.WithOverrides(context.Background(), flags.Overrides{Bools: map[flags.Key]bool{flags.KeyMaxEscalationKimi: true}})
	managed := func(ctx context.Context, plan entitlement.Plan) context.Context {
		return requestcontext.WithServingIdentity(ctx, requestcontext.ServingIdentity{Plan: string(plan)})
	}
	maxCtx := managed(ctx, entitlement.PlanMax)
	active := &escalation.Constraint{Escalate: true}
	for _, tc := range []struct {
		name     string
		ctx      context.Context
		baseline string
		verdict  *escalation.Constraint
		request  router.Request
		want     string
	}{
		{"only target", maxCtx, "high", active, router.Request{Candidates: router.Candidates{AllowedModels: set(kimi)}}, kimi},
		{"only target at maximum", maxCtx, "maximum", active, router.Request{Candidates: router.Candidates{AllowedModels: set(kimi)}}, kimi},
		{"only target without text", maxCtx, "high", active, router.Request{Unscorable: true, Candidates: router.Candidates{AllowedModels: set(kimi)}}, kimi},
		{"active", maxCtx, "high", active, router.Request{}, kimi},
		{"active at maximum", maxCtx, "maximum", active, router.Request{}, kimi},
		{"active without user text", maxCtx, "high", active, router.Request{Unscorable: true}, kimi},
		{"default off", managed(context.Background(), entitlement.PlanMax), "high", active, router.Request{}, flash},
		{"unmanaged", ctx, "high", active, router.Request{}, flash},
		{"other plan", managed(ctx, entitlement.PlanBoost), "high", active, router.Request{}, flash},
		{"ordinary maximum", maxCtx, "maximum", nil, router.Request{}, flash},
		{"persisted floor", maxCtx, "high", &escalation.Constraint{Floor: escalation.Maximum}, router.Request{}, flash},
		{"shadow", maxCtx, "high", active, router.Request{ShadowMode: true}, flash},
		{"floor without user text", maxCtx, "high", &escalation.Constraint{Floor: escalation.Maximum}, router.Request{Unscorable: true}, flash},
		{"gateway only serves flash", maxCtx, "high", active, router.Request{
			GatewayProviders: set(providers.ProviderOpenAIGateway),
			CustomBindings:   map[string][]string{flash: {providers.ProviderOpenAIGateway}},
		}, flash},
		{"excluded", maxCtx, "high", active, router.Request{Candidates: router.Candidates{AllowedModels: set(flash)}}, flash},
		{"safety excluded", maxCtx, "high", active, router.Request{Candidates: router.Candidates{SafetyExcludedModels: set(kimi)}}, flash},
		{"explicit maximum", maxCtx, "high", active, router.Request{ClusterArmOverrides: map[string][]string{"maximum": {flash}}}, flash},
		{"forced", maxCtx, "high", active, router.Request{ForceCluster: "maximum"}, flash},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := "maximum"
			if tc.baseline == other {
				other = "high"
			}
			classification := policy.Result{
				SchemaVersion:      policy.SchemaVersionV4,
				PredictedLabel:     tc.baseline,
				ClassOrder:         []string{tc.baseline, other},
				ClassProbabilities: map[string]float64{tc.baseline: .9, other: .1},
			}
			adapter := policy.NewSidecarRouter(policy.SidecarRouterConfig{
				Strategy: router.StrategyHMMEmbedding, Unavailable: errors.New("unavailable"),
			}, &recordingPolicy{result: classification}, resolver).WithArmSelector(selection.Selector(roster))
			req := tc.request
			req.ProductEligibility = entitlement.ModelBoundaryFor(entitlement.PlanMax)
			req.Escalation = tc.verdict
			decision, err := adapter.Route(tc.ctx, req)
			require.NoError(t, err)
			require.Equal(t, tc.want, decision.Model)
			if len(req.GatewayProviders) > 0 {
				require.Equal(t, providers.ProviderOpenAIGateway, decision.Provider)
			} else {
				require.Equal(t, providers.ProviderFireworks, decision.Provider)
			}
			require.Equal(t, "maximum", decision.Metadata.PolicyGroup)
			if tc.want == kimi {
				require.NotNil(t, decision.Metadata.Escalation)
				require.True(t, decision.Metadata.Escalation.Constrained)
				require.Equal(t, kimi, decision.Metadata.Escalation.TurnOnlyTarget)
				if req.Candidates.AllowedModels == nil {
					require.Contains(t, decision.Metadata.RescueModels, flash)
				} else {
					require.NotContains(t, decision.Metadata.RescueModels, flash)
				}
			}
		})
	}
}
