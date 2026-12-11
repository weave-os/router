package server

import (
	"context"
	"net/http"

	"weave-os/router/internal/api/admin"
	anthropicapi "weave-os/router/internal/api/anthropic"
	classifierapi "weave-os/router/internal/api/classifier"
	cloudcodeapi "weave-os/router/internal/api/cloudcode"
	geminiapi "weave-os/router/internal/api/gemini"
	openaiapi "weave-os/router/internal/api/openai"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/server/middleware"
)

type Services struct {
	Messages                       anthropicapi.MessagesProxy
	Passthrough                    anthropicapi.Passthrough
	Router                         anthropicapi.AnthropicRouter
	OpenAIRouter                   anthropicapi.OpenAIRouter
	RoutePreviewer                 anthropicapi.RoutePreviewer
	RouteUsage                     anthropicapi.RouteUsageRecorder
	ChatCompletions                openaiapi.ChatCompletions
	Responses                      openaiapi.Responses
	GenerateContent                geminiapi.GenerateContent
	CloudCode                      cloudcodeapi.Upstream
	CodexImages                    openaiapi.CodexImageForwarder
	CodexModelCatalog              func(context.Context, http.Header, string) ([]byte, error)
	CodexSelectionCatalog          func(context.Context, http.Header, string) ([]byte, error)
	ModelPreparer                  classifierapi.RouterModelPreparer
	ClassifierThreads              classifierapi.ClassifierThreads
	ClassifierThreadAdmission      middleware.ClassifierThreadAdmission
	AllowedModelsHeader            middleware.AllowedModelsHeaderGate
	CompactRouteModelName          anthropicapi.CompactModelNamer
	ParseAllowedModelsHeader       middleware.AllowedModelsHeaderParser
	ParseScopedAllowedModelsHeader middleware.ScopedAllowedModelsParser
	ResolveModelName               auth.ModelNameResolver
	RoutingCatalog                 admin.RoutingCatalog
	UpstreamModels                 dispatch.UpstreamModelLister
	InferencePlans                 dispatch.InferencePlanInspector
	ErrorVocab                     ingress.ErrorVocabulary
}
