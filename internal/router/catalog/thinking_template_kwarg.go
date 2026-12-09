package catalog

import "weave-os/router/internal/providers"

func AcceptsThinkingTemplateKwarg(id, provider string) bool {
	binding, ok := BindingFor(id, provider)
	return ok && id == "deepseek/deepseek-v4.1-flash" && binding.Provider == providers.ProviderMakora
}
