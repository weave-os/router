package proxy

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/router"
)

func TestRouteDecisionEffort_ReadsGeminiThinking(t *testing.T) {
	caps := router.Lookup("gemini-3-pro-preview")

	level := []byte(`{"model":"weave-auto","generationConfig":{"thinkingConfig":{"thinkingLevel":"high"}},"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	assert.Equal(t, "high", routeDecisionEffort(router.EndpointGeminiGenerate, level, caps, ""))

	off := []byte(`{"model":"weave-auto","generationConfig":{"thinkingConfig":{"thinkingBudget":0}},"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	assert.Empty(t, routeDecisionEffort(router.EndpointGeminiGenerate, off, caps, ""))

	absent := []byte(`{"model":"weave-auto","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	assert.Empty(t, routeDecisionEffort(router.EndpointGeminiGenerate, absent, caps, ""))

	resolved := []byte(`{"model":"weave-auto","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	assert.Equal(t, "low", routeDecisionEffort(router.EndpointGeminiGenerate, resolved, caps, "low"))

	for budget, want := range map[int64]string{1024: "low", 8192: "medium", 24576: "high"} {
		withBudget := []byte(`{"model":"weave-auto","generationConfig":{"thinkingConfig":{"thinkingBudget":` + strconv.FormatInt(budget, 10) + `}},"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
		assert.Equal(t, want, routeDecisionEffort(router.EndpointGeminiGenerate, withBudget, caps, ""), "budget %d", budget)
	}
}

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
