package catalog

import "weave-os/router/internal/providers"

type bindingKey struct {
	model    string
	provider string
}

var thinkingTemplateKwargBindings = map[bindingKey]bool{
	{model: "deepseek/deepseek-v4.1-flash", provider: providers.ProviderMakora}: true,
}

func AcceptsThinkingTemplateKwarg(id, provider string) bool {
	binding, ok := BindingFor(id, provider)
	return ok && thinkingTemplateKwargBindings[bindingKey{model: id, provider: binding.Provider}]
}
