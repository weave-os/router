package translate

import "weave-os/router/internal/router/catalog"

func StripsThinkingHistory(opts EmitOptions) bool {
	if opts.StripThinkingHistory {
		return true
	}
	if !opts.ModelSwitched {
		return false
	}
	binding, bound := catalog.BindingFor(opts.TargetModel, opts.TargetProvider)
	return !bound || !binding.AcceptsCrossModelThinkingSignatures
}
