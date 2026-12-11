package policy_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
)

func TestResolverEnforcesGPT5InputLimit(t *testing.T) {
	const model = "gpt-5-mini"
	resolver := policy.NewResolver(set(model), set(providers.ProviderOpenAI), catalogRosterID, policy.ManagedProviderPolicy())
	for _, tc := range []struct {
		name          string
		input, output int
		wantModel     bool
	}{
		{"both limits exactly met", 272_000, 128_000, true},
		{"input over limit with room in context", 272_001, 1_000, false},
		{"combined budget over context", 272_000, 128_001, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := router.Request{EstimatedInputTokens: tc.input, RoutingKnobs: &router.Overrides{ExpectedOutputTokens: &tc.output}}
			resolved := resolver.Resolve(req)
			if tc.wantModel {
				assert.Equal(t, []string{model}, resolved.CandidateModels())
			} else {
				assert.Empty(t, resolved.Candidates)
				assert.Contains(t, resolved.Diagnostics, policy.Diagnostic{CatalogID: model, RosterID: model, Reason: policy.ExclusionContextWindow})
			}
		})
	}
}
