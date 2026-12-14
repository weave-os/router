package proxy

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/router"
)

func TestMessagesWireEffort_DropsEffortOnlyForBudgetThinkingModels(t *testing.T) {
	budgetOnly := router.Lookup("claude-haiku-4-5")
	assert.False(t, budgetOnly.Supports(router.CapAdaptiveThinking))
	assert.Empty(t, messagesWireEffort(budgetOnly, "high"))

	adaptive := router.Lookup("claude-opus-4-8")
	assert.True(t, adaptive.Supports(router.CapAdaptiveThinking))
	assert.Equal(t, "high", messagesWireEffort(adaptive, "high"))

	openAIReasoning := router.Lookup("gpt-5")
	assert.False(t, openAIReasoning.Supports(router.CapExtendedThinking))
	assert.Equal(t, "high", messagesWireEffort(openAIReasoning, "high"))
}
