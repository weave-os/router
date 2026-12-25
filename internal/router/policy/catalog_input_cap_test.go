package policy_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
)

func TestResolverEnforcesGPT5MiniInputCap(t *testing.T) {
	const model = "gpt-5-mini"
	// OpenAI specifies 272k input and 128k reasoning/output within a 400k window.
	// https://openai.com/index/introducing-gpt-5-for-developers/
	const inputCap = 272_000
	expectedOutput := 1_000
	resolver := policy.NewResolver(
		set(model),
		set(providers.ProviderOpenAI),
		catalogRosterID,
		policy.ManagedProviderPolicy(),
	)
	request := router.Request{
		EstimatedInputTokens: inputCap,
		RoutingKnobs:         &router.Overrides{ExpectedOutputTokens: &expectedOutput},
	}

	t.Run("at input cap", func(t *testing.T) {
		assert.Equal(t, []string{model}, resolver.Resolve(request).CandidateModels())
	})
	t.Run("above input cap but within context window", func(t *testing.T) {
		overCap := request
		overCap.EstimatedInputTokens++
		assert.Empty(t, resolver.Resolve(overCap).CandidateModels())
	})
}
