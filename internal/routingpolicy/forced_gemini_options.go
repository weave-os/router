package routingpolicy

import "weave-os/router/internal/translate"

func WithForcedTurnPlaceholderSignatures(opts translate.EmitOptions, route TurnRoute) translate.EmitOptions {
	opts.PlaceholderUnsignedToolSignatures = route.UserForced
	return opts
}
