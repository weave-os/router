package proxy

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/translate"
)

type memoryUserNoticeStore map[conversation.UserNoticeAudience]map[conversation.UserNotice]conversation.UserNoticeShown

func (m memoryUserNoticeStore) LastUserNoticeShown(_ context.Context, audience conversation.UserNoticeAudience, notice conversation.UserNotice) (conversation.UserNoticeShown, bool, error) {
	shown, found := m[audience][notice]
	return shown, found, nil
}

func (m memoryUserNoticeStore) RecordUserNoticeShown(_ context.Context, audience conversation.UserNoticeAudience, notice conversation.UserNotice, shown conversation.UserNoticeShown) error {
	if m[audience] == nil {
		m[audience] = map[conversation.UserNotice]conversation.UserNoticeShown{}
	}
	m[audience][notice] = shown
	return nil
}

func userNoticeTestCtx(user string) context.Context {
	ctx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, "00000000-0000-4000-8000-000000000001")
	return context.WithValue(ctx, auth.UserIDContextKey{}, user)
}

func TestReconnectNudgeShownOncePerUserAcrossConversations(t *testing.T) {
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	ledger := conversation.UserNoticeLedger{Store: memoryUserNoticeStore{}, Now: func() time.Time { return now }}
	user := userNoticeTestCtx("00000000-0000-4000-8000-0000000000a1")

	require.False(t, reconnectNudgeEchoed(withSubscriptionReconnectNudge(user, ledger, ownClaudePlanSpentNudge), ownClaudePlanSpentNudge), "a user who never saw the nudge is told")
	recordDeliveredUserNotice(user, ledger, translate.NewRouterNotice(translate.NoticeSubscriptionReconnect, ownClaudePlanSpentNudge, "claude-opus-5", ""))

	require.True(t, reconnectNudgeEchoed(withSubscriptionReconnectNudge(user, ledger, ownClaudePlanSpentNudge), ownClaudePlanSpentNudge), "a new conversation after the nudge stays quiet")
	require.True(t, reconnectNudgeEchoed(withDeferredReconnectNudge(user, ledger, ownClaudePlanSpentNudge), ownClaudePlanSpentNudge), "the deferred nudge reads the same record")
	require.False(t, reconnectNudgeEchoed(withSubscriptionReconnectNudge(user, ledger, ownClaudeCredentialRejectedNudge), ownClaudeCredentialRejectedNudge), "a different nudge is still shown")
	other := userNoticeTestCtx("00000000-0000-4000-8000-0000000000a2")
	require.False(t, reconnectNudgeEchoed(withSubscriptionReconnectNudge(other, ledger, ownClaudePlanSpentNudge), ownClaudePlanSpentNudge), "another user is still told")

	now = now.Add(25 * time.Hour)
	require.False(t, reconnectNudgeEchoed(withSubscriptionReconnectNudge(user, ledger, ownClaudePlanSpentNudge), ownClaudePlanSpentNudge), "the nudge returns once its quiet period passes")
}

func TestUserNoticeLedgerFallsBackToEchoWithoutRouterUser(t *testing.T) {
	store := memoryUserNoticeStore{}
	ledger := conversation.UserNoticeLedger{Store: store, Now: func() time.Time { return time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC) }}
	anonymous := userNoticeTestCtx("")

	recordDeliveredUserNotice(anonymous, ledger, translate.NewRouterNotice(translate.NoticeModelSelection, pickedModelNotice("claude-opus-5"), "claude-opus-5", ""))
	require.Empty(t, store, "a request without a router user records nothing")
	require.False(t, ledger.RecentlyShown(anonymous, userNoticeAudience(anonymous), conversation.UserNoticePickedModel, "claude-opus-5"))
}
