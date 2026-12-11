package proxy

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/subscriptions"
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

func claimFirstRoutedPrompt(ctx context.Context, s *Service, log *slog.Logger, apiKeyID string, tt turntype.TurnType, agentShadowMode bool) bool {
	if s == nil || s.lifecycle == nil || apiKeyID == "" || agentShadowMode || !isUserFacingRoutedTurn(tt) {
		return false
	}
	claimer := s.lifecycle.FirstRoutedPromptClaimer()
	if claimer == nil {
		return false
	}
	claimed, err := claimer.ClaimFirstRoutedPrompt(ctx, apiKeyID)
	if err != nil {
		if log != nil {
			log.Warn("Failed to claim first routed prompt", "err", err)
		}
		return false
	}
	return claimed
}

func withFirstRoutedPromptPrefix(notice translate.RouterNotice, firstRouted bool) translate.RouterNotice {
	if !firstRouted || strings.Contains(notice.Text, translate.FirstRoutedPromptConfirmation) {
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

func wrapNonStreamingFirstRoutedDecorator(w http.ResponseWriter, format translate.Format, stream, firstRouted bool) (http.ResponseWriter, func() error) {
	if stream || !firstRouted {
		return w, nil
	}
	dec := translate.NewNonStreamingTextDecorationWriter(w, format, translate.FirstRoutedPromptPrefix, translate.FirstRoutedPromptSuffix)
	return dec, dec.Finalize
}

func buildMessagesAttemptNotice(ctx context.Context, deps messagesAttemptDeps, target router.Decision, targetMarker string, fundingCtx context.Context) translate.RouterNotice {
	notice := routerNoticeForRequest(withOwnClaudeRejectionNudge(ctx, deps.request.Header, deps.svc.credentials.UsageObserver), deps.request.Header, subscriptions.ProviderClaude, target.Model, targetMarker)
	notice = addRoutingFundingSource(fundingCtx, seatAdmissionOf(deps.svc), target.Provider, target.Model, notice)
	if deps.env.Stream() {
		notice = withFirstRoutedPromptPrefix(notice, deps.firstRouted)
	}
	return notice
}

func buildChatAttemptNotice(ctx context.Context, deps chatAttemptDeps, target router.Decision, targetMarker string, fundingCtx context.Context) translate.RouterNotice {
	notice := routerNoticeForDecision(withOwnCodexRejectionNudge(ctx, deps.request.Header, deps.svc.credentials.UsageObserver), deps.request.Header, target, targetMarker)
	notice = addRoutingFundingSource(fundingCtx, seatAdmissionOf(deps.svc), target.Provider, target.Model, notice)
	if deps.isResponses || deps.env.Stream() {
		notice = withFirstRoutedPromptPrefix(notice, deps.firstRouted)
	}
	return notice
}

type geminiFirstRoutedSink struct {
	clientSink  http.ResponseWriter
	firstRouted bool
	finalize    func() error
}

func prepareGeminiFirstRoutedSink(ctx context.Context, s *Service, log *slog.Logger, w http.ResponseWriter, facts requestcontext.RequestFacts, tt turntype.TurnType, stream bool) geminiFirstRoutedSink {
	firstRouted := claimFirstRoutedPrompt(ctx, s, log, facts.APIKeyID, tt, false)
	if stream {
		clientSink := w
		if footer := combineFirstRoutedFooter(firstRouted, s.feedbackFooter(ctx, requestcontext.ClientIdentityFrom(ctx).ClientApp, tt, false)); footer != "" {
			clientSink = translate.NewGeminiRoutingFooterWriter(w, footer)
		}
		return geminiFirstRoutedSink{clientSink: clientSink, firstRouted: firstRouted}
	}
	clientSink, finalize := wrapNonStreamingFirstRoutedDecorator(w, translate.FormatGemini, false, firstRouted)
	return geminiFirstRoutedSink{clientSink: clientSink, firstRouted: firstRouted, finalize: finalize}
}

func geminiAttemptNotice(marker, model string, stream, firstRouted bool) translate.RouterNotice {
	notice := translate.NewRouterNotice(translate.NoticeModelSelection, marker, model, "")
	if stream {
		return withFirstRoutedPromptPrefix(notice, firstRouted)
	}
	return notice
}

func finalizeOptionalDecorator(err error, finalize func() error) error {
	if finalize == nil {
		return err
	}
	return finalizeAfterProxy(err, finalize)
}

type bypassAnthropicSinkInput struct {
	svc      *Service
	log      *slog.Logger
	r        *http.Request
	w        http.ResponseWriter
	env      *translate.RequestEnvelope
	prep     providers.PreparedRequest
	decision router.Decision
	opts     translate.EmitOptions
	turnType turntype.TurnType
}

type bypassAnthropicSink struct {
	respW      http.ResponseWriter
	preludeBuf *preludeBuffer
	streamCost *streamCostWriter
	finalize   func() error
}

func prepareBypassAnthropicSink(ctx context.Context, in bypassAnthropicSinkInput) (bypassAnthropicSink, error) {
	apiKeyID, _ := ctx.Value(requestcontext.APIKeyIDContextKey{}).(string)
	firstRouted := claimFirstRoutedPrompt(ctx, in.svc, in.log, apiKeyID, in.turnType, false)

	respW := in.w
	var streamCost *streamCostWriter
	var finalize func() error
	if in.env.Stream() {
		if firstRouted {
			respW = translate.NewAnthropicRoutingFooterWriter(respW, translate.FirstRoutedPromptSuffix)
		}
		streamCost = newStreamCostWriter(respW)
		streamCost.SetCostCalculator(routerCostCalculatorFor(in.decision.Model, in.decision.Provider, in.opts.FastMode), false, func() bool { return translate.AnthropicRequestCacheTTL1h(in.prep.Body) })
		respW = streamCost
	} else {
		respW, finalize = wrapNonStreamingFirstRoutedDecorator(respW, translate.FormatAnthropic, false, firstRouted)
	}

	preludeBuf := newPreludeBuffer(respW)
	notices := &requestNoticeStream{now: in.svc.clock.Now}
	notice := routerNoticeForRequest(ctx, in.r.Header, subscriptions.ProviderClaude, in.decision.Model, "")
	if in.env.Stream() {
		notice = withFirstRoutedPromptPrefix(notice, firstRouted)
	}
	preparedW, err := notices.prepare(ctx, preludeBuf, preludeBuf, translate.FormatAnthropic, in.env.Stream(), notice)
	if err != nil {
		return bypassAnthropicSink{}, err
	}
	return bypassAnthropicSink{respW: preparedW, preludeBuf: preludeBuf, streamCost: streamCost, finalize: finalize}, nil
}
