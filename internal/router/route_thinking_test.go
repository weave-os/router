package router_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/router"
)

func TestRouteThinkingOff(t *testing.T) {
	cases := []struct {
		name         string
		model        string
		off          bool
		effort       string
		wantThinking router.RouteThinkingType
		wantEffort   string
	}{
		{"thinking on keeps the default", "claude-sonnet-5-5", false, "xhigh", router.RouteThinkingDefault, "xhigh"},
		{"between-tools model caps effort", "claude-sonnet-5-5", true, "xhigh", router.RouteThinkingBetweenTools, "high"},
		{"between-tools model keeps lower effort", "claude-sonnet-5-5", true, "medium", router.RouteThinkingBetweenTools, "medium"},
		{"disable-capable model caps effort", "claude-haiku-5-5", true, "max", router.RouteThinkingDisabled, "high"},
		{"disable-capable model keeps omitted effort", "claude-haiku-5-5", true, "", router.RouteThinkingDisabled, ""},
		{"adaptive-only model falls back to low effort", "claude-opus-5-5", true, "", router.RouteThinkingDefault, "low"},
		{"adaptive-only model keeps routed effort", "claude-opus-5-5", true, "xhigh", router.RouteThinkingDefault, "xhigh"},
		{"budget-thinking model is left alone", "claude-haiku-4-5", true, "", router.RouteThinkingDefault, ""},
		{"model without reasoning levels drops effort", "z-ai/glm-5.3-flash", false, "high", router.RouteThinkingDefault, ""},
		{"model without reasoning levels drops effort when thinking is off", "z-ai/glm-5.3-flash", true, "max", router.RouteThinkingDefault, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			thinking, effort := router.RouteThinkingOff(router.Lookup(tc.model), tc.off, tc.effort)
			assert.Equal(t, tc.wantThinking, thinking)
			assert.Equal(t, tc.wantEffort, effort)
		})
	}
}

func TestRouteDecisionModels(t *testing.T) {
	assert.Equal(t, []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}, router.RouteDecisionModels(nil))
	assert.Equal(t, []string{"gpt-5", "claude-opus-5-5"}, router.RouteDecisionModels([]string{"gpt-5", "claude-opus-5-5"}))
}

func TestRouteDecisionModelsAllowedBy(t *testing.T) {
	models := router.RouteDecisionModels(nil)
	assert.Equal(t, models, router.RouteDecisionModelsAllowedBy(models, nil))
	assert.Equal(t, []string{"claude-sonnet-5-5"}, router.RouteDecisionModelsAllowedBy(models, map[string]struct{}{"claude-sonnet-5-5": {}, "gpt-5": {}}))
	assert.Empty(t, router.RouteDecisionModelsAllowedBy(models, map[string]struct{}{"gpt-5": {}}))
}
