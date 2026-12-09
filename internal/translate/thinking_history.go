package translate

import "weave-os/router/internal/router/catalog"

func StripsThinkingHistory(opts EmitOptions) bool {
	if opts.StripThinkingHistory {
		return true
	}
	binding, _ := catalog.BindingFor(opts.TargetModel, opts.TargetProvider)
	return opts.ModelSwitched && !binding.AcceptsCrossModelThinkingSignatures
}
