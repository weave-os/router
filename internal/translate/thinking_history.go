package translate

import "weave-os/router/internal/providers"

func stripsThinkingHistory(opts EmitOptions) bool {
	if opts.StripThinkingHistory {
		return true
	}
	return opts.ModelSwitched && !providers.AcceptsCrossModelThinkingSignatures(opts.TargetProvider)
}
