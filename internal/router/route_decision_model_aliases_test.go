package router_test

import (
	"testing"

	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
)

func TestRouteDecisionRosterModels_ListsTheRosterInOrder(t *testing.T) {
	roster := map[string]struct{}{"z-ai/glm-5.3-flash": {}, "claude-opus-5-5": {}, "moonshotai/kimi-k3.1": {}}

	assert.Equal(t, []string{"claude-opus-5-5", "moonshotai/kimi-k3.1", "z-ai/glm-5.3-flash"}, router.RouteDecisionRosterModels(roster))
	assert.Empty(t, router.RouteDecisionRosterModels(nil))
}

func TestRouteDecisionModelsFor_ModelAliasesReplaceTheConfiguredList(t *testing.T) {
	aliases := map[string]string{"gpt-6-luna": "openai-gpt-6-luna", "claude-opus-5-5": "claude-opus-5-5"}

	assert.Equal(t, []string{"claude-opus-5-5", "gpt-6-luna"}, router.RouteDecisionModelsFor(aliases, []string{"claude-haiku-5-5"}))
}

func TestRouteDecisionModelsFor_WithoutModelAliasesUsesTheConfiguredOrDefaultList(t *testing.T) {
	assert.Equal(t, []string{"claude-haiku-5-5"}, router.RouteDecisionModelsFor(nil, []string{"claude-haiku-5-5"}))
	assert.Equal(t, router.RouteDecisionModels(nil), router.RouteDecisionModelsFor(map[string]string{}, nil))
}
