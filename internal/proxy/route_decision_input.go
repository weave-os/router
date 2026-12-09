package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"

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
	endpoint     router.TranslationEndpoint
	body         []byte
	requirements router.TranslationRequirements
	converted    bool
}

func newRouteInput(endpoint router.TranslationEndpoint, body []byte) (routeInput, error) {
	switch endpoint {
	case router.EndpointAnthropicMessages, router.EndpointOpenAIChat:
		return routeInput{endpoint: endpoint, body: body}, nil
	case router.EndpointOpenAIResponses:
		conversion, err := translate.ConvertResponsesToChatCompletions(body)
		if errors.Is(err, translate.ErrNotJSONObject) {
			return routeInput{}, fmt.Errorf("parse request: %w", err)
		}
		if err != nil {
			return routeInput{}, fmt.Errorf("%w: %w", router.ErrRouteInputInvalid, err)
		}
		return routeInput{endpoint: endpoint, body: conversion.Body, requirements: conversion.Requirements, converted: true}, nil
	case router.EndpointGeminiGenerate:
	}
	return routeInput{}, fmt.Errorf("%w: unsupported endpoint %q", router.ErrRouteInputInvalid, endpoint)
}

func (in routeInput) parse(body []byte) (*translate.RequestEnvelope, router.TranslationRequirements, error) {
	parse := translate.ParseOpenAI
	if in.endpoint == router.EndpointAnthropicMessages {
		parse = translate.ParseAnthropic
	}
	env, err := parse(body)
	if err != nil {
		return nil, router.TranslationRequirements{}, err
	}
	if in.converted {
		return env, in.requirements, nil
	}
	return env, env.TranslationRequirements(in.endpoint), nil
}

func (in routeInput) surfaceProvider() string { return routeSurfaceProvider(in.endpoint) }

func routeSurfaceProvider(endpoint router.TranslationEndpoint) string {
	if endpoint == router.EndpointAnthropicMessages {
		return providers.ProviderAnthropic
	}
	return providers.ProviderOpenAI
}

func routeIngressName(endpoint router.TranslationEndpoint) string {
	switch endpoint {
	case router.EndpointOpenAIChat:
		return "openai_chat_route"
	case router.EndpointOpenAIResponses:
		return "openai_responses_route"
	case router.EndpointAnthropicMessages, router.EndpointGeminiGenerate:
	}
	return "anthropic_route"
}
