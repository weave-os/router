package proxy

import (
	"context"
	"net/http"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"
)

func setToolChoiceDowngradeHeader(headers http.Header, stats providers.RequestMutationStats) {
	headers.Del(providers.HeaderToolChoiceDowngraded)
	for _, change := range stats.Transformations {
		if change.Code == providers.TransformationToolChoiceDowngraded {
			headers.Set(providers.HeaderToolChoiceDowngraded, change.Reason)
			return
		}
	}
}

func prepareAnthropicAttemptNotice(ctx context.Context, state *requestNoticeStream, sink http.ResponseWriter, buffer *preludeBuffer, stream bool, notice translate.RouterNotice, stats providers.RequestMutationStats) (http.ResponseWriter, error) {
	setToolChoiceDowngradeHeader(sink.Header(), stats)
	return state.prepare(ctx, sink, buffer, translate.FormatAnthropic, stream, notice)
}

func resetAnthropicChatAttempt(w http.ResponseWriter, stats providers.RequestMutationStats) {
	resetResponsesAttempt(w)
	setToolChoiceDowngradeHeader(w.Header(), stats)
}
