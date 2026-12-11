package main

import (
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/server"
)

func serverServices(proxySvc *proxy.Service, ingressFormats ingress.Formats) server.Services {
	return server.Services{
		Messages:                  proxySvc,
		Passthrough:               proxySvc,
		Router:                    proxySvc,
		OpenAIRouter:              proxy.NewOpenAIRouteDecider(proxySvc),
		RoutePreviewer:            proxySvc,
		RouteUsage:                proxy.NewRouteUsageRecorder(proxySvc),
		ChatCompletions:           proxySvc,
		Responses:                 proxySvc,
		GenerateContent:           proxySvc,
		CloudCode:                 antigravityCloudCodeUpstream(),
		CodexImages:               proxy.NewCodexImages(proxySvc).ForwardWithCallerCredential,
		CodexModelCatalog:         proxySvc.CodexModelCatalog,
		CodexSelectionCatalog:     proxySvc.CodexSelectionCatalog,
		ModelPreparer:             proxySvc,
		ClassifierThreads:         proxySvc,
		ClassifierThreadAdmission: proxySvc,
		AllowedModelsHeader:       ingressFormats,
		CompactRouteModelName:     proxy.CompactRouteModelName,
		ParseAllowedModelsHeader: func(raw string, installationAllowed []string, routeDecisionAliases map[string]string, gatewayModelAliases map[string]map[string]string) (any, error) {
			return proxy.ParseAllowedModelsHeader(raw, installationAllowed, routeDecisionAliases, gatewayModelAliases)
		},
		ParseScopedAllowedModelsHeader: func(raw string, installationAllowed, restrict []string, routeDecisionAliases map[string]string, gatewayModelAliases map[string]map[string]string) (any, error) {
			return proxy.ParseScopedAllowedModelsHeader(raw, installationAllowed, restrict, routeDecisionAliases, gatewayModelAliases)
		},
		ResolveModelName: proxy.ResolveModelName,
		RoutingCatalog:   proxy.NewRoutingCatalog(proxySvc),
		UpstreamModels:   proxy.DispatchEngine(proxySvc),
		InferencePlans:   proxy.DispatchEngine(proxySvc),
		ErrorVocab:       ingress.ErrorVocabulary{Classify: proxy.ClassifyDispatchError, TerminalMessage: proxy.TerminalErrorMessage},
	}
}
