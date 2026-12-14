package cloudcode

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/eligibility"
)

func TestCatalogModelMapsAntigravityVariantsToCatalogModels(t *testing.T) {
	for cloudCodeModel, want := range map[string]string{
		"gemini-4-hydrogen-high":         catalog.ModelIDGemini4Hydrogen.String(),
		"gemini-4-hydrogen-xhigh":        catalog.ModelIDGemini4Hydrogen.String(),
		"gemini-4-hydrogen-tiered-xhigh": catalog.ModelIDGemini4Hydrogen.String(),
		"gemini-3.8-flash-low":           "gemini-3.8-flash",
		"gemini-3.5-flash-lite":          "gemini-3.5-flash-lite",
		"claude-opus-4-6-thinking":       "claude-opus-4-6",
		"claude-sonnet-4-6":              "claude-sonnet-4-6",
		"gpt-oss-120b-medium":            "gpt-oss-120b-medium",
		"MODEL_PLACEHOLDER_M527":         "MODEL_PLACEHOLDER_M527",
		"gemini-3.8-flash-low-low-low":   "gemini-3.8-flash-low-low-low",
	} {
		assert.Equal(t, want, catalogModel(cloudCodeModel), cloudCodeModel)
	}
}

func TestAddRouterModelsHonorsThePlanModelBoundary(t *testing.T) {
	body, err := addRouterModels([]byte(`{"models":{"gemini-4-hydrogen-high":{"model":"MODEL_PLACEHOLDER_M525"}},"agentModelSorts":[{"groups":[{"modelIds":["gemini-4-hydrogen-high"]}]}]}`), eligibility.MaxOpenSourceOnly)
	require.NoError(t, err)
	for _, model := range catalog.AntigravityPickerModels {
		assert.False(t, gjson.GetBytes(body, "models."+gjson.Escape(model.ID)).Exists(), model.ID)
	}
	assert.JSONEq(t, `["gemini-4-hydrogen-high"]`, gjson.GetBytes(body, "agentModelSorts.0.groups.0.modelIds").Raw)
}

func TestAddRouterModelsToleratesMalformedEntries(t *testing.T) {
	body, err := addRouterModels([]byte(`{"models":{"odd":{"model":["MODEL_PLACEHOLDER_M1601"]},"bare":"x"},"agentModelSorts":[null,"x",{"groups":[null,7,{"modelIds":["odd"]}]}]}`), eligibility.Unrestricted())
	require.NoError(t, err)
	assert.True(t, gjson.GetBytes(body, "models.claude-opus-5-5").Exists())
	assert.JSONEq(t, `["odd"]`, gjson.GetBytes(body, "agentModelSorts.2.groups.2.modelIds").Raw)
}

func TestAddRouterModelsMovesADisabledDefaultToTheRouterEntry(t *testing.T) {
	body, err := addRouterModels([]byte(`{"models":{"claude-opus-5-5-disabled":{"model":"MODEL_PLACEHOLDER_M1601","disabled":true}},"defaultAgentModelId":"claude-opus-5-5-disabled"}`), eligibility.Unrestricted())
	require.NoError(t, err)
	assert.Equal(t, "claude-opus-5-5", gjson.GetBytes(body, "defaultAgentModelId").String())
}
