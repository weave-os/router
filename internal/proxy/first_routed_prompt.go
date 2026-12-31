package proxy

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/timing"
	"weave-os/router/internal/translate"
)

func isUserFacingRoutedTurn(tt turntype.TurnType) bool {
	switch tt {
	case turntype.Probe, turntype.TitleGen, turntype.Recap, turntype.Compaction, turntype.Classifier, turntype.SubAgentDispatch:
		return false
	default:
		return true
	}
}

func claimFirstRoutedPrompt(ctx context.Context, s *Service, log *slog.Logger, apiKeyID string, tt turntype.TurnType, skipClaim bool) bool {
	if apiKeyID == "" || skipClaim || !isUserFacingRoutedTurn(tt) {
		return false
	}
	claimer := s.lifecycle.FirstRoutedPromptClaimer()
	if claimer == nil {
		return false
	}
	stage := timing.PathFrom(ctx).Start(timing.Bookkeeping)
	claimed, err := claimer.ClaimFirstRoutedPrompt(ctx, apiKeyID)
	stage.End()
	if err != nil {
		log.Warn("Failed to claim first routed prompt", "err", err)
		return false
	}
	return claimed
}

func releaseUndeliveredFirstRoutedPrompt(ctx context.Context, s *Service, log *slog.Logger, apiKeyID string, firstRouted, delivered bool) {
	if !firstRouted || delivered {
		return
	}
	claimer := s.lifecycle.FirstRoutedPromptClaimer()
	if claimer == nil {
		return
	}
	stage := timing.PathFrom(ctx).Start(timing.Bookkeeping)
	defer stage.End()
	if err := claimer.ReleaseFirstRoutedPrompt(context.WithoutCancel(ctx), apiKeyID); err != nil {
		log.Warn("Failed to release first routed prompt claim", "err", err)
	}
}

func withFirstRoutedPromptPrefix(notice translate.RouterNotice, firstRouted, stream, isResponses bool) translate.RouterNotice {
	if !firstRouted || (!stream && !isResponses) || strings.Contains(notice.Text, translate.FirstRoutedPromptConfirmation) {
		return notice
	}
	if notice.Text == "" {
		return translate.NewRouterNotice(translate.NoticeModelSelection, translate.FirstRoutedPromptPrefix, notice.Model, notice.AttemptID)
	}
	notice.Text = translate.FirstRoutedPromptPrefix + notice.Text
	return notice
}

func combineFirstRoutedFooter(firstRouted bool, feedbackFooter string) string {
	if !firstRouted {
		return feedbackFooter
	}
	return translate.CombineFooterText(translate.FirstRoutedPromptSuffix, feedbackFooter)
}

func wrapFirstRoutedResponseSink(w http.ResponseWriter, format translate.Format, stream, firstRouted bool, feedbackFooter string) (http.ResponseWriter, *translate.NonStreamingTextDecorationWriter) {
	if !stream {
		if !firstRouted {
			return w, nil
		}
		dec := translate.NewNonStreamingTextDecorationWriter(w, format, translate.FirstRoutedPromptPrefix, translate.FirstRoutedPromptSuffix)
		return dec, dec
	}
	footer := combineFirstRoutedFooter(firstRouted, feedbackFooter)
	if footer == "" {
		return w, nil
	}
	switch format {
	case translate.FormatAnthropic:
		return translate.NewAnthropicRoutingFooterWriter(w, footer), nil
	case translate.FormatOpenAI:
		return translate.NewOpenAIRoutingFooterWriter(w, footer), nil
	case translate.FormatGemini:
		return translate.NewGeminiRoutingFooterWriter(w, footer), nil
	case translate.FormatOpenAIResponses:
		return w, nil
	}
	return w, nil
}

func finalizeFirstRoutedDecorator(err error, dec *translate.NonStreamingTextDecorationWriter) error {
	if dec == nil {
		return err
	}
	if finErr := dec.Finalize(); err == nil {
		return finErr
	}
	return err
}

func firstRoutedDelivered(stream bool, proxyErr error, prelude *preludeBuffer, dec *translate.NonStreamingTextDecorationWriter) bool {
	if stream {
		return prelude.Committed() || prelude.PreludeSent()
	}
	return proxyErr == nil && (dec == nil || dec.Delivered())
}
