package server

import (
	"strings"

	"weave-os/router/internal/requestcontext"
)

var exposedRouterHeaders = strings.Join([]string{
	requestcontext.HeaderRouterDecision,
	requestcontext.HeaderRouterProvider,
	requestcontext.HeaderRouterModel,
	requestcontext.HeaderRouterContextWindow,
	requestcontext.HeaderRouterFallbackFrom,
	requestcontext.HeaderRouterFallbackAttempt,
	requestcontext.HeaderRouterCostUSD,
	requestcontext.HeaderRouterCostInputUSD,
	requestcontext.HeaderRouterCostOutputUSD,
	requestcontext.HeaderRouterCacheReadTokens,
	requestcontext.HeaderRouterCacheCreationTokens,
	requestcontext.HeaderRouterToolChoiceDowngraded,
}, ", ")
