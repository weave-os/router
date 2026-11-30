package cloudcode

import (
	"strings"

	"weave-os/router/internal/router/catalog"
)

var cloudCodeModelVariantSuffixes = []string{"-low", "-medium", "-high", "-xhigh", "-tiered", "-thinking"}

func catalogModel(cloudCodeModel string) string {
	model := cloudCodeModel
	for {
		if _, known := catalog.ByID(model); known {
			return model
		}
		trimmed := trimVariantSuffix(model)
		if trimmed == model {
			return cloudCodeModel
		}
		model = trimmed
	}
}

func trimVariantSuffix(model string) string {
	for _, suffix := range cloudCodeModelVariantSuffixes {
		if trimmed, ok := strings.CutSuffix(model, suffix); ok {
			return trimmed
		}
	}
	return model
}
