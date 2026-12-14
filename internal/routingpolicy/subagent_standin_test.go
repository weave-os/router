package routingpolicy

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestShouldClearClientModelPassthrough(t *testing.T) {
	base := StandInPassthroughInput{
		ClientModelPassthrough: true,
		ModelID:                "claude-opus-5-5",
		ClaudeCodeSubAgent:     true,
	}
	assert.True(t, ShouldClearClientModelPassthrough(base))

	noPassthrough := base
	noPassthrough.ClientModelPassthrough = false
	assert.False(t, ShouldClearClientModelPassthrough(noPassthrough))

	mainLoop := base
	mainLoop.ClaudeCodeSubAgent = false
	assert.False(t, ShouldClearClientModelPassthrough(mainLoop))

	otherModel := base
	otherModel.ModelID = "claude-sonnet-5-5"
	assert.False(t, ShouldClearClientModelPassthrough(otherModel))

	policyMode := base
	policyMode.PolicyPassthroughOrAssigned = true
	assert.False(t, ShouldClearClientModelPassthrough(policyMode))

	blindExp := base
	blindExp.BlindExperimentActive = true
	assert.False(t, ShouldClearClientModelPassthrough(blindExp))
}
