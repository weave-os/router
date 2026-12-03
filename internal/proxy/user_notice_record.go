package proxy

import (
	"context"
	"maps"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/translate"
)

var reconnectNudgeUserNotices = map[string]conversation.UserNotice{
	ownCodexPlanSpentNudge:           conversation.UserNoticeCodexPlanSpent,
	ownCodexCredentialRejectedNudge:  conversation.UserNoticeCodexLoginRejected,
	ownClaudePlanSpentNudge:          conversation.UserNoticeClaudePlanSpent,
	ownClaudeCredentialRejectedNudge: conversation.UserNoticeClaudeLoginRejected,
}

func userNoticeLedgerOf(s *Service) conversation.UserNoticeLedger {
	return s.lifecycle.NoticeLedger(s.clock)
}

func userNoticeAudience(ctx context.Context) conversation.UserNoticeAudience {
	return conversation.UserNoticeAudience{InstallationID: requestcontext.InstallationIDFromContext(ctx), RouterUserID: auth.UserIDFrom(ctx)}
}

func userNoticeFor(notice translate.RouterNotice) (conversation.UserNotice, string, bool) {
	if notice.Kind == translate.NoticeSubscriptionReconnect {
		userNotice, known := reconnectNudgeUserNotices[notice.Text]
		return userNotice, "", known
	}
	if notice.Kind == translate.NoticeModelSelection && strings.Contains(notice.Text, pickedModelNoticeAdvice) {
		return conversation.UserNoticePickedModel, notice.Model, true
	}
	return "", "", false
}

func recordDeliveredUserNotice(ctx context.Context, ledger conversation.UserNoticeLedger, notice translate.RouterNotice) {
	if userNotice, subject, tracked := userNoticeFor(notice); tracked {
		ledger.RecordShown(ctx, userNoticeAudience(ctx), userNotice, subject)
	}
}

func withRecentReconnectNudgeEchoed(ctx context.Context, ledger conversation.UserNoticeLedger, nudge string) context.Context {
	userNotice, known := reconnectNudgeUserNotices[nudge]
	if !known || reconnectNudgeEchoed(ctx, nudge) || !ledger.RecentlyShown(ctx, userNoticeAudience(ctx), userNotice, "") {
		return ctx
	}
	prior, _ := ctx.Value(subscriptionReconnectNudgesEchoedContextKey{}).(map[string]bool)
	echoed := maps.Clone(prior)
	if echoed == nil {
		echoed = map[string]bool{}
	}
	echoed[nudge] = true
	return context.WithValue(ctx, subscriptionReconnectNudgesEchoedContextKey{}, echoed)
}
