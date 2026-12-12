package catalog

import (
	"strings"

	"weave-os/router/internal/providers"
)

func AcceptsThinkingTemplateKwarg(id, provider string) bool {
	binding, ok := BindingFor(id, provider)
	return ok && strings.HasPrefix(id, "deepseek/") && binding.Provider == providers.ProviderMakora
}
