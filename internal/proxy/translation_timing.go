package proxy

import (
	"context"
	"net/http"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/timing"
	"weave-os/router/internal/translate"
)

type requestTranslation func(in http.Header, opts translate.EmitOptions) (providers.PreparedRequest, error)

type turnTranslation func(env *translate.RequestEnvelope, in http.Header, opts translate.EmitOptions, turnType turntype.TurnType) (providers.PreparedRequest, error)

func timedTranslation(ctx context.Context, prepare requestTranslation, in http.Header, opts translate.EmitOptions) (providers.PreparedRequest, error) {
	stage := timing.PathFrom(ctx).Start(timing.Translation)
	defer stage.End()
	return prepare(in, opts)
}

func timedTurnTranslation(ctx context.Context, prepare turnTranslation, env *translate.RequestEnvelope, in http.Header, opts translate.EmitOptions, turnType turntype.TurnType) (providers.PreparedRequest, error) {
	stage := timing.PathFrom(ctx).Start(timing.Translation)
	defer stage.End()
	return prepare(env, in, opts, turnType)
}

func requiresChatCompletions(ctx context.Context, env *translate.RequestEnvelope, capabilities router.ModelSpec) bool {
	return timing.Measure(ctx, timing.Translation, func() bool { return env.RequiresChatCompletionsParams(capabilities) })
}
