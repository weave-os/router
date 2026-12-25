package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/tidwall/gjson"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

type OpenAIRouteDecider struct{ s *Service }

func NewOpenAIRouteDecider(svc *Service) OpenAIRouteDecider { return OpenAIRouteDecider{s: svc} }

func (d OpenAIRouteDecider) RouteOpenAIRequest(ctx context.Context, endpoint router.TranslationEndpoint, body []byte, headers http.Header) (router.RouteResult, error) {
	if endpoint != router.EndpointOpenAIChat && endpoint != router.EndpointOpenAIResponses {
		return router.RouteResult{}, fmt.Errorf("%w: unsupported OpenAI endpoint %q", router.ErrRouteInputInvalid, endpoint)
	}
	return routeTurnDecision(ctx, d.s, endpoint, body, headers)
}

type routeInput struct {
	endpoint           router.TranslationEndpoint
	body               []byte
	requirements       router.TranslationRequirements
	converted          bool
	imageCount         int
	carriesMedia       bool
	titleGeneration    bool
	previousResponseID string
}

func newRouteInput(endpoint router.TranslationEndpoint, body []byte) (routeInput, error) {
	if endpoint == router.EndpointAnthropicMessages {
		return routeInput{endpoint: endpoint, body: body}, nil
	}
	if endpoint == router.EndpointOpenAIChat {
		return routeInput{endpoint: endpoint, body: body, carriesMedia: translate.ConversationCarriesMedia(body, endpoint)}, nil
	}
	if endpoint == router.EndpointGeminiGenerate {
		return routeInput{endpoint: endpoint, body: body, carriesMedia: translate.ConversationCarriesMedia(body, endpoint)}, nil
	}
	conversion, err := translate.ConvertResponsesToChatCompletions(body)
	if errors.Is(err, translate.ErrNotJSONObject) {
		return routeInput{}, fmt.Errorf("parse request: %w", err)
	}
	if err != nil {
		return routeInput{}, fmt.Errorf("%w: %w", router.ErrRouteInputInvalid, err)
	}
	return routeInput{endpoint: endpoint, body: conversion.Body, requirements: conversion.Requirements, converted: true, imageCount: translate.ResponsesInputImageCount(body), carriesMedia: translate.ConversationCarriesMedia(body, endpoint), titleGeneration: conversion.TitleGeneration, previousResponseID: gjson.GetBytes(body, "previous_response_id").Str}, nil
}

func (in routeInput) routingFeatures(env *translate.RequestEnvelope) translate.RoutingFeatures {
	features := env.RoutingFeatures()
	if in.converted {
		features.ImageCount = in.imageCount
		features.HasImages = in.imageCount > 0
	}
	return features
}

func (in routeInput) parse(body []byte, compactClaude bool) (*translate.RequestEnvelope, router.TranslationRequirements, error) {
	parse := translate.ParseOpenAI
	if in.endpoint == router.EndpointAnthropicMessages {
		parse = translate.ParseAnthropic
		if compactClaude {
			parse = translate.ParseClaudeCodeRoute
		}
	}
	if in.endpoint == router.EndpointGeminiGenerate {
		parse = translate.ParseGemini
	}
	env, err := parse(body)
	if err != nil {
		return nil, router.TranslationRequirements{}, err
	}
	if in.endpoint != router.EndpointAnthropicMessages && len(env.ConversationMessages()) == 0 && !in.carriesMedia {
		return nil, router.TranslationRequirements{}, fmt.Errorf("%w: no readable conversation", router.ErrRouteInputInvalid)
	}
	if in.converted {
		return env, in.requirements, nil
	}
	return env, env.TranslationRequirements(in.endpoint), nil
}

func routeSurfaceProvider(endpoint router.TranslationEndpoint) string {
	if endpoint == router.EndpointAnthropicMessages {
		return providers.ProviderAnthropic
	}
	if endpoint == router.EndpointGeminiGenerate {
		return providers.ProviderGoogle
	}
	return providers.ProviderOpenAI
}

var routeIngressNames = map[router.TranslationEndpoint]string{
	router.EndpointAnthropicMessages: "anthropic_route",
	router.EndpointOpenAIChat:        "openai_chat_route",
	router.EndpointOpenAIResponses:   "openai_responses_route",
	router.EndpointGeminiGenerate:    "gemini_route",
}
