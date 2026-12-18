package proxy

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"net/http"
	"strings"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptions/entitlement"
	"weave-os/router/internal/translate"
)

type requestNoticeStream struct {
	client     http.ResponseWriter
	now        func() time.Time
	delivery   *translate.NoticeDelivery
	lastNotice translate.RouterNotice
	modelShown bool
	prelude    *preludeBuffer

	preserveNativeConversationCompletion bool
}

func finalizeNativeJSON(delivery *translate.NoticeDelivery, prelude *preludeBuffer, client http.ResponseWriter) error {
	wroteBody, err := delivery.FinalizeNativeJSON(prelude.PrepareNativeJSON)
	if err != nil || !wroteBody {
		return err
	}
	err = http.NewResponseController(client).Flush()
	if errors.Is(err, http.ErrNotSupported) {
		return nil
	}
	return err
}

func (s *requestNoticeStream) prepare(ctx context.Context, sink http.ResponseWriter, prelude *preludeBuffer, format translate.Format, streaming bool, notice translate.RouterNotice) (http.ResponseWriter, error) {
	if s.delivery == nil {
		eager := streaming && (format == translate.FormatOpenAI || format == translate.FormatOpenAIResponses)
		if format == translate.FormatOpenAIResponses && subscriptionStateModelsEnabled(ctx) && !requestcontext.SupportsResponsesTerminalSurfaces(requestcontext.ClientIdentityFrom(ctx).ClientApp) {
			eager = false
		}
		capabilities := translate.NoticeCapabilities{Format: format, Streaming: streaming, Presentation: translate.NoticeText, Eager: eager}
		capabilities.PreserveNativeConversationCompletion = s.preserveNativeConversationCompletion
		s.delivery = translate.NewNoticeDelivery(ctx, translate.NewProtocolNoticeSink(sink, capabilities), capabilities)
	}
	if trace := attemptTraceFromContext(ctx); trace != nil && streaming {
		s.delivery.SetBeforeProviderContent(func() (translate.RouterNotice, bool) {
			return slowStartNotice(ctx, trace, slowStarts, s.now())
		})
	}
	retainNotices := prelude == nil || prelude.PreludeSent()
	s.prelude = prelude
	s.delivery.ResetAttempt(retainNotices)
	if !retainNotices {
		s.lastNotice = translate.RouterNotice{}
		s.modelShown = false
	}
	if s.suppressed(notice) {
		return s.delivery, nil
	}
	if s.modelShown && notice.Kind == translate.NoticeModelSelection && s.delivery.DeferIfEager(notice) {
		return s.delivery, nil
	}
	if err := s.deliver(notice); err != nil {
		return nil, err
	}
	return s.delivery, nil
}

func (s *requestNoticeStream) selectModel(model string) {
	if s != nil && s.delivery != nil {
		s.delivery.SetRoutedModel(model)
	}
}

func (s *requestNoticeStream) discardUncommitted() {
	if s == nil || s.delivery == nil || (s.prelude != nil && s.prelude.PreludeSent()) {
		return
	}
	s.delivery.ResetAttempt(false)
	s.lastNotice = translate.RouterNotice{}
	s.modelShown = false
}

func (s *requestNoticeStream) shownMarker() string {
	if s == nil || s.delivery == nil || s.prelude != nil && !s.prelude.PreludeSent() && !s.prelude.Committed() {
		return ""
	}
	return s.delivery.ShownModelSelection()
}

func shownRoutingMarker(planned string, streams ...*requestNoticeStream) string {
	for _, stream := range streams {
		if shown := stream.shownMarker(); shown != "" {
			return shown
		}
	}
	return planned
}

func (s *requestNoticeStream) showsSelection(notice translate.RouterNotice) bool {
	return s.modelShown && s.lastNotice.Kind == notice.Kind && setFundingSource(s.lastNotice, "").Text == setFundingSource(notice, "").Text
}

func (s *requestNoticeStream) withheldSelection(notice translate.RouterNotice, prelude *preludeBuffer) translate.RouterNotice {
	if s.showsSelection(notice) && (prelude == nil || prelude.PreludeSent()) {
		return s.lastNotice
	}
	return notice
}

