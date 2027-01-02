package proxy

import (
	"context"
	"net/http"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"
)

func anthropicAttemptMarkerSink(ctx context.Context, deps chatAttemptDeps, prep providers.PreparedRequest, notice translate.RouterNotice) (http.ResponseWriter, error) {
	dispatch.ApplyToolChoiceDowngradeHeader(deps.responseWriter.Header(), prep)
	return deps.makeMarkerSink(attemptNotice(ctx, deps.request.Header, notice))
}
