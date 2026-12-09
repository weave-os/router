package catalog

func AcceptsThinkingTemplateKwarg(id, provider string) bool {
	binding, ok := BindingFor(id, provider)
	return ok && binding.ThinkingTemplateKwarg
}