func (s *requestNoticeStream) suppressed(notice translate.RouterNotice) bool {
	return notice.Text == "" || (notice.Kind == s.lastNotice.Kind && notice.Text == s.lastNotice.Text)
}

func (s *requestNoticeStream) deliver(notice translate.RouterNotice) error {
	if s.suppressed(notice) {
		return nil
	}
	outcome, err := s.delivery.Deliver(notice)
	if err != nil {
		return err
	}
	if outcome == translate.NoticeDelivered {
		s.lastNotice = notice
		s.modelShown = s.modelShown || notice.Kind == translate.NoticeModelSelection
	}
	return nil
}

func addRoutingFundingSource(ctx context.Context, seats seatAdmission, provider, model string, notice translate.RouterNotice) translate.RouterNotice {
	if notice.Kind != translate.NoticeModelSelection || notice.Text == "" {
		return notice
	}
	if fundingPending(ctx, seats, provider, model) {
		return setFundingSource(notice, "")
	}
	return addServedFundingSource(ctx, notice)
}

func fundingPending(ctx context.Context, seats seatAdmission, provider, model string) bool {
	seats.verifiedPlanOnly = true
	return seats.mayAdmit(ctx, provider, model)
}

func addServedFundingSource(ctx context.Context, notice translate.RouterNotice) translate.RouterNotice {
	if notice.Kind != translate.NoticeModelSelection || notice.Text == "" {
		return notice
	}
	credentialSource := ""
	if creds := credentials.CredentialsFromContext(ctx); creds != nil {
		credentialSource = creds.Source
	}
	return setFundingSource(notice, credentialFundingSource(ctx, credentialSource))
}

func attemptNotice(ctx context.Context, headers http.Header, notice translate.RouterNotice) translate.RouterNotice {
	labeled := addServedFundingSource(ctx, notice)
	if labeled.Kind == translate.NoticeModelSelection {
		labeled.ID = uuid.NewString()
	}
	return reconnectNoticeForAttempt(ctx, headers, labeled)
}

func credentialFundingSource(ctx context.Context, credentialSource string) string {
	switch credentialSource {
	case requestcontext.SourceSubscription:
		return "Claude subscription"
	case requestcontext.SourceSubscriptionOverage:
		return "Claude subscription overage"
	case requestcontext.SourceCodexSubscription:
		return "Codex subscription"
	case requestcontext.SourceGoogleSubscription:
		return "Google subscription"
	case requestcontext.SourceBYOK, requestcontext.SourceClient:
		return "your provider API key"
	}

	switch telemetryCapacitySource(ctx, credentialSource) {
	case entitlement.CapacitySourcePrepaid:
		return "Weave credits"
	case entitlement.CapacitySourceIncludedRouter:
		return "Weave Router allowance"
	case entitlement.CapacitySourceBillingOverride:
		return "Weave-managed billing"
	case entitlement.CapacitySourceLinkedClaude, entitlement.CapacitySourceLinkedCodex:
	}
	if billing.OrganizationPrepaidFromContext(ctx) {
		return "Weave credits"
	}
	return ""
}

func setFundingSource(notice translate.RouterNotice, source string) translate.RouterNotice {
	prefix := ""
	if strings.HasPrefix(notice.Text, translate.FirstRoutedPromptPrefix) {
		prefix = translate.FirstRoutedPromptPrefix
		notice.Text = strings.TrimPrefix(notice.Text, translate.FirstRoutedPromptPrefix)
		if notice.Text == "" {
			notice.Text = prefix
			return notice
		}
	}
	lineEnd := strings.IndexByte(notice.Text, '\n')
	firstLine := notice.Text
	if lineEnd >= 0 {
		firstLine = notice.Text[:lineEnd]
	}
	if labelStart := strings.LastIndex(firstLine, " · funded by "); labelStart >= 0 {
		firstLine = firstLine[:labelStart]
	}
	if source != "" {
		firstLine += " · funded by " + source
	}
	if lineEnd < 0 {
		notice.Text = prefix + firstLine
		return notice
	}
	notice.Text = prefix + firstLine + notice.Text[lineEnd:]
	return notice
}
