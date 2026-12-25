package overrides_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/router"
	"weave-os/router/internal/routingpolicy/overrides"
)

func TestSubscriptionCoveredTargetHonorsExclusions(t *testing.T) {
	const model = "claude-haiku-4-5"
	base := router.Request{RequestedModel: model}

	provider, token, covered := overrides.SubscriptionCoveredTarget(base, "", "sk-ant-oat-test")
	require.True(t, covered)
	assert.Equal(t, "anthropic", provider)
	assert.Equal(t, "sk-ant-oat-test", token)

	excluded := base
	excluded.Candidates.ExcludedModels = map[string]struct{}{model: {}}
	_, _, covered = overrides.SubscriptionCoveredTarget(excluded, "", "sk-ant-oat-test")
	assert.False(t, covered, "installation-excluded models must not be served on the subscription lane")

	automatic := base
	automatic.Candidates.AutomaticExcludedModels = map[string]struct{}{model: {}}
	_, _, covered = overrides.SubscriptionCoveredTarget(automatic, "", "sk-ant-oat-test")
	assert.False(t, covered, "automatically excluded models must not be served on the subscription lane")
}
