package server_test

import (
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/server"
)

func proxyServices(proxySvc *proxy.Service) server.Services {
	return server.Services{
		Messages:                  proxySvc,
		Passthrough:               proxySvc,
		Router:                    proxySvc,
		OpenAIRouter:              proxy.NewOpenAIRouteDecider(proxySvc),
		RoutePreviewer:            proxySvc,
		ChatCompletions:           proxySvc,
		Responses:                 proxySvc,
		GenerateContent:           proxySvc,
		CodexImages:               proxy.NewCodexImages(proxySvc).ForwardWithCallerCredential,
		CodexModelCatalog:         proxySvc.CodexModelCatalog,
		CodexSelectionCatalog:     proxySvc.CodexSelectionCatalog,
		ModelPreparer:             proxySvc,
		ClassifierThreads:         proxySvc,
		ClassifierThreadAdmission: proxySvc,
		AllowedModelsHeader:       ingress.New(0),
		CompactRouteModelName:     proxy.CompactRouteModelName,
		ParseAllowedModelsHeader: func(raw string, installationAllowed []string, routeDecisionAliases map[string]string, gatewayModelAliases map[string]map[string]string) (any, error) {
			return proxy.ParseAllowedModelsHeader(raw, installationAllowed, routeDecisionAliases, gatewayModelAliases)
		},
		RoutingCatalog: proxy.NewRoutingCatalog(proxySvc),
		UpstreamModels: proxy.DispatchEngine(proxySvc),
		InferencePlans: proxy.DispatchEngine(proxySvc),
		ErrorVocab:     ingress.ErrorVocabulary{Classify: proxy.ClassifyDispatchError, TerminalMessage: proxy.TerminalErrorMessage},
	}
}
