package router_test

import (
	"testing"

	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
)

func TestRouteDecisionModelsFor_ModelAliasesReplaceTheConfiguredList(t *testing.T) {
	aliases := map[string]string{"gpt-6-luna": "openai-gpt-6-luna", "claude-opus-5-5": "claude-opus-5-5"}

	assert.Equal(t, []string{"claude-opus-5-5", "gpt-6-luna"}, router.RouteDecisionModelsFor(aliases, []string{"claude-haiku-5-5"}))
}

func TestRouteDecisionModelsFor_WithoutModelAliasesUsesTheConfiguredOrDefaultList(t *testing.T) {
	assert.Equal(t, []string{"claude-haiku-5-5"}, router.RouteDecisionModelsFor(nil, []string{"claude-haiku-5-5"}))
	assert.Equal(t, router.RouteDecisionModels(nil), router.RouteDecisionModelsFor(map[string]string{}, nil))
}

func TestRouteDecisionModelName_ReturnsTheAliasOrTheCatalogModel(t *testing.T) {
	aliases := map[string]string{"gpt-6-luna": "openai-gpt-6-luna"}

	assert.Equal(t, "openai-gpt-6-luna", router.RouteDecisionModelName(aliases, "gpt-6-luna"))
	assert.Equal(t, "claude-opus-5-5", router.RouteDecisionModelName(aliases, "claude-opus-5-5"))
	assert.Equal(t, "claude-opus-5-5", router.RouteDecisionModelName(nil, "claude-opus-5-5"))
}
