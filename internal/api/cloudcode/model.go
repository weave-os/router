package cloudcode

import (
	"strings"

	"weave-os/router/internal/router/catalog"
)

const maxCloudCodeVariantSuffixes = 2

var cloudCodeModelVariantSuffixes = []string{"-low", "-medium", "-high", "-xhigh", "-tiered", "-thinking"}

func catalogModel(cloudCodeModel string) string {
	model := cloudCodeModel
	for range maxCloudCodeVariantSuffixes + 1 {
		if _, known := catalog.ByID(model); known {
			return model
		}
		model = trimVariantSuffix(model)
	}
	return cloudCodeModel
}

func trimVariantSuffix(model string) string {
	for _, suffix := range cloudCodeModelVariantSuffixes {
		if trimmed, ok := strings.CutSuffix(model, suffix); ok {
			return trimmed
		}
	}
	return model
}
