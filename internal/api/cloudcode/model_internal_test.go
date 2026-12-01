package cloudcode

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/router/catalog"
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
