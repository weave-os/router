package candidates_test

import (
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/eligibility"

	"github.com/stretchr/testify/assert"
)

func openAIOnly() map[string]struct{} {
	return map[string]struct{}{providers.ProviderOpenAI: {}}
}

func TestPlanBoundaryServableOn(t *testing.T) {
	tests := []struct {
		name string
		req  router.Request
		want bool
	}{
		{name: "unrestricted", req: router.Request{ProductEligibility: eligibility.Unrestricted()}, want: true},
		{name: "open-source plan on openai", req: router.Request{ProductEligibility: eligibility.MaxOpenSourceOnly}, want: false},
		{name: "closed-source plan on openai", req: router.Request{ProductEligibility: eligibility.New("test_closed_source_only", eligibility.SourceClosedSource)}, want: true},
		{
			name: "custom binding puts a permitted model on openai",
			req: router.Request{
				ProductEligibility: eligibility.MaxOpenSourceOnly,
				CustomBindings:     map[string][]string{catalog.ModelMiMoV26Flash: {providers.ProviderOpenAI}},
			},
			want: true,
		},
		{
			name: "custom binding on a provider outside the narrowed set",
			req: router.Request{
				ProductEligibility: eligibility.MaxOpenSourceOnly,
				CustomBindings:     map[string][]string{catalog.ModelMiMoV26Flash: {providers.ProviderAnthropic}},
			},
			want: false,
		},
		{
			name: "gateway without an alias on the narrowed provider",
			req: router.Request{
				ProductEligibility: eligibility.MaxOpenSourceOnly,
				GatewayProviders:   map[string]struct{}{providers.ProviderOpenAI: {}},
			},
			want: false,
		},
		{
			name: "gateway alias outside the narrowed set, as the resolver serves gateways unnarrowed",
			req: router.Request{
				ProductEligibility: eligibility.MaxOpenSourceOnly,
				GatewayProviders:   map[string]struct{}{providers.ProviderOpenAI: {}, providers.ProviderAnthropic: {}},
				CustomBindings:     map[string][]string{catalog.ModelMiMoV26Flash: {providers.ProviderAnthropic}},
			},
			want: true,
		},
		{
			name: "gateway alias on the narrowed provider",
			req: router.Request{
				ProductEligibility: eligibility.MaxOpenSourceOnly,
				GatewayProviders:   map[string]struct{}{providers.ProviderOpenAI: {}},
				CustomBindings:     map[string][]string{catalog.ModelMiMoV26Flash: {providers.ProviderOpenAI}},
			},
			want: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, candidates.PlanBoundaryServableOn(test.req, openAIOnly()))
		})
	}
}
